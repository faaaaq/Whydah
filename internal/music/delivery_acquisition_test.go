package music

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTrackMatching(t *testing.T) {
	tracks := []MusicTrack{
		{ID: "t1", AlbumID: "album", Disc: 1, Number: 1, Title: "One", MusicBrainzID: "11111111-1111-1111-1111-111111111111", DurationMs: 180000},
		{ID: "t2", AlbumID: "album", Disc: 1, Number: 2, Title: "Two (feat. Guest)", RecordingID: "22222222-2222-2222-2222-222222222222", DurationMs: 180000},
		{ID: "t3", AlbumID: "album", Disc: 2, Number: 1, Title: "Three", DurationMs: 180000},
	}
	file := ScanFileRow{ID: "file", ScanID: "scan", Root: "/music", RelativePath: "x.flac", Format: "flac", DurationMs: 180000, TagAlbum: "Album", TagJSON: "{}", State: "unresolved"}
	with := func(fn func(*ScanFileRow)) ScanFileRow { copy := file; fn(&copy); return copy }

	if got := MatchTrackInAlbum(tracks, with(func(f *ScanFileRow) {
		f.TagMusicbrainzTrack = "11111111-1111-1111-1111-111111111111"
		f.TagTitle = "Something else"
	})); got.TrackID == nil || *got.TrackID != "t1" {
		t.Fatalf("mb track id match = %+v", got)
	}
	if got := MatchTrackInAlbum(tracks, with(func(f *ScanFileRow) {
		f.TagMusicbrainzRecording = "22222222-2222-2222-2222-222222222222"
		f.TagTitle = "Anything"
	})); got.TrackID == nil || *got.TrackID != "t2" {
		t.Fatalf("recording match = %+v", got)
	}
	single := []MusicTrack{tracks[0], tracks[1]}
	if got := MatchTrackInAlbum(single, with(func(f *ScanFileRow) { f.TagTrack = intPtr(2); f.TagTitle = "Two" })); got.TrackID == nil || *got.TrackID != "t2" {
		t.Fatalf("single disc match = %+v", got)
	}
	if got := MatchTrackInAlbum(tracks, with(func(f *ScanFileRow) { f.TagTrack = intPtr(1); f.TagTitle = "Three" })); got.TrackID == nil || *got.TrackID != "t3" {
		t.Fatalf("multi disc title match = %+v", got)
	}
	if got := MatchTrackInAlbum(tracks, with(func(f *ScanFileRow) { f.TagTitle = "Two" })); got.TrackID == nil || *got.TrackID != "t2" {
		t.Fatalf("featured fold match = %+v", got)
	}
	ambiguous := []MusicTrack{
		{ID: "a", Disc: 1, Number: 1, Title: "Song"},
		{ID: "b", Disc: 1, Number: 2, Title: "Song (feat. X)"},
	}
	got := MatchTrackInAlbum(ambiguous, with(func(f *ScanFileRow) { f.TagTitle = "Song" }))
	if got.TrackID == nil || *got.TrackID != "a" || got.Ambiguous {
		t.Fatalf("ambiguous base title = %+v", got)
	}
	unknown := MatchTrackInAlbum(tracks, with(func(f *ScanFileRow) { f.TagTitle = "Nope" }))
	if unknown.TrackID != nil || unknown.Ambiguous {
		t.Fatalf("unknown title = %+v", unknown)
	}
}

func TestQualityProfilesAndConversionDecisions(t *testing.T) {
	wantKeys := []string{"original", "lossless-archive", "lossless-opus", "opus-economy", "opus-balanced", "opus-high", "opus-premium", "opus-maximum", "mp3-compatible", "mp3-maximum", "aac-compatible", "aac-high"}
	if len(BuiltinMusicProfiles) != len(wantKeys) {
		t.Fatalf("builtin count = %d", len(BuiltinMusicProfiles))
	}
	for i, key := range wantKeys {
		if BuiltinMusicProfiles[i].Key != key || !BuiltinMusicProfiles[i].Builtin {
			t.Fatalf("profile %d = %+v", i, BuiltinMusicProfiles[i])
		}
	}
	profile := func(key string) MusicQualityProfile {
		for _, candidate := range BuiltinMusicProfiles {
			if candidate.Key == key {
				return candidate
			}
		}
		t.Fatalf("missing profile %s", key)
		return MusicQualityProfile{}
	}
	if ProfileFileExtension(profile("lossless-archive")) != ".flac" || ProfileFileExtension(profile("mp3-maximum")) != ".mp3" ||
		ProfileFileExtension(profile("aac-high")) != ".m4a" || ProfileFileExtension(profile("opus-high")) != ".opus" ||
		ProfileFileExtension(profile("original")) != "" || ProfileContentType(profile("aac-high")) != "audio/mp4" ||
		!IsLosslessFormat("FLAC") || IsLosslessFormat("mp3") {
		t.Fatal("profile mapping mismatch")
	}
	for _, tc := range []struct {
		format   string
		bitrate  int
		key      string
		expected bool
	}{
		{"flac", 900, "original", false}, {"flac", 900, "lossless-archive", false},
		{"opus", 96, "opus-premium", false}, {"mp3", 320, "mp3-maximum", false},
		{"flac", 900, "opus-high", true}, {"mp3", 128, "mp3-maximum", false},
		{"mp3", 320, "mp3-compatible", true}, {"mp3", 128, "lossless-archive", true},
	} {
		got := DecideConversion(tc.format, tc.bitrate, profile(tc.key))
		if got.Needed != tc.expected {
			t.Fatalf("decide(%s,%d,%s) = %+v", tc.format, tc.bitrate, tc.key, got)
		}
	}
	custom := MusicQualityProfile{Key: "custom-flac-only", Name: "FLAC only", Codec: "flac", Container: "flac", RequireLossless: boolPtr(true), CompressionLevel: intPtr(8)}
	decision := DecideConversion("mp3", 320, custom)
	if decision.Needed || decision.Skipped != "lossless_required" {
		t.Fatalf("requireLossless decision = %+v", decision)
	}
	mp3 := BuildMusicFfmpegArgs("in.flac", "out.mp3", profile("mp3-maximum"), MusicFfmpegOptions{PreserveMetadata: true})
	joined := strings.Join(mp3, " ")
	for _, want := range []string{"libmp3lame", "320k", "-map_metadata"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("mp3 args missing %q: %v", want, mp3)
		}
	}
	if mp3[len(mp3)-1] != "out.mp3" {
		t.Fatalf("mp3 last arg = %q", mp3[len(mp3)-1])
	}
	flacArgs := strings.Join(BuildMusicFfmpegArgs("in.flac", "out.flac", profile("lossless-archive"), MusicFfmpegOptions{PreserveMetadata: true}), " ")
	if !strings.Contains(flacArgs, "-compression_level") || !strings.Contains(flacArgs, "8") || !strings.Contains(flacArgs, "-c:v") {
		t.Fatalf("flac args = %s", flacArgs)
	}
	aacArgs := strings.Join(BuildMusicFfmpegArgs("in.flac", "out.m4a", profile("aac-high"), MusicFfmpegOptions{PreserveMetadata: true}), " ")
	if !strings.Contains(aacArgs, "aac") || !strings.Contains(aacArgs, "256k") || !strings.Contains(aacArgs, "+faststart") {
		t.Fatalf("aac args = %s", aacArgs)
	}
	opusArgs := strings.Join(BuildMusicFfmpegArgs("in.flac", "out.opus", profile("opus-high"), MusicFfmpegOptions{PreserveMetadata: true}), " ")
	if !strings.Contains(opusArgs, "libopus") || !strings.Contains(opusArgs, "128k") {
		t.Fatalf("opus args = %s", opusArgs)
	}
	stream := BuildStreamFfmpegArgs("opus", 96, 30)
	wantPrefix := []string{"-hide_banner", "-loglevel", "error", "-nostdin", "-i", "pipe:0", "-ss", "30", "-vn"}
	for i, want := range wantPrefix {
		if stream[i] != want {
			t.Fatalf("stream arg %d = %q, want %q (%v)", i, stream[i], want, stream)
		}
	}
	if !strings.Contains(strings.Join(BuildStreamFfmpegArgs("mp3", 999, 0), " "), "320k") {
		t.Fatal("mp3 clamp missing")
	}
	if !strings.Contains(strings.Join(BuildStreamFfmpegArgs("flac", 0, 0), " "), "-c:a flac -f flac pipe:1") {
		t.Fatal("flac stream args mismatch")
	}
	if OutputCodec("m4a") != "aac" || OutputCodec("oga") != "opus" || OutputCodec("aiff") != "wav" || StreamContentType("mp3") != "audio/mpeg" {
		t.Fatal("output codec/content type mismatch")
	}
}

func TestAudioCandidateScoring(t *testing.T) {
	if !AudioCandidateMatchesTitle("Artist - Song Name (Official Video)", "Song Name") ||
		AudioCandidateMatchesTitle("Song Namesake", "Song Name") ||
		!AudioCandidateMatchesTitle("Song [Remastered] Name", "Song Name") ||
		!AudioCandidateMatchesTitle("Anything", "") {
		t.Fatal("title matching mismatch")
	}
	qualifiers := AudioVersionQualifiers("Song (Radio Edit)")
	if len(qualifiers) != 1 || qualifiers[0] != "radio edit" {
		t.Fatalf("radio edit = %v", qualifiers)
	}
	liveRemix := AudioVersionQualifiers("Song (Live Remix)")
	if len(liveRemix) != 2 || liveRemix[0] != "remix" || liveRemix[1] != "live" {
		t.Fatalf("live remix = %v", liveRemix)
	}
	if got := AudioVersionQualifiers("Song (Sped Up)"); len(got) != 1 || got[0] != "sped up" {
		t.Fatalf("sped up = %v", got)
	}
	if got := AudioVersionQualifiers("Song (Deluxe Remastered)"); len(got) != 2 || got[0] != "remastered" || got[1] != "deluxe" {
		t.Fatalf("deluxe remastered = %v", got)
	}
	if !AudioChannelMatchesArtist("Artist - Topic", "Artist") || !AudioChannelMatchesArtist("ArtistVEVO", "Artist") ||
		!AudioChannelMatchesArtist("Artist Official", "Artist") || AudioChannelMatchesArtist("Someone Else", "Artist") {
		t.Fatal("channel matching mismatch")
	}
	selection := EvaluateAudioCandidates([]AudioCandidate{
		{ID: "a", Title: "Song", Channel: "Artist - Topic", DurationSeconds: 200},
		{ID: "b", Title: "Song (Live)", Channel: "Artist", DurationSeconds: 200},
		{ID: "c", Title: "Song", Channel: "Other Channel", DurationSeconds: 200},
	}, AudioMatchRequest{Title: "Song", Artist: "Artist", DurationMs: 203_000})
	if selection.Chosen == nil || selection.Chosen.ID != "a" || selection.Decisions[0].Score != 177 {
		t.Fatalf("selection = %+v", selection)
	}
	tie := EvaluateAudioCandidates([]AudioCandidate{
		{ID: "a", Title: "Song", Channel: "Artist", DurationSeconds: 100},
		{ID: "b", Title: "Song", Channel: "Artist", DurationSeconds: 100},
	}, AudioMatchRequest{Title: "Song", Artist: "Artist", DurationMs: 100_000})
	if tie.Chosen != nil || !strings.Contains(tie.Reason, "equally strong evidence") {
		t.Fatalf("tie = %+v", tie)
	}
	none := EvaluateAudioCandidates([]AudioCandidate{{ID: "a", Title: "Song", Channel: "Artist", DurationSeconds: 140}}, AudioMatchRequest{Title: "Song", Artist: "Artist", DurationMs: 100_000})
	if none.Chosen != nil || !strings.Contains(none.Reason, "No candidate") {
		t.Fatalf("none = %+v", none)
	}
	releaseVariant := EvaluateAudioCandidates([]AudioCandidate{
		{ID: "a", Title: "Song (Remastered)", Channel: "Some Uploader", DurationSeconds: 100},
		{ID: "b", Title: "Song (Remastered)", Channel: "Artist Official", DurationSeconds: 100},
	}, AudioMatchRequest{Title: "Song", Artist: "Artist", DurationMs: 100_000})
	if releaseVariant.Chosen == nil || releaseVariant.Chosen.ID != "b" {
		t.Fatalf("release variant = %+v", releaseVariant)
	}
	collab := EvaluateAudioCandidates([]AudioCandidate{{ID: "c", Title: "Song (feat. Guest)", Channel: "Different Uploader", DurationSeconds: 100}}, AudioMatchRequest{Title: "Song (feat. Guest)", Artist: "Artist", DurationMs: 100_000})
	if len(collab.Decisions) == 0 || !collab.Decisions[0].Eligible {
		t.Fatalf("collab = %+v", collab)
	}
}

type testSource struct {
	name       string
	searchFn   func(ctx context.Context, query string, limit int) ([]AudioCandidate, error)
	downloadFn func(ctx context.Context, id, dir, format string) (AudioFile, error)
	ownsFn     func(id string) bool
	avail      bool
}

func (s *testSource) Name() string                                { return s.name }
func (s *testSource) Available(ctx context.Context) (bool, error) { return s.avail, nil }
func (s *testSource) Search(ctx context.Context, query string, limit int) ([]AudioCandidate, error) {
	if s.searchFn != nil {
		return s.searchFn(ctx, query, limit)
	}
	return []AudioCandidate{}, nil
}
func (s *testSource) Download(ctx context.Context, id, dir, format string) (AudioFile, error) {
	if s.downloadFn != nil {
		return s.downloadFn(ctx, id, dir, format)
	}
	return AudioFile{}, nil
}
func (s *testSource) Inspect(ctx context.Context, rawURL string) (AudioInspection, error) {
	return AudioInspection{}, errors.New("cannot inspect")
}
func (s *testSource) Owns(id string) bool {
	if s.ownsFn != nil {
		return s.ownsFn(id)
	}
	return false
}

func TestAudioSourceChainAndYtDlpArgs(t *testing.T) {
	ctx := context.Background()
	fallback := &testSource{name: "YouTube", searchFn: func(ctx context.Context, q string, l int) ([]AudioCandidate, error) {
		return []AudioCandidate{{ID: "vid12345678", Title: "Song", Channel: "Artist", DurationSeconds: 100}}, nil
	}}
	primary := &testSource{name: "TIDAL", searchFn: func(ctx context.Context, q string, l int) ([]AudioCandidate, error) {
		return nil, errors.New("no session")
	}}
	chain := NewPriorityAudioSource(primary, fallback)
	results, err := chain.Search(ctx, "artist song", 10)
	if err != nil || len(results) == 0 || results[0].ID != "vid12345678" {
		t.Fatalf("chain fallback = %+v %v", results, err)
	}
	zeroPrimary := &testSource{name: "TIDAL"}
	chainZero := NewPriorityAudioSource(zeroPrimary, fallback)
	if got, _ := chainZero.Search(ctx, "q", 5); len(got) == 0 || got[0].ID != "vid12345678" {
		t.Fatalf("zero primary fallback = %+v", got)
	}
	hitPrimary := &testSource{name: "TIDAL", searchFn: func(ctx context.Context, q string, l int) ([]AudioCandidate, error) {
		return []AudioCandidate{{ID: "https://tidal.com/browse/track/1", Title: "Song", Channel: "Artist", DurationSeconds: 100}}, nil
	}}
	fallbackCalled := false
	watched := &testSource{name: "YouTube", searchFn: func(ctx context.Context, q string, l int) ([]AudioCandidate, error) {
		fallbackCalled = true
		return nil, nil
	}}
	if got, _ := NewPriorityAudioSource(hitPrimary, watched).Search(ctx, "q", 5); len(got) == 0 || fallbackCalled {
		t.Fatal("primary hit should not call fallback")
	}
	badFallback := &testSource{name: "YouTube", searchFn: func(ctx context.Context, q string, l int) ([]AudioCandidate, error) {
		return nil, errors.New("offline")
	}}
	if _, err := NewPriorityAudioSource(primary, badFallback).Search(ctx, "q", 5); err == nil || !strings.Contains(err.Error(), "TIDAL search: no session; YouTube search: offline") {
		t.Fatalf("combined search error = %v", err)
	}
	primaryOwns := "https://tidal.com/browse/track/1"
	downPrimary := &testSource{name: "TIDAL", ownsFn: func(id string) bool { return id == primaryOwns }, downloadFn: func(ctx context.Context, id, dir, format string) (AudioFile, error) {
		return AudioFile{}, errors.New("TIDAL download failed")
	}}
	fallbackDownloaded := false
	downFallback := &testSource{name: "YouTube", ownsFn: func(id string) bool { return bareVideoID.MatchString(id) }, downloadFn: func(ctx context.Context, id, dir, format string) (AudioFile, error) {
		fallbackDownloaded = true
		return AudioFile{Path: "/tmp/x", Format: "m4a"}, nil
	}}
	if _, err := NewPriorityAudioSource(downPrimary, downFallback).Download(ctx, primaryOwns, "/tmp", ""); err == nil || !strings.Contains(err.Error(), "TIDAL download failed") || fallbackDownloaded {
		t.Fatalf("download reroute = %v", err)
	}
	searchArgs := BuildYtDlpSearchArgs("artist song", 5)
	if !containsArg(searchArgs, "--flat-playlist") || !containsArg(searchArgs, "--dump-single-json") || searchArgs[len(searchArgs)-1] != "ytsearch5:artist song" {
		t.Fatalf("yt search args = %v", searchArgs)
	}
	downloadArgs := BuildYtDlpDownloadArgs("vid12345678", "/downloads/stage", "")
	if !containsArg(downloadArgs, "-f") || !containsArg(downloadArgs, "bestaudio/best") || downloadArgs[len(downloadArgs)-1] != "https://www.youtube.com/watch?v=vid12345678" {
		t.Fatalf("yt download args = %v", downloadArgs)
	}
}

func containsArg(args []string, want string) bool {
	for _, arg := range args {
		if arg == want {
			return true
		}
	}
	return false
}

type testTidalStore struct{ data *TidalIntegrationData }

func (s *testTidalStore) Load(ctx context.Context) (*TidalIntegrationData, error) { return s.data, nil }
func (s *testTidalStore) Save(ctx context.Context, data *TidalIntegrationData) error {
	s.data = data
	return nil
}

func jsonHTTPResponse(req *http.Request, status int, payload any) *http.Response {
	var body []byte
	if text, ok := payload.(string); ok {
		body = []byte(text)
	} else {
		body, _ = json.Marshal(payload)
	}
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       ioNopCloser(body),
		Request:    req,
	}
}

type nopCloser struct{ *strings.Reader }

func (nopCloser) Close() error { return nil }
func ioNopCloser(data []byte) *nopCloser {
	return &nopCloser{Reader: strings.NewReader(string(data))}
}

func testTidalClient(t *testing.T, fetch func(ctx context.Context, req *http.Request) (*http.Response, error)) (*TidalClient, *testTidalStore) {
	t.Helper()
	store := &testTidalStore{data: &TidalIntegrationData{
		Token:             &TidalToken{AccessToken: "token", RefreshToken: "refresh", ExpiresAt: time.Now().UnixMilli() + 3_600_000, UserID: "1"},
		VerificationState: "verified",
	}}
	client := NewTidalClient(store)
	client.Fetch = fetch
	return client, store
}

func TestTidalClient(t *testing.T) {
	ctx := context.Background()
	client, _ := testTidalClient(t, func(ctx context.Context, req *http.Request) (*http.Response, error) {
		if !strings.Contains(req.URL.String(), "api.tidal.com/v1/search") {
			return jsonHTTPResponse(req, 404, "not found"), nil
		}
		return jsonHTTPResponse(req, 200, map[string]any{
			"tracks": map[string]any{"items": []any{map[string]any{
				"id": 42, "title": "Song", "artists": []any{map[string]any{"name": "Artist"}}, "album": map[string]any{"title": "Album"}, "duration": 180,
			}}},
		}), nil
	})
	results, err := client.SearchTracks(ctx, "song", 5)
	if err != nil || len(results) != 1 || results[0].ID != "https://tidal.com/browse/track/42" || results[0].Title != "Song" || results[0].Channel != "Artist" || results[0].DurationSeconds != 180 {
		t.Fatalf("searchTracks = %+v %v", results, err)
	}
	detailsClient, _ := testTidalClient(t, func(ctx context.Context, req *http.Request) (*http.Response, error) {
		rawURL := req.URL.String()
		if strings.Contains(rawURL, "/search?") && strings.Contains(rawURL, "types=TRACKS") {
			return jsonHTTPResponse(req, 200, map[string]any{
				"tracks": map[string]any{"items": []any{map[string]any{
					"id": 42, "title": "Song", "artists": []any{map[string]any{"name": "Artist"}, map[string]any{"name": "Guest"}},
					"album": map[string]any{"title": "Album", "cover": "11111111-2222-3333-4444-555555555555"}, "duration": 180,
				}}},
			}), nil
		}
		return jsonHTTPResponse(req, 404, "not found"), nil
	})
	details, err := detailsClient.SearchTrackDetails(ctx, "Artist Song", 5)
	if err != nil || len(details) != 1 {
		t.Fatalf("searchTrackDetails = %+v %v", details, err)
	}
	want := TidalTrackSearchItem{
		TidalID: "42", Title: "Song", Artist: "Artist, Guest", PrimaryArtist: "Artist", Album: "Album", AlbumArtist: "Artist",
		DurationMs: 180_000, CoverURL: "https://resources.tidal.com/images/11111111/2222/3333/4444/555555555555/640x640.jpg",
	}
	if details[0] != want {
		t.Fatalf("details = %+v, want %+v", details[0], want)
	}
	discClient, _ := testTidalClient(t, func(ctx context.Context, req *http.Request) (*http.Response, error) {
		rawURL := req.URL.String()
		switch {
		case strings.Contains(rawURL, "/search?") && strings.Contains(rawURL, "types=ARTISTS"):
			return jsonHTTPResponse(req, 200, map[string]any{"artists": map[string]any{"items": []any{
				map[string]any{"id": 123, "name": "Test Artist"}, map[string]any{"id": 124, "name": "Other"},
			}}}), nil
		case strings.Contains(rawURL, "/artists/123/albums"):
			return jsonHTTPResponse(req, 200, map[string]any{"items": []any{
				map[string]any{"id": 900, "title": "Album One", "releaseDate": "2020-05-01", "numberOfTracks": 12, "type": "ALBUM", "cover": "11111111-2222-3333-4444-555555555555", "artist": map[string]any{"name": "Test Artist"}},
				map[string]any{"id": 901, "title": "Short Player", "releaseDate": "2022-01-01", "numberOfTracks": 5, "cover": "22222222-2222-3333-4444-555555555555"},
			}}), nil
		case strings.Contains(rawURL, "/albums/900/items"):
			return jsonHTTPResponse(req, 200, map[string]any{"items": []any{
				map[string]any{"item": map[string]any{"id": 501, "title": "Second", "duration": 200, "trackNumber": 2, "volumeNumber": 1}, "type": "track"},
				map[string]any{"item": map[string]any{"id": 500, "title": "First", "duration": 100, "trackNumber": 1, "volumeNumber": 1}, "type": "track"},
			}}), nil
		case strings.Contains(rawURL, "/albums/900"):
			return jsonHTTPResponse(req, 200, map[string]any{
				"id": 900, "title": "Album One", "releaseDate": "2020-05-01", "numberOfTracks": 2, "type": "ALBUM",
				"cover": "11111111-2222-3333-4444-555555555555", "artist": map[string]any{"name": "Test Artist"},
			}), nil
		default:
			return jsonHTTPResponse(req, 404, "not found"), nil
		}
	})
	artists, err := discClient.SearchArtists(ctx, "Test Artist", 10)
	if err != nil || len(artists) != 2 || artists[0] != (TidalArtistSummary{ID: "123", Name: "Test Artist"}) {
		t.Fatalf("searchArtists = %+v %v", artists, err)
	}
	albums, err := discClient.GetArtistAlbums(ctx, "123")
	if err != nil || len(albums) != 2 {
		t.Fatalf("artist albums = %+v %v", albums, err)
	}
	year1, year2 := 2020, 2022
	if albums[0].TidalID != "900" || albums[0].Year == nil || *albums[0].Year != year1 || albums[0].PrimaryType != "ALBUM" ||
		albums[0].TrackCount == nil || *albums[0].TrackCount != 12 || albums[0].ArtistName != "Test Artist" ||
		albums[1].TidalID != "901" || albums[1].Year == nil || *albums[1].Year != year2 || albums[1].PrimaryType != "EP" || albums[1].ArtistName != "" {
		t.Fatalf("albums = %+v", albums)
	}
	detail, err := discClient.GetAlbum(ctx, "900")
	if err != nil || detail.Album.TidalID != "900" || len(detail.Tracks) != 2 {
		t.Fatalf("album detail = %+v %v", detail, err)
	}
	if detail.Tracks[0] != (TidalTrackSummary{TidalID: "500", Title: "First", Disc: 1, Number: 1, DurationMs: 100_000}) ||
		detail.Tracks[1] != (TidalTrackSummary{TidalID: "501", Title: "Second", Disc: 1, Number: 2, DurationMs: 200_000}) {
		t.Fatalf("album tracks = %+v", detail.Tracks)
	}
	dir := t.TempDir()
	manifest := base64.StdEncoding.EncodeToString([]byte(`{"urls":["https://cdn/1","https://cdn/2"],"codecs":"flac","mimeType":"audio/flac","encryptionType":"NONE"}`))
	okClient, _ := testTidalClient(t, func(ctx context.Context, req *http.Request) (*http.Response, error) {
		rawURL := req.URL.String()
		if strings.Contains(rawURL, "playbackinfopostpaywall") {
			return jsonHTTPResponse(req, 200, map[string]any{"manifest": manifest, "manifestMimeType": "application/vnd.tidal.bts"}), nil
		}
		if rawURL == "https://cdn/1" {
			return &http.Response{StatusCode: 200, Body: ioNopCloser([]byte{1, 2, 3}), Header: http.Header{}, Request: req}, nil
		}
		if rawURL == "https://cdn/2" {
			return &http.Response{StatusCode: 200, Body: ioNopCloser([]byte{4, 5}), Header: http.Header{}, Request: req}, nil
		}
		return jsonHTTPResponse(req, 404, "not found"), nil
	})
	downloaded, err := okClient.DownloadTrack(ctx, "https://tidal.com/browse/track/42", dir)
	if err != nil || downloaded.Format != "flac" || !strings.HasSuffix(downloaded.Path, ".flac") {
		t.Fatalf("downloadTrack = %+v %v", downloaded, err)
	}
	data, _ := os.ReadFile(downloaded.Path)
	if string(data) != string([]byte{1, 2, 3, 4, 5}) {
		t.Fatalf("downloaded bytes = %v", data)
	}
	encryptedManifest := base64.StdEncoding.EncodeToString([]byte(`{"urls":["https://cdn/1"],"codecs":"mp4a.40.2","mimeType":"audio/mp4","encryptionType":"OLD_AES"}`))
	encClient, _ := testTidalClient(t, func(ctx context.Context, req *http.Request) (*http.Response, error) {
		if strings.Contains(req.URL.String(), "playbackinfopostpaywall") {
			return jsonHTTPResponse(req, 200, map[string]any{"manifest": encryptedManifest, "manifestMimeType": "application/vnd.tidal.bts"}), nil
		}
		return jsonHTTPResponse(req, 404, ""), nil
	})
	if _, err := encClient.DownloadTrack(ctx, "https://tidal.com/browse/track/42", dir); err == nil || !strings.Contains(err.Error(), "encrypted stream") {
		t.Fatalf("encrypted download error = %v", err)
	}
	_ = filepath.Separator
	_ = httptest.NewRequest
}
