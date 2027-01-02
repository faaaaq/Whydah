package music

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/ids"
)

// AbsoluteMusicPath mirrors absoluteMusicPath.
func AbsoluteMusicPath(file MusicFile) (string, error) {
	return ResolveInsideRoot(file.Root, file.RelativePath)
}

// RegisterFileInput mirrors RegisterFileInput.
type RegisterFileInput struct {
	ArtistID       string
	AlbumID        string
	TrackID        *string
	Root           string
	RelativePath   string
	SizeBytes      int64
	Sha256         string
	Tags           TagDocument
	Origin         string
	SourceName     string
	VariantRole    string
	VariantProfile string
}

// MusicLibrary mirrors MusicLibrary.
type MusicLibrary struct {
	DB     *db.Raw
	Logger *slog.Logger
}

// NewMusicLibrary creates a library.
func NewMusicLibrary(raw *db.Raw, logger *slog.Logger) *MusicLibrary {
	return &MusicLibrary{DB: raw, Logger: logger}
}

// FindFileByPath mirrors findFileByPath.
func (l *MusicLibrary) FindFileByPath(ctx context.Context, root, relativePath string) (*MusicFile, error) {
	row, err := queryMapOne(ctx, l.DB, `SELECT * FROM music_files WHERE root = ? AND relative_path = ?`, root, relativePath)
	if err != nil || row == nil {
		return nil, err
	}
	file := mapFile(row)
	return &file, nil
}

// GetFile mirrors getFile.
func (l *MusicLibrary) GetFile(ctx context.Context, id string) (*MusicFile, error) {
	row, err := queryMapOne(ctx, l.DB, `SELECT * FROM music_files WHERE id = ?`, id)
	if err != nil || row == nil {
		return nil, err
	}
	file := mapFile(row)
	return &file, nil
}

// ListFiles mirrors listFiles.
func (l *MusicLibrary) ListFiles(ctx context.Context, query *string, albumID, artistID, trackID string, page, limit int) (map[string]any, error) {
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
	if albumID != "" {
		clauses = append(clauses, "f.album_id = ?")
		params = append(params, albumID)
	}
	if artistID != "" {
		clauses = append(clauses, "f.artist_id = ?")
		params = append(params, artistID)
	}
	if trackID != "" {
		clauses = append(clauses, "f.track_id = ?")
		params = append(params, trackID)
	}
	if query != nil {
		like := "%" + strings.ToLower(strings.TrimSpace(*query)) + "%"
		clauses = append(clauses, "(lower(f.relative_path) LIKE ? OR lower(a.name) LIKE ? OR lower(al.title) LIKE ?)")
		params = append(params, like, like, like)
	}
	where := ""
	if len(clauses) > 0 {
		where = "WHERE " + strings.Join(clauses, " AND ")
	}
	from := `FROM music_files f
	  JOIN music_artists a ON a.id = f.artist_id
	  JOIN music_albums al ON al.id = f.album_id
	  LEFT JOIN music_tracks t ON t.id = f.track_id ` + where
	totalRow, err := queryMapOne(ctx, l.DB, `SELECT COUNT(*) AS n `+from, params...)
	if err != nil {
		return nil, err
	}
	args := append(append([]any{}, params...), limit, (page-1)*limit)
	rows, err := queryMaps(ctx, l.DB,
		`SELECT f.*, a.name AS artist_name, al.title AS album_title, t.title AS track_title, t.number AS track_number, t.disc AS track_disc
		 `+from+`
		 ORDER BY lower(a.sort_name) ASC, lower(al.title) ASC, t.disc ASC, t.number ASC, f.relative_path ASC
		 LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return nil, err
	}
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		file := mapFile(row)
		item := structToMap(file)
		item["artistName"] = valString(row, "artist_name")
		item["albumTitle"] = valString(row, "album_title")
		item["trackTitle"] = valString(row, "track_title")
		if row["track_number"] == nil {
			item["trackNumber"] = nil
		} else {
			item["trackNumber"] = rowInt(row, "track_number")
		}
		if row["track_disc"] == nil {
			item["disc"] = nil
		} else {
			item["disc"] = rowInt(row, "track_disc")
		}
		items = append(items, item)
	}
	total := 0
	if totalRow != nil {
		total = rowInt(totalRow, "n")
	}
	return map[string]any{"items": items, "total": total}, nil
}

// RegisterFile mirrors registerFile.
func (l *MusicLibrary) RegisterFile(ctx context.Context, input RegisterFileInput, verifyPath bool) (MusicFile, error) {
	absolute, err := ResolveInsideRoot(input.Root, input.RelativePath)
	if err != nil {
		return MusicFile{}, apierr.New("music_file_missing", "The file is no longer readable: "+input.RelativePath, http.StatusConflict, nil)
	}
	if verifyPath {
		info, err := os.Lstat(absolute)
		if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return MusicFile{}, apierr.New("music_file_missing", "The file is no longer readable: "+input.RelativePath, http.StatusConflict, nil)
		}
		if info.Size() != input.SizeBytes {
			return MusicFile{}, apierr.New("music_file_changed", "The file changed size while importing: "+input.RelativePath, http.StatusConflict, nil)
		}
	}
	now := nowMs()
	tagJSON, _ := json.Marshal(input.Tags)
	existing, err := l.FindFileByPath(ctx, input.Root, input.RelativePath)
	if err != nil {
		return MusicFile{}, err
	}
	if existing != nil {
		variantRole := input.VariantRole
		if variantRole == "" {
			variantRole = existing.VariantRole
		}
		variantProfile := input.VariantProfile
		if variantProfile == "" {
			variantProfile = existing.VariantProfile
		}
		origin := input.Origin
		if origin == "" {
			origin = existing.Origin
		}
		if _, err := l.DB.Exec(ctx,
			`UPDATE music_files SET artist_id = ?, album_id = ?, track_id = ?, size_bytes = ?, sha256 = ?, format = ?, bitrate = ?,
			   sample_rate = ?, channels = ?, duration_ms = ?, tag_json = ?, variant_role = ?, variant_profile = ?, origin = ?
			 WHERE id = ?`,
			input.ArtistID, input.AlbumID, input.TrackID, input.SizeBytes, input.Sha256, input.Tags.Format, input.Tags.Bitrate,
			input.Tags.SampleRate, input.Tags.Channels, input.Tags.DurationMs, string(tagJSON), variantRole, variantProfile, origin, existing.ID); err != nil {
			return MusicFile{}, err
		}
		if err := l.RefreshStatuses(ctx, input.AlbumID, input.ArtistID); err != nil {
			return MusicFile{}, err
		}
		file, err := l.GetFile(ctx, existing.ID)
		if err != nil || file == nil {
			return MusicFile{}, fmt.Errorf("register file: missing row")
		}
		return *file, nil
	}
	id := ids.NewULID()
	origin := input.Origin
	if origin == "" {
		origin = "existing"
	}
	role := input.VariantRole
	if role == "" {
		role = "primary"
	}
	if _, err := l.DB.Exec(ctx,
		`INSERT INTO music_files (id, artist_id, album_id, track_id, root, relative_path, size_bytes, sha256, format, bitrate, sample_rate, channels, duration_ms, tag_json, imported_at, origin, source_name, variant_role, variant_profile)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, input.ArtistID, input.AlbumID, input.TrackID, input.Root, input.RelativePath, input.SizeBytes, input.Sha256,
		input.Tags.Format, input.Tags.Bitrate, input.Tags.SampleRate, input.Tags.Channels, input.Tags.DurationMs, string(tagJSON),
		now, origin, input.SourceName, role, input.VariantProfile); err != nil {
		return MusicFile{}, err
	}
	if err := l.RefreshStatuses(ctx, input.AlbumID, input.ArtistID); err != nil {
		return MusicFile{}, err
	}
	file, err := l.GetFile(ctx, id)
	if err != nil || file == nil {
		return MusicFile{}, fmt.Errorf("register file: missing row")
	}
	return *file, nil
}

// RefreshStatuses mirrors refreshStatuses.
func (l *MusicLibrary) RefreshStatuses(ctx context.Context, albumID, artistID string) error {
	album, err := queryMapOne(ctx, l.DB, `SELECT COUNT(*) AS n FROM music_files WHERE album_id = ? AND variant_role = 'primary'`, albumID)
	if err != nil {
		return err
	}
	albumStatus := "missing"
	if album != nil && rowInt(album, "n") > 0 {
		albumStatus = "available"
	}
	if _, err := l.DB.Exec(ctx, `UPDATE music_albums SET status = ?, updated_at = ? WHERE id = ?`, albumStatus, nowMs(), albumID); err != nil {
		return err
	}
	artist, err := queryMapOne(ctx, l.DB, `SELECT COUNT(*) AS n FROM music_files WHERE artist_id = ? AND variant_role = 'primary'`, artistID)
	if err != nil {
		return err
	}
	artistStatus := "missing"
	if artist != nil && rowInt(artist, "n") > 0 {
		artistStatus = "available"
	}
	_, err = l.DB.Exec(ctx, `UPDATE music_artists SET status = ?, updated_at = ? WHERE id = ?`, artistStatus, nowMs(), artistID)
	return err
}

// UpdateFileLocation mirrors updateFileLocation.
func (l *MusicLibrary) UpdateFileLocation(ctx context.Context, id, root, relativePath string, tags TagDocument, sha256 string, sizeBytes int64) error {
	tagJSON, _ := json.Marshal(tags)
	_, err := l.DB.Exec(ctx,
		`UPDATE music_files SET root = ?, relative_path = ?, tag_json = ?, sha256 = ?, size_bytes = ?, format = ?, bitrate = ?, duration_ms = ? WHERE id = ?`,
		root, relativePath, string(tagJSON), sha256, sizeBytes, tags.Format, tags.Bitrate, tags.DurationMs, id)
	return err
}

// UpdateFileTags mirrors updateFileTags.
func (l *MusicLibrary) UpdateFileTags(ctx context.Context, id string, tags TagDocument, sha256 string, sizeBytes int64) error {
	tagJSON, _ := json.Marshal(tags)
	_, err := l.DB.Exec(ctx,
		`UPDATE music_files SET tag_json = ?, sha256 = ?, size_bytes = ?, format = ?, bitrate = ?, duration_ms = ? WHERE id = ?`,
		string(tagJSON), sha256, sizeBytes, tags.Format, tags.Bitrate, tags.DurationMs, id)
	return err
}

// DeleteFileRow mirrors deleteFileRow.
func (l *MusicLibrary) DeleteFileRow(ctx context.Context, id string) (*MusicFile, error) {
	file, err := l.GetFile(ctx, id)
	if err != nil || file == nil {
		return nil, err
	}
	if _, err := l.DB.Exec(ctx, `DELETE FROM music_files WHERE id = ?`, id); err != nil {
		return nil, err
	}
	if err := l.RefreshStatuses(ctx, file.AlbumID, file.ArtistID); err != nil {
		return nil, err
	}
	return file, nil
}

var _ = errors.Is
