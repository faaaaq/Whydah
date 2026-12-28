package server_test

import (
	"context"
	"strings"
	"testing"
)

func TestDashboardJobsAndSeeding(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()
	now := int64(1700000000000)
	if _, err := h.raw.Exec(ctx, `INSERT INTO library_items (id, kind, title, sort_title, added_at, updated_at) VALUES ('dash1', 'movie', 'Dash Movie', 'dash movie', ?, ?)`, now, now); err != nil {
		t.Fatalf("insert item: %v", err)
	}
	if _, err := h.raw.Exec(ctx, `INSERT INTO activity (id, at, level, category, title, message) VALUES ('act1', ?, 'info', 'test', 'Hello', 'World')`, now); err != nil {
		t.Fatalf("insert activity: %v", err)
	}

	dash := h.call("GET", "/api/v1/dashboard", nil, s, nil)
	if dash.status != 200 {
		t.Fatalf("dashboard = %d %s", dash.status, dash.rawBody)
	}
	counts, _ := dash.body["counts"].(map[string]any)
	if counts == nil || counts["movie"].(float64) != 1 {
		t.Fatalf("dashboard counts = %v", counts)
	}
	if dash.body["vpn"] == nil || dash.body["jobs"] == nil {
		t.Fatalf("dashboard missing jobs/vpn: %s", dash.rawBody)
	}

	// Jobs lifecycle.
	enqueued := h.call("POST", "/api/v1/system/jobs", map[string]any{"type": "test.job", "payload": map[string]any{"x": 1}}, s, nil)
	if enqueued.status != 200 {
		t.Fatalf("enqueue = %d %s", enqueued.status, enqueued.rawBody)
	}
	jobID, _ := enqueued.body["id"].(string)
	if jobID == "" {
		t.Fatalf("job id missing: %s", enqueued.rawBody)
	}
	jobsRes := h.call("GET", "/api/v1/system/jobs", nil, s, nil)
	if jobsRes.status != 200 || !strings.Contains(string(jobsRes.rawBody), jobID) {
		t.Fatalf("list jobs = %d %s", jobsRes.status, jobsRes.rawBody)
	}
	stats, _ := jobsRes.body["stats"].(map[string]any)
	if stats == nil || stats["queued"].(float64) != 1 {
		t.Fatalf("job stats = %v", stats)
	}

	feed := h.call("GET", "/api/v1/system/activity-feed", nil, s, nil)
	if feed.status != 200 {
		t.Fatalf("activity feed = %d %s", feed.status, feed.rawBody)
	}
	if _, present := feed.body["active"]; !present {
		t.Fatalf("feed missing active: %s", feed.rawBody)
	}
	if _, present := feed.body["now"]; !present {
		t.Fatalf("feed missing now: %s", feed.rawBody)
	}

	cancelled := h.call("DELETE", "/api/v1/system/jobs/"+jobID, nil, s, nil)
	if cancelled.status != 200 || cancelled.body["cancelled"] != true {
		t.Fatalf("cancel = %d %s", cancelled.status, cancelled.rawBody)
	}
	again := h.call("DELETE", "/api/v1/system/jobs/"+jobID, nil, s, nil)
	if again.body["cancelled"] != false {
		t.Fatalf("second cancel = %s", again.rawBody)
	}

	// Failed job acknowledge.
	if _, err := h.raw.Exec(ctx, `INSERT INTO jobs (id, type, category, priority, status, attempts, max_attempts, timeout_ms, resources, run_at, error) VALUES ('failed1', 'test.job', 'user', 8, 'failed', 1, 3, 300000, '[]', ?, 'boom')`, now); err != nil {
		t.Fatalf("insert failed job: %v", err)
	}
	ack := h.call("POST", "/api/v1/system/jobs/acknowledge", map[string]any{"ids": []string{"failed1"}}, s, nil)
	if ack.status != 200 {
		t.Fatalf("acknowledge = %d %s", ack.status, ack.rawBody)
	}
	var acknowledgedAt *int64
	if err := h.raw.QueryRow(ctx, `SELECT acknowledged_at FROM jobs WHERE id = 'failed1'`).Scan(&acknowledgedAt); err != nil || acknowledgedAt == nil {
		t.Fatalf("acknowledged_at = %v err=%v", acknowledgedAt, err)
	}

	// Seeding evaluate mirrors app.test.ts cases.
	public := h.call("POST", "/api/v1/seeding/evaluate", map[string]any{"infoHash": "a", "ratio": 0, "seedingTimeHours": 0, "isPrivate": false}, s, nil)
	if public.status != 200 || public.body["satisfied"] != true {
		t.Fatalf("public evaluate = %d %s", public.status, public.rawBody)
	}
	policy, _ := public.body["policy"].(map[string]any)
	if policy == nil || policy["name"] != "Public trackers - pause on completion" {
		t.Fatalf("public policy = %v", policy)
	}
	privateLow := h.call("POST", "/api/v1/seeding/evaluate", map[string]any{"infoHash": "b", "ratio": 0.5, "seedingTimeHours": 10, "isPrivate": true}, s, nil)
	if privateLow.body["satisfied"] != false {
		t.Fatalf("private low = %s", privateLow.rawBody)
	}
	privateHigh := h.call("POST", "/api/v1/seeding/evaluate", map[string]any{"infoHash": "b", "ratio": 0.5, "seedingTimeHours": 72, "isPrivate": true}, s, nil)
	if privateHigh.body["satisfied"] != true {
		t.Fatalf("private high = %s", privateHigh.rawBody)
	}

	// Metadata health.
	mh := h.call("GET", "/api/v1/system/metadata/health", nil, s, nil)
	if mh.status != 200 {
		t.Fatalf("metadata health = %d %s", mh.status, mh.rawBody)
	}
	cache, _ := mh.body["cache"].(map[string]any)
	if cache == nil || cache["entries"] == nil {
		t.Fatalf("metadata cache = %v", cache)
	}
}
