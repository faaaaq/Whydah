package server_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/faaaaq/whydah/internal/auth"
)

func TestPlaybackRoutesAndStats(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()
	now := time.Now().UnixMilli()
	old := now - 40*86_400_000
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO media_server_connections (id, provider, name, url, created_at) VALUES ('c1', 'plex', 'Plex Home', 'http://plex', 1)`); err != nil {
		t.Fatalf("insert connection: %v", err)
	}
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO library_items (id, kind, title, sort_title, year, status, monitored, images, tags, genres, studios, runtime_ms, added_at, updated_at)
		 VALUES ('lib1', 'movie', 'Movie', 'movie', 2020, 'released', 1, '[{"type":"poster","url":"http://img/movie.jpg"}]', '[]', '[]', '[]', 7200000, 1, 1),
		        ('lib2', 'series', 'Show', 'show', 2021, 'released', 1, '[{"type":"poster","url":"http://img/show.jpg"}]', '[]', '[]', '[]', NULL, 1, 1)`); err != nil {
		t.Fatalf("insert items: %v", err)
	}
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO episodes (id, item_id, season_number, episode_number, title, monitored, has_file) VALUES ('ep1', 'lib2', 2, 3, 'Episode Three', 1, 1)`); err != nil {
		t.Fatalf("insert episode: %v", err)
	}
	var adminID string
	if err := h.raw.QueryRow(ctx, `SELECT id FROM users WHERE username = 'admin'`).Scan(&adminID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO watch_history (id, connection_id, provider_user, item_id, episode_id, provider_item_id, watched_at, completed, user_id, position_ms, duration_ms, state, last_seen_at, season_number, episode_number, session_json)
		 VALUES ('w1', 'c1', 'ignored-user', 'lib1', NULL, 'p1', ?, 0, ?, 60000, 120000, 'playing', ?, NULL, NULL, '{"player":"tv"}'),
		        ('w2', 'c1', 'plexuser', 'lib2', 'ep1', 'p2', ?, 1, NULL, NULL, 180000, 'completed', NULL, 1, 1, NULL),
		        ('w3', 'c1', NULL, 'lib1', NULL, 'p3', ?, 1, ?, NULL, NULL, 'completed', ?, NULL, NULL, NULL)`,
		now-1000, adminID, now-1000, now-5000, old, adminID, old); err != nil {
		t.Fatalf("insert watch history: %v", err)
	}

	listed := h.call("GET", "/api/v1/playback", nil, s, nil)
	if listed.status != 200 || listed.body["now"] == nil {
		t.Fatalf("list playback = %d %s", listed.status, listed.rawBody)
	}
	nowPlaying, _ := listed.body["nowPlaying"].([]any)
	if len(nowPlaying) != 1 {
		t.Fatalf("now playing = %s", listed.rawBody)
	}
	playing, _ := nowPlaying[0].(map[string]any)
	if playing["id"] != "w1" || playing["user"] != "admin" || playing["state"] != "playing" ||
		playing["positionMs"].(float64) != 60000 || playing["durationMs"].(float64) != 120000 ||
		playing["lastSeenAt"].(float64) != float64(now-1000) || playing["watchedAt"].(float64) != float64(now-1000) ||
		playing["connection"] != "Plex Home" || playing["itemId"] != "lib1" || playing["title"] != "Movie" ||
		playing["kind"] != "movie" || playing["poster"] != "http://img/movie.jpg" ||
		playing["seasonNumber"] != nil || playing["episodeNumber"] != nil || playing["episodeTitle"] != nil {
		t.Fatalf("now playing row = %v", playing)
	}
	session, _ := playing["session"].(map[string]any)
	if session == nil || session["player"] != "tv" {
		t.Fatalf("playing session = %v", playing["session"])
	}
	recent, _ := listed.body["recent"].([]any)
	if len(recent) != 2 {
		t.Fatalf("recent = %s", listed.rawBody)
	}
	firstRecent, _ := recent[0].(map[string]any)
	secondRecent, _ := recent[1].(map[string]any)
	if firstRecent["id"] != "w2" || firstRecent["user"] != "plexuser" || firstRecent["state"] != "completed" ||
		firstRecent["positionMs"] != nil || firstRecent["durationMs"].(float64) != 180000 ||
		firstRecent["lastSeenAt"].(float64) != float64(now-5000) || firstRecent["watchedAt"].(float64) != float64(now-5000) ||
		firstRecent["itemId"] != "lib2" || firstRecent["title"] != "Show" || firstRecent["kind"] != "series" ||
		firstRecent["poster"] != "http://img/show.jpg" || firstRecent["seasonNumber"].(float64) != 2 ||
		firstRecent["episodeNumber"].(float64) != 3 || firstRecent["episodeTitle"] != "Episode Three" ||
		firstRecent["connection"] != "Plex Home" || firstRecent["session"] != nil {
		t.Fatalf("first recent = %v", firstRecent)
	}
	if secondRecent["id"] != "w3" || secondRecent["user"] != "admin" || secondRecent["lastSeenAt"].(float64) != float64(old) ||
		secondRecent["seasonNumber"] != nil || secondRecent["episodeTitle"] != nil {
		t.Fatalf("second recent = %v", secondRecent)
	}
	users, _ := listed.body["users"].([]any)
	if len(users) != 2 {
		t.Fatalf("playback users = %s", listed.rawBody)
	}
	for _, entry := range users {
		row, _ := entry.(map[string]any)
		if row["name"] == "admin" && (row["plays"].(float64) != 1 || row["lastAt"].(float64) != float64(old)) {
			t.Fatalf("admin playback user = %v", row)
		}
		if row["name"] == "plexuser" && (row["plays"].(float64) != 1 || row["lastAt"].(float64) != float64(now-5000)) {
			t.Fatalf("plexuser playback user = %v", row)
		}
	}

	filtered := h.call("GET", "/api/v1/playback?user=admin&limit=1", nil, s, nil)
	if filtered.status != 200 {
		t.Fatalf("filtered playback = %d %s", filtered.status, filtered.rawBody)
	}
	filteredRecent, _ := filtered.body["recent"].([]any)
	if len(filteredRecent) != 1 || filteredRecent[0].(map[string]any)["id"] != "w3" {
		t.Fatalf("filtered recent = %s", filtered.rawBody)
	}
	filteredUsers, _ := filtered.body["users"].([]any)
	if len(filteredUsers) != 1 || filteredUsers[0].(map[string]any)["name"] != "admin" {
		t.Fatalf("filtered users = %s", filtered.rawBody)
	}
	for _, query := range []string{"0", "501", "abc"} {
		bad := h.call("GET", "/api/v1/playback?limit="+query, nil, s, nil)
		if bad.status != 400 || errCode(bad.body) != "validation_error" {
			t.Fatalf("bad playback limit %s = %d %s", query, bad.status, bad.rawBody)
		}
	}

	// Stats without a range.
	stats := h.call("GET", "/api/v1/playback/stats", nil, s, nil)
	if stats.status != 200 || stats.body["rangeDays"] != nil {
		t.Fatalf("playback stats = %d %s", stats.status, stats.rawBody)
	}
	totals, _ := stats.body["totals"].(map[string]any)
	if totals["plays"].(float64) != 2 || totals["minutes"].(float64) != 123 ||
		totals["users"].(float64) != 2 || totals["titles"].(float64) != 2 ||
		totals["durationCoverage"].(float64) != 100 {
		t.Fatalf("stats totals = %v", totals)
	}
	usersStats, _ := stats.body["users"].([]any)
	if len(usersStats) != 2 || usersStats[0].(map[string]any)["name"] != "admin" ||
		usersStats[0].(map[string]any)["minutes"].(float64) != 120 || usersStats[0].(map[string]any)["titles"].(float64) != 1 ||
		usersStats[1].(map[string]any)["name"] != "plexuser" || usersStats[1].(map[string]any)["minutes"].(float64) != 3 {
		t.Fatalf("stats users = %s", stats.rawBody)
	}
	librariesStats, _ := stats.body["libraries"].([]any)
	if len(librariesStats) != 2 {
		t.Fatalf("stats libraries = %s", stats.rawBody)
	}
	topStats, _ := stats.body["top"].([]any)
	if len(topStats) != 2 || topStats[0].(map[string]any)["itemId"] != "lib1" ||
		topStats[0].(map[string]any)["minutes"].(float64) != 120 ||
		topStats[0].(map[string]any)["poster"] != "http://img/movie.jpg" ||
		topStats[1].(map[string]any)["itemId"] != "lib2" || topStats[1].(map[string]any)["minutes"].(float64) != 3 {
		t.Fatalf("stats top = %s", stats.rawBody)
	}
	daily, _ := stats.body["daily"].([]any)
	if len(daily) < 40 {
		t.Fatalf("stats daily len = %d", len(daily))
	}
	foundOldDay := false
	for _, entry := range daily {
		row, _ := entry.(map[string]any)
		if row["date"] == time.UnixMilli(old).UTC().Format("2006-01-02") {
			if row["plays"].(float64) != 1 || row["minutes"].(float64) != 120 {
				t.Fatalf("old day entry = %v", row)
			}
			foundOldDay = true
		}
	}
	if !foundOldDay {
		t.Fatalf("old day missing from daily: %s", stats.rawBody)
	}
	// Stats with a 30 day range excludes the 40-day-old play.
	rangeStats := h.call("GET", "/api/v1/playback/stats?days=30", nil, s, nil)
	if rangeStats.status != 200 || rangeStats.body["rangeDays"].(float64) != 30 {
		t.Fatalf("ranged stats = %d %s", rangeStats.status, rangeStats.rawBody)
	}
	rangedTotals, _ := rangeStats.body["totals"].(map[string]any)
	if rangedTotals["plays"].(float64) != 1 || rangedTotals["minutes"].(float64) != 3 ||
		rangedTotals["users"].(float64) != 1 || rangedTotals["titles"].(float64) != 1 {
		t.Fatalf("ranged totals = %v", rangedTotals)
	}
	rangedDaily, _ := rangeStats.body["daily"].([]any)
	if len(rangedDaily) != 31 {
		t.Fatalf("ranged daily len = %d", len(rangedDaily))
	}
	for _, query := range []string{"0", "3651", "1.5", "abc"} {
		bad := h.call("GET", "/api/v1/playback/stats?days="+query, nil, s, nil)
		if bad.status != 400 || errCode(bad.body) != "validation_error" {
			t.Fatalf("bad playback days %s = %d %s", query, bad.status, bad.rawBody)
		}
	}

	// Library playback watchers.
	moviePlayback := h.call("GET", "/api/v1/library/lib1/playback", nil, s, nil)
	if moviePlayback.status != 200 {
		t.Fatalf("movie playback = %d %s", moviePlayback.status, moviePlayback.rawBody)
	}
	watchers, _ := moviePlayback.body["watchers"].([]any)
	if len(watchers) != 1 || watchers[0].(map[string]any)["user"] != "admin" ||
		watchers[0].(map[string]any)["plays"].(float64) != 1 ||
		watchers[0].(map[string]any)["episodes"].(float64) != 0 ||
		watchers[0].(map[string]any)["lastAt"].(float64) != float64(old) {
		t.Fatalf("movie watchers = %s", moviePlayback.rawBody)
	}
	showPlayback := h.call("GET", "/api/v1/library/lib2/playback", nil, s, nil)
	showWatchers, _ := showPlayback.body["watchers"].([]any)
	if showPlayback.status != 200 || len(showWatchers) != 1 ||
		showWatchers[0].(map[string]any)["user"] != "plexuser" ||
		showWatchers[0].(map[string]any)["episodes"].(float64) != 1 ||
		showWatchers[0].(map[string]any)["lastAt"].(float64) != float64(now-5000) {
		t.Fatalf("show watchers = %s", showPlayback.rawBody)
	}

	// Admin role required; full-scope user still forbidden.
	if _, err := h.auth.CreateUser(ctx, auth.CreateUserInput{Username: "worker", Password: "password123", Role: auth.RoleUser, AccessScope: auth.ScopeFull}); err != nil {
		t.Fatalf("create worker: %v", err)
	}
	worker := loginAs(t, h, "worker", "password123")
	for _, path := range []string{"/api/v1/playback", "/api/v1/playback/stats", "/api/v1/library/lib1/playback"} {
		res := h.call("GET", path, nil, worker, nil)
		if res.status != 403 {
			t.Fatalf("worker GET %s = %d %s", path, res.status, res.rawBody)
		}
	}
}

func TestPlaybackModuleDisabled(t *testing.T) {
	h := newHarnessWithOverrides(t, map[string]bool{"playback": false})
	s := h.setupAdmin()
	for _, path := range []string{"/api/v1/playback", "/api/v1/playback/stats", "/api/v1/library/x/playback"} {
		res := h.call("GET", path, nil, s, nil)
		if res.status != 400 || errCode(res.body) != "bad_request" ||
			errMessage(res.body) != "Playback tracking is disabled in this deployment" {
			t.Fatalf("disabled playback %s = %d %s", path, res.status, res.rawBody)
		}
	}
}

func TestAutomationNotificationsAndStorage(t *testing.T) {
	var hookMu sync.Mutex
	hookBodies := [][]byte{}
	hookHeaders := []http.Header{}
	hookServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		hookMu.Lock()
		hookBodies = append(hookBodies, body)
		hookHeaders = append(hookHeaders, r.Header.Clone())
		hookMu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer hookServer.Close()

	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()

	catalog := h.call("GET", "/api/v1/automation/catalog", nil, s, nil)
	triggers, _ := catalog.body["triggers"].([]any)
	actions, _ := catalog.body["actions"].([]any)
	if catalog.status != 200 || len(triggers) != 15 || len(actions) != 11 {
		t.Fatalf("automation catalog = %d %s", catalog.status, catalog.rawBody)
	}
	firstTrigger, _ := triggers[0].(map[string]any)
	if firstTrigger["type"] != "movie.added" || firstTrigger["label"] != "Movie added" || firstTrigger["description"] != "A movie was added to the library" {
		t.Fatalf("first trigger = %v", firstTrigger)
	}
	notifyAction := actions[8].(map[string]any)
	if notifyAction["type"] != "notify" || notifyAction["label"] != "Send notification" {
		t.Fatalf("notify action catalog = %v", notifyAction)
	}
	rules := h.call("GET", "/api/v1/automation/rules", nil, s, nil)
	if rules.status != 200 || strings.TrimSpace(string(rules.rawBody)) != "[]" {
		t.Fatalf("empty automation rules = %d %s", rules.status, rules.rawBody)
	}

	// Validation.
	badRuleCases := []map[string]any{
		{"triggerType": "test", "actions": []any{}},
		{"name": "X", "actions": []any{}},
		{"name": "X", "triggerType": "test", "conditions": map[string]any{"type": "condition", "field": "x", "operator": "nope", "value": 1}},
		{"name": "X", "triggerType": "test", "conditions": map[string]any{"type": "wat"}},
		{"name": "X", "triggerType": "test", "actions": map[string]any{"type": "notify"}},
		{"name": "X", "triggerType": "test", "actions": []any{map[string]any{"type": 1}}},
	}
	for i, payload := range badRuleCases {
		res := h.call("POST", "/api/v1/automation/rules", payload, s, nil)
		if res.status != 400 || errCode(res.body) != "validation_error" {
			t.Fatalf("bad rule case %d = %d %s", i, res.status, res.rawBody)
		}
	}

	// Save a rule with a condition group and actions.
	savedRule := h.call("POST", "/api/v1/automation/rules", map[string]any{
		"name": "Rule A", "triggerType": "manual.test",
		"conditions": map[string]any{"type": "group", "logic": "and", "children": []any{
			map[string]any{"type": "condition", "field": "value", "operator": "greaterThan", "value": 5},
			map[string]any{"type": "group", "logic": "or", "negate": true, "children": []any{
				map[string]any{"type": "condition", "field": "kind", "operator": "is", "value": "movie"},
			}},
		}},
		"actions": []any{
			map[string]any{"type": "notify", "params": map[string]any{"title": "Hello", "message": "World"}},
			map[string]any{"type": "applyTag", "params": map[string]any{"tag": "auto"}},
		},
		"enabled": true, "dryRun": false,
	}, s, nil)
	if savedRule.status != 200 {
		t.Fatalf("save rule = %d %s", savedRule.status, savedRule.rawBody)
	}
	ruleID, _ := savedRule.body["id"].(string)
	if ruleID == "" {
		t.Fatalf("rule id missing: %s", savedRule.rawBody)
	}
	listedRules := h.call("GET", "/api/v1/automation/rules", nil, s, nil)
	ruleRows, _ := listedRules.body2()
	if listedRules.status != 200 || len(ruleRows) != 1 {
		t.Fatalf("listed rules = %d %s", listedRules.status, listedRules.rawBody)
	}
	ruleRow, _ := ruleRows[0].(map[string]any)
	if ruleRow["id"] != ruleID || ruleRow["name"] != "Rule A" || ruleRow["triggerType"] != "manual.test" ||
		ruleRow["enabled"] != true || ruleRow["dryRun"] != false || ruleRow["lastRunAt"] != nil {
		t.Fatalf("rule row = %v", ruleRow)
	}
	conditions, _ := ruleRow["conditions"].(map[string]any)
	if conditions == nil || conditions["type"] != "group" || conditions["logic"] != "and" {
		t.Fatalf("rule conditions = %v", ruleRow["conditions"])
	}
	ruleActions, _ := ruleRow["actions"].([]any)
	if len(ruleActions) != 2 || ruleActions[0].(map[string]any)["type"] != "notify" {
		t.Fatalf("rule actions = %v", ruleRow["actions"])
	}

	// Dry-run test route.
	testMatch := h.call("POST", "/api/v1/automation/rules/"+ruleID+"/test", map[string]any{
		"context": map[string]any{"value": 10, "kind": "series"},
	}, s, nil)
	if testMatch.status != 200 || testMatch.body["matched"] != true {
		t.Fatalf("test matching rule = %d %s", testMatch.status, testMatch.rawBody)
	}
	executed, _ := testMatch.body["executed"].([]any)
	skipped, _ := testMatch.body["skipped"].([]any)
	if len(executed) != 0 || len(skipped) != 2 {
		t.Fatalf("dry-run result = %s", testMatch.rawBody)
	}
	if !strings.HasPrefix(skipped[0].(string), "notify {") || !strings.HasPrefix(skipped[1].(string), "applyTag {") {
		t.Fatalf("dry-run skipped labels = %v", skipped)
	}
	var activityTitle, activityMessage, activityLevel, activityCategory string
	if err := h.raw.QueryRow(ctx, `SELECT title, message, level, category FROM activity WHERE category = 'automation'`).Scan(&activityTitle, &activityMessage, &activityLevel, &activityCategory); err != nil {
		t.Fatalf("read automation activity: %v", err)
	}
	if activityTitle != "[dry run] Rule A" || activityMessage != "triggered by manual.test; executed: none" || activityLevel != "warn" {
		t.Fatalf("automation activity = %s / %s / %s", activityTitle, activityMessage, activityLevel)
	}
	var lastRunAt *int64
	if err := h.raw.QueryRow(ctx, `SELECT last_run_at FROM automation_rules WHERE id = ?`, ruleID).Scan(&lastRunAt); err != nil || lastRunAt == nil {
		t.Fatalf("last_run_at = %v err=%v", lastRunAt, err)
	}
	// Non-matching context returns early without another activity row.
	testNoMatch := h.call("POST", "/api/v1/automation/rules/"+ruleID+"/test", map[string]any{
		"context": map[string]any{"value": 1, "kind": "series"},
	}, s, nil)
	if testNoMatch.status != 200 || testNoMatch.body["matched"] != false {
		t.Fatalf("test non-matching rule = %d %s", testNoMatch.status, testNoMatch.rawBody)
	}
	var activityCount int
	if err := h.raw.QueryRow(ctx, `SELECT COUNT(*) FROM activity WHERE category = 'automation'`).Scan(&activityCount); err != nil || activityCount != 1 {
		t.Fatalf("automation activity count = %d err=%v", activityCount, err)
	}
	missingRule := h.call("POST", "/api/v1/automation/rules/nope/test", map[string]any{}, s, nil)
	if missingRule.status != 200 || missingRule.body["error"] != "Rule not found" {
		t.Fatalf("test missing rule = %d %s", missingRule.status, missingRule.rawBody)
	}
	badContext := h.call("POST", "/api/v1/automation/rules/"+ruleID+"/test", map[string]any{"context": "no"}, s, nil)
	if badContext.status != 400 || errCode(badContext.body) != "validation_error" {
		t.Fatalf("bad rule test context = %d %s", badContext.status, badContext.rawBody)
	}

	// Global notification provider and test delivery.
	notifySave := h.call("POST", "/api/v1/notifications", map[string]any{
		"kind": "webhook", "name": "My Hook", "settings": map[string]any{"url": hookServer.URL, "secret": "s3cret"},
	}, s, nil)
	if notifySave.status != 200 {
		t.Fatalf("save notification = %d %s", notifySave.status, notifySave.rawBody)
	}
	providerID, _ := notifySave.body["id"].(string)
	var settingsEnc string
	if err := h.raw.QueryRow(ctx, `SELECT settings_enc FROM notification_providers WHERE id = ?`, providerID).Scan(&settingsEnc); err != nil {
		t.Fatalf("read notification settings_enc: %v", err)
	}
	if strings.Contains(settingsEnc, "s3cret") || strings.Contains(settingsEnc, hookServer.URL) {
		t.Fatalf("notification settings stored in plaintext: %s", settingsEnc)
	}
	decryptedSettings := map[string]any{}
	if err := json.Unmarshal([]byte(mustDecrypt(t, h, settingsEnc)), &decryptedSettings); err != nil ||
		decryptedSettings["url"] != hookServer.URL || decryptedSettings["secret"] != "s3cret" {
		t.Fatalf("notification settings decrypt = %v err=%v", decryptedSettings, err)
	}
	notificationsList := h.call("GET", "/api/v1/notifications", nil, s, nil)
	notificationRows, _ := notificationsList.body2()
	if notificationsList.status != 200 || len(notificationRows) != 1 {
		t.Fatalf("list notifications = %d %s", notificationsList.status, notificationsList.rawBody)
	}
	notificationRow, _ := notificationRows[0].(map[string]any)
	if notificationRow["id"] != providerID || notificationRow["kind"] != "webhook" || notificationRow["name"] != "My Hook" ||
		notificationRow["enabled"] != true || notificationRow["hasSettings"] != true {
		t.Fatalf("notification row = %v", notificationRow)
	}
	if strings.Contains(string(notificationsList.rawBody), "s3cret") {
		t.Fatalf("notification list leaked settings: %s", notificationsList.rawBody)
	}
	testNotification := h.call("POST", "/api/v1/notifications/"+providerID+"/test", nil, s, nil)
	if testNotification.status != 200 || testNotification.body["ok"] != true {
		t.Fatalf("test notification = %d %s", testNotification.status, testNotification.rawBody)
	}
	hookMu.Lock()
	if len(hookBodies) != 1 {
		hookMu.Unlock()
		t.Fatalf("webhook calls = %d", len(hookBodies))
	}
	deliveredBody := append([]byte{}, hookBodies[0]...)
	deliveredHeader := hookHeaders[0]
	hookMu.Unlock()
	var delivered map[string]any
	if err := json.Unmarshal(deliveredBody, &delivered); err != nil ||
		delivered["title"] != "Whydah test notification" || delivered["message"] != "If you can read this, notifications are working." ||
		delivered["level"] != "success" {
		t.Fatalf("webhook body = %s err=%v", deliveredBody, err)
	}
	mac := hmac.New(sha256.New, []byte("s3cret"))
	_, _ = mac.Write(deliveredBody)
	if deliveredHeader.Get("x-whydah-signature") != hex.EncodeToString(mac.Sum(nil)) {
		t.Fatalf("webhook signature = %q body=%s", deliveredHeader.Get("x-whydah-signature"), deliveredBody)
	}
	missingProviderTest := h.call("POST", "/api/v1/notifications/nope/test", nil, s, nil)
	if missingProviderTest.status != 200 || missingProviderTest.body["ok"] != true {
		t.Fatalf("missing provider test = %d %s", missingProviderTest.status, missingProviderTest.rawBody)
	}
	badNotify := h.call("POST", "/api/v1/notifications", map[string]any{"kind": "nope", "name": "X", "settings": map[string]any{}}, s, nil)
	if badNotify.status != 400 || errCode(badNotify.body) != "validation_error" {
		t.Fatalf("bad notification kind = %d %s", badNotify.status, badNotify.rawBody)
	}
	badNotifySettings := h.call("POST", "/api/v1/notifications", map[string]any{"kind": "webhook", "name": "X"}, s, nil)
	if badNotifySettings.status != 400 || errCode(badNotifySettings.body) != "validation_error" {
		t.Fatalf("bad notification settings = %d %s", badNotifySettings.status, badNotifySettings.rawBody)
	}

	// Notification rules and event-triggered automation -> notification delivery.
	notifyRule := h.call("POST", "/api/v1/notifications/rules", map[string]any{
		"name": "Hook Rule", "triggerType": "automation", "providerIds": []any{providerID}, "enabled": true,
	}, s, nil)
	if notifyRule.status != 200 {
		t.Fatalf("save notification rule = %d %s", notifyRule.status, notifyRule.rawBody)
	}
	notifyRuleID, _ := notifyRule.body["id"].(string)
	notifyRules := h.call("GET", "/api/v1/notifications/rules", nil, s, nil)
	notifyRuleRows, _ := notifyRules.body2()
	if notifyRules.status != 200 || len(notifyRuleRows) != 1 {
		t.Fatalf("list notification rules = %d %s", notifyRules.status, notifyRules.rawBody)
	}
	notifyRuleRaw, _ := notifyRuleRows[0].(map[string]any)
	if notifyRuleRaw["id"] != notifyRuleID || notifyRuleRaw["name"] != "Hook Rule" || notifyRuleRaw["trigger_type"] != "automation" ||
		notifyRuleRaw["provider_ids"] != `["`+providerID+`"]` || notifyRuleRaw["enabled"].(float64) != 1 {
		t.Fatalf("notification rule row = %v", notifyRuleRaw)
	}

	eventRule := h.call("POST", "/api/v1/automation/rules", map[string]any{
		"name": "Event Notify", "triggerType": "indexer.unavailable",
		"actions": []any{map[string]any{"type": "notify", "params": map[string]any{"title": "Auto Title", "message": "Auto Message"}}},
	}, s, nil)
	if eventRule.status != 200 {
		t.Fatalf("save event rule = %d %s", eventRule.status, eventRule.rawBody)
	}
	eventRuleID, _ := eventRule.body["id"].(string)
	// A failing indexer test emits indexer.unavailable, which runs the rule and
	// dispatches the automation notification rule's webhook.
	failingIndexer := h.call("POST", "/api/v1/indexers", map[string]any{
		"name": "Bad", "kind": "torznab", "baseUrl": "http://127.0.0.1:1",
	}, s, nil)
	if failingIndexer.status != 200 {
		t.Fatalf("save failing indexer = %d %s", failingIndexer.status, failingIndexer.rawBody)
	}
	indexerID, _ := failingIndexer.body["id"].(string)
	_ = h.call("POST", "/api/v1/indexers/"+indexerID+"/test", nil, s, nil)
	hookMu.Lock()
	gotHookBodies := append([][]byte{}, hookBodies...)
	hookMu.Unlock()
	if len(gotHookBodies) != 2 {
		t.Fatalf("automation webhook delivery count = %d", len(gotHookBodies))
	}
	var autoMessage map[string]any
	if err := json.Unmarshal(gotHookBodies[1], &autoMessage); err != nil ||
		autoMessage["title"] != "Auto Title" || autoMessage["message"] != "Auto Message" {
		t.Fatalf("automation webhook body = %s err=%v", gotHookBodies[1], err)
	}
	var eventActivityTitle, eventActivityMessage string
	if err := h.raw.QueryRow(ctx, `SELECT title, message FROM activity WHERE category = 'automation' AND title = 'Event Notify' ORDER BY at DESC, rowid DESC LIMIT 1`).Scan(&eventActivityTitle, &eventActivityMessage); err != nil ||
		eventActivityMessage != `triggered by indexer.unavailable; executed: notify {"message":"Auto Message","title":"Auto Title"}` {
		t.Fatalf("event automation activity = %q / %q err=%v", eventActivityTitle, eventActivityMessage, err)
	}
	// Deleting rules/providers.
	if res := h.call("DELETE", "/api/v1/automation/rules/"+eventRuleID, nil, s, nil); res.status != 200 || res.body["ok"] != true {
		t.Fatalf("delete automation rule = %d %s", res.status, res.rawBody)
	}
	if res := h.call("DELETE", "/api/v1/notifications/rules/"+notifyRuleID, nil, s, nil); res.status != 200 || res.body["ok"] != true {
		t.Fatalf("delete notification rule = %d %s", res.status, res.rawBody)
	}
	if res := h.call("DELETE", "/api/v1/notifications/"+providerID, nil, s, nil); res.status != 200 || res.body["ok"] != true {
		t.Fatalf("delete notification = %d %s", res.status, res.rawBody)
	}
	emptyNotifications := h.call("GET", "/api/v1/notifications", nil, s, nil)
	if emptyNotifications.status != 200 || strings.TrimSpace(string(emptyNotifications.rawBody)) != "[]" {
		t.Fatalf("notifications after delete = %d %s", emptyNotifications.status, emptyNotifications.rawBody)
	}

	// Personal notification channels.
	if _, err := h.auth.CreateUser(ctx, auth.CreateUserInput{Username: "worker", Password: "password123", Role: auth.RoleUser, AccessScope: auth.ScopeFull}); err != nil {
		t.Fatalf("create worker: %v", err)
	}
	worker := loginAs(t, h, "worker", "password123")
	myList := h.call("GET", "/api/v1/me/notifications", nil, worker, nil)
	if myList.status != 200 || strings.TrimSpace(string(myList.rawBody)) != "[]" {
		t.Fatalf("my notifications empty = %d %s", myList.status, myList.rawBody)
	}
	badKind := h.call("POST", "/api/v1/me/notifications", map[string]any{
		"kind": "email", "settings": map[string]any{"webhookUrl": "https://discord.com/api/webhooks/1/x"},
	}, worker, nil)
	if badKind.status != 400 || errCode(badKind.body) != "validation_error" {
		t.Fatalf("bad personal kind = %d %s", badKind.status, badKind.rawBody)
	}
	badWebhook := h.call("POST", "/api/v1/me/notifications", map[string]any{
		"settings": map[string]any{"webhookUrl": "http://discord.com/api/webhooks/1/x"},
	}, worker, nil)
	if badWebhook.status != 400 || errMessage(badWebhook.body) != "Personal notifications require a Discord webhook URL (https://discord.com/api/webhooks/.)" {
		t.Fatalf("bad personal webhook = %d %s", badWebhook.status, badWebhook.rawBody)
	}
	badDiscordID := h.call("POST", "/api/v1/me/notifications", map[string]any{
		"settings": map[string]any{"webhookUrl": "https://discord.com/api/webhooks/1/x", "discordUserId": "1234"},
	}, worker, nil)
	if badDiscordID.status != 400 || errMessage(badDiscordID.body) != "Discord user ID must be numeric" {
		t.Fatalf("bad discord id = %d %s", badDiscordID.status, badDiscordID.rawBody)
	}
	missingWebhook := h.call("POST", "/api/v1/me/notifications", map[string]any{"settings": map[string]any{}}, worker, nil)
	if missingWebhook.status != 400 || errCode(missingWebhook.body) != "validation_error" {
		t.Fatalf("missing webhook = %d %s", missingWebhook.status, missingWebhook.rawBody)
	}
	personal := h.call("POST", "/api/v1/me/notifications", map[string]any{
		"name": "Mine", "settings": map[string]any{
			"webhookUrl": "https://discord.com/api/webhooks/123/abc", "discordUserId": "123-456",
		},
	}, worker, nil)
	if personal.status != 200 {
		t.Fatalf("save personal notification = %d %s", personal.status, personal.rawBody)
	}
	personalID, _ := personal.body["id"].(string)
	if personalID == "" {
		t.Fatalf("personal id missing: %s", personal.rawBody)
	}
	// Saving again updates the same Discord channel.
	again := h.call("POST", "/api/v1/me/notifications", map[string]any{
		"settings": map[string]any{"webhookUrl": "https://discord.com/api/webhooks/123/abc"},
	}, worker, nil)
	if again.status != 200 || again.body["id"] != personalID {
		t.Fatalf("update personal notification = %d %s", again.status, again.rawBody)
	}
	var personalCount int
	if err := h.raw.QueryRow(ctx, `SELECT COUNT(*) FROM notification_providers WHERE kind = 'discord' AND user_id IS NOT NULL`).Scan(&personalCount); err != nil || personalCount != 1 {
		t.Fatalf("personal notification count = %d err=%v", personalCount, err)
	}
	myChannels := h.call("GET", "/api/v1/me/notifications", nil, worker, nil)
	myRows, _ := myChannels.body2()
	if myChannels.status != 200 || len(myRows) != 1 || myRows[0].(map[string]any)["id"] != personalID ||
		myRows[0].(map[string]any)["kind"] != "discord" || myRows[0].(map[string]any)["name"] != "Discord" ||
		myRows[0].(map[string]any)["hasSettings"] != true {
		t.Fatalf("my notifications = %d %s", myChannels.status, myChannels.rawBody)
	}
	missingPersonalTest := h.call("POST", "/api/v1/me/notifications/nope/test", nil, worker, nil)
	if missingPersonalTest.status != 200 || missingPersonalTest.body["ok"] != false ||
		missingPersonalTest.body["error"] != "Notification channel not found" {
		t.Fatalf("missing personal test = %d %s", missingPersonalTest.status, missingPersonalTest.rawBody)
	}
	if res := h.call("DELETE", "/api/v1/me/notifications/"+personalID, nil, worker, nil); res.status != 200 || res.body["ok"] != true {
		t.Fatalf("delete personal notification = %d %s", res.status, res.rawBody)
	}
	afterPersonalDelete := h.call("GET", "/api/v1/me/notifications", nil, worker, nil)
	if afterPersonalDelete.status != 200 || strings.TrimSpace(string(afterPersonalDelete.rawBody)) != "[]" {
		t.Fatalf("my notifications after delete = %d %s", afterPersonalDelete.status, afterPersonalDelete.rawBody)
	}
	// Non-admin mutations are blocked by middleware.
	deniedNotify := h.call("POST", "/api/v1/notifications", map[string]any{
		"kind": "webhook", "name": "X", "settings": map[string]any{"url": hookServer.URL},
	}, worker, nil)
	if deniedNotify.status != 403 || errMessage(deniedNotify.body) != "Your account is read-only" {
		t.Fatalf("worker save notification = %d %s", deniedNotify.status, deniedNotify.rawBody)
	}
	if res := h.call("GET", "/api/v1/notifications", nil, worker, nil); res.status != 200 {
		t.Fatalf("worker list notifications = %d %s", res.status, res.rawBody)
	}

	// Storage routes.
	rootPath := t.TempDir()
	missingRoot := rootPath + "-missing"
	rootCreated := h.call("POST", "/api/v1/config/root-folders", map[string]any{"path": rootPath, "category": "mixed"}, s, nil)
	if rootCreated.status != 200 {
		t.Fatalf("create storage root = %d %s", rootCreated.status, rootCreated.rawBody)
	}
	rootID, _ := rootCreated.body["id"].(string)
	missingCreated := h.call("POST", "/api/v1/config/root-folders", map[string]any{"path": missingRoot, "category": "series"}, s, nil)
	if missingCreated.status != 200 {
		t.Fatalf("create missing root = %d %s", missingCreated.status, missingCreated.rawBody)
	}
	now := time.Now().UnixMilli()
	oldFile := now - 40*86_400_000
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO library_items (id, kind, title, sort_title, status, monitored, root_folder_id, added_at, updated_at)
		 VALUES ('s-lib1', 'movie', 'Storage Movie', 'storage movie', 'released', 1, ?, ?, ?),
		        ('s-lib2', 'series', 'Storage Show', 'storage show', 'released', 1, ?, ?, ?)`, rootID, now, now, rootID, now, now); err != nil {
		t.Fatalf("insert storage items: %v", err)
	}
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO media_files (id, path, size, mtime, item_id, episode_id, quality_json, status, added_at, last_seen_at) VALUES
		 ('sf-movie', ?, 1000, 1, 's-lib1', NULL, '1080p', 'ok', ?, ?),
		 ('sf-old', ?, 4000, 1, 's-lib1', NULL, '1080p', 'ok', ?, ?),
		 ('sf-recent', ?, 3000000, 1, 's-lib2', 'se-stuff', NULL, 'ok', ?, ?),
		 ('sf-dup1', ?, 100, 1, 's-lib2', 'e-dup', '720p', 'ok', ?, ?),
		 ('sf-dup2', ?, 200, 1, 's-lib2', 'e-dup', '720p', 'ok', ?, ?),
		 ('sf-dup3', ?, 500, 1, 's-lib2', 'e-dup2', '720p', 'ok', ?, ?),
		 ('sf-dup4', ?, 500, 1, 's-lib2', 'e-dup2', '720p', 'ok', ?, ?),
		 ('sf-unmapped', ?, 50, 1, NULL, NULL, NULL, 'unmapped', ?, ?),
		 ('sf-missing', ?, 70, 1, NULL, NULL, NULL, 'missing', ?, ?)`,
		rootPath+"/movie.mkv", oldFile, oldFile,
		rootPath+"/old.mkv", oldFile, oldFile,
		rootPath+"/recent.mkv", now-86_400_000, now-86_400_000,
		rootPath+"/dup1.mkv", oldFile, oldFile,
		rootPath+"/dup2.mkv", oldFile, oldFile,
		rootPath+"/dup3.mkv", oldFile, oldFile,
		rootPath+"/dup4.mkv", oldFile, oldFile,
		rootPath+"/unmapped.mkv", oldFile, oldFile,
		rootPath+"/missing.mkv", oldFile, oldFile); err != nil {
		t.Fatalf("insert media files: %v", err)
	}

	overview := h.call("GET", "/api/v1/storage", nil, s, nil)
	if overview.status != 200 {
		t.Fatalf("storage overview = %d %s", overview.status, overview.rawBody)
	}
	overviewRoots, _ := overview.body["roots"].([]any)
	if len(overviewRoots) != 2 {
		t.Fatalf("storage roots = %s", overview.rawBody)
	}
	for _, entry := range overviewRoots {
		root, _ := entry.(map[string]any)
		if root["path"] == rootPath {
			if root["id"] != rootID || root["category"] != "mixed" || root["totalBytes"] == nil ||
				root["freeBytes"] == nil || root["usedBytes"] == nil || root["belowMinimum"] != false ||
				root["error"] != nil || root["libraryBytes"].(float64) != 1000+4000+3000000+100+200+500+500 {
				t.Fatalf("storage root = %v", root)
			}
		} else if root["path"] == missingRoot {
			if root["totalBytes"] != nil || root["freeBytes"] != nil || root["usedBytes"] != nil ||
				root["error"] == nil || root["libraryBytes"].(float64) != 0 {
				t.Fatalf("missing storage root = %v", root)
			}
		}
	}
	byKind, _ := overview.body["byKind"].([]any)
	if len(byKind) != 2 {
		t.Fatalf("storage byKind = %v", overview.body["byKind"])
	}
	kindMap := map[string]map[string]any{}
	for _, entry := range byKind {
		row, _ := entry.(map[string]any)
		kindMap[row["kind"].(string)] = row
	}
	if kindMap["movie"]["bytes"].(float64) != 5000 || kindMap["movie"]["files"].(float64) != 2 ||
		kindMap["series"]["bytes"].(float64) != 3_000_000+100+200+500+500 || kindMap["series"]["files"].(float64) != 5 {
		t.Fatalf("storage byKind rows = %v", kindMap)
	}
	byQuality, _ := overview.body["byQuality"].([]any)
	if len(byQuality) != 3 || byQuality[0].(map[string]any)["quality"] != "unknown" ||
		byQuality[0].(map[string]any)["bytes"].(float64) != 3_000_050 ||
		byQuality[1].(map[string]any)["quality"] != "1080p" ||
		byQuality[1].(map[string]any)["bytes"].(float64) != 5000 ||
		byQuality[2].(map[string]any)["quality"] != "720p" || byQuality[2].(map[string]any)["bytes"].(float64) != 1300 {
		t.Fatalf("storage byQuality = %s", overview.rawBody)
	}
	if overview.body["totalLibraryBytes"].(float64) != 5000+3_001_300 {
		t.Fatalf("storage total = %s", overview.rawBody)
	}

	permissions := h.call("GET", "/api/v1/storage/permissions", nil, s, nil)
	if permissions.status != 200 {
		t.Fatalf("storage permissions = %d %s", permissions.status, permissions.rawBody)
	}
	process, _ := permissions.body["process"].(map[string]any)
	if process == nil || process["platform"] == "" {
		t.Fatalf("storage process = %v", permissions.body["process"])
	}
	permissionRoots, _ := permissions.body["roots"].([]any)
	if len(permissionRoots) != 2 {
		t.Fatalf("permission roots = %s", permissions.rawBody)
	}
	for _, entry := range permissionRoots {
		row, _ := entry.(map[string]any)
		if row["path"] == rootPath {
			mode, _ := row["mode"].(string)
			if row["exists"] != true || row["readable"] != true || row["writable"] != true ||
				row["executable"] != true || len(mode) != 3 {
				t.Fatalf("existing permission root = %v", row)
			}
		} else if row["exists"] != false || row["error"] == nil {
			t.Fatalf("missing permission root = %v", row)
		}
	}

	duplicates := h.call("GET", "/api/v1/storage/duplicates", nil, s, nil)
	if duplicates.status != 200 {
		t.Fatalf("storage duplicates = %d %s", duplicates.status, duplicates.rawBody)
	}
	dupRows, _ := duplicates.body2()
	if len(dupRows) != 2 {
		t.Fatalf("storage duplicates rows = %s", duplicates.rawBody)
	}
	dupByKey := map[string][]any{}
	for _, entry := range dupRows {
		row, _ := entry.(map[string]any)
		files, _ := row["files"].([]any)
		dupByKey[row["key"].(string)] = files
	}
	if len(dupByKey["e-dup"]) != 2 || len(dupByKey["e-dup2"]) != 2 {
		t.Fatalf("duplicate keys = %v", dupByKey)
	}

	forecast := h.call("GET", "/api/v1/storage/forecast", nil, s, nil)
	if forecast.status != 200 {
		t.Fatalf("storage forecast = %d %s", forecast.status, forecast.rawBody)
	}
	forecastRows, _ := forecast.body2()
	if len(forecastRows) != 2 {
		t.Fatalf("forecast rows = %s", forecast.rawBody)
	}
	for _, entry := range forecastRows {
		row, _ := entry.(map[string]any)
		if row["root"] == rootPath {
			growth := row["growthBytesPerDay"].(float64)
			if row["insufficientHistory"] != false || growth < 99000 || growth > 101000 || row["daysUntilFull"] == nil {
				t.Fatalf("forecast root = %v", row)
			}
		} else if row["insufficientHistory"] != false || row["daysUntilFull"] != nil || row["growthBytesPerDay"].(float64) != 0 {
			t.Fatalf("missing forecast root = %v", row)
		}
	}

	cleanup := h.call("GET", "/api/v1/storage/cleanup-preview", nil, s, nil)
	if cleanup.status != 200 {
		t.Fatalf("cleanup preview = %d %s", cleanup.status, cleanup.rawBody)
	}
	unmapped, _ := cleanup.body["unmapped"].([]any)
	missing, _ := cleanup.body["missing"].([]any)
	cleanupDups, _ := cleanup.body["duplicates"].([]any)
	if len(unmapped) != 1 || unmapped[0].(map[string]any)["id"] != "sf-unmapped" ||
		unmapped[0].(map[string]any)["size"].(float64) != 50 ||
		len(missing) != 1 || missing[0].(map[string]any)["id"] != "sf-missing" ||
		len(cleanupDups) != 2 {
		t.Fatalf("cleanup preview = %s", cleanup.rawBody)
	}
	for _, entry := range cleanupDups {
		row, _ := entry.(map[string]any)
		remove := row["remove"].(string)
		if strings.Contains(remove, "dup2.mkv") && row["size"].(float64) != 100 {
			t.Fatalf("cleanup dup e-dup = %v", row)
		}
		if strings.Contains(remove, "dup4.mkv") && row["size"].(float64) != 500 {
			t.Fatalf("cleanup dup e-dup2 = %v", row)
		}
	}
	deniedCleanup := h.call("GET", "/api/v1/storage/cleanup-preview", nil, worker, nil)
	if deniedCleanup.status != 403 {
		t.Fatalf("worker cleanup preview = %d %s", deniedCleanup.status, deniedCleanup.rawBody)
	}
	workerStorage := h.call("GET", "/api/v1/storage", nil, worker, nil)
	if workerStorage.status != 200 {
		t.Fatalf("worker storage = %d %s", workerStorage.status, workerStorage.rawBody)
	}
	_ = rootID
}
