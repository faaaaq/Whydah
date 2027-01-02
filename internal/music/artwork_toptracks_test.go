package music

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

var testJPEG = []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 0x4a, 0x46, 0x49, 0x46, 0x00, 0x01}

func jsonFetchResponse(req *http.Request, status int, payload any, contentType string) *http.Response {
	var body []byte
	if data, ok := payload.([]byte); ok {
		body = data
	} else if text, ok := payload.(string); ok {
		body = []byte(text)
	} else {
		body, _ = json.Marshal(payload)
	}
	if contentType == "" {
		contentType = "application/json"
	}
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{contentType}},
		Body:       io.NopCloser(bytes.NewReader(body)),
		Request:    req,
	}
}

func TestMusicArtworkCacheAndFallbacks(t *testing.T) {
	ctx := context.Background()
	raw := testMusicDB(t)
	if _, err := raw.Exec(ctx, `INSERT INTO music_artists (id, musicbrainz_id, name, created_at, updated_at) VALUES ('artist1', 'local-artist:x', 'Test Artist', ?, ?)`, nowMs(), nowMs()); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(ctx, `INSERT INTO music_albums (id, artist_id, musicbrainz_id, title, created_at, updated_at) VALUES ('album1', 'artist1', 'local-album:x', 'Test Album', ?, ?)`, nowMs(), nowMs()); err != nil {
		t.Fatal(err)
	}
	configDir := t.TempDir()
	service := NewArtworkService(raw, configDir, nil, "")
	service.Fetch = func(ctx context.Context, req *http.Request) (*http.Response, error) {
		rawURL := req.URL.String()
		switch {
		case strings.Contains(rawURL, "search/album"):
			return jsonFetchResponse(req, 200, map[string]any{"data": []any{map[string]any{
				"title": "Something Else", "artist": map[string]any{"name": "Test Artist"},
				"cover_xl": "https://cdn-images.dzcdn.net/images/cover/wrong.jpg",
			}}}, ""), nil
		case strings.Contains(rawURL, "search/artist"):
			return jsonFetchResponse(req, 200, map[string]any{"data": []any{map[string]any{
				"id": 1, "name": "Test Artist", "picture_xl": "https://cdn-images.dzcdn.net/images/artist/a.jpg",
			}}}, ""), nil
		case strings.Contains(rawURL, "/artist/1/albums"):
			return jsonFetchResponse(req, 200, map[string]any{"data": []any{map[string]any{
				"title": "Test Album", "cover_xl": "https://cdn-images.dzcdn.net/images/cover/b.jpg",
			}}}, ""), nil
		case strings.HasPrefix(rawURL, "https://cdn-images.dzcdn.net/"):
			return jsonFetchResponse(req, 200, testJPEG, "image/jpeg"), nil
		default:
			return jsonFetchResponse(req, 404, "not found", "text/plain"), nil
		}
	}
	bytesData, err := service.GetArtistImage(ctx, "artist1")
	if err != nil || len(bytesData) != len(testJPEG) {
		t.Fatalf("artist image = %d %v", len(bytesData), err)
	}
	entries, err := readDirNames(configDir + "/artwork/music")
	if err != nil {
		t.Fatal(err)
	}
	foundArtist := false
	for _, name := range entries {
		if strings.HasPrefix(name, "artist-") && strings.HasSuffix(name, ".img") {
			foundArtist = true
		}
	}
	if !foundArtist {
		t.Fatalf("cache files = %v", entries)
	}
	cached, err := service.GetArtistImage(ctx, "artist1")
	if err != nil || len(cached) != len(testJPEG) {
		t.Fatalf("cached artist image = %d %v", len(cached), err)
	}
	cover, err := service.GetAlbumCover(ctx, "album1")
	if err != nil || len(cover) != len(testJPEG) {
		t.Fatalf("album cover = %d %v", len(cover), err)
	}
	entries, _ = readDirNames(configDir + "/artwork/music")
	foundAlbum := false
	for _, name := range entries {
		if strings.HasPrefix(name, "album-") && strings.HasSuffix(name, ".img") {
			foundAlbum = true
		}
	}
	if !foundAlbum {
		t.Fatalf("cache files missing album: %v", entries)
	}

	// Artist names without a leading article and iTunes album fallback.
	if _, err := raw.Exec(ctx, `INSERT INTO music_artists (id, musicbrainz_id, name, created_at, updated_at) VALUES ('artist2', 'local-artist:y', 'The Carpenters', ?, ?)`, nowMs(), nowMs()); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(ctx, `INSERT INTO music_albums (id, artist_id, musicbrainz_id, title, created_at, updated_at) VALUES ('album2', 'artist2', 'local-album:y', 'Their Greatest Hits', ?, ?)`, nowMs(), nowMs()); err != nil {
		t.Fatal(err)
	}
	configDir2 := t.TempDir()
	service2 := NewArtworkService(raw, configDir2, nil, "")
	service2.Fetch = func(ctx context.Context, req *http.Request) (*http.Response, error) {
		rawURL := req.URL.String()
		switch {
		case strings.Contains(rawURL, "api.deezer.com/search/artist"):
			return jsonFetchResponse(req, 200, map[string]any{"data": []any{map[string]any{
				"id": 7, "name": "Carpenters", "picture_xl": "https://cdn-images.dzcdn.net/images/artist/carpenters.jpg",
			}}}, ""), nil
		case strings.Contains(rawURL, "api.deezer.com"):
			return jsonFetchResponse(req, 200, map[string]any{"data": []any{}}, ""), nil
		case strings.Contains(rawURL, "itunes.apple.com"):
			return jsonFetchResponse(req, 200, map[string]any{"results": []any{map[string]any{
				"collectionName": "Their Greatest Hits", "artistName": "Carpenters",
				"artworkUrl100": "https://is1-ssl.mzstatic.com/image/thumb/x/100x100bb.jpg",
			}}}, ""), nil
		case strings.HasPrefix(rawURL, "https://cdn-images.dzcdn.net/") || strings.HasPrefix(rawURL, "https://is1-ssl.mzstatic.com/"):
			return jsonFetchResponse(req, 200, testJPEG, "image/jpeg"), nil
		default:
			return jsonFetchResponse(req, 404, "not found", "text/plain"), nil
		}
	}
	if got, err := service2.GetArtistImage(ctx, "artist2"); err != nil || len(got) != len(testJPEG) {
		t.Fatalf("article-fold artist image = %d %v", len(got), err)
	}
	if got, err := service2.GetAlbumCover(ctx, "album2"); err != nil || len(got) != len(testJPEG) {
		t.Fatalf("itunes fallback cover = %d %v", len(got), err)
	}

	// No provider art returns nil rather than throwing.
	if _, err := raw.Exec(ctx, `INSERT INTO music_artists (id, musicbrainz_id, name, created_at, updated_at) VALUES ('artist3', 'local-artist:z', 'Obscure Artist', ?, ?)`, nowMs(), nowMs()); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(ctx, `INSERT INTO music_albums (id, artist_id, musicbrainz_id, title, created_at, updated_at) VALUES ('album3', 'artist3', 'local-album:z', 'Obscure Album', ?, ?)`, nowMs(), nowMs()); err != nil {
		t.Fatal(err)
	}
	service3 := NewArtworkService(raw, t.TempDir(), nil, "")
	service3.Fetch = func(ctx context.Context, req *http.Request) (*http.Response, error) {
		return jsonFetchResponse(req, 200, map[string]any{"data": []any{}, "results": []any{}}, ""), nil
	}
	if got, err := service3.GetArtistImage(ctx, "artist3"); err != nil || got != nil {
		t.Fatalf("no artist art = %v %v", got, err)
	}
	if got, err := service3.GetAlbumCover(ctx, "album3"); err != nil || got != nil {
		t.Fatalf("no album art = %v %v", got, err)
	}
}

func readDirNames(dir string) ([]string, error) {
	entries, err := osReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(entries))
	for _, name := range entries {
		out = append(out, name)
	}
	return out, nil
}

func TestArtistTopTracksAndSongSearch(t *testing.T) {
	ctx := context.Background()
	raw := testMusicDB(t)
	now := nowMs()
	if _, err := raw.Exec(ctx, `INSERT INTO music_artists (id, musicbrainz_id, name, created_at, updated_at) VALUES ('artist1', 'local-artist:x', 'Test Artist', ?, ?)`, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(ctx, `INSERT INTO music_albums (id, artist_id, musicbrainz_id, title, created_at, updated_at) VALUES ('a1', 'artist1', 'local-album:x', 'Album', ?, ?)`, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(ctx, `INSERT INTO music_tracks (id, album_id, number, title, duration_ms, created_at, updated_at) VALUES ('t1', 'a1', 1, 'One', 180000, ?, ?), ('t2', 'a1', 2, 'Two', 200000, ?, ?)`, now, now, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(ctx, `INSERT INTO music_files (id, artist_id, album_id, track_id, root, relative_path, size_bytes, format, imported_at) VALUES ('f1', 'artist1', 'a1', 't1', '/music', 'one.flac', 10, 'flac', ?)`, now); err != nil {
		t.Fatal(err)
	}
	deezerFetch := func(ctx context.Context, req *http.Request) (*http.Response, error) {
		rawURL := req.URL.String()
		if strings.Contains(rawURL, "search/artist") {
			return jsonFetchResponse(req, 200, map[string]any{"data": []any{
				map[string]any{"id": 1, "name": "Test Artist"}, map[string]any{"id": 2, "name": "Test Artist Tribute"},
			}}, ""), nil
		}
		if strings.Contains(rawURL, "/artist/1/top") {
			return jsonFetchResponse(req, 200, map[string]any{"data": []any{
				map[string]any{"title": "One", "duration": 180, "artist": map[string]any{"name": "Test Artist"}, "album": map[string]any{"title": "Album", "cover_xl": "https://cdn-images.dzcdn.net/cover1.jpg"}},
				map[string]any{"title": "Two", "duration": 200, "artist": map[string]any{"name": "Test Artist"}, "album": map[string]any{"title": "Album", "cover_xl": "https://cdn-images.dzcdn.net/cover2.jpg"}},
				map[string]any{"title": "One (feat. Guest)", "duration": 181, "artist": map[string]any{"name": "Test Artist"}, "album": map[string]any{"title": "Album"}},
				map[string]any{"title": "Foreign Hit", "duration": 100, "artist": map[string]any{"name": "Someone Else"}, "album": map[string]any{"title": "Other"}},
			}}, ""), nil
		}
		return jsonFetchResponse(req, 200, map[string]any{"data": []any{}}, ""), nil
	}
	discovery := &ArtistDiscovery{DB: raw, Fetch: deezerFetch}
	result, err := discovery.TopTracks(ctx, "artist1", 50)
	if err != nil {
		t.Fatal(err)
	}
	if result.Provider != "deezer" || result.ArtistName != "Test Artist" || len(result.Tracks) != 2 {
		t.Fatalf("top tracks = %+v", result)
	}
	if result.Tracks[0].Title != "One" || result.Tracks[1].Title != "Two" {
		t.Fatalf("titles = %+v", result.Tracks)
	}
	if !result.Tracks[0].InLibrary || result.Tracks[0].FileID == nil || *result.Tracks[0].FileID != "f1" ||
		result.Tracks[0].TrackID == nil || *result.Tracks[0].TrackID != "t1" || result.Tracks[0].AlbumID == nil || *result.Tracks[0].AlbumID != "a1" ||
		result.Tracks[0].DurationMs != 180_000 || result.Tracks[0].SearchQuery != "Test Artist One" {
		t.Fatalf("track0 = %+v", result.Tracks[0])
	}
	if result.Tracks[1].InLibrary || result.Tracks[1].FileID != nil || result.Tracks[1].DurationMs != 200_000 {
		t.Fatalf("track1 = %+v", result.Tracks[1])
	}
	itunesFetch := func(ctx context.Context, req *http.Request) (*http.Response, error) {
		rawURL := req.URL.String()
		if strings.Contains(rawURL, "search/artist") {
			return jsonFetchResponse(req, 200, map[string]any{"data": []any{map[string]any{"id": 9, "name": "Someone Else"}}}, ""), nil
		}
		if strings.Contains(rawURL, "itunes.apple.com") {
			return jsonFetchResponse(req, 200, map[string]any{"results": []any{
				map[string]any{"trackName": "Hit One", "artistName": "Test Artist", "collectionName": "Album", "trackTimeMillis": 210_000, "artworkUrl100": "https://is1-ssl.mzstatic.com/image/thumb/x/100x100bb.jpg"},
				map[string]any{"trackName": "Foreign", "artistName": "Another Artist", "collectionName": "Other", "trackTimeMillis": 100_000},
			}}, ""), nil
		}
		return jsonFetchResponse(req, 200, map[string]any{"data": []any{}}, ""), nil
	}
	itunesResult, err := (&ArtistDiscovery{DB: raw, Fetch: itunesFetch}).TopTracks(ctx, "artist1", 50, true)
	if err != nil {
		t.Fatal(err)
	}
	if itunesResult.Provider != "itunes" || len(itunesResult.Tracks) != 1 || itunesResult.Tracks[0].Title != "Hit One" ||
		itunesResult.Tracks[0].Album != "Album" || itunesResult.Tracks[0].DurationMs != 210_000 || !strings.Contains(itunesResult.Tracks[0].CoverURL, "600x600bb") {
		t.Fatalf("itunes result = %+v", itunesResult)
	}
	emptyResult, err := (&ArtistDiscovery{DB: raw, Fetch: func(ctx context.Context, req *http.Request) (*http.Response, error) {
		return jsonFetchResponse(req, 200, map[string]any{"data": []any{}, "results": []any{}}, ""), nil
	}}).TopTracks(ctx, "artist1", 50, true)
	if err != nil {
		t.Fatal(err)
	}
	if emptyResult.Provider != "none" || len(emptyResult.Tracks) != 0 || !strings.Contains(emptyResult.Message, "No popular-track list") {
		t.Fatalf("empty result = %+v", emptyResult)
	}
	// Artist song search via TIDAL and Deezer fallback.
	captured := ""
	tidalDiscovery := &ArtistDiscovery{DB: raw, SearchTidalTracks: func(ctx context.Context, query string, limit int) ([]TidalTrackSearchItem, error) {
		captured = query + "|" + itoa(limit)
		return []TidalTrackSearchItem{
			{TidalID: "500", Title: "One", Artist: "Test Artist", PrimaryArtist: "Test Artist", Album: "Album", AlbumArtist: "Test Artist", DurationMs: 180_000, CoverURL: "https://resources.tidal.com/images/x/640x640.jpg"},
			{TidalID: "501", Title: "One (Live)", Artist: "Test Artist, Guest", PrimaryArtist: "Test Artist", Album: "Live Album", AlbumArtist: "Test Artist", DurationMs: 190_000},
			{TidalID: "502", Title: "Foreign", Artist: "Someone Else", PrimaryArtist: "Someone Else", Album: "Other", AlbumArtist: "Someone Else", DurationMs: 1000},
			{TidalID: "503", Title: "Other Song", Artist: "Test Artist", PrimaryArtist: "Test Artist", Album: "Album", AlbumArtist: "Test Artist", DurationMs: 1000},
		}, nil
	}}
	songResult, err := tidalDiscovery.SearchSongs(ctx, "artist1", "One", 25)
	if err != nil {
		t.Fatal(err)
	}
	if captured != "Test Artist One|25" || songResult.Provider != "tidal" || len(songResult.Tracks) != 2 ||
		songResult.Tracks[0].Title != "One" || songResult.Tracks[1].Title != "One (Live)" {
		t.Fatalf("tidal song search = %+v captured=%q", songResult, captured)
	}
	if !songResult.Tracks[0].InLibrary || songResult.Tracks[0].FileID == nil || *songResult.Tracks[0].FileID != "f1" ||
		songResult.Tracks[0].SourceURL != "https://tidal.com/browse/track/500" || songResult.Tracks[0].SearchQuery != "Test Artist One" ||
		songResult.Tracks[1].InLibrary || songResult.Tracks[1].SourceURL != "https://tidal.com/browse/track/501" {
		t.Fatalf("tidal song tracks = %+v", songResult.Tracks)
	}
	deezerSongFetch := func(ctx context.Context, req *http.Request) (*http.Response, error) {
		if strings.Contains(req.URL.String(), "api.deezer.com/search") {
			return jsonFetchResponse(req, 200, map[string]any{"data": []any{
				map[string]any{"title": "One", "duration": 180, "artist": map[string]any{"name": "Test Artist"}, "album": map[string]any{"title": "Album", "cover_xl": "https://cdn-images.dzcdn.net/cover1.jpg"}},
				map[string]any{"title": "Other Song", "duration": 120, "artist": map[string]any{"name": "Test Artist"}, "album": map[string]any{"title": "Album"}},
				map[string]any{"title": "Foreign", "duration": 100, "artist": map[string]any{"name": "Someone Else"}, "album": map[string]any{"title": "Other"}},
			}}, ""), nil
		}
		return jsonFetchResponse(req, 200, map[string]any{"data": []any{}}, ""), nil
	}
	fallbackResult, err := (&ArtistDiscovery{DB: raw, Fetch: deezerSongFetch, SearchTidalTracks: func(ctx context.Context, query string, limit int) ([]TidalTrackSearchItem, error) {
		return nil, io.EOF
	}}).SearchSongs(ctx, "artist1", "One", 25, true)
	if err != nil {
		t.Fatal(err)
	}
	if fallbackResult.Provider != "deezer" || len(fallbackResult.Tracks) != 1 || fallbackResult.Tracks[0].Title != "One" ||
		!fallbackResult.Tracks[0].InLibrary || fallbackResult.Tracks[0].Provider != "deezer" || fallbackResult.Tracks[0].SourceURL != "" {
		t.Fatalf("deezer song fallback = %+v", fallbackResult)
	}
}
