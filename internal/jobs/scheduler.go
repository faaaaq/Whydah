package jobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	whydahdb "github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/ids"
)

// NextRun computes the next fire time for a five-field cron expression.
func NextRun(cron string, from time.Time) (time.Time, error) {
	fields := strings.Fields(strings.TrimSpace(cron))
	if len(fields) < 5 {
		return time.Time{}, fmt.Errorf("Invalid cron: %s", cron)
	}
	minField, hourField, domField, monField, dowField := fields[0], fields[1], fields[2], fields[3], fields[4]
	match := func(field string, value, minV, maxV int) bool {
		for _, part := range strings.Split(field, ",") {
			if part == "*" {
				return true
			}
			rangePart := part
			step := 1
			if slash := strings.Split(part, "/"); len(slash) > 1 {
				rangePart = slash[0]
				parsed, err := strconv.Atoi(slash[1])
				if err != nil || parsed <= 0 {
					continue
				}
				step = parsed
			}
			if rangePart == "*" {
				if (value-minV)%step == 0 {
					return true
				}
				continue
			}
			if strings.Contains(rangePart, "-") {
				bounds := strings.SplitN(rangePart, "-", 2)
				a, errA := strconv.Atoi(bounds[0])
				b, errB := strconv.Atoi(bounds[1])
				if errA != nil || errB != nil {
					continue
				}
				if value >= a && value <= b && (value-a)%step == 0 {
					return true
				}
				continue
			}
			if parsed, err := strconv.Atoi(rangePart); err == nil && parsed == value {
				return true
			}
		}
		return false
	}
	d := from.Add(time.Minute)
	d = time.Date(d.Year(), d.Month(), d.Day(), d.Hour(), d.Minute(), 0, 0, d.Location())
	for i := 0; i < 60*24*366*4; i++ {
		if match(minField, d.Minute(), 0, 59) &&
			match(hourField, d.Hour(), 0, 23) &&
			match(domField, d.Day(), 1, 31) &&
			match(monField, int(d.Month()), 1, 12) &&
			match(dowField, int(d.Weekday()), 0, 6) {
			return d, nil
		}
		d = d.Add(time.Minute)
	}
	return time.Time{}, fmt.Errorf("Cron never fires: %s", cron)
}

// ScheduleSpec describes a recurring job schedule.
type ScheduleSpec struct {
	JobType  string `json:"jobType"`
	Cron     string `json:"cron"`
	Payload  any    `json:"payload,omitempty"`
	Category string `json:"category,omitempty"`
}

// Scheduler persists and fires scheduled jobs.
type Scheduler struct {
	db         *whydahdb.Raw
	jobs       *Engine
	logger     *slog.Logger
	intervalMs int
	stopCh     chan struct{}
	running    bool
}

// NewScheduler creates a scheduler.
func NewScheduler(raw *whydahdb.Raw, engine *Engine, logger *slog.Logger, intervalMs int) *Scheduler {
	if intervalMs <= 0 {
		intervalMs = 30_000
	}
	return &Scheduler{db: raw, jobs: engine, logger: logger, intervalMs: intervalMs}
}

// Ensure inserts a schedule or updates its cron expression if changed.
func (s *Scheduler) Ensure(spec ScheduleSpec) error {
	ctx := context.Background()
	now := time.Now()
	next, err := NextRun(spec.Cron, now)
	if err != nil {
		return err
	}
	var existingID, existingCron string
	err = s.db.QueryRow(ctx, `SELECT id, cron FROM schedules WHERE job_type = ?`, spec.JobType).Scan(&existingID, &existingCron)
	if err == nil {
		if existingCron != spec.Cron {
			_, err = s.db.Exec(ctx, `UPDATE schedules SET cron = ?, next_run_at = ? WHERE id = ?`, spec.Cron, next.UnixMilli(), existingID)
			return err
		}
		return nil
	}
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	payloadJSON, _ := json.Marshal(spec.Payload)
	_, err = s.db.Exec(ctx,
		`INSERT INTO schedules (id, job_type, cron, payload, enabled, next_run_at) VALUES (?, ?, ?, ?, 1, ?)`,
		ids.NewULID(), spec.JobType, spec.Cron, string(payloadJSON), next.UnixMilli())
	return err
}

// Enable enables a schedule by job type.
func (s *Scheduler) Enable(jobType string) error {
	_, err := s.db.Exec(context.Background(), `UPDATE schedules SET enabled = 1 WHERE job_type = ?`, jobType)
	return err
}

// Disable disables a schedule by job type.
func (s *Scheduler) Disable(jobType string) error {
	_, err := s.db.Exec(context.Background(), `UPDATE schedules SET enabled = 0 WHERE job_type = ?`, jobType)
	return err
}

// Start starts the scheduler loop.
func (s *Scheduler) Start() {
	if s.running {
		return
	}
	s.running = true
	s.stopCh = make(chan struct{})
	go func() {
		initial := time.NewTimer(2 * time.Second)
		defer initial.Stop()
		ticker := time.NewTicker(time.Duration(s.intervalMs) * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-s.stopCh:
				return
			case <-initial.C:
				s.Tick()
			case <-ticker.C:
				s.Tick()
			}
		}
	}()
}

// Stop stops the scheduler loop.
func (s *Scheduler) Stop() {
	if !s.running {
		return
	}
	s.running = false
	close(s.stopCh)
}

// Tick enqueues all due schedules.
func (s *Scheduler) Tick() {
	ctx := context.Background()
	now := time.Now().UnixMilli()
	rows, err := s.db.Query(ctx,
		`SELECT id, job_type, cron, payload FROM schedules WHERE enabled = 1 AND next_run_at <= ?`, now)
	if err != nil {
		if s.logger != nil {
			s.logger.Error("scheduler tick failed", "err", err)
		}
		return
	}
	type scheduleRow struct {
		id      string
		jobType string
		cron    string
		payload sql.NullString
	}
	due := []scheduleRow{}
	for rows.Next() {
		var row scheduleRow
		if err := rows.Scan(&row.id, &row.jobType, &row.cron, &row.payload); err != nil {
			rows.Close()
			if s.logger != nil {
				s.logger.Error("scheduler tick failed", "err", err)
			}
			return
		}
		due = append(due, row)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		if s.logger != nil {
			s.logger.Error("scheduler tick failed", "err", err)
		}
		return
	}
	rows.Close()
	for _, row := range due {
		next, err := NextRun(row.cron, time.Now())
		if err != nil {
			if s.logger != nil {
				s.logger.Error("scheduler tick failed", "err", err)
			}
			return
		}
		runNow := time.Now()
		if _, err := s.db.Exec(ctx, `UPDATE schedules SET last_run_at = ?, next_run_at = ? WHERE id = ?`,
			runNow.UnixMilli(), next.UnixMilli(), row.id); err != nil {
			if s.logger != nil {
				s.logger.Error("scheduler tick failed", "err", err)
			}
			return
		}
		var payload any
		if row.payload.Valid && row.payload.String != "" {
			if err := json.Unmarshal([]byte(row.payload.String), &payload); err != nil {
				if s.logger != nil {
					s.logger.Error("scheduler tick failed", "err", err)
				}
				return
			}
		}
		if _, err := s.jobs.Enqueue(ctx, row.jobType, EnqueueOptions{Payload: payload}); err != nil && s.logger != nil {
			s.logger.Debug("scheduled job enqueue skipped", "jobType", row.jobType, "err", err)
		}
		if s.logger != nil {
			s.logger.Debug("scheduled job enqueued", "jobType", row.jobType)
		}
	}
}
