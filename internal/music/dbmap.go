package music

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/db"
)

func nowMs() int64 { return time.Now().UnixMilli() }

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func queryMaps(ctx context.Context, raw *db.Raw, query string, args ...any) ([]map[string]any, error) {
	rows, err := raw.Query(ctx, query, args...)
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
		row := make(map[string]any, len(columns))
		for i, column := range columns {
			row[column] = values[i]
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func queryMapOne(ctx context.Context, raw *db.Raw, query string, args ...any) (map[string]any, error) {
	rows, err := queryMaps(ctx, raw, query, args...)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return rows[0], nil
}

func valString(row map[string]any, key string) string {
	if row == nil {
		return ""
	}
	return anyToString(row[key])
}

func anyToString(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	case []byte:
		return string(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case int32:
		return strconv.FormatInt(int64(v), 10)
	case int:
		return strconv.Itoa(v)
	case float64:
		if v == float64(int64(v)) {
			return strconv.FormatInt(int64(v), 10)
		}
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		if v {
			return "true"
		}
		return "false"
	case time.Time:
		return strconv.FormatInt(v.UnixMilli(), 10)
	default:
		return fmt.Sprint(v)
	}
}

func anyInt64(value any) int64 {
	switch v := value.(type) {
	case nil:
		return 0
	case int64:
		return v
	case int32:
		return int64(v)
	case int:
		return int64(v)
	case float64:
		return int64(v)
	case bool:
		if v {
			return 1
		}
		return 0
	case string:
		if i, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
			return i
		}
		if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
			return int64(f)
		}
		return 0
	case []byte:
		if i, err := strconv.ParseInt(string(v), 10, 64); err == nil {
			return i
		}
		return 0
	default:
		return 0
	}
}

func anyInt(value any) int { return int(anyInt64(value)) }

func anyBool(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case bool:
		return v
	case int64:
		return v != 0
	case int32:
		return v != 0
	case int:
		return v != 0
	case float64:
		return v != 0
	case string:
		return v == "1" || strings.EqualFold(v, "true")
	case []byte:
		return string(v) == "1" || strings.EqualFold(string(v), "true")
	default:
		return false
	}
}

func rowInt(row map[string]any, key string) int   { return anyInt(row[key]) }
func rowBool(row map[string]any, key string) bool { return anyBool(row[key]) }

func nullableString(row map[string]any, key string) *string {
	value, ok := row[key]
	if !ok || value == nil {
		return nil
	}
	str := anyToString(value)
	return &str
}

func nullableInt(row map[string]any, key string) *int {
	value, ok := row[key]
	if !ok || value == nil || value == "" {
		return nil
	}
	n := anyInt(value)
	return &n
}

func nullableInt64(row map[string]any, key string) *int64 {
	value, ok := row[key]
	if !ok || value == nil || value == "" {
		return nil
	}
	n := anyInt64(value)
	return &n
}

func nullableBool(row map[string]any, key string) *bool {
	value, ok := row[key]
	if !ok || value == nil {
		return nil
	}
	b := anyBool(value)
	return &b
}

func nullStringValue(row map[string]any, key string) sql.NullString {
	value, ok := row[key]
	if !ok || value == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: anyToString(value), Valid: true}
}

func mapFile(row map[string]any) MusicFile {
	role := valString(row, "variant_role")
	if role != "archive" && role != "variant" {
		role = "primary"
	}
	origin := valString(row, "origin")
	if origin == "" {
		origin = "existing"
	}
	return MusicFile{
		ID: valString(row, "id"), ArtistID: valString(row, "artist_id"), AlbumID: valString(row, "album_id"),
		TrackID: nullableString(row, "track_id"), Root: valString(row, "root"), RelativePath: valString(row, "relative_path"),
		SizeBytes: anyInt64(row["size_bytes"]), Sha256: valString(row, "sha256"), Format: valString(row, "format"),
		Bitrate: rowInt(row, "bitrate"), SampleRate: rowInt(row, "sample_rate"), Channels: rowInt(row, "channels"),
		DurationMs: anyInt64(row["duration_ms"]), TagJSON: defaultString(valString(row, "tag_json"), "{}"),
		ImportedAt: anyInt64(row["imported_at"]), Origin: origin, SourceName: valString(row, "source_name"),
		VariantRole: role, VariantProfile: valString(row, "variant_profile"),
	}
}

func defaultString(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func mapArtist(row map[string]any) MusicArtist {
	status := "missing"
	if valString(row, "status") == "available" {
		status = "available"
	}
	return MusicArtist{
		ID: valString(row, "id"), MusicBrainzID: valString(row, "musicbrainz_id"), Name: valString(row, "name"),
		SortName: valString(row, "sort_name"), Disambiguation: valString(row, "disambiguation"),
		Country: valString(row, "country"), ArtistType: valString(row, "artist_type"),
		Overview: valString(row, "overview"), ImageURL: valString(row, "image_url"),
		Monitored: rowBool(row, "monitored"), Status: status,
		CreatedAt: anyInt64(row["created_at"]), UpdatedAt: anyInt64(row["updated_at"]),
	}
}

func parseStringArray(value any) []string {
	if value == nil {
		return nil
	}
	switch typed := value.(type) {
	case []string:
		return typed
	case string:
		if typed == "" {
			return nil
		}
		var parsed []any
		if err := json.Unmarshal([]byte(typed), &parsed); err == nil {
			out := make([]string, 0, len(parsed))
			for _, item := range parsed {
				out = append(out, anyToString(item))
			}
			return out
		}
		parts := strings.Split(typed, ",")
		out := make([]string, 0, len(parts))
		for _, part := range parts {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				out = append(out, trimmed)
			}
		}
		return out
	default:
		return nil
	}
}

func mapAlbum(row map[string]any) MusicAlbum {
	status := "missing"
	if valString(row, "status") == "available" {
		status = "available"
	}
	revision := rowInt(row, "revision")
	if revision == 0 {
		revision = 1
	}
	return MusicAlbum{
		ID: valString(row, "id"), ArtistID: valString(row, "artist_id"), MusicBrainzID: valString(row, "musicbrainz_id"),
		TidalID: valString(row, "tidal_id"), Title: valString(row, "title"), PrimaryType: valString(row, "primary_type"),
		SecondaryTypes: valString(row, "secondary_types"), Year: nullableInt(row, "year"),
		ReleaseDate: valString(row, "release_date"), CoverURL: valString(row, "cover_url"),
		Monitored: rowBool(row, "monitored"), Status: status, DownloadProfile: nullableString(row, "download_profile"),
		AllowLossless: nullableBool(row, "allow_lossless"), MinBitrate: nullableInt(row, "min_bitrate"),
		PreferredFormats: parseStringArray(row["preferred_formats"]), Revision: revision,
		CreatedAt: anyInt64(row["created_at"]), UpdatedAt: anyInt64(row["updated_at"]),
	}
}

func mapTrack(row map[string]any) MusicTrack {
	disc := rowInt(row, "disc")
	if disc == 0 {
		disc = 1
	}
	number := rowInt(row, "number")
	if number == 0 {
		number = 1
	}
	rating := rowInt(row, "rating")
	if rating < 0 {
		rating = 0
	}
	if rating > 100 {
		rating = 100
	}
	return MusicTrack{
		ID: valString(row, "id"), AlbumID: valString(row, "album_id"), MusicBrainzID: valString(row, "musicbrainz_id"),
		TidalID: valString(row, "tidal_id"), RecordingID: valString(row, "recording_id"), Disc: disc, Number: number,
		Title: valString(row, "title"), DurationMs: anyInt64(row["duration_ms"]), Rating: rating,
		CreatedAt: anyInt64(row["created_at"]), UpdatedAt: anyInt64(row["updated_at"]),
	}
}

func mapScanRow(row map[string]any) ScanRow {
	roots := []string{}
	if value := valString(row, "roots"); value != "" {
		_ = json.Unmarshal([]byte(value), &roots)
	}
	state := valString(row, "state")
	if state == "" {
		state = "scanning"
	}
	phase := valString(row, "phase")
	if phase == "" {
		phase = "queued"
	}
	return ScanRow{
		ID: valString(row, "id"), Roots: roots, State: state, FullScan: rowBool(row, "full_scan"), Phase: phase,
		ProgressTotal: rowInt(row, "progress_total"), ProgressDone: rowInt(row, "progress_done"),
		CurrentPath: valString(row, "current_path"), Message: valString(row, "message"),
		FileCount: rowInt(row, "file_count"), MatchedCount: rowInt(row, "matched_count"),
		UnresolvedCount: rowInt(row, "unresolved_count"), RegisteredCount: rowInt(row, "registered_count"),
		SkippedCount: rowInt(row, "skipped_count"), Request: valString(row, "request"),
		RequestedAt: nullableInt64(row, "requested_at"), WorkOwner: valString(row, "work_owner"),
		WorkUntil: nullableInt64(row, "work_until"), Error: valString(row, "error"),
		CreatedAt: anyInt64(row["created_at"]), UpdatedAt: anyInt64(row["updated_at"]),
	}
}

func mapScanFileRow(row map[string]any) ScanFileRow {
	state := valString(row, "state")
	if state == "" {
		state = "unresolved"
	}
	return ScanFileRow{
		ID: valString(row, "id"), ScanID: valString(row, "scan_id"), Root: valString(row, "root"),
		RelativePath: valString(row, "relative_path"), SizeBytes: anyInt64(row["size_bytes"]),
		ModifiedAt: anyInt64(row["modified_at"]), Sha256: valString(row, "sha256"), Format: valString(row, "format"),
		DurationMs: anyInt64(row["duration_ms"]), Bitrate: rowInt(row, "bitrate"), SampleRate: rowInt(row, "sample_rate"),
		Channels: rowInt(row, "channels"), TagArtist: valString(row, "tag_artist"), TagAlbumArtist: valString(row, "tag_album_artist"),
		TagAlbum: valString(row, "tag_album"), TagTitle: valString(row, "tag_title"),
		TagTrack: nullableInt(row, "tag_track"), TagDisc: nullableInt(row, "tag_disc"), TagYear: nullableInt(row, "tag_year"),
		TagMusicbrainzArtist: valString(row, "tag_musicbrainz_artist"), TagMusicbrainzAlbum: valString(row, "tag_musicbrainz_album"),
		TagMusicbrainzReleaseGroup: valString(row, "tag_musicbrainz_release_group"), TagMusicbrainzTrack: valString(row, "tag_musicbrainz_track"),
		TagMusicbrainzRecording: valString(row, "tag_musicbrainz_recording"), TagJSON: defaultString(valString(row, "tag_json"), "{}"),
		ArtistID: nullableString(row, "artist_id"), AlbumID: nullableString(row, "album_id"), TrackID: nullableString(row, "track_id"),
		Ambiguous: anyBool(row["ambiguous"]), State: state, Error: valString(row, "error"),
	}
}

// RowToScanFile mirrors rowToScanFile.
func RowToScanFile(row map[string]any) ScanFileRow { return mapScanFileRow(row) }

func dbNotFound(code, message string) error {
	return apierr.New(code, message, 404, nil)
}

var errNoRows = sql.ErrNoRows

var _ = errors.Is
