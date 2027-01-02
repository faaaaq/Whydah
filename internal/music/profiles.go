package music

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/ids"
)

// MusicCodec mirrors profiles.ts.
type MusicCodec string

// Music quality profile codes.
const (
	CodecOriginal MusicCodec = "original"
	CodecFLAC     MusicCodec = "flac"
	CodecMP3      MusicCodec = "mp3"
	CodecAAC      MusicCodec = "aac"
	CodecOpus     MusicCodec = "opus"
)

// MusicQualityProfile mirrors profiles.ts MusicQualityProfile.
type MusicQualityProfile struct {
	Key              string     `json:"key"`
	ID               string     `json:"id,omitempty"`
	Name             string     `json:"name"`
	Codec            MusicCodec `json:"codec"`
	Container        string     `json:"container"`
	BitrateKbps      int        `json:"bitrateKbps"`
	CompressionLevel *int       `json:"compressionLevel,omitempty"`
	VBR              *bool      `json:"vbr,omitempty"`
	RequireLossless  *bool      `json:"requireLossless,omitempty"`
	KeepOriginal     *bool      `json:"keepOriginal,omitempty"`
	Builtin          bool       `json:"builtin"`
}

// BuiltinMusicProfiles mirrors BUILTIN_MUSIC_PROFILES (fixed order).
var BuiltinMusicProfiles = []MusicQualityProfile{
	{Key: "original", Name: "Original", Codec: "original", Container: "source", BitrateKbps: 0, Builtin: true},
	{Key: "lossless-archive", Name: "Lossless Archive", Codec: "flac", Container: "flac", BitrateKbps: 0, CompressionLevel: intPtr(8), KeepOriginal: boolPtr(true), Builtin: true},
	{Key: "lossless-opus", Name: "Lossless Opus", Codec: "opus", Container: "opus", BitrateKbps: 128, KeepOriginal: boolPtr(true), Builtin: true},
	{Key: "opus-economy", Name: "Opus Economy", Codec: "opus", Container: "opus", BitrateKbps: 64, Builtin: true},
	{Key: "opus-balanced", Name: "Opus Balanced", Codec: "opus", Container: "opus", BitrateKbps: 96, Builtin: true},
	{Key: "opus-high", Name: "Opus High", Codec: "opus", Container: "opus", BitrateKbps: 128, Builtin: true},
	{Key: "opus-premium", Name: "Opus Premium", Codec: "opus", Container: "opus", BitrateKbps: 160, Builtin: true},
	{Key: "opus-maximum", Name: "Opus Maximum", Codec: "opus", Container: "opus", BitrateKbps: 192, Builtin: true},
	{Key: "mp3-compatible", Name: "MP3 Compatible", Codec: "mp3", Container: "mp3", BitrateKbps: 192, Builtin: true},
	{Key: "mp3-maximum", Name: "MP3 Maximum", Codec: "mp3", Container: "mp3", BitrateKbps: 320, Builtin: true},
	{Key: "aac-compatible", Name: "AAC Compatible", Codec: "aac", Container: "m4a", BitrateKbps: 128, Builtin: true},
	{Key: "aac-high", Name: "AAC High", Codec: "aac", Container: "m4a", BitrateKbps: 256, VBR: boolPtr(true), Builtin: true},
}

// MusicProfileKeys mirrors MUSIC_PROFILE_KEYS.
var MusicProfileKeys = append([]string{"original"}, func() []string {
	out := make([]string, 0, len(BuiltinMusicProfiles))
	for _, profile := range BuiltinMusicProfiles {
		out = append(out, profile.Key)
	}
	return out
}()...)

func boolPtr(v bool) *bool { return &v }

// ProfileFileExtension mirrors profileFileExtension.
func ProfileFileExtension(profile MusicQualityProfile) string {
	switch profile.Codec {
	case CodecFLAC:
		return ".flac"
	case CodecMP3:
		return ".mp3"
	case CodecAAC:
		return ".m4a"
	case CodecOpus:
		return ".opus"
	default:
		return ""
	}
}

// ProfileContentType mirrors profileContentType.
func ProfileContentType(profile MusicQualityProfile) string {
	switch profile.Codec {
	case CodecFLAC:
		return "audio/flac"
	case CodecMP3:
		return "audio/mpeg"
	case CodecAAC:
		return "audio/mp4"
	case CodecOpus:
		return "audio/ogg"
	default:
		return "application/octet-stream"
	}
}

var losslessFormats = map[string]bool{"flac": true, "wav": true, "aiff": true, "aif": true, "alac": true, "ape": true, "wv": true}

// IsLosslessFormat mirrors isLosslessFormat.
func IsLosslessFormat(format string) bool {
	return losslessFormats[strings.ToLower(format)]
}

// IsLosslessCodec mirrors isLosslessCodec.
func IsLosslessCodec(codec string) bool {
	return codec == "flac" || codec == "wav" || codec == "alac" || codec == "aiff"
}

func profileTrue(v any) bool {
	switch value := v.(type) {
	case bool:
		return value
	case int64:
		return value == 1
	case int:
		return value == 1
	case string:
		return value == "1" || value == "true"
	case nil:
		return false
	default:
		return false
	}
}

// ProfileStore mirrors MusicProfileStore.
type ProfileStore struct {
	DB *db.Raw
}

// NewProfileStore creates a ProfileStore.
func NewProfileStore(raw *db.Raw) *ProfileStore { return &ProfileStore{DB: raw} }

// CustomProfileInput mirrors CustomProfileInput.
type CustomProfileInput struct {
	Name             string
	Codec            MusicCodec
	BitrateKbps      *int
	CompressionLevel *int
	VBR              *bool
	RequireLossless  *bool
	KeepOriginal     *bool
}

func mapCustomProfile(row profileRow) MusicQualityProfile {
	container := string(row.codec)
	if row.codec == "aac" {
		container = "m4a"
	} else if row.codec == "original" {
		container = "source"
	}
	profile := MusicQualityProfile{
		Key: "custom-" + row.id, ID: row.id, Name: row.name, Codec: MusicCodec(row.codec),
		Container: container, BitrateKbps: row.bitrateKbps, CompressionLevel: row.compressionLevel,
		VBR: boolPtr(row.vbr), RequireLossless: boolPtr(row.requireLossless),
		KeepOriginal: boolPtr(row.keepOriginal), Builtin: false,
	}
	return profile
}

type profileRow struct {
	id               string
	name             string
	codec            string
	bitrateKbps      int
	compressionLevel *int
	vbr              bool
	requireLossless  bool
	keepOriginal     bool
}

func scanProfileRow(scan func(...any) error) (profileRow, error) {
	var row profileRow
	var bitrate sql.NullInt64
	var compression sql.NullInt64
	var vbr, requireLossless, keepOriginal any
	err := scan(&row.id, &row.name, &row.codec, &bitrate, &compression, &vbr, &requireLossless, &keepOriginal)
	if err != nil {
		return row, err
	}
	if bitrate.Valid {
		row.bitrateKbps = int(bitrate.Int64)
	}
	if compression.Valid {
		value := int(compression.Int64)
		row.compressionLevel = &value
	}
	row.vbr = profileTrue(vbr)
	row.requireLossless = profileTrue(requireLossless)
	row.keepOriginal = profileTrue(keepOriginal)
	return row, nil
}

// List mirrors MusicProfileStore.list.
func (s *ProfileStore) List(ctx context.Context) ([]MusicQualityProfile, error) {
	rows, err := s.DB.Query(ctx, `SELECT id, name, codec, bitrate_kbps, compression_level, vbr, require_lossless, keep_original FROM music_quality_profiles ORDER BY lower(name) ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := append([]MusicQualityProfile{}, BuiltinMusicProfiles...)
	for rows.Next() {
		row, err := scanProfileRow(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, mapCustomProfile(row))
	}
	return out, rows.Err()
}

// Find looks up a builtin or custom profile.
func (s *ProfileStore) Find(ctx context.Context, keyOrName string) (*MusicQualityProfile, error) {
	value := strings.TrimSpace(keyOrName)
	if value == "" {
		return nil, nil
	}
	lower := strings.ToLower(value)
	for i := range BuiltinMusicProfiles {
		if BuiltinMusicProfiles[i].Key == lower {
			profile := BuiltinMusicProfiles[i]
			return &profile, nil
		}
	}
	customKey := value
	if strings.HasPrefix(lower, "custom-") {
		customKey = value[len("custom-"):]
	}
	rows, err := s.DB.Query(ctx, `SELECT id, name, codec, bitrate_kbps, compression_level, vbr, require_lossless, keep_original FROM music_quality_profiles WHERE id = ? OR lower(name) = lower(?) LIMIT 1`, customKey, value)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if rows.Next() {
		row, err := scanProfileRow(rows.Scan)
		if err != nil {
			return nil, err
		}
		profile := mapCustomProfile(row)
		return &profile, nil
	}
	return nil, rows.Err()
}

// Resolve mirrors MusicProfileStore.resolve.
func (s *ProfileStore) Resolve(ctx context.Context, explicitKey, globalKey string) (MusicQualityProfile, error) {
	if explicitKey != "" {
		if profile, err := s.Find(ctx, explicitKey); err != nil {
			return MusicQualityProfile{}, err
		} else if profile != nil {
			return *profile, nil
		}
	}
	if globalKey != "" {
		if profile, err := s.Find(ctx, globalKey); err != nil {
			return MusicQualityProfile{}, err
		} else if profile != nil {
			return *profile, nil
		}
	}
	return BuiltinMusicProfiles[0], nil
}

func profileInvalid(message string) error {
	return apierr.New("music_profile_invalid", message, http.StatusBadRequest, nil)
}

func validateCustomProfile(input CustomProfileInput) error {
	name := strings.TrimSpace(input.Name)
	if name == "" || utf8.RuneCountInString(name) > 100 || strings.ContainsAny(name, "\x00\x01\x02\x03\x04\x05\x06\x07\x08\t\n\x0b\x0c\r\x0e\x0f\x10\x11\x12\x13\x14\x15\x16\x17\x18\x19\x1a\x1b\x1c\x1d\x1e\x1f\x7f") {
		return profileInvalid("Profile names must be 1–100 characters.")
	}
	validCodec := map[MusicCodec]bool{CodecOriginal: true, CodecFLAC: true, CodecMP3: true, CodecAAC: true, CodecOpus: true}
	if !validCodec[input.Codec] {
		return profileInvalid("Choose a valid codec (original, FLAC, MP3, AAC or Opus).")
	}
	for _, builtin := range BuiltinMusicProfiles {
		if strings.EqualFold(builtin.Name, name) {
			return profileInvalid("That name is reserved for a builtin profile.")
		}
	}
	switch input.Codec {
	case CodecOriginal:
		if (input.BitrateKbps != nil && *input.BitrateKbps != 0) || input.CompressionLevel != nil {
			return profileInvalid("The original profile has no bitrate or compression level.")
		}
	case CodecFLAC:
		if input.CompressionLevel != nil && (*input.CompressionLevel < 0 || *input.CompressionLevel > 8) {
			return profileInvalid("FLAC compression level must be 0–8.")
		}
	default:
		bitrate := 0
		if input.BitrateKbps != nil {
			bitrate = *input.BitrateKbps
		}
		if bitrate < 1 || bitrate > 320 {
			return profileInvalid("Lossy profiles need a bitrate between 1 and 320 kbps.")
		}
	}
	return nil
}

// Create mirrors MusicProfileStore.create (upsert by id when supplied).
func (s *ProfileStore) Create(ctx context.Context, input CustomProfileInput, id string) (MusicQualityProfile, error) {
	if err := validateCustomProfile(input); err != nil {
		return MusicQualityProfile{}, err
	}
	name := strings.TrimSpace(input.Name)
	var existingID string
	err := s.DB.QueryRow(ctx, `SELECT id FROM music_quality_profiles WHERE lower(name) = lower(?)`, name).Scan(&existingID)
	if err == nil && existingID != id {
		return MusicQualityProfile{}, apierr.New("music_profile_exists", "A custom profile with that name already exists.", http.StatusConflict, nil)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return MusicQualityProfile{}, err
	}
	if id == "" {
		id = ids.NewULID()
	}
	now := nowMs()
	var bitrate any
	if input.Codec != CodecOriginal && input.Codec != CodecFLAC && input.BitrateKbps != nil {
		bitrate = *input.BitrateKbps
	}
	var compression any
	if input.Codec == CodecFLAC {
		level := 8
		if input.CompressionLevel != nil {
			level = *input.CompressionLevel
		}
		compression = level
	}
	boolInt := func(value *bool) int {
		if value != nil && *value {
			return 1
		}
		return 0
	}
	_, err = s.DB.Exec(ctx,
		`INSERT INTO music_quality_profiles (id, name, codec, bitrate_kbps, compression_level, vbr, require_lossless, keep_original, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET name = excluded.name, codec = excluded.codec, bitrate_kbps = excluded.bitrate_kbps,
		   compression_level = excluded.compression_level, vbr = excluded.vbr, require_lossless = excluded.require_lossless,
		   keep_original = excluded.keep_original, updated_at = excluded.updated_at`,
		id, name, string(input.Codec), bitrate, compression, boolInt(input.VBR), boolInt(input.RequireLossless), boolInt(input.KeepOriginal), now, now)
	if err != nil {
		return MusicQualityProfile{}, err
	}
	profile, err := s.Find(ctx, "custom-"+id)
	if err != nil {
		return MusicQualityProfile{}, err
	}
	if profile == nil {
		return MusicQualityProfile{}, fmt.Errorf("profile create: missing %s", id)
	}
	return *profile, nil
}

// Remove mirrors MusicProfileStore.remove.
func (s *ProfileStore) Remove(ctx context.Context, key string) (bool, *string, error) {
	profile, err := s.Find(ctx, key)
	if err != nil {
		return false, nil, err
	}
	if profile == nil {
		return false, nil, nil
	}
	if profile.Builtin {
		return false, nil, apierr.New("music_profile_builtin", "Builtin profiles cannot be deleted.", http.StatusBadRequest, nil)
	}
	if _, err := s.DB.Exec(ctx, `DELETE FROM music_quality_profiles WHERE id = ?`, profile.ID); err != nil {
		return false, nil, err
	}
	id := profile.ID
	return true, &id, nil
}
