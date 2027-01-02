package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/faaaaq/whydah/internal/auth"
)

func TestTrackersAndIndexersAPI(t *testing.T) {
	var mu sync.Mutex
	var lastQuery map[string]string
	var capsAvailable = true
	torznab := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path != "/api" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		query := map[string]string{}
		for key := range r.URL.Query() {
			query[key] = r.URL.Query().Get(key)
		}
		lastQuery = query
		w.Header().Set("content-type", "application/xml")
		if query["t"] == "caps" {
			if !capsAvailable {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte(`<caps><searching><search available="yes"/><movie-search available="yes"/><tv-search available="yes"/></searching><category id="2000"/><category id="5000"/></caps>`))
			return
		}
		_, _ = w.Write([]byte(`<rss><channel><item>
			<title>Matrix (1999) 1080p</title><guid>g1</guid>
			<link>https://example.invalid/info/1</link>
			<enclosure url="https://example.invalid/dl/1.torrent"/>
			<size>1500000000</size><pubDate>Sat, 01 Jan 2022 00:00:00 +0000</pubDate><category>2000</category>
			<torznab:attr name="magneturl" value="magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567"/>
			<torznab:attr name="infohash" value="0123456789abcdef0123456789abcdef01234567"/>
			<torznab:attr name="seeders" value="9"/><torznab:attr name="peers" value="2"/><torznab:attr name="grabs" value="20"/>
			<torznab:attr name="freeleech" value="1"/>
		</item></channel></rss>`))
	}))
	defer torznab.Close()

	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()

	// Tracker catalog is seeded by catalog.SeedDefaults.
	trackers := h.call("GET", "/api/v1/trackers", nil, s, nil)
	trackerRows, ok := trackers.body2()
	if trackers.status != 200 || !ok || len(trackerRows) != 9 {
		t.Fatalf("trackers = %d %s", trackers.status, trackers.rawBody)
	}
	trackerByName := map[string]map[string]any{}
	var nyaa map[string]any
	for _, entry := range trackerRows {
		row, _ := entry.(map[string]any)
		name := row["name"].(string)
		if existing, present := trackerByName[name]; !present || (name == "Nyaa.si" && existing["authKind"] != nil && row["authKind"] == nil) {
			trackerByName[name] = row
		}
		if name == "Nyaa.si" && row["authKind"] == nil {
			nyaa = row
		}
	}
	if nyaa == nil || nyaa["slug"] != "nyaa" || nyaa["type"] != "public" || nyaa["website"] != "https://nyaa.si" ||
		nyaa["authKind"] != nil || nyaa["invitation"] != nil || nyaa["definition"] == nil {
		t.Fatalf("nyaa tracker = %v", nyaa)
	}
	categories, _ := nyaa["categories"].([]any)
	if len(categories) != 3 || categories[0] != "movies" || categories[1] != "tv" || categories[2] != "anime" {
		t.Fatalf("tracker categories = %v", nyaa["categories"])
	}
	ipt := trackerByName["IPTorrents"]
	if ipt == nil || ipt["slug"] != "iptorrents" || ipt["type"] != "private" || ipt["authKind"] != "cookie" || ipt["invitation"] != "invitation only" {
		t.Fatalf("ipt tracker = %v", ipt)
	}
	definition, _ := ipt["definition"].(map[string]any)
	if definition == nil || definition["kind"] != "iptorrents" || definition["baseUrl"] != "https://iptorrents.com" {
		t.Fatalf("ipt definition = %v", ipt["definition"])
	}
	if generic := trackerByName["Usenet indexer (generic Newznab)"]; generic == nil || generic["website"] != nil {
		t.Fatalf("usenet generic tracker = %v", generic)
	}
	searchedTrackers := h.call("GET", "/api/v1/trackers?search=anime", nil, s, nil)
	searchedRows, _ := searchedTrackers.body2()
	if searchedTrackers.status != 200 || len(searchedRows) < 2 {
		t.Fatalf("trackers search = %d %s", searchedTrackers.status, searchedTrackers.rawBody)
	}
	for _, entry := range searchedRows {
		row, _ := entry.(map[string]any)
		text := strings.ToLower(row["name"].(string) + " " + row["description"].(string))
		if !strings.Contains(text, "anime") {
			t.Fatalf("tracker search result without anime: %v", row)
		}
	}
	privateTrackers := h.call("GET", "/api/v1/trackers?type=private", nil, s, nil)
	privateRows, _ := privateTrackers.body2()
	if privateTrackers.status != 200 || len(privateRows) != 3 {
		t.Fatalf("private trackers = %d %s", privateTrackers.status, privateTrackers.rawBody)
	}
	// Raw slug endpoint returns the raw row (JSON columns stay strings).
	rawTracker := h.call("GET", "/api/v1/trackers/iptorrents", nil, s, nil)
	if rawTracker.status != 200 || rawTracker.body["slug"] != "iptorrents" || rawTracker.body["auth_kind"] != "cookie" {
		t.Fatalf("raw tracker = %d %s", rawTracker.status, rawTracker.rawBody)
	}
	if _, isString := rawTracker.body["categories"].(string); !isString {
		t.Fatalf("raw tracker categories should be a JSON string: %s", rawTracker.rawBody)
	}
	if _, isString := rawTracker.body["definition"].(string); !isString {
		t.Fatalf("raw tracker definition should be a JSON string: %s", rawTracker.rawBody)
	}
	missingTracker := h.call("GET", "/api/v1/trackers/nope", nil, s, nil)
	if missingTracker.status != 404 || errMessage(missingTracker.body) != "Tracker not found" {
		t.Fatalf("missing tracker = %d %s", missingTracker.status, missingTracker.rawBody)
	}

	// Tracker add validation and torznab save.
	noKey := h.call("POST", "/api/v1/trackers/yts/add", map[string]any{}, s, nil)
	if noKey.status != 200 || noKey.body["error"] != "This tracker needs an API key." {
		t.Fatalf("yts no key = %d %s", noKey.status, noKey.rawBody)
	}
	noEndpoint := h.call("POST", "/api/v1/trackers/private-tracker/add", map[string]any{"apiKey": "k"}, s, nil)
	if noEndpoint.status != 200 || noEndpoint.body["error"] != "This tracker has no API endpoint; configure it manually." {
		t.Fatalf("private-tracker no endpoint = %d %s", noEndpoint.status, noEndpoint.rawBody)
	}
	addYts := h.call("POST", "/api/v1/trackers/yts/add", map[string]any{"apiKey": "yts-key", "name": "My YTS"}, s, nil)
	if addYts.status != 200 {
		t.Fatalf("add yts = %d %s", addYts.status, addYts.rawBody)
	}
	if _, hasError := addYts.body["error"]; hasError {
		t.Fatalf("add yts error = %s", addYts.rawBody)
	}
	if addYts.body["name"] != "My YTS" || addYts.body["kind"] != "torznab" || addYts.body["apiKey"] != "yts-key" ||
		addYts.body["baseUrl"] != "https://yts.mx/api/v2/torznab" || addYts.body["hasCredentials"] != true ||
		addYts.body["enableMovies"] != true || addYts.body["ircSource"] != nil {
		t.Fatalf("add yts response = %s", addYts.rawBody)
	}
	ytsID, _ := addYts.body["id"].(string)
	if ytsID == "" || strings.Contains(string(addYts.rawBody), `"secretSettings"`) {
		t.Fatalf("add yts id/secrets = %s", addYts.rawBody)
	}
	iptNoCreds := h.call("POST", "/api/v1/trackers/iptorrents/add", map[string]any{}, s, nil)
	if iptNoCreds.status != 200 || !strings.Contains(iptNoCreds.body["error"].(string), "Cloudflare Turnstile") {
		t.Fatalf("ipt add no creds = %d %s", iptNoCreds.status, iptNoCreds.rawBody)
	}
	missingAdd := h.call("POST", "/api/v1/trackers/nope/add", map[string]any{}, s, nil)
	if missingAdd.status != 404 || errMessage(missingAdd.body) != "Tracker not found" {
		t.Fatalf("add missing tracker = %d %s", missingAdd.status, missingAdd.rawBody)
	}

	// Indexer validation.
	noName := h.call("POST", "/api/v1/indexers", map[string]any{"kind": "torznab", "baseUrl": "https://x"}, s, nil)
	if noName.status != 400 || errCode(noName.body) != "validation_error" {
		t.Fatalf("indexer no name = %d %s", noName.status, noName.rawBody)
	}
	badKind := h.call("POST", "/api/v1/indexers", map[string]any{"name": "X", "kind": "nope"}, s, nil)
	if badKind.status != 400 || errCode(badKind.body) != "validation_error" {
		t.Fatalf("indexer bad kind = %d %s", badKind.status, badKind.rawBody)
	}
	badPriority := h.call("POST", "/api/v1/indexers", map[string]any{"name": "X", "kind": "nyaa", "priority": 51}, s, nil)
	if badPriority.status != 400 || errCode(badPriority.body) != "validation_error" {
		t.Fatalf("indexer bad priority = %d %s", badPriority.status, badPriority.rawBody)
	}
	badURL := h.call("POST", "/api/v1/indexers", map[string]any{"name": "X", "kind": "torznab", "baseUrl": ""}, s, nil)
	if badURL.status != 400 || errCode(badURL.body) != "invalid_indexer" || errMessage(badURL.body) != "Indexer base URL must be http(s)" {
		t.Fatalf("indexer bad url = %d %s", badURL.status, badURL.rawBody)
	}
	badSecrets := h.call("POST", "/api/v1/indexers", map[string]any{"name": "X", "kind": "torznab", "baseUrl": torznab.URL, "secrets": map[string]any{"password": 123}}, s, nil)
	if badSecrets.status != 400 || errCode(badSecrets.body) != "validation_error" || !strings.Contains(string(badSecrets.rawBody), "secrets.password") {
		t.Fatalf("indexer bad secrets = %d %s", badSecrets.status, badSecrets.rawBody)
	}

	// Saving a working torznab indexer.
	saved := h.call("POST", "/api/v1/indexers", map[string]any{
		"name": "Mock", "kind": "torznab", "baseUrl": torznab.URL, "apiKey": "key",
		"categories": map[string]any{"movies": []any{2000}}, "settings": map[string]any{"region": "US"},
		"secrets": map[string]any{"password": "pw-secret", "cookies": "sid=secret"}, "priority": 10,
		"enabled": true, "enableMovies": true, "enableTv": false, "enableAnime": false,
	}, s, nil)
	if saved.status != 200 {
		t.Fatalf("save indexer = %d %s", saved.status, saved.rawBody)
	}
	id, _ := saved.body["id"].(string)
	if id == "" || saved.body["name"] != "Mock" || saved.body["kind"] != "torznab" || saved.body["baseUrl"] != torznab.URL ||
		saved.body["apiKey"] != "key" || saved.body["priority"].(float64) != 10 || saved.body["enabled"] != true ||
		saved.body["enableMovies"] != true || saved.body["enableTv"] != false || saved.body["enableAnime"] != false ||
		saved.body["hasCredentials"] != true || saved.body["health"] != nil || saved.body["lastTestAt"] != nil {
		t.Fatalf("saved indexer = %s", saved.rawBody)
	}
	if strings.Contains(string(saved.rawBody), "pw-secret") || strings.Contains(string(saved.rawBody), "sid=secret") {
		t.Fatalf("saved indexer leaked secrets: %s", saved.rawBody)
	}
	var settingsEnc, apiKeyEnc string
	if err := h.raw.QueryRow(ctx, `SELECT settings_enc, api_key_enc FROM indexers WHERE id = ?`, id).Scan(&settingsEnc, &apiKeyEnc); err != nil {
		t.Fatalf("read indexer encrypted columns: %v", err)
	}
	if strings.Contains(settingsEnc, "pw-secret") || strings.Contains(settingsEnc, "sid=secret") || strings.Contains(apiKeyEnc, "key") {
		t.Fatalf("indexer secrets stored in plaintext: %q %q", settingsEnc, apiKeyEnc)
	}
	var secretMap map[string]any
	if err := json.Unmarshal([]byte(mustDecrypt(t, h, settingsEnc)), &secretMap); err != nil ||
		secretMap["password"] != "pw-secret" || secretMap["cookies"] != "sid=secret" {
		t.Fatalf("decrypted indexer secrets = %v err=%v", secretMap, err)
	}

	listed := h.call("GET", "/api/v1/indexers", nil, s, nil)
	listRows, ok := listed.body2()
	if listed.status != 200 || !ok || len(listRows) != 2 {
		t.Fatalf("list indexers = %d %s", listed.status, listed.rawBody)
	}
	if strings.Contains(string(listed.rawBody), "pw-secret") || strings.Contains(string(listed.rawBody), "sid=secret") {
		t.Fatalf("list indexers leaked secrets: %s", listed.rawBody)
	}
	var row map[string]any
	for _, entry := range listRows {
		candidate, _ := entry.(map[string]any)
		if candidate["id"] == id {
			row = candidate
		}
	}
	if row == nil || row["apiKey"] != "key" || row["categories"] == nil || row["settings"] == nil || row["hasCredentials"] != true {
		t.Fatalf("listed indexer row = %v", row)
	}

	// Indexer search route.
	search := h.call("GET", "/api/v1/indexers/"+id+"/search?query=Matrix", nil, s, nil)
	searchRows, ok := search.body2()
	if search.status != 200 || !ok || len(searchRows) != 1 {
		t.Fatalf("indexer search = %d %s", search.status, search.rawBody)
	}
	result, _ := searchRows[0].(map[string]any)
	if result["title"] != "Matrix (1999) 1080p" || result["guid"] != "g1" ||
		result["downloadUrl"] != "https://example.invalid/dl/1.torrent" ||
		result["magnetUrl"] != "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567" ||
		result["infoHash"] != "0123456789abcdef0123456789abcdef01234567" ||
		result["size"].(float64) != 1500000000 || result["seeders"].(float64) != 9 ||
		result["leechers"].(float64) != 2 || result["grabs"].(float64) != 20 ||
		result["freeleech"] != true || result["indexerId"] != id || result["indexerName"] != "Mock" ||
		result["indexerPriority"].(float64) != 10 {
		t.Fatalf("indexer search result = %v", result)
	}
	if lastQuery["t"] != "movie" || lastQuery["q"] != "Matrix" || lastQuery["limit"] != "50" ||
		lastQuery["offset"] != "0" || lastQuery["apikey"] != "key" {
		t.Fatalf("indexer search query = %v", lastQuery)
	}
	missingQuery := h.call("GET", "/api/v1/indexers/"+id+"/search", nil, s, nil)
	if missingQuery.status != 400 || errCode(missingQuery.body) != "validation_error" {
		t.Fatalf("indexer search missing query = %d %s", missingQuery.status, missingQuery.rawBody)
	}
	emptyQuery := h.call("GET", "/api/v1/indexers/"+id+"/search?query=", nil, s, nil)
	if emptyQuery.status != 400 || errCode(emptyQuery.body) != "validation_error" {
		t.Fatalf("indexer search empty query = %d %s", emptyQuery.status, emptyQuery.rawBody)
	}
	missingSearch := h.call("GET", "/api/v1/indexers/nope/search?query=x", nil, s, nil)
	if missingSearch.status != 404 || errMessage(missingSearch.body) != "Indexer not found" {
		t.Fatalf("indexer search missing indexer = %d %s", missingSearch.status, missingSearch.rawBody)
	}

	// Test route records health and caps.
	tested := h.call("POST", "/api/v1/indexers/"+id+"/test", nil, s, nil)
	if tested.status != 200 || tested.body["ok"] != true || tested.body["latencyMs"] == nil {
		t.Fatalf("test indexer = %d %s", tested.status, tested.rawBody)
	}
	caps, _ := tested.body["caps"].(map[string]any)
	if caps == nil || caps["movieSearch"] != true || caps["tvSearch"] != true {
		t.Fatalf("test indexer caps = %s", tested.rawBody)
	}
	var healthRaw, capsRaw string
	var lastTestAt int64
	if err := h.raw.QueryRow(ctx, `SELECT health, caps, last_test_at FROM indexers WHERE id = ?`, id).Scan(&healthRaw, &capsRaw, &lastTestAt); err != nil {
		t.Fatalf("read indexer test columns: %v", err)
	}
	if lastTestAt == 0 || !strings.Contains(healthRaw, `"ok":true`) || !strings.Contains(capsRaw, `"search":true`) {
		t.Fatalf("indexer health/caps = %s / %s / %d", healthRaw, capsRaw, lastTestAt)
	}
	missingTest := h.call("POST", "/api/v1/indexers/nope/test", nil, s, nil)
	if missingTest.status != 404 || errMessage(missingTest.body) != "Indexer not found" {
		t.Fatalf("test missing indexer = %d %s", missingTest.status, missingTest.rawBody)
	}

	// Updating without secrets/settings keeps existing values; categories are cleared.
	updated := h.call("POST", "/api/v1/indexers", map[string]any{
		"id": id, "name": "Mock Updated", "kind": "torznab", "baseUrl": torznab.URL, "priority": 12,
	}, s, nil)
	if updated.status != 200 || updated.body["name"] != "Mock Updated" || updated.body["priority"].(float64) != 12 ||
		updated.body["apiKey"] != "key" || updated.body["hasCredentials"] != true || updated.body["settings"] == nil ||
		updated.body["categories"] != nil {
		t.Fatalf("updated indexer = %d %s", updated.status, updated.rawBody)
	}
	var keptSettingsEnc string
	if err := h.raw.QueryRow(ctx, `SELECT settings_enc FROM indexers WHERE id = ?`, id).Scan(&keptSettingsEnc); err != nil || keptSettingsEnc != settingsEnc {
		t.Fatalf("settings_enc changed on update: %q err=%v", keptSettingsEnc, err)
	}

	// Failing test emits indexer.unavailable.
	failed := h.call("POST", "/api/v1/indexers", map[string]any{
		"id": id, "name": "Mock Updated", "kind": "torznab", "baseUrl": "http://127.0.0.1:1", "priority": 12,
	}, s, nil)
	if failed.status != 200 {
		t.Fatalf("save failing indexer = %d %s", failed.status, failed.rawBody)
	}
	failedTest := h.call("POST", "/api/v1/indexers/"+id+"/test", nil, s, nil)
	if failedTest.status != 200 || failedTest.body["ok"] != false || failedTest.body["error"] == nil {
		t.Fatalf("failing indexer test = %d %s", failedTest.status, failedTest.rawBody)
	}
	var eventPayload string
	if err := h.raw.QueryRow(ctx, `SELECT payload FROM events_outbox WHERE type = 'indexer.unavailable'`).Scan(&eventPayload); err != nil ||
		!strings.Contains(eventPayload, `"indexerId":"`+id+`"`) || !strings.Contains(eventPayload, `"name":"Mock Updated"`) {
		t.Fatalf("indexer unavailable event = %s err=%v", eventPayload, err)
	}
	restored := h.call("POST", "/api/v1/indexers", map[string]any{
		"id": id, "name": "Mock Updated", "kind": "torznab", "baseUrl": torznab.URL, "priority": 12,
	}, s, nil)
	if restored.status != 200 {
		t.Fatalf("restore indexer = %d %s", restored.status, restored.rawBody)
	}

	// Nyaa defaults its base URL.
	nyaaSaved := h.call("POST", "/api/v1/indexers", map[string]any{"name": "Nyaa", "kind": "nyaa"}, s, nil)
	if nyaaSaved.status != 200 || nyaaSaved.body["baseUrl"] != "https://nyaa.si" || nyaaSaved.body["enableAnime"] != true {
		t.Fatalf("save nyaa = %d %s", nyaaSaved.status, nyaaSaved.rawBody)
	}

	// Non-admin permissions.
	if _, err := h.auth.CreateUser(ctx, auth.CreateUserInput{Username: "worker", Password: "password123", Role: auth.RoleUser, AccessScope: auth.ScopeFull}); err != nil {
		t.Fatalf("create worker: %v", err)
	}
	worker := loginAs(t, h, "worker", "password123")
	if res := h.call("GET", "/api/v1/indexers", nil, worker, nil); res.status != 200 {
		t.Fatalf("worker list indexers = %d %s", res.status, res.rawBody)
	}
	if res := h.call("GET", "/api/v1/indexers/"+id+"/search?query=x", nil, worker, nil); res.status != 200 {
		t.Fatalf("worker search indexer = %d %s", res.status, res.rawBody)
	}
	if res := h.call("POST", "/api/v1/indexers", map[string]any{"name": "X", "kind": "nyaa"}, worker, nil); res.status != 403 || errMessage(res.body) != "Your account is read-only" {
		t.Fatalf("worker save indexer = %d %s", res.status, res.rawBody)
	}
	if res := h.call("POST", "/api/v1/indexers/"+id+"/test", nil, worker, nil); res.status != 403 {
		t.Fatalf("worker test indexer = %d %s", res.status, res.rawBody)
	}
	if res := h.call("DELETE", "/api/v1/indexers/"+id, nil, worker, nil); res.status != 403 {
		t.Fatalf("worker delete indexer = %d %s", res.status, res.rawBody)
	}

	// Delete.
	deleted := h.call("DELETE", "/api/v1/indexers/"+id, nil, s, nil)
	if deleted.status != 200 || deleted.body["ok"] != true {
		t.Fatalf("delete indexer = %d %s", deleted.status, deleted.rawBody)
	}
	afterDelete := h.call("GET", "/api/v1/indexers/"+id+"/search?query=x", nil, s, nil)
	if afterDelete.status != 404 {
		t.Fatalf("search after delete = %d %s", afterDelete.status, afterDelete.rawBody)
	}
	_ = capsAvailable
	_ = capsRaw
}

func mustDecrypt(t *testing.T, h *testHarness, payload string) string {
	t.Helper()
	plaintext, err := h.secrets.Decrypt(payload)
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	return string(plaintext)
}
