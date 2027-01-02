package music

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"sort"
	"strings"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/ids"
)

// LetterCount mirrors LetterCount.
type LetterCount struct {
	Letter string `json:"letter"`
	Count  int    `json:"count"`
}

func buildLetterIndex(rows []map[string]any) []LetterCount {
	counts := map[string]int{}
	for _, row := range rows {
		raw := strings.ToUpper(valString(row, "letter"))
		letter := "#"
		if len(raw) == 1 && raw[0] >= 'A' && raw[0] <= 'Z' {
			letter = raw
		}
		counts[letter] += rowInt(row, "n")
	}
	out := make([]LetterCount, 0, len(counts))
	for letter, count := range counts {
		out = append(out, LetterCount{Letter: letter, Count: count})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Letter == "#" {
			return false
		}
		if out[j].Letter == "#" {
			return true
		}
		return out[i].Letter < out[j].Letter
	})
	return out
}

// LocalTrackInput mirrors LocalTrackInput.
type LocalTrackInput struct {
	Title         string
	Disc          *int
	Number        *int
	DurationMs    int64
	MusicBrainzID string
	RecordingID   string
}

// LocalAlbumInput mirrors LocalAlbumInput.
type LocalAlbumInput struct {
	ArtistName       string
	AlbumTitle       string
	AlbumArtist      string
	Year             *int
	CoverURL         string
	ArtistMbID       string
	TagArtistMbID    string
	AlbumMbID        string
	ReleaseGroupMbID string
	Tracks           []LocalTrackInput
}

// LocalTrackIdentityInput mirrors LocalTrackIdentityInput.
type LocalTrackIdentityInput struct {
	ArtistName               string
	AlbumArtist              string
	AlbumTitle               string
	Title                    string
	Disc                     int
	Number                   int
	DurationMs               int64
	Year                     *int
	CoverURL                 string
	MusicbrainzArtistID      string
	MusicbrainzAlbumArtistID string
	TagArtistMbID            string
	ReleaseGroupMbID         string
	MusicbrainzAlbumID       string
	MusicbrainzTrackID       string
	RecordingID              string
}

// TrackFileSummary mirrors TrackFileSummary.
type TrackFileSummary struct {
	FileID      string `json:"fileId"`
	Path        string `json:"path"`
	Format      string `json:"format"`
	Bitrate     int    `json:"bitrate"`
	SizeBytes   int64  `json:"sizeBytes"`
	DurationMs  int64  `json:"durationMs"`
	VariantRole string `json:"variantRole"`
}

// MusicCatalog ports MusicCatalog.
type MusicCatalog struct {
	DB     *db.Raw
	Logger *slog.Logger
}

// NewMusicCatalog creates a catalog service.
func NewMusicCatalog(raw *db.Raw, logger *slog.Logger) *MusicCatalog {
	return &MusicCatalog{DB: raw, Logger: logger}
}

func (c *MusicCatalog) aliasGroups(ctx context.Context) []ArtistAliasGroup {
	rows, err := queryMaps(ctx, c.DB, `SELECT group_key, name FROM music_artist_aliases`)
	if err != nil || len(rows) == 0 {
		return nil
	}
	order := []string{}
	names := map[string][]string{}
	for _, row := range rows {
		key := valString(row, "group_key")
		if _, ok := names[key]; !ok {
			order = append(order, key)
		}
		names[key] = append(names[key], valString(row, "name"))
	}
	out := make([]ArtistAliasGroup, 0, len(order))
	for _, key := range order {
		list := names[key]
		display := key
		if len(list) > 0 {
			display = list[0]
		}
		out = append(out, ArtistAliasGroup{Key: key, DisplayName: display, Names: list})
	}
	return out
}

// ListArtists mirrors listArtists.
func (c *MusicCatalog) ListArtists(ctx context.Context, query *string, page, limit int) (map[string]any, error) {
	if limit <= 0 {
		limit = 48
	}
	if limit > 500 {
		limit = 500
	}
	if page < 1 {
		page = 1
	}
	where := ""
	params := []any{}
	if query != nil {
		like := "%" + strings.ToLower(strings.TrimSpace(*query)) + "%"
		where = "WHERE lower(a.name) LIKE ? OR lower(a.sort_name) LIKE ?"
		params = append(params, like, like)
	}
	totalRow, err := queryMapOne(ctx, c.DB, `SELECT COUNT(*) AS n FROM music_artists a `+where, params...)
	if err != nil {
		return nil, err
	}
	letterExpr := `UPPER(SUBSTR(COALESCE(NULLIF(a.sort_name, ''), a.name), 1, 1))`
	letterRows, err := queryMaps(ctx, c.DB, `SELECT `+letterExpr+` AS letter, COUNT(*) AS n FROM music_artists a `+where+` GROUP BY `+letterExpr, params...)
	if err != nil {
		return nil, err
	}
	args := append(append([]any{}, params...), limit, (page-1)*limit)
	rows, err := queryMaps(ctx, c.DB,
		`SELECT a.*,
		   (SELECT COUNT(*) FROM music_albums al WHERE al.artist_id = a.id) AS album_count,
		   (SELECT COUNT(*) FROM music_files f WHERE f.artist_id = a.id AND f.variant_role = 'primary') AS track_count
		 FROM music_artists a `+where+`
		 ORDER BY lower(a.sort_name) ASC, lower(a.name) ASC, a.id ASC
		 LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return nil, err
	}
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		artist := mapArtist(row)
		item := structToMap(artist)
		item["albumCount"] = rowInt(row, "album_count")
		item["trackCount"] = rowInt(row, "track_count")
		items = append(items, item)
	}
	total := 0
	if totalRow != nil {
		total = rowInt(totalRow, "n")
	}
	return map[string]any{"items": items, "total": total, "letters": buildLetterIndex(letterRows)}, nil
}

func structToMap(value any) map[string]any {
	encoded, _ := json.Marshal(value)
	out := map[string]any{}
	_ = json.Unmarshal(encoded, &out)
	return out
}

// GetArtist mirrors getArtist.
func (c *MusicCatalog) GetArtist(ctx context.Context, id string) (map[string]any, error) {
	row, err := queryMapOne(ctx, c.DB, `SELECT * FROM music_artists WHERE id = ?`, id)
	if err != nil || row == nil {
		return nil, err
	}
	albums, err := queryMaps(ctx, c.DB,
		`SELECT al.*,
		   (SELECT COUNT(*) FROM music_tracks t WHERE t.album_id = al.id) AS track_count,
		   (SELECT COUNT(*) FROM music_files f WHERE f.album_id = al.id AND f.variant_role = 'primary') AS file_count
		 FROM music_albums al WHERE al.artist_id = ?
		 ORDER BY COALESCE(al.year, 9999) ASC, lower(al.title) ASC, al.id ASC`, id)
	if err != nil {
		return nil, err
	}
	artist := mapArtist(row)
	result := structToMap(artist)
	albumItems := make([]map[string]any, 0, len(albums))
	for _, albumRow := range albums {
		album := mapAlbum(albumRow)
		item := structToMap(album)
		item["trackCount"] = rowInt(albumRow, "track_count")
		item["fileCount"] = rowInt(albumRow, "file_count")
		albumItems = append(albumItems, item)
	}
	result["albums"] = albumItems
	return map[string]any{"artist": result}, nil
}

// FindArtistByMusicBrainzID mirrors findArtistByMusicBrainzId.
func (c *MusicCatalog) FindArtistByMusicBrainzID(ctx context.Context, mbid string) (*MusicArtist, error) {
	row, err := queryMapOne(ctx, c.DB, `SELECT * FROM music_artists WHERE musicbrainz_id = ?`, mbid)
	if err != nil || row == nil {
		return nil, err
	}
	artist := mapArtist(row)
	return &artist, nil
}

func (c *MusicCatalog) getArtistRow(ctx context.Context, id string) (*MusicArtist, error) {
	row, err := queryMapOne(ctx, c.DB, `SELECT * FROM music_artists WHERE id = ?`, id)
	if err != nil || row == nil {
		return nil, err
	}
	artist := mapArtist(row)
	return &artist, nil
}

type insertArtistInput struct {
	ID             string
	MusicBrainzID  string
	Name           string
	SortName       string
	Disambiguation string
	Country        string
	ArtistType     string
	Overview       string
	ImageURL       string
	Monitored      *bool
}

func (c *MusicCatalog) insertArtist(ctx context.Context, input insertArtistInput) (MusicArtist, error) {
	now := nowMs()
	sortName := input.SortName
	if sortName == "" {
		sortName = input.Name
	}
	monitored := 1
	if input.Monitored != nil && !*input.Monitored {
		monitored = 0
	}
	if _, err := c.DB.Exec(ctx,
		`INSERT INTO music_artists (id, musicbrainz_id, name, sort_name, disambiguation, country, artist_type, overview, image_url, monitored, status, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'missing', ?, ?)`,
		input.ID, input.MusicBrainzID, input.Name, sortName, input.Disambiguation, input.Country,
		input.ArtistType, input.Overview, input.ImageURL, monitored, now, now); err != nil {
		return MusicArtist{}, err
	}
	artist, err := c.getArtistRow(ctx, input.ID)
	if err != nil {
		return MusicArtist{}, err
	}
	if artist == nil {
		return MusicArtist{}, fmt.Errorf("catalog: inserted artist missing")
	}
	return *artist, nil
}

// AddArtistFromMusicBrainz mirrors addArtistFromMusicBrainz.
func (c *MusicCatalog) AddArtistFromMusicBrainz(ctx context.Context, mb MbArtist, monitored *bool) (MusicArtist, bool, error) {
	existing, err := c.FindArtistByMusicBrainzID(ctx, mb.ID)
	if err != nil {
		return MusicArtist{}, false, err
	}
	if existing != nil {
		return *existing, false, nil
	}
	sortName := mb.SortName
	if sortName == "" {
		sortName = mb.Name
	}
	artist, err := c.insertArtist(ctx, insertArtistInput{
		ID: ids.NewULID(), MusicBrainzID: mb.ID, Name: mb.Name, SortName: sortName,
		Disambiguation: mb.Disambiguation, Country: mb.Country, ArtistType: mb.Type,
		Overview: mb.Overview, ImageURL: mb.ImageURL, Monitored: monitored,
	})
	return artist, true, err
}

// ResolveArtist mirrors resolveArtist.
func (c *MusicCatalog) ResolveArtist(ctx context.Context, mb MbArtist, monitored *bool) (MusicArtist, bool, error) {
	return c.AddArtistFromMusicBrainz(ctx, mb, monitored)
}

// ListAlbums mirrors listAlbums.
func (c *MusicCatalog) ListAlbums(ctx context.Context, query *string, artistID string, page, limit int, sortMode string) (map[string]any, error) {
	if limit <= 0 {
		limit = 48
	}
	if limit > 500 {
		limit = 500
	}
	if page < 1 {
		page = 1
	}
	clauses := []string{}
	params := []any{}
	if artistID != "" {
		clauses = append(clauses, "al.artist_id = ?")
		params = append(params, artistID)
	}
	if query != nil {
		like := "%" + strings.ToLower(strings.TrimSpace(*query)) + "%"
		clauses = append(clauses, "(lower(al.title) LIKE ? OR lower(a.name) LIKE ?)")
		params = append(params, like, like)
	}
	where := ""
	if len(clauses) > 0 {
		where = "WHERE " + strings.Join(clauses, " AND ")
	}
	totalRow, err := queryMapOne(ctx, c.DB, `SELECT COUNT(*) AS n FROM music_albums al JOIN music_artists a ON a.id = al.artist_id `+where, params...)
	if err != nil {
		return nil, err
	}
	letterExpr := `UPPER(SUBSTR(al.title, 1, 1))`
	letterRows, err := queryMaps(ctx, c.DB, `SELECT `+letterExpr+` AS letter, COUNT(*) AS n FROM music_albums al JOIN music_artists a ON a.id = al.artist_id `+where+` GROUP BY `+letterExpr, params...)
	if err != nil {
		return nil, err
	}
	order := `lower(al.title) ASC, lower(a.name) ASC`
	switch sortMode {
	case "newest":
		order = `COALESCE(al.year, 0) DESC, lower(al.title) ASC`
	case "artist":
		order = `lower(a.sort_name) ASC, COALESCE(al.year, 9999) ASC, lower(al.title) ASC`
	}
	args := append(append([]any{}, params...), limit, (page-1)*limit)
	rows, err := queryMaps(ctx, c.DB,
		`SELECT al.*, a.name AS artist_name,
		   (SELECT COUNT(*) FROM music_tracks t WHERE t.album_id = al.id) AS track_count,
		   (SELECT COUNT(*) FROM music_files f WHERE f.album_id = al.id AND f.variant_role = 'primary') AS file_count
		 FROM music_albums al JOIN music_artists a ON a.id = al.artist_id
		 `+where+` ORDER BY `+order+` LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return nil, err
	}
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		album := mapAlbum(row)
		item := structToMap(album)
		item["artistName"] = valString(row, "artist_name")
		item["trackCount"] = rowInt(row, "track_count")
		item["fileCount"] = rowInt(row, "file_count")
		items = append(items, item)
	}
	total := 0
	if totalRow != nil {
		total = rowInt(totalRow, "n")
	}
	return map[string]any{"items": items, "total": total, "letters": buildLetterIndex(letterRows)}, nil
}

// GetAlbum mirrors getAlbum.
func (c *MusicCatalog) GetAlbum(ctx context.Context, id string) (map[string]any, error) {
	row, err := queryMapOne(ctx, c.DB,
		`SELECT al.*, a.name AS artist_name, a.image_url AS artist_image_url
		 FROM music_albums al JOIN music_artists a ON a.id = al.artist_id WHERE al.id = ?`, id)
	if err != nil || row == nil {
		return nil, err
	}
	trackRows, err := queryMaps(ctx, c.DB, `SELECT * FROM music_tracks WHERE album_id = ? ORDER BY disc ASC, number ASC, id ASC`, id)
	if err != nil {
		return nil, err
	}
	fileRows, err := queryMaps(ctx, c.DB, `SELECT * FROM music_files WHERE album_id = ? ORDER BY relative_path ASC`, id)
	if err != nil {
		return nil, err
	}
	filesByTrack := map[string][]TrackFileSummary{}
	for _, file := range fileRows {
		trackID := valString(file, "track_id")
		if trackID == "" {
			continue
		}
		filesByTrack[trackID] = append(filesByTrack[trackID], TrackFileSummary{
			FileID: valString(file, "id"), Path: valString(file, "relative_path"), Format: valString(file, "format"),
			Bitrate: rowInt(file, "bitrate"), SizeBytes: anyInt64(file["size_bytes"]), DurationMs: anyInt64(file["duration_ms"]),
			VariantRole: defaultString(valString(file, "variant_role"), "primary"),
		})
	}
	artistName := valString(row, "artist_name")
	tracks := make([]map[string]any, 0, len(trackRows))
	for _, trackRow := range trackRows {
		track := mapTrack(trackRow)
		files := filesByTrack[track.ID]
		sort.SliceStable(files, func(i, j int) bool {
			if files[i].VariantRole == "primary" && files[j].VariantRole != "primary" {
				return true
			}
			if files[i].VariantRole != "primary" && files[j].VariantRole == "primary" {
				return false
			}
			return files[i].FileID < files[j].FileID
		})
		var fileID any
		for _, file := range files {
			if file.VariantRole == "primary" {
				fileID = file.FileID
				break
			}
		}
		if fileID == nil && len(files) > 0 {
			fileID = files[0].FileID
		}
		item := structToMap(track)
		item["files"] = files
		item["fileId"] = fileID
		item["albumArtistName"] = artistName
		tracks = append(tracks, item)
	}
	album := mapAlbum(row)
	albumItem := structToMap(album)
	albumItem["artistName"] = artistName
	albumItem["artistImageUrl"] = valString(row, "artist_image_url")
	files := make([]map[string]any, 0, len(fileRows))
	for _, file := range fileRows {
		trackID := nullableString(file, "track_id")
		var trackVal any
		if trackID != nil {
			trackVal = *trackID
		}
		files = append(files, map[string]any{
			"id": valString(file, "id"), "trackId": trackVal, "path": valString(file, "relative_path"),
			"format": valString(file, "format"), "bitrate": rowInt(file, "bitrate"),
			"sizeBytes": anyInt64(file["size_bytes"]), "variantRole": valString(file, "variant_role"),
			"variantProfile": valString(file, "variant_profile"),
		})
	}
	return map[string]any{"album": albumItem, "tracks": tracks, "files": files}, nil
}

type insertAlbumInput struct {
	ID             string
	ArtistID       string
	MusicBrainzID  string
	TidalID        string
	Title          string
	PrimaryType    string
	SecondaryTypes string
	Year           *int
	ReleaseDate    string
	CoverURL       string
	Monitored      *bool
}

func (c *MusicCatalog) insertAlbum(ctx context.Context, input insertAlbumInput) (MusicAlbum, error) {
	now := nowMs()
	monitored := 1
	if input.Monitored != nil && !*input.Monitored {
		monitored = 0
	}
	if _, err := c.DB.Exec(ctx,
		`INSERT INTO music_albums (id, artist_id, musicbrainz_id, tidal_id, title, primary_type, secondary_types, year, release_date, cover_url, monitored, status, revision, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'missing', 1, ?, ?)`,
		input.ID, input.ArtistID, input.MusicBrainzID, input.TidalID, input.Title, input.PrimaryType,
		input.SecondaryTypes, input.Year, input.ReleaseDate, input.CoverURL, monitored, now, now); err != nil {
		return MusicAlbum{}, err
	}
	row, err := queryMapOne(ctx, c.DB, `SELECT * FROM music_albums WHERE id = ?`, input.ID)
	if err != nil || row == nil {
		return MusicAlbum{}, err
	}
	return mapAlbum(row), nil
}

// AddAlbumFromMusicBrainz mirrors addAlbumFromMusicBrainz.
func (c *MusicCatalog) AddAlbumFromMusicBrainz(ctx context.Context, artist MusicArtist, album MbAlbum, tracks []MbTrack, monitored *bool) (MusicAlbum, bool, error) {
	existing, err := queryMapOne(ctx, c.DB, `SELECT * FROM music_albums WHERE artist_id = ? AND musicbrainz_id = ?`, artist.ID, album.MusicBrainzID)
	if err != nil {
		return MusicAlbum{}, false, err
	}
	var mapped MusicAlbum
	created := false
	if existing != nil {
		mapped = mapAlbum(existing)
	} else {
		mapped, err = c.insertAlbum(ctx, insertAlbumInput{
			ID: ids.NewULID(), ArtistID: artist.ID, MusicBrainzID: album.MusicBrainzID, Title: album.Title,
			PrimaryType: album.PrimaryType, SecondaryTypes: album.SecondaryTypes, Year: album.Year,
			ReleaseDate: album.ReleaseDate, CoverURL: album.CoverURL, Monitored: monitored,
		})
		if err != nil {
			return MusicAlbum{}, false, err
		}
		created = true
	}
	if len(tracks) > 0 {
		countRow, err := queryMapOne(ctx, c.DB, `SELECT COUNT(*) AS n FROM music_tracks WHERE album_id = ?`, mapped.ID)
		if err != nil {
			return MusicAlbum{}, false, err
		}
		if countRow == nil || rowInt(countRow, "n") == 0 {
			if err := c.ReplaceTracks(ctx, mapped.ID, tracks); err != nil {
				return MusicAlbum{}, false, err
			}
		}
	}
	if mapped.CoverURL == "" && album.CoverURL != "" {
		if _, err := c.DB.Exec(ctx, `UPDATE music_albums SET cover_url = ?, updated_at = ? WHERE id = ?`, album.CoverURL, nowMs(), mapped.ID); err != nil {
			return MusicAlbum{}, false, err
		}
		mapped.CoverURL = album.CoverURL
	}
	return mapped, created, nil
}

// TidalAlbumInput mirrors the album input to addAlbumFromTidal.
type TidalAlbumInput struct {
	TidalID     string
	Title       string
	PrimaryType string
	Year        *int
	ReleaseDate string
	CoverURL    string
}

// TidalTrackInput mirrors the track input to addAlbumFromTidal.
type TidalTrackInput struct {
	TidalID    string
	Title      string
	Disc       int
	Number     int
	DurationMs int64
}

// AddAlbumFromTidal mirrors addAlbumFromTidal.
func (c *MusicCatalog) AddAlbumFromTidal(ctx context.Context, artist MusicArtist, album TidalAlbumInput, tracks []TidalTrackInput, monitored *bool) (MusicAlbum, bool, int, int, error) {
	now := nowMs()
	rows, err := queryMaps(ctx, c.DB, `SELECT * FROM music_albums WHERE artist_id = ?`, artist.ID)
	if err != nil {
		return MusicAlbum{}, false, 0, 0, err
	}
	titleKey := NormalizeMatchName(album.Title)
	localID := LocalAlbumID(artist.Name, album.Title, nil)
	var byTidal, byLocal map[string]any
	titleMatches := []map[string]any{}
	for _, row := range rows {
		if valString(row, "tidal_id") == album.TidalID && album.TidalID != "" {
			byTidal = row
		}
		if valString(row, "musicbrainz_id") == localID {
			byLocal = row
		}
		rowTitle := valString(row, "title")
		key := NormalizeMatchName(rowTitle)
		if key != "" && titleKey != "" && (key == titleKey || EditionlessTitleKey(rowTitle) == titleKey || EditionlessTitleKey(album.Title) == key) {
			titleMatches = append(titleMatches, row)
		}
	}
	existing := byTidal
	if existing == nil {
		existing = byLocal
	}
	if existing == nil && len(titleMatches) == 1 {
		existing = titleMatches[0]
	}
	if existing == nil && len(titleMatches) > 1 && album.Year != nil {
		for _, row := range titleMatches {
			if row["year"] != nil && anyInt(row["year"]) == *album.Year {
				existing = row
				break
			}
		}
	}
	var mapped MusicAlbum
	created := false
	if existing != nil {
		nextTitle := strings.TrimSpace(valString(existing, "title"))
		if nextTitle == "" {
			nextTitle = album.Title
		}
		primaryType := album.PrimaryType
		year := album.Year
		if _, err := c.DB.Exec(ctx,
			`UPDATE music_albums SET tidal_id = ?, title = ?, primary_type = COALESCE(NULLIF(primary_type, ''), ?), year = COALESCE(year, ?), release_date = COALESCE(NULLIF(release_date, ''), ?), cover_url = COALESCE(NULLIF(cover_url, ''), ?), updated_at = ? WHERE id = ?`,
			album.TidalID, nextTitle, primaryType, year, album.ReleaseDate, album.CoverURL, now, valString(existing, "id")); err != nil {
			return MusicAlbum{}, false, 0, 0, err
		}
		updated, err := queryMapOne(ctx, c.DB, `SELECT * FROM music_albums WHERE id = ?`, valString(existing, "id"))
		if err != nil || updated == nil {
			return MusicAlbum{}, false, 0, 0, err
		}
		mapped = mapAlbum(updated)
	} else {
		mapped, err = c.insertAlbum(ctx, insertAlbumInput{
			ID: ids.NewULID(), ArtistID: artist.ID, MusicBrainzID: localID, TidalID: album.TidalID,
			Title: album.Title, PrimaryType: album.PrimaryType, SecondaryTypes: "", Year: album.Year,
			ReleaseDate: album.ReleaseDate, CoverURL: album.CoverURL, Monitored: monitored,
		})
		if err != nil {
			return MusicAlbum{}, false, 0, 0, err
		}
		created = true
	}
	tracksLoaded := 0
	tracksLinked := 0
	if len(tracks) > 0 {
		existingTracks, err := queryMaps(ctx, c.DB, `SELECT * FROM music_tracks WHERE album_id = ? ORDER BY disc ASC, number ASC, id ASC`, mapped.ID)
		if err != nil {
			return MusicAlbum{}, false, 0, 0, err
		}
		tidalByTitle := map[string][]int{}
		for index, track := range tracks {
			key := NormalizeMatchName(track.Title)
			if key == "" {
				continue
			}
			tidalByTitle[key] = append(tidalByTitle[key], index)
		}
		consumed := map[int]bool{}
		existingByPosition := map[string]map[string]any{}
		for _, row := range existingTracks {
			disc := rowInt(row, "disc")
			if disc < 1 {
				disc = 1
			}
			number := rowInt(row, "number")
			if number < 1 {
				number = 1
			}
			existingByPosition[fmt.Sprintf("%d:%d", disc, number)] = row
		}
		for _, row := range existingTracks {
			key := NormalizeMatchName(valString(row, "title"))
			if key == "" {
				continue
			}
			matches := tidalByTitle[key]
			if len(matches) != 1 || consumed[matches[0]] {
				continue
			}
			index := matches[0]
			consumed[index] = true
			track := tracks[index]
			rowDisc := rowInt(row, "disc")
			if rowDisc < 1 {
				rowDisc = 1
			}
			rowNumber := rowInt(row, "number")
			if rowNumber < 1 {
				rowNumber = 1
			}
			targetDisc := track.Disc
			if targetDisc < 1 {
				targetDisc = 1
			}
			targetNumber := track.Number
			if targetNumber < 1 {
				targetNumber = 1
			}
			nextDisc, nextNumber := rowDisc, rowNumber
			if rowDisc != targetDisc || rowNumber != targetNumber {
				occupied := existingByPosition[fmt.Sprintf("%d:%d", targetDisc, targetNumber)]
				if occupied == nil || valString(occupied, "id") == valString(row, "id") {
					delete(existingByPosition, fmt.Sprintf("%d:%d", rowDisc, rowNumber))
					existingByPosition[fmt.Sprintf("%d:%d", targetDisc, targetNumber)] = row
					nextDisc, nextNumber = targetDisc, targetNumber
				}
			}
			if valString(row, "tidal_id") != track.TidalID || nextDisc != rowDisc || nextNumber != rowNumber {
				if _, err := c.DB.Exec(ctx, `UPDATE music_tracks SET tidal_id = ?, disc = ?, number = ?, updated_at = ? WHERE id = ?`, track.TidalID, nextDisc, nextNumber, now, valString(row, "id")); err != nil {
					return MusicAlbum{}, false, 0, 0, err
				}
				if valString(row, "tidal_id") == "" {
					tracksLinked++
				}
				row["tidal_id"] = track.TidalID
				row["disc"] = nextDisc
				row["number"] = nextNumber
			}
		}
		currentRows, err := queryMaps(ctx, c.DB, `SELECT disc, number FROM music_tracks WHERE album_id = ?`, mapped.ID)
		if err != nil {
			return MusicAlbum{}, false, 0, 0, err
		}
		used := map[string]bool{}
		for _, row := range currentRows {
			disc := rowInt(row, "disc")
			if disc < 1 {
				disc = 1
			}
			number := rowInt(row, "number")
			if number < 1 {
				number = 1
			}
			used[fmt.Sprintf("%d:%d", disc, number)] = true
		}
		for index, track := range tracks {
			if consumed[index] {
				continue
			}
			title := strings.TrimSpace(track.Title)
			if title == "" {
				continue
			}
			disc := track.Disc
			if disc < 1 {
				disc = 1
			}
			number := track.Number
			if number < 1 {
				number = 1
			}
			for used[fmt.Sprintf("%d:%d", disc, number)] {
				number++
			}
			used[fmt.Sprintf("%d:%d", disc, number)] = true
			trackID := ids.NewULID()
			if _, err := c.DB.Exec(ctx,
				`INSERT INTO music_tracks (id, album_id, musicbrainz_id, recording_id, tidal_id, disc, number, title, duration_ms, created_at, updated_at)
				 VALUES (?, ?, ?, '', ?, ?, ?, ?, ?, ?, ?)`,
				trackID, mapped.ID, LocalTrackID(artist.Name, mapped.Title, disc, number, title), track.TidalID, disc, number, title, track.DurationMs, now, now); err != nil {
				return MusicAlbum{}, false, 0, 0, err
			}
			tracksLoaded++
		}
	}
	return mapped, created, tracksLoaded, tracksLinked, nil
}

// ReplaceTracks mirrors replaceTracks.
func (c *MusicCatalog) ReplaceTracks(ctx context.Context, albumID string, tracks []MbTrack) error {
	return c.DB.Tx(ctx, func(tx *db.Raw) error {
		if _, err := tx.Exec(ctx, `DELETE FROM music_tracks WHERE album_id = ? AND id NOT IN (SELECT track_id FROM music_files WHERE track_id IS NOT NULL)`, albumID); err != nil {
			return err
		}
		now := nowMs()
		for _, track := range tracks {
			existing, err := queryMapOne(ctx, tx, `SELECT * FROM music_tracks WHERE album_id = ? AND disc = ? AND number = ?`, albumID, track.Disc, track.Number)
			if err != nil {
				return err
			}
			if existing != nil {
				if _, err := tx.Exec(ctx, `UPDATE music_tracks SET title = ?, duration_ms = ?, musicbrainz_id = ?, recording_id = ?, updated_at = ? WHERE id = ?`, track.Title, track.DurationMs, track.MusicBrainzID, track.RecordingID, now, valString(existing, "id")); err != nil {
					return err
				}
			} else {
				if _, err := tx.Exec(ctx,
					`INSERT INTO music_tracks (id, album_id, musicbrainz_id, recording_id, disc, number, title, duration_ms, created_at, updated_at)
					 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					ids.NewULID(), albumID, track.MusicBrainzID, track.RecordingID, track.Disc, track.Number, track.Title, track.DurationMs, now, now); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// ListTracks mirrors listTracks.
func (c *MusicCatalog) ListTracks(ctx context.Context, query *string, artistID, albumID string, registeredOnly bool, page, limit int, sortMode string) (map[string]any, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	if page < 1 {
		page = 1
	}
	clauses := []string{}
	params := []any{}
	if artistID != "" {
		clauses = append(clauses, "al.artist_id = ?")
		params = append(params, artistID)
	}
	if albumID != "" {
		clauses = append(clauses, "t.album_id = ?")
		params = append(params, albumID)
	}
	if query != nil {
		like := "%" + strings.ToLower(strings.TrimSpace(*query)) + "%"
		clauses = append(clauses, "(lower(t.title) LIKE ? OR lower(al.title) LIKE ? OR lower(a.name) LIKE ?)")
		params = append(params, like, like, like)
	}
	if registeredOnly {
		clauses = append(clauses, "EXISTS (SELECT 1 FROM music_files f WHERE f.track_id = t.id)")
	}
	where := ""
	if len(clauses) > 0 {
		where = "WHERE " + strings.Join(clauses, " AND ")
	}
	from := `FROM music_tracks t JOIN music_albums al ON al.id = t.album_id JOIN music_artists a ON a.id = al.artist_id ` + where
	totalRow, err := queryMapOne(ctx, c.DB, `SELECT COUNT(*) AS n `+from, params...)
	if err != nil {
		return nil, err
	}
	letterExpr := `UPPER(SUBSTR(t.title, 1, 1))`
	letterRows, err := queryMaps(ctx, c.DB, `SELECT `+letterExpr+` AS letter, COUNT(*) AS n `+from+` GROUP BY `+letterExpr, params...)
	if err != nil {
		return nil, err
	}
	order := `lower(a.sort_name) ASC, COALESCE(al.year, 9999) ASC, lower(al.title) ASC, t.disc ASC, t.number ASC, t.id ASC`
	switch sortMode {
	case "album":
		order = `lower(al.title) ASC, t.disc ASC, t.number ASC, t.id ASC`
	case "title":
		order = `lower(t.title) ASC, lower(a.sort_name) ASC, lower(al.title) ASC, t.disc ASC, t.number ASC, t.id ASC`
	}
	args := append(append([]any{}, params...), limit, (page-1)*limit)
	rows, err := queryMaps(ctx, c.DB,
		`SELECT t.*, al.title AS album_title, al.artist_id AS artist_id, a.name AS artist_name `+from+` ORDER BY `+order+` LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return nil, err
	}
	trackIDs := make([]string, 0, len(rows))
	for _, row := range rows {
		trackIDs = append(trackIDs, valString(row, "id"))
	}
	filesByTrack := map[string][]TrackFileSummary{}
	if len(trackIDs) > 0 {
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(trackIDs)), ",")
		fileArgs := make([]any, len(trackIDs))
		for i, id := range trackIDs {
			fileArgs[i] = id
		}
		files, err := queryMaps(ctx, c.DB, `SELECT * FROM music_files WHERE track_id IN (`+placeholders+`) ORDER BY relative_path ASC`, fileArgs...)
		if err != nil {
			return nil, err
		}
		for _, file := range files {
			trackID := valString(file, "track_id")
			filesByTrack[trackID] = append(filesByTrack[trackID], TrackFileSummary{
				FileID: valString(file, "id"), Path: valString(file, "relative_path"), Format: valString(file, "format"),
				Bitrate: rowInt(file, "bitrate"), SizeBytes: anyInt64(file["size_bytes"]), DurationMs: anyInt64(file["duration_ms"]),
				VariantRole: defaultString(valString(file, "variant_role"), "primary"),
			})
		}
	}
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		track := mapTrack(row)
		files := filesByTrack[track.ID]
		var fileID any
		for _, file := range files {
			if file.VariantRole == "primary" {
				fileID = file.FileID
				break
			}
		}
		if fileID == nil && len(files) > 0 {
			fileID = files[0].FileID
		}
		item := structToMap(track)
		item["albumTitle"] = valString(row, "album_title")
		item["artistName"] = valString(row, "artist_name")
		item["artistId"] = valString(row, "artist_id")
		item["files"] = files
		item["fileId"] = fileID
		items = append(items, item)
	}
	total := 0
	if totalRow != nil {
		total = rowInt(totalRow, "n")
	}
	return map[string]any{"items": items, "total": total, "letters": buildLetterIndex(letterRows)}, nil
}

// PlayableTracks mirrors playableTracks.
func (c *MusicCatalog) PlayableTracks(ctx context.Context) (map[string]any, error) {
	rows, err := queryMaps(ctx, c.DB,
		`SELECT f.id AS file_id, t.id AS track_id, t.title, t.rating,
		   al.id AS album_id, al.title AS album_title, a.id AS artist_id, a.name AS artist_name,
		   COALESCE(NULLIF(f.duration_ms, 0), t.duration_ms) AS duration_ms, f.format, f.bitrate
		 FROM music_files f
		 JOIN music_tracks t ON t.id = f.track_id
		 JOIN music_albums al ON al.id = f.album_id
		 JOIN music_artists a ON a.id = f.artist_id
		 WHERE f.variant_role = 'primary'
		 ORDER BY lower(a.sort_name) ASC, COALESCE(al.year, 9999) ASC, lower(al.title) ASC, t.disc ASC, t.number ASC, f.id ASC`)
	if err != nil {
		return nil, err
	}
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		rating := rowInt(row, "rating")
		if rating < 0 {
			rating = 0
		}
		if rating > 100 {
			rating = 100
		}
		items = append(items, map[string]any{
			"id": valString(row, "track_id"), "fileId": valString(row, "file_id"), "title": valString(row, "title"),
			"artistName": valString(row, "artist_name"), "artistId": valString(row, "artist_id"),
			"albumTitle": valString(row, "album_title"), "albumId": valString(row, "album_id"),
			"durationMs": anyInt64(row["duration_ms"]), "rating": rating, "format": valString(row, "format"),
			"bitrate": rowInt(row, "bitrate"),
		})
	}
	return map[string]any{"items": items, "total": len(items)}, nil
}

// SetTrackRating mirrors setTrackRating.
func (c *MusicCatalog) SetTrackRating(ctx context.Context, trackID string, rating int) (map[string]any, error) {
	normalized := int(math.Round(float64(rating)/10.0)) * 10
	if normalized < 0 {
		normalized = 0
	}
	if normalized > 100 {
		normalized = 100
	}
	row, err := queryMapOne(ctx, c.DB, `SELECT id FROM music_tracks WHERE id = ?`, trackID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, apierr.New("music_track_not_found", "Track not found", http.StatusNotFound, nil)
	}
	if _, err := c.DB.Exec(ctx, `UPDATE music_tracks SET rating = ?, updated_at = ? WHERE id = ?`, normalized, nowMs(), trackID); err != nil {
		return nil, err
	}
	return map[string]any{"trackId": trackID, "rating": normalized}, nil
}

// FindAlbum mirrors findAlbum.
func (c *MusicCatalog) FindAlbum(ctx context.Context, artistID, musicbrainzID string) (*MusicAlbum, error) {
	row, err := queryMapOne(ctx, c.DB, `SELECT * FROM music_albums WHERE artist_id = ? AND musicbrainz_id = ?`, artistID, musicbrainzID)
	if err != nil || row == nil {
		return nil, err
	}
	album := mapAlbum(row)
	return &album, nil
}

// FindOrCreateLocalArtist mirrors findOrCreateLocalArtist.
func (c *MusicCatalog) FindOrCreateLocalArtist(ctx context.Context, name, musicbrainzID, tagMusicbrainzID string, monitored *bool) (MusicArtist, error) {
	groups := c.aliasGroups(ctx)
	genuine := ""
	if IsGenuineMusicBrainzID(musicbrainzID) {
		genuine = musicbrainzID
	} else if IsGenuineMusicBrainzID(tagMusicbrainzID) {
		genuine = tagMusicbrainzID
	}
	if genuine != "" {
		existing, err := c.FindArtistByMusicBrainzID(ctx, genuine)
		if err != nil {
			return MusicArtist{}, err
		}
		if existing != nil {
			return *existing, nil
		}
	}
	localID := LocalArtistID(name, groups)
	byLocal, err := c.FindArtistByMusicBrainzID(ctx, localID)
	if err != nil {
		return MusicArtist{}, err
	}
	if byLocal != nil {
		return *byLocal, nil
	}
	key := NormalizeMatchName(name)
	if key != "" {
		rows, err := queryMaps(ctx, c.DB, `SELECT * FROM music_artists`)
		if err != nil {
			return MusicArtist{}, err
		}
		for _, row := range rows {
			artist := mapArtist(row)
			if NormalizeMatchName(artist.Name) == key || NormalizeArtistName(artist.Name, groups) == NormalizeArtistName(name, groups) {
				if !strings.HasPrefix(artist.MusicBrainzID, "local-artist:") || genuine == "" {
					return artist, nil
				}
			}
		}
	}
	storedID := genuine
	if storedID == "" {
		storedID = localID
	}
	return c.insertArtist(ctx, insertArtistInput{ID: ids.NewULID(), MusicBrainzID: storedID, Name: name, SortName: name, Monitored: monitored})
}

// FindOrCreateLocalAlbum mirrors findOrCreateLocalAlbum.
func (c *MusicCatalog) FindOrCreateLocalAlbum(ctx context.Context, input LocalAlbumInput) (MusicAlbum, error) {
	groups := c.aliasGroups(ctx)
	albumArtist := input.AlbumArtist
	if albumArtist == "" {
		albumArtist = input.ArtistName
	}
	tagArtist := input.TagArtistMbID
	if tagArtist == "" {
		tagArtist = input.ArtistMbID
	}
	artist, err := c.FindOrCreateLocalArtist(ctx, albumArtist, "", tagArtist, nil)
	if err != nil {
		return MusicAlbum{}, err
	}
	genuine := ""
	if IsGenuineMusicBrainzID(input.ReleaseGroupMbID) {
		genuine = input.ReleaseGroupMbID
	}
	if genuine != "" {
		existing, err := c.FindAlbum(ctx, artist.ID, genuine)
		if err != nil {
			return MusicAlbum{}, err
		}
		if existing != nil {
			return *existing, nil
		}
	}
	localID := LocalAlbumID(albumArtist, input.AlbumTitle, groups)
	byLocal, err := c.FindAlbum(ctx, artist.ID, localID)
	if err != nil {
		return MusicAlbum{}, err
	}
	if byLocal != nil {
		return *byLocal, nil
	}
	key := NormalizeMatchName(input.AlbumTitle)
	if key != "" {
		rows, err := queryMaps(ctx, c.DB, `SELECT * FROM music_albums WHERE artist_id = ?`, artist.ID)
		if err != nil {
			return MusicAlbum{}, err
		}
		for _, row := range rows {
			album := mapAlbum(row)
			if NormalizeMatchName(album.Title) == key {
				if strings.HasPrefix(album.MusicBrainzID, "local-album:") || genuine == "" {
					return album, nil
				}
			}
		}
	}
	storedID := genuine
	if storedID == "" {
		storedID = localID
	}
	return c.insertAlbum(ctx, insertAlbumInput{
		ID: ids.NewULID(), ArtistID: artist.ID, MusicBrainzID: storedID,
		Title: input.AlbumTitle, Year: input.Year, CoverURL: input.CoverURL,
	})
}

// EnsureLocalTrackFromTags mirrors ensureLocalTrackFromTags.
func (c *MusicCatalog) EnsureLocalTrackFromTags(ctx context.Context, input LocalTrackIdentityInput, allowLateNumber bool) (MusicArtist, MusicAlbum, MusicTrack, error) {
	albumArtist := strings.TrimSpace(firstNonEmpty(input.AlbumArtist, input.ArtistName))
	artistName := strings.TrimSpace(firstNonEmpty(input.ArtistName, albumArtist))
	if albumArtist == "" || strings.TrimSpace(input.AlbumTitle) == "" || strings.TrimSpace(input.Title) == "" {
		return MusicArtist{}, MusicAlbum{}, MusicTrack{}, apierr.New("music_local_identity", "Artist, album and title tags are required to create a local catalog entry.", http.StatusBadRequest, nil)
	}
	tagMbID := firstNonEmpty(input.MusicbrainzAlbumArtistID, input.MusicbrainzArtistID, input.TagArtistMbID)
	artistBefore, err := c.FindOrCreateLocalArtist(ctx, albumArtist, "", tagMbID, nil)
	if err != nil {
		return MusicArtist{}, MusicAlbum{}, MusicTrack{}, err
	}
	album, err := c.FindOrCreateLocalAlbum(ctx, LocalAlbumInput{
		ArtistName: artistName, AlbumTitle: input.AlbumTitle, AlbumArtist: albumArtist,
		Year: input.Year, CoverURL: input.CoverURL, AlbumMbID: input.MusicbrainzAlbumID,
		ReleaseGroupMbID: input.ReleaseGroupMbID,
	})
	if err != nil {
		return MusicArtist{}, MusicAlbum{}, MusicTrack{}, err
	}
	disc := input.Disc
	if disc <= 0 {
		disc = 1
	}
	number := input.Number
	if number <= 0 {
		if allowLateNumber {
			number = 0
		} else {
			number = 1
		}
	}
	now := nowMs()
	if number > 0 {
		existingByPosition, err := queryMapOne(ctx, c.DB, `SELECT * FROM music_tracks WHERE album_id = ? AND disc = ? AND number = ?`, album.ID, disc, number)
		if err != nil {
			return MusicArtist{}, MusicAlbum{}, MusicTrack{}, err
		}
		if existingByPosition != nil {
			existing := mapTrack(existingByPosition)
			if NormalizeMatchName(existing.Title) != NormalizeMatchName(input.Title) {
				return MusicArtist{}, MusicAlbum{}, MusicTrack{}, apierr.New("music_local_track", fmt.Sprintf("The catalog album already has a different track at disc %d, number %d. Nothing was renumbered or overwritten.", disc, number), http.StatusConflict, nil)
			}
			return artistBefore, album, existing, nil
		}
	}
	genuineTrack := ""
	if IsGenuineMusicBrainzID(input.MusicbrainzTrackID) {
		genuineTrack = input.MusicbrainzTrackID
	}
	if genuineTrack != "" {
		row, err := queryMapOne(ctx, c.DB, `SELECT * FROM music_tracks WHERE album_id = ? AND musicbrainz_id = ?`, album.ID, genuineTrack)
		if err != nil {
			return MusicArtist{}, MusicAlbum{}, MusicTrack{}, err
		}
		if row != nil {
			return artistBefore, album, mapTrack(row), nil
		}
	}
	localID := LocalTrackID(albumArtist, input.AlbumTitle, disc, number, input.Title)
	if number == 0 {
		localID = LocalTrackID(albumArtist, input.AlbumTitle, disc, 1, input.Title)
	}
	existingLocal, err := queryMapOne(ctx, c.DB, `SELECT * FROM music_tracks WHERE album_id = ? AND musicbrainz_id = ?`, album.ID, localID)
	if err != nil {
		return MusicArtist{}, MusicAlbum{}, MusicTrack{}, err
	}
	if existingLocal != nil {
		return artistBefore, album, mapTrack(existingLocal), nil
	}
	position := number
	if position <= 0 {
		maxRow, err := queryMapOne(ctx, c.DB, `SELECT MAX(number) AS max_number FROM music_tracks WHERE album_id = ? AND disc = ?`, album.ID, disc)
		if err != nil {
			return MusicArtist{}, MusicAlbum{}, MusicTrack{}, err
		}
		maxNumber := 0
		if maxRow != nil {
			maxNumber = rowInt(maxRow, "max_number")
		}
		position = maxNumber + 1
	}
	trackID := ids.NewULID()
	storedMBID := genuineTrack
	if storedMBID == "" {
		storedMBID = localID
	}
	recordingID := ""
	if IsGenuineMusicBrainzID(input.RecordingID) {
		recordingID = input.RecordingID
	}
	if _, err := c.DB.Exec(ctx,
		`INSERT INTO music_tracks (id, album_id, musicbrainz_id, recording_id, disc, number, title, duration_ms, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		trackID, album.ID, storedMBID, recordingID, disc, position, input.Title, input.DurationMs, now, now); err != nil {
		return MusicArtist{}, MusicAlbum{}, MusicTrack{}, err
	}
	row, err := queryMapOne(ctx, c.DB, `SELECT * FROM music_tracks WHERE id = ?`, trackID)
	if err != nil || row == nil {
		return MusicArtist{}, MusicAlbum{}, MusicTrack{}, err
	}
	return artistBefore, album, mapTrack(row), nil
}

// RecomputeStatuses mirrors recomputeStatuses.
func (c *MusicCatalog) RecomputeStatuses(ctx context.Context, albumID, artistID string) error {
	albumFiles, err := queryMapOne(ctx, c.DB, `SELECT COUNT(*) AS n FROM music_files WHERE album_id = ? AND variant_role = 'primary'`, albumID)
	if err != nil {
		return err
	}
	albumStatus := "missing"
	if albumFiles != nil && rowInt(albumFiles, "n") > 0 {
		albumStatus = "available"
	}
	if _, err := c.DB.Exec(ctx, `UPDATE music_albums SET status = ?, updated_at = ? WHERE id = ?`, albumStatus, nowMs(), albumID); err != nil {
		return err
	}
	artistFiles, err := queryMapOne(ctx, c.DB, `SELECT COUNT(*) AS n FROM music_files WHERE artist_id = ? AND variant_role = 'primary'`, artistID)
	if err != nil {
		return err
	}
	artistStatus := "missing"
	if artistFiles != nil && rowInt(artistFiles, "n") > 0 {
		artistStatus = "available"
	}
	_, err = c.DB.Exec(ctx, `UPDATE music_artists SET status = ?, updated_at = ? WHERE id = ?`, artistStatus, nowMs(), artistID)
	return err
}

// DeleteArtist mirrors deleteArtist.
func (c *MusicCatalog) DeleteArtist(ctx context.Context, id string) (map[string]any, error) {
	existing, err := queryMapOne(ctx, c.DB, `SELECT id FROM music_artists WHERE id = ?`, id)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return map[string]any{"deleted": false}, nil
	}
	err = c.DB.Tx(ctx, func(tx *db.Raw) error {
		albums, err := queryMaps(ctx, tx, `SELECT id FROM music_albums WHERE artist_id = ?`, id)
		if err != nil {
			return err
		}
		for _, album := range albums {
			albumID := valString(album, "id")
			if _, err := tx.Exec(ctx, `DELETE FROM music_files WHERE album_id = ?`, albumID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM music_tracks WHERE album_id = ?`, albumID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM music_albums WHERE id = ?`, albumID); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM music_files WHERE artist_id = ?`, id); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `DELETE FROM music_artists WHERE id = ?`, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"deleted": true}, nil
}

// DeleteAlbum mirrors deleteAlbum.
func (c *MusicCatalog) DeleteAlbum(ctx context.Context, id string) (map[string]any, error) {
	existing, err := queryMapOne(ctx, c.DB, `SELECT id, artist_id FROM music_albums WHERE id = ?`, id)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return map[string]any{"deleted": false, "artistId": nil}, nil
	}
	artistID := valString(existing, "artist_id")
	err = c.DB.Tx(ctx, func(tx *db.Raw) error {
		if _, err := tx.Exec(ctx, `DELETE FROM music_files WHERE album_id = ?`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM music_tracks WHERE album_id = ?`, id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM music_albums WHERE id = ?`, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	_ = c.RecomputeStatuses(ctx, id, artistID)
	files, err := queryMapOne(ctx, c.DB, `SELECT COUNT(*) AS n FROM music_files WHERE artist_id = ?`, artistID)
	if err != nil {
		return nil, err
	}
	status := "missing"
	if files != nil && rowInt(files, "n") > 0 {
		status = "available"
	}
	if _, err := c.DB.Exec(ctx, `UPDATE music_artists SET status = ?, updated_at = ? WHERE id = ?`, status, nowMs(), artistID); err != nil {
		return nil, err
	}
	return map[string]any{"deleted": true, "artistId": artistID}, nil
}
