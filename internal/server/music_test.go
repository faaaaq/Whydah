package server_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func seedMusicCatalog(t *testing.T, h *testHarness) string {
	t.Helper()
	ctx := context.Background()
	now := int64(1700000000000)
	statements := []string{
		`INSERT INTO music_artists (id, musicbrainz_id, name, sort_name, created_at, updated_at) VALUES ('artist1', 'local-artist:x', 'Test Artist', 'Test Artist', ?, ?)`,
		`INSERT INTO music_albums (id, artist_id, musicbrainz_id, title, year, monitored, status, created_at, updated_at) VALUES ('album1', 'artist1', 'local-album:x', 'Test Album', 2024, 1, 'missing', ?, ?)`,
		`INSERT INTO music_tracks (id, album_id, number, disc, title, duration_ms, rating, created_at, updated_at) VALUES ('track1', 'album1', 1, 1, 'Song One', 180000, 0, ?, ?), ('track2', 'album1', 2, 1, 'Song Two', 200000, 0, ?, ?)`,
	}
	for _, statement := range statements {
		args := []any{}
		for range strings.Count(statement, "?") {
			args = append(args, now)
		}
		if _, err := h.raw.Exec(ctx, statement, args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	root := t.TempDir()
	songPath := filepath.Join(root, "Test Artist", "Test Album", "01 Song One.mp3")
	if err := os.MkdirAll(filepath.Dir(songPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(songPath, []byte("0123456789"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO music_files (id, artist_id, album_id, track_id, root, relative_path, size_bytes, sha256, format, bitrate, duration_ms, imported_at)
		 VALUES ('file1', 'artist1', 'album1', 'track1', ?, 'Test Artist/Test Album/01 Song One.mp3', 10, 'sha', 'mp3', 320, 180000, ?)`,
		root, now); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestMusicModuleGatingAndPreferences(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	prefs := h.call("GET", "/api/v1/music/preferences", nil, s, nil)
	if prefs.status != 200 {
		t.Fatalf("preferences = %d %s", prefs.status, prefs.rawBody)
	}
	values, _ := prefs.body["preferences"].(map[string]any)
	if values == nil || values["downloadProfile"] != "original" || values["streamingQuality"] != "balanced" || values["cacheLimitMb"].(float64) != 512 || len(values["preferredFormats"].([]any)) != 3 {
		t.Fatalf("default preferences = %s", prefs.rawBody)
	}
	updated := h.call("PUT", "/api/v1/music/preferences", map[string]any{"streamingQuality": "high", "allowLossless": false, "cacheLimitMb": 256}, s, nil)
	if updated.status != 200 {
		t.Fatalf("update preferences = %d %s", updated.status, updated.rawBody)
	}
	updatedPrefs := updated.body["preferences"].(map[string]any)
	if updatedPrefs["streamingQuality"] != "high" || updatedPrefs["allowLossless"] != false || updatedPrefs["cacheLimitMb"].(float64) != 256 || updatedPrefs["downloadProfile"] != "original" {
		t.Fatalf("updated preferences = %s", updated.rawBody)
	}
	for name, payload := range map[string]map[string]any{
		"unknown key": {"nope": true},
		"bad enum":    {"streamingQuality": "ultra"},
		"bad range":   {"cacheLimitMb": 10},
	} {
		res := h.call("PUT", "/api/v1/music/preferences", payload, s, nil)
		if res.status != 400 || errCode(res.body) != "validation_error" {
			t.Fatalf("%s = %d %s", name, res.status, res.rawBody)
		}
	}
	reader := h.call("POST", "/api/v1/users", map[string]any{"username": "reader", "password": "password123", "role": "readonly"}, s, nil)
	if reader.status != 200 {
		t.Fatalf("create reader = %d %s", reader.status, reader.rawBody)
	}
	login := h.do("POST", "/api/v1/auth/login", map[string]any{"username": "reader", "password": "password123"}, nil)
	var cookie string
	for _, c := range login.cookies {
		if c.Name == "whydah_session" {
			cookie = c.Name + "=" + c.Value
		}
	}
	readerSession := session{cookie: cookie, csrf: login.body["csrfToken"].(string)}
	if res := h.call("GET", "/api/v1/music/preferences", nil, readerSession, nil); res.status != 200 {
		t.Fatalf("reader preferences = %d %s", res.status, res.rawBody)
	}
	if res := h.call("PUT", "/api/v1/music/preferences", map[string]any{"cacheLimitMb": 256}, readerSession, nil); res.status != 403 {
		t.Fatalf("reader update preferences = %d %s", res.status, res.rawBody)
	}

	h2 := newHarnessWithOverrides(t, map[string]bool{"music": false, "music-server": false})
	s2 := h2.setupAdmin()
	if res := h2.call("GET", "/api/v1/music/artists", nil, s2, nil); res.status != 404 || errCode(res.body) != "not_found" {
		t.Fatalf("disabled artists = %d %s", res.status, res.rawBody)
	}
	if res := h2.call("PUT", "/api/v1/music/preferences", map[string]any{"streamingQuality": "high"}, s2, nil); res.status != 404 {
		t.Fatalf("disabled preferences = %d %s", res.status, res.rawBody)
	}
	h3 := newHarnessWithOverrides(t, map[string]bool{"music": true, "music-server": false})
	s3 := h3.setupAdmin()
	if res := h3.call("GET", "/api/v1/music/server", nil, s3, nil); res.status != 404 || !strings.Contains(errMessage(res.body), "Music server module is disabled") {
		t.Fatalf("disabled music server = %d %s", res.status, res.rawBody)
	}
	if res := h3.call("GET", "/api/v1/music/server/users", nil, s3, nil); res.status != 404 {
		t.Fatalf("disabled music server users = %d %s", res.status, res.rawBody)
	}
}

func TestMusicRootsAliasesAndProfiles(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()

	roots := h.call("GET", "/api/v1/music/roots", nil, s, nil)
	if roots.status != 200 {
		t.Fatalf("roots = %d %s", roots.status, roots.rawBody)
	}
	rootList, _ := roots.body["roots"].([]any)
	if len(rootList) == 0 {
		t.Fatalf("expected default music root: %s", roots.rawBody)
	}
	badRoot := h.call("POST", "/api/v1/music/roots", map[string]any{"path": "relative/path"}, s, nil)
	if badRoot.status != 400 || errCode(badRoot.body) != "bad_request" {
		t.Fatalf("bad root = %d %s", badRoot.status, badRoot.rawBody)
	}
	rootDir := t.TempDir()
	saved := h.call("POST", "/api/v1/music/roots", map[string]any{"path": rootDir}, s, nil)
	if saved.status != 200 || saved.body["path"] != rootDir {
		t.Fatalf("save root = %d %s", saved.status, saved.rawBody)
	}
	again := h.call("POST", "/api/v1/music/roots", map[string]any{"path": rootDir}, s, nil)
	if again.status != 200 || again.body["id"] != saved.body["id"] {
		t.Fatalf("idempotent root = %d %s", again.status, again.rawBody)
	}
	var count int
	if err := h.raw.QueryRow(ctx, `SELECT COUNT(*) FROM root_folders WHERE category = 'music' AND path = ?`, rootDir).Scan(&count); err != nil || count != 1 {
		t.Fatalf("root row count = %d err=%v", count, err)
	}

	aliases := h.call("GET", "/api/v1/music/aliases", nil, s, nil)
	if aliases.status != 200 || aliases.body["total"].(float64) != 0 {
		t.Fatalf("aliases = %d %s", aliases.status, aliases.rawBody)
	}
	created := h.call("POST", "/api/v1/music/aliases", map[string]any{"groupKey": "Anybody Killa", "name": "ABK"}, s, nil)
	if created.status != 201 {
		t.Fatalf("create alias = %d %s", created.status, created.rawBody)
	}
	alias := created.body["alias"].(map[string]any)
	if alias["groupKey"] != "anybody killa" || alias["normalized"] != "abk" {
		t.Fatalf("alias = %v", alias)
	}
	duplicate := h.call("POST", "/api/v1/music/aliases", map[string]any{"groupKey": "Other", "name": "ABK"}, s, nil)
	if duplicate.status != 409 || errCode(duplicate.body) != "music_alias_exists" {
		t.Fatalf("duplicate alias = %d %s", duplicate.status, duplicate.rawBody)
	}
	deleted := h.call("DELETE", "/api/v1/music/aliases/"+alias["id"].(string), nil, s, nil)
	if deleted.status != 200 || deleted.body["deleted"] != true {
		t.Fatalf("delete alias = %d %s", deleted.status, deleted.rawBody)
	}
	if missing := h.call("DELETE", "/api/v1/music/aliases/nope", nil, s, nil); missing.status != 200 || missing.body["deleted"] != false {
		t.Fatalf("delete missing alias = %d %s", missing.status, missing.rawBody)
	}

	profiles := h.call("GET", "/api/v1/music/profiles", nil, s, nil)
	profileList, _ := profiles.body["profiles"].([]any)
	if profiles.status != 200 || len(profileList) != 12 {
		t.Fatalf("profiles = %d %s", profiles.status, profiles.rawBody)
	}
	createdProfile := h.call("POST", "/api/v1/music/profiles", map[string]any{"name": "My Opus", "codec": "opus", "bitrateKbps": 128}, s, nil)
	if createdProfile.status != 201 {
		t.Fatalf("create profile = %d %s", createdProfile.status, createdProfile.rawBody)
	}
	profile := createdProfile.body["profile"].(map[string]any)
	profileKey, _ := profile["key"].(string)
	if !strings.HasPrefix(profileKey, "custom-") || profile["builtin"] != false || profile["container"] != "opus" {
		t.Fatalf("profile = %v", profile)
	}
	if bad := h.call("POST", "/api/v1/music/profiles", map[string]any{"name": "Bad", "codec": "wav"}, s, nil); bad.status != 400 || errCode(bad.body) != "validation_error" {
		t.Fatalf("bad codec profile = %d %s", bad.status, bad.rawBody)
	}
	if badOriginal := h.call("POST", "/api/v1/music/profiles", map[string]any{"name": "Original Plus", "codec": "original", "bitrateKbps": 128}, s, nil); badOriginal.status != 400 || errCode(badOriginal.body) != "music_profile_invalid" {
		t.Fatalf("bad original profile = %d %s", badOriginal.status, badOriginal.rawBody)
	}
	if builtin := h.call("PUT", "/api/v1/music/profiles/original", map[string]any{"name": "X", "codec": "opus", "bitrateKbps": 128}, s, nil); builtin.status != 404 || errCode(builtin.body) != "not_found" {
		t.Fatalf("update builtin profile = %d %s", builtin.status, builtin.rawBody)
	}
	updatedProfile := h.call("PUT", "/api/v1/music/profiles/"+profileKey, map[string]any{"name": "My Opus 2", "codec": "opus", "bitrateKbps": 160}, s, nil)
	if updatedProfile.status != 200 || updatedProfile.body["profile"].(map[string]any)["bitrateKbps"].(float64) != 160 {
		t.Fatalf("update profile = %d %s", updatedProfile.status, updatedProfile.rawBody)
	}
	if builtinDelete := h.call("DELETE", "/api/v1/music/profiles/original", nil, s, nil); builtinDelete.status != 400 || errCode(builtinDelete.body) != "music_profile_builtin" {
		t.Fatalf("delete builtin profile = %d %s", builtinDelete.status, builtinDelete.rawBody)
	}
	removed := h.call("DELETE", "/api/v1/music/profiles/"+profileKey, nil, s, nil)
	if removed.status != 200 || removed.body["deleted"] != true || removed.body["id"] == nil {
		t.Fatalf("delete profile = %d %s", removed.status, removed.rawBody)
	}
}

func TestMusicCatalogAndPlaylistsRoutes(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	root := seedMusicCatalog(t, h)
	ctx := context.Background()

	artists := h.call("GET", "/api/v1/music/artists?query=Test&page=1&limit=10", nil, s, nil)
	if artists.status != 200 || artists.body["total"].(float64) != 1 {
		t.Fatalf("artists = %d %s", artists.status, artists.rawBody)
	}
	artistItems := artists.body["items"].([]any)
	artist := artistItems[0].(map[string]any)
	if artist["name"] != "Test Artist" || artist["albumCount"].(float64) != 1 || artist["trackCount"].(float64) != 1 {
		t.Fatalf("artist item = %v", artist)
	}
	letters := artists.body["letters"].([]any)
	if len(letters) != 1 || letters[0].(map[string]any)["letter"] != "T" {
		t.Fatalf("artist letters = %s", artists.rawBody)
	}
	detail := h.call("GET", "/api/v1/music/artists/artist1", nil, s, nil)
	if detail.status != 200 {
		t.Fatalf("artist detail = %d %s", detail.status, detail.rawBody)
	}
	detailArtist := detail.body["artist"].(map[string]any)
	albumsOfArtist := detailArtist["albums"].([]any)
	if len(albumsOfArtist) != 1 || albumsOfArtist[0].(map[string]any)["trackCount"].(float64) != 2 || albumsOfArtist[0].(map[string]any)["fileCount"].(float64) != 1 {
		t.Fatalf("artist detail = %s", detail.rawBody)
	}
	if missing := h.call("GET", "/api/v1/music/artists/nope", nil, s, nil); missing.status != 404 || errCode(missing.body) != "not_found" {
		t.Fatalf("missing artist = %d %s", missing.status, missing.rawBody)
	}
	tracksByArtist := h.call("GET", "/api/v1/music/artists/artist1/tracks?page=1&limit=10", nil, s, nil)
	if tracksByArtist.status != 200 || tracksByArtist.body["total"].(float64) != 2 {
		t.Fatalf("artist tracks = %d %s", tracksByArtist.status, tracksByArtist.rawBody)
	}
	// Update artist through route? refresh uses network; skip.
	albums := h.call("GET", "/api/v1/music/albums?query=Test&sort=title&page=1&limit=48", nil, s, nil)
	if albums.status != 200 || albums.body["total"].(float64) != 1 {
		t.Fatalf("albums = %d %s", albums.status, albums.rawBody)
	}
	albumItem := albums.body["items"].([]any)[0].(map[string]any)
	if albumItem["artistName"] != "Test Artist" || albumItem["trackCount"].(float64) != 2 || albumItem["fileCount"].(float64) != 1 {
		t.Fatalf("album item = %v", albumItem)
	}
	albumDetail := h.call("GET", "/api/v1/music/albums/album1", nil, s, nil)
	if albumDetail.status != 200 {
		t.Fatalf("album detail = %d %s", albumDetail.status, albumDetail.rawBody)
	}
	albumObj := albumDetail.body["album"].(map[string]any)
	if albumObj["artistName"] != "Test Artist" || len(albumDetail.body["tracks"].([]any)) != 2 || len(albumDetail.body["files"].([]any)) != 1 {
		t.Fatalf("album detail = %s", albumDetail.rawBody)
	}
	if missing := h.call("GET", "/api/v1/music/albums/nope", nil, s, nil); missing.status != 404 {
		t.Fatalf("missing album = %d %s", missing.status, missing.rawBody)
	}
	tracks := h.call("GET", "/api/v1/music/tracks?sort=title&page=1&limit=10", nil, s, nil)
	if tracks.status != 200 || tracks.body["total"].(float64) != 2 {
		t.Fatalf("tracks = %d %s", tracks.status, tracks.rawBody)
	}
	if first := tracks.body["items"].([]any)[0].(map[string]any); first["title"] != "Song One" || first["fileId"] != "file1" {
		t.Fatalf("track item = %v", first)
	}
	registeredOnly := h.call("GET", "/api/v1/music/tracks?registered=true", nil, s, nil)
	if registeredOnly.status != 200 || registeredOnly.body["total"].(float64) != 1 {
		t.Fatalf("registered tracks = %d %s", registeredOnly.status, registeredOnly.rawBody)
	}
	playerTracks := h.call("GET", "/api/v1/music/player/tracks", nil, s, nil)
	if playerTracks.status != 200 || playerTracks.body["total"].(float64) != 1 {
		t.Fatalf("player tracks = %d %s", playerTracks.status, playerTracks.rawBody)
	}
	playerItem := playerTracks.body["items"].([]any)[0].(map[string]any)
	if playerItem["fileId"] != "file1" || playerItem["title"] != "Song One" || playerItem["artistName"] != "Test Artist" || playerItem["albumTitle"] != "Test Album" || playerItem["format"] != "mp3" {
		t.Fatalf("player item = %v", playerItem)
	}
	files := h.call("GET", "/api/v1/music/files?query=song&page=1&limit=100", nil, s, nil)
	if files.status != 200 || files.body["total"].(float64) != 1 || len(files.body["items"].([]any)) != 1 {
		t.Fatalf("files = %d %s", files.status, files.rawBody)
	}
	if res := h.call("PATCH", "/api/v1/music/tracks/track1/rating", map[string]any{"rating": 85}, s, nil); res.status != 400 || errCode(res.body) != "validation_error" {
		t.Fatalf("bad rating = %d %s", res.status, res.rawBody)
	}
	rating := h.call("PATCH", "/api/v1/music/tracks/track1/rating", map[string]any{"rating": 90}, s, nil)
	if rating.status != 200 || rating.body["rating"].(float64) != 90 || rating.body["trackId"] != "track1" {
		t.Fatalf("rating = %d %s", rating.status, rating.rawBody)
	}
	var storedRating int
	if err := h.raw.QueryRow(ctx, `SELECT rating FROM music_tracks WHERE id = 'track1'`).Scan(&storedRating); err != nil || storedRating != 90 {
		t.Fatalf("stored rating = %d err=%v", storedRating, err)
	}

	created := h.call("POST", "/api/v1/music/playlists", map[string]any{"name": "Road Trip", "trackId": "track1"}, s, nil)
	if created.status != 201 {
		t.Fatalf("create playlist = %d %s", created.status, created.rawBody)
	}
	playlist := created.body["playlist"].(map[string]any)
	playlistID := playlist["id"].(string)
	if len(playlist["tracks"].([]any)) != 1 || playlist["revision"].(float64) != 1 || playlist["trackCount"].(float64) != 1 || playlist["durationMs"].(float64) != 180000 {
		t.Fatalf("playlist = %v", playlist)
	}
	duplicate := h.call("POST", "/api/v1/music/playlists/"+playlistID+"/tracks", map[string]any{"trackId": "track1", "revision": 1}, s, nil)
	if duplicate.status != 409 || errCode(duplicate.body) != "music_playlist_track_exists" {
		t.Fatalf("duplicate add = %d %s", duplicate.status, duplicate.rawBody)
	}
	list := h.call("GET", "/api/v1/music/playlists", nil, s, nil)
	if list.status != 200 || list.body["total"].(float64) != 1 || list.body["items"].([]any)[0].(map[string]any)["trackCount"].(float64) != 1 {
		t.Fatalf("playlist list = %d %s", list.status, list.rawBody)
	}
	get := h.call("GET", "/api/v1/music/playlists/"+playlistID, nil, s, nil)
	if get.status != 200 || get.body["playlist"].(map[string]any)["name"] != "Road Trip" {
		t.Fatalf("get playlist = %d %s", get.status, get.rawBody)
	}
	if missing := h.call("GET", "/api/v1/music/playlists/nope", nil, s, nil); missing.status != 404 {
		t.Fatalf("missing playlist = %d %s", missing.status, missing.rawBody)
	}
	renamed := h.call("PUT", "/api/v1/music/playlists/"+playlistID, map[string]any{"name": "Road Trip 2", "revision": 1}, s, nil)
	if renamed.status != 200 || renamed.body["playlist"].(map[string]any)["revision"].(float64) != 2 {
		t.Fatalf("rename playlist = %d %s", renamed.status, renamed.rawBody)
	}
	stale := h.call("PUT", "/api/v1/music/playlists/"+playlistID, map[string]any{"name": "Stale", "revision": 1}, s, nil)
	if stale.status != 409 || errCode(stale.body) != "music_revision_conflict" {
		t.Fatalf("stale rename = %d %s", stale.status, stale.rawBody)
	}
	removedTrack := h.call("DELETE", "/api/v1/music/playlists/"+playlistID+"/tracks", map[string]any{"trackId": "track1", "revision": 2}, s, nil)
	if removedTrack.status != 200 || len(removedTrack.body["playlist"].(map[string]any)["tracks"].([]any)) != 0 || removedTrack.body["playlist"].(map[string]any)["revision"].(float64) != 3 {
		t.Fatalf("remove track = %d %s", removedTrack.status, removedTrack.rawBody)
	}
	added := h.call("POST", "/api/v1/music/playlists/"+playlistID+"/tracks", map[string]any{"trackId": "track2", "revision": 3}, s, nil)
	if added.status != 200 || added.body["playlist"].(map[string]any)["revision"].(float64) != 4 {
		t.Fatalf("add track = %d %s", added.status, added.rawBody)
	}
	badOrder := h.call("PUT", "/api/v1/music/playlists/"+playlistID+"/tracks", map[string]any{"trackIds": []string{"track1"}, "revision": 4}, s, nil)
	if badOrder.status != 400 || errCode(badOrder.body) != "music_playlist_order" {
		t.Fatalf("bad reorder = %d %s", badOrder.status, badOrder.rawBody)
	}
	reordered := h.call("PUT", "/api/v1/music/playlists/"+playlistID+"/tracks", map[string]any{"trackIds": []string{"track2"}, "revision": 4}, s, nil)
	if reordered.status != 200 {
		t.Fatalf("reorder = %d %s", reordered.status, reordered.rawBody)
	}
	deleted := h.call("DELETE", "/api/v1/music/playlists/"+playlistID, map[string]any{"revision": 5}, s, nil)
	if deleted.status != 200 || deleted.body["ok"] != true {
		t.Fatalf("delete playlist = %d %s", deleted.status, deleted.rawBody)
	}
	// Wanted albums: add a monitored album without primary files.
	if _, err := h.raw.Exec(ctx, `INSERT INTO music_albums (id, artist_id, musicbrainz_id, title, year, monitored, status, created_at, updated_at) VALUES ('album2', 'artist1', 'local-album:y', 'Wanted Album', 2025, 1, 'missing', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	wanted := h.call("GET", "/api/v1/music/wanted?page=1&limit=50", nil, s, nil)
	if wanted.status != 200 || wanted.body["total"].(float64) != 1 || wanted.body["items"].([]any)[0].(map[string]any)["title"] != "Wanted Album" {
		t.Fatalf("wanted = %d %s", wanted.status, wanted.rawBody)
	}
	if res := h.call("DELETE", "/api/v1/music/files/file1", nil, s, nil); res.status != 200 || res.body["deleted"] != true {
		t.Fatalf("delete file = %d %s", res.status, res.rawBody)
	}
	if res := h.call("DELETE", "/api/v1/music/files/nope", nil, s, nil); res.status != 200 || res.body["deleted"] != false {
		t.Fatalf("delete missing file = %d %s", res.status, res.rawBody)
	}
	_ = root
}

func TestMusicConversionsScansAndEditsRoutes(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()
	seedMusicCatalog(t, h)

	conversions := h.call("GET", "/api/v1/music/conversions", nil, s, nil)
	if conversions.status != 200 || conversions.body["total"].(float64) != 0 {
		t.Fatalf("conversions = %d %s", conversions.status, conversions.rawBody)
	}
	if res := h.call("POST", "/api/v1/music/conversions", map[string]any{"fileId": "file1", "profile": "original"}, s, nil); res.status != 400 || errCode(res.body) != "music_nothing_to_do" {
		t.Fatalf("original conversion = %d %s", res.status, res.rawBody)
	}
	if res := h.call("POST", "/api/v1/music/conversions", map[string]any{"fileId": "file1", "profile": "nope"}, s, nil); res.status != 404 || errCode(res.body) != "music_profile_not_found" {
		t.Fatalf("missing profile conversion = %d %s", res.status, res.rawBody)
	}
	created := h.call("POST", "/api/v1/music/conversions", map[string]any{"fileId": "file1", "profile": "opus-high", "kind": "library"}, s, nil)
	if created.status != 202 || created.body["deduplicated"] != false {
		t.Fatalf("create conversion = %d %s", created.status, created.rawBody)
	}
	job := created.body["job"].(map[string]any)
	jobID := job["id"].(string)
	if job["state"] != "queued" || job["profileKey"] != "opus-high" {
		t.Fatalf("conversion job = %v", job)
	}
	duplicate := h.call("POST", "/api/v1/music/conversions", map[string]any{"fileId": "file1", "profile": "opus-high"}, s, nil)
	if duplicate.status != 202 || duplicate.body["deduplicated"] != true || duplicate.body["job"].(map[string]any)["id"] != jobID {
		t.Fatalf("duplicate conversion = %d %s", duplicate.status, duplicate.rawBody)
	}
	cancelled := h.call("POST", "/api/v1/music/conversions/"+jobID+"/cancel", nil, s, nil)
	if cancelled.status != 200 || cancelled.body["job"].(map[string]any)["state"] != "cancelled" {
		t.Fatalf("cancel conversion = %d %s", cancelled.status, cancelled.rawBody)
	}
	if res := h.call("POST", "/api/v1/music/conversions/"+jobID+"/cancel", nil, s, nil); res.status != 409 || errCode(res.body) != "music_conversion_state" {
		t.Fatalf("second cancel = %d %s", res.status, res.rawBody)
	}
	retried := h.call("POST", "/api/v1/music/conversions/"+jobID+"/retry", nil, s, nil)
	if retried.status != 200 || retried.body["job"].(map[string]any)["state"] != "queued" {
		t.Fatalf("retry conversion = %d %s", retried.status, retried.rawBody)
	}
	if res := h.call("POST", "/api/v1/music/conversions/"+jobID+"/retry", nil, s, nil); res.status != 409 {
		t.Fatalf("retry queued = %d %s", res.status, res.rawBody)
	}
	if res := h.call("POST", "/api/v1/music/optimize/preview", map[string]any{"profile": "original"}, s, nil); res.status != 400 || errCode(res.body) != "music_profile_invalid" {
		t.Fatalf("original optimize = %d %s", res.status, res.rawBody)
	}
	preview := h.call("POST", "/api/v1/music/optimize/preview", map[string]any{"profile": "opus-balanced", "all": true}, s, nil)
	if preview.status != 200 || preview.body["eligible"].(float64) != 1 {
		t.Fatalf("optimize preview = %d %s", preview.status, preview.rawBody)
	}
	entry := preview.body["entries"].([]any)[0].(map[string]any)
	if entry["fileId"] != "file1" || entry["eligible"] != true || entry["estimatedBytes"].(float64) <= 0 {
		t.Fatalf("optimize entry = %v", entry)
	}
	apply := h.call("POST", "/api/v1/music/optimize/apply", map[string]any{"profile": "opus-balanced", "fileIds": []string{"file1"}}, s, nil)
	if apply.status != 200 || apply.body["queued"].(float64) != 1 {
		t.Fatalf("optimize apply = %d %s", apply.status, apply.rawBody)
	}
	cache := h.call("GET", "/api/v1/music/cache", nil, s, nil)
	if cache.status != 200 || cache.body["limitBytes"].(float64) != 512*1024*1024 || cache.body["entries"].(float64) != 0 {
		t.Fatalf("cache = %d %s", cache.status, cache.rawBody)
	}
	if res := h.call("DELETE", "/api/v1/music/cache", nil, s, nil); res.status != 200 || res.body["ok"] != true {
		t.Fatalf("clear cache = %d %s", res.status, res.rawBody)
	}

	// Scans workflow validations and transitions.
	musicRoot := t.TempDir()
	if res := h.call("POST", "/api/v1/music/roots", map[string]any{"path": musicRoot}, s, nil); res.status != 200 {
		t.Fatalf("add music root = %d %s", res.status, res.rawBody)
	}
	scanRes := h.call("POST", "/api/v1/music/scans", map[string]any{"roots": []string{musicRoot}}, s, nil)
	if scanRes.status != 202 {
		t.Fatalf("create scan = %d %s", scanRes.status, scanRes.rawBody)
	}
	scanObj := scanRes.body["scan"].(map[string]any)
	scanID := scanObj["id"].(string)
	if scanObj["state"] != "scanning" || scanObj["fullScan"] != false {
		t.Fatalf("scan = %v", scanObj)
	}
	if res := h.call("GET", "/api/v1/music/scans", nil, s, nil); res.status != 200 || res.body["total"].(float64) < 1 {
		t.Fatalf("scans list = %d %s", res.status, res.rawBody)
	}
	scanGet := h.call("GET", "/api/v1/music/scans/"+scanID, nil, s, nil)
	if scanGet.status != 200 || scanGet.body["total"].(float64) != 0 || len(scanGet.body["files"].([]any)) != 0 {
		t.Fatalf("scan get = %d %s", scanGet.status, scanGet.rawBody)
	}
	if res := h.call("GET", "/api/v1/music/scans/nope", nil, s, nil); res.status != 404 {
		t.Fatalf("missing scan = %d %s", res.status, res.rawBody)
	}
	if res := h.call("POST", "/api/v1/music/scans/"+scanID+"/match-all", map[string]any{"reviewed": false}, s, nil); res.status != 400 || errMessage(res.body) != "Matching requires reviewed: true." {
		t.Fatalf("match-all consent = %d %s", res.status, res.rawBody)
	}
	if res := h.call("POST", "/api/v1/music/scans/"+scanID+"/match-all", map[string]any{"reviewed": true}, s, nil); res.status != 409 || errCode(res.body) != "music_scan_state" {
		t.Fatalf("match-all scanning scan = %d %s", res.status, res.rawBody)
	}
	if _, err := h.raw.Exec(ctx, `UPDATE music_scans SET state = 'review', phase = 'ready' WHERE id = ?`, scanID); err != nil {
		t.Fatal(err)
	}
	matchAll := h.call("POST", "/api/v1/music/scans/"+scanID+"/match-all", map[string]any{"reviewed": true}, s, nil)
	if matchAll.status != 202 || matchAll.body["request"] != "match" || matchAll.body["scan"].(map[string]any)["request"] != "match" {
		t.Fatalf("match-all = %d %s", matchAll.status, matchAll.rawBody)
	}
	if res := h.call("POST", "/api/v1/music/scans/"+scanID+"/finalize", map[string]any{"reviewed": true}, s, nil); res.status != 400 || errCode(res.body) != "music_nothing_to_do" {
		t.Fatalf("finalize no matched = %d %s", res.status, res.rawBody)
	}
	for _, route := range []string{"discover", "fingerprint"} {
		if res := h.call("POST", "/api/v1/music/scans/"+scanID+"/"+route, map[string]any{"reviewed": false}, s, nil); res.status != 400 || errCode(res.body) != "bad_request" {
			t.Fatalf("%s consent = %d %s", route, res.status, res.rawBody)
		}
		if res := h.call("POST", "/api/v1/music/scans/"+scanID+"/"+route, map[string]any{"reviewed": true}, s, nil); res.status != 202 && res.status != 400 && res.status != 503 {
			t.Fatalf("%s = %d %s", route, res.status, res.rawBody)
		}
	}
	if res := h.call("POST", "/api/v1/music/scans/"+scanID+"/register", map[string]any{"reviewed": false, "fileIds": []string{}}, s, nil); res.status != 400 || errMessage(res.body) != "Registration requires reviewed: true." {
		t.Fatalf("register consent = %d %s", res.status, res.rawBody)
	}
	if res := h.call("POST", "/api/v1/music/scans/"+scanID+"/register", map[string]any{"reviewed": true, "fileIds": []string{}}, s, nil); res.status != 200 {
		t.Fatalf("register = %d %s", res.status, res.rawBody)
	}
	if res := h.call("POST", "/api/v1/music/scans/"+scanID+"/skip", map[string]any{"fileId": "nope"}, s, nil); res.status != 200 || res.body["ok"] != true {
		t.Fatalf("skip = %d %s", res.status, res.rawBody)
	}
	cancelledScan := h.call("POST", "/api/v1/music/scans/"+scanID+"/cancel", nil, s, nil)
	if cancelledScan.status != 200 || cancelledScan.body["scan"].(map[string]any)["state"] != "cancelled" {
		t.Fatalf("cancel scan = %d %s", cancelledScan.status, cancelledScan.rawBody)
	}
	if res := h.call("POST", "/api/v1/music/scans/nope/cancel", nil, s, nil); res.status != 404 {
		t.Fatalf("cancel missing scan = %d %s", res.status, res.rawBody)
	}
	if res := h.call("GET", "/api/v1/music/scans/"+scanID+"/corrections", nil, s, nil); res.status != 400 || errCode(res.body) != "validation_error" {
		t.Fatalf("corrections missing query = %d %s", res.status, res.rawBody)
	}
	if res := h.call("POST", "/api/v1/music/scans/"+scanID+"/corrections", map[string]any{"fileIds": []string{}}, s, nil); res.status != 400 || errCode(res.body) != "validation_error" {
		t.Fatalf("corrections empty files = %d %s", res.status, res.rawBody)
	}

	// Edits preview/apply job listing and rollback no-op.
	if res := h.call("POST", "/api/v1/music/edits/preview", map[string]any{"fileIds": []string{}}, s, nil); res.status != 400 || errCode(res.body) != "validation_error" {
		t.Fatalf("preview empty = %d %s", res.status, res.rawBody)
	}
	editPreview := h.call("POST", "/api/v1/music/edits/preview", map[string]any{"fileIds": []string{"file1"}, "overrides": map[string]any{"title": "Renamed Track"}}, s, nil)
	if editPreview.status != 200 {
		t.Fatalf("edit preview = %d %s", editPreview.status, editPreview.rawBody)
	}
	planHash := editPreview.body["planHash"].(string)
	summary := editPreview.body["summary"].(map[string]any)
	if planHash == "" || summary["total"].(float64) != 1 || summary["move"].(float64) != 1 {
		t.Fatalf("edit preview = %s", editPreview.rawBody)
	}
	if res := h.call("POST", "/api/v1/music/edits/apply", map[string]any{"fileIds": []string{"file1"}, "overrides": map[string]any{"title": "Renamed Track"}, "planHash": "wrong", "reviewed": true}, s, nil); res.status != 409 || errCode(res.body) != "music_plan_changed" {
		t.Fatalf("edit apply stale plan = %d %s", res.status, res.rawBody)
	}
	if res := h.call("POST", "/api/v1/music/edits/apply", map[string]any{"fileIds": []string{"file1"}, "overrides": map[string]any{"title": "Renamed Track"}, "planHash": planHash, "reviewed": false}, s, nil); res.status != 400 || errMessage(res.body) != "Applying edits requires reviewed: true." {
		t.Fatalf("edit apply consent = %d %s", res.status, res.rawBody)
	}
	applied := h.call("POST", "/api/v1/music/edits/apply", map[string]any{"fileIds": []string{"file1"}, "overrides": map[string]any{"title": "Renamed Track"}, "planHash": planHash, "reviewed": true}, s, nil)
	if applied.status != 202 {
		t.Fatalf("edit apply = %d %s", applied.status, applied.rawBody)
	}
	editJobID := applied.body["job"].(map[string]any)["id"].(string)
	edits := h.call("GET", "/api/v1/music/edits", nil, s, nil)
	if edits.status != 200 || edits.body["total"].(float64) != 1 {
		t.Fatalf("edits list = %d %s", edits.status, edits.rawBody)
	}
	editJob := h.call("GET", "/api/v1/music/edits/"+editJobID, nil, s, nil)
	if editJob.status != 200 || len(editJob.body["files"].([]any)) != 1 || editJob.body["job"].(map[string]any)["state"] != "queued" {
		t.Fatalf("edit job = %d %s", editJob.status, editJob.rawBody)
	}
	if res := h.call("GET", "/api/v1/music/edits/nope", nil, s, nil); res.status != 404 {
		t.Fatalf("missing edit job = %d %s", res.status, res.rawBody)
	}
	if res := h.call("POST", "/api/v1/music/edits/"+editJobID+"/rollback", map[string]any{"reviewed": false}, s, nil); res.status != 400 || errMessage(res.body) != "Rollback requires reviewed: true." {
		t.Fatalf("rollback consent = %d %s", res.status, res.rawBody)
	}
	rolledBack := h.call("POST", "/api/v1/music/edits/"+editJobID+"/rollback", map[string]any{"reviewed": true}, s, nil)
	if rolledBack.status != 200 || rolledBack.body["restored"].(float64) != 0 {
		t.Fatalf("rollback = %d %s", rolledBack.status, rolledBack.rawBody)
	}
	_ = ctx
}

func TestMusicAcquisitionMonitorsAndTidalRoutes(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()

	if res := h.call("POST", "/api/v1/music/acquisitions", map[string]any{"reviewed": false, "tracks": []any{map[string]any{"title": "Song", "artist": "Artist"}}}, s, nil); res.status != 400 || errCode(res.body) != "bad_request" {
		t.Fatalf("acquisition no consent = %d %s", res.status, res.rawBody)
	}
	if res := h.call("POST", "/api/v1/music/acquisitions", map[string]any{"reviewed": true, "tracks": []any{map[string]any{"title": "", "artist": "Artist"}}}, s, nil); res.status != 400 || errCode(res.body) != "validation_error" {
		t.Fatalf("acquisition invalid track = %d %s", res.status, res.rawBody)
	}
	if res := h.call("POST", "/api/v1/music/acquisitions", map[string]any{"reviewed": true, "audioSource": "spotify", "tracks": []any{map[string]any{"title": "Song", "artist": "Artist"}}}, s, nil); res.status != 400 || errCode(res.body) != "validation_error" {
		t.Fatalf("acquisition unknown source = %d %s", res.status, res.rawBody)
	}
	body := map[string]any{
		"sourceUrl": "https://example.com/album/1", "sourceKind": "link", "title": "Artist - Album", "reviewed": true,
		"tracks": []any{map[string]any{"title": "Track One", "artist": "Artist", "album": "Album", "trackNumber": 1}},
	}
	first := h.call("POST", "/api/v1/music/acquisitions", body, s, nil)
	if first.status != 202 {
		t.Fatalf("create acquisition = %d %s", first.status, first.rawBody)
	}
	job := first.body["job"].(map[string]any)
	jobID := job["id"].(string)
	if job["state"] != "queued" || job["trackCount"].(float64) != 1 || job["dedupKey"] != "url:https://example.com/album/1" {
		t.Fatalf("acquisition job = %v", job)
	}
	second := h.call("POST", "/api/v1/music/acquisitions", body, s, nil)
	if second.status != 202 || second.body["job"].(map[string]any)["id"] != jobID {
		t.Fatalf("idempotent acquisition = %d %s", second.status, second.rawBody)
	}
	conflictBody := map[string]any{}
	for key, value := range body {
		conflictBody[key] = value
	}
	conflictBody["audioSource"] = "youtube"
	conflict := h.call("POST", "/api/v1/music/acquisitions", conflictBody, s, nil)
	if conflict.status != 409 || errCode(conflict.body) != "music_acquisition_source_conflict" {
		t.Fatalf("acquisition source conflict = %d %s", conflict.status, conflict.rawBody)
	}
	list := h.call("GET", "/api/v1/music/acquisitions?page=1&limit=25", nil, s, nil)
	if list.status != 200 || list.body["total"].(float64) != 1 {
		t.Fatalf("acquisitions list = %d %s", list.status, list.rawBody)
	}
	item := list.body["items"].([]any)[0].(map[string]any)
	if item["id"] != jobID || item["needsAttention"] != false {
		t.Fatalf("acquisition item = %v", item)
	}
	detail := h.call("GET", "/api/v1/music/acquisitions/"+jobID, nil, s, nil)
	if detail.status != 200 {
		t.Fatalf("acquisition detail = %d %s", detail.status, detail.rawBody)
	}
	tracks := detail.body["tracks"].([]any)
	if len(tracks) != 1 {
		t.Fatalf("acquisition tracks = %v", tracks)
	}
	trackItem := tracks[0].(map[string]any)
	if trackItem["title"] != "Track One" || trackItem["state"] != "queued" || trackItem["trackNumber"].(float64) != 1 {
		t.Fatalf("acquisition track = %v", trackItem)
	}
	if missing := h.call("GET", "/api/v1/music/acquisitions/nope", nil, s, nil); missing.status != 404 {
		t.Fatalf("missing acquisition = %d %s", missing.status, missing.rawBody)
	}
	if res := h.call("POST", "/api/v1/music/acquisitions/"+jobID+"/retry", nil, s, nil); res.status != 409 || errCode(res.body) != "music_acquisition_active" {
		t.Fatalf("retry active acquisition = %d %s", res.status, res.rawBody)
	}
	if res := h.call("POST", "/api/v1/music/acquisitions/"+jobID+"/acknowledge", nil, s, nil); res.status != 409 || errCode(res.body) != "music_acquisition_state" {
		t.Fatalf("ack active acquisition = %d %s", res.status, res.rawBody)
	}
	trackID := trackItem["id"].(string)
	if res := h.call("POST", "/api/v1/music/acquisitions/"+jobID+"/tracks/"+trackID+"/retry", map[string]any{"reviewed": false}, s, nil); res.status != 400 || errMessage(res.body) != "Retrying a track requires reviewed: true." {
		t.Fatalf("track retry consent = %d %s", res.status, res.rawBody)
	}
	if res := h.call("POST", "/api/v1/music/acquisitions/"+jobID+"/tracks/"+trackID+"/retry", map[string]any{"reviewed": true}, s, nil); res.status != 409 || errCode(res.body) != "music_acquisition_active" {
		t.Fatalf("track retry active = %d %s", res.status, res.rawBody)
	}

	// Album acquisition validations.
	if _, err := h.raw.Exec(ctx, `INSERT INTO music_artists (id, musicbrainz_id, name, created_at, updated_at) VALUES ('a1', 'local-artist:a', 'A', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := h.raw.Exec(ctx, `INSERT INTO music_albums (id, artist_id, musicbrainz_id, title, created_at, updated_at) VALUES ('al-empty', 'a1', 'local-album:e', 'Empty', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if res := h.call("POST", "/api/v1/music/albums/nope/acquire", map[string]any{"reviewed": true}, s, nil); res.status != 404 || errCode(res.body) != "music_album_not_found" {
		t.Fatalf("missing album acquire = %d %s", res.status, res.rawBody)
	}
	if res := h.call("POST", "/api/v1/music/albums/al-empty/acquire", map[string]any{"reviewed": true}, s, nil); res.status != 400 || errCode(res.body) != "music_nothing_to_do" {
		t.Fatalf("empty album acquire = %d %s", res.status, res.rawBody)
	}
	if res := h.call("POST", "/api/v1/music/albums/al-empty/acquire", map[string]any{"reviewed": false}, s, nil); res.status != 400 || errMessage(res.body) != "Queuing an album download requires reviewed: true." {
		t.Fatalf("album acquire consent = %d %s", res.status, res.rawBody)
	}

	// Links and charts validation.
	if res := h.call("POST", "/api/v1/music/links/preview", map[string]any{"url": ""}, s, nil); res.status != 400 || errCode(res.body) != "validation_error" {
		t.Fatalf("link preview empty = %d %s", res.status, res.rawBody)
	}
	if res := h.call("POST", "/api/v1/music/links", map[string]any{"url": "https://example.com", "reviewed": false}, s, nil); res.status != 400 || errMessage(res.body) != "Creating a link download requires reviewed: true." {
		t.Fatalf("link create consent = %d %s", res.status, res.rawBody)
	}
	if res := h.call("GET", "/api/v1/music/charts?limit=abc", nil, s, nil); res.status != 400 || errCode(res.body) != "validation_error" {
		t.Fatalf("charts bad limit = %d %s", res.status, res.rawBody)
	}

	// Monitor settings and sources.
	mon := h.call("GET", "/api/v1/music/monitor", nil, s, nil)
	if mon.status != 200 {
		t.Fatalf("monitor = %d %s", mon.status, mon.rawBody)
	}
	monSettings := mon.body["settings"].(map[string]any)
	if monSettings["enabled"] != false || monSettings["intervalHours"].(float64) != 24 || monSettings["nextRun"].(float64) != 0 {
		t.Fatalf("monitor defaults = %v", monSettings)
	}
	updatedMon := h.call("PUT", "/api/v1/music/monitor", map[string]any{"enabled": true, "intervalHours": 48}, s, nil)
	if updatedMon.status != 200 {
		t.Fatalf("update monitor = %d %s", updatedMon.status, updatedMon.rawBody)
	}
	if got := updatedMon.body["settings"].(map[string]any); got["enabled"] != true || got["intervalHours"].(float64) != 48 || got["nextRun"].(float64) <= 0 {
		t.Fatalf("updated monitor = %v", got)
	}
	if res := h.call("PUT", "/api/v1/music/monitor", map[string]any{"intervalHours": 500}, s, nil); res.status != 400 || errCode(res.body) != "validation_error" {
		t.Fatalf("bad monitor interval = %d %s", res.status, res.rawBody)
	}
	if res := h.call("PUT", "/api/v1/music/monitor", map[string]any{"enabled": false, "intervalHours": 12}, s, nil); res.status != 200 || res.body["settings"].(map[string]any)["nextRun"].(float64) != 0 {
		t.Fatalf("disable monitor = %d %s", res.status, res.rawBody)
	}
	sources := h.call("GET", "/api/v1/music/monitor/sources", nil, s, nil)
	if sources.status != 200 || sources.body["total"].(float64) != 0 {
		t.Fatalf("monitor sources = %d %s", sources.status, sources.rawBody)
	}
	if res := h.call("PUT", "/api/v1/music/monitor/sources/nope", map[string]any{"enabled": true}, s, nil); res.status != 404 || errCode(res.body) != "music_monitor_not_found" {
		t.Fatalf("missing monitor source = %d %s", res.status, res.rawBody)
	}
	if res := h.call("DELETE", "/api/v1/music/monitor/sources/nope", nil, s, nil); res.status != 200 || res.body["ok"] != true {
		t.Fatalf("delete monitor source = %d %s", res.status, res.rawBody)
	}
	if res := h.call("POST", "/api/v1/music/monitor/sources", map[string]any{"url": ""}, s, nil); res.status != 400 || errCode(res.body) != "validation_error" {
		t.Fatalf("monitor source empty = %d %s", res.status, res.rawBody)
	}
	if res := h.call("POST", "/api/v1/music/monitor/run", nil, s, nil); res.status != 200 || res.body["checked"].(float64) != 0 || res.body["skipped"] != false {
		t.Fatalf("monitor run = %d %s", res.status, res.rawBody)
	}
	if res := h.call("POST", "/api/v1/music/schedule/run", nil, s, nil); res.status != 200 || res.body["mode"] != "search" || res.body["queued"].(float64) != 0 {
		t.Fatalf("schedule run = %d %s", res.status, res.rawBody)
	}

	// TIDAL status/login/quality without a session (no network).
	tidalStatus := h.call("GET", "/api/v1/music/tidal/status", nil, s, nil)
	if tidalStatus.status != 200 || tidalStatus.body["tokenPresent"] != false || tidalStatus.body["available"] != true {
		t.Fatalf("tidal status = %d %s", tidalStatus.status, tidalStatus.rawBody)
	}
	tidalLogin := h.call("GET", "/api/v1/music/tidal/login", nil, s, nil)
	if tidalLogin.status != 200 || tidalLogin.body["login"].(map[string]any)["phase"] != "idle" {
		t.Fatalf("tidal login = %d %s", tidalLogin.status, tidalLogin.rawBody)
	}
	if res := h.call("POST", "/api/v1/music/tidal/quality", map[string]any{"quality": "HIGH"}, s, nil); res.status != 200 || res.body["preferences"].(map[string]any)["tidalQuality"] != "HIGH" {
		t.Fatalf("tidal quality = %d %s", res.status, res.rawBody)
	}
	if res := h.call("POST", "/api/v1/music/tidal/quality", map[string]any{"quality": "BAD"}, s, nil); res.status != 400 || errCode(res.body) != "validation_error" {
		t.Fatalf("tidal bad quality = %d %s", res.status, res.rawBody)
	}
	verified := h.call("POST", "/api/v1/music/tidal/verify", nil, s, nil)
	if verified.status != 200 || verified.body["available"] != true || verified.body["tokenPresent"] != false {
		t.Fatalf("tidal verify = %d %s", verified.status, verified.rawBody)
	}
	if res := h.call("POST", "/api/v1/music/tidal/disconnect", nil, s, nil); res.status != 200 || res.body["ok"] != true {
		t.Fatalf("tidal disconnect = %d %s", res.status, res.rawBody)
	}
}

func TestMusicAcoustidMusicBrainzStreamTokenAndFiles(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()
	seedMusicCatalog(t, h)

	acoustid := h.call("GET", "/api/v1/music/acoustid", nil, s, nil)
	if acoustid.status != 200 || acoustid.body["configured"] != false || !strings.Contains(acoustid.body["message"].(string), "Save an AcoustID") {
		t.Fatalf("acoustid status = %d %s", acoustid.status, acoustid.rawBody)
	}
	if res := h.call("PUT", "/api/v1/music/acoustid", map[string]any{"apiKey": "   "}, s, nil); res.status != 400 || errCode(res.body) != "music_acoustid_invalid" {
		t.Fatalf("acoustid blank key = %d %s", res.status, res.rawBody)
	}
	savedKey := h.call("PUT", "/api/v1/music/acoustid", map[string]any{"apiKey": "test-key"}, s, nil)
	if savedKey.status != 200 || savedKey.body["configured"] != true || savedKey.body["updatedAt"].(float64) <= 0 {
		t.Fatalf("save acoustid = %d %s", savedKey.status, savedKey.rawBody)
	}
	var enc string
	if err := h.raw.QueryRow(ctx, `SELECT settings_enc FROM music_integrations WHERE kind = 'acoustid'`).Scan(&enc); err != nil || enc == "" || strings.Contains(enc, "test-key") {
		t.Fatalf("acoustid encrypted = %q err=%v", enc, err)
	}
	if res := h.call("DELETE", "/api/v1/music/acoustid", nil, s, nil); res.status != 200 || res.body["configured"] != false {
		t.Fatalf("clear acoustid = %d %s", res.status, res.rawBody)
	}

	mbStatus := h.call("GET", "/api/v1/music/musicbrainz", nil, s, nil)
	if mbStatus.status != 200 || mbStatus.body["usingDefault"] != true || mbStatus.body["baseUrl"] != "https://musicbrainz.org/ws/2" {
		t.Fatalf("musicbrainz status = %d %s", mbStatus.status, mbStatus.rawBody)
	}
	for _, bad := range []string{"ftp://example.com", "http://example.com", "https://musicbrainz.org/path?query=1"} {
		if res := h.call("PUT", "/api/v1/music/musicbrainz", map[string]any{"baseUrl": bad}, s, nil); res.status != 400 || errCode(res.body) != "musicbrainz_invalid_url" {
			t.Fatalf("bad musicbrainz url %q = %d %s", bad, res.status, res.rawBody)
		}
	}
	localMB := h.call("PUT", "/api/v1/music/musicbrainz", map[string]any{"baseUrl": "http://127.0.0.1:5000"}, s, nil)
	if localMB.status != 200 || localMB.body["usingDefault"] != false || localMB.body["baseUrl"] != "http://127.0.0.1:5000/ws/2" {
		t.Fatalf("local musicbrainz = %d %s", localMB.status, localMB.rawBody)
	}
	if res := h.call("DELETE", "/api/v1/music/musicbrainz", nil, s, nil); res.status != 200 || res.body["usingDefault"] != true {
		t.Fatalf("reset musicbrainz = %d %s", res.status, res.rawBody)
	}

	// Direct stream with range, stream token and export.
	streamInfo := h.call("GET", "/api/v1/music/files/file1/stream-info", nil, s, nil)
	if streamInfo.status != 200 || streamInfo.body["fileId"] != "file1" || streamInfo.body["format"] != "mp3" || streamInfo.body["bitrate"].(float64) != 320 || streamInfo.body["sizeBytes"].(float64) != 10 || streamInfo.body["durationMs"].(float64) != 180000 || streamInfo.body["mode"] != "direct" || streamInfo.body["rangeSeekable"] != true {
		t.Fatalf("stream info = %d %s", streamInfo.status, streamInfo.rawBody)
	}
	if res := h.call("GET", "/api/v1/music/files/nope/stream-info", nil, s, nil); res.status != 404 || errCode(res.body) != "music_file_not_found" {
		t.Fatalf("missing file stream info = %d %s", res.status, res.rawBody)
	}
	tokenRes := h.call("GET", "/api/v1/music/stream-token", nil, s, nil)
	if tokenRes.status != 200 || tokenRes.body["token"] == "" || tokenRes.body["expiresAt"].(float64) <= 0 {
		t.Fatalf("stream token = %d %s", tokenRes.status, tokenRes.rawBody)
	}
	streamToken := tokenRes.body["token"].(string)
	rawSession := strings.TrimPrefix(s.cookie, "whydah_session=")
	if strings.Contains(streamToken, rawSession) {
		t.Fatalf("stream token leaked session: %s", streamToken)
	}
	tokenStream := h.do("GET", "/api/v1/music/files/file1/stream?format=raw&stream_token="+streamToken, nil, map[string]string{"Range": "bytes=0-4"})
	if tokenStream.status != 206 || tokenStream.header.Get("content-range") != "bytes 0-4/10" || tokenStream.header.Get("content-length") != "5" || string(tokenStream.rawBody) != "01234" {
		t.Fatalf("token stream = %d headers=%v body=%q", tokenStream.status, tokenStream.header, tokenStream.rawBody)
	}
	forged := h.do("GET", "/api/v1/music/files/file1/stream?stream_token=forged", nil, nil)
	if forged.status != 401 || errCode(forged.body) != "unauthorized" {
		t.Fatalf("forged stream = %d %s", forged.status, forged.rawBody)
	}
	if unauthenticated := h.do("GET", "/api/v1/music/files/file1/stream", nil, nil); unauthenticated.status != 401 {
		t.Fatalf("unauthenticated stream = %d %s", unauthenticated.status, unauthenticated.rawBody)
	}
	export := h.call("GET", "/api/v1/music/files/file1/export?profile=original", nil, s, map[string]string{"Range": "bytes=0-4"})
	if export.status != 206 || !strings.Contains(export.header.Get("content-disposition"), "01 Song One.mp3") || string(export.rawBody) != "01234" {
		t.Fatalf("export original = %d headers=%v body=%q", export.status, export.header, export.rawBody)
	}
}

func TestMusicServerAdministration(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()

	settings := h.call("GET", "/api/v1/music/server", nil, s, nil)
	if settings.status != 200 {
		t.Fatalf("server settings = %d %s", settings.status, settings.rawBody)
	}
	settingsObj := settings.body["settings"].(map[string]any)
	if settingsObj["enabled"] != false || settingsObj["revision"].(float64) != 1 || settings.body["tokenConfigured"] != false || settings.body["tokenHint"] != nil {
		t.Fatalf("server settings = %s", settings.rawBody)
	}
	stale := h.call("PUT", "/api/v1/music/server", map[string]any{"enabled": true, "revision": 99}, s, nil)
	if stale.status != 409 || errCode(stale.body) != "plan_changed" {
		t.Fatalf("stale server settings = %d %s", stale.status, stale.rawBody)
	}
	updated := h.call("PUT", "/api/v1/music/server", map[string]any{"enabled": true, "revision": 1}, s, nil)
	if updated.status != 200 || updated.body["settings"].(map[string]any)["enabled"] != true || updated.body["settings"].(map[string]any)["revision"].(float64) != 2 {
		t.Fatalf("update server settings = %d %s", updated.status, updated.rawBody)
	}
	emptyUsers := h.call("GET", "/api/v1/music/server/users", nil, s, nil)
	if emptyUsers.status != 200 || len(emptyUsers.body["users"].([]any)) != 0 || emptyUsers.body["tokenConfigured"] != false {
		t.Fatalf("empty server users = %d %s", emptyUsers.status, emptyUsers.rawBody)
	}
	account := h.call("POST", "/api/v1/users", map[string]any{"username": "listener", "password": "password123", "role": "user"}, s, nil)
	if account.status != 200 {
		t.Fatalf("create account = %d %s", account.status, account.rawBody)
	}
	accountID := account.body["id"].(string)
	created := h.call("POST", "/api/v1/music/server/users", map[string]any{"userId": accountID, "username": "listener", "streamQuality": "high"}, s, nil)
	if created.status != 201 {
		t.Fatalf("create server user = %d %s", created.status, created.rawBody)
	}
	password, _ := created.body["password"].(string)
	user := created.body["user"].(map[string]any)
	userID := user["id"].(string)
	if len(password) != 20 || user["username"] != "listener" || user["legacy"] != false || user["enabled"] != true || user["adminRole"] != false || user["streamQuality"] != "high" || user["accountUsername"] != "listener" || user["accountRole"] != "user" || user["passwordGenerated"] != true {
		t.Fatalf("created server user = %s", created.rawBody)
	}
	var passwordEnc string
	if err := h.raw.QueryRow(ctx, `SELECT password_enc FROM music_server_users WHERE id = ?`, userID).Scan(&passwordEnc); err != nil || !strings.HasPrefix(passwordEnc, "v1:") {
		t.Fatalf("password enc = %q err=%v", passwordEnc, err)
	}
	if dup := h.call("POST", "/api/v1/music/server/users", map[string]any{"userId": accountID, "username": "listener"}, s, nil); dup.status != 409 || errCode(dup.body) != "music_server_user_exists" {
		t.Fatalf("duplicate server user = %d %s", dup.status, dup.rawBody)
	}
	account2 := h.call("POST", "/api/v1/users", map[string]any{"username": "listener3", "password": "password123", "role": "user"}, s, nil)
	if account2.status != 200 {
		t.Fatalf("create second account = %d %s", account2.status, account2.rawBody)
	}
	if badPass := h.call("POST", "/api/v1/music/server/users", map[string]any{"userId": account2.body["id"], "username": "other", "password": "ab"}, s, nil); badPass.status != 400 || errCode(badPass.body) != "music_server_user_invalid" {
		t.Fatalf("bad server password = %d %s", badPass.status, badPass.rawBody)
	}
	patched := h.call("PUT", "/api/v1/music/server/users/"+userID, map[string]any{"username": "listener2", "enabled": false, "adminRole": true, "shareRole": true, "streamQuality": "original", "downloadProfile": "opus-high"}, s, nil)
	if patched.status != 200 {
		t.Fatalf("patch server user = %d %s", patched.status, patched.rawBody)
	}
	patchedUser := patched.body["user"].(map[string]any)
	if patchedUser["username"] != "listener2" || patchedUser["enabled"] != false || patchedUser["adminRole"] != true || patchedUser["shareRole"] != true || patchedUser["streamQuality"] != "original" || patchedUser["downloadProfile"] != "opus-high" {
		t.Fatalf("patched user = %v", patchedUser)
	}
	if res := h.call("PUT", "/api/v1/music/server/users/"+userID, map[string]any{"streamQuality": "bad"}, s, nil); res.status != 400 || errCode(res.body) != "validation_error" {
		t.Fatalf("bad stream quality user = %d %s", res.status, res.rawBody)
	}
	passwordRes := h.call("POST", "/api/v1/music/server/users/"+userID+"/password", nil, s, nil)
	if passwordRes.status != 200 || len(passwordRes.body["password"].(string)) != 20 || passwordRes.body["user"].(map[string]any)["passwordGenerated"] != true {
		t.Fatalf("reset password = %d %s", passwordRes.status, passwordRes.rawBody)
	}
	token := h.call("POST", "/api/v1/music/server/token", nil, s, nil)
	if token.status != 200 || len(token.body["token"].(string)) != 20 || !strings.HasPrefix(token.body["hint"].(string), "••••") {
		t.Fatalf("generate token = %d %s", token.status, token.rawBody)
	}
	tokenValue := token.body["token"].(string)
	afterToken := h.call("GET", "/api/v1/music/server", nil, s, nil)
	if afterToken.body["tokenConfigured"] != true || afterToken.body["tokenHint"] != token.body["hint"] {
		t.Fatalf("server token configured = %s", afterToken.rawBody)
	}
	usersAfter := h.call("GET", "/api/v1/music/server/users", nil, s, nil)
	if usersAfter.body["tokenConfigured"] != true || strings.Contains(string(usersAfter.rawBody), password) {
		t.Fatalf("users after token = %s", usersAfter.rawBody)
	}
	var tokenEnc string
	if err := h.raw.QueryRow(ctx, `SELECT settings_enc FROM music_integrations WHERE kind = 'music-server-token'`).Scan(&tokenEnc); err != nil || strings.Contains(tokenEnc, tokenValue) {
		t.Fatalf("token enc = %q err=%v", tokenEnc, err)
	}
	if res := h.call("DELETE", "/api/v1/music/server/token", nil, s, nil); res.status != 200 || res.body["ok"] != true {
		t.Fatalf("delete token = %d %s", res.status, res.rawBody)
	}
	if res := h.call("GET", "/api/v1/music/server", nil, s, nil); res.body["tokenConfigured"] != false || res.body["tokenHint"] != nil {
		t.Fatalf("token after delete = %s", res.rawBody)
	}
	deleted := h.call("DELETE", "/api/v1/music/server/users/"+userID, nil, s, nil)
	if deleted.status != 200 || deleted.body["deleted"] != true {
		t.Fatalf("delete server user = %d %s", deleted.status, deleted.rawBody)
	}
	again := h.call("DELETE", "/api/v1/music/server/users/"+userID, nil, s, nil)
	if again.status != 200 || again.body["deleted"] != false {
		t.Fatalf("delete missing server user = %d %s", again.status, again.rawBody)
	}
	if res := h.call("POST", "/api/v1/music/server/users/nope/password", nil, s, nil); res.status != 404 || errCode(res.body) != "music_server_user_not_found" {
		t.Fatalf("missing reset password = %d %s", res.status, res.rawBody)
	}
}

func TestMusicMediaMonkeyChunksAndImport(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()
	dir := t.TempDir()
	sourcePath := filepath.Join(dir, "MM.db")
	source, err := sql.Open("sqlite", sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := source.Exec(`CREATE TABLE Songs (ID INTEGER PRIMARY KEY, SongTitle TEXT, Artist TEXT, Album TEXT, Path TEXT, Rating INTEGER, SongLength INTEGER)`); err != nil {
		t.Fatal(err)
	}
	if _, err := source.Exec(`INSERT INTO Songs (ID, SongTitle, Artist, Album, Path, Rating, SongLength) VALUES (1, 'Song', 'Artist', 'Album', '/music/song.flac', 0, 180000)`); err != nil {
		t.Fatal(err)
	}
	if err := source.Close(); err != nil {
		t.Fatal(err)
	}
	rawBytes, err := os.ReadFile(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	if res := h.call("PUT", "/api/v1/music/import/media-monkey/chunks/bad?index=0&total=1", "x", s, map[string]string{"Content-Type": "application/octet-stream"}); res.status != 400 || errMessage(res.body) != "Invalid MediaMonkey upload token" {
		t.Fatalf("invalid token = %d %s", res.status, res.rawBody)
	}
	if res := h.call("PUT", "/api/v1/music/import/media-monkey/chunks/token12345?index=1&total=2", "abc", s, map[string]string{"Content-Type": "application/octet-stream"}); res.status != 400 || errMessage(res.body) != "MediaMonkey upload chunk is out of order; restart the upload" {
		t.Fatalf("out of order chunk = %d %s", res.status, res.rawBody)
	}
	if res := h.call("PUT", "/api/v1/music/import/media-monkey/chunks/token12345?index=1&total=1", "abc", s, map[string]string{"Content-Type": "application/octet-stream"}); res.status != 400 || errMessage(res.body) != "Invalid MediaMonkey upload chunk index" {
		t.Fatalf("bad chunk index = %d %s", res.status, res.rawBody)
	}
	if res := h.call("PUT", "/api/v1/music/import/media-monkey/chunks/token12345?index=0&total=1", "x"[:0], s, map[string]string{"Content-Type": "application/octet-stream"}); res.status != 200 || res.body["size"].(float64) != 0 {
		t.Fatalf("empty chunk = %d %s", res.status, res.rawBody)
	}
	if res := h.call("DELETE", "/api/v1/music/import/media-monkey/chunks/token12345", nil, s, nil); res.status != 200 || res.body["ok"] != true {
		t.Fatalf("delete chunk = %d %s", res.status, res.rawBody)
	}
	chunk := h.call("PUT", "/api/v1/music/import/media-monkey/chunks/token12345?index=0&total=1", string(rawBytes), s, map[string]string{"Content-Type": "application/octet-stream"})
	if chunk.status != 200 || chunk.body["ok"] != true || chunk.body["complete"] != true || chunk.body["size"].(float64) != float64(len(rawBytes)) {
		t.Fatalf("upload chunk = %d %s", chunk.status, chunk.rawBody)
	}
	imported := h.call("POST", "/api/v1/music/import/media-monkey", map[string]any{"uploadId": "token12345"}, s, nil)
	if imported.status != 200 {
		t.Fatalf("import = %d %s", imported.status, imported.rawBody)
	}
	songs := imported.body["songs"].(map[string]any)
	if songs["total"].(float64) != 1 || songs["matched"].(float64) != 0 || songs["unmatched"].(float64) != 1 {
		t.Fatalf("import songs = %v", songs)
	}
	if res := h.call("POST", "/api/v1/music/import/media-monkey", map[string]any{"uploadId": "token12345"}, s, nil); res.status != 400 || errMessage(res.body) != "Upload a MediaMonkey MM.db database first" {
		t.Fatalf("import missing file = %d %s", res.status, res.rawBody)
	}
	if res := h.call("POST", "/api/v1/music/import/media-monkey", map[string]any{"uploadId": "bad"}, s, nil); res.status != 400 || errCode(res.body) != "validation_error" {
		t.Fatalf("import invalid upload id = %d %s", res.status, res.rawBody)
	}
	_ = bytes.MinRead
	_ = ctx
	_ = json.Number("")
}
