package music

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestArtistDiscoveryCachesProviderTracksAndRefreshesLibraryState(t *testing.T) {
	ctx := context.Background()
	raw := testMusicDB(t)
	now := nowMs()
	if _, err := raw.Exec(ctx, `INSERT INTO music_artists (id, musicbrainz_id, name, created_at, updated_at) VALUES ('artist1', 'local-artist:x', 'Test Artist', ?, ?)`, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(ctx, `INSERT INTO music_albums (id, artist_id, musicbrainz_id, title, created_at, updated_at) VALUES ('a1', 'artist1', 'local-album:x', 'Album', ?, ?)`, now, now); err != nil {
		t.Fatal(err)
	}
	calls := 0
	fetch := func(ctx context.Context, req *http.Request) (*http.Response, error) {
		calls++
		rawURL := req.URL.String()
		if strings.Contains(rawURL, "search/artist") {
			return jsonFetchResponse(req, 200, map[string]any{"data": []any{map[string]any{"id": 1, "name": "Test Artist"}}}, ""), nil
		}
		if strings.Contains(rawURL, "/artist/1/top") {
			return jsonFetchResponse(req, 200, map[string]any{"data": []any{
				map[string]any{"title": "One", "duration": 180, "artist": map[string]any{"name": "Test Artist"}, "album": map[string]any{"title": "Album"}},
			}}, ""), nil
		}
		return jsonFetchResponse(req, 200, map[string]any{"data": []any{}}, ""), nil
	}
	discovery := &ArtistDiscovery{DB: raw, Fetch: fetch}
	first, err := discovery.TopTracks(ctx, "artist1", 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Tracks) != 1 || first.Tracks[0].InLibrary {
		t.Fatalf("first result = %+v", first)
	}
	firstCalls := calls
	second, err := discovery.TopTracks(ctx, "artist1", 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Tracks) != 1 || calls != firstCalls {
		t.Fatalf("second result reused provider cache: tracks=%+v calls=%d want=%d", second.Tracks, calls, firstCalls)
	}
	if _, err := raw.Exec(ctx, `INSERT INTO music_tracks (id, album_id, number, title, duration_ms, created_at, updated_at) VALUES ('t1', 'a1', 1, 'One', 180000, ?, ?)`, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(ctx, `INSERT INTO music_files (id, artist_id, album_id, track_id, root, relative_path, size_bytes, format, imported_at) VALUES ('f1', 'artist1', 'a1', 't1', '/music', 'one.flac', 10, 'flac', ?)`, now); err != nil {
		t.Fatal(err)
	}
	third, err := discovery.TopTracks(ctx, "artist1", 50)
	if err != nil {
		t.Fatal(err)
	}
	if calls != firstCalls {
		t.Fatalf("cached top tracks refetched providers: calls=%d want=%d", calls, firstCalls)
	}
	if !third.Tracks[0].InLibrary || third.Tracks[0].FileID == nil || *third.Tracks[0].FileID != "f1" {
		t.Fatalf("cached track did not pick up fresh library state: %+v", third.Tracks[0])
	}
	if _, err := discovery.TopTracks(ctx, "artist1", 50, true); err != nil {
		t.Fatal(err)
	}
	if calls <= firstCalls {
		t.Fatalf("force refresh did not re-query providers: calls=%d first=%d", calls, firstCalls)
	}
}
