package jobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/rand"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	whydahdb "github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/events"
	"github.com/faaaaq/whydah/internal/httpclient"
	"github.com/faaaaq/whydah/internal/ids"
)

// JobDefinition describes one registered job type and handler.
type JobDefinition struct {
	Type        string
	Category    string
	Priority    *int
	MaxAttempts int
	TimeoutMs   int
	Resources   []string
	DedupeKey   func(payload map[string]any) *string
	Run         func(ctx *JobContext) (any, error)
}

// EnqueueOptions configures Engine.Enqueue.
type EnqueueOptions struct {
	Payload                 any
	Category                string
	Priority                *int
	RunAt                   *int64
	MaxAttempts             *int
	TimeoutMs               *int
	Resources               []string
	DedupeKey               *string
	AllowCompletedDuplicate bool
}

// JobContext is passed to job handlers.
type JobContext struct {
	JobID   string
	Type    string
	Attempt int
	Payload any
	Logger  *slog.Logger
	Ctx     context.Context
	engine  *Engine
}

// SetProgress updates the persisted progress percentage.
func (c *JobContext) SetProgress(value float64) error {
	clamped := math.Round(value)
	if clamped < 0 {
		clamped = 0
	}
	if clamped > 100 {
		clamped = 100
	}
	_, err := c.engine.db.Exec(context.Background(), `UPDATE jobs SET progress = ? WHERE id = ?`, int(clamped), c.JobID)
	return err
}

// CheckCancelled returns the cancellation error if the job was aborted.
func (c *JobContext) CheckCancelled() error {
	if c.Ctx.Err() != nil {
		if cause := context.Cause(c.Ctx); cause != nil {
			return cause
		}
		return c.Ctx.Err()
	}
	return nil
}

// Sleep waits for ms or returns the cancellation error.
func (c *JobContext) Sleep(ms int) error {
	if err := c.CheckCancelled(); err != nil {
		return err
	}
	timer := time.NewTimer(time.Duration(ms) * time.Millisecond)
	defer timer.Stop()
	select {
	case <-c.Ctx.Done():
		if cause := context.Cause(c.Ctx); cause != nil {
			return cause
		}
		return c.Ctx.Err()
	case <-timer.C:
		return nil
	}
}

// EngineOptions configures the JobEngine.
type EngineOptions struct {
	DB             *whydahdb.Raw
	Logger         *slog.Logger
	Events         *events.Bus
	Concurrency    int
	ResourceLimits map[string]int
	PollIntervalMs int
	HeartbeatMs    int
	OnStateChange  func()
}

// Engine runs queued jobs with resources, retries and cancellation.
type Engine struct {
	db                *whydahdb.Raw
	logger            *slog.Logger
	events            *events.Bus
	concurrency       int
	resourceLimits    map[string]int
	pollInterval      time.Duration
	heartbeatInterval time.Duration
	onStateChange     func()

	mu               sync.Mutex
	definitions      map[string]JobDefinition
	running          map[string]*runningJob
	activeByResource map[string]int
	stopped          bool
	loopCancel       context.CancelFunc
	wakeCh           chan struct{}
}

type runningJob struct {
	cancel    context.CancelCauseFunc
	startedAt int64
	resources []string
}

// NewEngine creates a job engine.
func NewEngine(opts EngineOptions) *Engine {
	concurrency := opts.Concurrency
	if concurrency <= 0 {
		concurrency = 4
	}
	poll := opts.PollIntervalMs
	if poll <= 0 {
		poll = 750
	}
	heartbeat := opts.HeartbeatMs
	if heartbeat <= 0 {
		heartbeat = 15_000
	}
	limits := opts.ResourceLimits
	if limits == nil {
		limits = map[string]int{}
	}
	return &Engine{
		db: opts.DB, logger: opts.Logger, events: opts.Events, concurrency: concurrency,
		resourceLimits: limits, pollInterval: time.Duration(poll) * time.Millisecond,
		heartbeatInterval: time.Duration(heartbeat) * time.Millisecond, onStateChange: opts.OnStateChange,
		definitions: map[string]JobDefinition{}, running: map[string]*runningJob{},
		activeByResource: map[string]int{}, stopped: true, wakeCh: make(chan struct{}, 1),
	}
}

// Register adds a job definition.
func (e *Engine) Register(definition JobDefinition) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, exists := e.definitions[definition.Type]; exists {
		return fmt.Errorf("Job type already registered: %s", definition.Type)
	}
	e.definitions[definition.Type] = definition
	return nil
}

// RegisterAll adds several job definitions.
func (e *Engine) RegisterAll(definitions []JobDefinition) error {
	for _, definition := range definitions {
		if err := e.Register(definition); err != nil {
			return err
		}
	}
	return nil
}

// Types lists registered job types in registration order? Node Map insertion
// order; Go map order not preserved, return sorted for determinism.
func (e *Engine) Types() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]string, 0, len(e.definitions))
	for name := range e.definitions {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func (e *Engine) stateChanged() {
	if e.onStateChange != nil {
		e.onStateChange()
	}
}

func (e *Engine) wake() {
	select {
	case e.wakeCh <- struct{}{}:
	default:
	}
}

// Enqueue inserts a job for a registered type.
func (e *Engine) Enqueue(ctx context.Context, jobType string, opts EnqueueOptions) (string, error) {
	e.mu.Lock()
	definition, ok := e.definitions[jobType]
	e.mu.Unlock()
	if !ok {
		return "", fmt.Errorf("Unknown job type: %s", jobType)
	}
	category := opts.Category
	if category == "" {
		category = definition.Category
	}
	if category == "" {
		category = "normal"
	}
	priority := CategoryPriority[category]
	if priority == 0 {
		priority = 5
	}
	if definition.Priority != nil {
		priority = *definition.Priority
	}
	if opts.Priority != nil {
		priority = *opts.Priority
	}
	resources := opts.Resources
	if resources == nil {
		resources = definition.Resources
	}
	if resources == nil {
		resources = []string{}
	}
	var dedupeKey string
	if opts.DedupeKey != nil {
		dedupeKey = *opts.DedupeKey
	} else if definition.DedupeKey != nil {
		if computed := definition.DedupeKey(payloadObject(opts.Payload)); computed != nil {
			dedupeKey = *computed
		}
	}
	if dedupeKey != "" && !opts.AllowCompletedDuplicate {
		var existing string
		err := e.db.QueryRow(ctx,
			`SELECT id FROM jobs WHERE dedupe_key = ? AND status IN ('queued', 'running') LIMIT 1`, dedupeKey).Scan(&existing)
		if err == nil {
			return "", nil
		}
	}
	now := time.Now().UnixMilli()
	runAt := now
	if opts.RunAt != nil {
		runAt = *opts.RunAt
	}
	maxAttempts := 3
	if definition.MaxAttempts > 0 {
		maxAttempts = definition.MaxAttempts
	}
	if opts.MaxAttempts != nil {
		maxAttempts = *opts.MaxAttempts
	}
	timeoutMs := 300_000
	if definition.TimeoutMs > 0 {
		timeoutMs = definition.TimeoutMs
	}
	if opts.TimeoutMs != nil {
		timeoutMs = *opts.TimeoutMs
	}
	resourcesJSON, _ := json.Marshal(resources)
	var payloadValue any
	if opts.Payload != nil {
		encoded, err := json.Marshal(opts.Payload)
		if err != nil {
			return "", err
		}
		payloadValue = string(encoded)
	}
	var dedupeValue any
	if dedupeKey != "" {
		dedupeValue = dedupeKey
	}
	id := ids.NewULID()
	if _, err := e.db.Exec(ctx,
		`INSERT INTO jobs (id, type, category, priority, status, dedupe_key, payload, attempts, max_attempts, timeout_ms, resources, run_at)
		 VALUES (?, ?, ?, ?, 'queued', ?, ?, 0, ?, ?, ?, ?)`,
		id, jobType, category, priority, dedupeValue, payloadValue, maxAttempts, timeoutMs, string(resourcesJSON), runAt); err != nil {
		lower := strings.ToLower(err.Error())
		if strings.Contains(lower, "unique") || strings.Contains(lower, "duplicate") {
			return "", nil
		}
		return "", err
	}
	e.stateChanged()
	e.wake()
	return id, nil
}

var errCancelled = errors.New("cancelled")
var errTimeout = errors.New("timeout")
var errShutdown = errors.New("shutdown")

// Cancel cancels a queued or running job.
func (e *Engine) Cancel(ctx context.Context, jobID string) (bool, error) {
	e.mu.Lock()
	running := e.running[jobID]
	e.mu.Unlock()
	if running != nil {
		running.cancel(errCancelled)
		if _, err := e.db.Exec(ctx,
			`UPDATE jobs SET status = 'cancelled', finished_at = ?, error = ? WHERE id = ?`,
			time.Now().UnixMilli(), "Cancelled by user", jobID); err != nil {
			return false, err
		}
		return true, nil
	}
	var id string
	err := e.db.QueryRow(ctx, `SELECT id FROM jobs WHERE id = ? AND status = 'queued'`, jobID).Scan(&id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	if _, err := e.db.Exec(ctx,
		`UPDATE jobs SET status = 'cancelled', finished_at = ?, error = ? WHERE id = ?`,
		time.Now().UnixMilli(), "Cancelled by user", jobID); err != nil {
		return false, err
	}
	e.stateChanged()
	return true, nil
}

// CancelType cancels all queued/running jobs of a type.
func (e *Engine) CancelType(ctx context.Context, jobType string) (int, error) {
	rows, err := e.db.Query(ctx, `SELECT id FROM jobs WHERE type = ? AND status IN ('queued','running')`, jobType)
	if err != nil {
		return 0, err
	}
	idsList := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		idsList = append(idsList, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	for _, id := range idsList {
		if _, err := e.Cancel(ctx, id); err != nil {
			return 0, err
		}
	}
	return len(idsList), nil
}

// Start launches polling and heartbeat loops.
func (e *Engine) Start() {
	e.mu.Lock()
	if !e.stopped {
		e.mu.Unlock()
		return
	}
	e.stopped = false
	loopCtx, cancel := context.WithCancel(context.Background())
	e.loopCancel = cancel
	e.mu.Unlock()
	_ = e.recoverStuck()
	go func() {
		pollTicker := time.NewTicker(e.pollInterval)
		heartbeatTicker := time.NewTicker(e.heartbeatInterval)
		defer pollTicker.Stop()
		defer heartbeatTicker.Stop()
		for {
			select {
			case <-loopCtx.Done():
				return
			case <-pollTicker.C:
				e.tick()
			case <-heartbeatTicker.C:
				e.heartbeatTick()
			case <-e.wakeCh:
				e.tick()
			}
		}
	}()
	e.wake()
}

// Stop stops the engine and returns in-flight jobs to the queue after grace.
func (e *Engine) Stop(graceMs int) {
	e.mu.Lock()
	e.stopped = true
	if e.loopCancel != nil {
		e.loopCancel()
		e.loopCancel = nil
	}
	runningList := make([]*runningJob, 0, len(e.running))
	for _, running := range e.running {
		runningList = append(runningList, running)
	}
	e.mu.Unlock()
	for _, running := range runningList {
		running.cancel(errShutdown)
	}
	if graceMs <= 0 {
		graceMs = 20_000
	}
	deadline := time.Now().Add(time.Duration(graceMs) * time.Millisecond)
	for {
		e.mu.Lock()
		remaining := len(e.running)
		e.mu.Unlock()
		if remaining == 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	e.mu.Lock()
	remainingIDs := make([]string, 0, len(e.running))
	for id := range e.running {
		remainingIDs = append(remainingIDs, id)
	}
	e.mu.Unlock()
	ctx := context.Background()
	for _, id := range remainingIDs {
		_, _ = e.db.Exec(ctx, `UPDATE jobs SET status = 'queued', started_at = NULL WHERE id = ? AND status = 'running'`, id)
	}
}

const jobColumns = `id, type, category, priority, status, dedupe_key, payload, attempts, max_attempts, timeout_ms, resources, run_at, started_at, finished_at, heartbeat_at, progress, result, error`

type jobRow struct {
	ID          string
	Type        string
	Category    string
	Priority    int
	Status      string
	DedupeKey   sql.NullString
	Payload     sql.NullString
	Attempts    int
	MaxAttempts int
	TimeoutMs   int
	Resources   sql.NullString
	RunAt       int64
	StartedAt   sql.NullInt64
	FinishedAt  sql.NullInt64
	HeartbeatAt sql.NullInt64
	Progress    sql.NullInt64
	Result      sql.NullString
	Error       sql.NullString
}

type jobScanner interface {
	Scan(dest ...any) error
}

func scanJob(row jobScanner) (jobRow, error) {
	var job jobRow
	err := row.Scan(
		&job.ID, &job.Type, &job.Category, &job.Priority, &job.Status, &job.DedupeKey, &job.Payload,
		&job.Attempts, &job.MaxAttempts, &job.TimeoutMs, &job.Resources, &job.RunAt,
		&job.StartedAt, &job.FinishedAt, &job.HeartbeatAt, &job.Progress, &job.Result, &job.Error,
	)
	return job, err
}

func (e *Engine) tick() {
	e.mu.Lock()
	stopped := e.stopped
	runningCount := len(e.running)
	e.mu.Unlock()
	if stopped || runningCount >= e.concurrency {
		return
	}
	free := e.concurrency - runningCount
	for i := 0; i < free; i++ {
		job, err := e.claimNext()
		if err != nil || job == nil {
			break
		}
		go e.execute(*job)
	}
}

func parseResources(raw sql.NullString) []string {
	if !raw.Valid || strings.TrimSpace(raw.String) == "" {
		return []string{}
	}
	var resources []string
	if err := json.Unmarshal([]byte(raw.String), &resources); err != nil {
		return []string{}
	}
	if resources == nil {
		return []string{}
	}
	return resources
}

func (e *Engine) resourcesFree(job jobRow) bool {
	resources := parseResources(job.Resources)
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, resource := range resources {
		limit, hasLimit := e.resourceLimits[resource]
		if hasLimit && e.activeByResource[resource] >= limit {
			return false
		}
	}
	return true
}

func (e *Engine) claimNext() (*jobRow, error) {
	ctx := context.Background()
	now := time.Now().UnixMilli()
	rows, err := e.db.Query(ctx,
		`SELECT `+jobColumns+` FROM jobs WHERE status = 'queued' AND run_at <= ? ORDER BY priority DESC, run_at ASC, id ASC LIMIT 25`, now)
	if err != nil {
		return nil, err
	}
	candidates := []jobRow{}
	for rows.Next() {
		job, err := scanJob(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		candidates = append(candidates, job)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	for _, job := range candidates {
		e.mu.Lock()
		_, defined := e.definitions[job.Type]
		e.mu.Unlock()
		if !defined {
			_, _ = e.db.Exec(ctx,
				`UPDATE jobs SET status = 'failed', finished_at = ?, error = ? WHERE id = ? AND status = 'queued'`,
				now, "Unknown job type: "+job.Type, job.ID)
			continue
		}
		if !e.resourcesFree(job) {
			continue
		}
		claimedRow := e.db.QueryRow(ctx,
			`UPDATE jobs SET status = 'running', started_at = ?, heartbeat_at = ?, attempts = attempts + 1
			 WHERE id = ? AND status = 'queued' RETURNING `+jobColumns, now, now, job.ID)
		claimed, err := scanJob(claimedRow)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				runningRow := e.db.QueryRow(ctx, `SELECT `+jobColumns+` FROM jobs WHERE id = ? AND status = 'running'`, job.ID)
				claimed, err = scanJob(runningRow)
				if err != nil {
					continue
				}
			} else {
				continue
			}
		}
		resources := parseResources(claimed.Resources)
		e.mu.Lock()
		for _, resource := range resources {
			e.activeByResource[resource]++
		}
		e.mu.Unlock()
		return &claimed, nil
	}
	return nil, nil
}

func isTransientJobError(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *apierr.Error
	if errors.As(err, &apiErr) {
		return apiErr.Transient || apiErr.Status == 503 || apiErr.Status == 429
	}
	var httpErr *httpclient.Error
	if errors.As(err, &httpErr) {
		return httpErr.Transient || httpErr.Status == 503 || httpErr.Status == 429
	}
	return false
}

func (e *Engine) execute(job jobRow) {
	e.mu.Lock()
	definition := e.definitions[job.Type]
	e.mu.Unlock()
	baseCtx, cancel := context.WithCancelCause(context.Background())
	resources := parseResources(job.Resources)
	logger := e.logger
	if logger == nil {
		logger = slog.Default()
	}
	logger = logger.With("jobId", job.ID, "jobType", job.Type)
	timeout := time.AfterFunc(time.Duration(job.TimeoutMs)*time.Millisecond, func() {
		cancel(errTimeout)
	})
	e.mu.Lock()
	e.running[job.ID] = &runningJob{cancel: cancel, startedAt: time.Now().UnixMilli(), resources: resources}
	e.mu.Unlock()
	e.stateChanged()
	var payload any
	if job.Payload.Valid && job.Payload.String != "" {
		_ = json.Unmarshal([]byte(job.Payload.String), &payload)
	}
	jobCtx := &JobContext{
		JobID: job.ID, Type: job.Type, Attempt: job.Attempts, Payload: payload,
		Logger: logger, Ctx: baseCtx, engine: e,
	}
	defer func() {
		timeout.Stop()
		cancel(nil)
		e.mu.Lock()
		delete(e.running, job.ID)
		for _, resource := range resources {
			if e.activeByResource[resource] > 0 {
				e.activeByResource[resource]--
			}
		}
		e.mu.Unlock()
		e.stateChanged()
		e.wake()
	}()
	logger.Debug("job started", "attempt", job.Attempts)
	ctx := context.Background()
	result, runErr := func() (result any, err error) {
		if definition.Run == nil {
			return nil, fmt.Errorf("Job type %s has no handler", job.Type)
		}
		return definition.Run(jobCtx)
	}()
	if runErr == nil {
		if baseCtx.Err() != nil {
			if cause := context.Cause(baseCtx); cause != nil && strings.Contains(cause.Error(), "cancel") {
				runErr = cause
			}
		}
	}
	if runErr == nil {
		var resultValue any
		if result != nil {
			if encoded, err := json.Marshal(result); err == nil {
				resultValue = string(encoded)
			}
		}
		_, _ = e.db.Exec(ctx,
			`UPDATE jobs SET status = 'completed', finished_at = ?, progress = 100, result = ? WHERE id = ?`,
			time.Now().UnixMilli(), resultValue, job.ID)
		return
	}
	message := runErr.Error()
	cancelled := baseCtx.Err() != nil && (strings.Contains(message, "cancel") || strings.Contains(message, "shutdown"))
	timedOut := baseCtx.Err() != nil && strings.Contains(message, "timeout")
	retryable := !cancelled && (isTransientJobError(runErr) || timedOut) && job.Attempts < job.MaxAttempts
	now := time.Now().UnixMilli()
	if cancelled {
		_, _ = e.db.Exec(ctx, `UPDATE jobs SET status = 'cancelled', finished_at = ?, error = ? WHERE id = ?`, now, message, job.ID)
	} else if retryable {
		backoff := math.Min(15*60_000, 1000*math.Pow(2, float64(job.Attempts-1))) * (0.75 + rand.Float64()*0.5)
		_, _ = e.db.Exec(ctx,
			`UPDATE jobs SET status = 'queued', run_at = ?, started_at = NULL, error = ? WHERE id = ?`,
			now+int64(backoff), message, job.ID)
		logger.Warn("job failed, will retry", "err", runErr, "retryInMs", math.Round(backoff))
	} else {
		_, _ = e.db.Exec(ctx, `UPDATE jobs SET status = 'failed', finished_at = ?, error = ? WHERE id = ?`, now, message, job.ID)
		logger.Error("job failed permanently", "err", runErr)
		if e.events != nil {
			e.events.Emit(ctx, "job.failed", map[string]any{"jobId": job.ID, "type": job.Type, "error": message})
		}
	}
}

func (e *Engine) heartbeatTick() {
	now := time.Now().UnixMilli()
	e.mu.Lock()
	idsList := make([]string, 0, len(e.running))
	for id := range e.running {
		idsList = append(idsList, id)
	}
	e.mu.Unlock()
	ctx := context.Background()
	for _, id := range idsList {
		_, _ = e.db.Exec(ctx, `UPDATE jobs SET heartbeat_at = ? WHERE id = ?`, now, id)
	}
	_ = e.recoverStuck()
}

func (e *Engine) recoverStuck() int {
	cutoff := time.Now().UnixMilli() - maxInt64(int64(e.heartbeatInterval.Milliseconds())*3, 60_000)
	ctx := context.Background()
	rows, err := e.db.Query(ctx,
		`SELECT id FROM jobs WHERE status = 'running' AND heartbeat_at IS NOT NULL AND heartbeat_at < ?`, cutoff)
	if err != nil {
		return 0
	}
	idsList := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil {
			idsList = append(idsList, id)
		}
	}
	rows.Close()
	recovered := 0
	for _, id := range idsList {
		e.mu.Lock()
		_, isRunning := e.running[id]
		e.mu.Unlock()
		if isRunning {
			continue
		}
		_, _ = e.db.Exec(ctx,
			`UPDATE jobs SET status = 'queued', started_at = NULL, run_at = ? WHERE id = ? AND status = 'running'`,
			time.Now().UnixMilli(), id)
		recovered++
	}
	return recovered
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// Stats types.
type TypeStats struct {
	Type    string `json:"type"`
	Queued  int    `json:"queued"`
	Running int    `json:"running"`
	Failed  int    `json:"failed"`
}

// ResourceUsage is one resource's active/limit counts.
type ResourceUsage struct {
	Active int  `json:"active"`
	Limit  *int `json:"limit"`
}

// StatsSummary is returned by Engine.Stats.
type StatsSummary struct {
	Queued        int                      `json:"queued"`
	Running       int                      `json:"running"`
	Failed        int                      `json:"failed"`
	ByType        []TypeStats              `json:"byType"`
	ResourceUsage map[string]ResourceUsage `json:"resourceUsage"`
}

// Stats returns queue statistics.
func (e *Engine) Stats(ctx context.Context) (StatsSummary, error) {
	rows, err := e.db.Query(ctx,
		`SELECT type, status, COUNT(*) as n FROM jobs
		 WHERE status IN ('queued','running') OR (status = 'failed' AND acknowledged_at IS NULL)
		 GROUP BY type, status`)
	if err != nil {
		return StatsSummary{}, err
	}
	defer rows.Close()
	summary := StatsSummary{ByType: []TypeStats{}, ResourceUsage: map[string]ResourceUsage{}}
	byType := map[string]*TypeStats{}
	for rows.Next() {
		var jobType, status string
		var count int
		if err := rows.Scan(&jobType, &status, &count); err != nil {
			return summary, err
		}
		entry, exists := byType[jobType]
		if !exists {
			entry = &TypeStats{Type: jobType}
			byType[jobType] = entry
		}
		switch status {
		case "queued":
			entry.Queued = count
			summary.Queued += count
		case "running":
			entry.Running = count
			summary.Running += count
		case "failed":
			entry.Failed = count
			summary.Failed += count
		}
	}
	if err := rows.Err(); err != nil {
		return summary, err
	}
	keys := make([]string, 0, len(byType))
	for key := range byType {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		summary.ByType = append(summary.ByType, *byType[key])
	}
	e.mu.Lock()
	for resource, active := range e.activeByResource {
		var limit *int
		if value, ok := e.resourceLimits[resource]; ok {
			copy := value
			limit = &copy
		}
		summary.ResourceUsage[resource] = ResourceUsage{Active: active, Limit: limit}
	}
	e.mu.Unlock()
	return summary, nil
}

var _ = errShutdown
