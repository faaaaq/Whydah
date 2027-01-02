package music

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/db"
)

// ArtistTopTrack mirrors ArtistTopTrack.
type ArtistTopTrack struct {
	Position    int     `json:"position"`
	Title       string  `json:"title"`
	Artist      string  `json:"artist"`
	Album       string  `json:"album"`
	AlbumArtist string  `json:"albumArtist"`
	DurationMs  int64   `json:"durationMs"`
	CoverURL    string  `json:"coverUrl"`
	SearchQuery string  `json:"searchQuery"`
	InLibrary   bool    `json:"inLibrary"`
	FileID      *string `json:"fileId"`
	TrackID     *string `json:"trackId"`
	AlbumID     *string `json:"albumId"`
	Provider    string  `json:"provider"`
}

// ArtistTopTracksResult mirrors ArtistTopTracksResult.
type ArtistTopTracksResult struct {
	ArtistID   string           `json:"artistId"`
	ArtistName string           `json:"artistName"`
	Provider   string           `json:"provider"`
	Tracks     []ArtistTopTrack `json:"tracks"`
	Message    string           `json:"message"`
}

// ArtistSongTrack mirrors ArtistSongTrack.
type ArtistSongTrack struct {
	Position    int     `json:"position"`
	Title       string  `json:"title"`
	Artist      string  `json:"artist"`
	Album       string  `json:"album"`
	AlbumArtist string  `json:"albumArtist"`
	DurationMs  int64   `json:"durationMs"`
	CoverURL    string  `json:"coverUrl"`
	SourceURL   string  `json:"sourceUrl"`
	SearchQuery string  `json:"searchQuery"`
	Provider    string  `json:"provider"`
	InLibrary   bool    `json:"inLibrary"`
	FileID      *string `json:"fileId"`
	TrackID     *string `json:"trackId"`
	AlbumID     *string `json:"albumId"`
}

// ArtistSongSearchResult mirrors ArtistSongSearchResult.
type ArtistSongSearchResult struct {
	ArtistID   string            `json:"artistId"`
	ArtistName string            `json:"artistName"`
	Provider   string            `json:"provider"`
	Tracks     []ArtistSongTrack `json:"tracks"`
	Message    string            `json:"message"`
}

type artistSongProviderResult struct {
	Provider string            `json:"provider"`
	Tracks   []ArtistSongTrack `json:"tracks"`
	Message  string            `json:"message"`
}

type artistTopTracksProviderResult struct {
	Provider string           `json:"provider"`
	Tracks   []ArtistTopTrack `json:"tracks"`
	Message  string           `json:"message"`
}

func topTitleKey(title string) string { return NormalizeMatchName(StripFeaturedCredit(title)) }

func topSameArtist(candidate, target string) bool {
	targetKey := NormalizeArtistName(target, nil)
	candidateKey := NormalizeArtistName(candidate, nil)
	if targetKey == "" || candidateKey == "" {
		return false
	}
	if targetKey == candidateKey {
		return true
	}
	if targetKey == "various artists" || candidateKey == "various artists" {
		return false
	}
	return TrimArticle(targetKey) == TrimArticle(candidateKey)
}

var artistCreditSplit = regexp.MustCompile(`(?i)\s*(?:,|&|/|\bfeat\.?\b|\bft\.?\b|\bfeaturing\b)\s*`)

func artistCreditsMatch(credit, target string) bool {
	if topSameArtist(credit, target) {
		return true
	}
	for _, part := range artistCreditSplit.Split(credit, -1) {
		part = strings.TrimSpace(part)
		if part != "" && topSameArtist(part, target) {
			return true
		}
	}
	return false
}

func songQueryTokens(query string) []string {
	tokens := []string{}
	for _, token := range strings.Fields(NormalizeMatchName(query)) {
		if len(token) >= 2 {
			tokens = append(tokens, token)
		}
	}
	return tokens
}

func songMatchesQuery(title, album string, tokens []string) bool {
	if len(tokens) == 0 {
		return true
	}
	haystack := NormalizeMatchName(title + " " + album)
	for _, token := range tokens {
		if !strings.Contains(haystack, token) {
			return false
		}
	}
	return true
}

type localTrackMatch struct {
	FileID  *string
	TrackID string
	AlbumID string
}

// ArtistDiscovery mirrors MusicArtistDiscovery.
type ArtistDiscovery struct {
	DB                *db.Raw
	Logger            *slog.Logger
	Fetch             func(ctx context.Context, req *http.Request) (*http.Response, error)
	SearchTidalTracks func(ctx context.Context, query string, limit int) ([]TidalTrackSearchItem, error)
}

func (d *ArtistDiscovery) fetchJSON(ctx context.Context, rawURL string, timeout time.Duration, out any) bool {
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return false
	}
	req.Header.Set("user-agent", "Whydah/1.2")
	req.Header.Set("accept", "application/json")
	var response *http.Response
	if d.Fetch != nil {
		response, err = d.Fetch(reqCtx, req)
	} else {
		client := &http.Client{Timeout: timeout}
		response, err = client.Do(req)
	}
	if err != nil {
		if d.Logger != nil {
			d.Logger.Warn("music artist discovery request failed", "err", err, "url", rawURL)
		}
		return false
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return false
	}
	if err := json.NewDecoder(response.Body).Decode(out); err != nil {
		return false
	}
	return true
}

func (d *ArtistDiscovery) localTracks(ctx context.Context, artistID string) (map[string]localTrackMatch, error) {
	rows, err := queryMaps(ctx, d.DB,
		`SELECT t.id AS track_id, t.title, t.album_id,
		   (SELECT f.id FROM music_files f WHERE f.track_id = t.id AND f.variant_role = 'primary' ORDER BY f.id LIMIT 1) AS file_id
		 FROM music_tracks t JOIN music_albums al ON al.id = t.album_id
		 WHERE al.artist_id = ?`, artistID)
	if err != nil {
		return nil, err
	}
	out := map[string]localTrackMatch{}
	for _, row := range rows {
		key := topTitleKey(valString(row, "title"))
		if key == "" {
			continue
		}
		fileID := nullableString(row, "file_id")
		existing, ok := out[key]
		if !ok || (existing.FileID == nil && fileID != nil) {
			out[key] = localTrackMatch{FileID: fileID, TrackID: valString(row, "track_id"), AlbumID: valString(row, "album_id")}
		}
	}
	return out, nil
}

func (d *ArtistDiscovery) deezerArtist(ctx context.Context, artistName string, catalogAlbumTitles map[string]bool) map[string]any {
	var search struct {
		Data []map[string]any `json:"data"`
	}
	if !d.fetchJSON(ctx, "https://api.deezer.com/search/artist?q="+url.QueryEscape(artistName)+"&limit=10", 15*time.Second, &search) {
		return nil
	}
	exact := []map[string]any{}
	for _, candidate := range search.Data {
		name := valString(candidate, "name")
		if name != "" && topSameArtist(name, artistName) {
			exact = append(exact, candidate)
		}
	}
	if len(exact) == 0 {
		return nil
	}
	if len(exact) == 1 || len(catalogAlbumTitles) == 0 {
		return exact[0]
	}
	var best map[string]any
	bestScore := 0
	limit := len(exact)
	if limit > 3 {
		limit = 3
	}
	for i := 0; i < limit; i++ {
		candidate := exact[i]
		id := anyInt64(candidate["id"])
		if id == 0 {
			continue
		}
		var albums struct {
			Data []map[string]any `json:"data"`
		}
		if !d.fetchJSON(ctx, "https://api.deezer.com/artist/"+anyToString(id)+"/albums?limit=100", 15*time.Second, &albums) {
			continue
		}
		score := 0
		for _, album := range albums.Data {
			title := valString(album, "title")
			if title != "" && catalogAlbumTitles[NormalizeMatchName(title)] {
				score++
			}
		}
		if score > bestScore {
			best = candidate
			bestScore = score
		}
	}
	if best != nil {
		return best
	}
	return exact[0]
}

func (d *ArtistDiscovery) deezerTopTracks(ctx context.Context, artistName string, catalogAlbumTitles map[string]bool, limit int) []ArtistTopTrack {
	artist := d.deezerArtist(ctx, artistName, catalogAlbumTitles)
	if artist == nil || anyInt64(artist["id"]) == 0 {
		return []ArtistTopTrack{}
	}
	artistID := anyInt64(artist["id"])
	artistCanonical := valString(artist, "name")
	if artistCanonical == "" {
		artistCanonical = artistName
	}
	topLimit := limit
	if topLimit > 100 {
		topLimit = 100
	}
	var top struct {
		Data []map[string]any `json:"data"`
	}
	if !d.fetchJSON(ctx, "https://api.deezer.com/artist/"+anyToString(artistID)+"/top?limit="+anyToString(int64(topLimit)), 15*time.Second, &top) {
		return []ArtistTopTrack{}
	}
	seen := map[string]bool{}
	tracks := []ArtistTopTrack{}
	for _, item := range top.Data {
		title := strings.TrimSpace(valString(item, "title"))
		key := topTitleKey(title)
		if title == "" || key == "" || seen[key] {
			continue
		}
		seen[key] = true
		itemArtist := objMap(item["artist"])
		itemArtistName := valString(itemArtist, "name")
		albumArtist := strings.TrimSpace(firstNonEmpty(itemArtistName, artistCanonical, artistName))
		if albumArtist == "" {
			albumArtist = artistName
		}
		if !topSameArtist(albumArtist, artistName) && !topSameArtist(itemArtistName, artistName) {
			continue
		}
		album := objMap(item["album"])
		cover := firstNonEmpty(strVal(album["cover_xl"]), strVal(album["cover_big"]), strVal(album["cover_medium"]))
		tracks = append(tracks, ArtistTopTrack{
			Position: len(tracks) + 1, Title: title, Artist: albumArtist, Album: valString(album, "title"),
			AlbumArtist: albumArtist, DurationMs: int64(roundFloat(numVal(item["duration"]) * 1000)),
			CoverURL: cover, SearchQuery: strings.TrimSpace(artistName + " " + title), Provider: "deezer",
		})
		if len(tracks) >= limit {
			break
		}
	}
	return tracks
}

func (d *ArtistDiscovery) itunesTopTracks(ctx context.Context, artistName string, limit int) []ArtistTopTrack {
	lim := limit
	if lim < 1 {
		lim = 1
	}
	if lim > 100 {
		lim = 100
	}
	var search struct {
		Results []map[string]any `json:"results"`
	}
	urlStr := "https://itunes.apple.com/search?term=" + url.QueryEscape(artistName) + "&entity=musicTrack&attribute=artistTerm&limit=" + anyToString(int64(lim)) + "&country=US"
	if !d.fetchJSON(ctx, urlStr, 15*time.Second, &search) {
		return []ArtistTopTrack{}
	}
	seen := map[string]bool{}
	tracks := []ArtistTopTrack{}
	for _, item := range search.Results {
		title := strings.TrimSpace(valString(item, "trackName"))
		itemArtist := strings.TrimSpace(valString(item, "artistName"))
		key := topTitleKey(title)
		if title == "" || key == "" || seen[key] || !topSameArtist(itemArtist, artistName) {
			continue
		}
		seen[key] = true
		artwork := artworkURL(strVal(item["artworkUrl100"]))
		tracks = append(tracks, ArtistTopTrack{
			Position: len(tracks) + 1, Title: title, Artist: itemArtist, Album: valString(item, "collectionName"),
			AlbumArtist: itemArtist, DurationMs: int64(roundFloat(numVal(item["trackTimeMillis"]))),
			CoverURL: artwork, SearchQuery: strings.TrimSpace(artistName + " " + title), Provider: "itunes",
		})
		if len(tracks) >= limit {
			break
		}
	}
	return tracks
}

func (d *ArtistDiscovery) tidalSongSearch(ctx context.Context, artistName, query string, limit int) []ArtistSongTrack {
	if d.SearchTidalTracks == nil {
		return []ArtistSongTrack{}
	}
	lim := limit
	if lim < 1 {
		lim = 1
	}
	if lim > 25 {
		lim = 25
	}
	raw, err := d.SearchTidalTracks(ctx, strings.TrimSpace(artistName+" "+query), lim)
	if err != nil {
		if d.Logger != nil {
			d.Logger.Warn("TIDAL song search failed; falling back to Deezer", "err", err)
		}
		return []ArtistSongTrack{}
	}
	tokens := songQueryTokens(query)
	seen := map[string]bool{}
	tracks := []ArtistSongTrack{}
	for _, item := range raw {
		primary := firstNonEmpty(item.PrimaryArtist, item.Artist)
		if !artistCreditsMatch(primary, artistName) {
			continue
		}
		title := strings.TrimSpace(item.Title)
		key := topTitleKey(title)
		dedupeKey := key + "|" + NormalizeMatchName(item.Album)
		if title == "" || key == "" || seen[dedupeKey] || !songMatchesQuery(title, item.Album, tokens) {
			continue
		}
		seen[dedupeKey] = true
		primary = firstNonEmpty(item.PrimaryArtist, item.Artist, artistName)
		tracks = append(tracks, ArtistSongTrack{
			Position: len(tracks) + 1, Title: title, Artist: firstNonEmpty(item.Artist, primary), Album: item.Album,
			AlbumArtist: firstNonEmpty(item.AlbumArtist, primary), DurationMs: item.DurationMs, CoverURL: item.CoverURL,
			SourceURL: "https://tidal.com/browse/track/" + item.TidalID, SearchQuery: strings.TrimSpace(artistName + " " + title),
			Provider: "tidal",
		})
		if len(tracks) >= limit {
			break
		}
	}
	return tracks
}

func (d *ArtistDiscovery) deezerSongSearch(ctx context.Context, artistName, query string, limit int) []ArtistSongTrack {
	lim := limit
	if lim < 1 {
		lim = 1
	}
	if lim > 25 {
		lim = 25
	}
	var raw struct {
		Data []map[string]any `json:"data"`
	}
	urlStr := "https://api.deezer.com/search?q=" + url.QueryEscape(strings.TrimSpace(artistName+" "+query)) + "&limit=" + anyToString(int64(lim))
	if !d.fetchJSON(ctx, urlStr, 15*time.Second, &raw) {
		return []ArtistSongTrack{}
	}
	tokens := songQueryTokens(query)
	seen := map[string]bool{}
	tracks := []ArtistSongTrack{}
	for _, item := range raw.Data {
		title := strings.TrimSpace(valString(item, "title"))
		itemArtist := strings.TrimSpace(valString(objMap(item["artist"]), "name"))
		key := topTitleKey(title)
		if title == "" || key == "" || !artistCreditsMatch(itemArtist, artistName) {
			continue
		}
		album := valString(objMap(item["album"]), "title")
		dedupeKey := key + "|" + NormalizeMatchName(album)
		if seen[dedupeKey] || !songMatchesQuery(title, album, tokens) {
			continue
		}
		seen[dedupeKey] = true
		albumObj := objMap(item["album"])
		cover := firstNonEmpty(strVal(albumObj["cover_xl"]), strVal(albumObj["cover_big"]), strVal(albumObj["cover_medium"]))
		tracks = append(tracks, ArtistSongTrack{
			Position: len(tracks) + 1, Title: title, Artist: firstNonEmpty(itemArtist, artistName),
			Album: album, AlbumArtist: firstNonEmpty(itemArtist, artistName),
			DurationMs: int64(roundFloat(numVal(item["duration"]) * 1000)), CoverURL: cover,
			SearchQuery: strings.TrimSpace(artistName + " " + title), Provider: "deezer",
		})
		if len(tracks) >= limit {
			break
		}
	}
	return tracks
}

// SearchSongs mirrors searchSongs.
func (d *ArtistDiscovery) SearchSongs(ctx context.Context, artistID, query string, limit int, force ...bool) (ArtistSongSearchResult, error) {
	row, err := queryMapOne(ctx, d.DB, `SELECT id, name FROM music_artists WHERE id = ?`, artistID)
	if err != nil {
		return ArtistSongSearchResult{}, err
	}
	if row == nil {
		return ArtistSongSearchResult{ArtistID: artistID, Provider: "none", Tracks: []ArtistSongTrack{}, Message: "Artist not found."}, nil
	}
	artistName := valString(row, "name")
	trimmed := strings.TrimSpace(query)
	if len([]rune(trimmed)) < 2 {
		return ArtistSongSearchResult{ArtistID: artistID, ArtistName: artistName, Provider: "none", Tracks: []ArtistSongTrack{}, Message: "Enter at least two characters."}, nil
	}
	capped := limit
	if capped < 1 {
		capped = 1
	}
	if capped > 50 {
		capped = 50
	}
	key := "songs:" + artistID + ":" + strings.ToLower(trimmed) + ":" + strconv.Itoa(capped)
	providerResult, err := discoveryCache(ctx, d.DB, key, len(force) > 0 && force[0], func(value artistSongProviderResult) time.Duration {
		if len(value.Tracks) > 0 {
			return musicDiscoverySearchTTL
		}
		return musicDiscoveryEmptyTTL
	}, func() (artistSongProviderResult, error) {
		provider := "none"
		tracks := []ArtistSongTrack{}
		if d.SearchTidalTracks != nil {
			tracks = d.tidalSongSearch(ctx, artistName, trimmed, capped)
			if len(tracks) > 0 {
				provider = "tidal"
			}
		}
		if len(tracks) == 0 {
			tracks = d.deezerSongSearch(ctx, artistName, trimmed, capped)
			if len(tracks) > 0 {
				provider = "deezer"
			}
		}
		if len(tracks) == 0 {
			return artistSongProviderResult{Provider: provider, Tracks: []ArtistSongTrack{}, Message: `No songs found for "` + trimmed + `".`}, nil
		}
		label := "Deezer"
		if provider == "tidal" {
			label = "TIDAL"
		}
		plural := "s"
		if len(tracks) == 1 {
			plural = ""
		}
		return artistSongProviderResult{Provider: provider, Tracks: tracks, Message: "Found " + anyToString(int64(len(tracks))) + " song" + plural + " from " + label + "."}, nil
	})
	if err != nil {
		return ArtistSongSearchResult{}, err
	}
	if len(providerResult.Tracks) == 0 {
		return ArtistSongSearchResult{
			ArtistID: artistID, ArtistName: artistName, Provider: providerResult.Provider, Tracks: []ArtistSongTrack{}, Message: providerResult.Message,
		}, nil
	}
	local, err := d.localTracks(ctx, artistID)
	if err != nil {
		return ArtistSongSearchResult{}, err
	}
	tracks := append([]ArtistSongTrack{}, providerResult.Tracks...)
	for i := range tracks {
		if match, ok := local[topTitleKey(tracks[i].Title)]; ok {
			tracks[i].InLibrary = match.FileID != nil
			tracks[i].FileID = match.FileID
			trackID := match.TrackID
			albumID := match.AlbumID
			tracks[i].TrackID = &trackID
			tracks[i].AlbumID = &albumID
		}
	}
	return ArtistSongSearchResult{
		ArtistID: artistID, ArtistName: artistName, Provider: providerResult.Provider, Tracks: tracks, Message: providerResult.Message,
	}, nil
}

// TopTracks mirrors topTracks.
func (d *ArtistDiscovery) TopTracks(ctx context.Context, artistID string, limit int, force ...bool) (ArtistTopTracksResult, error) {
	row, err := queryMapOne(ctx, d.DB, `SELECT id, name FROM music_artists WHERE id = ?`, artistID)
	if err != nil {
		return ArtistTopTracksResult{}, err
	}
	if row == nil {
		return ArtistTopTracksResult{ArtistID: artistID, Provider: "none", Tracks: []ArtistTopTrack{}, Message: "Artist not found."}, nil
	}
	artistName := valString(row, "name")
	capped := limit
	if capped < 1 {
		capped = 1
	}
	if capped > 100 {
		capped = 100
	}
	key := "top-tracks:" + artistID + ":" + artistName + ":" + strconv.Itoa(capped)
	providerResult, err := discoveryCache(ctx, d.DB, key, len(force) > 0 && force[0], func(value artistTopTracksProviderResult) time.Duration {
		if len(value.Tracks) > 0 {
			return musicDiscoveryTopTTL
		}
		return musicDiscoveryEmptyTTL
	}, func() (artistTopTracksProviderResult, error) {
		albumRows, err := queryMaps(ctx, d.DB, `SELECT title FROM music_albums WHERE artist_id = ?`, artistID)
		if err != nil {
			return artistTopTracksProviderResult{}, err
		}
		catalogAlbumTitles := map[string]bool{}
		for _, albumRow := range albumRows {
			if key := NormalizeMatchName(valString(albumRow, "title")); key != "" {
				catalogAlbumTitles[key] = true
			}
		}
		provider := "deezer"
		tracks := d.deezerTopTracks(ctx, artistName, catalogAlbumTitles, capped)
		if len(tracks) == 0 {
			provider = "itunes"
			tracks = d.itunesTopTracks(ctx, artistName, capped)
		}
		if len(tracks) == 0 {
			return artistTopTracksProviderResult{
				Provider: "none", Tracks: []ArtistTopTrack{},
				Message: "No popular-track list could be resolved from Deezer or iTunes for this artist.",
			}, nil
		}
		label := "Deezer"
		if provider == "itunes" {
			label = "iTunes"
		}
		return artistTopTracksProviderResult{
			Provider: provider, Tracks: tracks,
			Message: "Resolved " + anyToString(int64(len(tracks))) + " popular tracks from " + label + ".",
		}, nil
	})
	if err != nil {
		return ArtistTopTracksResult{}, err
	}
	if len(providerResult.Tracks) == 0 {
		return ArtistTopTracksResult{
			ArtistID: artistID, ArtistName: artistName, Provider: providerResult.Provider, Tracks: []ArtistTopTrack{}, Message: providerResult.Message,
		}, nil
	}
	local, err := d.localTracks(ctx, artistID)
	if err != nil {
		return ArtistTopTracksResult{}, err
	}
	tracks := append([]ArtistTopTrack{}, providerResult.Tracks...)
	for i := range tracks {
		if match, ok := local[topTitleKey(tracks[i].Title)]; ok {
			tracks[i].InLibrary = match.FileID != nil
			tracks[i].FileID = match.FileID
			trackID := match.TrackID
			albumID := match.AlbumID
			tracks[i].TrackID = &trackID
			tracks[i].AlbumID = &albumID
		}
	}
	return ArtistTopTracksResult{
		ArtistID: artistID, ArtistName: artistName, Provider: providerResult.Provider, Tracks: tracks, Message: providerResult.Message,
	}, nil
}
