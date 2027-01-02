package jobs

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	whydahdb "github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/testutil"
)

func testLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func waitFor(t *testing.T, condition func() bool, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("timeout waiting for condition")
}

func jobStatus(t *testing.T, raw *whydahdb.Raw, id string) string {
	t.Helper()
	var status string
	if err := raw.QueryRow(context.Background(), `SELECT status FROM jobs WHERE id = ?`, id).Scan(&status); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ""
		}
		t.Fatal(err)
	}
	return status
}

func newTestEngine(t *testing.T) (*Engine, *whydahdb.Raw) {
	t.Helper()
	db := testutil.MigratedSQLite(t)
	engine := NewEngine(EngineOptions{DB: db, Logger: testLogger(), Concurrency: 4, PollIntervalMs: 20})
	return engine, db
}

func TestEngineRunsJobToCompletion(t *testing.T) {
	engine, raw := newTestEngine(t)
	if err := engine.Register(JobDefinition{Type: "noop", Run: func(ctx *JobContext) (any, error) { return "done", nil }}); err != nil {
		t.Fatal(err)
	}
	engine.Start()
	jobID, err := engine.Enqueue(context.Background(), "noop", EnqueueOptions{})
	if err != nil || jobID == "" {
		t.Fatalf("enqueue = %q err=%v", jobID, err)
	}
	waitFor(t, func() bool { return jobStatus(t, raw, jobID) == "completed" }, 5*time.Second)
	var result sql.NullString
	if err := raw.QueryRow(context.Background(), `SELECT result FROM jobs WHERE id = ?`, jobID).Scan(&result); err != nil || !result.Valid || result.String != `"done"` {
		t.Fatalf("result = %+v err=%v", result, err)
	}
	engine.Stop(2000)
}

func TestEngineDeduplicatesByKey(t *testing.T) {
	engine, raw := newTestEngine(t)
	var runs atomic.Int32
	key := "same"
	if err := engine.Register(JobDefinition{Type: "dedupe", DedupeKey: func(map[string]any) *string { return &key }, Run: func(ctx *JobContext) (any, error) {
		runs.Add(1)
		time.Sleep(100 * time.Millisecond)
		return nil, nil
	}}); err != nil {
		t.Fatal(err)
	}
	first, err := engine.Enqueue(context.Background(), "dedupe", EnqueueOptions{})
	if err != nil || first == "" {
		t.Fatalf("first = %q err=%v", first, err)
	}
	second, err := engine.Enqueue(context.Background(), "dedupe", EnqueueOptions{})
	if err != nil || second != "" {
		t.Fatalf("second = %q err=%v", second, err)
	}
	engine.Start()
	waitFor(t, func() bool { return jobStatus(t, raw, first) == "completed" }, 5*time.Second)
	if runs.Load() != 1 {
		t.Fatalf("runs = %d", runs.Load())
	}
	engine.Stop(2000)
}

func TestEngineRetriesTransientFailure(t *testing.T) {
	engine, raw := newTestEngine(t)
	var attempts atomic.Int32
	if err := engine.Register(JobDefinition{Type: "flaky", MaxAttempts: 3, Run: func(ctx *JobContext) (any, error) {
		if attempts.Add(1) < 3 {
			return nil, apierr.Transient("boom", "temporary", nil)
		}
		return nil, nil
	}}); err != nil {
		t.Fatal(err)
	}
	engine.Start()
	jobID, err := engine.Enqueue(context.Background(), "flaky", EnqueueOptions{})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return jobStatus(t, raw, jobID) == "completed" }, 10*time.Second)
	if attempts.Load() != 3 {
		t.Fatalf("attempts = %d", attempts.Load())
	}
	engine.Stop(2000)
}

func TestEngineFailsPermanently(t *testing.T) {
	engine, raw := newTestEngine(t)
	if err := engine.Register(JobDefinition{Type: "bad", MaxAttempts: 3, Run: func(ctx *JobContext) (any, error) {
		return nil, errors.New("nope")
	}}); err != nil {
		t.Fatal(err)
	}
	engine.Start()
	jobID, err := engine.Enqueue(context.Background(), "bad", EnqueueOptions{})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return jobStatus(t, raw, jobID) == "failed" }, 5*time.Second)
	var errorMessage string
	if err := raw.QueryRow(context.Background(), `SELECT error FROM jobs WHERE id = ?`, jobID).Scan(&errorMessage); err != nil || errorMessage != "nope" {
		t.Fatalf("error = %q err=%v", errorMessage, err)
	}
	engine.Stop(2000)
}

func TestEngineResourceConcurrency(t *testing.T) {
	raw := testutil.MigratedSQLite(t)
	engine := NewEngine(EngineOptions{DB: raw, Logger: testLogger(), Concurrency: 4, PollIntervalMs: 20, ResourceLimits: map[string]int{"ffprobe": 1}})
	var concurrent, maxConcurrent atomic.Int32
	var mu sync.Mutex
	if err := engine.Register(JobDefinition{Type: "probe", Resources: []string{"ffprobe"}, Run: func(ctx *JobContext) (any, error) {
		current := concurrent.Add(1)
		mu.Lock()
		if current > maxConcurrent.Load() {
			maxConcurrent.Store(current)
		}
		mu.Unlock()
		time.Sleep(80 * time.Millisecond)
		concurrent.Add(-1)
		return nil, nil
	}}); err != nil {
		t.Fatal(err)
	}
	engine.Start()
	for i := 0; i < 3; i++ {
		if _, err := engine.Enqueue(context.Background(), "probe", EnqueueOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, func() bool {
		var count int
		_ = raw.QueryRow(context.Background(), `SELECT COUNT(*) FROM jobs WHERE status = 'completed'`).Scan(&count)
		return count == 3
	}, 5*time.Second)
	if maxConcurrent.Load() != 1 {
		t.Fatalf("max concurrent = %d", maxConcurrent.Load())
	}
	engine.Stop(2000)
}

func TestEngineRunsHigherPriorityFirst(t *testing.T) {
	raw := testutil.MigratedSQLite(t)
	engine := NewEngine(EngineOptions{DB: raw, Logger: testLogger(), Concurrency: 1, PollIntervalMs: 20})
	var order []string
	var mu sync.Mutex
	if err := engine.Register(JobDefinition{Type: "p", Run: func(ctx *JobContext) (any, error) {
		payload, _ := ctx.Payload.(map[string]any)
		mu.Lock()
		order = append(order, payload["n"].(string))
		mu.Unlock()
		return nil, nil
	}}); err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct{ category, name string }{{"low", "low"}, {"critical", "critical"}, {"normal", "normal"}} {
		if _, err := engine.Enqueue(context.Background(), "p", EnqueueOptions{Payload: map[string]any{"n": item.name}, Category: item.category}); err != nil {
			t.Fatal(err)
		}
	}
	engine.Start()
	waitFor(t, func() bool {
		var count int
		_ = raw.QueryRow(context.Background(), `SELECT COUNT(*) FROM jobs WHERE status = 'completed'`).Scan(&count)
		return count == 3
	}, 5*time.Second)
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(order, ",") != "critical,normal,low" {
		t.Fatalf("order = %v", order)
	}
	engine.Stop(2000)
}

func TestEngineCancelsRunningJob(t *testing.T) {
	engine, raw := newTestEngine(t)
	if err := engine.Register(JobDefinition{Type: "long", Run: func(ctx *JobContext) (any, error) {
		for i := 0; i < 100; i++ {
			if err := ctx.CheckCancelled(); err != nil {
				return nil, err
			}
			if err := ctx.Sleep(50); err != nil {
				return nil, err
			}
		}
		return nil, nil
	}}); err != nil {
		t.Fatal(err)
	}
	engine.Start()
	jobID, err := engine.Enqueue(context.Background(), "long", EnqueueOptions{})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return jobStatus(t, raw, jobID) == "running" }, 5*time.Second)
	cancelled, err := engine.Cancel(context.Background(), jobID)
	if err != nil || !cancelled {
		t.Fatalf("cancel = %v err=%v", cancelled, err)
	}
	waitFor(t, func() bool { return jobStatus(t, raw, jobID) == "cancelled" }, 5*time.Second)
	engine.Stop(2000)
}

func TestNextRunAndSchedulerEnsure(t *testing.T) {
	base := time.Date(2026, 1, 1, 10, 7, 30, 0, time.UTC)
	next, err := NextRun("*/15 * * * *", base)
	if err != nil || next.Minute() != 15 || next.Hour() != 10 || !next.After(base) {
		t.Fatalf("next = %v err=%v", next, err)
	}
	next, err = NextRun("0 3 * * 1", base)
	if err != nil || next.Hour() != 3 || next.Weekday() != time.Monday {
		t.Fatalf("weekly = %v err=%v", next, err)
	}
	if _, err := NextRun("bad", base); err == nil {
		t.Fatal("expected invalid cron error")
	}
	raw := testutil.MigratedSQLite(t)
	engine := NewEngine(EngineOptions{DB: raw, Logger: testLogger(), PollIntervalMs: 20})
	schedKey := "sched"
	if err := engine.Register(JobDefinition{Type: "sched", DedupeKey: func(map[string]any) *string { return &schedKey }, Run: func(ctx *JobContext) (any, error) { return nil, nil }}); err != nil {
		t.Fatal(err)
	}
	scheduler := NewScheduler(raw, engine, testLogger(), 30_000)
	if err := scheduler.Ensure(ScheduleSpec{JobType: "sched", Cron: "* * * * *"}); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(context.Background(), `UPDATE schedules SET next_run_at = 1 WHERE job_type = 'sched'`); err != nil {
		t.Fatal(err)
	}
	scheduler.Tick()
	var count int
	if err := raw.QueryRow(context.Background(), `SELECT COUNT(*) FROM jobs WHERE type = 'sched' AND status = 'queued'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("scheduled jobs = %d err=%v", count, err)
	}
	ctx := context.Background()
	// Dedupe prevents scheduling a second active job.
	_, _ = raw.Exec(ctx, `UPDATE schedules SET next_run_at = 1 WHERE job_type = 'sched'`)
	scheduler.Tick()
	if err := raw.QueryRow(ctx, `SELECT COUNT(*) FROM jobs WHERE type = 'sched'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("dedupe scheduled = %d err=%v", count, err)
	}
	if err := scheduler.Ensure(ScheduleSpec{JobType: "sched", Cron: "*/5 * * * *"}); err != nil {
		t.Fatal(err)
	}
	var cron string
	if err := raw.QueryRow(ctx, `SELECT cron FROM schedules WHERE job_type = 'sched'`).Scan(&cron); err != nil || cron != "*/5 * * * *" {
		t.Fatalf("cron = %q err=%v", cron, err)
	}
	if err := scheduler.Disable("sched"); err != nil {
		t.Fatal(err)
	}
	if err := scheduler.Enable("sched"); err != nil {
		t.Fatal(err)
	}
}
