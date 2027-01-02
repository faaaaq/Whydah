package server_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMusicMusicBrainzDiscoveryRoutes(t *testing.T) {
	const (
		mbArtistID  = "11111111-1111-1111-1111-111111111111"
		mbAlbumID   = "22222222-2222-2222-2222-222222222222"
		mbReleaseID = "33333333-3333-3333-3333-333333333333"
		mbTrackID   = "44444444-4444-4444-4444-444444444444"
		mbRecordID  = "55555555-5555-5555-5555-555555555555"
	)
	artistRaw := map[string]any{
		"id": mbArtistID, "name": "Test Artist", "sort-name": "Test Artist",
		"disambiguation": "", "country": "US", "type": "Group",
	}
	albumRaw := map[string]any{
		"id": mbAlbumID, "title": "Test Album", "primary-type": "Album",
		"secondary-types": []string{}, "first-release-date": "2024-01-01",
		"artist-credit": []any{map[string]any{"artist": artistRaw}},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		path := strings.TrimPrefix(r.URL.Path, "/ws/2")
		query := r.URL.Query()
		write := func(payload any) {
			switch value := payload.(type) {
			case string:
				_, _ = w.Write([]byte(value))
			default:
				encoded := mustJSON(payload)
				_, _ = w.Write(encoded)
			}
		}
		switch {
		case path == "/artist" && query.Get("query") != "":
			write(map[string]any{"artists": []any{artistRaw}, "count": 1})
		case path == "/artist/"+mbArtistID:
			write(artistRaw)
		case path == "/artist":
			w.WriteHeader(404)
			write("{}")
		case path == "/release-group" && query.Get("query") != "":
			write(map[string]any{"release-groups": []any{albumRaw}, "release-group-count": 1})
		case path == "/release-group":
			write(map[string]any{"release-groups": []any{albumRaw}, "release-group-count": 1})
		case path == "/release-group/"+mbAlbumID:
			write(albumRaw)
		case path == "/release":
			write(map[string]any{"releases": []any{map[string]any{
				"id": mbReleaseID, "title": "Test Album", "date": "2024-01-01", "status": "Official",
				"media": []any{map[string]any{"track-count": 1}},
			}}})
		case path == "/release/"+mbReleaseID:
			write(map[string]any{"media": []any{map[string]any{
				"position": 1, "tracks": []any{map[string]any{
					"id": mbTrackID, "title": "Song One", "position": 1, "length": 180000,
					"recording": map[string]any{"id": mbRecordID, "title": "Song One", "length": 180000},
				}},
			}}})
		default:
			w.WriteHeader(404)
			write("{}")
		}
	}))
	defer server.Close()

	h := newHarness(t)
	s := h.setupAdmin()
	configured := h.call("PUT", "/api/v1/music/musicbrainz", map[string]any{"baseUrl": server.URL}, s, nil)
	if configured.status != 200 || configured.body["usingDefault"] != false {
		t.Fatalf("configure musicbrainz = %d %s", configured.status, configured.rawBody)
	}
	artistsSearch := h.call("GET", "/api/v1/music/metadata/artists?query=Test", nil, s, nil)
	if artistsSearch.status != 200 || artistsSearch.body["total"].(float64) != 1 {
		t.Fatalf("metadata artists = %d %s", artistsSearch.status, artistsSearch.rawBody)
	}
	artistHit := artistsSearch.body["artists"].([]any)[0].(map[string]any)
	if artistHit["id"] != mbArtistID || artistHit["name"] != "Test Artist" || artistHit["sortName"] != "Test Artist" {
		t.Fatalf("metadata artist = %v", artistHit)
	}
	albumsSearch := h.call("GET", "/api/v1/music/metadata/albums?query=Test&limit=5", nil, s, nil)
	if albumsSearch.status != 200 || len(albumsSearch.body["albums"].([]any)) != 1 {
		t.Fatalf("metadata albums = %d %s", albumsSearch.status, albumsSearch.rawBody)
	}
	albumHit := albumsSearch.body["albums"].([]any)[0].(map[string]any)
	if albumHit["musicbrainzId"] != mbAlbumID || albumHit["title"] != "Test Album" || albumHit["artistName"] != "Test Artist" || albumHit["year"].(float64) != 2024 || albumHit["primaryType"] != "Album" {
		t.Fatalf("metadata album = %v", albumHit)
	}
	addedArtist := h.call("POST", "/api/v1/music/artists", map[string]any{"musicbrainzId": mbArtistID}, s, nil)
	if addedArtist.status != 201 || addedArtist.body["created"] != true {
		t.Fatalf("add artist = %d %s", addedArtist.status, addedArtist.rawBody)
	}
	artist := addedArtist.body["artist"].(map[string]any)
	artistID := artist["id"].(string)
	if artist["name"] != "Test Artist" || artist["musicbrainzId"] != mbArtistID || artist["monitored"] != true {
		t.Fatalf("added artist = %v", artist)
	}
	againArtist := h.call("POST", "/api/v1/music/artists", map[string]any{"musicbrainzId": mbArtistID}, s, nil)
	if againArtist.status != 200 || againArtist.body["created"] != false {
		t.Fatalf("readd artist = %d %s", againArtist.status, againArtist.rawBody)
	}
	addedAlbum := h.call("POST", "/api/v1/music/artists/"+artistID+"/albums", map[string]any{"musicbrainzId": mbAlbumID}, s, nil)
	if addedAlbum.status != 201 || addedAlbum.body["created"] != true {
		t.Fatalf("add album = %d %s", addedAlbum.status, addedAlbum.rawBody)
	}
	album := addedAlbum.body["album"].(map[string]any)
	albumID := album["id"].(string)
	if album["title"] != "Test Album" || album["musicbrainzId"] != mbAlbumID || album["year"].(float64) != 2024 {
		t.Fatalf("added album = %v", album)
	}
	albumDetail := h.call("GET", "/api/v1/music/albums/"+albumID, nil, s, nil)
	if albumDetail.status != 200 {
		t.Fatalf("album detail = %d %s", albumDetail.status, albumDetail.rawBody)
	}
	tracks := albumDetail.body["tracks"].([]any)
	if len(tracks) != 1 {
		t.Fatalf("album tracks = %s", albumDetail.rawBody)
	}
	track := tracks[0].(map[string]any)
	if track["title"] != "Song One" || track["recordingId"] != mbRecordID || track["durationMs"].(float64) != 180000 {
		t.Fatalf("album track = %v", track)
	}
	refreshedAlbum := h.call("POST", "/api/v1/music/albums/"+albumID+"/refresh", nil, s, nil)
	if refreshedAlbum.status != 200 || refreshedAlbum.body["updated"] != true || refreshedAlbum.body["tracksLoaded"].(float64) != 1 {
		t.Fatalf("refresh album = %d %s", refreshedAlbum.status, refreshedAlbum.rawBody)
	}
	refreshedArtist := h.call("POST", "/api/v1/music/artists/"+artistID+"/refresh", nil, s, nil)
	if refreshedArtist.status != 200 || refreshedArtist.body["updated"] != true || refreshedArtist.body["albumsUpdated"].(float64) != 1 {
		t.Fatalf("refresh artist = %d %s", refreshedArtist.status, refreshedArtist.rawBody)
	}
	discography := h.call("GET", "/api/v1/music/artists/"+artistID+"/discography", nil, s, nil)
	if discography.status != 200 || discography.body["total"].(float64) != 1 {
		t.Fatalf("discography = %d %s", discography.status, discography.rawBody)
	}
	discAlbum := discography.body["albums"].([]any)[0].(map[string]any)
	if discAlbum["source"] != "musicbrainz" || discAlbum["inCatalog"] != true || discAlbum["catalogAlbumId"] != albumID || discAlbum["catalogTrackCount"].(float64) != 1 {
		t.Fatalf("discography album = %v", discAlbum)
	}
	corrections := h.call("GET", "/api/v1/music/scans/any/corrections?query=Test", nil, s, nil)
	if corrections.status != 200 || len(corrections.body["albums"].([]any)) != 1 {
		t.Fatalf("corrections search = %d %s", corrections.status, corrections.rawBody)
	}
	// Two-step artist match job enqueue route.
	matchAll := h.call("POST", "/api/v1/music/artists/match", nil, s, nil)
	if matchAll.status != 202 || matchAll.body["request"] != "match_artists" {
		t.Fatalf("artist match enqueue = %d %s", matchAll.status, matchAll.rawBody)
	}
}

func mustJSON(value any) []byte {
	encoded, _ := json.Marshal(value)
	return encoded
}
