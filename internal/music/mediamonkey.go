package music

import (
	"context"
	"database/sql"
	"math"
	"net/http"
	"path/filepath"
	"sort"
	"strings"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/ids"
	_ "modernc.org/sqlite"
)

// MediaMonkeyImportOptions mirrors MediaMonkeyImportOptions.
type MediaMonkeyImportOptions struct {
	ImportRatings   *bool
	ImportPlaylists *bool
}

type mmSourceSong struct {
	ID         string
	Title      string
	Artist     string
	Album      string
	Path       string
	Rating     *float64
	DurationMs float64
}

type mmCatalogTrack struct {
	ID         string
	Title      string
	Artist     string
	Album      string
	DurationMs float64
	Rating     int
	Paths      []string
}

func quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func mmNormalizeText(value string) string {
	normalized := NormalizeMatchName(value)
	normalized = strings.TrimSpace(normalized)
	return strings.TrimPrefix(normalized, "the ")
}

func mmNormalizePath(value string) string {
	text := strings.TrimSpace(value)
	text = strings.ReplaceAll(text, "\\", "/")
	for strings.Contains(text, "//") {
		text = strings.ReplaceAll(text, "//", "/")
	}
	return strings.ToLower(text)
}

func mmPathParts(value string) []string {
	parts := []string{}
	for _, part := range strings.Split(mmNormalizePath(value), "/") {
		if part != "" {
			parts = append(parts, part)
		}
	}
	return parts
}

func mmColumnMap(rows []map[string]any) map[string]string {
	out := map[string]string{}
	for _, row := range rows {
		name := valString(row, "name")
		out[strings.ToLower(name)] = name
	}
	return out
}

func mmPickColumn(columns map[string]string, candidates []string) string {
	for _, candidate := range candidates {
		if found, ok := columns[candidate]; ok {
			return found
		}
	}
	return ""
}

func sourceAll(db *sql.DB, query string) ([]map[string]any, error) {
	rows, err := db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	for rows.Next() {
		values := make([]any, len(columns))
		ptrs := make([]any, len(columns))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		row := map[string]any{}
		for i, column := range columns {
			row[column] = values[i]
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func mmTableInfo(db *sql.DB, table string) (map[string]string, error) {
	rows, err := sourceAll(db, `PRAGMA table_info(`+quoteIdent(table)+`)`)
	if err != nil {
		return nil, err
	}
	return mmColumnMap(rows), nil
}

type mmTrackLookup struct {
	byMeta        map[string][]mmCatalogTrack
	byTitleArtist map[string][]mmCatalogTrack
	byTitle       map[string][]mmCatalogTrack
	byPath        map[string][]mmCatalogTrack
	byTail3       map[string][]mmCatalogTrack
	byTail2       map[string][]mmCatalogTrack
}

func mmPush(target map[string][]mmCatalogTrack, key string, track mmCatalogTrack) {
	if key == "" {
		return
	}
	target[key] = append(target[key], track)
}

func buildTrackLookup(tracks []mmCatalogTrack) mmTrackLookup {
	lookup := mmTrackLookup{
		byMeta: map[string][]mmCatalogTrack{}, byTitleArtist: map[string][]mmCatalogTrack{},
		byTitle: map[string][]mmCatalogTrack{}, byPath: map[string][]mmCatalogTrack{},
		byTail3: map[string][]mmCatalogTrack{}, byTail2: map[string][]mmCatalogTrack{},
	}
	for _, track := range tracks {
		title := mmNormalizeText(track.Title)
		artist := mmNormalizeText(track.Artist)
		album := mmNormalizeText(track.Album)
		mmPush(lookup.byMeta, title+"|"+artist+"|"+album, track)
		mmPush(lookup.byTitleArtist, title+"|"+artist, track)
		mmPush(lookup.byTitle, title, track)
		for _, filePath := range track.Paths {
			normalized := mmNormalizePath(filePath)
			parts := mmPathParts(filePath)
			mmPush(lookup.byPath, normalized, track)
			if len(parts) >= 3 {
				mmPush(lookup.byTail3, strings.Join(parts[len(parts)-3:], "/"), track)
			}
			if len(parts) >= 2 {
				mmPush(lookup.byTail2, strings.Join(parts[len(parts)-2:], "/"), track)
			}
		}
	}
	return lookup
}

func mmChooseCandidate(candidates []mmCatalogTrack, song mmSourceSong) *mmCatalogTrack {
	if len(candidates) == 0 {
		return nil
	}
	seen := map[string]bool{}
	unique := []mmCatalogTrack{}
	for _, track := range candidates {
		if !seen[track.ID] {
			seen[track.ID] = true
			unique = append(unique, track)
		}
	}
	if len(unique) == 1 {
		c := unique[0]
		return &c
	}
	if song.DurationMs > 0 {
		near := []mmCatalogTrack{}
		for _, track := range unique {
			if track.DurationMs > 0 && math.Abs(track.DurationMs-song.DurationMs) <= 3000 {
				near = append(near, track)
			}
		}
		if len(near) == 1 {
			c := near[0]
			return &c
		}
	}
	return nil
}

func mmResolveSong(lookup mmTrackLookup, song mmSourceSong) *mmCatalogTrack {
	if song.Path != "" {
		normalized := mmNormalizePath(song.Path)
		parts := mmPathParts(song.Path)
		tries := [][]mmCatalogTrack{lookup.byPath[normalized]}
		if len(parts) >= 3 {
			tries = append(tries, lookup.byTail3[strings.Join(parts[len(parts)-3:], "/")])
		} else {
			tries = append(tries, nil)
		}
		if len(parts) >= 2 {
			tries = append(tries, lookup.byTail2[strings.Join(parts[len(parts)-2:], "/")])
		} else {
			tries = append(tries, nil)
		}
		for _, candidates := range tries {
			if chosen := mmChooseCandidate(candidates, song); chosen != nil {
				return chosen
			}
		}
	}
	title := mmNormalizeText(song.Title)
	artist := mmNormalizeText(song.Artist)
	album := mmNormalizeText(song.Album)
	for _, candidates := range [][]mmCatalogTrack{
		lookup.byMeta[title+"|"+artist+"|"+album],
		lookup.byTitleArtist[title+"|"+artist],
		lookup.byTitle[title],
	} {
		if chosen := mmChooseCandidate(candidates, song); chosen != nil {
			return chosen
		}
	}
	return nil
}

// MediaMonkeyImporter mirrors MediaMonkeyImporter.
type MediaMonkeyImporter struct {
	DB *db.Raw
}

func mmError(message string) error {
	return apierr.New("mediamonkey_invalid_database", message, http.StatusBadRequest, nil)
}

// ImportDatabase mirrors importDatabase.
func (m *MediaMonkeyImporter) ImportDatabase(ctx context.Context, filePath string, options MediaMonkeyImportOptions) (map[string]any, error) {
	importRatings := options.ImportRatings == nil || *options.ImportRatings
	importPlaylists := options.ImportPlaylists == nil || *options.ImportPlaylists
	absPath, err := filepath.Abs(filePath)
	if err != nil {
		absPath = filePath
	}
	source, err := sql.Open("sqlite", absPath)
	if err != nil {
		return nil, mmError("Could not open MediaMonkey database: " + err.Error())
	}
	defer source.Close()
	if _, err := source.Exec(`PRAGMA query_only = ON;`); err != nil {
		return nil, mmError("Could not open MediaMonkey database: " + err.Error())
	}
	if err := source.Ping(); err != nil {
		return nil, mmError("Could not open MediaMonkey database: " + err.Error())
	}
	tableRows, err := sourceAll(source, `SELECT name FROM sqlite_master WHERE type = 'table'`)
	if err != nil {
		return nil, mmError("Could not open MediaMonkey database: " + err.Error())
	}
	tables := []string{}
	tableByLower := map[string]string{}
	for _, row := range tableRows {
		name := valString(row, "name")
		if name != "" {
			tables = append(tables, name)
			tableByLower[strings.ToLower(name)] = name
		}
	}
	songsTable := tableByLower["songs"]
	if songsTable == "" {
		songsTable = tableByLower["song"]
	}
	if songsTable == "" {
		return nil, mmError("This SQLite database does not contain a MediaMonkey Songs table.")
	}
	songCols, err := mmTableInfo(source, songsTable)
	if err != nil {
		return nil, mmError("Could not open MediaMonkey database: " + err.Error())
	}
	songIDCol := mmPickColumn(songCols, []string{"id", "songid", "song_id"})
	titleCol := mmPickColumn(songCols, []string{"songtitle", "song_title", "title"})
	artistCol := mmPickColumn(songCols, []string{"artist", "artistname", "artist_name"})
	albumCol := mmPickColumn(songCols, []string{"album", "albumtitle", "album_title"})
	if songIDCol == "" || titleCol == "" {
		return nil, mmError("The MediaMonkey Songs table is missing its ID or title columns.")
	}
	ratingCol := mmPickColumn(songCols, []string{"rating"})
	pathCol := mmPickColumn(songCols, []string{"path", "filepath", "file_path", "fullpath", "full_path"})
	filenameCol := mmPickColumn(songCols, []string{"filename", "file_name"})
	durationCol := mmPickColumn(songCols, []string{"songlength", "duration", "duration_ms", "length"})
	songRows, err := sourceAll(source, `SELECT * FROM `+quoteIdent(songsTable))
	if err != nil {
		return nil, mmError("Could not open MediaMonkey database: " + err.Error())
	}
	songs := make([]mmSourceSong, 0, len(songRows))
	for _, row := range songRows {
		pathValue := ""
		if pathCol != "" {
			pathValue = anyToString(row[pathCol])
		}
		filenameValue := ""
		if filenameCol != "" {
			filenameValue = anyToString(row[filenameCol])
		}
		combinedPath := filenameValue
		if pathValue != "" && filenameValue != "" && !strings.HasSuffix(mmNormalizePath(pathValue), "/"+mmNormalizePath(filenameValue)) {
			pathValue = strings.TrimRight(pathValue, "\\/")
			combinedPath = pathValue + "/" + filenameValue
		} else if filenameValue == "" {
			combinedPath = pathValue
		}
		var rawRating *float64
		if ratingCol != "" {
			if row[ratingCol] != nil {
				num := numVal(row[ratingCol])
				rawRating = &num
			}
		}
		rawDuration := 0.0
		if durationCol != "" {
			rawDuration = numVal(row[durationCol])
		}
		song := mmSourceSong{
			ID: anyToString(row[songIDCol]), Title: anyToString(row[titleCol]),
			Artist: func() string {
				if artistCol != "" {
					return anyToString(row[artistCol])
				}
				return ""
			}(),
			Album: func() string {
				if albumCol != "" {
					return anyToString(row[albumCol])
				}
				return ""
			}(),
			Path: combinedPath, Rating: rawRating, DurationMs: rawDuration,
		}
		songs = append(songs, song)
	}
	catalogRows, err := queryMaps(ctx, m.DB,
		`SELECT t.id, t.title, t.duration_ms, t.rating, al.title AS album_title, a.name AS artist_name
		 FROM music_tracks t
		 JOIN music_albums al ON al.id = t.album_id
		 JOIN music_artists a ON a.id = al.artist_id`)
	if err != nil {
		return nil, err
	}
	fileRows, err := queryMaps(ctx, m.DB, `SELECT track_id, root, relative_path FROM music_files WHERE track_id IS NOT NULL AND variant_role = 'primary'`)
	if err != nil {
		return nil, err
	}
	pathsByTrack := map[string][]string{}
	for _, file := range fileRows {
		trackID := valString(file, "track_id")
		pathsByTrack[trackID] = append(pathsByTrack[trackID], valString(file, "root")+"/"+valString(file, "relative_path"))
	}
	tracks := make([]mmCatalogTrack, 0, len(catalogRows))
	for _, row := range catalogRows {
		id := valString(row, "id")
		paths := pathsByTrack[id]
		if paths == nil {
			paths = []string{}
		}
		tracks = append(tracks, mmCatalogTrack{
			ID: id, Title: valString(row, "title"), Artist: valString(row, "artist_name"), Album: valString(row, "album_title"),
			DurationMs: numVal(row["duration_ms"]), Rating: rowInt(row, "rating"), Paths: paths,
		})
	}
	lookup := buildTrackLookup(tracks)
	matchedBySourceID := map[string]*mmCatalogTrack{}
	unmatchedSamples := []map[string]any{}
	for _, song := range songs {
		track := mmResolveSong(lookup, song)
		if track != nil {
			matchedBySourceID[song.ID] = track
		} else if len(unmatchedSamples) < 25 {
			unmatchedSamples = append(unmatchedSamples, map[string]any{"title": song.Title, "artist": song.Artist, "album": song.Album})
		}
	}
	result := map[string]any{
		"songs":          map[string]any{"total": len(songs), "matched": len(matchedBySourceID), "unmatched": len(songs) - len(matchedBySourceID)},
		"ratings":        map[string]any{"imported": 0, "unchanged": 0, "unmatched": 0, "ignored": 0},
		"playlists":      map[string]any{"total": 0, "created": 0, "updated": 0, "unchanged": 0, "skipped": 0, "tracksAdded": 0, "tracksMatched": 0, "tracksUnmatched": 0},
		"unmatchedSongs": unmatchedSamples,
	}
	ratings := result["ratings"].(map[string]any)
	if importRatings && ratingCol != "" {
		type update struct {
			trackID string
			rating  int
		}
		updates := []update{}
		updateIndex := map[string]int{}
		for _, song := range songs {
			if song.Rating == nil || *song.Rating <= 0 {
				ratings["ignored"] = ratings["ignored"].(int) + 1
				continue
			}
			normalized := int(math.Round(*song.Rating/10.0)) * 10
			if normalized < 10 {
				normalized = 10
			}
			if normalized > 100 {
				normalized = 100
			}
			track := matchedBySourceID[song.ID]
			if track == nil {
				ratings["unmatched"] = ratings["unmatched"].(int) + 1
				continue
			}
			if track.Rating == normalized {
				ratings["unchanged"] = ratings["unchanged"].(int) + 1
				continue
			}
			if index, ok := updateIndex[track.ID]; ok {
				updates[index] = update{trackID: track.ID, rating: normalized}
			} else {
				updateIndex[track.ID] = len(updates)
				updates = append(updates, update{trackID: track.ID, rating: normalized})
			}
			track.Rating = normalized
		}
		now := nowMs()
		if len(updates) > 0 {
			if err := m.DB.Tx(ctx, func(tx *db.Raw) error {
				for _, u := range updates {
					if _, err := tx.Exec(ctx, `UPDATE music_tracks SET rating = ?, updated_at = ? WHERE id = ?`, u.rating, now, u.trackID); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				return nil, err
			}
		}
		ratings["imported"] = len(updates)
	} else if importRatings {
		ratings["ignored"] = len(songs)
	}
	if importPlaylists {
		playlistsResult := result["playlists"].(map[string]any)
		inc := func(key string, n int) { playlistsResult[key] = playlistsResult[key].(int) + n }
		if playlistsTable := tableByLower["playlists"]; playlistsTable != "" {
			playlistCols, err := mmTableInfo(source, playlistsTable)
			if err != nil {
				return nil, err
			}
			playlistIDCol := mmPickColumn(playlistCols, []string{"id", "playlistid", "playlist_id"})
			playlistNameCol := mmPickColumn(playlistCols, []string{"playlistname", "playlist_name", "name", "title"})
			autoCol := mmPickColumn(playlistCols, []string{"isautoplaylist", "autoplaylist", "auto_playlist", "is_auto_playlist"})
			queryCol := mmPickColumn(playlistCols, []string{"querydata", "query_data"})
			mappingTable := ""
			var linkCols map[string]string
			for _, table := range tables {
				lower := strings.ToLower(table)
				if lower == strings.ToLower(playlistsTable) || lower == strings.ToLower(songsTable) || (!strings.Contains(lower, "playlist") && !strings.Contains(lower, "song")) {
					continue
				}
				cols, err := mmTableInfo(source, table)
				if err != nil {
					continue
				}
				hasPlaylist := mmPickColumn(cols, []string{"idplaylist", "playlistid", "playlist_id", "id_playlist"})
				hasSong := mmPickColumn(cols, []string{"idsong", "songid", "song_id", "id_song", "trackid", "track_id"})
				if hasPlaylist != "" && hasSong != "" {
					mappingTable = table
					linkCols = cols
					break
				}
			}
			if playlistIDCol != "" && playlistNameCol != "" && mappingTable != "" {
				linkPlaylistCol := mmPickColumn(linkCols, []string{"idplaylist", "playlistid", "playlist_id", "id_playlist"})
				linkSongCol := mmPickColumn(linkCols, []string{"idsong", "songid", "song_id", "id_song", "trackid", "track_id"})
				orderCol := mmPickColumn(linkCols, []string{"songorder", "sortorder", "sort_order", "position", "order", "trackorder", "track_order"})
				playlistRows, err := sourceAll(source, `SELECT * FROM `+quoteIdent(playlistsTable))
				if err != nil {
					return nil, err
				}
				linkRows, err := sourceAll(source, `SELECT * FROM `+quoteIdent(mappingTable))
				if err != nil {
					return nil, err
				}
				type link struct {
					songID string
					order  int
				}
				linksByPlaylist := map[string][]link{}
				for index, row := range linkRows {
					playlistID := anyToString(row[linkPlaylistCol])
					songID := anyToString(row[linkSongCol])
					order := index
					if orderCol != "" && row[orderCol] != nil {
						order = anyInt(row[orderCol])
					}
					linksByPlaylist[playlistID] = append(linksByPlaylist[playlistID], link{songID: songID, order: order})
				}
				for _, playlist := range playlistRows {
					inc("total", 1)
					if autoCol != "" && anyBool(playlist[autoCol]) {
						inc("skipped", 1)
						continue
					}
					if queryCol != "" && strings.TrimSpace(anyToString(playlist[queryCol])) != "" {
						inc("skipped", 1)
						continue
					}
					name := strings.TrimSpace(anyToString(playlist[playlistNameCol]))
					runes := []rune(name)
					if len(runes) > 100 {
						name = string(runes[:100])
					}
					if name == "" {
						inc("skipped", 1)
						continue
					}
					linkList := linksByPlaylist[anyToString(playlist[playlistIDCol])]
					sort.SliceStable(linkList, func(i, j int) bool { return linkList[i].order < linkList[j].order })
					trackIDs := []string{}
					seen := map[string]bool{}
					for _, linkRow := range linkList {
						track := matchedBySourceID[linkRow.songID]
						if track == nil {
							inc("tracksUnmatched", 1)
							continue
						}
						inc("tracksMatched", 1)
						if seen[track.ID] {
							continue
						}
						seen[track.ID] = true
						if len(trackIDs) < 10_000 {
							trackIDs = append(trackIDs, track.ID)
						}
					}
					if len(trackIDs) == 0 {
						inc("skipped", 1)
						continue
					}
					existing, err := queryMapOne(ctx, m.DB, `SELECT id, revision FROM music_library_playlists WHERE lower(name) = lower(?) ORDER BY created_at ASC LIMIT 1`, name)
					if err != nil {
						return nil, err
					}
					now := nowMs()
					if existing == nil {
						id := ids.NewULID()
						if err := m.DB.Tx(ctx, func(tx *db.Raw) error {
							if _, err := tx.Exec(ctx, `INSERT INTO music_library_playlists (id, name, revision, created_at, updated_at) VALUES (?, ?, 1, ?, ?)`, id, name, now, now); err != nil {
								return err
							}
							for index, trackID := range trackIDs {
								if _, err := tx.Exec(ctx, `INSERT INTO music_library_playlist_entries (playlist_id, track_id, position) VALUES (?, ?, ?)`, id, trackID, index+1); err != nil {
									return err
								}
							}
							return nil
						}); err != nil {
							return nil, err
						}
						inc("created", 1)
						inc("tracksAdded", len(trackIDs))
					} else {
						existingID := valString(existing, "id")
						currentRows, err := queryMaps(ctx, m.DB, `SELECT track_id FROM music_library_playlist_entries WHERE playlist_id = ? ORDER BY position ASC`, existingID)
						if err != nil {
							return nil, err
						}
						existingIDs := map[string]bool{}
						for _, row := range currentRows {
							existingIDs[valString(row, "track_id")] = true
						}
						missing := []string{}
						for _, trackID := range trackIDs {
							if !existingIDs[trackID] {
								missing = append(missing, trackID)
							}
						}
						if len(missing) == 0 {
							inc("unchanged", 1)
						} else {
							if err := m.DB.Tx(ctx, func(tx *db.Raw) error {
								position := len(currentRows)
								for _, trackID := range missing {
									position++
									if _, err := tx.Exec(ctx, `INSERT INTO music_library_playlist_entries (playlist_id, track_id, position) VALUES (?, ?, ?)`, existingID, trackID, position); err != nil {
										return err
									}
								}
								_, err := tx.Exec(ctx, `UPDATE music_library_playlists SET revision = revision + 1, updated_at = ? WHERE id = ?`, now, existingID)
								return err
							}); err != nil {
								return nil, err
							}
							inc("updated", 1)
							inc("tracksAdded", len(missing))
						}
					}
				}
			}
		}
	}
	return result, nil
}
