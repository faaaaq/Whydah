package server_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/faaaaq/whydah/internal/auth"
	"github.com/faaaaq/whydah/internal/metadata"
	"github.com/faaaaq/whydah/internal/server"
)

func loginAs(t *testing.T, h *testHarness, username, password string) session {
	t.Helper()
	login := h.do("POST", "/api/v1/auth/login", map[string]any{"username": username, "password": password}, nil)
	if login.status != 200 {
		t.Fatalf("login %s = %d %s", username, login.status, login.rawBody)
	}
	var cookie string
	for _, c := range login.cookies {
		if c.Name == server.SessionCookie {
			cookie = c.Name + "=" + c.Value
		}
	}
	if cookie == "" {
		t.Fatalf("login %s set no session cookie", username)
	}
	csrf, _ := login.body["csrfToken"].(string)
	return session{cookie: cookie, csrf: csrf}
}

func TestRequestLifecycleApproveRejectAndAudit(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()
	registerFakeMetadata(t, h, &fakeMetaProvider{
		movie: &metadata.MetadataItem{
			Provider: "tmdb", Kind: metadata.KindMovie,
			IDs:   metadata.ExternalIds{Tmdb: 550, Imdb: "tt0137523"},
			Title: "Fight Club", Year: intPtrTest(1999), Status: "released",
			Genres: []string{"Drama"}, Studios: []string{"Fox"}, Images: []metadata.ImageRef{},
		},
		series: &metadata.MetadataItem{
			Provider: "tmdb", Kind: metadata.KindSeries,
			IDs:   metadata.ExternalIds{Tmdb: 1396, Tvdb: 81189, Imdb: "tt0903747"},
			Title: "Breaking Bad", Year: intPtrTest(2008), Status: "ended",
			Genres: []string{"Drama"}, Images: []metadata.ImageRef{},
		},
	})
	if _, err := h.raw.Exec(ctx, `INSERT INTO root_folders (id, path, category) VALUES ('root-movies', '/media/movies', 'movies'), ('root-series', '/media/series', 'series')`); err != nil {
		t.Fatalf("insert root folders: %v", err)
	}

	created := h.call("POST", "/api/v1/users", map[string]any{"username": "alice", "password": "password123", "role": "user", "accessScope": "requests"}, s, nil)
	if created.status != 200 {
		t.Fatalf("create alice = %d %s", created.status, created.rawBody)
	}
	aliceID, _ := created.body["id"].(string)
	if _, err := h.auth.CreateUser(ctx, auth.CreateUserInput{Username: "bob", Password: "password123", Role: auth.RoleUser}); err != nil {
		t.Fatalf("create bob: %v", err)
	}
	alice := loginAs(t, h, "alice", "password123")
	bob := loginAs(t, h, "bob", "password123")
	var adminID string
	if err := h.raw.QueryRow(ctx, `SELECT id FROM users WHERE username = 'admin'`).Scan(&adminID); err != nil {
		t.Fatalf("admin id: %v", err)
	}

	// Validation failures match the zod contract.
	badTitle := h.call("POST", "/api/v1/requests", map[string]any{"kind": "movie", "title": ""}, alice, nil)
	if badTitle.status != 400 || errCode(badTitle.body) != "validation_error" {
		t.Fatalf("empty title = %d %s", badTitle.status, badTitle.rawBody)
	}
	badKind := h.call("POST", "/api/v1/requests", map[string]any{"kind": "documentary", "title": "X"}, alice, nil)
	if badKind.status != 400 || errCode(badKind.body) != "validation_error" {
		t.Fatalf("bad kind = %d %s", badKind.status, badKind.rawBody)
	}
	badTmdb := h.call("POST", "/api/v1/requests", map[string]any{"kind": "movie", "title": "X", "tmdbId": 0}, alice, nil)
	if badTmdb.status != 400 || errCode(badTmdb.body) != "validation_error" {
		t.Fatalf("bad tmdb id = %d %s", badTmdb.status, badTmdb.rawBody)
	}
	tooManySeasons := make([]int, 101)
	badSeasons := h.call("POST", "/api/v1/requests", map[string]any{"kind": "series", "title": "X", "seasons": tooManySeasons}, alice, nil)
	if badSeasons.status != 400 || errCode(badSeasons.body) != "validation_error" {
		t.Fatalf("too many seasons = %d %s", badSeasons.status, badSeasons.rawBody)
	}

	// Submit a pending movie request as a non-admin user.
	submitted := h.call("POST", "/api/v1/requests", map[string]any{
		"kind": "movie", "tmdbId": 550, "imdbId": "tt0137523", "title": "Fight Club", "year": 1999, "note": "please",
	}, alice, nil)
	if submitted.status != 200 {
		t.Fatalf("submit request = %d %s", submitted.status, submitted.rawBody)
	}
	requestID, _ := submitted.body["id"].(string)
	if requestID == "" || submitted.body["status"] != "pending" || submitted.body["userId"] != aliceID ||
		submitted.body["title"] != "Fight Club" || submitted.body["kind"] != "movie" ||
		submitted.body["tmdbId"].(float64) != 550 || submitted.body["year"].(float64) != 1999 ||
		submitted.body["note"] != "please" {
		t.Fatalf("submitted request = %s", submitted.rawBody)
	}
	if seasons, ok := submitted.body["seasons"].([]any); !ok || len(seasons) != 0 {
		t.Fatalf("seasons not empty array: %s", submitted.rawBody)
	}
	for _, key := range []string{"itemId", "decidedBy", "decidedAt", "cleanupDays"} {
		if value, present := submitted.body[key]; !present || value != nil {
			t.Fatalf("expected nullable %s in %s", key, submitted.rawBody)
		}
	}
	if _, present := submitted.body["username"]; present {
		t.Fatalf("create response unexpectedly included username: %s", submitted.rawBody)
	}

	// Users only see their own requests; admins see all with usernames.
	if own := h.call("GET", "/api/v1/requests", nil, alice, nil); own.status != 200 || own.body["pending"].(float64) != 1 {
		t.Fatalf("alice list = %d %s", own.status, own.rawBody)
	}
	if bobList := h.call("GET", "/api/v1/requests", nil, bob, nil); bobList.status != 200 || bobList.body["pending"].(float64) != 0 {
		t.Fatalf("bob list = %d %s", bobList.status, bobList.rawBody)
	}
	adminList := h.call("GET", "/api/v1/requests", nil, s, nil)
	if adminList.status != 200 || adminList.body["pending"].(float64) != 1 {
		t.Fatalf("admin list = %d %s", adminList.status, adminList.rawBody)
	}
	allRequests, _ := adminList.body["requests"].([]any)
	if len(allRequests) != 1 {
		t.Fatalf("admin requests = %s", adminList.rawBody)
	}
	firstRow, _ := allRequests[0].(map[string]any)
	if firstRow["username"] != "alice" {
		t.Fatalf("admin request username = %s", adminList.rawBody)
	}

	// Non-admin cannot approve/reject; another user cannot cancel.
	if res := h.call("POST", "/api/v1/requests/"+requestID+"/approve", map[string]any{}, alice, nil); res.status != 403 {
		t.Fatalf("alice approve = %d %s", res.status, res.rawBody)
	}
	if res := h.call("POST", "/api/v1/requests/"+requestID+"/reject", map[string]any{}, alice, nil); res.status != 403 {
		t.Fatalf("alice reject = %d %s", res.status, res.rawBody)
	}
	if res := h.call("DELETE", "/api/v1/requests/"+requestID, nil, bob, nil); res.status != 404 || errMessage(res.body) != "Request not found" {
		t.Fatalf("bob cancel alice request = %d %s", res.status, res.rawBody)
	}

	// Approve adds the item to the library, applies cleanup days, enqueues
	// search, writes activity and audits.
	approved := h.call("POST", "/api/v1/requests/"+requestID+"/approve", map[string]any{"cleanupDays": 7}, s, nil)
	if approved.status != 200 {
		t.Fatalf("approve = %d %s", approved.status, approved.rawBody)
	}
	if approved.body["status"] != "approved" || approved.body["decidedBy"] != adminID ||
		approved.body["cleanupDays"].(float64) != 7 || approved.body["decidedAt"] == nil {
		t.Fatalf("approved request = %s", approved.rawBody)
	}
	itemID, _ := approved.body["itemId"].(string)
	if itemID == "" {
		t.Fatalf("approved itemId missing: %s", approved.rawBody)
	}
	var itemTitle, itemKind, rootID, profileName string
	var monitored, cleanupDays int
	if err := h.raw.QueryRow(ctx,
		`SELECT i.title, i.kind, i.root_folder_id, i.monitored, i.cleanup_days, p.name
		 FROM library_items i LEFT JOIN quality_profiles p ON p.id = i.quality_profile_id WHERE i.id = ?`, itemID).
		Scan(&itemTitle, &itemKind, &rootID, &monitored, &cleanupDays, &profileName); err != nil {
		t.Fatalf("read library item: %v", err)
	}
	if itemTitle != "Fight Club" || itemKind != "movie" || rootID != "root-movies" || monitored != 1 || cleanupDays != 7 || profileName != "HD-1080p" {
		t.Fatalf("library item = title=%q kind=%q root=%q monitored=%d cleanup=%d profile=%q", itemTitle, itemKind, rootID, monitored, cleanupDays, profileName)
	}
	var jobType, jobCategory, jobDedupe, jobPayload string
	var jobPriority int
	if err := h.raw.QueryRow(ctx, `SELECT type, category, priority, dedupe_key, payload FROM jobs WHERE type = 'search.item'`).
		Scan(&jobType, &jobCategory, &jobPriority, &jobDedupe, &jobPayload); err != nil {
		t.Fatalf("read search job: %v", err)
	}
	if jobType != "search.item" || jobCategory != "user" || jobPriority != 8 || jobDedupe != "search:"+itemID+":auto:all:all" {
		t.Fatalf("search job = %s %s %d %s %s", jobType, jobCategory, jobPriority, jobDedupe, jobPayload)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(jobPayload), &payload); err != nil || payload["itemId"] != itemID {
		t.Fatalf("search payload = %s err=%v", jobPayload, err)
	}
	var activityTitle, activityMessage, activityCategory, activityItem string
	if err := h.raw.QueryRow(ctx, `SELECT title, message, category, item_id FROM activity WHERE title = 'Request approved: Fight Club'`).
		Scan(&activityTitle, &activityMessage, &activityCategory, &activityItem); err != nil {
		t.Fatalf("read activity: %v", err)
	}
	if activityMessage != "Approved by "+adminID || activityCategory != "request" || activityItem != itemID {
		t.Fatalf("activity = %s / %s / %s", activityMessage, activityCategory, activityItem)
	}
	var action, target, detail string
	if err := h.raw.QueryRow(ctx, `SELECT action, target, detail FROM audit_log WHERE action = 'request.approved'`).Scan(&action, &target, &detail); err != nil {
		t.Fatalf("read approve audit: %v", err)
	}
	var detailMap map[string]any
	if err := json.Unmarshal([]byte(detail), &detailMap); err != nil {
		t.Fatalf("approve audit detail: %v", err)
	}
	if target != requestID || detailMap["title"] != "Fight Club" || detailMap["itemId"] != itemID || detailMap["cleanupDays"].(float64) != 7 {
		t.Fatalf("approve audit = %s %s %s", action, target, detail)
	}

	// Approving an already-approved request returns it unchanged.
	again := h.call("POST", "/api/v1/requests/"+requestID+"/approve", map[string]any{}, s, nil)
	if again.status != 200 || again.body["status"] != "approved" || again.body["itemId"] != itemID {
		t.Fatalf("re-approve = %d %s", again.status, again.rawBody)
	}
	var approveCount int
	_ = h.raw.QueryRow(ctx, `SELECT COUNT(*) FROM activity WHERE title = 'Request approved: Fight Club'`).Scan(&approveCount)
	if approveCount != 1 {
		t.Fatalf("re-approve wrote activity: %d", approveCount)
	}

	// Reject a second request with a note, then verify COALESCE keeps the note
	// when a later reject omits it.
	second := h.call("POST", "/api/v1/requests", map[string]any{"kind": "series", "tmdbId": 1396, "title": "Breaking Bad", "year": 2008, "seasons": []int{1, 2}}, alice, nil)
	if second.status != 200 {
		t.Fatalf("submit series = %d %s", second.status, second.rawBody)
	}
	secondID, _ := second.body["id"].(string)
	if seasons, _ := second.body["seasons"].([]any); len(seasons) != 2 {
		t.Fatalf("series seasons = %s", second.rawBody)
	}
	rejected := h.call("POST", "/api/v1/requests/"+secondID+"/reject", map[string]any{"note": "not now"}, s, nil)
	if rejected.status != 200 || rejected.body["status"] != "rejected" || rejected.body["note"] != "not now" || rejected.body["decidedBy"] != adminID {
		t.Fatalf("reject = %d %s", rejected.status, rejected.rawBody)
	}
	rejectedAgain := h.call("POST", "/api/v1/requests/"+secondID+"/reject", map[string]any{}, s, nil)
	if rejectedAgain.status != 200 || rejectedAgain.body["note"] != "not now" {
		t.Fatalf("second reject = %d %s", rejectedAgain.status, rejectedAgain.rawBody)
	}
	if err := h.raw.QueryRow(ctx, `SELECT action, target, detail FROM audit_log WHERE action = 'request.rejected'`).Scan(&action, &target, &detail); err != nil {
		t.Fatalf("read reject audit: %v", err)
	}
	if target != secondID || !strings.Contains(detail, `"title":"Breaking Bad"`) {
		t.Fatalf("reject audit = %s %s %s", action, target, detail)
	}
	if res := h.call("POST", "/api/v1/requests/"+secondID+"/reject", map[string]any{"note": strings.Repeat("x", 1001)}, s, nil); res.status != 400 || errCode(res.body) != "validation_error" {
		t.Fatalf("oversized reject note = %d %s", res.status, res.rawBody)
	}

	// Non-admin can only cancel pending requests; admin can delete any.
	if res := h.call("DELETE", "/api/v1/requests/"+secondID, nil, alice, nil); res.status != 400 || errMessage(res.body) != "Only pending requests can be cancelled" {
		t.Fatalf("alice cancel rejected = %d %s", res.status, res.rawBody)
	}
	third := h.call("POST", "/api/v1/requests", map[string]any{"kind": "movie", "tmdbId": 999, "title": "Pending Cancel"}, alice, nil)
	thirdID, _ := third.body["id"].(string)
	if res := h.call("DELETE", "/api/v1/requests/"+thirdID, nil, alice, nil); res.status != 200 || res.body["ok"] != true {
		t.Fatalf("alice cancel pending = %d %s", res.status, res.rawBody)
	}
	if res := h.call("DELETE", "/api/v1/requests/"+secondID, nil, s, nil); res.status != 200 || res.body["ok"] != true {
		t.Fatalf("admin delete = %d %s", res.status, res.rawBody)
	}

	// Auto-approve policy adds and approves on create, honouring monitor and
	// search preferences.
	if _, err := h.raw.Exec(ctx, `UPDATE users SET request_auto_approve = 1, request_auto_monitor = 0, request_auto_search = 0 WHERE username = 'bob'`); err != nil {
		t.Fatalf("update bob policy: %v", err)
	}
	fake := findFakeProvider(t, h)
	fake.movie = &metadata.MetadataItem{
		Provider: "tmdb", Kind: metadata.KindMovie,
		IDs:   metadata.ExternalIds{Tmdb: 551},
		Title: "Auto Movie", Year: intPtrTest(2020), Status: "released",
		Genres: []string{}, Studios: []string{}, Images: []metadata.ImageRef{},
	}
	beforeJobs := countRows(t, h, `SELECT COUNT(*) FROM jobs WHERE type = 'search.item'`)
	auto := h.call("POST", "/api/v1/requests", map[string]any{"kind": "movie", "tmdbId": 551, "title": "Auto Movie"}, bob, nil)
	if auto.status != 200 || auto.body["status"] != "approved" || auto.body["itemId"] == nil || auto.body["decidedBy"] == nil {
		t.Fatalf("auto approve = %d %s", auto.status, auto.rawBody)
	}
	autoItemID := auto.body["itemId"].(string)
	var autoMonitored int
	if err := h.raw.QueryRow(ctx, `SELECT monitored FROM library_items WHERE id = ?`, autoItemID).Scan(&autoMonitored); err != nil {
		t.Fatalf("read auto item: %v", err)
	}
	if autoMonitored != 0 {
		t.Fatalf("auto approved item monitored = %d", autoMonitored)
	}
	if afterJobs := countRows(t, h, `SELECT COUNT(*) FROM jobs WHERE type = 'search.item'`); afterJobs != beforeJobs {
		t.Fatalf("auto approve enqueued search despite request_auto_search=0: %d -> %d", beforeJobs, afterJobs)
	}
	var autoMessage string
	if err := h.raw.QueryRow(ctx, `SELECT message FROM activity WHERE title = 'Request approved: Auto Movie'`).Scan(&autoMessage); err != nil {
		t.Fatalf("auto activity: %v", err)
	}
	if autoMessage != "Automatically approved by the user's policy" {
		t.Fatalf("auto activity message = %q", autoMessage)
	}

	// Missing metadata is a bad request and leaves the request pending.
	fake.movie = nil
	missing := h.call("POST", "/api/v1/requests", map[string]any{"kind": "movie", "tmdbId": 7777, "title": "Missing"}, alice, nil)
	missingID, _ := missing.body["id"].(string)
	missingApprove := h.call("POST", "/api/v1/requests/"+missingID+"/approve", map[string]any{}, s, nil)
	if missingApprove.status != 400 || errMessage(missingApprove.body) != "Could not fetch metadata for this request" {
		t.Fatalf("missing metadata approve = %d %s", missingApprove.status, missingApprove.rawBody)
	}
	var missingStatus string
	_ = h.raw.QueryRow(ctx, `SELECT status FROM media_requests WHERE id = ?`, missingID).Scan(&missingStatus)
	if missingStatus != "pending" {
		t.Fatalf("missing metadata request status = %q", missingStatus)
	}
}

func intPtrTest(v int) *int { return &v }

func findFakeProvider(t *testing.T, h *testHarness) *fakeMetaProvider {
	t.Helper()
	provider, ok := h.metadataSvc.Registry().TryGet("tmdb")
	if !ok {
		t.Fatal("tmdb provider missing")
	}
	fake, ok := provider.(*fakeMetaProvider)
	if !ok {
		t.Fatalf("tmdb provider is %T, want fake", provider)
	}
	return fake
}

func countRows(t *testing.T, h *testHarness, query string, args ...any) int {
	t.Helper()
	var n int
	if err := h.raw.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count query: %v", err)
	}
	return n
}

func TestApproveRequiresRootFolder(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()
	registerFakeMetadata(t, h, &fakeMetaProvider{
		movie: &metadata.MetadataItem{
			Provider: "tmdb", Kind: metadata.KindMovie, IDs: metadata.ExternalIds{Tmdb: 42},
			Title: "No Root", Status: "released", Genres: []string{}, Studios: []string{}, Images: []metadata.ImageRef{},
		},
	})
	if _, err := h.raw.Exec(ctx, `INSERT INTO media_requests (id, user_id, kind, tmdb_id, title, status, created_at) VALUES ('req-noroot', (SELECT id FROM users WHERE username='admin'), 'movie', 42, 'No Root', 'pending', 1)`); err != nil {
		t.Fatalf("insert request: %v", err)
	}
	res := h.call("POST", "/api/v1/requests/req-noroot/approve", map[string]any{}, s, nil)
	if res.status != 400 || errMessage(res.body) != "Add a root folder and quality profile before approving requests" {
		t.Fatalf("approve without root = %d %s", res.status, res.rawBody)
	}
}

func TestRequestListsRoutesAndJobs(t *testing.T) {
	t.Setenv("WHYDAH_TMDB_KEY", "")
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()
	created := h.call("POST", "/api/v1/users", map[string]any{"username": "alice", "password": "password123", "role": "user", "accessScope": "requests"}, s, nil)
	if created.status != 200 {
		t.Fatalf("create alice = %d %s", created.status, created.rawBody)
	}
	aliceID := created.body["id"].(string)
	if _, err := h.auth.CreateUser(ctx, auth.CreateUserInput{Username: "bob", Password: "password123", Role: auth.RoleUser, AccessScope: auth.ScopeRequests}); err != nil {
		t.Fatalf("create bob: %v", err)
	}
	alice := loginAs(t, h, "alice", "password123")
	bob := loginAs(t, h, "bob", "password123")

	providers := h.call("GET", "/api/v1/requests/lists/providers", nil, alice, nil)
	if providers.status != 200 || providers.body["tmdb"] != false || providers.body["trakt"] != false || providers.body["imdb"] != "csv" {
		t.Fatalf("providers = %d %s", providers.status, providers.rawBody)
	}
	patchedSettings := h.call("PATCH", "/api/v1/settings", map[string]any{"requestLists": map[string]any{"traktClientId": "trakt-client"}}, s, nil)
	if patchedSettings.status != 200 {
		t.Fatalf("patch settings = %d %s", patchedSettings.status, patchedSettings.rawBody)
	}
	providers = h.call("GET", "/api/v1/requests/lists/providers", nil, alice, nil)
	if providers.status != 200 || providers.body["trakt"] != true || providers.body["tmdb"] != false {
		t.Fatalf("providers after settings = %d %s", providers.status, providers.rawBody)
	}

	badList := h.call("POST", "/api/v1/requests/lists", map[string]any{"url": "not a list"}, alice, nil)
	if badList.status != 400 || errMessage(badList.body) != "Paste a TMDB, Trakt or IMDb list URL (or a list id)" {
		t.Fatalf("bad list url = %d %s", badList.status, badList.rawBody)
	}
	emptyList := h.call("POST", "/api/v1/requests/lists", map[string]any{"url": ""}, alice, nil)
	if emptyList.status != 400 || errCode(emptyList.body) != "validation_error" {
		t.Fatalf("empty list url = %d %s", emptyList.status, emptyList.rawBody)
	}
	createdList := h.call("POST", "/api/v1/requests/lists", map[string]any{"url": "https://www.imdb.com/list/ls012345678/", "name": "  My List  "}, alice, nil)
	if createdList.status != 200 {
		t.Fatalf("create list = %d %s", createdList.status, createdList.rawBody)
	}
	listID, _ := createdList.body["id"].(string)
	if listID == "" || createdList.body["provider"] != "imdb" || createdList.body["reference"] != "ls012345678" ||
		createdList.body["name"] != "My List" || createdList.body["kind"] != "mixed" || createdList.body["enabled"] != true ||
		createdList.body["autoRequest"] != true || createdList.body["pendingItems"].(float64) != 0 || createdList.body["userId"] != aliceID ||
		createdList.body["username"] != "alice" {
		t.Fatalf("created list = %s", createdList.rawBody)
	}
	for _, key := range []string{"lastSyncAt", "lastError", "lastResult"} {
		if value, present := createdList.body[key]; !present || value != nil {
			t.Fatalf("expected nullable %s in %s", key, createdList.rawBody)
		}
	}
	duplicate := h.call("POST", "/api/v1/requests/lists", map[string]any{"url": "ls012345678"}, alice, nil)
	if duplicate.status != 400 || errMessage(duplicate.body) != "You already have this list" {
		t.Fatalf("duplicate list = %d %s", duplicate.status, duplicate.rawBody)
	}
	var auditDetail string
	if err := h.raw.QueryRow(ctx, `SELECT detail FROM audit_log WHERE action = 'request_list.create' AND target = ?`, listID).Scan(&auditDetail); err != nil {
		t.Fatalf("list create audit: %v", err)
	}
	if !strings.Contains(auditDetail, `"provider":"imdb"`) || !strings.Contains(auditDetail, `"reference":"ls012345678"`) {
		t.Fatalf("list create audit detail = %s", auditDetail)
	}

	// Second user sees only their own list.
	bobList := h.call("POST", "/api/v1/requests/lists", map[string]any{"url": "imdb:ls999", "autoRequest": false}, bob, nil)
	if bobList.status != 200 || bobList.body["autoRequest"] != false || bobList.body["reference"] != "ls999" {
		t.Fatalf("bob list = %d %s", bobList.status, bobList.rawBody)
	}
	aliceLists := h.call("GET", "/api/v1/requests/lists", nil, alice, nil)
	aliceRows, _ := aliceLists.body["lists"].([]any)
	if aliceLists.status != 200 || len(aliceRows) != 1 {
		t.Fatalf("alice lists = %d %s", aliceLists.status, aliceLists.rawBody)
	}
	adminLists := h.call("GET", "/api/v1/requests/lists", nil, s, nil)
	adminRows, _ := adminLists.body["lists"].([]any)
	if adminLists.status != 200 || len(adminRows) != 2 {
		t.Fatalf("admin lists = %d %s", adminLists.status, adminLists.rawBody)
	}

	// Ownership and patch validation.
	if res := h.call("PATCH", "/api/v1/requests/lists/"+listID, map[string]any{"name": "Hacked"}, bob, nil); res.status != 404 || errMessage(res.body) != "Request list not found" {
		t.Fatalf("bob patch alice list = %d %s", res.status, res.rawBody)
	}
	if res := h.call("PATCH", "/api/v1/requests/lists/"+listID, map[string]any{"kind": "anime"}, alice, nil); res.status != 400 || errCode(res.body) != "validation_error" {
		t.Fatalf("bad list kind = %d %s", res.status, res.rawBody)
	}
	patched := h.call("PATCH", "/api/v1/requests/lists/"+listID, map[string]any{"name": "Renamed", "kind": "movie", "enabled": false, "autoRequest": false}, alice, nil)
	if patched.status != 200 || patched.body["name"] != "Renamed" || patched.body["kind"] != "movie" || patched.body["enabled"] != false || patched.body["autoRequest"] != false {
		t.Fatalf("patch list = %d %s", patched.status, patched.rawBody)
	}
	adminPatched := h.call("PATCH", "/api/v1/requests/lists/"+listID, map[string]any{"enabled": true}, s, nil)
	if adminPatched.status != 200 || adminPatched.body["enabled"] != true {
		t.Fatalf("admin patch list = %d %s", adminPatched.status, adminPatched.rawBody)
	}

	// Import IMDb CSV and persist candidates.
	csv := "Position,Const,Created,Modified,Description,Title,Original Title,URL,Title Type,IMDb Rating,Runtime (mins),Year,Genres,Num Votes,Release Date,Directors,Your Rating,Date Rated\n" +
		"1,tt0111161,,,,The Shawshank Redemption,,,movie,9.3,142,1994,Drama,2800000,,,,\n" +
		"2,tt0903747,,,,Breaking Bad,,,tvSeries,9.5,49,2008,Crime,2100000,,,,\n" +
		"3,tt0111161,,,,Duplicate,,,movie,9.3,142,1994,Drama,1,,,,\n" +
		"4,tt0956342,,,,Ozymandias,,,tvEpisode,10,47,2013,Drama,1,,,,\n" +
		"5,tt1234567,,,,Some Game,,,videoGame,1,0,2010,,1,,,,\n"
	imported := h.call("POST", "/api/v1/requests/lists/"+listID+"/import", map[string]any{"csv": csv}, alice, nil)
	if imported.status != 200 || imported.body["items"].(float64) != 2 {
		t.Fatalf("import csv = %d %s", imported.status, imported.rawBody)
	}
	if res := h.call("POST", "/api/v1/requests/lists/"+listID+"/import", map[string]any{"csv": ""}, alice, nil); res.status != 400 || errCode(res.body) != "validation_error" {
		t.Fatalf("empty csv = %d %s", res.status, res.rawBody)
	}
	afterImport := h.call("GET", "/api/v1/requests/lists", nil, alice, nil)
	afterImportRows, _ := afterImport.body["lists"].([]any)
	afterImportFirst, _ := afterImportRows[0].(map[string]any)
	if afterImportFirst["pendingItems"].(float64) != 2 {
		t.Fatalf("pending items after import = %s", afterImport.rawBody)
	}
	if res := h.call("POST", "/api/v1/requests/lists/"+listID+"/import", map[string]any{"csv": "no header\n1,2"}, bob, nil); res.status != 404 {
		t.Fatalf("bob import alice list = %d %s", res.status, res.rawBody)
	}

	// Sync queues a deduped request_list.sync job.
	if res := h.call("POST", "/api/v1/requests/lists/"+listID+"/sync", nil, bob, nil); res.status != 404 || errMessage(res.body) != "Request list not found" {
		t.Fatalf("bob sync alice list = %d %s", res.status, res.rawBody)
	}
	syncRes := h.call("POST", "/api/v1/requests/lists/"+listID+"/sync", nil, alice, nil)
	if syncRes.status != 200 || syncRes.body["queued"] != true {
		t.Fatalf("sync list = %d %s", syncRes.status, syncRes.rawBody)
	}
	jobID, _ := syncRes.body["jobId"].(string)
	if jobID == "" {
		t.Fatalf("sync job id missing: %s", syncRes.rawBody)
	}
	var jobType, jobCategory, jobDedupe, jobPayload string
	var jobPriority, jobTimeout int
	if err := h.raw.QueryRow(ctx, `SELECT type, category, priority, dedupe_key, timeout_ms, payload FROM jobs WHERE id = ?`, jobID).
		Scan(&jobType, &jobCategory, &jobPriority, &jobDedupe, &jobTimeout, &jobPayload); err != nil {
		t.Fatalf("read sync job: %v", err)
	}
	if jobType != "request_list.sync" || jobCategory != "user" || jobPriority != 8 || jobDedupe != listID || jobTimeout != 1_800_000 {
		t.Fatalf("sync job row = %s %s %d %s %d %s", jobType, jobCategory, jobPriority, jobDedupe, jobTimeout, jobPayload)
	}
	var syncPayload map[string]any
	if err := json.Unmarshal([]byte(jobPayload), &syncPayload); err != nil || syncPayload["listId"] != listID {
		t.Fatalf("sync job payload = %s err=%v", jobPayload, err)
	}
	deduped := h.call("POST", "/api/v1/requests/lists/"+listID+"/sync", nil, alice, nil)
	if deduped.status != 200 || deduped.body["queued"] != true {
		t.Fatalf("deduped sync = %d %s", deduped.status, deduped.rawBody)
	}
	if value, present := deduped.body["jobId"]; !present || value != nil {
		t.Fatalf("deduped sync jobId = %s", deduped.rawBody)
	}

	// Delete requires ownership unless admin.
	if res := h.call("DELETE", "/api/v1/requests/lists/"+listID, nil, bob, nil); res.status != 404 {
		t.Fatalf("bob delete alice list = %d %s", res.status, res.rawBody)
	}
	deleted := h.call("DELETE", "/api/v1/requests/lists/"+listID, nil, alice, nil)
	if deleted.status != 200 || deleted.body["ok"] != true {
		t.Fatalf("delete list = %d %s", deleted.status, deleted.rawBody)
	}
	if count := countRows(t, h, `SELECT COUNT(*) FROM request_lists WHERE id = ?`, listID); count != 0 {
		t.Fatalf("list row remains: %d", count)
	}
}

func TestRequestsModuleDisabled(t *testing.T) {
	h := newHarnessWithOverrides(t, map[string]bool{"music": true, "music-server": true, "requests": false})
	s := h.setupAdmin()
	for _, path := range []string{"/api/v1/requests", "/api/v1/requests/lists", "/api/v1/requests/lists/providers"} {
		res := h.call("GET", path, nil, s, nil)
		if res.status != 404 || errCode(res.body) != "not_found" || errMessage(res.body) != "Requests module is disabled not found" {
			t.Fatalf("disabled %s = %d %s", path, res.status, res.rawBody)
		}
	}
	post := h.call("POST", "/api/v1/requests", map[string]any{"kind": "movie", "title": "X"}, s, nil)
	if post.status != 404 || errMessage(post.body) != "Requests module is disabled not found" {
		t.Fatalf("disabled post = %d %s", post.status, post.rawBody)
	}
}
