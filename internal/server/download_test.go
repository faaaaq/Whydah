package server_test

import (
	"context"
	"encoding/base64"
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

func TestDownloadClientsAndDownloadsBasics(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()

	clients := h.call("GET", "/api/v1/config/download-clients", nil, s, nil)
	if clients.status != 200 || strings.TrimSpace(string(clients.rawBody)) != "[]" {
		t.Fatalf("empty download clients = %d %s", clients.status, clients.rawBody)
	}
	downloadsRes := h.call("GET", "/api/v1/downloads", nil, s, nil)
	if downloadsRes.status != 200 || strings.TrimSpace(string(downloadsRes.rawBody)) != "[]" {
		t.Fatalf("empty downloads = %d %s", downloadsRes.status, downloadsRes.rawBody)
	}
	stats := h.call("GET", "/api/v1/downloads/stats/nope", nil, s, nil)
	if stats.status != 200 || stats.body["error"] != "Client not configured" {
		t.Fatalf("missing client stats = %d %s", stats.status, stats.rawBody)
	}
	getOne := h.call("GET", "/api/v1/downloads/nope/abc", nil, s, nil)
	if getOne.status != 200 || getOne.body["error"] != "Client not configured" {
		t.Fatalf("missing client download = %d %s", getOne.status, getOne.rawBody)
	}
	pause := h.call("POST", "/api/v1/downloads/nope/abc/pause", map[string]any{}, s, nil)
	if pause.status != 200 || pause.body["error"] != "Client not configured" {
		t.Fatalf("missing client pause = %d %s", pause.status, pause.rawBody)
	}
	bulk := h.call("POST", "/api/v1/downloads/bulk/nope/pause", map[string]any{"ids": []any{"a"}}, s, nil)
	if bulk.status != 200 || bulk.body["error"] != "Client not configured" {
		t.Fatalf("missing client bulk = %d %s", bulk.status, bulk.rawBody)
	}
	pauseAll := h.call("POST", "/api/v1/downloads/pause-all/nope", nil, s, nil)
	if pauseAll.status != 200 || pauseAll.body["ok"] != true {
		t.Fatalf("missing client pause-all = %d %s", pauseAll.status, pauseAll.rawBody)
	}
	servers := h.call("GET", "/api/v1/downloads/servers/nope", nil, s, nil)
	if servers.status != 200 || strings.TrimSpace(string(servers.rawBody)) != "[]" {
		t.Fatalf("missing client servers = %d %s", servers.status, servers.rawBody)
	}
	saveServers := h.call("PUT", "/api/v1/downloads/servers/nope", map[string]any{"servers": []any{}}, s, nil)
	if saveServers.status != 200 || saveServers.body["error"] != "Client does not support server management" {
		t.Fatalf("missing client save servers = %d %s", saveServers.status, saveServers.rawBody)
	}
	policies := h.call("GET", "/api/v1/seeding/policies", nil, s, nil)
	policyRows, ok := policies.body2()
	if policies.status != 200 || !ok || len(policyRows) != 3 {
		t.Fatalf("seeding policies = %d %s", policies.status, policies.rawBody)
	}

	// Validation.
	missingName := h.call("POST", "/api/v1/config/download-clients", map[string]any{
		"kind": "torrent", "engine": "qbittorrent", "url": "http://127.0.0.1:1",
	}, s, nil)
	if missingName.status != 400 || errCode(missingName.body) != "validation_error" {
		t.Fatalf("missing client name = %d %s", missingName.status, missingName.rawBody)
	}
	badEngine := h.call("POST", "/api/v1/config/download-clients", map[string]any{
		"name": "X", "kind": "torrent", "engine": "nope", "url": "http://127.0.0.1:1",
	}, s, nil)
	if badEngine.status != 400 || errCode(badEngine.body) != "validation_error" {
		t.Fatalf("bad engine = %d %s", badEngine.status, badEngine.rawBody)
	}
	badKindEngine := h.call("POST", "/api/v1/config/download-clients", map[string]any{
		"name": "X", "kind": "torrent", "engine": "sabnzbd", "url": "http://127.0.0.1:1",
	}, s, nil)
	if badKindEngine.status != 400 || errMessage(badKindEngine.body) != "Torrent clients must use qBittorrent or Transmission" {
		t.Fatalf("torrent with sab = %d %s", badKindEngine.status, badKindEngine.rawBody)
	}
	usenetEngine := h.call("POST", "/api/v1/config/download-clients", map[string]any{
		"name": "X", "kind": "usenet", "engine": "transmission", "url": "http://127.0.0.1:1",
	}, s, nil)
	if usenetEngine.status != 400 || errMessage(usenetEngine.body) != "Usenet clients must use SABnzbd or NZBGet" {
		t.Fatalf("usenet with transmission = %d %s", usenetEngine.status, usenetEngine.rawBody)
	}
	badURL := h.call("POST", "/api/v1/config/download-clients", map[string]any{
		"name": "X", "kind": "torrent", "engine": "qbittorrent", "url": "not-a-url",
	}, s, nil)
	if badURL.status != 400 || errCode(badURL.body) != "validation_error" {
		t.Fatalf("bad client url = %d %s", badURL.status, badURL.rawBody)
	}
	partialMapping := h.call("POST", "/api/v1/config/download-clients", map[string]any{
		"name": "X", "kind": "torrent", "engine": "qbittorrent", "url": "http://127.0.0.1:1", "remotePath": "/downloads",
	}, s, nil)
	if partialMapping.status != 400 || errMessage(partialMapping.body) != "Set both the client path and the local path, or leave both blank" {
		t.Fatalf("partial mapping = %d %s", partialMapping.status, partialMapping.rawBody)
	}
	badRemote := h.call("POST", "/api/v1/config/download-clients", map[string]any{
		"name": "X", "kind": "torrent", "engine": "qbittorrent", "url": "http://127.0.0.1:1", "remotePath": "downloads", "localPath": "/storage/downloads",
	}, s, nil)
	if badRemote.status != 400 || !strings.Contains(string(badRemote.rawBody), "The client path must be an absolute path") {
		t.Fatalf("bad remote path = %d %s", badRemote.status, badRemote.rawBody)
	}
	badLocal := h.call("POST", "/api/v1/config/download-clients", map[string]any{
		"name": "X", "kind": "torrent", "engine": "qbittorrent", "url": "http://127.0.0.1:1", "remotePath": "/downloads", "localPath": "storage/downloads",
	}, s, nil)
	if badLocal.status != 400 || !strings.Contains(string(badLocal.rawBody), "The local path must be an absolute path inside the Whydah container") {
		t.Fatalf("bad local path = %d %s", badLocal.status, badLocal.rawBody)
	}
	badDetect := h.call("POST", "/api/v1/config/download-clients/detect", map[string]any{
		"engine": "nope", "url": "http://127.0.0.1:1",
	}, s, nil)
	if badDetect.status != 400 || errCode(badDetect.body) != "validation_error" {
		t.Fatalf("bad detect engine = %d %s", badDetect.status, badDetect.rawBody)
	}
	detectFail := h.call("POST", "/api/v1/config/download-clients/detect", map[string]any{
		"engine": "sabnzbd", "url": "http://127.0.0.1:1", "apiKey": "test",
	}, s, nil)
	if detectFail.status != 200 || detectFail.body["ok"] != false {
		t.Fatalf("detect fail = %d %s", detectFail.status, detectFail.rawBody)
	}
	if _, present := detectFail.body["detectedSavePath"]; present {
		t.Fatalf("failed detect should return bare result: %s", detectFail.rawBody)
	}

	// Non-admin users cannot save clients (middleware blocks mutations).
	if _, err := h.auth.CreateUser(ctx, auth.CreateUserInput{Username: "worker", Password: "password123", Role: auth.RoleUser, AccessScope: auth.ScopeFull}); err != nil {
		t.Fatalf("create worker: %v", err)
	}
	worker := loginAs(t, h, "worker", "password123")
	denied := h.call("POST", "/api/v1/config/download-clients", map[string]any{
		"name": "X", "kind": "torrent", "engine": "qbittorrent", "url": "http://127.0.0.1:1",
	}, worker, nil)
	if denied.status != 403 || errMessage(denied.body) != "Your account is read-only" {
		t.Fatalf("worker save client = %d %s", denied.status, denied.rawBody)
	}
	workerList := h.call("GET", "/api/v1/config/download-clients", nil, worker, nil)
	if workerList.status != 200 {
		t.Fatalf("worker list clients = %d %s", workerList.status, workerList.rawBody)
	}
}

func TestDownloadClientsAndDownloadsWithMockQbit(t *testing.T) {
	var mu sync.Mutex
	cookieLogin := false
	torrents := []map[string]any{
		{
			"hash": "ABC123", "name": "Show.S01E01.1080p-GRP.mkv", "state": "downloading",
			"size": 2000, "completed": 1000, "uploaded": 100, "ratio": 0.1, "dlspeed": 50, "upspeed": 5,
			"eta": 30, "progress": 0.5, "category": "whydah", "tags": "whydah, item1",
			"save_path": "/downloads", "content_path": "/downloads/complete/file.mkv", "seeding_time": 0,
			"added_on": 1700000000, "completion_on": 0, "tracker": "https://tracker.opentrackr.org/announce",
			"num_seeds": 2, "num_leechs": 1,
		},
	}
	categories := map[string]any{}
	forms := map[string][]map[string]string{}
	prefsJSON := ""
	altMode := ""
	failAdd := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		path := strings.TrimPrefix(r.URL.Path, "/api/v2")
		if path == "/auth/login" {
			_ = r.ParseForm()
			if r.Form.Get("username") != "admin" || r.Form.Get("password") != "pw" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			cookieLogin = true
			w.Header().Add("Set-Cookie", "QBT=1; path=/")
			_, _ = w.Write([]byte("Ok."))
			return
		}
		if cookieLogin && r.Header.Get("cookie") != "QBT=1" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch path {
		case "/app/version":
			_, _ = w.Write([]byte("v5.0.0"))
		case "/app/defaultSavePath":
			_, _ = w.Write([]byte("/downloads"))
		case "/torrents/categories":
			_ = json.NewEncoder(w).Encode(categories)
		case "/torrents/createCategory":
			_ = r.ParseForm()
			categories[r.Form.Get("category")] = map[string]any{}
			recordForm(forms, path, r)
			_, _ = w.Write([]byte("Ok."))
		case "/torrents/add":
			if strings.HasPrefix(r.Header.Get("content-type"), "multipart/form-data") {
				if err := r.ParseMultipartForm(1 << 20); err != nil {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				file, header, err := r.FormFile("torrents")
				if err != nil {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				data, _ := io.ReadAll(file)
				_ = file.Close()
				forms["multipart"] = append(forms["multipart"], map[string]string{
					"filename": header.Filename, "bytes": string(data),
				})
				_, _ = w.Write([]byte("Ok."))
				return
			}
			_ = r.ParseForm()
			form := map[string]string{}
			for key := range r.Form {
				form[key] = r.Form.Get(key)
			}
			forms[path] = append(forms[path], form)
			if failAdd {
				_, _ = w.Write([]byte("Fails."))
				return
			}
			if form["urls"] == "https://example.invalid/new.torrent" {
				torrents = append(torrents, map[string]any{
					"hash": "NEWHASH", "name": "New", "state": "downloading", "size": 10, "completed": 0,
					"uploaded": 0, "ratio": 0, "dlspeed": 0, "upspeed": 0, "eta": 0, "progress": 0,
					"category": "", "tags": "whydah", "save_path": "/downloads", "content_path": "/downloads/new",
					"seeding_time": 0, "added_on": 0, "completion_on": 0, "tracker": "", "num_seeds": 0, "num_leechs": 0,
				})
			}
			_, _ = w.Write([]byte("Ok."))
		case "/torrents/info":
			if hash := r.URL.Query().Get("hashes"); hash != "" {
				filtered := []map[string]any{}
				for _, torrent := range torrents {
					if strings.EqualFold(torrent["hash"].(string), hash) {
						filtered = append(filtered, torrent)
					}
				}
				_ = json.NewEncoder(w).Encode(filtered)
				return
			}
			_ = json.NewEncoder(w).Encode(torrents)
		case "/torrents/pause", "/torrents/resume", "/torrents/delete", "/torrents/recheck",
			"/torrents/reannounce", "/torrents/topPrio", "/torrents/bottomPrio",
			"/torrents/setSequentialDownload", "/torrents/upPrio":
			_ = r.ParseForm()
			recordForm(forms, path, r)
			_, _ = w.Write([]byte("Ok."))
		case "/torrents/files":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"name": "ep.mkv", "size": 500, "progress": 0.5, "priority": 6}})
		case "/torrents/trackers":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"url": "https://tracker/announce", "status": 2, "num_peers": 2, "num_seeds": 1}})
		case "/sync/torrentPeers":
			_ = json.NewEncoder(w).Encode(map[string]any{"peers": map[string]any{
				"1": map[string]any{"ip": "1.2.3.4", "client": "qB", "progress": 0.5, "dl_speed": 10, "up_speed": 2, "flags": "D"},
			}})
		case "/app/preferences":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"dl_limit": 1000, "up_limit": 500, "alt_dl_limit": 0, "queueing_enabled": true,
				"max_connec": 500, "listen_port": 6881,
			})
		case "/app/setPreferences":
			_ = r.ParseForm()
			prefsJSON = r.Form.Get("json")
			recordForm(forms, path, r)
			_, _ = w.Write([]byte("Ok."))
		case "/transfer/setAlternativeSpeedLimitsMode":
			_ = r.ParseForm()
			altMode = r.Form.Get("enabled")
			recordForm(forms, path, r)
			_, _ = w.Write([]byte("Ok."))
		case "/transfer/info":
			_ = json.NewEncoder(w).Encode(map[string]any{"dl_info_speed": 100, "up_info_speed": 20, "free_space_on_disk": 12345})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()

	saved := h.call("POST", "/api/v1/config/download-clients", map[string]any{
		"name": "Main qBit", "kind": "torrent", "engine": "qbittorrent", "url": server.URL,
		"username": "admin", "password": "pw", "category": "whydah", "priority": 2,
		"enabled": true, "downloadDir": "/downloads", "remotePath": "/downloads", "localPath": "/storage/downloads",
	}, s, nil)
	if saved.status != 200 {
		t.Fatalf("save qbit = %d %s", saved.status, saved.rawBody)
	}
	clientID, _ := saved.body["id"].(string)
	if !strings.HasPrefix(clientID, "qbittorrent-") || saved.body["categoryCreated"] != true {
		t.Fatalf("save qbit response = %s", saved.rawBody)
	}
	if _, present := saved.body["warning"]; present {
		t.Fatalf("save qbit unexpected warning: %s", saved.rawBody)
	}
	var passwordEnc string
	var priorityValue int
	var enabledValue int
	var remotePath, localPath, downloadDir, category string
	if err := h.raw.QueryRow(ctx,
		`SELECT password_enc, priority, enabled, remote_path, local_path, download_dir, category FROM download_clients WHERE id = ?`, clientID).
		Scan(&passwordEnc, &priorityValue, &enabledValue, &remotePath, &localPath, &downloadDir, &category); err != nil {
		t.Fatalf("read saved client: %v", err)
	}
	if priorityValue != 2 || enabledValue != 1 || remotePath != "/downloads" || localPath != "/storage/downloads" ||
		downloadDir != "/downloads" || category != "whydah" || strings.Contains(passwordEnc, "pw") {
		t.Fatalf("saved client row = %d %d %s %s %s %s %q", priorityValue, enabledValue, remotePath, localPath, downloadDir, category, passwordEnc)
	}
	decrypted, err := h.secrets.Decrypt(passwordEnc)
	if err != nil || string(decrypted) != "pw" {
		t.Fatalf("password decrypt = %q err=%v", decrypted, err)
	}

	list := h.call("GET", "/api/v1/config/download-clients", nil, s, nil)
	rows, ok := list.body2()
	if list.status != 200 || !ok || len(rows) != 1 {
		t.Fatalf("list clients = %d %s", list.status, list.rawBody)
	}
	row, _ := rows[0].(map[string]any)
	if row["id"] != clientID || row["name"] != "Main qBit" || row["kind"] != "torrent" || row["engine"] != "qbittorrent" ||
		row["url"] != server.URL || row["username"] != "admin" || row["category"] != "whydah" ||
		row["priority"].(float64) != 2 || row["enabled"] != true || row["downloadDir"] != "/downloads" ||
		row["remotePath"] != "/downloads" || row["localPath"] != "/storage/downloads" ||
		row["hasCredentials"] != true || row["health"] != nil {
		t.Fatalf("client row = %v", row)
	}
	if strings.Contains(string(list.rawBody), "pw") {
		t.Fatalf("client list leaked credentials: %s", list.rawBody)
	}

	// Saving again without a password keeps the encrypted password.
	updated := h.call("POST", "/api/v1/config/download-clients", map[string]any{
		"id": clientID, "name": "Main qBit", "kind": "torrent", "engine": "qbittorrent", "url": server.URL,
		"username": "admin", "category": "whydah", "priority": 2,
		"downloadDir": "/downloads", "remotePath": "/downloads", "localPath": "/storage/downloads",
	}, s, nil)
	if updated.status != 200 || updated.body["categoryCreated"] != false {
		t.Fatalf("update qbit = %d %s", updated.status, updated.rawBody)
	}
	var keptPasswordEnc string
	if err := h.raw.QueryRow(ctx, `SELECT password_enc FROM download_clients WHERE id = ?`, clientID).Scan(&keptPasswordEnc); err != nil || keptPasswordEnc != passwordEnc {
		t.Fatalf("password not preserved: %q vs %q err=%v", keptPasswordEnc, passwordEnc, err)
	}
	var nullRemote *string
	if _, err := h.raw.Exec(ctx, `UPDATE download_clients SET remote_path = NULL, local_path = NULL, download_dir = NULL WHERE id = ?`, clientID); err != nil {
		t.Fatal(err)
	}
	clearMapping := h.call("POST", "/api/v1/config/download-clients", map[string]any{
		"id": clientID, "name": "Main qBit", "kind": "torrent", "engine": "qbittorrent", "url": server.URL,
		"username": "admin", "category": "whydah", "priority": 2,
	}, s, nil)
	if clearMapping.status != 200 {
		t.Fatalf("clear mapping save = %d %s", clearMapping.status, clearMapping.rawBody)
	}
	_ = nullRemote
	if err := h.raw.QueryRow(ctx, `SELECT remote_path, local_path, download_dir FROM download_clients WHERE id = ?`, clientID).Scan(&nullRemote, &nullRemote, &nullRemote); err != nil {
		t.Fatalf("read cleared mapping: %v", err)
	}
	if nullRemote != nil {
		t.Fatalf("cleared mapping not null: %v", nullRemote)
	}
	// Restore the mapping for refresh path translation.
	if _, err := h.raw.Exec(ctx, `UPDATE download_clients SET remote_path = '/downloads', local_path = '/storage/downloads' WHERE id = ?`, clientID); err != nil {
		t.Fatal(err)
	}

	// Detect and test routes.
	detect := h.call("POST", "/api/v1/config/download-clients/detect", map[string]any{
		"engine": "qbittorrent", "url": server.URL, "username": "admin", "password": "pw", "category": "newcat",
	}, s, nil)
	if detect.status != 200 || detect.body["ok"] != true || detect.body["version"] != "v5.0.0" ||
		detect.body["detectedSavePath"] != "/downloads" || detect.body["categoryCreated"] != true {
		t.Fatalf("detect qbit = %d %s", detect.status, detect.rawBody)
	}
	testRoute := h.call("POST", "/api/v1/config/download-clients/"+clientID+"/test", nil, s, nil)
	if testRoute.status != 200 || testRoute.body["ok"] != true || testRoute.body["version"] != "v5.0.0" ||
		testRoute.body["detectedSavePath"] != "/downloads" || testRoute.body["categoryCreated"] != false {
		t.Fatalf("test client = %d %s", testRoute.status, testRoute.rawBody)
	}
	var health string
	if err := h.raw.QueryRow(ctx, `SELECT health FROM download_clients WHERE id = ?`, clientID).Scan(&health); err != nil {
		t.Fatalf("read health: %v", err)
	}
	var healthMap map[string]any
	if err := json.Unmarshal([]byte(health), &healthMap); err != nil || healthMap["ok"] != true || healthMap["version"] != "v5.0.0" || healthMap["at"] == nil {
		t.Fatalf("health json = %s err=%v", health, err)
	}
	missingTest := h.call("POST", "/api/v1/config/download-clients/nope/test", nil, s, nil)
	if missingTest.status != 200 || missingTest.body["ok"] != false || missingTest.body["error"] != "Client is disabled or not configured" {
		t.Fatalf("missing client test = %d %s", missingTest.status, missingTest.rawBody)
	}

	// Downloads list/detail/filters.
	downloadList := h.call("GET", "/api/v1/downloads", nil, s, nil)
	items, ok := downloadList.body2()
	if downloadList.status != 200 || !ok || len(items) != 1 {
		t.Fatalf("list downloads = %d %s", downloadList.status, downloadList.rawBody)
	}
	item, _ := items[0].(map[string]any)
	if item["id"] != "ABC123" || item["title"] != "Show.S01E01.1080p-GRP.mkv" || item["kind"] != "torrent" ||
		item["state"] != "downloading" || item["clientId"] != clientID || item["clientName"] != "Main qBit" ||
		item["downloaded"].(float64) != 1000 || item["progress"].(float64) != 0.5 ||
		item["category"] != "whydah" || item["trackerPrivacy"] != "public" ||
		item["isPrivate"] != false || item["isPublic"] != true || item["savePath"] != "/downloads" ||
		item["contentPath"] != "/downloads/complete/file.mkv" || item["addedAt"].(float64) != 1700000000000 {
		t.Fatalf("download item = %v", item)
	}
	filteredKind := h.call("GET", "/api/v1/downloads?kind=usenet", nil, s, nil)
	if filteredKind.status != 200 || strings.TrimSpace(string(filteredKind.rawBody)) != "[]" {
		t.Fatalf("filtered downloads = %d %s", filteredKind.status, filteredKind.rawBody)
	}
	filteredClient := h.call("GET", "/api/v1/downloads?clientId="+clientID, nil, s, nil)
	filteredItems, _ := filteredClient.body2()
	if filteredClient.status != 200 || len(filteredItems) != 1 {
		t.Fatalf("filtered by client = %d %s", filteredClient.status, filteredClient.rawBody)
	}
	badKind := h.call("GET", "/api/v1/downloads?kind=nope", nil, s, nil)
	if badKind.status != 400 || errCode(badKind.body) != "validation_error" {
		t.Fatalf("bad download kind = %d %s", badKind.status, badKind.rawBody)
	}
	detail := h.call("GET", "/api/v1/downloads/"+clientID+"/abc123", nil, s, nil)
	if detail.status != 200 {
		t.Fatalf("download detail = %d %s", detail.status, detail.rawBody)
	}
	downloadBody, _ := detail.body["download"].(map[string]any)
	detailsBody, _ := detail.body["details"].(map[string]any)
	if downloadBody == nil || downloadBody["id"] != "ABC123" || detailsBody == nil {
		t.Fatalf("download detail body = %s", detail.rawBody)
	}
	detailFiles, _ := detailsBody["files"].([]any)
	detailPeers, _ := detailsBody["peers"].([]any)
	detailTrackers, _ := detailsBody["trackers"].([]any)
	if len(detailFiles) != 1 || len(detailPeers) != 1 || len(detailTrackers) != 1 {
		t.Fatalf("download details = %s", detail.rawBody)
	}
	missingDetail := h.call("GET", "/api/v1/downloads/"+clientID+"/nope", nil, s, nil)
	if missingDetail.status != 200 || missingDetail.body["download"] != nil || missingDetail.body["details"] == nil {
		t.Fatalf("missing download detail = %d %s", missingDetail.status, missingDetail.rawBody)
	}

	// Stats and limits.
	stats := h.call("GET", "/api/v1/downloads/stats/"+clientID, nil, s, nil)
	statsBody, _ := stats.body["stats"].(map[string]any)
	limitsBody, _ := stats.body["limits"].(map[string]any)
	if stats.status != 200 || statsBody == nil || statsBody["downSpeed"].(float64) != 100 ||
		statsBody["activeDownloads"].(float64) != 1 || statsBody["freeSpaceBytes"].(float64) != 12345 ||
		limitsBody == nil || limitsBody["downloadLimit"].(float64) != 1000 || limitsBody["queueingEnabled"] != true {
		t.Fatalf("download stats = %d %s", stats.status, stats.rawBody)
	}
	badLimits := h.call("PATCH", "/api/v1/downloads/limits/"+clientID, map[string]any{"maxActiveDownloads": 0}, s, nil)
	if badLimits.status != 400 || errCode(badLimits.body) != "validation_error" {
		t.Fatalf("bad limits min = %d %s", badLimits.status, badLimits.rawBody)
	}
	badLimitsInt := h.call("PATCH", "/api/v1/downloads/limits/"+clientID, map[string]any{"listenPort": 1.5}, s, nil)
	if badLimitsInt.status != 400 || errCode(badLimitsInt.body) != "validation_error" {
		t.Fatalf("bad limits int = %d %s", badLimitsInt.status, badLimitsInt.rawBody)
	}
	badLimitsMax := h.call("PATCH", "/api/v1/downloads/limits/"+clientID, map[string]any{"listenPort": 70000}, s, nil)
	if badLimitsMax.status != 400 || errCode(badLimitsMax.body) != "validation_error" {
		t.Fatalf("bad limits max = %d %s", badLimitsMax.status, badLimitsMax.rawBody)
	}
	patched := h.call("PATCH", "/api/v1/downloads/limits/"+clientID, map[string]any{
		"downloadLimit": 2048, "uploadLimit": 1024, "altSpeedEnabled": true,
		"maxActiveDownloads": 5, "dontCountSlowTorrents": true, "slowTorrentDlRateThreshold": 3,
		"maxConnections": 100, "listenPort": 51820,
	}, s, nil)
	if patched.status != 200 {
		t.Fatalf("patch limits = %d %s", patched.status, patched.rawBody)
	}
	if altMode != "true" {
		t.Fatalf("alt mode = %q", altMode)
	}
	var sentPrefs map[string]any
	if err := json.Unmarshal([]byte(prefsJSON), &sentPrefs); err != nil {
		t.Fatalf("prefs json: %v (%s)", err, prefsJSON)
	}
	if sentPrefs["dl_limit"].(float64) != 2048 || sentPrefs["up_limit"].(float64) != 1024 ||
		sentPrefs["max_active_downloads"].(float64) != 5 || sentPrefs["dont_count_slow_torrents"] != true ||
		sentPrefs["slow_torrent_dl_rate_threshold"].(float64) != 3 || sentPrefs["max_connec"].(float64) != 100 ||
		sentPrefs["listen_port"].(float64) != 51820 || sentPrefs["random_port"] != false {
		t.Fatalf("prefs sent = %v", sentPrefs)
	}

	// Add/actions/bulk/servers/pause-all.
	addMagnet := h.call("POST", "/api/v1/downloads", map[string]any{
		"clientId": clientID, "magnet": "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567",
		"category": "whydah", "title": "Magnet Title", "paused": true, "sequential": true,
	}, s, nil)
	if addMagnet.status != 200 || addMagnet.body["id"] != "0123456789abcdef0123456789abcdef01234567" {
		t.Fatalf("add magnet = %d %s", addMagnet.status, addMagnet.rawBody)
	}
	addURL := h.call("POST", "/api/v1/downloads", map[string]any{
		"clientId": clientID, "url": "https://example.invalid/new.torrent", "title": "New",
	}, s, nil)
	if addURL.status != 200 || addURL.body["id"] != "NEWHASH" {
		t.Fatalf("add url = %d %s", addURL.status, addURL.rawBody)
	}
	fileData := "d4:infod4:name1:xe"
	addFile := h.call("POST", "/api/v1/downloads", map[string]any{
		"clientId": clientID, "torrentBase64": base64.StdEncoding.EncodeToString([]byte(fileData)), "title": "File Title",
	}, s, nil)
	if addFile.status != 200 || addFile.body["id"] == "" {
		t.Fatalf("add file = %d %s", addFile.status, addFile.rawBody)
	}
	if multipart := forms["multipart"]; len(multipart) != 1 || multipart[0]["filename"] != "File Title.torrent" || multipart[0]["bytes"] != fileData {
		t.Fatalf("multipart add = %v", forms["multipart"])
	}
	addNoSource := h.call("POST", "/api/v1/downloads", map[string]any{"clientId": clientID}, s, nil)
	if addNoSource.status != 200 || addNoSource.body["error"] != "Provide a magnet, torrent file or URL" {
		t.Fatalf("add no source = %d %s", addNoSource.status, addNoSource.rawBody)
	}
	addMissingClientID := h.call("POST", "/api/v1/downloads", map[string]any{"magnet": "x"}, s, nil)
	if addMissingClientID.status != 400 || errCode(addMissingClientID.body) != "validation_error" {
		t.Fatalf("add missing clientId = %d %s", addMissingClientID.status, addMissingClientID.rawBody)
	}

	actionCases := []struct {
		action string
		body   map[string]any
		path   string
		check  func(map[string]string) bool
	}{
		{"pause", map[string]any{}, "/torrents/pause", func(f map[string]string) bool { return f["hashes"] == "ABC123" }},
		{"resume", map[string]any{}, "/torrents/resume", func(f map[string]string) bool { return f["hashes"] == "ABC123" }},
		{"recheck", map[string]any{}, "/torrents/recheck", func(f map[string]string) bool { return f["hashes"] == "ABC123" }},
		{"reannounce", map[string]any{}, "/torrents/reannounce", func(f map[string]string) bool { return f["hashes"] == "ABC123" }},
		{"remove", map[string]any{"deleteFiles": true}, "/torrents/delete", func(f map[string]string) bool { return f["deleteFiles"] == "true" && f["hashes"] == "ABC123" }},
		{"priority", map[string]any{"priority": "high"}, "/torrents/topPrio", func(f map[string]string) bool { return f["hashes"] == "ABC123" }},
		{"sequential", map[string]any{"sequential": false}, "/torrents/setSequentialDownload", func(f map[string]string) bool { return f["value"] == "false" && f["hashes"] == "ABC123" }},
		{"queue", map[string]any{"position": "up"}, "/torrents/upPrio", func(f map[string]string) bool { return f["hashes"] == "ABC123" }},
	}
	for _, tc := range actionCases {
		res := h.call("POST", "/api/v1/downloads/"+clientID+"/ABC123/"+tc.action, tc.body, s, nil)
		if res.status != 200 || res.body["ok"] != true {
			t.Fatalf("action %s = %d %s", tc.action, res.status, res.rawBody)
		}
		list := forms[tc.path]
		if len(list) == 0 || !tc.check(list[len(list)-1]) {
			t.Fatalf("action %s recorded forms = %v", tc.action, forms[tc.path])
		}
	}
	badAction := h.call("POST", "/api/v1/downloads/"+clientID+"/ABC123/nope", nil, s, nil)
	if badAction.status != 200 || badAction.body["error"] != "Unknown action nope" {
		t.Fatalf("unknown action = %d %s", badAction.status, badAction.rawBody)
	}
	badActionBody := h.call("POST", "/api/v1/downloads/"+clientID+"/ABC123/priority", map[string]any{"priority": "urgent"}, s, nil)
	if badActionBody.status != 400 || errCode(badActionBody.body) != "validation_error" {
		t.Fatalf("bad action body = %d %s", badActionBody.status, badActionBody.rawBody)
	}
	bulkPause := h.call("POST", "/api/v1/downloads/bulk/"+clientID+"/pause", map[string]any{"ids": []any{"ABC123", "NEWHASH"}}, s, nil)
	if bulkPause.status != 200 || bulkPause.body["ok"] != true {
		t.Fatalf("bulk pause = %d %s", bulkPause.status, bulkPause.rawBody)
	}
	lastPause := forms["/torrents/pause"]
	if lastPause[len(lastPause)-1]["hashes"] != "ABC123|NEWHASH" {
		t.Fatalf("bulk pause form = %v", lastPause)
	}
	beforeDeletes := len(forms["/torrents/delete"])
	bulkRemove := h.call("POST", "/api/v1/downloads/bulk/"+clientID+"/remove", map[string]any{"ids": []any{"ABC123", "NEWHASH"}, "deleteFiles": true}, s, nil)
	if bulkRemove.status != 200 || bulkRemove.body["ok"] != true {
		t.Fatalf("bulk remove = %d %s", bulkRemove.status, bulkRemove.rawBody)
	}
	if len(forms["/torrents/delete"]) != beforeDeletes+2 {
		t.Fatalf("bulk remove delete count = %d", len(forms["/torrents/delete"])-beforeDeletes)
	}
	bulkBad := h.call("POST", "/api/v1/downloads/bulk/"+clientID+"/nope", map[string]any{"ids": []any{"a"}}, s, nil)
	if bulkBad.status != 200 || bulkBad.body["error"] != "Unknown action nope" {
		t.Fatalf("bulk unknown action = %d %s", bulkBad.status, bulkBad.rawBody)
	}
	bulkBadIDs := h.call("POST", "/api/v1/downloads/bulk/"+clientID+"/pause", map[string]any{"ids": []any{}}, s, nil)
	if bulkBadIDs.status != 400 || errCode(bulkBadIDs.body) != "validation_error" {
		t.Fatalf("bulk empty ids = %d %s", bulkBadIDs.status, bulkBadIDs.rawBody)
	}
	pauseAllRes := h.call("POST", "/api/v1/downloads/pause-all/"+clientID, nil, s, nil)
	if pauseAllRes.status != 200 || pauseAllRes.body["ok"] != true {
		t.Fatalf("pause all = %d %s", pauseAllRes.status, pauseAllRes.rawBody)
	}
	resumeAllRes := h.call("POST", "/api/v1/downloads/resume-all/"+clientID, nil, s, nil)
	if resumeAllRes.status != 200 || resumeAllRes.body["ok"] != true {
		t.Fatalf("resume all = %d %s", resumeAllRes.status, resumeAllRes.rawBody)
	}
	qbitServers := h.call("GET", "/api/v1/downloads/servers/"+clientID, nil, s, nil)
	if qbitServers.status != 200 || strings.TrimSpace(string(qbitServers.rawBody)) != "[]" {
		t.Fatalf("qbit servers = %d %s", qbitServers.status, qbitServers.rawBody)
	}
	qbitSaveServers := h.call("PUT", "/api/v1/downloads/servers/"+clientID, map[string]any{"servers": []any{}}, s, nil)
	if qbitSaveServers.status != 200 || qbitSaveServers.body["error"] != "Client does not support server management" {
		t.Fatalf("qbit save servers = %d %s", qbitSaveServers.status, qbitSaveServers.rawBody)
	}

	// Refresh and acquisition state updates.
	now := time.Now().UnixMilli()
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO grabs (id, decision_id, download_client_id, download_id, added_at, status) VALUES
		 ('g1', 'dec1', ?, 'ABC123', ?, 'queued'),
		 ('g2', 'dec2', ?, 'GONE', ?, 'queued')`, clientID, now, clientID, now-20*60_000); err != nil {
		t.Fatalf("insert grabs: %v", err)
	}
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO downloads (id, grab_id, client_id, external_id, title, kind, size, downloaded, uploaded, ratio, speed, eta, status, last_update_at) VALUES
		 ('d1', 'g1', ?, 'ABC123', 'Show.S01E01.1080p-GRP.mkv', 'torrent', 2000, 0, 0, 0, 0, NULL, 'downloading', ?),
		 ('d2', 'g2', ?, 'GONE', 'Gone Release', 'torrent', 100, 0, 0, 0, 0, NULL, 'downloading', ?)`,
		clientID, now, clientID, now-20*60_000); err != nil {
		t.Fatalf("insert downloads: %v", err)
	}
	refreshed := h.call("POST", "/api/v1/downloads/refresh", nil, s, nil)
	if refreshed.status != 200 {
		t.Fatalf("refresh = %d %s", refreshed.status, refreshed.rawBody)
	}
	completed, _ := refreshed.body["completed"].([]any)
	if refreshed.body["updated"].(float64) != 2 || len(completed) != 0 {
		t.Fatalf("first refresh = %s", refreshed.rawBody)
	}
	var downloaded, speed int64
	var status, infoJSON string
	var ratio int64
	if err := h.raw.QueryRow(ctx, `SELECT downloaded, speed, status, info, ratio FROM downloads WHERE id = 'd1'`).
		Scan(&downloaded, &speed, &status, &infoJSON, &ratio); err != nil {
		t.Fatalf("read d1: %v", err)
	}
	var infoMap map[string]any
	if err := json.Unmarshal([]byte(infoJSON), &infoMap); err != nil || infoMap["progress"].(float64) != 0.5 ||
		infoMap["savePath"] != "/storage/downloads" || infoMap["contentPath"] != "/storage/downloads/complete/file.mkv" ||
		infoMap["isPrivate"] != false {
		t.Fatalf("d1 info = %s err=%v", infoJSON, err)
	}
	if downloaded != 1000 || speed != 50 || status != "downloading" || ratio != 10 {
		t.Fatalf("d1 updated = %d %d %s %d", downloaded, speed, status, ratio)
	}
	var d2status string
	if err := h.raw.QueryRow(ctx, `SELECT status FROM downloads WHERE id = 'd2'`).Scan(&d2status); err != nil || d2status != "missing" {
		t.Fatalf("d2 status = %q err=%v", d2status, err)
	}
	var d2grabStatus, d2reason string
	if err := h.raw.QueryRow(ctx, `SELECT status, failure_reason FROM grabs WHERE id = 'g2'`).Scan(&d2grabStatus, &d2reason); err != nil ||
		d2grabStatus != "failed" || d2reason != "download is no longer present in Main qBit" {
		t.Fatalf("g2 = %s %q err=%v", d2grabStatus, d2reason, err)
	}
	var missingActivity string
	if err := h.raw.QueryRow(ctx, `SELECT message FROM activity WHERE title = 'Download missing: "Gone Release"'`).Scan(&missingActivity); err != nil ||
		missingActivity != "No longer present in Main qBit. It was removed outside Whydah or the client lost it; the library entry was not changed." {
		t.Fatalf("missing activity = %q err=%v", missingActivity, err)
	}
	var missingEvent string
	if err := h.raw.QueryRow(ctx, `SELECT payload FROM events_outbox WHERE type = 'download.failed' AND payload LIKE '%Gone%'`).Scan(&missingEvent); err != nil {
		// payload only includes downloadId/reason, not the title; query by downloadId instead.
		if err := h.raw.QueryRow(ctx, `SELECT payload FROM events_outbox WHERE type = 'download.failed' AND payload LIKE '%d2%'`).Scan(&missingEvent); err != nil {
			t.Fatalf("missing event: %v", err)
		}
	}
	if !strings.Contains(missingEvent, `"downloadId":"d2"`) || !strings.Contains(missingEvent, `"reason":"missing from client"`) {
		t.Fatalf("missing event payload = %s", missingEvent)
	}

	// Complete the torrent and refresh again.
	mu.Lock()
	torrents[0]["progress"] = 1.0
	torrents[0]["state"] = "uploading"
	torrents[0]["downloaded"] = 2000
	torrents[0]["completed"] = 2000
	mu.Unlock()
	refreshed2 := h.call("POST", "/api/v1/downloads/refresh", nil, s, nil)
	if refreshed2.status != 200 {
		t.Fatalf("second refresh = %d %s", refreshed2.status, refreshed2.rawBody)
	}
	completed2, _ := refreshed2.body["completed"].([]any)
	if len(completed2) != 1 || completed2[0] != "d1" {
		t.Fatalf("second refresh completed = %s", refreshed2.rawBody)
	}
	var d1status, g1status string
	if err := h.raw.QueryRow(ctx, `SELECT status FROM downloads WHERE id = 'd1'`).Scan(&d1status); err != nil || d1status != "completed" {
		t.Fatalf("d1 status after complete = %q err=%v", d1status, err)
	}
	if err := h.raw.QueryRow(ctx, `SELECT status FROM grabs WHERE id = 'g1'`).Scan(&g1status); err != nil || g1status != "completed" {
		t.Fatalf("g1 status after complete = %q err=%v", g1status, err)
	}
	var completedPayload string
	if err := h.raw.QueryRow(ctx, `SELECT payload FROM events_outbox WHERE type = 'download.completed'`).Scan(&completedPayload); err != nil ||
		!strings.Contains(completedPayload, `"downloadId":"d1"`) || !strings.Contains(completedPayload, `"title":"Show.S01E01.1080p-GRP.mkv"`) {
		t.Fatalf("completed event = %s err=%v", completedPayload, err)
	}

	// Adopt an orphaned torrent with failed grab.
	mu.Lock()
	torrents = append(torrents, map[string]any{
		"hash": "ORPHAN1", "name": "Orphan Release", "state": "pausedUP", "size": 1000, "completed": 1000,
		"uploaded": 0, "ratio": 0, "dlspeed": 0, "upspeed": 0, "eta": 0, "progress": 1,
		"category": "whydah", "tags": "whydah,item-1", "save_path": "/downloads", "content_path": "/downloads/orphan",
		"seeding_time": 0, "added_on": 1700000100, "completion_on": 1700000200, "tracker": "",
		"num_seeds": 0, "num_leechs": 0,
	})
	mu.Unlock()
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO release_decisions (id, item_id, source, release, score, accepted, reasons, created_at)
		 VALUES ('dec3', 'item-1', 'search', '{"title":"Orphan Release Parsed"}', 100, 1, '[]', ?)`, now); err != nil {
		t.Fatalf("insert decision: %v", err)
	}
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO grabs (id, decision_id, download_client_id, download_id, added_at, status, failure_reason)
		 VALUES ('g3', 'dec3', NULL, NULL, ?, 'failed', 'Torrent was added but could not be located in qBittorrent')`,
		1700000100*1000); err != nil {
		t.Fatalf("insert orphan grab: %v", err)
	}
	adopted := h.call("POST", "/api/v1/downloads/refresh", nil, s, nil)
	if adopted.status != 200 {
		t.Fatalf("adopt refresh = %d %s", adopted.status, adopted.rawBody)
	}
	var orphanDownloadTitle, orphanDownloadStatus, orphanExternalID string
	if err := h.raw.QueryRow(ctx, `SELECT title, status, external_id FROM downloads WHERE external_id = 'ORPHAN1'`).
		Scan(&orphanDownloadTitle, &orphanDownloadStatus, &orphanExternalID); err != nil {
		t.Fatalf("read orphan download: %v", err)
	}
	if orphanDownloadTitle != "Orphan Release Parsed" || orphanDownloadStatus != "completed" || orphanExternalID != "ORPHAN1" {
		t.Fatalf("orphan download = %q %q %q", orphanDownloadTitle, orphanDownloadStatus, orphanExternalID)
	}
	var orphanGrabStatus string
	var orphanGrabDownloadID *string
	if err := h.raw.QueryRow(ctx, `SELECT status, download_id FROM grabs WHERE id = 'g3'`).Scan(&orphanGrabStatus, &orphanGrabDownloadID); err != nil ||
		orphanGrabStatus != "completed" || orphanGrabDownloadID == nil || *orphanGrabDownloadID != "ORPHAN1" {
		t.Fatalf("orphan grab = %s %v err=%v", orphanGrabStatus, orphanGrabDownloadID, err)
	}
	var recoverActivity string
	if err := h.raw.QueryRow(ctx, `SELECT message FROM activity WHERE title = 'Recovered untracked torrent "Orphan Release Parsed"'`).Scan(&recoverActivity); err != nil ||
		recoverActivity != "Adopted from Main qBit after an interrupted grab; import and seeding rules now apply." {
		t.Fatalf("recover activity = %q err=%v", recoverActivity, err)
	}

	// Disabled client is not registered and test reports it disabled.
	disabledSave := h.call("POST", "/api/v1/config/download-clients", map[string]any{
		"id": "disabled-1", "name": "Disabled", "kind": "torrent", "engine": "qbittorrent", "url": server.URL, "enabled": false,
	}, s, nil)
	if disabledSave.status != 200 {
		t.Fatalf("save disabled client = %d %s", disabledSave.status, disabledSave.rawBody)
	}
	disabledTest := h.call("POST", "/api/v1/config/download-clients/disabled-1/test", nil, s, nil)
	if disabledTest.status != 200 || disabledTest.body["ok"] != false || disabledTest.body["error"] != "Client is disabled or not configured" {
		t.Fatalf("disabled client test = %d %s", disabledTest.status, disabledTest.rawBody)
	}
	deletedDisabled := h.call("DELETE", "/api/v1/config/download-clients/disabled-1", nil, s, nil)
	if deletedDisabled.status != 200 || deletedDisabled.body["ok"] != true {
		t.Fatalf("delete disabled client = %d %s", deletedDisabled.status, deletedDisabled.rawBody)
	}
	var count int
	if err := h.raw.QueryRow(ctx, `SELECT COUNT(*) FROM download_clients WHERE id = 'disabled-1'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("disabled client count = %d err=%v", count, err)
	}
	deleted := h.call("DELETE", "/api/v1/config/download-clients/"+clientID, nil, s, nil)
	if deleted.status != 200 || deleted.body["ok"] != true {
		t.Fatalf("delete client = %d %s", deleted.status, deleted.rawBody)
	}
	afterDelete := h.call("GET", "/api/v1/downloads", nil, s, nil)
	if afterDelete.status != 200 || strings.TrimSpace(string(afterDelete.rawBody)) != "[]" {
		t.Fatalf("downloads after delete = %d %s", afterDelete.status, afterDelete.rawBody)
	}
}

func recordForm(forms map[string][]map[string]string, path string, r *http.Request) {
	form := map[string]string{}
	for key := range r.Form {
		form[key] = r.Form.Get(key)
	}
	forms[path] = append(forms[path], form)
}
