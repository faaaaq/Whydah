package music

import (
	"context"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/db"
)

// TidalDiscographyAccess mirrors TidalDiscographyAccess.
type TidalDiscographyAccess interface {
	Status(ctx context.Context) (connected bool, message string, err error)
	SearchArtists(ctx context.Context, name string, limit int) ([]TidalArtistSummary, error)
	ArtistAlbums(ctx context.Context, artistID string) ([]TidalAlbumSummary, error)
	Album(ctx context.Context, albumID string) (TidalAlbumDetail, error)
}

// DiscographyAlbum mirrors DiscographyAlbum.
type DiscographyAlbum struct {
	Key                 string  `json:"key"`
	Source              string  `json:"source"`
	MusicBrainzID       string  `json:"musicbrainzId"`
	TidalID             string  `json:"tidalId"`
	Title               string  `json:"title"`
	Year                *int    `json:"year"`
	ReleaseDate         string  `json:"releaseDate"`
	PrimaryType         string  `json:"primaryType"`
	SecondaryTypes      string  `json:"secondaryTypes"`
	TrackCount          *int    `json:"trackCount"`
	CoverURL            string  `json:"coverUrl"`
	ArtistName          string  `json:"artistName"`
	InCatalog           bool    `json:"inCatalog"`
	CatalogAlbumID      *string `json:"catalogAlbumId"`
	CatalogTrackCount   *int    `json:"catalogTrackCount"`
	CatalogFileCount    *int    `json:"catalogFileCount"`
	CatalogMissingCount *int    `json:"catalogMissingCount"`
}

// DiscographyResult mirrors DiscographyResult.
type DiscographyResult struct {
	Albums  []DiscographyAlbum `json:"albums"`
	Total   int                `json:"total"`
	Sources map[string]any     `json:"sources"`
}

// DiscographyService mirrors MusicDiscographyService.
type DiscographyService struct {
	DB      *db.Raw
	Catalog *MusicCatalog
	Brainz  *MusicBrainzClient
	Tidal   TidalDiscographyAccess
	Logger  *slog.Logger
}

type discographyExternal struct {
	MbAlbums    []MbAlbum          `json:"mbAlbums"`
	TidalAlbums []TidalAlbumSummary `json:"tidalAlbums"`
	MbSource    map[string]any     `json:"mbSource"`
	TidalSource map[string]any     `json:"tidalSource"`
}

func discographySourceBool(source map[string]any, field string) bool {
	value, _ := source[field].(bool)
	return value
}

func discographyTitlesMatch(left, right string) bool {
	leftKey := NormalizeMatchName(left)
	rightKey := NormalizeMatchName(right)
	if leftKey == "" || rightKey == "" {
		return false
	}
	if leftKey == rightKey {
		return true
	}
	leftEdition := EditionlessTitleKey(left)
	rightEdition := EditionlessTitleKey(right)
	return (leftEdition != "" && (leftEdition == rightKey || leftEdition == rightEdition)) || (rightEdition != "" && rightEdition == leftKey)
}

func yearsCompatible(left, right *int) bool {
	if left == nil || right == nil {
		return true
	}
	diff := *left - *right
	if diff < 0 {
		diff = -diff
	}
	return diff <= 1
}

func catalogAlbumForAlbum(item DiscographyAlbum, catalogRows []map[string]any) map[string]any {
	if item.MusicBrainzID != "" {
		for _, row := range catalogRows {
			if valString(row, "musicbrainz_id") == item.MusicBrainzID {
				return row
			}
		}
	}
	if item.TidalID != "" {
		for _, row := range catalogRows {
			if valString(row, "tidal_id") == item.TidalID {
				return row
			}
		}
	}
	matches := []map[string]any{}
	for _, row := range catalogRows {
		if discographyTitlesMatch(valString(row, "title"), item.Title) {
			matches = append(matches, row)
		}
	}
	if len(matches) == 0 {
		return nil
	}
	if len(matches) == 1 {
		return matches[0]
	}
	if item.Year != nil {
		for _, row := range matches {
			if row["year"] != nil && anyInt(row["year"]) == *item.Year {
				return row
			}
		}
	}
	return matches[0]
}

func applyDiscographyCatalogState(item *DiscographyAlbum, catalogRows []map[string]any) {
	found := catalogAlbumForAlbum(*item, catalogRows)
	item.InCatalog = found != nil
	if found == nil {
		item.CatalogAlbumID = nil
		item.CatalogTrackCount = nil
		item.CatalogFileCount = nil
		item.CatalogMissingCount = nil
		return
	}
	id := valString(found, "id")
	item.CatalogAlbumID = &id
	trackCount := rowInt(found, "track_count")
	fileCount := rowInt(found, "file_count")
	item.CatalogTrackCount = &trackCount
	item.CatalogFileCount = &fileCount
	expected := 0
	if item.TrackCount != nil && *item.TrackCount > expected {
		expected = *item.TrackCount
	}
	if trackCount > expected {
		expected = trackCount
	}
	missing := expected - fileCount
	if missing < 0 {
		missing = 0
	}
	item.CatalogMissingCount = &missing
}

func dedupeTidalAlbums(albums []TidalAlbumSummary) []TidalAlbumSummary {
	order := []string{}
	kept := map[string]TidalAlbumSummary{}
	for _, album := range albums {
		titleKey := NormalizeMatchName(album.Title)
		if titleKey == "" {
			continue
		}
		yearKey := ""
		if album.Year != nil {
			yearKey = strconv.Itoa(*album.Year)
		}
		key := titleKey + "|" + yearKey
		existing, ok := kept[key]
		if !ok {
			order = append(order, key)
			kept[key] = album
			continue
		}
		score := 0
		if album.TrackCount != nil {
			score += *album.TrackCount * 2
		}
		if album.CoverURL != "" {
			score++
		}
		existingScore := 0
		if existing.TrackCount != nil {
			existingScore += *existing.TrackCount * 2
		}
		if existing.CoverURL != "" {
			existingScore++
		}
		if score > existingScore {
			kept[key] = album
		}
	}
	out := make([]TidalAlbumSummary, 0, len(order))
	for _, key := range order {
		out = append(out, kept[key])
	}
	return out
}

func matchTidalAlbum(mb MbAlbum, tidalAlbums []TidalAlbumSummary, used map[string]bool) *TidalAlbumSummary {
	candidates := []TidalAlbumSummary{}
	for _, album := range tidalAlbums {
		if used[album.TidalID] || !discographyTitlesMatch(mb.Title, album.Title) || !yearsCompatible(mb.Year, album.Year) {
			continue
		}
		candidates = append(candidates, album)
	}
	if len(candidates) == 0 {
		return nil
	}
	if mb.Year != nil {
		for i := range candidates {
			if candidates[i].Year != nil && *candidates[i].Year == *mb.Year {
				c := candidates[i]
				return &c
			}
		}
	}
	c := candidates[0]
	return &c
}

func chooseTidalArtist(ctx context.Context, access TidalDiscographyAccess, artist MusicArtist, catalogAlbums []map[string]any) (*TidalArtistSummary, string) {
	artists, err := access.SearchArtists(ctx, artist.Name, 10)
	if err != nil {
		return nil, "TIDAL artist search failed: " + err.Error()
	}
	exact := []TidalArtistSummary{}
	for _, candidate := range artists {
		if ArtistNamesEqual(candidate.Name, artist.Name, nil) {
			exact = append(exact, candidate)
		}
	}
	if len(exact) == 0 {
		return nil, `TIDAL did not return an exact artist match for "` + artist.Name + `".`
	}
	if len(exact) == 1 {
		c := exact[0]
		return &c, ""
	}
	catalogTitles := []string{}
	for _, row := range catalogAlbums {
		if title := valString(row, "title"); title != "" {
			catalogTitles = append(catalogTitles, title)
		}
	}
	if len(catalogTitles) == 0 {
		return nil, `TIDAL returned multiple artists named "` + artist.Name + `".`
	}
	var best *TidalArtistSummary
	bestScore := 0
	tied := false
	limit := len(exact)
	if limit > 4 {
		limit = 4
	}
	for i := 0; i < limit; i++ {
		candidate := exact[i]
		albums, err := access.ArtistAlbums(ctx, candidate.ID)
		if err != nil {
			continue
		}
		score := 0
		for _, album := range albums {
			for _, title := range catalogTitles {
				if discographyTitlesMatch(album.Title, title) {
					score++
					break
				}
			}
		}
		if score > bestScore {
			c := candidate
			best = &c
			bestScore = score
			tied = false
		} else if score == bestScore && score > 0 {
			tied = true
		}
	}
	if best == nil || bestScore == 0 || tied {
		return nil, `TIDAL returned multiple artists named "` + artist.Name + `".`
	}
	return best, ""
}

// List mirrors MusicDiscographyService.list.
func (s *DiscographyService) List(ctx context.Context, artistID string, force ...bool) (DiscographyResult, error) {
	row, err := queryMapOne(ctx, s.DB, `SELECT * FROM music_artists WHERE id = ?`, artistID)
	if err != nil {
		return DiscographyResult{}, err
	}
	if row == nil {
		return DiscographyResult{}, apierr.New("music_artist_not_found", "Artist not found", http.StatusNotFound, nil)
	}
	artist := mapArtist(row)
	catalogRows, err := queryMaps(ctx, s.DB,
		`SELECT al.*,
		   (SELECT COUNT(*) FROM music_tracks t WHERE t.album_id = al.id) AS track_count,
		   (SELECT COUNT(*) FROM music_files f WHERE f.album_id = al.id AND f.variant_role = 'primary') AS file_count
		 FROM music_albums al WHERE al.artist_id = ?`, artistID)
	if err != nil {
		return DiscographyResult{}, err
	}
	tidalConnected := false
	tidalMessage := ""
	if s.Tidal != nil {
		connected, message, statusErr := s.Tidal.Status(ctx)
		if statusErr != nil {
			connected = false
			message = "TIDAL status failed: " + statusErr.Error()
		}
		tidalConnected = connected
		tidalMessage = message
	}
	tidalKey := "no-tidal"
	if tidalConnected {
		tidalKey = "tidal"
	}
	key := "discography:" + artistID + ":" + artist.MusicBrainzID + ":" + artist.Name + ":" + tidalKey
	external, err := discoveryCache(ctx, s.DB, key, len(force) > 0 && force[0], func(value discographyExternal) time.Duration {
		mbFailed := discographySourceBool(value.MbSource, "attempted") && !discographySourceBool(value.MbSource, "ok")
		tidalFailed := discographySourceBool(value.TidalSource, "attempted") && !discographySourceBool(value.TidalSource, "ok")
		if mbFailed && tidalFailed {
			return musicDiscoveryEmptyTTL
		}
		return musicDiscoveryDiscographyTTL
	}, func() (discographyExternal, error) {
		mbSource := map[string]any{"attempted": false, "ok": false, "message": ""}
		tidalSource := map[string]any{"connected": false, "attempted": false, "ok": false, "artistId": "", "artistName": "", "message": ""}
		mbAlbums := []MbAlbum{}
		if IsGenuineMusicBrainzID(artist.MusicBrainzID) {
			mbSource["attempted"] = true
			albums, err := s.Brainz.GetArtistReleaseGroups(ctx, artist.MusicBrainzID)
			if err != nil {
				message := "MusicBrainz unavailable: "
				var mbErr *MusicBrainzError
				if errorsAsMusicBrainz(err, &mbErr) {
					message += mbErr.Message
				} else {
					message += err.Error()
				}
				mbSource["message"] = message
			} else {
				mbAlbums = albums
				mbSource["ok"] = true
				word := "s"
				if len(mbAlbums) == 1 {
					word = ""
				}
				mbSource["message"] = "MusicBrainz returned " + strconv.Itoa(len(mbAlbums)) + " release group" + word + "."
			}
		} else {
			mbSource["message"] = "Local tag-derived identity — not matched to MusicBrainz."
		}
		tidalAlbums := []TidalAlbumSummary{}
		if s.Tidal == nil {
			tidalSource["message"] = "TIDAL discography requires the native TIDAL connection."
		} else {
			tidalSource["connected"] = tidalConnected
			if !tidalConnected {
				message := tidalMessage
				if message == "" {
					message = "TIDAL is not connected."
				}
				tidalSource["message"] = message
			} else {
				tidalSource["attempted"] = true
				chosen, chosenMessage := chooseTidalArtist(ctx, s.Tidal, artist, catalogRows)
				if chosen == nil {
					tidalSource["message"] = chosenMessage
				} else {
					tidalSource["artistId"] = chosen.ID
					tidalSource["artistName"] = chosen.Name
					albums, err := s.Tidal.ArtistAlbums(ctx, chosen.ID)
					if err != nil {
						tidalSource["message"] = "TIDAL discography unavailable: " + err.Error()
					} else {
						tidalAlbums = dedupeTidalAlbums(albums)
						tidalSource["ok"] = true
						word := "s"
						if len(tidalAlbums) == 1 {
							word = ""
						}
						tidalSource["message"] = "TIDAL returned " + strconv.Itoa(len(tidalAlbums)) + " album" + word + " for " + chosen.Name + "."
					}
				}
			}
		}
		return discographyExternal{MbAlbums: mbAlbums, TidalAlbums: tidalAlbums, MbSource: mbSource, TidalSource: tidalSource}, nil
	})
	if err != nil {
		return DiscographyResult{}, err
	}
	mbAlbums := external.MbAlbums
	tidalAlbums := external.TidalAlbums
	mbSource := external.MbSource
	tidalSource := external.TidalSource
	usedTidal := map[string]bool{}
	albums := []DiscographyAlbum{}
	for _, mb := range mbAlbums {
		tidal := matchTidalAlbum(mb, tidalAlbums, usedTidal)
		if tidal != nil {
			usedTidal[tidal.TidalID] = true
		}
		item := DiscographyAlbum{
			Key: "mb:" + mb.MusicBrainzID, Source: "musicbrainz", MusicBrainzID: mb.MusicBrainzID,
			Title: mb.Title, Year: mb.Year, ReleaseDate: mb.ReleaseDate, PrimaryType: mb.PrimaryType,
			SecondaryTypes: mb.SecondaryTypes, ArtistName: firstNonEmpty(mb.ArtistName, artist.Name),
		}
		if tidal != nil {
			item.TidalID = tidal.TidalID
			if item.Year == nil {
				item.Year = tidal.Year
			}
			if item.ReleaseDate == "" {
				item.ReleaseDate = tidal.ReleaseDate
			}
			if item.PrimaryType == "" {
				item.PrimaryType = tidal.PrimaryType
			}
			item.TrackCount = tidal.TrackCount
			if item.CoverURL == "" {
				item.CoverURL = tidal.CoverURL
			}
		}
		if item.CoverURL == "" {
			item.CoverURL = mb.CoverURL
		}
		applyDiscographyCatalogState(&item, catalogRows)
		albums = append(albums, item)
	}
	for _, tidal := range tidalAlbums {
		if usedTidal[tidal.TidalID] {
			continue
		}
		item := DiscographyAlbum{
			Key: "tidal:" + tidal.TidalID, Source: "tidal", TidalID: tidal.TidalID,
			Title: tidal.Title, Year: tidal.Year, ReleaseDate: tidal.ReleaseDate,
			PrimaryType: tidal.PrimaryType, SecondaryTypes: "", TrackCount: tidal.TrackCount,
			CoverURL: tidal.CoverURL, ArtistName: firstNonEmpty(tidal.ArtistName, artist.Name),
		}
		applyDiscographyCatalogState(&item, catalogRows)
		albums = append(albums, item)
	}
	sort.SliceStable(albums, func(i, j int) bool {
		aYear, bYear := 0, 0
		if albums[i].Year != nil {
			aYear = *albums[i].Year
		}
		if albums[j].Year != nil {
			bYear = *albums[j].Year
		}
		if aYear != bYear {
			return bYear < aYear
		}
		return strings.ToLower(albums[i].Title) < strings.ToLower(albums[j].Title)
	})
	return DiscographyResult{
		Albums: albums, Total: len(albums),
		Sources: map[string]any{"musicbrainz": mbSource, "tidal": tidalSource},
	}, nil
}

func errorsAsMusicBrainz(err error, target **MusicBrainzError) bool {
	if typed, ok := err.(*MusicBrainzError); ok {
		*target = typed
		return true
	}
	return false
}
