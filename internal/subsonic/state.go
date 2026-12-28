package subsonic

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/ids"
)

// Mark is a starred/rating record.
type Mark struct {
	Kind      string
	ObjectID  string
	StarredAt int64
	Rating    int64
}

// Snapshot is per-user playback state.
type Snapshot struct {
	Marks           map[string]Mark
	SongPlayCount   map[string]int64
	SongPlayed      map[string]int64
	AlbumPlayCount  map[string]int64
	AlbumPlayed     map[string]int64
	ArtistPlayCount map[string]int64
	ArtistPlayed    map[string]int64
}

// MarkKey builds a snapshot key.
func MarkKey(kind, objectID string) string { return kind + ":" + objectID }

func emptySnapshot() Snapshot {
	return Snapshot{
		Marks: map[string]Mark{}, SongPlayCount: map[string]int64{}, SongPlayed: map[string]int64{},
		AlbumPlayCount: map[string]int64{}, AlbumPlayed: map[string]int64{},
		ArtistPlayCount: map[string]int64{}, ArtistPlayed: map[string]int64{},
	}
}

// State provides playback marks, scrobbles, queues and playlists.
type State struct{ svc *Service }

// NewState creates a state accessor.
func (s *Service) State() *State { return &State{svc: s} }

func (s *State) now() int64 { return time.Now().UnixMilli() }

// Snapshot loads playback state for a user.
func (s *State) Snapshot(ctx context.Context, serverUserID string) (Snapshot, error) {
	snap := emptySnapshot()
	if serverUserID == "" || serverUserID == "-1" {
		return snap, nil
	}
	rows, err := s.svc.db.Query(ctx, `SELECT kind, object_id, starred_at, rating FROM music_playback_marks WHERE server_user_id = ?`, serverUserID)
	if err != nil {
		return snap, err
	}
	for rows.Next() {
		var m Mark
		if err := rows.Scan(&m.Kind, &m.ObjectID, &m.StarredAt, &m.Rating); err != nil {
			rows.Close()
			return snap, err
		}
		snap.Marks[MarkKey(m.Kind, m.ObjectID)] = m
	}
	if err := rows.Close(); err != nil {
		return snap, err
	}
	rows, err = s.svc.db.Query(ctx, `SELECT e.file_id, e.played_at, f.track_id, f.album_id, f.artist_id
		FROM music_play_events e JOIN music_files f ON f.id = e.file_id
		WHERE e.server_user_id = ? AND e.submission = 1`, serverUserID)
	if err != nil {
		return snap, err
	}
	defer rows.Close()
	for rows.Next() {
		var fileID, trackID, albumID, artistID sql.NullString
		var playedAt int64
		if err := rows.Scan(&fileID, &playedAt, &trackID, &albumID, &artistID); err != nil {
			return snap, err
		}
		fid := fileID.String
		snap.SongPlayCount[fid]++
		if playedAt*1000 > snap.SongPlayed[fid] {
			snap.SongPlayed[fid] = playedAt * 1000
		}
		if albumID.Valid && albumID.String != "" {
			snap.AlbumPlayCount[albumID.String]++
			if playedAt*1000 > snap.AlbumPlayed[albumID.String] {
				snap.AlbumPlayed[albumID.String] = playedAt * 1000
			}
		}
		if artistID.Valid && artistID.String != "" {
			snap.ArtistPlayCount[artistID.String]++
			if playedAt*1000 > snap.ArtistPlayed[artistID.String] {
				snap.ArtistPlayed[artistID.String] = playedAt * 1000
			}
		}
	}
	return snap, rows.Err()
}

func (s *State) requireNamed(serverUserID string) error {
	if serverUserID == "" || serverUserID == "-1" {
		return apierr.New("subsonic_anonymous", "This action requires a named music server account.", http.StatusForbidden, nil)
	}
	return nil
}

func objectTable(kind string) string {
	switch kind {
	case "song":
		return "music_files"
	case "album":
		return "music_albums"
	default:
		return "music_artists"
	}
}

// SetStarredBatch is unused by route dispatch helper but mirrors Node.
func (s *State) SetStarredBatch(ctx context.Context, serverUserID string, targets []struct {
	Kind     string
	ObjectID string
}, starred bool) error {
	if err := s.requireNamed(serverUserID); err != nil {
		return err
	}
	if len(targets) == 0 || len(targets) > 500 {
		return apierr.New("subsonic_parameter", "Provide between 1 and 500 items.", http.StatusBadRequest, nil)
	}
	return s.svc.db.Tx(ctx, func(tx *db.Raw) error {
		for _, target := range targets {
			var id string
			err := tx.QueryRow(ctx, `SELECT id FROM `+objectTable(target.Kind)+` WHERE id = ?`, target.ObjectID).Scan(&id)
			if errors.Is(err, sql.ErrNoRows) {
				return apierr.New("subsonic_not_found", target.Kind+" not found: "+target.ObjectID, http.StatusNotFound, nil)
			}
			if err != nil {
				return err
			}
			now := s.now()
			var existingID sql.NullString
			var starredAt, rating int64
			err = tx.QueryRow(ctx, `SELECT id, starred_at, rating FROM music_playback_marks WHERE server_user_id = ? AND kind = ? AND object_id = ?`, serverUserID, target.Kind, target.ObjectID).Scan(&existingID, &starredAt, &rating)
			if starred {
				if err == nil && existingID.Valid {
					if starredAt == 0 {
						if _, err := tx.Exec(ctx, `UPDATE music_playback_marks SET starred_at = ?, updated_at = ? WHERE id = ?`, now, now, existingID.String); err != nil {
							return err
						}
					}
				} else if errors.Is(err, sql.ErrNoRows) {
					if _, err := tx.Exec(ctx, `INSERT INTO music_playback_marks (id, server_user_id, kind, object_id, starred_at, rating, updated_at) VALUES (?, ?, ?, ?, ?, 0, ?)`, ids.NewULID(), serverUserID, target.Kind, target.ObjectID, now, now); err != nil {
						return err
					}
				} else if err != nil {
					return err
				}
			} else if err == nil && existingID.Valid {
				if rating == 0 {
					if _, err := tx.Exec(ctx, `DELETE FROM music_playback_marks WHERE id = ?`, existingID.String); err != nil {
						return err
					}
				} else if _, err := tx.Exec(ctx, `UPDATE music_playback_marks SET starred_at = 0, updated_at = ? WHERE id = ?`, now, existingID.String); err != nil {
					return err
				}
			} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		return nil
	})
}

// SetRating sets a 0-5 rating.
func (s *State) SetRating(ctx context.Context, serverUserID, kind, objectID string, rating int) error {
	if err := s.requireNamed(serverUserID); err != nil {
		return err
	}
	if rating < 0 || rating > 5 {
		return apierr.New("subsonic_parameter", "Rating must be between 0 and 5.", http.StatusBadRequest, nil)
	}
	var id string
	err := s.svc.db.QueryRow(ctx, `SELECT id FROM `+objectTable(kind)+` WHERE id = ?`, objectID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return apierr.New("subsonic_not_found", kind+" not found", http.StatusNotFound, nil)
	}
	if err != nil {
		return err
	}
	now := s.now()
	var existingID sql.NullString
	var starredAt int64
	err = s.svc.db.QueryRow(ctx, `SELECT id, starred_at FROM music_playback_marks WHERE server_user_id = ? AND kind = ? AND object_id = ?`, serverUserID, kind, objectID).Scan(&existingID, &starredAt)
	if err == nil && existingID.Valid {
		if rating == 0 && starredAt == 0 {
			_, err := s.svc.db.Exec(ctx, `DELETE FROM music_playback_marks WHERE id = ?`, existingID.String)
			return err
		}
		_, err := s.svc.db.Exec(ctx, `UPDATE music_playback_marks SET rating = ?, updated_at = ? WHERE id = ?`, rating, now, existingID.String)
		return err
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if rating > 0 {
		_, err := s.svc.db.Exec(ctx, `INSERT INTO music_playback_marks (id, server_user_id, kind, object_id, starred_at, rating, updated_at) VALUES (?, ?, ?, ?, 0, ?, ?)`, ids.NewULID(), serverUserID, kind, objectID, rating, now)
		return err
	}
	return nil
}

// ScrobbleItem is one scrobble.
type ScrobbleItem struct {
	FileID     string
	PlayedAtMs int64
}

// ScrobbleBatch records now-playing or submissions.
func (s *State) ScrobbleBatch(ctx context.Context, serverUserID string, items []ScrobbleItem, submission bool, client string) error {
	if serverUserID == "" {
		return apierr.New("subsonic_anonymous", "Authentication required.", http.StatusUnauthorized, nil)
	}
	if serverUserID == "-1" {
		if submission {
			return apierr.New("subsonic_anonymous", "Scrobbling requires a named music server account.", http.StatusForbidden, nil)
		}
		return apierr.New("subsonic_anonymous", "Now playing requires a named music server account.", http.StatusForbidden, nil)
	}
	if len(items) == 0 || len(items) > 500 {
		return apierr.New("subsonic_parameter", "Provide between 1 and 500 scrobble items.", http.StatusBadRequest, nil)
	}
	safeClient := client
	if len(safeClient) > 200 {
		safeClient = safeClient[:200]
	}
	return s.svc.db.Tx(ctx, func(tx *db.Raw) error {
		for _, item := range items {
			if item.PlayedAtMs <= 0 {
				return apierr.New("subsonic_parameter", "Scrobble time must be positive.", http.StatusBadRequest, nil)
			}
			var id string
			err := tx.QueryRow(ctx, `SELECT id FROM music_files WHERE id = ?`, item.FileID).Scan(&id)
			if errors.Is(err, sql.ErrNoRows) {
				return apierr.New("subsonic_not_found", "Song not found: "+item.FileID, http.StatusNotFound, nil)
			}
			if err != nil {
				return err
			}
		}
		if !submission {
			latest := items[0]
			for _, item := range items[1:] {
				if item.PlayedAtMs > latest.PlayedAtMs {
					latest = item
				}
			}
			var currentStarted sql.NullInt64
			err := tx.QueryRow(ctx, `SELECT started_at FROM music_now_playing WHERE server_user_id = ?`, serverUserID).Scan(&currentStarted)
			if errors.Is(err, sql.ErrNoRows) || (err == nil && latest.PlayedAtMs > currentStarted.Int64) {
				_, err := tx.Exec(ctx, `INSERT INTO music_now_playing (server_user_id, file_id, started_at, client) VALUES (?, ?, ?, ?)
					ON CONFLICT(server_user_id) DO UPDATE SET file_id = excluded.file_id, started_at = excluded.started_at, client = excluded.client`, serverUserID, latest.FileID, latest.PlayedAtMs, safeClient)
				return err
			}
			return err
		}
		for _, item := range items {
			if _, err := tx.Exec(ctx, `INSERT INTO music_play_events (id, server_user_id, file_id, played_at, client, submission) VALUES (?, ?, ?, ?, ?, 1)`, ids.NewULID(), serverUserID, item.FileID, item.PlayedAtMs/1000, safeClient); err != nil {
				return err
			}
		}
		var currentFile sql.NullString
		var currentStarted sql.NullInt64
		err := tx.QueryRow(ctx, `SELECT file_id, started_at FROM music_now_playing WHERE server_user_id = ?`, serverUserID).Scan(&currentFile, &currentStarted)
		if err == nil {
			for _, item := range items {
				if item.FileID == currentFile.String && item.PlayedAtMs >= currentStarted.Int64 {
					_, _ = tx.Exec(ctx, `DELETE FROM music_now_playing WHERE server_user_id = ?`, serverUserID)
					break
				}
			}
		}
		return nil
	})
}

// NowPlayingEntry is a now-playing record.
type NowPlayingEntry struct {
	ServerUserID string
	Username     string
	FileID       string
	StartedAt    int64
	Client       string
}

// ListNowPlaying lists recent now-playing entries.
func (s *State) ListNowPlaying(ctx context.Context) ([]NowPlayingEntry, error) {
	cutoff := s.now() - 10*60_000
	rows, err := s.svc.db.Query(ctx, `SELECT n.server_user_id, u.username, n.file_id, n.started_at, n.client
		FROM music_now_playing n LEFT JOIN music_server_users u ON u.id = n.server_user_id
		WHERE n.started_at >= ? AND n.server_user_id != '-1' ORDER BY n.started_at DESC LIMIT 100`, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []NowPlayingEntry
	for rows.Next() {
		var e NowPlayingEntry
		var username, client sql.NullString
		if err := rows.Scan(&e.ServerUserID, &username, &e.FileID, &e.StartedAt, &client); err != nil {
			return nil, err
		}
		e.Username = username.String
		e.Client = client.String
		out = append(out, e)
	}
	return out, rows.Err()
}

// Queue is a saved play queue.
type Queue struct {
	Entries      []string
	CurrentIndex int64
	PositionMs   int64
	ChangedAt    int64
	ChangedBy    string
}

// GetQueue returns a user's queue.
func (s *State) GetQueue(ctx context.Context, serverUserID string) (Queue, error) {
	queue := Queue{Entries: []string{}, CurrentIndex: -1}
	if serverUserID == "" || serverUserID == "-1" {
		return queue, nil
	}
	var currentIndex, positionMs, changedAt sql.NullInt64
	var changedBy sql.NullString
	err := s.svc.db.QueryRow(ctx, `SELECT current_index, position_ms, changed_at, changed_by FROM music_play_queue WHERE server_user_id = ?`, serverUserID).Scan(&currentIndex, &positionMs, &changedAt, &changedBy)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return queue, err
	}
	if err == nil {
		queue.CurrentIndex = currentIndex.Int64
		queue.PositionMs = positionMs.Int64
		queue.ChangedAt = changedAt.Int64
		queue.ChangedBy = changedBy.String
	}
	rows, err := s.svc.db.Query(ctx, `SELECT file_id FROM music_play_queue_entries WHERE server_user_id = ? ORDER BY position ASC`, serverUserID)
	if err != nil {
		return queue, err
	}
	defer rows.Close()
	for rows.Next() {
		var fid string
		if err := rows.Scan(&fid); err != nil {
			return queue, err
		}
		queue.Entries = append(queue.Entries, fid)
	}
	return queue, rows.Err()
}

// SaveQueue persists a queue.
func (s *State) SaveQueue(ctx context.Context, serverUserID string, fileIDs []string, currentIndex int, positionMs int64, changedBy string) error {
	if err := s.requireNamed(serverUserID); err != nil {
		return err
	}
	if len(fileIDs) == 0 || len(fileIDs) > 500 {
		return apierr.New("subsonic_parameter", "A play queue needs between 1 and 500 songs.", http.StatusBadRequest, nil)
	}
	if positionMs < 0 || positionMs > 31*24*3600_000 {
		return apierr.New("subsonic_parameter", "Invalid queue position.", http.StatusBadRequest, nil)
	}
	if currentIndex < -1 || currentIndex >= len(fileIDs) {
		return apierr.New("subsonic_parameter", "Invalid current index.", http.StatusBadRequest, nil)
	}
	for _, fid := range fileIDs {
		var id string
		err := s.svc.db.QueryRow(ctx, `SELECT id FROM music_files WHERE id = ?`, fid).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return apierr.New("subsonic_not_found", "Song not found: "+fid, http.StatusNotFound, nil)
		}
		if err != nil {
			return err
		}
	}
	if len(changedBy) > 200 {
		changedBy = changedBy[:200]
	}
	var currentFile any
	if currentIndex >= 0 {
		currentFile = fileIDs[currentIndex]
	}
	return s.svc.db.Tx(ctx, func(tx *db.Raw) error {
		if _, err := tx.Exec(ctx, `DELETE FROM music_play_queue_entries WHERE server_user_id = ?`, serverUserID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO music_play_queue (server_user_id, current_file_id, current_index, position_ms, changed_at, changed_by) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(server_user_id) DO UPDATE SET current_file_id = excluded.current_file_id, current_index = excluded.current_index, position_ms = excluded.position_ms, changed_at = excluded.changed_at, changed_by = excluded.changed_by`,
			serverUserID, currentFile, currentIndex, positionMs, s.now(), changedBy); err != nil {
			return err
		}
		for i, fid := range fileIDs {
			if _, err := tx.Exec(ctx, `INSERT INTO music_play_queue_entries (server_user_id, position, file_id) VALUES (?, ?, ?)`, serverUserID, i+1, fid); err != nil {
				return err
			}
		}
		return nil
	})
}

// StatefulAlbumIDs returns starred/highest/frequent/recent album IDs.
func (s *State) StatefulAlbumIDs(ctx context.Context, serverUserID, typ string, size, offset int) ([]string, error) {
	if serverUserID == "" || serverUserID == "-1" {
		return nil, nil
	}
	var query string
	switch typ {
	case "starred":
		query = `SELECT object_id FROM music_playback_marks WHERE server_user_id = ? AND kind = 'album' AND starred_at > 0 ORDER BY starred_at DESC LIMIT ? OFFSET ?`
	case "highest":
		query = `SELECT object_id FROM music_playback_marks WHERE server_user_id = ? AND kind = 'album' AND rating > 0 ORDER BY rating DESC, updated_at DESC LIMIT ? OFFSET ?`
	case "frequent":
		query = `SELECT f.album_id FROM music_play_events e JOIN music_files f ON f.id = e.file_id WHERE e.server_user_id = ? AND e.submission = 1 GROUP BY f.album_id ORDER BY COUNT(*) DESC, MAX(e.played_at) DESC LIMIT ? OFFSET ?`
	case "recent":
		query = `SELECT f.album_id FROM music_play_events e JOIN music_files f ON f.id = e.file_id WHERE e.server_user_id = ? AND e.submission = 1 GROUP BY f.album_id ORDER BY MAX(e.played_at) DESC LIMIT ? OFFSET ?`
	default:
		return nil, nil
	}
	rows, err := s.svc.db.Query(ctx, query, serverUserID, size, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// Playlist is a Subsonic playlist.
type Playlist struct {
	ID          string
	OwnerID     string
	Owner       string
	Name        string
	Comment     string
	Public      bool
	SongCount   int64
	DurationSec int64
	Created     int64
	Changed     int64
}

const playlistSelect = `SELECT p.id, p.server_user_id, p.name, p.comment, p.public, p.created_at, p.updated_at,
  (SELECT COUNT(*) FROM music_playlist_entries e WHERE e.playlist_id = p.id),
  (SELECT COALESCE(SUM(COALESCE(NULLIF(f.duration_ms, 0), t.duration_ms)), 0)
   FROM music_playlist_entries e JOIN music_files f ON f.id = e.file_id LEFT JOIN music_tracks t ON t.id = f.track_id
   WHERE e.playlist_id = p.id)`

func scanPlaylist(rows interface{ Scan(...any) error }) (Playlist, error) {
	var p Playlist
	var comment sql.NullString
	var pub int64
	var durationMs int64
	err := rows.Scan(&p.ID, &p.OwnerID, &p.Name, &comment, &pub, &p.Created, &p.Changed, &p.SongCount, &durationMs)
	if err != nil {
		return p, err
	}
	p.Comment = comment.String
	p.Public = pub != 0
	p.DurationSec = durationMs / 1000
	return p, nil
}

// ListPlaylists lists owned/public playlists.
func (s *State) ListPlaylists(ctx context.Context, serverUserID string) ([]Playlist, error) {
	if serverUserID == "" || serverUserID == "-1" {
		return nil, nil
	}
	var ownerName sql.NullString
	_ = s.svc.db.QueryRow(ctx, `SELECT username FROM music_server_users WHERE id = ?`, serverUserID).Scan(&ownerName)
	rows, err := s.svc.db.Query(ctx, playlistSelect+` FROM music_playlists p WHERE p.server_user_id = ? OR p.public != 0 ORDER BY lower(p.name) ASC`, serverUserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Playlist
	for rows.Next() {
		p, err := scanPlaylist(rows)
		if err != nil {
			return nil, err
		}
		p.Owner = ownerName.String
		if p.OwnerID != serverUserID {
			var name sql.NullString
			_ = s.svc.db.QueryRow(ctx, `SELECT username FROM music_server_users WHERE id = ?`, p.OwnerID).Scan(&name)
			p.Owner = name.String
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// GetPlaylist returns a playlist and entry file IDs.
func (s *State) GetPlaylist(ctx context.Context, serverUserID, playlistID string) (*Playlist, []string, error) {
	_ = serverUserID
	row, err := scanPlaylist(s.svc.db.QueryRow(ctx, playlistSelect+` FROM music_playlists p WHERE p.id = ?`, playlistID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if row.OwnerID != serverUserID && !row.Public {
		return nil, nil, apierr.New("subsonic_forbidden", "This playlist is private.", http.StatusForbidden, nil)
	}
	var owner sql.NullString
	_ = s.svc.db.QueryRow(ctx, `SELECT username FROM music_server_users WHERE id = ?`, row.OwnerID).Scan(&owner)
	row.Owner = owner.String
	rows, err := s.svc.db.Query(ctx, `SELECT file_id FROM music_playlist_entries WHERE playlist_id = ? ORDER BY position ASC`, playlistID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var fid string
		if err := rows.Scan(&fid); err != nil {
			return nil, nil, err
		}
		out = append(out, fid)
	}
	return &row, out, rows.Err()
}

func (s *State) validateFileIDs(ctx context.Context, raw *db.Raw, fileIDs []string) error {
	if len(fileIDs) > 500 {
		return apierr.New("subsonic_parameter", "Playlists are limited to 500 entries.", http.StatusBadRequest, nil)
	}
	for _, fid := range fileIDs {
		var id string
		err := raw.QueryRow(ctx, `SELECT id FROM music_files WHERE id = ?`, fid).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return apierr.New("subsonic_not_found", "Song not found: "+fid, http.StatusNotFound, nil)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *State) writeEntries(ctx context.Context, tx *db.Raw, playlistID string, fileIDs []string) error {
	if _, err := tx.Exec(ctx, `DELETE FROM music_playlist_entries WHERE playlist_id = ?`, playlistID); err != nil {
		return err
	}
	for i, fid := range fileIDs {
		if _, err := tx.Exec(ctx, `INSERT INTO music_playlist_entries (id, playlist_id, file_id, position) VALUES (?, ?, ?, ?)`, ids.NewULID(), playlistID, fid, i+1); err != nil {
			return err
		}
	}
	return nil
}

// CreatePlaylist creates a playlist.
func (s *State) CreatePlaylist(ctx context.Context, serverUserID, name, comment string, public bool, fileIDs []string) (*Playlist, []string, error) {
	if err := s.requireNamed(serverUserID); err != nil {
		return nil, nil, err
	}
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 200 {
		return nil, nil, apierr.New("subsonic_parameter", "Playlist names must be 1-200 characters.", http.StatusBadRequest, nil)
	}
	if len(comment) > 2000 {
		comment = comment[:2000]
	}
	if err := s.validateFileIDs(ctx, s.svc.db, fileIDs); err != nil {
		return nil, nil, err
	}
	id := ids.NewULID()
	now := s.now()
	err := s.svc.db.Tx(ctx, func(tx *db.Raw) error {
		if _, err := tx.Exec(ctx, `INSERT INTO music_playlists (id, server_user_id, name, comment, public, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`, id, serverUserID, name, comment, boolInt(public), now, now); err != nil {
			return err
		}
		return s.writeEntries(ctx, tx, id, fileIDs)
	})
	if err != nil {
		return nil, nil, err
	}
	return s.GetPlaylist(ctx, serverUserID, id)
}

// PlaylistPatch updates a playlist.
type PlaylistPatch struct {
	Name            *string
	Comment         *string
	Public          *bool
	AddFileIDs      []string
	RemoveFileIDs   []string
	RemoveIndices   []int
	ReplaceFileIDs  []string
	ReplaceProvided bool
}

// UpdatePlaylist updates a playlist.
func (s *State) UpdatePlaylist(ctx context.Context, serverUserID, playlistID string, patch PlaylistPatch) (*Playlist, []string, error) {
	if err := s.requireNamed(serverUserID); err != nil {
		return nil, nil, err
	}
	var ownerID string
	err := s.svc.db.QueryRow(ctx, `SELECT server_user_id FROM music_playlists WHERE id = ?`, playlistID).Scan(&ownerID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, apierr.New("subsonic_not_found", "Playlist not found", http.StatusNotFound, nil)
	}
	if err != nil {
		return nil, nil, err
	}
	if ownerID != serverUserID {
		return nil, nil, apierr.New("subsonic_forbidden", "Only the owner can change this playlist.", http.StatusForbidden, nil)
	}
	_, currentIDs, err := s.GetPlaylist(ctx, serverUserID, playlistID)
	if err != nil {
		return nil, nil, err
	}
	fileIDs := append([]string{}, currentIDs...)
	if patch.ReplaceProvided {
		if err := s.validateFileIDs(ctx, s.svc.db, patch.ReplaceFileIDs); err != nil {
			return nil, nil, err
		}
		fileIDs = append([]string{}, patch.ReplaceFileIDs...)
	}
	if len(patch.RemoveIndices) > 0 {
		removeSet := map[int]bool{}
		for _, idx := range patch.RemoveIndices {
			if idx < 0 || idx >= len(fileIDs) {
				return nil, nil, apierr.New("subsonic_parameter", "Playlist index out of range.", http.StatusBadRequest, nil)
			}
			removeSet[idx] = true
		}
		var kept []string
		for i, fid := range fileIDs {
			if !removeSet[i] {
				kept = append(kept, fid)
			}
		}
		fileIDs = kept
	}
	if len(patch.RemoveFileIDs) > 0 {
		removeSet := map[string]bool{}
		for _, fid := range patch.RemoveFileIDs {
			removeSet[fid] = true
		}
		var kept []string
		for _, fid := range fileIDs {
			if !removeSet[fid] {
				kept = append(kept, fid)
			}
		}
		fileIDs = kept
	}
	if len(patch.AddFileIDs) > 0 {
		if err := s.validateFileIDs(ctx, s.svc.db, patch.AddFileIDs); err != nil {
			return nil, nil, err
		}
		fileIDs = append(fileIDs, patch.AddFileIDs...)
	}
	if len(fileIDs) > 500 {
		return nil, nil, apierr.New("subsonic_parameter", "Playlists are limited to 500 entries.", http.StatusBadRequest, nil)
	}
	var updates []string
	var params []any
	if patch.Name != nil {
		name := strings.TrimSpace(*patch.Name)
		if name == "" || len(name) > 200 {
			return nil, nil, apierr.New("subsonic_parameter", "Playlist names must be 1-200 characters.", http.StatusBadRequest, nil)
		}
		updates = append(updates, "name = ?")
		params = append(params, name)
	}
	if patch.Comment != nil {
		comment := *patch.Comment
		if len(comment) > 2000 {
			comment = comment[:2000]
		}
		updates = append(updates, "comment = ?")
		params = append(params, comment)
	}
	if patch.Public != nil {
		updates = append(updates, "public = ?")
		params = append(params, boolInt(*patch.Public))
	}
	updates = append(updates, "updated_at = ?")
	params = append(params, s.now(), playlistID)
	err = s.svc.db.Tx(ctx, func(tx *db.Raw) error {
		if _, err := tx.Exec(ctx, `UPDATE music_playlists SET `+strings.Join(updates, ", ")+` WHERE id = ?`, params...); err != nil {
			return err
		}
		return s.writeEntries(ctx, tx, playlistID, fileIDs)
	})
	if err != nil {
		return nil, nil, err
	}
	return s.GetPlaylist(ctx, serverUserID, playlistID)
}

// DeletePlaylist deletes a playlist.
func (s *State) DeletePlaylist(ctx context.Context, serverUserID, playlistID string) error {
	if err := s.requireNamed(serverUserID); err != nil {
		return err
	}
	var ownerID string
	err := s.svc.db.QueryRow(ctx, `SELECT server_user_id FROM music_playlists WHERE id = ?`, playlistID).Scan(&ownerID)
	if errors.Is(err, sql.ErrNoRows) {
		return apierr.New("subsonic_not_found", "Playlist not found", http.StatusNotFound, nil)
	}
	if err != nil {
		return err
	}
	if ownerID != serverUserID {
		return apierr.New("subsonic_forbidden", "Only the owner can change this playlist.", http.StatusForbidden, nil)
	}
	return s.svc.db.Tx(ctx, func(tx *db.Raw) error {
		if _, err := tx.Exec(ctx, `DELETE FROM music_playlist_entries WHERE playlist_id = ?`, playlistID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM music_playlists WHERE id = ?`, playlistID)
		return err
	})
}
