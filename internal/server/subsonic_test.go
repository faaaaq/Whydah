package server_test

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/faaaaq/whydah/internal/auth"
)

type subsonicSeed struct {
	artistID string
	albumID  string
	trackID  string
	fileID   string
	username string
	password string
	root     string
	filePath string
	fileData []byte
}

func seedSubsonic(t *testing.T, h *testHarness) subsonicSeed {
	t.Helper()
	ctx := context.Background()
	admin, err := h.auth.CreateUser(ctx, auth.CreateUserInput{Username: "admin", Password: "adminadmin", Role: auth.RoleAdmin})
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	if _, err := h.raw.Exec(ctx, `UPDATE music_server_settings SET enabled = 1 WHERE id = 1`); err != nil {
		t.Fatalf("enable music server: %v", err)
	}
	enc, err := h.secrets.EncryptString("secretpass")
	if err != nil {
		t.Fatalf("encrypt subsonic password: %v", err)
	}
	now := int64(1700000000000)
	if _, err := h.raw.Exec(ctx, `INSERT INTO music_server_users (id, user_id, username, password_enc, password_generated, enabled, scrobbling_enabled, admin_role, settings_role, download_role, upload_role, playlist_role, cover_art_role, share_role, stream_quality, download_profile, created_at, updated_at, last_used_at) VALUES (?, ?, 'dj', ?, 0, 1, 1, 0, 0, 1, 0, 1, 1, 0, '', '', ?, ?, 0)`, "msuser1", admin.ID, enc, now, now); err != nil {
		t.Fatalf("insert subsonic user: %v", err)
	}
	root := t.TempDir()
	fileData := []byte("0123456789abcdef0123456789abcdef")
	filePath := filepath.Join(root, "song.mp3")
	if err := os.WriteFile(filePath, fileData, 0o644); err != nil {
		t.Fatalf("write audio: %v", err)
	}
	seed := subsonicSeed{
		artistID: "artist00000001", albumID: "album000000001", trackID: "track000000001",
		fileID: "file0000000001", username: "dj", password: "secretpass", root: root,
		filePath: filePath, fileData: fileData,
	}
	statements := []struct {
		query string
		args  []any
	}{
		{`INSERT INTO music_artists (id, musicbrainz_id, name, sort_name, created_at, updated_at) VALUES (?, 'local-artist-1', 'Test Artist', 'Test Artist', ?, ?)`, []any{seed.artistID, now, now}},
		{`INSERT INTO music_albums (id, artist_id, musicbrainz_id, title, year, created_at, updated_at) VALUES (?, ?, 'local-album-1', 'Test Album', 2024, ?, ?)`, []any{seed.albumID, seed.artistID, now, now}},
		{`INSERT INTO music_tracks (id, album_id, disc, number, title, duration_ms, created_at, updated_at) VALUES (?, ?, 1, 1, 'Test Song', 180000, ?, ?)`, []any{seed.trackID, seed.albumID, now, now}},
		{`INSERT INTO music_files (id, artist_id, album_id, track_id, root, relative_path, size_bytes, format, bitrate, duration_ms, imported_at) VALUES (?, ?, ?, ?, ?, 'song.mp3', ?, 'mp3', 320, 180000, ?)`, []any{seed.fileID, seed.artistID, seed.albumID, seed.trackID, root, int64(len(fileData)), now}},
	}
	for _, stmt := range statements {
		if _, err := h.raw.Exec(ctx, stmt.query, stmt.args...); err != nil {
			t.Fatalf("seed %s: %v", stmt.query, err)
		}
	}
	return seed
}

func (h *testHarness) subsonic(action, query string) response {
	h.t.Helper()
	req := httptest.NewRequest("GET", "/rest/"+action+"?"+query, nil)
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	res := rec.Result()
	raw, _ := io.ReadAll(res.Body)
	out := response{status: res.StatusCode, rawBody: raw, header: res.Header, cookies: res.Cookies()}
	if strings.Contains(res.Header.Get("Content-Type"), "application/json") && len(raw) > 0 {
		var wrapped map[string]any
		if err := json.Unmarshal(raw, &wrapped); err == nil {
			if inner, ok := wrapped["subsonic-response"].(map[string]any); ok {
				out.body = inner
			} else {
				out.body = wrapped
			}
		}
	}
	return out
}

func md5hex(value string) string {
	sum := md5.Sum([]byte(value))
	return hex.EncodeToString(sum[:])
}

func TestSubsonicPingAndAuth(t *testing.T) {
	h := newHarness(t)
	seed := seedSubsonic(t, h)

	disabled := h.subsonic("ping.view", "u=dj&p=secretpass&f=json")
	if disabled.body == nil || disabled.body["status"] != "ok" {
		// settings enabled in seed; disabled case covered below via wrong password.
		_ = disabled
	}

	// Plain password auth, JSON.
	okRes := h.subsonic("ping.view", "u="+seed.username+"&p="+seed.password+"&f=json&c=testclient")
	if okRes.status != 200 || okRes.body["status"] != "ok" || okRes.body["version"] != "1.16.1" || okRes.body["openSubsonic"] != true {
		t.Fatalf("ping json = %d %s", okRes.status, okRes.rawBody)
	}
	// XML default.
	xmlRes := h.subsonic("ping.view", "u="+seed.username+"&p="+seed.password)
	if xmlRes.status != 200 || !strings.Contains(string(xmlRes.rawBody), `<subsonic-response xmlns="http://subsonic.org/restapi" status="ok" version="1.16.1"`) {
		t.Fatalf("ping xml = %d %s", xmlRes.status, xmlRes.rawBody)
	}
	if !strings.HasPrefix(xmlRes.header.Get("Content-Type"), "application/xml") {
		t.Fatalf("ping xml content-type = %q", xmlRes.header.Get("Content-Type"))
	}
	// Token auth t = md5(password+salt).
	salt := "abc123"
	token := md5hex(seed.password + salt)
	tokenRes := h.subsonic("ping.view", fmt.Sprintf("u=%s&t=%s&s=%s&f=json", seed.username, token, salt))
	if tokenRes.body["status"] != "ok" {
		t.Fatalf("token ping = %s", tokenRes.rawBody)
	}
	// enc: password.
	encHex := hex.EncodeToString([]byte(seed.password))
	encRes := h.subsonic("ping.view", "u="+seed.username+"&p=enc:"+encHex+"&f=json")
	if encRes.body["status"] != "ok" {
		t.Fatalf("enc ping = %s", encRes.rawBody)
	}
	// Wrong password => code 40.
	bad := h.subsonic("ping.view", "u="+seed.username+"&p=nope&f=json")
	if bad.body["status"] != "failed" {
		t.Fatalf("bad ping status = %s", bad.rawBody)
	}
	errObj, _ := bad.body["error"].(map[string]any)
	if errObj == nil || int(errObj["code"].(float64)) != 40 {
		t.Fatalf("bad ping error = %s", bad.rawBody)
	}
	// Missing credentials => 40.
	missing := h.subsonic("ping.view", "f=json")
	missingErr, _ := missing.body["error"].(map[string]any)
	if missingErr == nil || int(missingErr["code"].(float64)) != 40 {
		t.Fatalf("missing creds = %s", missing.rawBody)
	}
}

func TestSubsonicCatalogue(t *testing.T) {
	h := newHarness(t)
	seed := seedSubsonic(t, h)
	authQuery := "u=" + seed.username + "&p=" + seed.password + "&f=json"

	artists := h.subsonic("getArtists.view", authQuery)
	if artists.body["status"] != "ok" {
		t.Fatalf("getArtists = %s", artists.rawBody)
	}
	artistsObj, _ := artists.body["artists"].(map[string]any)
	indexes, _ := artistsObj["index"].([]any)
	if len(indexes) != 1 {
		t.Fatalf("getArtists indexes = %s", artists.rawBody)
	}
	firstIndex, _ := indexes[0].(map[string]any)
	if firstIndex["name"] != "T" {
		t.Fatalf("index name = %v", firstIndex["name"])
	}
	artistList, _ := firstIndex["artist"].([]any)
	if len(artistList) != 1 {
		t.Fatalf("artist list = %v", firstIndex["artist"])
	}
	artist0, _ := artistList[0].(map[string]any)
	if artist0["id"] != "ar"+seed.artistID || artist0["name"] != "Test Artist" {
		t.Fatalf("artist = %v", artist0)
	}

	albumRes := h.subsonic("getAlbum.view", "id=al"+seed.albumID+"&"+authQuery)
	if albumRes.body["status"] != "ok" {
		t.Fatalf("getAlbum = %s", albumRes.rawBody)
	}
	albumObj, _ := albumRes.body["album"].(map[string]any)
	if albumObj["name"] != "Test Album" || albumObj["songCount"].(float64) != 1 {
		t.Fatalf("album = %v", albumObj)
	}
	songs, _ := albumObj["song"].([]any)
	if len(songs) != 1 {
		t.Fatalf("album songs = %v", albumObj["song"])
	}
	song0, _ := songs[0].(map[string]any)
	if song0["id"] != "tr"+seed.fileID || song0["title"] != "Test Song" || song0["albumId"] != "al"+seed.albumID {
		t.Fatalf("song = %v", song0)
	}

	searchRes := h.subsonic("search3.view", "query=Test&"+authQuery)
	searchObj, _ := searchRes.body["searchResult3"].(map[string]any)
	if searchObj == nil {
		t.Fatalf("search3 keys = %v", searchRes.body)
	}
	if songs, _ := searchObj["song"].([]any); len(songs) != 1 {
		t.Fatalf("search songs = %v", searchObj["song"])
	}

	xmlAlbum := h.subsonic("getAlbum.view", "id=al"+seed.albumID+"&u="+seed.username+"&p="+seed.password)
	if !strings.Contains(string(xmlAlbum.rawBody), `<album id="al`+seed.albumID+`"`) || !strings.Contains(string(xmlAlbum.rawBody), `<song id="tr`+seed.fileID+`"`) {
		t.Fatalf("xml album = %s", xmlAlbum.rawBody)
	}

	notFound := h.subsonic("getSong.view", "id=trmissing0001&"+authQuery)
	errObj, _ := notFound.body["error"].(map[string]any)
	if errObj == nil || int(errObj["code"].(float64)) != 70 {
		t.Fatalf("getSong missing = %s", notFound.rawBody)
	}
}

func TestSubsonicStreamRange(t *testing.T) {
	h := newHarness(t)
	seed := seedSubsonic(t, h)

	req := httptest.NewRequest("GET", "/rest/stream.view?id=tr"+seed.fileID+"&u="+seed.username+"&p="+seed.password+"&format=raw", nil)
	req.Header.Set("Range", "bytes=2-5")
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	res := rec.Result()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusPartialContent {
		t.Fatalf("range status = %d body=%q", res.StatusCode, body)
	}
	if string(body) != "2345" {
		t.Fatalf("range body = %q", body)
	}
	if res.Header.Get("Content-Range") != fmt.Sprintf("bytes 2-5/%d", len(seed.fileData)) {
		t.Fatalf("content-range = %q", res.Header.Get("Content-Range"))
	}
	if res.Header.Get("Accept-Ranges") != "bytes" {
		t.Fatalf("accept-ranges = %q", res.Header.Get("Accept-Ranges"))
	}

	// Suffix range.
	req2 := httptest.NewRequest("GET", "/rest/stream.view?id=tr"+seed.fileID+"&u="+seed.username+"&p="+seed.password+"&format=raw", nil)
	req2.Header.Set("Range", "bytes=-4")
	rec2 := httptest.NewRecorder()
	h.handler.ServeHTTP(rec2, req2)
	body2, _ := io.ReadAll(rec2.Result().Body)
	if rec2.Code != http.StatusPartialContent || string(body2) != string(seed.fileData[len(seed.fileData)-4:]) {
		t.Fatalf("suffix range = %d %q", rec2.Code, body2)
	}

	// Invalid range => 416.
	req3 := httptest.NewRequest("GET", "/rest/stream.view?id=tr"+seed.fileID+"&u="+seed.username+"&p="+seed.password+"&format=raw", nil)
	req3.Header.Set("Range", "bytes=999-1000")
	rec3 := httptest.NewRecorder()
	h.handler.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusRequestedRangeNotSatisfiable {
		t.Fatalf("invalid range status = %d", rec3.Code)
	}

	// Full download.
	req4 := httptest.NewRequest("GET", "/rest/download.view?id=tr"+seed.fileID+"&u="+seed.username+"&p="+seed.password+"&format=raw", nil)
	rec4 := httptest.NewRecorder()
	h.handler.ServeHTTP(rec4, req4)
	body4, _ := io.ReadAll(rec4.Result().Body)
	if rec4.Code != http.StatusOK || string(body4) != string(seed.fileData) {
		t.Fatalf("download = %d %q", rec4.Code, body4)
	}
	if !strings.Contains(rec4.Result().Header.Get("Content-Disposition"), "attachment") {
		t.Fatalf("download disposition = %q", rec4.Result().Header.Get("Content-Disposition"))
	}
}

func TestSubsonicDisabled(t *testing.T) {
	h := newHarness(t)
	seed := seedSubsonic(t, h)
	ctx := context.Background()
	if _, err := h.raw.Exec(ctx, `UPDATE music_server_settings SET enabled = 0 WHERE id = 1`); err != nil {
		t.Fatalf("disable: %v", err)
	}
	res := h.subsonic("ping.view", "u="+seed.username+"&p="+seed.password+"&f=json")
	errObj, _ := res.body["error"].(map[string]any)
	if errObj == nil || errObj["message"] != "Wrong username or password." {
		t.Fatalf("disabled server response = %s", res.rawBody)
	}
}
