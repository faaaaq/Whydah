package music

import (
	"context"
	"net/http"
	"strings"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/ids"
)

// LibraryPlaylistSummary mirrors LibraryPlaylistSummary.
type LibraryPlaylistSummary struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Revision   int    `json:"revision"`
	TrackCount int    `json:"trackCount"`
	DurationMs int64  `json:"durationMs"`
	CreatedAt  int64  `json:"createdAt"`
	UpdatedAt  int64  `json:"updatedAt"`
}

func mapPlaylistSummary(row map[string]any) LibraryPlaylistSummary {
	revision := rowInt(row, "revision")
	if revision == 0 {
		revision = 1
	}
	return LibraryPlaylistSummary{
		ID: valString(row, "id"), Name: valString(row, "name"), Revision: revision,
		TrackCount: rowInt(row, "track_count"), DurationMs: anyInt64(row["duration_ms"]),
		CreatedAt: anyInt64(row["created_at"]), UpdatedAt: anyInt64(row["updated_at"]),
	}
}

func validatePlaylistName(name string) (string, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || len([]rune(trimmed)) > 100 || strings.ContainsAny(trimmed, "\x00\x01\x02\x03\x04\x05\x06\x07\x08\t\n\x0b\x0c\r\x0e\x0f\x10\x11\x12\x13\x14\x15\x16\x17\x18\x19\x1a\x1b\x1c\x1d\x1e\x1f\x7f") {
		return "", apierr.New("music_playlist_invalid", "Playlist names must be 1–100 characters.", http.StatusBadRequest, nil)
	}
	return trimmed, nil
}

// PlaylistService mirrors MusicPlaylistService.
type PlaylistService struct {
	DB *db.Raw
}

// NewPlaylistService creates a playlist service.
func NewPlaylistService(raw *db.Raw) *PlaylistService { return &PlaylistService{DB: raw} }

// List mirrors MusicPlaylistService.list.
func (s *PlaylistService) List(ctx context.Context) (map[string]any, error) {
	rows, err := queryMaps(ctx, s.DB,
		`SELECT p.*,
		   (SELECT COUNT(*) FROM music_library_playlist_entries e WHERE e.playlist_id = p.id) AS track_count,
		   (SELECT COALESCE(SUM(t.duration_ms), 0) FROM music_library_playlist_entries e JOIN music_tracks t ON t.id = e.track_id WHERE e.playlist_id = p.id) AS duration_ms
		 FROM music_library_playlists p ORDER BY lower(p.name) ASC, p.id ASC`)
	if err != nil {
		return nil, err
	}
	items := make([]LibraryPlaylistSummary, 0, len(rows))
	for _, row := range rows {
		items = append(items, mapPlaylistSummary(row))
	}
	return map[string]any{"items": items, "total": len(items)}, nil
}

// Get mirrors MusicPlaylistService.get.
func (s *PlaylistService) Get(ctx context.Context, id string) (map[string]any, error) {
	row, err := queryMapOne(ctx, s.DB,
		`SELECT p.*,
		   (SELECT COUNT(*) FROM music_library_playlist_entries e WHERE e.playlist_id = p.id) AS track_count,
		   (SELECT COALESCE(SUM(t.duration_ms), 0) FROM music_library_playlist_entries e JOIN music_tracks t ON t.id = e.track_id WHERE e.playlist_id = p.id) AS duration_ms
		 FROM music_library_playlists p WHERE p.id = ?`, id)
	if err != nil || row == nil {
		return nil, err
	}
	entries, err := queryMaps(ctx, s.DB,
		`SELECT e.position, t.*, al.title AS album_title, al.artist_id AS artist_id, a.name AS artist_name,
		   (SELECT f.id FROM music_files f WHERE f.track_id = t.id AND f.variant_role = 'primary' ORDER BY f.id LIMIT 1) AS file_id
		 FROM music_library_playlist_entries e
		 JOIN music_tracks t ON t.id = e.track_id
		 JOIN music_albums al ON al.id = t.album_id
		 JOIN music_artists a ON a.id = al.artist_id
		 WHERE e.playlist_id = ? ORDER BY e.position ASC`, id)
	if err != nil {
		return nil, err
	}
	summary := mapPlaylistSummary(row)
	tracks := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		rating := rowInt(entry, "rating")
		if rating < 0 {
			rating = 0
		}
		if rating > 100 {
			rating = 100
		}
		tracks = append(tracks, map[string]any{
			"id": valString(entry, "id"), "position": rowInt(entry, "position"), "title": valString(entry, "title"),
			"albumId": valString(entry, "album_id"), "albumTitle": valString(entry, "album_title"),
			"artistId": valString(entry, "artist_id"), "artistName": valString(entry, "artist_name"),
			"trackNumber": defaultInt(rowInt(entry, "number"), 1), "disc": defaultInt(rowInt(entry, "disc"), 1),
			"durationMs": anyInt64(entry["duration_ms"]), "rating": rating, "fileId": nullableString(entry, "file_id"),
		})
	}
	return map[string]any{
		"id": summary.ID, "name": summary.Name, "revision": summary.Revision, "trackCount": summary.TrackCount,
		"durationMs": summary.DurationMs, "createdAt": summary.CreatedAt, "updatedAt": summary.UpdatedAt,
		"tracks": tracks,
	}, nil
}

func defaultInt(value, fallback int) int {
	if value == 0 {
		return fallback
	}
	return value
}

func (s *PlaylistService) assertRevision(ctx context.Context, id string, revision int) (map[string]any, error) {
	row, err := queryMapOne(ctx, s.DB, `SELECT * FROM music_library_playlists WHERE id = ?`, id)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, apierr.New("music_playlist_not_found", "Playlist not found", 404, nil)
	}
	if rowInt(row, "revision") != revision {
		return nil, apierr.New("music_revision_conflict", "The playlist changed since it was loaded. Refresh and try again.", 409, nil)
	}
	return row, nil
}

func rewritePlaylistEntries(ctx context.Context, tx *db.Raw, playlistID string, trackIDs []string) error {
	if _, err := tx.Exec(ctx, `DELETE FROM music_library_playlist_entries WHERE playlist_id = ?`, playlistID); err != nil {
		return err
	}
	for i, trackID := range trackIDs {
		if _, err := tx.Exec(ctx, `INSERT INTO music_library_playlist_entries (playlist_id, track_id, position) VALUES (?, ?, ?)`, playlistID, trackID, i+1); err != nil {
			return err
		}
	}
	return nil
}

func currentPlaylistTrackIDs(ctx context.Context, raw *db.Raw, playlistID string) ([]string, error) {
	rows, err := queryMaps(ctx, raw, `SELECT track_id FROM music_library_playlist_entries WHERE playlist_id = ? ORDER BY position ASC`, playlistID)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, valString(row, "track_id"))
	}
	return out, nil
}

// Create mirrors create.
func (s *PlaylistService) Create(ctx context.Context, name, trackID string) (map[string]any, error) {
	trimmed, err := validatePlaylistName(name)
	if err != nil {
		return nil, err
	}
	id := ids.NewULID()
	now := nowMs()
	err = s.DB.Tx(ctx, func(tx *db.Raw) error {
		if _, err := tx.Exec(ctx, `INSERT INTO music_library_playlists (id, name, revision, created_at, updated_at) VALUES (?, ?, 1, ?, ?)`, id, trimmed, now, now); err != nil {
			return err
		}
		if trackID != "" {
			track, err := queryMapOne(ctx, tx, `SELECT id FROM music_tracks WHERE id = ?`, trackID)
			if err != nil {
				return err
			}
			if track == nil {
				return apierr.New("music_track_not_found", "Track not found", 404, nil)
			}
			if _, err := tx.Exec(ctx, `INSERT INTO music_library_playlist_entries (playlist_id, track_id, position) VALUES (?, ?, 1)`, id, trackID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

// Rename mirrors rename.
func (s *PlaylistService) Rename(ctx context.Context, id, name string, revision int) (map[string]any, error) {
	trimmed, err := validatePlaylistName(name)
	if err != nil {
		return nil, err
	}
	if _, err := s.assertRevision(ctx, id, revision); err != nil {
		return nil, err
	}
	if _, err := s.DB.Exec(ctx, `UPDATE music_library_playlists SET name = ?, revision = revision + 1, updated_at = ? WHERE id = ?`, trimmed, nowMs(), id); err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

// Delete mirrors delete.
func (s *PlaylistService) Delete(ctx context.Context, id string, revision int) error {
	if _, err := s.assertRevision(ctx, id, revision); err != nil {
		return err
	}
	return s.DB.Tx(ctx, func(tx *db.Raw) error {
		if _, err := tx.Exec(ctx, `DELETE FROM music_library_playlist_entries WHERE playlist_id = ?`, id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM music_library_playlists WHERE id = ?`, id)
		return err
	})
}

// AddTrack mirrors addTrack.
func (s *PlaylistService) AddTrack(ctx context.Context, id, trackID string, revision int) (map[string]any, error) {
	if _, err := s.assertRevision(ctx, id, revision); err != nil {
		return nil, err
	}
	track, err := queryMapOne(ctx, s.DB, `SELECT id FROM music_tracks WHERE id = ?`, trackID)
	if err != nil {
		return nil, err
	}
	if track == nil {
		return nil, apierr.New("music_track_not_found", "Track not found", 404, nil)
	}
	existing, err := queryMapOne(ctx, s.DB, `SELECT track_id FROM music_library_playlist_entries WHERE playlist_id = ? AND track_id = ?`, id, trackID)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		return nil, apierr.New("music_playlist_track_exists", "That track is already in the playlist.", 409, nil)
	}
	idsList, err := currentPlaylistTrackIDs(ctx, s.DB, id)
	if err != nil {
		return nil, err
	}
	if len(idsList) >= 10_000 {
		return nil, apierr.New("music_playlist_limit", "Playlists are limited to 10,000 tracks.", 400, nil)
	}
	err = s.DB.Tx(ctx, func(tx *db.Raw) error {
		if _, err := tx.Exec(ctx, `INSERT INTO music_library_playlist_entries (playlist_id, track_id, position) VALUES (?, ?, ?)`, id, trackID, len(idsList)+1); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE music_library_playlists SET revision = revision + 1, updated_at = ? WHERE id = ?`, nowMs(), id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

// RemoveTrack mirrors removeTrack.
func (s *PlaylistService) RemoveTrack(ctx context.Context, id, trackID string, revision int) (map[string]any, error) {
	if _, err := s.assertRevision(ctx, id, revision); err != nil {
		return nil, err
	}
	existing, err := queryMapOne(ctx, s.DB, `SELECT track_id FROM music_library_playlist_entries WHERE playlist_id = ? AND track_id = ?`, id, trackID)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, apierr.New("music_playlist_track_missing", "That track is not in the playlist.", 404, nil)
	}
	current, err := currentPlaylistTrackIDs(ctx, s.DB, id)
	if err != nil {
		return nil, err
	}
	next := make([]string, 0, len(current))
	for _, value := range current {
		if value != trackID {
			next = append(next, value)
		}
	}
	err = s.DB.Tx(ctx, func(tx *db.Raw) error {
		if err := rewritePlaylistEntries(ctx, tx, id, next); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE music_library_playlists SET revision = revision + 1, updated_at = ? WHERE id = ?`, nowMs(), id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

// Reorder mirrors reorder.
func (s *PlaylistService) Reorder(ctx context.Context, id string, trackIDs []string, revision int) (map[string]any, error) {
	if _, err := s.assertRevision(ctx, id, revision); err != nil {
		return nil, err
	}
	current, err := currentPlaylistTrackIDs(ctx, s.DB, id)
	if err != nil {
		return nil, err
	}
	requested := []string{}
	seen := map[string]bool{}
	for _, trackID := range trackIDs {
		if !seen[trackID] {
			seen[trackID] = true
			requested = append(requested, trackID)
		}
	}
	valid := len(requested) == len(trackIDs) && len(requested) == len(current)
	if valid {
		currentSet := map[string]bool{}
		for _, trackID := range current {
			currentSet[trackID] = true
		}
		for _, trackID := range requested {
			if !currentSet[trackID] {
				valid = false
				break
			}
		}
	}
	if !valid {
		return nil, apierr.New("music_playlist_order", "The new order must contain exactly the playlist's current tracks.", 400, nil)
	}
	err = s.DB.Tx(ctx, func(tx *db.Raw) error {
		if err := rewritePlaylistEntries(ctx, tx, id, trackIDs); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE music_library_playlists SET revision = revision + 1, updated_at = ? WHERE id = ?`, nowMs(), id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}
