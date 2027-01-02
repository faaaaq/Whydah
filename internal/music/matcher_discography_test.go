package music

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/testutil"
)

func testMusicDB(t *testing.T) *db.Raw {
	t.Helper()
	return testutil.MigratedSQLite(t)
}

func mbArtistTest(id, name string) MbArtist {
	return MbArtist{ID: id, Name: name, SortName: name, Country: "US", Type: "Person"}
}

func mbAlbumTest(id, title string, year int, primaryType string) MbAlbum {
	return MbAlbum{
		MusicBrainzID: id, Title: title, PrimaryType: primaryType, SecondaryTypes: "",
		Year: intPtr(year), ReleaseDate: itoa(year) + "-01-01", CoverURL: "https://coverartarchive.org/release-group/" + id + "/front-500",
	}
}

func rawMbArtist(artist MbArtist) map[string]any {
	return map[string]any{
		"id": artist.ID, "name": artist.Name, "sort-name": artist.SortName,
		"disambiguation": artist.Disambiguation, "country": artist.Country, "type": artist.Type,
	}
}

func rawMbAlbum(album MbAlbum, artistID, artistName string) map[string]any {
	raw := map[string]any{
		"id": album.MusicBrainzID, "title": album.Title, "primary-type": album.PrimaryType,
		"secondary-types": []string{}, "first-release-date": album.ReleaseDate,
	}
	if artistID != "" || artistName != "" {
		raw["artist-credit"] = []any{map[string]any{"artist": map[string]any{"id": artistID, "name": artistName}}}
	}
	return raw
}

func fakeBrainz(t *testing.T, raw *db.Raw, artists []MbArtist, releases []MbAlbum) *MusicBrainzClient {
	t.Helper()
	client := NewMusicBrainzClient(raw, nil)
	client.SetFetchImpl(func(ctx context.Context, req *http.Request) (*http.Response, error) {
		path := strings.TrimPrefix(req.URL.Path, "/ws/2")
		query := req.URL.Query()
		switch {
		case path == "/artist":
			items := []any{}
			for _, artist := range artists {
				items = append(items, rawMbArtist(artist))
			}
			return jsonHTTPResponse(req, 200, map[string]any{"artists": items, "count": len(items)}), nil
		case strings.HasPrefix(path, "/artist/"):
			id, _ := url.PathUnescape(strings.TrimPrefix(path, "/artist/"))
			for _, artist := range artists {
				if artist.ID == id {
					return jsonHTTPResponse(req, 200, rawMbArtist(artist)), nil
				}
			}
			return jsonHTTPResponse(req, 404, map[string]any{}), nil
		case path == "/release-group":
			if query.Get("artist") != "" {
				items := []any{}
				for _, release := range releases {
					artistID, artistName := "", ""
					if len(artists) > 0 {
						artistID, artistName = artists[0].ID, artists[0].Name
					}
					items = append(items, rawMbAlbum(release, artistID, artistName))
				}
				return jsonHTTPResponse(req, 200, map[string]any{"release-groups": items, "release-group-count": len(items)}), nil
			}
			items := []any{}
			for _, release := range releases {
				items = append(items, rawMbAlbum(release, "", ""))
			}
			return jsonHTTPResponse(req, 200, map[string]any{"release-groups": items}), nil
		case strings.HasPrefix(path, "/release-group/"):
			id, _ := url.PathUnescape(strings.TrimPrefix(path, "/release-group/"))
			for _, release := range releases {
				if release.MusicBrainzID == id {
					artistID, artistName := "", ""
					if len(artists) > 0 {
						artistID, artistName = artists[0].ID, artists[0].Name
					}
					return jsonHTTPResponse(req, 200, rawMbAlbum(release, artistID, artistName)), nil
				}
			}
			return jsonHTTPResponse(req, 404, map[string]any{}), nil
		default:
			return jsonHTTPResponse(req, 404, map[string]any{}), nil
		}
	})
	return client
}

const (
	testMbArtistID = "11111111-1111-1111-1111-111111111111"
	testMbAlbumID  = "22222222-2222-2222-2222-222222222222"
	testMbExtraID  = "33333333-3333-3333-3333-333333333333"
)

type fakeTidalAccess struct {
	albums    []TidalAlbumSummary
	artists   []TidalArtistSummary
	connected bool
	message   string
}

func (f fakeTidalAccess) Status(ctx context.Context) (bool, string, error) {
	message := f.message
	if message == "" {
		if f.connected {
			message = "TIDAL connected."
		} else {
			message = "TIDAL is not connected."
		}
	}
	return f.connected, message, nil
}
func (f fakeTidalAccess) SearchArtists(ctx context.Context, name string, limit int) ([]TidalArtistSummary, error) {
	if f.artists != nil {
		return f.artists, nil
	}
	return []TidalArtistSummary{{ID: "123", Name: "Test Artist"}}, nil
}
func (f fakeTidalAccess) ArtistAlbums(ctx context.Context, artistID string) ([]TidalAlbumSummary, error) {
	return f.albums, nil
}
func (f fakeTidalAccess) Album(ctx context.Context, albumID string) (TidalAlbumDetail, error) {
	summary := tidalAlbumTest("1", "Album", 2020, "ALBUM")
	for _, album := range f.albums {
		if album.TidalID == albumID {
			summary = album
		}
	}
	return TidalAlbumDetail{Album: summary, Tracks: []TidalTrackSummary{{TidalID: "1", Title: "Track One", Disc: 1, Number: 1, DurationMs: 1000}}}, nil
}

func tidalAlbumTest(tidalID, title string, year int, primaryType string) TidalAlbumSummary {
	count := 2
	return TidalAlbumSummary{
		TidalID: tidalID, Title: title, ReleaseDate: itoa(year) + "-01-01", Year: intPtr(year),
		PrimaryType: primaryType, TrackCount: &count, CoverURL: "https://resources.tidal.com/images/" + tidalID + "/640x640.jpg",
		ArtistName: "Test Artist",
	}
}

func TestMatchLocalArtistResolution(t *testing.T) {
	ctx := context.Background()
	raw := testMusicDB(t)
	catalog := NewMusicCatalog(raw, nil)
	local, err := catalog.FindOrCreateLocalArtist(ctx, "Test Artist", "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	album, err := catalog.FindOrCreateLocalAlbum(ctx, LocalAlbumInput{ArtistName: "Test Artist", AlbumTitle: "Album One", AlbumArtist: "Test Artist", Year: intPtr(2020)})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(local.MusicBrainzID, "local-artist:") || !strings.HasPrefix(album.MusicBrainzID, "local-album:") {
		t.Fatalf("local ids = %q %q", local.MusicBrainzID, album.MusicBrainzID)
	}
	brainz := fakeBrainz(t, raw, []MbArtist{mbArtistTest(testMbArtistID, "Test Artist")}, []MbAlbum{mbAlbumTest(testMbAlbumID, "Album One", 2020, "Album")})
	matcher := NewMusicMatcher(raw, catalog, brainz, nil)
	result, err := matcher.MatchLocalArtist(ctx, local.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Matched || result.AlbumsLinked != 1 || result.MusicBrainzID != testMbArtistID {
		t.Fatalf("match result = %+v", result)
	}
	artistRow, _ := queryMapOne(ctx, raw, `SELECT musicbrainz_id FROM music_artists WHERE id = ?`, local.ID)
	if valString(artistRow, "musicbrainz_id") != testMbArtistID {
		t.Fatalf("artist row = %v", artistRow)
	}
	albumRow, _ := queryMapOne(ctx, raw, `SELECT musicbrainz_id, title FROM music_albums WHERE id = ?`, album.ID)
	if valString(albumRow, "musicbrainz_id") != testMbAlbumID || valString(albumRow, "title") != "Album One" {
		t.Fatalf("album row = %v", albumRow)
	}
	unknown, _ := catalog.FindOrCreateLocalArtist(ctx, "Unknown Local Artist", "", "", nil)
	noMatchBrainz := fakeBrainz(t, raw, nil, nil)
	noMatch, err := NewMusicMatcher(raw, catalog, noMatchBrainz, nil).MatchLocalArtist(ctx, unknown.ID)
	if err != nil {
		t.Fatal(err)
	}
	if noMatch.Matched || !strings.Contains(noMatch.Message, "no artist named") {
		t.Fatalf("no match = %+v", noMatch)
	}
	row, _ := queryMapOne(ctx, raw, `SELECT musicbrainz_id FROM music_artists WHERE id = ?`, unknown.ID)
	if !strings.HasPrefix(valString(row, "musicbrainz_id"), "local-artist:") {
		t.Fatalf("unknown artist id changed: %v", row)
	}
}

func TestDiscographyMergesAndCatalogState(t *testing.T) {
	ctx := context.Background()
	raw := testMusicDB(t)
	catalog := NewMusicCatalog(raw, nil)
	local, _ := catalog.FindOrCreateLocalArtist(ctx, "Test Artist", "", "", nil)
	album, _ := catalog.FindOrCreateLocalAlbum(ctx, LocalAlbumInput{ArtistName: "Test Artist", AlbumTitle: "Album One", AlbumArtist: "Test Artist", Year: intPtr(2020)})
	brainz := fakeBrainz(t, raw, []MbArtist{mbArtistTest(testMbArtistID, "Test Artist")}, []MbAlbum{mbAlbumTest(testMbAlbumID, "Album One", 2020, "Album")})
	service := &DiscographyService{
		DB: raw, Catalog: catalog, Brainz: brainz,
		Tidal: fakeTidalAccess{connected: true, albums: []TidalAlbumSummary{
			tidalAlbumTest("900", "Album One", 2020, "ALBUM"),
			tidalAlbumTest("901", "New Single", 2022, "SINGLE"),
			tidalAlbumTest("902", "New Single", 2022, "SINGLE"),
		}},
	}
	result, err := service.List(ctx, local.ID)
	if err != nil {
		t.Fatal(err)
	}
	mbSource := result.Sources["musicbrainz"].(map[string]any)
	if mbSource["ok"] != false || !strings.Contains(mbSource["message"].(string), "Local tag-derived identity") {
		t.Fatalf("mb source = %v", mbSource)
	}
	tidalSource := result.Sources["tidal"].(map[string]any)
	if tidalSource["connected"] != true || tidalSource["attempted"] != true || tidalSource["ok"] != true || tidalSource["artistId"] != "123" {
		t.Fatalf("tidal source = %v", tidalSource)
	}
	if len(result.Albums) != 2 || result.Albums[0].Title != "New Single" || result.Albums[1].Title != "Album One" {
		t.Fatalf("albums = %+v", result.Albums)
	}
	single := result.Albums[0]
	if single.Source != "tidal" || single.TidalID != "901" || single.InCatalog {
		t.Fatalf("single = %+v", single)
	}
	existing := result.Albums[1]
	if existing.Source != "tidal" || existing.TidalID != "900" || !existing.InCatalog ||
		existing.CatalogAlbumID == nil || *existing.CatalogAlbumID != album.ID ||
		existing.CatalogTrackCount == nil || *existing.CatalogTrackCount != 0 ||
		existing.CatalogFileCount == nil || *existing.CatalogFileCount != 0 ||
		existing.CatalogMissingCount == nil || *existing.CatalogMissingCount != 2 {
		t.Fatalf("existing = %+v", existing)
	}
	// Missing track counts from the discography track count for partially imported albums.
	partialArtist, partialAlbum, partialTrack, err := catalog.EnsureLocalTrackFromTags(ctx, LocalTrackIdentityInput{
		ArtistName: "Test Artist", AlbumArtist: "Test Artist", AlbumTitle: "Next Time, Believe Me",
		Title: "Was It Something?", Disc: 1, Number: 1, DurationMs: 1000, Year: intPtr(2026),
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(ctx,
		`INSERT INTO music_files (id, artist_id, album_id, track_id, root, relative_path, size_bytes, sha256, format, imported_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"file-1", partialArtist.ID, partialAlbum.ID, partialTrack.ID, "/music", "Test Artist/Next Time, Believe Me/01.flac", 10, "sha", "flac", nowMs()); err != nil {
		t.Fatal(err)
	}
	partial := &DiscographyService{
		DB: raw, Catalog: catalog, Brainz: brainz,
		Tidal: fakeTidalAccess{connected: true, albums: []TidalAlbumSummary{{
			TidalID: "574729535", Title: "Next Time, Believe Me", ReleaseDate: "2026-01-01", Year: intPtr(2026),
			PrimaryType: "ALBUM", TrackCount: intPtr(17), ArtistName: "Test Artist",
		}}},
	}
	partialResult, err := partial.List(ctx, partialArtist.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	item := partialResult.Albums[0]
	if !item.InCatalog || item.CatalogAlbumID == nil || *item.CatalogAlbumID != partialAlbum.ID ||
		item.TrackCount == nil || *item.TrackCount != 17 || item.CatalogTrackCount == nil || *item.CatalogTrackCount != 1 ||
		item.CatalogFileCount == nil || *item.CatalogFileCount != 1 || item.CatalogMissingCount == nil || *item.CatalogMissingCount != 16 {
		t.Fatalf("partial item = %+v", item)
	}
	// Merge MB release groups and Tidal-only releases.
	mbArtist, _, _ := catalog.AddArtistFromMusicBrainz(ctx, mbArtistTest(testMbArtistID, "Test Artist"), nil)
	mergeBrainz := fakeBrainz(t, raw, []MbArtist{mbArtistTest(testMbArtistID, "Test Artist")}, []MbAlbum{
		mbAlbumTest(testMbAlbumID, "Album One", 2020, "Album"), mbAlbumTest(testMbExtraID, "MB Exclusive", 2021, "Album"),
	})
	merge := &DiscographyService{
		DB: raw, Catalog: catalog, Brainz: mergeBrainz,
		Tidal: fakeTidalAccess{connected: true, albums: []TidalAlbumSummary{
			tidalAlbumTest("900", "Album One", 2020, "ALBUM"), tidalAlbumTest("901", "Tidal Exclusive", 2022, "ALBUM"),
		}},
	}
	merged, err := merge.List(ctx, mbArtist.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(merged.Albums) != 3 {
		t.Fatalf("merged albums = %+v", merged.Albums)
	}
	byTitle := map[string]DiscographyAlbum{}
	for _, entry := range merged.Albums {
		byTitle[entry.Title] = entry
	}
	if byTitle["Album One"].Source != "musicbrainz" || byTitle["Album One"].MusicBrainzID != testMbAlbumID || byTitle["Album One"].TidalID != "900" || byTitle["Album One"].TrackCount == nil || *byTitle["Album One"].TrackCount != 2 {
		t.Fatalf("merged Album One = %+v", byTitle["Album One"])
	}
	if byTitle["MB Exclusive"].Source != "musicbrainz" || byTitle["Tidal Exclusive"].Source != "tidal" || byTitle["Tidal Exclusive"].TidalID != "901" {
		t.Fatalf("merged entries = %+v", byTitle)
	}
	// MusicBrainz albums when TIDAL disconnected.
	_, _ = raw.Exec(ctx, `DELETE FROM musicbrainz_cache`)
	discBrainz := fakeBrainz(t, raw, []MbArtist{mbArtistTest(testMbArtistID, "Test Artist")}, []MbAlbum{mbAlbumTest(testMbAlbumID, "Album One", 2020, "Album")})
	disconnected := &DiscographyService{
		DB: raw, Catalog: catalog, Brainz: discBrainz,
		Tidal: fakeTidalAccess{connected: false, albums: []TidalAlbumSummary{tidalAlbumTest("900", "Album One", 2020, "ALBUM")}},
	}
	discResult, err := disconnected.List(ctx, mbArtist.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	tSource := discResult.Sources["tidal"].(map[string]any)
	if tSource["connected"] != false || tSource["attempted"] != false || tSource["ok"] != false || !strings.Contains(tSource["message"].(string), "not connected") {
		t.Fatalf("disconnected tidal source = %v", tSource)
	}
	if len(discResult.Albums) != 1 || discResult.Albums[0].Source != "musicbrainz" {
		t.Fatalf("disconnected albums = %+v", discResult.Albums)
	}
}

func TestCatalogTidalAlbums(t *testing.T) {
	ctx := context.Background()
	t.Run("creates and reuses album", func(t *testing.T) {
		raw := testMusicDB(t)
		catalog := NewMusicCatalog(raw, nil)
		artist, err := catalog.FindOrCreateLocalArtist(ctx, "Test Artist", "", "", nil)
		if err != nil {
			t.Fatal(err)
		}
		album := TidalAlbumInput{TidalID: "900", Title: "Tidal Album", PrimaryType: "ALBUM", Year: intPtr(2022), ReleaseDate: "2022-03-01", CoverURL: "https://resources.tidal.com/images/900/640x640.jpg"}
		tracks := []TidalTrackInput{
			{TidalID: "1", Title: "Track One", Disc: 1, Number: 1, DurationMs: 1000},
			{TidalID: "2", Title: "Track Two", Disc: 1, Number: 2, DurationMs: 2000},
		}
		created, isCreated, loaded, linked, err := catalog.AddAlbumFromTidal(ctx, artist, album, tracks, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !isCreated || loaded != 2 || linked != 0 || created.TidalID != "900" {
			t.Fatalf("created = %+v created=%v loaded=%d linked=%d", created, isCreated, loaded, linked)
		}
		saved, _ := queryMaps(ctx, raw, `SELECT tidal_id, title FROM music_tracks WHERE album_id = ? ORDER BY number`, created.ID)
		if len(saved) != 2 || valString(saved[0], "tidal_id") != "1" || valString(saved[0], "title") != "Track One" || valString(saved[1], "tidal_id") != "2" {
			t.Fatalf("saved tracks = %v", saved)
		}
		again, isCreated, loaded2, _, err := catalog.AddAlbumFromTidal(ctx, artist, album, tracks, nil)
		if err != nil {
			t.Fatal(err)
		}
		if isCreated || again.ID != created.ID || loaded2 != 0 {
			t.Fatalf("again = %+v created=%v loaded=%d", again, isCreated, loaded2)
		}
		count, _ := queryMapOne(ctx, raw, `SELECT COUNT(*) AS n FROM music_tracks WHERE album_id = ?`, created.ID)
		if rowInt(count, "n") != 2 {
			t.Fatalf("track count = %d", rowInt(count, "n"))
		}
	})
	t.Run("links existing tag-derived tracks", func(t *testing.T) {
		raw := testMusicDB(t)
		catalog := NewMusicCatalog(raw, nil)
		resultArtist, resultAlbum, resultTrack, err := catalog.EnsureLocalTrackFromTags(ctx, LocalTrackIdentityInput{
			ArtistName: "Test Artist", AlbumArtist: "Test Artist", AlbumTitle: "Tidal Album", Title: "Track One", Disc: 1, Number: 1, DurationMs: 1000, Year: intPtr(2022),
		}, false)
		if err != nil {
			t.Fatal(err)
		}
		added, isCreated, loaded, linked, err := catalog.AddAlbumFromTidal(ctx, resultArtist, TidalAlbumInput{TidalID: "900", Title: "Tidal Album", PrimaryType: "ALBUM", Year: intPtr(2022), ReleaseDate: "2022-03-01"}, []TidalTrackInput{
			{TidalID: "1", Title: "Track One", Disc: 1, Number: 1, DurationMs: 1000},
			{TidalID: "2", Title: "Track Two", Disc: 1, Number: 2, DurationMs: 2000},
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if isCreated || added.ID != resultAlbum.ID || added.TidalID != "900" || linked != 1 || loaded != 1 {
			t.Fatalf("added = %+v created=%v loaded=%d linked=%d", added, isCreated, loaded, linked)
		}
		savedRows, _ := queryMaps(ctx, raw, `SELECT id, tidal_id, title FROM music_tracks WHERE album_id = ? ORDER BY number`, resultAlbum.ID)
		if len(savedRows) != 2 || valString(savedRows[0], "id") != resultTrack.ID || valString(savedRows[0], "tidal_id") != "1" || valString(savedRows[1], "tidal_id") != "2" {
			t.Fatalf("savedRows = %v", savedRows)
		}
	})
	t.Run("moves file-backed track to TIDAL number", func(t *testing.T) {
		raw := testMusicDB(t)
		catalog := NewMusicCatalog(raw, nil)
		movedArtist, movedAlbum, movedTrack, err := catalog.EnsureLocalTrackFromTags(ctx, LocalTrackIdentityInput{
			ArtistName: "Test Artist", AlbumArtist: "Test Artist", AlbumTitle: "Next Time, Believe Me", Title: "Was It Something?", Disc: 1, Number: 1, DurationMs: 1000, Year: intPtr(2026),
		}, false)
		if err != nil {
			t.Fatal(err)
		}
		moved, isCreated, loaded, linked, err := catalog.AddAlbumFromTidal(ctx, movedArtist, TidalAlbumInput{TidalID: "900", Title: "Next Time, Believe Me", PrimaryType: "ALBUM", Year: intPtr(2026), ReleaseDate: "2026-01-01"}, []TidalTrackInput{
			{TidalID: "10", Title: "Should've Been Worse", Disc: 1, Number: 1, DurationMs: 1000},
			{TidalID: "20", Title: "QUE TE DUELA", Disc: 1, Number: 2, DurationMs: 1000},
			{TidalID: "30", Title: "Was It Something?", Disc: 1, Number: 3, DurationMs: 1000},
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if isCreated || moved.ID != movedAlbum.ID || loaded != 2 || linked != 1 {
			t.Fatalf("moved = %+v created=%v loaded=%d linked=%d", moved, isCreated, loaded, linked)
		}
		movedRows, _ := queryMaps(ctx, raw, `SELECT id, tidal_id, title, number FROM music_tracks WHERE album_id = ? ORDER BY number`, movedAlbum.ID)
		if len(movedRows) != 3 {
			t.Fatalf("moved rows = %v", movedRows)
		}
		if rowInt(movedRows[0], "number") != 1 || valString(movedRows[0], "title") != "Should've Been Worse" || valString(movedRows[0], "tidal_id") != "10" ||
			rowInt(movedRows[1], "number") != 2 || valString(movedRows[1], "title") != "QUE TE DUELA" ||
			rowInt(movedRows[2], "number") != 3 || valString(movedRows[2], "title") != "Was It Something?" || valString(movedRows[2], "id") != movedTrack.ID {
			t.Fatalf("moved rows = %v", movedRows)
		}
	})
	var _ = json.Marshal
}
