package subsonic

import (
	"context"
	"database/sql"
	"errors"
	"path"
	"strings"
)

// Song is a playable Subsonic track.
type Song struct {
	FileID       string
	TrackID      string
	Title        string
	Album        string
	AlbumID      string
	Artist       string
	ArtistID     string
	Track        int64
	Disc         int64
	Year         *int64
	DurationSec  int64
	Bitrate      int64
	SizeBytes    int64
	Suffix       string
	ContentType  string
	Path         string
	RelativePath string
	Root         string
}

// Album is a Subsonic album.
type Album struct {
	AlbumID     string
	Name        string
	ArtistID    string
	ArtistName  string
	CoverArt    string
	SongCount   int64
	DurationSec int64
	Created     int64
	Year        *int64
}

// Artist is a Subsonic artist.
type Artist struct {
	ArtistID   string
	Name       string
	AlbumCount int64
}

var audioMIME = map[string]string{
	".flac": "audio/flac", ".mp3": "audio/mpeg", ".m4a": "audio/mp4", ".mp4": "audio/mp4",
	".aac": "audio/aac", ".ogg": "audio/ogg", ".oga": "audio/ogg", ".opus": "audio/ogg",
	".wav": "audio/wav", ".aif": "audio/aiff", ".aiff": "audio/aiff", ".wma": "audio/x-ms-wma", ".alac": "audio/mp4",
}

// AudioContentType mirrors Node audioContentType.
func AudioContentType(filePath string) string {
	ext := strings.ToLower(path.Ext(filePath))
	if value, ok := audioMIME[ext]; ok {
		return value
	}
	return "application/octet-stream"
}

const songSelect = `
  SELECT t.id, t.title, t.disc, t.number, t.duration_ms,
    t.album_id, al.title, al.artist_id, al.year,
    a.name,
    f.id, f.relative_path, f.format, f.bitrate, f.size_bytes, f.duration_ms, f.root
  FROM music_tracks t
  JOIN music_albums al ON al.id = t.album_id
  JOIN music_artists a ON a.id = al.artist_id
  JOIN music_files f ON f.id = (
    SELECT f2.id FROM music_files f2 WHERE f2.track_id = t.id AND f2.variant_role = 'primary' ORDER BY f2.id LIMIT 1
  )`

func scanSong(rows interface{ Scan(...any) error }) (Song, error) {
	var (
		trackID, title, albumTitle, albumID, artistID, artistName string
		fileID, relPath, format, root                             string
		disc, number, trackDur, bitrate, size, fileDur            int64
		year                                                      sql.NullInt64
	)
	err := rows.Scan(&trackID, &title, &disc, &number, &trackDur, &albumID, &albumTitle, &artistID, &year, &artistName, &fileID, &relPath, &format, &bitrate, &size, &fileDur, &root)
	if err != nil {
		return Song{}, err
	}
	suffix := strings.ToLower(format)
	if suffix == "" {
		ext := path.Ext(relPath)
		if len(ext) > 1 {
			suffix = strings.ToLower(ext[1:])
		} else {
			suffix = "mp3"
		}
	}
	durationMs := fileDur
	if durationMs == 0 {
		durationMs = trackDur
	}
	_, base := pathSplit(relPath)
	var yearPtr *int64
	if year.Valid {
		v := year.Int64
		yearPtr = &v
	}
	return Song{
		FileID: fileID, TrackID: trackID, Title: title, Album: albumTitle, AlbumID: albumID,
		Artist: artistName, ArtistID: artistID, Track: number, Disc: disc, Year: yearPtr,
		DurationSec: (durationMs + 500) / 1000, Bitrate: bitrate, SizeBytes: size, Suffix: suffix,
		ContentType: AudioContentType(relPath), Path: base, RelativePath: relPath, Root: root,
	}, nil
}

func pathSplit(p string) (string, string) {
	p = strings.ReplaceAll(p, "\\", "/")
	idx := strings.LastIndex(p, "/")
	if idx < 0 {
		return "", p
	}
	return p[:idx+1], p[idx+1:]
}

func scanAlbum(rows interface{ Scan(...any) error }) (Album, error) {
	var id, title, artistID, artistName string
	var year sql.NullInt64
	var created, songCount, durationMs int64
	err := rows.Scan(&id, &title, &artistID, &year, &created, &artistName, &songCount, &durationMs)
	if err != nil {
		return Album{}, err
	}
	var yearPtr *int64
	if year.Valid {
		v := year.Int64
		yearPtr = &v
	}
	return Album{
		AlbumID: id, Name: title, ArtistID: artistID, ArtistName: artistName,
		CoverArt: "al" + id, SongCount: songCount, DurationSec: durationMs / 1000,
		Created: created, Year: yearPtr,
	}, nil
}

const albumSelect = `SELECT al.id, al.title, al.artist_id, al.year, al.created_at, a.name,
  (SELECT COUNT(*) FROM music_tracks t WHERE t.album_id = al.id AND EXISTS (SELECT 1 FROM music_files f WHERE f.track_id = t.id AND f.variant_role = 'primary')),
  (SELECT COALESCE(SUM(COALESCE(NULLIF(f.duration_ms, 0), t.duration_ms)), 0) FROM music_tracks t
     LEFT JOIN music_files f ON f.id = (SELECT f2.id FROM music_files f2 WHERE f2.track_id = t.id AND f2.variant_role = 'primary' ORDER BY f2.id LIMIT 1)
     WHERE t.album_id = al.id)
  FROM music_albums al JOIN music_artists a ON a.id = al.artist_id`

// Data provides Subsonic catalogue queries.
type Data struct{ svc *Service }

// NewData creates a catalogue accessor.
func (s *Service) Data() *Data { return &Data{svc: s} }

func (d *Data) db() interface {
	Query(context.Context, string, ...any) (*sql.Rows, error)
	QueryRow(context.Context, string, ...any) *sql.Row
} {
	return d.svc.db
}

// PlayableSongCount counts playable songs.
func (d *Data) PlayableSongCount(ctx context.Context) (int64, error) {
	var n int64
	if err := d.svc.db.QueryRow(ctx, `SELECT COUNT(*) AS n FROM music_tracks t WHERE EXISTS (SELECT 1 FROM music_files f WHERE f.track_id = t.id AND f.variant_role = 'primary')`).Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

// ListArtists lists artists.
func (d *Data) ListArtists(ctx context.Context, query string, limit, offset int) ([]Artist, error) {
	where := ""
	var args []any
	if strings.TrimSpace(query) != "" {
		where = `WHERE lower(a.name) LIKE ?`
		args = append(args, "%"+strings.ToLower(strings.TrimSpace(query))+"%")
	}
	args = append(args, limit, offset)
	rows, err := d.svc.db.Query(ctx,
		`SELECT a.id, a.name, (SELECT COUNT(*) FROM music_albums al WHERE al.artist_id = a.id) AS album_count
		 FROM music_artists a `+where+` ORDER BY lower(a.sort_name) ASC, lower(a.name) ASC, a.id ASC LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Artist
	for rows.Next() {
		var a Artist
		if err := rows.Scan(&a.ArtistID, &a.Name, &a.AlbumCount); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// GetArtistsByIDs returns artists in ID order.
func (d *Data) GetArtistsByIDs(ctx context.Context, artistIDs []string) ([]Artist, error) {
	if len(artistIDs) == 0 {
		return nil, nil
	}
	args := make([]any, len(artistIDs))
	placeholders := make([]string, len(artistIDs))
	for i, id := range artistIDs {
		args[i] = id
		placeholders[i] = "?"
	}
	rows, err := d.svc.db.Query(ctx, `SELECT a.id, a.name, (SELECT COUNT(*) FROM music_albums al WHERE al.artist_id = a.id) FROM music_artists a WHERE a.id IN (`+strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	found := map[string]Artist{}
	for rows.Next() {
		var a Artist
		if err := rows.Scan(&a.ArtistID, &a.Name, &a.AlbumCount); err != nil {
			return nil, err
		}
		found[a.ArtistID] = a
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []Artist
	for _, id := range artistIDs {
		if a, ok := found[id]; ok {
			out = append(out, a)
		}
	}
	return out, nil
}

// GetArtist returns an artist plus albums.
func (d *Data) GetArtist(ctx context.Context, artistID string) (*Artist, []Album, error) {
	var a Artist
	err := d.svc.db.QueryRow(ctx, `SELECT id, name FROM music_artists WHERE id = ?`, artistID).Scan(&a.ArtistID, &a.Name)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	albums, err := d.ListAlbumsForArtist(ctx, artistID)
	if err != nil {
		return nil, nil, err
	}
	a.AlbumCount = int64(len(albums))
	return &a, albums, nil
}

// ListAlbumsForArtist lists an artist's albums.
func (d *Data) ListAlbumsForArtist(ctx context.Context, artistID string) ([]Album, error) {
	rows, err := d.svc.db.Query(ctx, albumSelect+` WHERE al.artist_id = ? ORDER BY lower(al.title) ASC, al.id ASC`, artistID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Album
	for rows.Next() {
		album, err := scanAlbum(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, album)
	}
	return out, rows.Err()
}

// ListAlbums lists albums.
func (d *Data) ListAlbums(ctx context.Context, query, sort string, limit, offset int) ([]Album, int64, error) {
	where := ""
	var params []any
	if strings.TrimSpace(query) != "" {
		where = `WHERE lower(al.title) LIKE ? OR lower(a.name) LIKE ?`
		like := "%" + strings.ToLower(strings.TrimSpace(query)) + "%"
		params = append(params, like, like)
	}
	var total int64
	if err := d.svc.db.QueryRow(ctx, `SELECT COUNT(*) AS n FROM music_albums al JOIN music_artists a ON a.id = al.artist_id `+where, params...).Scan(&total); err != nil {
		return nil, 0, err
	}
	order := `lower(al.title) ASC, lower(a.name) ASC, al.id ASC`
	switch sort {
	case "newest":
		order = `al.created_at DESC, al.id DESC`
	case "byYear":
		order = `COALESCE(al.year, 0) DESC, lower(al.title) ASC`
	case "alphabeticalByArtist":
		order = `lower(a.sort_name) ASC, COALESCE(al.year, 9999) ASC, lower(al.title) ASC`
	case "random":
		order = `RANDOM()`
	}
	args := append(append([]any{}, params...), limit, offset)
	rows, err := d.svc.db.Query(ctx, albumSelect+" "+where+" ORDER BY "+order+` LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []Album
	for rows.Next() {
		album, err := scanAlbum(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, album)
	}
	return out, total, rows.Err()
}

// GetAlbumsByIDs returns albums in ID order.
func (d *Data) GetAlbumsByIDs(ctx context.Context, albumIDs []string) ([]Album, error) {
	if len(albumIDs) == 0 {
		return nil, nil
	}
	args := make([]any, len(albumIDs))
	placeholders := make([]string, len(albumIDs))
	for i, id := range albumIDs {
		args[i] = id
		placeholders[i] = "?"
	}
	rows, err := d.svc.db.Query(ctx, albumSelect+` WHERE al.id IN (`+strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	found := map[string]Album{}
	for rows.Next() {
		album, err := scanAlbum(rows)
		if err != nil {
			return nil, err
		}
		found[album.AlbumID] = album
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []Album
	for _, id := range albumIDs {
		if album, ok := found[id]; ok {
			out = append(out, album)
		}
	}
	return out, nil
}

// ListAlbumSongs lists songs for an album.
func (d *Data) ListAlbumSongs(ctx context.Context, albumID string) ([]Song, error) {
	rows, err := d.svc.db.Query(ctx, songSelect+` WHERE t.album_id = ? ORDER BY t.disc ASC, t.number ASC, t.id ASC`, albumID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Song
	for rows.Next() {
		song, err := scanSong(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, song)
	}
	return out, rows.Err()
}

// GetSongByFileID returns a song by music_files id.
func (d *Data) GetSongByFileID(ctx context.Context, fileID string) (*Song, error) {
	row := d.svc.db.QueryRow(ctx, songSelect+` WHERE f.id = ?`, fileID)
	song, err := scanSong(row)
	if err == nil {
		return &song, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	// Fallback: file without a primary track link.
	rows, err := d.svc.db.Query(ctx, `SELECT f.id, f.relative_path, f.format, f.bitrate, f.size_bytes, f.duration_ms, f.root, t2.title, al.title, al.id, al.artist_id, a.name, al.year
		FROM music_files f JOIN music_artists a ON a.id = f.artist_id JOIN music_albums al ON al.id = f.album_id
		LEFT JOIN music_tracks t2 ON t2.id = f.track_id WHERE f.id = ?`, fileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, nil
	}
	var (
		fid, rel, format, root, trackTitle, albumTitle, albumID, artistID, artistName string
		bitrate, size, durMs                                                          int64
		year                                                                          sql.NullInt64
		trackTitleNull                                                                sql.NullString
	)
	if err := rows.Scan(&fid, &rel, &format, &bitrate, &size, &durMs, &root, &trackTitleNull, &albumTitle, &albumID, &artistID, &artistName, &year); err != nil {
		return nil, err
	}
	_ = trackTitle
	title := trackTitleNull.String
	if title == "" {
		_, title = pathSplit(rel)
	}
	suffix := strings.ToLower(format)
	if suffix == "" {
		ext := path.Ext(rel)
		if len(ext) > 1 {
			suffix = strings.ToLower(ext[1:])
		} else {
			suffix = "mp3"
		}
	}
	var yearPtr *int64
	if year.Valid {
		v := year.Int64
		yearPtr = &v
	}
	return &Song{
		FileID: fid, Title: title, Album: albumTitle, AlbumID: albumID, Artist: artistName, ArtistID: artistID,
		Track: 1, Disc: 1, Year: yearPtr, DurationSec: (durMs + 500) / 1000, Bitrate: bitrate, SizeBytes: size,
		Suffix: suffix, ContentType: AudioContentType(rel), Path: func() string { _, b := pathSplit(rel); return b }(), RelativePath: rel, Root: root,
	}, nil
}

// ListSongs lists songs.
func (d *Data) ListSongs(ctx context.Context, query, albumID, artistID string, limit, offset int, random bool) ([]Song, int64, error) {
	var clauses []string
	var params []any
	if albumID != "" {
		clauses = append(clauses, `t.album_id = ?`)
		params = append(params, albumID)
	}
	if artistID != "" {
		clauses = append(clauses, `al.artist_id = ?`)
		params = append(params, artistID)
	}
	if strings.TrimSpace(query) != "" {
		like := "%" + strings.ToLower(strings.TrimSpace(query)) + "%"
		clauses = append(clauses, `(lower(t.title) LIKE ? OR lower(a.name) LIKE ? OR lower(al.title) LIKE ?)`)
		params = append(params, like, like, like)
	}
	where := ""
	if len(clauses) > 0 {
		where = "WHERE " + strings.Join(clauses, " AND ")
	}
	var total int64
	if err := d.svc.db.QueryRow(ctx, `SELECT COUNT(*) AS n FROM music_tracks t JOIN music_albums al ON al.id = t.album_id JOIN music_artists a ON a.id = al.artist_id
		JOIN music_files f ON f.id = (SELECT f2.id FROM music_files f2 WHERE f2.track_id = t.id AND f2.variant_role = 'primary' ORDER BY f2.id LIMIT 1) `+where, params...).Scan(&total); err != nil {
		return nil, 0, err
	}
	order := `lower(a.sort_name) ASC, COALESCE(al.year, 9999) ASC, lower(al.title) ASC, t.disc ASC, t.number ASC, t.id ASC`
	if random {
		order = `RANDOM()`
	}
	args := append(append([]any{}, params...), limit, offset)
	rows, err := d.svc.db.Query(ctx, songSelect+" "+where+" ORDER BY "+order+` LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []Song
	for rows.Next() {
		song, err := scanSong(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, song)
	}
	return out, total, rows.Err()
}

// Search runs artist/album/song searches.
func (d *Data) Search(ctx context.Context, query string, songCount, albumCount, artistCount int) ([]Artist, []Album, []Song, error) {
	artists, err := d.ListArtists(ctx, query, artistCount, 0)
	if err != nil {
		return nil, nil, nil, err
	}
	albums, _, err := d.ListAlbums(ctx, query, "alphabeticalByName", albumCount, 0)
	if err != nil {
		return nil, nil, nil, err
	}
	songs, _, err := d.ListSongs(ctx, query, "", "", songCount, 0, false)
	if err != nil {
		return nil, nil, nil, err
	}
	return artists, albums, songs, nil
}

// TopSongs returns songs for an artist.
func (d *Data) TopSongs(ctx context.Context, artistID, artistName string, count int) ([]Song, error) {
	if artistID != "" {
		songs, _, err := d.ListSongs(ctx, "", "", artistID, count, 0, false)
		return songs, err
	}
	if artistName != "" {
		songs, _, err := d.ListSongs(ctx, artistName, "", "", count*3, 0, false)
		if err != nil {
			return nil, err
		}
		needle := strings.ToLower(strings.TrimSpace(artistName))
		var out []Song
		for _, song := range songs {
			if strings.Contains(strings.ToLower(song.Artist), needle) {
				out = append(out, song)
			}
		}
		if len(out) > count {
			out = out[:count]
		}
		return out, nil
	}
	return nil, nil
}
