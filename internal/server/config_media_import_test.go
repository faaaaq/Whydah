package server_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/faaaaq/whydah/internal/auth"
)

func TestMediaServersIdentitiesAndPlaybackGate(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()

	empty := h.call("GET", "/api/v1/config/media-servers", nil, s, nil)
	if empty.status != 200 || strings.TrimSpace(string(empty.rawBody)) != "[]" {
		t.Fatalf("empty media servers = %d %s", empty.status, empty.rawBody)
	}
	badProvider := h.call("POST", "/api/v1/config/media-servers", map[string]any{"provider": "kodi", "name": "X", "url": "http://x"}, s, nil)
	if badProvider.status != 400 || errCode(badProvider.body) != "validation_error" {
		t.Fatalf("bad media provider = %d %s", badProvider.status, badProvider.rawBody)
	}
	badURL := h.call("POST", "/api/v1/config/media-servers", map[string]any{"provider": "plex", "name": "X", "url": "nope"}, s, nil)
	if badURL.status != 400 || errCode(badURL.body) != "validation_error" {
		t.Fatalf("bad media url = %d %s", badURL.status, badURL.rawBody)
	}
	missingName := h.call("POST", "/api/v1/config/media-servers", map[string]any{"provider": "plex", "url": "http://x"}, s, nil)
	if missingName.status != 400 || errCode(missingName.body) != "validation_error" {
		t.Fatalf("missing media name = %d %s", missingName.status, missingName.rawBody)
	}
	saved := h.call("POST", "/api/v1/config/media-servers", map[string]any{
		"provider": "plex", "name": "Plex Home", "url": "http://plex.example/", "resolveIp": " plex.local ", "token": "plex-token",
	}, s, nil)
	if saved.status != 200 {
		t.Fatalf("save media server = %d %s", saved.status, saved.rawBody)
	}
	serverID, _ := saved.body["id"].(string)
	if !strings.HasPrefix(serverID, "media-") {
		t.Fatalf("media server id = %q", serverID)
	}
	var url, resolveIP, tokenEnc string
	var enabledValue, shareValue int
	if err := h.raw.QueryRow(ctx,
		`SELECT url, resolve_ip, token_enc, enabled, share_watched FROM media_server_connections WHERE id = ?`, serverID).
		Scan(&url, &resolveIP, &tokenEnc, &enabledValue, &shareValue); err != nil {
		t.Fatalf("read media server: %v", err)
	}
	decrypted, err := h.secrets.Decrypt(tokenEnc)
	if err != nil || string(decrypted) != "plex-token" || url != "http://plex.example" || resolveIP != "plex.local" || enabledValue != 1 || shareValue != 0 {
		t.Fatalf("media server row = %q %q %q %d %d err=%v", url, resolveIP, tokenEnc, enabledValue, shareValue, err)
	}
	listed := h.call("GET", "/api/v1/config/media-servers", nil, s, nil)
	serverRows, _ := listed.body2()
	if listed.status != 200 || len(serverRows) != 1 {
		t.Fatalf("list media servers = %d %s", listed.status, listed.rawBody)
	}
	row, _ := serverRows[0].(map[string]any)
	if row["id"] != serverID || row["provider"] != "plex" || row["name"] != "Plex Home" ||
		row["url"] != "http://plex.example" || row["resolveIp"] != "plex.local" ||
		row["enabled"] != true || row["shareWatched"] != false || row["hasToken"] != true ||
		row["lastSyncAt"] != nil {
		t.Fatalf("media server row = %v", row)
	}
	if userMap, _ := row["userMap"].(map[string]any); userMap == nil || len(userMap) != 0 {
		t.Fatalf("media server userMap = %v", row["userMap"])
	}
	if strings.Contains(string(listed.rawBody), "plex-token") {
		t.Fatalf("media server list leaked token: %s", listed.rawBody)
	}
	// Updating without token keeps the encrypted token; omitted resolveIp clears it.
	updated := h.call("POST", "/api/v1/config/media-servers", map[string]any{
		"id": serverID, "provider": "jellyfin", "name": "Jellyfin", "url": "http://jellyfin.example", "enabled": false,
	}, s, nil)
	if updated.status != 200 || updated.body["id"] != serverID {
		t.Fatalf("update media server = %d %s", updated.status, updated.rawBody)
	}
	var newTokenEnc string
	var newResolveIP *string
	if err := h.raw.QueryRow(ctx, `SELECT token_enc, resolve_ip FROM media_server_connections WHERE id = ?`, serverID).Scan(&newTokenEnc, &newResolveIP); err != nil ||
		newTokenEnc != tokenEnc || newResolveIP != nil {
		t.Fatalf("updated media server token=%q resolve=%v err=%v", newTokenEnc, newResolveIP, err)
	}
	// Share-watched toggle.
	patched := h.call("PATCH", "/api/v1/config/media-servers/"+serverID, map[string]any{"shareWatched": true}, s, nil)
	if patched.status != 200 || patched.body["ok"] != true {
		t.Fatalf("patch media server = %d %s", patched.status, patched.rawBody)
	}
	if err := h.raw.QueryRow(ctx, `SELECT share_watched FROM media_server_connections WHERE id = ?`, serverID).Scan(&shareValue); err != nil || shareValue != 1 {
		t.Fatalf("share_watched = %d err=%v", shareValue, err)
	}
	badPatch := h.call("PATCH", "/api/v1/config/media-servers/"+serverID, map[string]any{"shareWatched": "yes"}, s, nil)
	if badPatch.status != 400 || errCode(badPatch.body) != "validation_error" {
		t.Fatalf("bad share watched = %d %s", badPatch.status, badPatch.rawBody)
	}

	// Watched-sync and per-server sync jobs.
	queued := h.call("POST", "/api/v1/config/media-servers/watched-sync", nil, s, nil)
	if queued.status != 200 || queued.body["queued"] != true {
		t.Fatalf("watched sync = %d %s", queued.status, queued.rawBody)
	}
	stateJobID, _ := queued.body["jobId"].(string)
	if stateJobID == "" {
		t.Fatalf("watched sync job missing: %s", queued.rawBody)
	}
	var stateType, stateCategory, stateDedupe string
	var statePriority, stateTimeout int
	var statePayload *string
	if err := h.raw.QueryRow(ctx, `SELECT type, category, priority, dedupe_key, payload, timeout_ms FROM jobs WHERE id = ?`, stateJobID).
		Scan(&stateType, &stateCategory, &statePriority, &stateDedupe, &statePayload, &stateTimeout); err != nil {
		t.Fatalf("read watched sync job: %v", err)
	}
	if stateType != "watch.state_sync" || stateCategory != "normal" || statePriority != 5 ||
		stateDedupe != "watch-state-sync" || stateTimeout != 600000 || statePayload != nil {
		t.Fatalf("watched sync job = %s %s %d %s %v %d", stateType, stateCategory, statePriority, stateDedupe, statePayload, stateTimeout)
	}
	queuedAgain := h.call("POST", "/api/v1/config/media-servers/watched-sync", nil, s, nil)
	if queuedAgain.status != 200 || queuedAgain.body["queued"] != false || queuedAgain.body["jobId"] != nil {
		t.Fatalf("watched sync dedupe = %d %s", queuedAgain.status, queuedAgain.rawBody)
	}
	serverSync := h.call("POST", "/api/v1/config/media-servers/"+serverID+"/sync", nil, s, nil)
	if serverSync.status != 200 {
		t.Fatalf("media server sync = %d %s", serverSync.status, serverSync.rawBody)
	}
	syncJobID, _ := serverSync.body["jobId"].(string)
	if syncJobID == "" {
		t.Fatalf("media server sync job missing: %s", serverSync.rawBody)
	}
	var syncType, syncCategory, syncPayload string
	var syncPriority, syncTimeout int
	if err := h.raw.QueryRow(ctx, `SELECT type, category, priority, payload, timeout_ms FROM jobs WHERE id = ?`, syncJobID).
		Scan(&syncType, &syncCategory, &syncPriority, &syncPayload, &syncTimeout); err != nil {
		t.Fatalf("read media server sync job: %v", err)
	}
	if syncType != "watch.sync" || syncCategory != "user" || syncPriority != 8 ||
		syncPayload != `{"id":"`+serverID+`"}` || syncTimeout != 1800000 {
		t.Fatalf("media server sync job = %s %s %d %s %d", syncType, syncCategory, syncPriority, syncPayload, syncTimeout)
	}
	serverSyncAgain := h.call("POST", "/api/v1/config/media-servers/"+serverID+"/sync", nil, s, nil)
	if serverSyncAgain.status != 200 || serverSyncAgain.body["jobId"] == nil || serverSyncAgain.body["jobId"] == syncJobID {
		t.Fatalf("second media server sync = %d %s", serverSyncAgain.status, serverSyncAgain.rawBody)
	}

	// Users list and user map.
	adminID := ""
	if err := h.raw.QueryRow(ctx, `SELECT id FROM users WHERE username = 'admin'`).Scan(&adminID); err != nil {
		t.Fatal(err)
	}
	bob, err := h.auth.CreateUser(ctx, auth.CreateUserInput{Username: "bob", Password: "password123", Role: auth.RoleUser, AccessScope: auth.ScopeFull})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.raw.Exec(ctx, `INSERT INTO watch_history (id, connection_id, provider_user, provider_item_id, watched_at) VALUES ('wh1', ?, 'alice', 'pi1', 1), ('wh2', ?, 'bobby', 'pi2', 2)`, serverID, serverID); err != nil {
		t.Fatalf("insert watch history: %v", err)
	}
	users := h.call("GET", "/api/v1/config/media-servers/"+serverID+"/users", nil, s, nil)
	userList, _ := users.body["users"].([]any)
	if users.status != 200 || len(userList) != 2 || userList[0] != "alice" || userList[1] != "bobby" {
		t.Fatalf("media server users = %d %s", users.status, users.rawBody)
	}
	missingUsers := h.call("GET", "/api/v1/config/media-servers/nope/users", nil, s, nil)
	if missingUsers.status != 200 || len(missingUsers.body["users"].([]any)) != 0 {
		t.Fatalf("missing media users = %d %s", missingUsers.status, missingUsers.rawBody)
	}
	patchedMap := h.call("PATCH", "/api/v1/config/media-servers/"+serverID+"/user-map", map[string]any{
		"userMap": map[string]any{"bob": bob.ID, "alice": adminID},
	}, s, nil)
	if patchedMap.status != 200 {
		t.Fatalf("patch user map = %d %s", patchedMap.status, patchedMap.rawBody)
	}
	usersAfterMap := h.call("GET", "/api/v1/config/media-servers/"+serverID+"/users", nil, s, nil)
	afterList, _ := usersAfterMap.body["users"].([]any)
	if usersAfterMap.status != 200 || len(afterList) != 3 || afterList[0] != "alice" || afterList[1] != "bob" || afterList[2] != "bobby" {
		t.Fatalf("users after map = %d %s", usersAfterMap.status, usersAfterMap.rawBody)
	}
	badMap := h.call("PATCH", "/api/v1/config/media-servers/"+serverID+"/user-map", map[string]any{"userMap": map[string]any{"x": 2}}, s, nil)
	if badMap.status != 400 || errCode(badMap.body) != "validation_error" {
		t.Fatalf("bad user map = %d %s", badMap.status, badMap.rawBody)
	}
	missingMap := h.call("PATCH", "/api/v1/config/media-servers/"+serverID+"/user-map", map[string]any{}, s, nil)
	if missingMap.status != 400 || errCode(missingMap.body) != "validation_error" {
		t.Fatalf("missing user map = %d %s", missingMap.status, missingMap.rawBody)
	}

	// Media identities link/unlink.
	emptyIdentities := h.call("GET", "/api/v1/config/media-identities", nil, s, nil)
	if emptyIdentities.status != 200 || len(emptyIdentities.body["identities"].([]any)) != 0 {
		t.Fatalf("empty identities = %d %s", emptyIdentities.status, emptyIdentities.rawBody)
	}
	linked := h.call("POST", "/api/v1/users/"+bob.ID+"/media-identities", map[string]any{
		"connectionId": serverID, "providerUserId": "plex-user-1", "username": "bobby",
	}, s, nil)
	if linked.status != 200 || linked.body["ok"] != true {
		t.Fatalf("link identity = %d %s", linked.status, linked.rawBody)
	}
	var identityID, identityProvider, identityUsername, identityUser string
	if err := h.raw.QueryRow(ctx, `SELECT id, provider, username, user_id FROM user_media_identities WHERE connection_id = ? AND provider_user_id = 'plex-user-1'`, serverID).
		Scan(&identityID, &identityProvider, &identityUsername, &identityUser); err != nil {
		t.Fatalf("read identity: %v", err)
	}
	if identityProvider != "jellyfin" || identityUsername != "bobby" || identityUser != bob.ID {
		t.Fatalf("identity row = %s %s %s", identityProvider, identityUsername, identityUser)
	}
	var mapped string
	if err := h.raw.QueryRow(ctx, `SELECT user_map_json FROM media_server_connections WHERE id = ?`, serverID).Scan(&mapped); err != nil {
		t.Fatal(err)
	}
	var mappedObj map[string]string
	if err := json.Unmarshal([]byte(mapped), &mappedObj); err != nil ||
		mappedObj["alice"] != adminID || mappedObj["bob"] != bob.ID || mappedObj["bobby"] != bob.ID || mappedObj["plex-user-1"] != bob.ID {
		t.Fatalf("merged user map = %s err=%v", mapped, err)
	}
	var relinkedUser string
	if err := h.raw.QueryRow(ctx, `SELECT user_id FROM watch_history WHERE id = 'wh2'`).Scan(&relinkedUser); err != nil || relinkedUser != bob.ID {
		t.Fatalf("watch history user_id = %q err=%v", relinkedUser, err)
	}
	var linkAuditTarget, linkAuditDetail string
	if err := h.raw.QueryRow(ctx, `SELECT target, detail FROM audit_log WHERE action = 'user.media_identity.linked'`).Scan(&linkAuditTarget, &linkAuditDetail); err != nil ||
		linkAuditTarget != bob.ID || !strings.Contains(linkAuditDetail, `"connectionId":"`+serverID+`"`) || !strings.Contains(linkAuditDetail, `"username":"bobby"`) {
		t.Fatalf("link audit = %q %q err=%v", linkAuditTarget, linkAuditDetail, err)
	}
	var identitySyncJobs int
	if err := h.raw.QueryRow(ctx, `SELECT COUNT(*) FROM jobs WHERE type = 'watch.sync' AND payload = ?`, `{"id":"`+serverID+`"}`).Scan(&identitySyncJobs); err != nil || identitySyncJobs < 3 {
		t.Fatalf("watch.sync jobs after link = %d err=%v", identitySyncJobs, err)
	}
	identities := h.call("GET", "/api/v1/config/media-identities", nil, s, nil)
	identityRows, _ := identities.body["identities"].([]any)
	if identities.status != 200 || len(identityRows) != 1 {
		t.Fatalf("identities = %d %s", identities.status, identities.rawBody)
	}
	identityRow, _ := identityRows[0].(map[string]any)
	if identityRow["id"] != identityID || identityRow["connection_name"] != "Jellyfin" || identityRow["user_username"] != "bob" || identityRow["provider"] != "jellyfin" {
		t.Fatalf("identity row = %v", identityRow)
	}
	// Conflict update reassigns the existing identity.
	relinked := h.call("POST", "/api/v1/users/"+adminID+"/media-identities", map[string]any{
		"connectionId": serverID, "providerUserId": "plex-user-1", "username": "bobby-admin",
	}, s, nil)
	if relinked.status != 200 {
		t.Fatalf("relink identity = %d %s", relinked.status, relinked.rawBody)
	}
	var identityCount int
	if err := h.raw.QueryRow(ctx, `SELECT COUNT(*) FROM user_media_identities WHERE connection_id = ? AND provider_user_id = 'plex-user-1'`, serverID).Scan(&identityCount); err != nil || identityCount != 1 {
		t.Fatalf("identity count after relink = %d err=%v", identityCount, err)
	}
	if err := h.raw.QueryRow(ctx, `SELECT user_id, username FROM user_media_identities WHERE id = ?`, identityID).Scan(&identityUser, &identityUsername); err != nil ||
		identityUser != adminID || identityUsername != "bobby-admin" {
		t.Fatalf("relinked identity = %s %s err=%v", identityUser, identityUsername, err)
	}
	linkMissingUser := h.call("POST", "/api/v1/users/nope/media-identities", map[string]any{"connectionId": serverID, "providerUserId": "p", "username": "u"}, s, nil)
	if linkMissingUser.status != 404 || errMessage(linkMissingUser.body) != "User not found" {
		t.Fatalf("link missing user = %d %s", linkMissingUser.status, linkMissingUser.rawBody)
	}
	linkMissingConn := h.call("POST", "/api/v1/users/"+bob.ID+"/media-identities", map[string]any{"connectionId": "nope", "providerUserId": "p", "username": "u"}, s, nil)
	if linkMissingConn.status != 404 || errMessage(linkMissingConn.body) != "Media server not found" {
		t.Fatalf("link missing connection = %d %s", linkMissingConn.status, linkMissingConn.rawBody)
	}
	linkBad := h.call("POST", "/api/v1/users/"+bob.ID+"/media-identities", map[string]any{"connectionId": serverID, "providerUserId": "", "username": "u"}, s, nil)
	if linkBad.status != 400 || errCode(linkBad.body) != "validation_error" {
		t.Fatalf("link bad body = %d %s", linkBad.status, linkBad.rawBody)
	}
	unlinked := h.call("DELETE", "/api/v1/users/"+adminID+"/media-identities/"+identityID, nil, s, nil)
	if unlinked.status != 200 || unlinked.body["ok"] != true {
		t.Fatalf("unlink identity = %d %s", unlinked.status, unlinked.rawBody)
	}
	var remaining int
	if err := h.raw.QueryRow(ctx, `SELECT COUNT(*) FROM user_media_identities WHERE id = ?`, identityID).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("identity remaining = %d err=%v", remaining, err)
	}
	if err := h.raw.QueryRow(ctx, `SELECT user_map_json FROM media_server_connections WHERE id = ?`, serverID).Scan(&mapped); err != nil {
		t.Fatal(err)
	}
	mappedObj = map[string]string{}
	_ = json.Unmarshal([]byte(mapped), &mappedObj)
	if _, present := mappedObj["bobby-admin"]; present {
		t.Fatalf("unlinked username still in map: %s", mapped)
	}
	if _, present := mappedObj["plex-user-1"]; present {
		t.Fatalf("unlinked provider id still in map: %s", mapped)
	}
	if mappedObj["alice"] != adminID {
		t.Fatalf("unrelated mapping removed: %s", mapped)
	}
	missingUnlink := h.call("DELETE", "/api/v1/users/"+adminID+"/media-identities/nope", nil, s, nil)
	if missingUnlink.status != 404 || errMessage(missingUnlink.body) != "Media account not found" {
		t.Fatalf("missing unlink = %d %s", missingUnlink.status, missingUnlink.rawBody)
	}
	deleteServer := h.call("DELETE", "/api/v1/config/media-servers/"+serverID, nil, s, nil)
	if deleteServer.status != 200 || deleteServer.body["ok"] != true {
		t.Fatalf("delete media server = %d %s", deleteServer.status, deleteServer.rawBody)
	}

	// Playback module disabled gates config changes.
	h2 := newHarnessWithOverrides(t, map[string]bool{"playback": false})
	s2 := h2.setupAdmin()
	disabledSave := h2.call("POST", "/api/v1/config/media-servers", map[string]any{"provider": "plex", "name": "Plex", "url": "http://plex"}, s2, nil)
	if disabledSave.status != 200 {
		t.Fatalf("disabled playback save media server = %d %s", disabledSave.status, disabledSave.rawBody)
	}
	disabledID, _ := disabledSave.body["id"].(string)
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{"PATCH", "/api/v1/config/media-servers/" + disabledID, map[string]any{"shareWatched": true}},
		{"POST", "/api/v1/config/media-servers/watched-sync", nil},
		{"POST", "/api/v1/config/media-servers/" + disabledID + "/sync", nil},
	} {
		res := h2.call(tc.method, tc.path, tc.body, s2, nil)
		if res.status != 400 || errCode(res.body) != "bad_request" ||
			errMessage(res.body) != "Playback tracking is disabled in this deployment" {
			t.Fatalf("disabled playback %s %s = %d %s", tc.method, tc.path, res.status, res.rawBody)
		}
	}
	disabledList := h2.call("GET", "/api/v1/config/media-servers", nil, s2, nil)
	disabledRows, _ := disabledList.body2()
	if disabledList.status != 200 || len(disabledRows) != 1 {
		t.Fatalf("disabled playback list = %d %s", disabledList.status, disabledList.rawBody)
	}
}

func TestImportListsAndSystemMiscRoutes(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()

	// Import list validation and CRUD.
	emptyLists := h.call("GET", "/api/v1/config/import-lists", nil, s, nil)
	if emptyLists.status != 200 || strings.TrimSpace(string(emptyLists.rawBody)) != "[]" {
		t.Fatalf("empty import lists = %d %s", emptyLists.status, emptyLists.rawBody)
	}
	for _, payload := range []map[string]any{
		{"name": "X", "kind": "nope"},
		{"kind": "tmdb-trending-movie"},
		{"name": "X", "kind": "tmdb-trending-movie", "syncIntervalMin": 10},
		{"name": "X", "kind": "tmdb-trending-movie", "syncIntervalMin": 15.5},
	} {
		bad := h.call("POST", "/api/v1/config/import-lists", payload, s, nil)
		if bad.status != 400 || errCode(bad.body) != "validation_error" {
			t.Fatalf("bad import list %v = %d %s", payload, bad.status, bad.rawBody)
		}
	}
	spaceName := h.call("POST", "/api/v1/config/import-lists", map[string]any{"name": " ", "kind": "tmdb-trending-movie"}, s, nil)
	if spaceName.status != 400 || errMessage(spaceName.body) != "List name is required" {
		t.Fatalf("space import list name = %d %s", spaceName.status, spaceName.rawBody)
	}
	rootPath := t.TempDir()
	rootRes := h.call("POST", "/api/v1/config/root-folders", map[string]any{"path": rootPath, "category": "movies"}, s, nil)
	if rootRes.status != 200 {
		t.Fatalf("create root = %d %s", rootRes.status, rootRes.rawBody)
	}
	rootID, _ := rootRes.body["id"].(string)
	profiles := h.call("GET", "/api/v1/config/quality-profiles", nil, s, nil)
	profileRows, _ := profiles.body2()
	profileID, _ := profileRows[0].(map[string]any)["id"].(string)
	created := h.call("POST", "/api/v1/config/import-lists", map[string]any{
		"name": "Trending Movies", "kind": "tmdb-trending-movie", "enabled": true, "autoMonitor": true,
		"syncIntervalMin": 60, "rootFolderId": rootID, "qualityProfileId": profileID,
	}, s, nil)
	if created.status != 200 {
		t.Fatalf("create import list = %d %s", created.status, created.rawBody)
	}
	listID, _ := created.body["id"].(string)
	if listID == "" || created.body["name"] != "Trending Movies" || created.body["kind"] != "tmdb-trending-movie" ||
		created.body["autoMonitor"] != true || created.body["syncIntervalMin"].(float64) != 60 ||
		created.body["enabled"] != true || created.body["lastSyncAt"] != nil {
		t.Fatalf("created import list = %s", created.rawBody)
	}
	settings, _ := created.body["settings"].(map[string]any)
	if settings == nil || settings["rootFolderId"] != rootID || settings["qualityProfileId"] != profileID {
		t.Fatalf("import list settings = %v", created.body["settings"])
	}
	listedLists := h.call("GET", "/api/v1/config/import-lists", nil, s, nil)
	listRows, _ := listedLists.body2()
	if listedLists.status != 200 || len(listRows) != 1 || listRows[0].(map[string]any)["id"] != listID {
		t.Fatalf("list import lists = %d %s", listedLists.status, listedLists.rawBody)
	}
	// Update with autoMonitor false and no root folder settings.
	updatedList := h.call("POST", "/api/v1/config/import-lists", map[string]any{
		"id": listID, "name": "Popular Movies", "kind": "tmdb-popular-movie", "autoMonitor": false, "enabled": false,
	}, s, nil)
	if updatedList.status != 200 || updatedList.body["name"] != "Popular Movies" || updatedList.body["kind"] != "tmdb-popular-movie" ||
		updatedList.body["autoMonitor"] != false || updatedList.body["enabled"] != false ||
		updatedList.body["syncIntervalMin"].(float64) != 1440 {
		t.Fatalf("updated import list = %d %s", updatedList.status, updatedList.rawBody)
	}
	if settings, _ := updatedList.body["settings"].(map[string]any); settings == nil || len(settings) != 0 {
		t.Fatalf("updated import list settings = %v", updatedList.body["settings"])
	}
	syncRes := h.call("POST", "/api/v1/config/import-lists/"+listID+"/sync", nil, s, nil)
	if syncRes.status != 200 || syncRes.body["jobId"] == "" || syncRes.body["jobId"] == nil {
		t.Fatalf("sync import list = %d %s", syncRes.status, syncRes.rawBody)
	}
	jobID, _ := syncRes.body["jobId"].(string)
	var jobType, jobCategory, jobPayload string
	var jobPriority, jobTimeout int
	if err := h.raw.QueryRow(ctx, `SELECT type, category, priority, payload, timeout_ms FROM jobs WHERE id = ?`, jobID).
		Scan(&jobType, &jobCategory, &jobPriority, &jobPayload, &jobTimeout); err != nil {
		t.Fatalf("read import list job: %v", err)
	}
	if jobType != "import_list.sync" || jobCategory != "user" || jobPriority != 8 ||
		jobPayload != `{"id":"`+listID+`"}` || jobTimeout != 1800000 {
		t.Fatalf("import list job = %s %s %d %s %d", jobType, jobCategory, jobPriority, jobPayload, jobTimeout)
	}
	secondSync := h.call("POST", "/api/v1/config/import-lists/"+listID+"/sync", nil, s, nil)
	if secondSync.status != 200 || secondSync.body["jobId"] == jobID {
		t.Fatalf("second import list sync = %d %s", secondSync.status, secondSync.rawBody)
	}
	deletedList := h.call("DELETE", "/api/v1/config/import-lists/"+listID, nil, s, nil)
	if deletedList.status != 200 || deletedList.body["ok"] != true {
		t.Fatalf("delete import list = %d %s", deletedList.status, deletedList.rawBody)
	}

	// Activity, trace, decisions.
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO library_items (id, kind, title, sort_title, status, monitored, images, tags, genres, studios, added_at, updated_at)
		 VALUES ('sys-movie', 'movie', 'Sys Movie', 'sys movie', 'released', 1, '[]', '[]', '[]', '[]', 1, 1),
		        ('sys-series', 'series', 'Sys Show', 'sys show', 'released', 1, '[]', '[]', '[]', '[]', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO activity (id, at, level, category, title, message, item_id) VALUES
		 ('act1', 100, 'info', 'library', 'First', 'Message 1', 'sys-movie'),
		 ('act2', 200, 'warn', 'download', 'Second', 'Message 2', NULL),
		 ('act3', 300, 'error', 'vpn', 'Third', 'Message 3', NULL)`); err != nil {
		t.Fatal(err)
	}
	activity := h.call("GET", "/api/v1/activity?limit=2", nil, s, nil)
	activityRows, _ := activity.body2()
	if activity.status != 200 || len(activityRows) != 2 || activityRows[0].(map[string]any)["id"] != "act3" {
		t.Fatalf("activity = %d %s", activity.status, activity.rawBody)
	}
	filteredActivity := h.call("GET", "/api/v1/activity?category=library&level=info", nil, s, nil)
	filteredRows, _ := filteredActivity.body2()
	if filteredActivity.status != 200 || len(filteredRows) != 1 ||
		filteredRows[0].(map[string]any)["item_kind"] != "movie" ||
		filteredRows[0].(map[string]any)["id"] != "act1" {
		t.Fatalf("filtered activity = %d %s", filteredActivity.status, filteredActivity.rawBody)
	}
	badActivity := h.call("GET", "/api/v1/activity?limit=abc", nil, s, nil)
	if badActivity.status != 400 || errCode(badActivity.body) != "validation_error" {
		t.Fatalf("bad activity limit = %d %s", badActivity.status, badActivity.rawBody)
	}
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO release_decisions (id, item_id, source, release, score, accepted, reasons, created_at) VALUES
		 ('dec1', 'sys-movie', 'search', '{"title":"Sys Movie","size":100}', 90, 1, '[{"rule":"Quality","status":"pass"}]', 10),
		 ('dec2', NULL, 'search', '{"title":"Standalone"}', 0, 0, NULL, 20)`); err != nil {
		t.Fatal(err)
	}
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO grabs (id, decision_id, download_client_id, download_id, added_at, status, failure_reason)
		 VALUES ('grab1', 'dec1', 'qbt', 'ext1', 10, 'queued', NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO downloads (id, grab_id, client_id, external_id, title, kind, size, downloaded, uploaded, ratio, speed, eta, status, last_update_at)
		 VALUES ('dl1', 'grab1', 'qbt', 'ext1', 'Sys Movie', 'torrent', 100, 0, 0, 0, 0, NULL, 'downloading', 10)`); err != nil {
		t.Fatal(err)
	}
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO activity (id, at, level, category, title, message, grab_id) VALUES ('gact1', 50, 'info', 'grab', 'Grabbed', 'via qbt', 'grab1')`); err != nil {
		t.Fatal(err)
	}
	trace := h.call("GET", "/api/v1/activity/trace/grab1", nil, s, nil)
	if trace.status != 200 || trace.body["grab"].(map[string]any)["id"] != "grab1" ||
		trace.body["decision"].(map[string]any)["id"] != "dec1" ||
		trace.body["download"].(map[string]any)["id"] != "dl1" ||
		len(trace.body["activity"].([]any)) != 1 {
		t.Fatalf("activity trace = %d %s", trace.status, trace.rawBody)
	}
	missingTrace := h.call("GET", "/api/v1/activity/trace/nope", nil, s, nil)
	if missingTrace.status != 200 || missingTrace.body["grab"] != nil ||
		len(missingTrace.body["activity"].([]any)) != 0 ||
		len(missingTrace.body) != 1 {
		t.Fatalf("missing trace = %d %s", missingTrace.status, missingTrace.rawBody)
	}
	decisions := h.call("GET", "/api/v1/decisions?limit=10", nil, s, nil)
	decisionRows, _ := decisions.body2()
	if decisions.status != 200 || len(decisionRows) != 2 || decisionRows[0].(map[string]any)["id"] != "dec2" {
		t.Fatalf("decisions = %d %s", decisions.status, decisions.rawBody)
	}
	dec2, _ := decisionRows[0].(map[string]any)
	dec1, _ := decisionRows[1].(map[string]any)
	if dec2["release"].(map[string]any)["title"] != "Standalone" || len(dec2["reasons"].([]any)) != 0 ||
		dec1["release"].(map[string]any)["title"] != "Sys Movie" || len(dec1["reasons"].([]any)) != 1 {
		t.Fatalf("decisions parsed = %s", decisions.rawBody)
	}
	filteredDecisions := h.call("GET", "/api/v1/decisions?itemId=sys-movie", nil, s, nil)
	filteredDecisionRows, _ := filteredDecisions.body2()
	if filteredDecisions.status != 200 || len(filteredDecisionRows) != 1 || filteredDecisionRows[0].(map[string]any)["id"] != "dec1" {
		t.Fatalf("filtered decisions = %d %s", filteredDecisions.status, filteredDecisions.rawBody)
	}
	badDecisions := h.call("GET", "/api/v1/decisions?limit=abc", nil, s, nil)
	if badDecisions.status != 400 || errCode(badDecisions.body) != "validation_error" {
		t.Fatalf("bad decisions limit = %d %s", badDecisions.status, badDecisions.rawBody)
	}

	// System storage overview.
	missingRootPath := rootPath + "-missing"
	missingRootRes := h.call("POST", "/api/v1/config/root-folders", map[string]any{"path": missingRootPath, "category": "series"}, s, nil)
	if missingRootRes.status != 200 {
		t.Fatalf("create missing root = %d %s", missingRootRes.status, missingRootRes.rawBody)
	}
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO media_files (id, path, size, mtime, item_id, status, added_at, last_seen_at) VALUES
		 ('sys-f1', '/media/sys1.mkv', 100, 1, 'sys-movie', 'ok', 1, 1),
		 ('sys-f2', '/media/sys2.mkv', 500, 1, 'sys-series', 'ok', 1, 1),
		 ('sys-f3', '/media/sys3.mkv', 700, 1, 'sys-movie', 'missing', 1, 1)`,
	); err != nil {
		t.Fatal(err)
	}
	sysStorage := h.call("GET", "/api/v1/system/storage", nil, s, nil)
	if sysStorage.status != 200 {
		t.Fatalf("system storage = %d %s", sysStorage.status, sysStorage.rawBody)
	}
	storageRoots, _ := sysStorage.body["roots"].([]any)
	if len(storageRoots) != 2 || sysStorage.body["totalLibraryBytes"].(float64) != 600 {
		t.Fatalf("system storage roots/total = %s", sysStorage.rawBody)
	}
	filesystems, _ := sysStorage.body["filesystems"].([]any)
	if len(filesystems) != 2 {
		t.Fatalf("system storage filesystems = %s", sysStorage.rawBody)
	}
	foundFS, foundMissingFS := false, false
	for _, entry := range filesystems {
		row := entry.(map[string]any)
		if row["root"] == rootPath {
			foundFS = row["totalBytes"] != nil && row["freeBytes"] != nil && row["usedBytes"] != nil && row["error"] == nil
		}
		if row["root"] == missingRootPath {
			foundMissingFS = row["error"] != nil && row["totalBytes"] == nil
		}
	}
	if !foundFS || !foundMissingFS {
		t.Fatalf("system storage filesystems = %s", sysStorage.rawBody)
	}
	byKind, _ := sysStorage.body["byKind"].([]any)
	kindMap := map[string]map[string]any{}
	for _, entry := range byKind {
		row := entry.(map[string]any)
		kindMap[row["kind"].(string)] = row
	}
	if kindMap["movie"]["bytes"].(float64) != 100 || kindMap["movie"]["files"].(float64) != 1 ||
		kindMap["series"]["bytes"].(float64) != 500 || kindMap["series"]["files"].(float64) != 1 {
		t.Fatalf("system storage byKind = %v", kindMap)
	}
	largest, _ := sysStorage.body["largestItems"].([]any)
	if len(largest) != 2 || largest[0].(map[string]any)["item_id"] != "sys-series" ||
		largest[0].(map[string]any)["bytes"].(float64) != 500 ||
		largest[1].(map[string]any)["item_id"] != "sys-movie" {
		t.Fatalf("system storage largest = %s", sysStorage.rawBody)
	}

	// System scan list/start, analyze, purge titles.
	scan := h.call("GET", "/api/v1/system/scan?status=ok&limit=10", nil, s, nil)
	scanRows, _ := scan.body2()
	if scan.status != 200 || len(scanRows) != 2 {
		t.Fatalf("system scan list = %d %s", scan.status, scan.rawBody)
	}
	scanRow, _ := scanRows[0].(map[string]any)
	if scanRow["path"] == nil || scanRow["status"] != "ok" || scanRow["item_id"] == nil {
		t.Fatalf("system scan row = %v", scanRow)
	}
	scanAll := h.call("GET", "/api/v1/system/scan", nil, s, nil)
	scanAllRows, _ := scanAll.body2()
	if scanAll.status != 200 || len(scanAllRows) != 3 {
		t.Fatalf("system scan all = %d %s", scanAll.status, scanAll.rawBody)
	}
	badScan := h.call("GET", "/api/v1/system/scan?limit=abc", nil, s, nil)
	if badScan.status != 400 || errCode(badScan.body) != "validation_error" {
		t.Fatalf("bad scan limit = %d %s", badScan.status, badScan.rawBody)
	}
	scanStart := h.call("POST", "/api/v1/system/scan", map[string]any{"rootFolderId": rootID}, s, nil)
	if scanStart.status != 200 || scanStart.body["jobId"] == nil {
		t.Fatalf("scan start = %d %s", scanStart.status, scanStart.rawBody)
	}
	scanJobID, _ := scanStart.body["jobId"].(string)
	var scanJobType, scanJobCategory, scanJobDedupe, scanJobPayload string
	var scanJobPriority, scanJobTimeout int
	if err := h.raw.QueryRow(ctx, `SELECT type, category, priority, dedupe_key, payload, timeout_ms FROM jobs WHERE id = ?`, scanJobID).
		Scan(&scanJobType, &scanJobCategory, &scanJobPriority, &scanJobDedupe, &scanJobPayload, &scanJobTimeout); err != nil {
		t.Fatalf("read scan job: %v", err)
	}
	var scanPayloadMap map[string]any
	if err := json.Unmarshal([]byte(scanJobPayload), &scanPayloadMap); err != nil ||
		scanPayloadMap["rootFolderId"] != rootID || scanPayloadMap["path"] != rootPath || scanPayloadMap["kind"] != "movie" {
		t.Fatalf("scan payload = %s err=%v", scanJobPayload, err)
	}
	if scanJobType != "scan.library" || scanJobCategory != "user" || scanJobPriority != 8 ||
		scanJobDedupe != "scan:"+rootID || scanJobTimeout != 3600000 {
		t.Fatalf("scan job = %s %s %d %s %d", scanJobType, scanJobCategory, scanJobPriority, scanJobDedupe, scanJobTimeout)
	}
	scanAgain := h.call("POST", "/api/v1/system/scan", map[string]any{"rootFolderId": rootID}, s, nil)
	if scanAgain.status != 200 || scanAgain.body["jobId"] != nil {
		t.Fatalf("scan dedupe = %d %s", scanAgain.status, scanAgain.rawBody)
	}
	unknownScan := h.call("POST", "/api/v1/system/scan", map[string]any{"rootFolderId": "nope"}, s, nil)
	if unknownScan.status != 200 || unknownScan.body["error"] != "Root folder not found" {
		t.Fatalf("unknown scan root = %d %s", unknownScan.status, unknownScan.rawBody)
	}
	badScanBody := h.call("POST", "/api/v1/system/scan", map[string]any{}, s, nil)
	if badScanBody.status != 400 || errCode(badScanBody.body) != "validation_error" {
		t.Fatalf("bad scan body = %d %s", badScanBody.status, badScanBody.rawBody)
	}
	analyze := h.call("POST", "/api/v1/system/analyze/sys-f1", nil, s, nil)
	if analyze.status != 200 || analyze.body["jobId"] == nil {
		t.Fatalf("analyze = %d %s", analyze.status, analyze.rawBody)
	}
	analyzeJobID, _ := analyze.body["jobId"].(string)
	var analyzeType, analyzeDedupe, analyzePayload, analyzeResources string
	if err := h.raw.QueryRow(ctx, `SELECT type, dedupe_key, payload, resources FROM jobs WHERE id = ?`, analyzeJobID).
		Scan(&analyzeType, &analyzeDedupe, &analyzePayload, &analyzeResources); err != nil {
		t.Fatalf("read analyze job: %v", err)
	}
	if analyzeType != "media.analyze" || analyzeDedupe != "analyze:/media/sys1.mkv" ||
		analyzeResources != `["ffprobe"]` || !strings.Contains(analyzePayload, `"mediaFileId":"sys-f1"`) {
		t.Fatalf("analyze job = %s %s %s %s", analyzeType, analyzeDedupe, analyzePayload, analyzeResources)
	}
	missingAnalyze := h.call("POST", "/api/v1/system/analyze/nope", nil, s, nil)
	if missingAnalyze.status != 200 || missingAnalyze.body["error"] != "File not found" {
		t.Fatalf("missing analyze = %d %s", missingAnalyze.status, missingAnalyze.rawBody)
	}
	// Purge-titles single file route.
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO media_files (id, path, size, mtime, item_id, status, added_at, last_seen_at) VALUES
		 ('sys-mkv', '/media/sys.mkv', 100, 1, 'sys-movie', 'ok', 1, 1),
		 ('sys-mp4', '/media/sys.mp4', 100, 1, 'sys-movie', 'ok', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	purgeMKV := h.call("POST", "/api/v1/system/purge-titles/sys-mkv", nil, s, nil)
	if purgeMKV.status != 200 || purgeMKV.body["queued"] != true || purgeMKV.body["files"].(float64) != 1 ||
		purgeMKV.body["jobId"] == nil {
		t.Fatalf("purge mkv = %d %s", purgeMKV.status, purgeMKV.rawBody)
	}
	purgeJobID, _ := purgeMKV.body["jobId"].(string)
	var purgePayload string
	if err := h.raw.QueryRow(ctx, `SELECT payload FROM jobs WHERE id = ?`, purgeJobID).Scan(&purgePayload); err != nil ||
		!strings.Contains(purgePayload, `"itemId":"sys-movie"`) || !strings.Contains(purgePayload, `"source":"manual"`) {
		t.Fatalf("purge payload = %s err=%v", purgePayload, err)
	}
	purgeMP4 := h.call("POST", "/api/v1/system/purge-titles/sys-mp4", nil, s, nil)
	if purgeMP4.status != 200 || purgeMP4.body["jobId"] != nil || purgeMP4.body["queued"] != false || purgeMP4.body["files"].(float64) != 0 {
		t.Fatalf("purge mp4 = %d %s", purgeMP4.status, purgeMP4.rawBody)
	}
	missingPurge := h.call("POST", "/api/v1/system/purge-titles/nope", nil, s, nil)
	if missingPurge.status != 200 || missingPurge.body["error"] != "File not found" {
		t.Fatalf("missing purge = %d %s", missingPurge.status, missingPurge.rawBody)
	}

	// Media file analysis lookup.
	mediaPath := filepath.Join(t.TempDir(), "sample.mkv")
	if err := os.WriteFile(mediaPath, []byte("video-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	mediaInfo, err := os.Stat(mediaPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO media_files (id, path, size, mtime, item_id, status, added_at, last_seen_at) VALUES ('sys-analysis', ?, ?, ?, 'sys-movie', 'ok', 1, 1)`,
		mediaPath, mediaInfo.Size(), mediaInfo.ModTime().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO media_analysis (id, path, size, mtime, dev, inode, analyzer_version, video, audio, subtitles, container, duration_ms, bitrate, hdr, audio_languages, audio_language_confidence, completeness, analyzed_at)
		 VALUES ('ma1', ?, ?, ?, '', '', 'ffprobe-2', '{"codec":"h264","width":1920,"height":1080,"frameRate":23.976,"bitDepth":8}', '[]', '[]', 'mkv', 60000, 1000, '["hdr10"]', '["en"]', 'verified', 'full', 123)`,
		mediaPath, mediaInfo.Size(), mediaInfo.ModTime().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	analysis := h.call("GET", "/api/v1/media-files/sys-analysis/analysis", nil, s, nil)
	if analysis.status != 200 || analysis.body["reason"] != "hit" {
		t.Fatalf("analysis hit = %d %s", analysis.status, analysis.rawBody)
	}
	identity, _ := analysis.body["identity"].(map[string]any)
	cached, _ := analysis.body["cached"].(map[string]any)
	if identity == nil || identity["path"] != mediaPath || identity["size"].(float64) != float64(mediaInfo.Size()) ||
		identity["mtime"].(float64) != float64(mediaInfo.ModTime().UnixMilli()) ||
		identity["dev"] != "" || identity["inode"] != "" {
		t.Fatalf("analysis identity = %v", analysis.body["identity"])
	}
	if cached == nil || cached["videoCodec"] != "h264" || cached["width"].(float64) != 1920 ||
		cached["height"].(float64) != 1080 || cached["resolution"].(float64) != 1080 ||
		cached["frameRate"].(float64) != 23.976 || cached["bitDepth"].(float64) != 8 ||
		len(cached["hdr"].([]any)) != 1 || cached["container"] != "mkv" ||
		cached["durationMs"].(float64) != 60000 || cached["bitrate"].(float64) != 1000 ||
		cached["audioLanguageConfidence"] != "verified" || cached["analyzedAt"].(float64) != 123 ||
		cached["analyzerVersion"] != "ffprobe-2" || len(cached["titles"].([]any)) != 0 {
		t.Fatalf("analysis cached = %s", analysis.rawBody)
	}
	// Change mtime -> changed.
	if err := os.Chtimes(mediaPath, mediaInfo.ModTime(), mediaInfo.ModTime().Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	changed := h.call("GET", "/api/v1/media-files/sys-analysis/analysis", nil, s, nil)
	if changed.status != 200 || changed.body["reason"] != "changed" || changed.body["cached"] != nil {
		t.Fatalf("analysis changed = %d %s", changed.status, changed.rawBody)
	}
	// Missing media file id returns File not found.
	missingAnalysis := h.call("GET", "/api/v1/media-files/nope/analysis", nil, s, nil)
	if missingAnalysis.status != 200 || missingAnalysis.body["error"] != "File not found" {
		t.Fatalf("missing analysis file = %d %s", missingAnalysis.status, missingAnalysis.rawBody)
	}
	noCachePath := filepath.Join(t.TempDir(), "nocache.mkv")
	if err := os.WriteFile(noCachePath, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := h.raw.Exec(ctx, `INSERT INTO media_files (id, path, size, mtime, status, added_at, last_seen_at) VALUES ('sys-nocache', ?, 1, 1, 'unmapped', 1, 1)`, noCachePath); err != nil {
		t.Fatal(err)
	}
	noCache := h.call("GET", "/api/v1/media-files/sys-nocache/analysis", nil, s, nil)
	if noCache.status != 200 || noCache.body["reason"] != "miss" || noCache.body["cached"] != nil {
		t.Fatalf("analysis miss = %d %s", noCache.status, noCache.rawBody)
	}

	// Backups and logs (admin only).
	backups := h.call("GET", "/api/v1/system/backups", nil, s, nil)
	if backups.status != 200 || strings.TrimSpace(string(backups.rawBody)) != "[]" {
		t.Fatalf("empty backups = %d %s", backups.status, backups.rawBody)
	}
	if _, err := h.raw.Exec(ctx, `INSERT INTO backups (id, at, path, size, kind, status) VALUES ('b1', 100, '/backup.db', 10, 'db', 'ok')`); err != nil {
		t.Fatal(err)
	}
	backupsList := h.call("GET", "/api/v1/system/backups", nil, s, nil)
	backupRows, _ := backupsList.body2()
	if backupsList.status != 200 || len(backupRows) != 1 || backupRows[0].(map[string]any)["id"] != "b1" {
		t.Fatalf("backups = %d %s", backupsList.status, backupsList.rawBody)
	}
	backupStart := h.call("POST", "/api/v1/system/backup", nil, s, nil)
	if backupStart.status != 200 || backupStart.body["jobId"] == nil {
		t.Fatalf("backup start = %d %s", backupStart.status, backupStart.rawBody)
	}
	backupJobID, _ := backupStart.body["jobId"].(string)
	var backupJobType, backupDedupe string
	var backupTimeout int
	if err := h.raw.QueryRow(ctx, `SELECT type, dedupe_key, timeout_ms FROM jobs WHERE id = ?`, backupJobID).Scan(&backupJobType, &backupDedupe, &backupTimeout); err != nil ||
		backupJobType != "system.backup" || backupDedupe != "system.backup" || backupTimeout != 600000 {
		t.Fatalf("backup job = %s %s %d err=%v", backupJobType, backupDedupe, backupTimeout, err)
	}
	backupAgain := h.call("POST", "/api/v1/system/backup", nil, s, nil)
	if backupAgain.status != 200 || backupAgain.body["jobId"] != nil {
		t.Fatalf("backup dedupe = %d %s", backupAgain.status, backupAgain.rawBody)
	}
	logs := h.call("GET", "/api/v1/system/logs?limit=10", nil, s, nil)
	logRows, _ := logs.body2()
	if logs.status != 200 || len(logRows) != 2 {
		t.Fatalf("system logs = %d %s", logs.status, logs.rawBody)
	}
	for _, entry := range logRows {
		row := entry.(map[string]any)
		if row["level"] != "warn" && row["level"] != "error" {
			t.Fatalf("system logs included non-warn row: %v", row)
		}
	}
	badLogs := h.call("GET", "/api/v1/system/logs?limit=abc", nil, s, nil)
	if badLogs.status != 400 || errCode(badLogs.body) != "validation_error" {
		t.Fatalf("bad logs limit = %d %s", badLogs.status, badLogs.rawBody)
	}
	if _, err := h.auth.CreateUser(ctx, auth.CreateUserInput{Username: "worker", Password: "password123", Role: auth.RoleUser, AccessScope: auth.ScopeFull}); err != nil {
		t.Fatal(err)
	}
	worker := loginAs(t, h, "worker", "password123")
	if res := h.call("GET", "/api/v1/system/logs", nil, worker, nil); res.status != 403 {
		t.Fatalf("worker logs = %d %s", res.status, res.rawBody)
	}
	if res := h.call("GET", "/api/v1/system/backups", nil, worker, nil); res.status != 403 {
		t.Fatalf("worker backups = %d %s", res.status, res.rawBody)
	}
	if res := h.call("GET", "/api/v1/system/storage", nil, worker, nil); res.status != 200 {
		t.Fatalf("worker system storage = %d %s", res.status, res.rawBody)
	}
	if res := h.call("POST", "/api/v1/system/scan", map[string]any{"rootFolderId": rootID}, worker, nil); res.status != 403 {
		t.Fatalf("worker scan start = %d %s", res.status, res.rawBody)
	}
}
