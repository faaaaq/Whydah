package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/auth"
	"github.com/faaaaq/whydah/internal/catalog"
	"github.com/faaaaq/whydah/internal/ids"
)

func (s *Server) catalogService() *catalog.Service {
	if s.catalogSvc != nil {
		return s.catalogSvc
	}
	return catalog.NewService(s.db)
}

func nullableIntField(body map[string]any, field string, minValue, maxValue int) (*int, error) {
	value, ok := body[field]
	if !ok || value == nil {
		return nil, nil
	}
	parsed, err := optionalInt(body, field, minValue, maxValue)
	if err != nil {
		return nil, err
	}
	return parsed, nil
}

func nullableFloatField(body map[string]any, field string) (*float64, error) {
	value, ok := body[field]
	if !ok || value == nil {
		return nil, nil
	}
	switch v := value.(type) {
	case float64:
		return &v, nil
	case json.Number:
		parsed, err := strconv.ParseFloat(v.String(), 64)
		if err != nil {
			return nil, validationError(field, "Invalid input: expected number")
		}
		return &parsed, nil
	case int:
		f := float64(v)
		return &f, nil
	default:
		return nil, validationError(field, "Invalid input: expected number, received "+jsonTypeName(value))
	}
}

func nullableStringField(body map[string]any, field string) (*string, error) {
	value, ok := body[field]
	if !ok || value == nil {
		return nil, nil
	}
	str, ok := value.(string)
	if !ok {
		return nil, validationError(field, "Invalid input: expected string, received "+jsonTypeName(value))
	}
	return &str, nil
}

type rootCapabilities struct {
	CheckedAt  int64   `json:"checkedAt"`
	Exists     bool    `json:"exists"`
	Readable   bool    `json:"readable"`
	Writable   bool    `json:"writable"`
	Executable bool    `json:"executable"`
	Hardlink   bool    `json:"hardlink"`
	Rename     bool    `json:"rename"`
	Symlink    bool    `json:"symlink"`
	Error      *string `json:"error,omitempty"`
}

func probeRootCapabilities(path string) rootCapabilities {
	result := rootCapabilities{CheckedAt: time.Now().UnixMilli()}
	info, err := os.Stat(path)
	if err != nil {
		message := err.Error()
		result.Error = &message
		return result
	}
	result.Exists = true
	if !info.IsDir() {
		message := "Path is not a directory"
		result.Error = &message
		return result
	}
	probe := filepath.Join(path, ".whydah-probe-access")
	if _, err := os.Stat(probe); err == nil {
		// Stale probe file; try reading the directory instead.
		result.Readable = true
	} else {
		entries, err := os.ReadDir(path)
		result.Readable = err == nil
		_ = entries
	}
	result.Writable = canWriteDir(path)
	// Executable/traversable approximates readable on all platforms here.
	result.Executable = result.Readable
	if !result.Writable || !result.Executable {
		message := "Folder is not writable and traversable by the Whydah user"
		result.Error = &message
		return result
	}
	dir, err := os.MkdirTemp(path, ".whydah-probe-")
	if err != nil {
		message := err.Error()
		result.Error = &message
		return result
	}
	defer os.RemoveAll(dir)
	first := filepath.Join(dir, "a")
	second := filepath.Join(dir, "b")
	third := filepath.Join(dir, "c")
	linkPath := filepath.Join(dir, "d")
	if err := os.WriteFile(first, []byte("whydah"), 0o644); err != nil {
		return result
	}
	if err := os.Link(first, second); err == nil {
		result.Hardlink = true
	}
	if err := os.Rename(first, third); err == nil {
		result.Rename = true
	}
	if err := os.Symlink(third, linkPath); err == nil {
		result.Symlink = true
	}
	return result
}

func canWriteDir(path string) bool {
	probe, err := os.CreateTemp(path, ".whydah-probe-")
	if err != nil {
		return false
	}
	name := probe.Name()
	_ = probe.Close()
	_ = os.Remove(name)
	return true
}

func (s *Server) handleListRootFolders(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	roots, err := s.catalogService().RootFolders(r.Context())
	if err != nil {
		return err
	}
	out := []catalog.RootFolder{}
	for _, root := range roots {
		if root.Category == "anime" && !s.modules.KindEnabled("anime") {
			continue
		}
		out = append(out, root)
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *Server) handleSaveRootFolder(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	pathValue, err := requireString(body, "path", 1, 0)
	if err != nil {
		return err
	}
	category := "mixed"
	if value, err := optionalEnum(body, "category", []string{"movies", "series", "anime", "mixed"}); err != nil {
		return err
	} else if value != nil {
		category = *value
	}
	if category == "anime" && !s.modules.KindEnabled("anime") {
		return apierr.BadRequest("The anime module is not enabled in this deployment", nil)
	}
	freeMin, err := nullableFloatField(body, "freeSpaceMinGb")
	if err != nil {
		return err
	}
	quota, err := nullableFloatField(body, "quotaGb")
	if err != nil {
		return err
	}
	preset, err := nullableStringField(body, "namingPreset")
	if err != nil {
		return err
	}
	idValue, err := nullableStringField(body, "id")
	if err != nil {
		return err
	}
	savedID, err := s.catalogService().SaveRootFolder(r.Context(), catalog.SaveRootFolderInput{
		ID: idValue, Path: pathValue, Category: category,
		FreeSpaceMinGb: freeMin, QuotaGb: quota, NamingPreset: preset,
	})
	if err != nil {
		return err
	}
	caps := probeRootCapabilities(strings.TrimSpace(pathValue))
	if err := s.catalogService().SaveRootCapabilities(r.Context(), savedID, caps); err != nil {
		return err
	}
	// Return saved folder with capabilities, re-reading the row.
	roots, err := s.catalogService().RootFolders(r.Context())
	if err != nil {
		return err
	}
	for _, root := range roots {
		if root.ID == savedID {
			writeJSON(w, http.StatusOK, map[string]any{
				"id": root.ID, "path": root.Path, "category": root.Category,
				"freeSpaceMinGb": root.FreeSpaceMinGb, "quotaGb": root.QuotaGb,
				"namingPreset": root.NamingPreset, "capabilities": caps,
			})
			return nil
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": savedID, "capabilities": caps})
	return nil
}

func (s *Server) handleDeleteRootFolder(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	if err := s.catalogService().DeleteRootFolder(r.Context(), r.PathValue("id")); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleListQualities(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	defs, err := s.catalogService().QualityDefinitions(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, defs)
	return nil
}

func (s *Server) handlePatchQuality(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		return validationError("id", "Invalid input: expected number")
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	minSize, err := nullableIntField(body, "minSizeMb", -1<<30, 1<<30)
	if err != nil {
		return err
	}
	maxSize, err := nullableIntField(body, "maxSizeMb", -1<<30, 1<<30)
	if err != nil {
		return err
	}
	if err := s.catalogService().SaveQualityDefinition(r.Context(), id, minSize, maxSize); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleListQualityProfiles(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	profiles, err := s.catalogService().QualityProfiles(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, profiles)
	return nil
}

func (s *Server) handleSaveQualityProfile(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	name, err := requireString(body, "name", 1, 0)
	if err != nil {
		return err
	}
	var items []int
	if raw, ok := body["items"]; ok && raw != nil {
		list, ok := raw.([]any)
		if !ok {
			return validationError("items", "Invalid input: expected array")
		}
		for _, entry := range list {
			switch v := entry.(type) {
			case float64:
				items = append(items, int(v))
			case json.Number:
				parsed, err := strconv.Atoi(v.String())
				if err != nil {
					return validationError("items", "Invalid input: expected number")
				}
				items = append(items, parsed)
			default:
				return validationError("items", "Invalid input: expected number")
			}
		}
	}
	cutoff, err := nullableIntField(body, "cutoffQualityId", -1<<30, 1<<30)
	if err != nil {
		return err
	}
	upgrade, err := optionalBool(body, "upgradeAllowed")
	if err != nil {
		return err
	}
	minSize, err := nullableIntField(body, "minSizeMb", -1<<30, 1<<30)
	if err != nil {
		return err
	}
	maxSize, err := nullableIntField(body, "maxSizeMb", -1<<30, 1<<30)
	if err != nil {
		return err
	}
	scores := map[string]int{}
	if raw, ok := body["customFormatScores"]; ok && raw != nil {
		if obj, ok := raw.(map[string]any); ok {
			for key, value := range obj {
				switch v := value.(type) {
				case float64:
					scores[key] = int(v)
				case json.Number:
					parsed, _ := strconv.Atoi(v.String())
					scores[key] = parsed
				}
			}
		} else {
			return validationError("customFormatScores", "Invalid input: expected record")
		}
	}
	idValue, err := nullableStringField(body, "id")
	if err != nil {
		return err
	}
	profile, err := s.catalogService().SaveQualityProfile(r.Context(), catalog.SaveQualityProfileInput{
		ID: idValue, Name: name, Items: items, CutoffQualityID: cutoff,
		UpgradeAllowed: upgrade, MinSizeMb: minSize, MaxSizeMb: maxSize, CustomFormatScores: scores,
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, profile)
	return nil
}

func (s *Server) handleDeleteQualityProfile(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	if err := s.catalogService().DeleteQualityProfile(r.Context(), r.PathValue("id")); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleListCustomFormats(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	formats, err := s.catalogService().CustomFormats(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, formats)
	return nil
}

func (s *Server) handleSaveCustomFormat(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	name, err := requireString(body, "name", 1, 0)
	if err != nil {
		return err
	}
	includeRaw, ok := body["includeWhen"]
	if !ok || includeRaw == nil {
		return validationError("includeWhen", "Invalid input: expected record")
	}
	includeJSON, err := json.Marshal(includeRaw)
	if err != nil {
		return err
	}
	var excludeJSON json.RawMessage
	if raw, ok := body["excludeWhen"]; ok && raw != nil {
		excludeJSON, err = json.Marshal(raw)
		if err != nil {
			return err
		}
	}
	score := 0
	if parsed, err := optionalInt(body, "scoreDefault", -1<<30, 1<<30); err != nil {
		return err
	} else if parsed != nil {
		score = *parsed
	}
	idValue, err := nullableStringField(body, "id")
	if err != nil {
		return err
	}
	format, err := s.catalogService().SaveCustomFormat(r.Context(), catalog.SaveCustomFormatInput{
		ID: idValue, Name: name, IncludeWhen: includeJSON, ExcludeWhen: excludeJSON, ScoreDefault: score,
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, format)
	return nil
}

func (s *Server) handleDeleteCustomFormat(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	if err := s.catalogService().DeleteCustomFormat(r.Context(), r.PathValue("id")); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleListReleaseProfiles(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	profiles, err := s.catalogService().ReleaseProfiles(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, profiles)
	return nil
}

func (s *Server) handleSaveReleaseProfile(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	if _, err := requireString(body, "name", 1, 0); err != nil {
		return err
	}
	id, err := s.catalogService().SaveReleaseProfile(r.Context(), body)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id})
	return nil
}

func (s *Server) handleDeleteReleaseProfile(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	if err := s.catalogService().DeleteReleaseProfile(r.Context(), r.PathValue("id")); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleListSeedingPolicies(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	policies, err := s.catalogService().SeedingPolicies(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, policies)
	return nil
}

func (s *Server) handleSaveSeedingPolicy(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	name, err := requireString(body, "name", 1, 0)
	if err != nil {
		return err
	}
	enabled := true
	if value, err := optionalBool(body, "enabled"); err != nil {
		return err
	} else if value != nil {
		enabled = *value
	}
	appliesTo, err := requireString(body, "appliesTo", 0, 0)
	if err != nil {
		return err
	}
	for _, allowed := range []string{"any", "public", "private", "category", "tracker", "torrent"} {
		if appliesTo == allowed {
			goto appliesOK
		}
	}
	return validationError("appliesTo", `Invalid option: expected one of ["any","public","private","category","tracker","torrent"]`)
appliesOK:
	action, err := requireString(body, "action", 0, 0)
	if err != nil {
		return err
	}
	for _, allowed := range []string{"pause", "stop", "remove", "keep"} {
		if action == allowed {
			goto actionOK
		}
	}
	return validationError("action", `Invalid option: expected one of ["pause","stop","remove","keep"]`)
actionOK:
	priority := 10
	if parsed, err := optionalInt(body, "priority", -1<<30, 1<<30); err != nil {
		return err
	} else if parsed != nil {
		priority = *parsed
	}
	var matchValue, conditionsValue any
	if raw, ok := body["match"]; ok && raw != nil {
		matchValue = raw
	}
	if raw, ok := body["conditions"]; ok && raw != nil {
		conditionsValue = raw
	}
	id := ids.NewULID()
	if value, err := nullableStringField(body, "id"); err != nil {
		return err
	} else if value != nil && *value != "" {
		id = *value
	}
	matchJSON, _ := marshalNullableJSON(matchValue)
	conditionsJSON, _ := marshalNullableJSON(conditionsValue)
	if _, err := s.db.Exec(r.Context(),
		`INSERT INTO seeding_policies (id, name, applies_to, match, conditions, action, priority, enabled) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET name = excluded.name, applies_to = excluded.applies_to, match = excluded.match, conditions = excluded.conditions,
		   action = excluded.action, priority = excluded.priority, enabled = excluded.enabled`,
		id, name, appliesTo, matchJSON, conditionsJSON, action, priority, boolIntForConfig(enabled)); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id})
	return nil
}

func marshalNullableJSON(value any) (any, error) {
	if value == nil {
		return nil, nil
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return string(encoded), nil
}

func boolIntForConfig(v bool) int {
	if v {
		return 1
	}
	return 0
}

func (s *Server) handleDeleteSeedingPolicy(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	if err := s.catalogService().DeleteSeedingPolicy(r.Context(), r.PathValue("id")); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleListNamingConfigs(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	configs, err := s.catalogService().NamingConfigs(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, configs)
	return nil
}

func (s *Server) handleSaveNamingConfig(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	if _, err := requireString(body, "name", 1, 0); err != nil {
		return err
	}
	id, err := s.catalogService().SaveNamingConfig(r.Context(), body)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id})
	return nil
}

// --- transcode profiles ---

type transcodeProfile struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	VideoCodec       string `json:"videoCodec"`
	Resolution       string `json:"resolution"`
	RateControl      string `json:"rateControl"`
	VideoBitrateKbps *int64 `json:"videoBitrateKbps"`
	Quality          *int64 `json:"quality"`
	Preset           string `json:"preset"`
	AudioMode        string `json:"audioMode"`
	AudioBitrateKbps *int64 `json:"audioBitrateKbps"`
	Hardware         string `json:"hardware"`
	AssignedCount    *int64 `json:"assignedCount,omitempty"`
}

func scanTranscodeProfile(row interface{ Scan(...any) error }) (transcodeProfile, error) {
	var p transcodeProfile
	var bitrate, quality, audioBitrate, assigned sql.NullInt64
	err := row.Scan(&p.ID, &p.Name, &p.VideoCodec, &p.Resolution, &p.RateControl, &bitrate, &quality, &p.Preset, &p.AudioMode, &audioBitrate, &p.Hardware, &assigned)
	if err != nil {
		return p, err
	}
	p.VideoBitrateKbps = nullInt64Ptr(bitrate)
	p.Quality = nullInt64Ptr(quality)
	p.AudioBitrateKbps = nullInt64Ptr(audioBitrate)
	p.AssignedCount = nullInt64Ptr(assigned)
	return p, nil
}

const transcodeColumns = `tp.id, tp.name, tp.video_codec, tp.resolution, tp.rate_control, tp.video_bitrate_kbps, tp.quality, tp.preset, tp.audio_mode, tp.audio_bitrate_kbps, tp.hardware, (SELECT COUNT(*) FROM library_items li WHERE li.transcode_profile_id = tp.id)`

func (s *Server) handleListTranscodeProfiles(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	rows, err := s.db.Query(r.Context(), `SELECT `+transcodeColumns+` FROM transcode_profiles tp ORDER BY tp.name`)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []transcodeProfile{}
	for rows.Next() {
		p, err := scanTranscodeProfile(rows)
		if err != nil {
			return err
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *Server) handleSaveTranscodeProfile(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	name, err := requireString(body, "name", 1, 80)
	if err != nil {
		return err
	}
	videoCodec, err := requireString(body, "videoCodec", 0, 0)
	if err != nil {
		return err
	}
	if _, err := optionalEnum(map[string]any{"videoCodec": videoCodec}, "videoCodec", []string{"h264", "hevc", "av1"}); err != nil {
		return err
	}
	resolution, err := requireString(body, "resolution", 0, 0)
	if err != nil {
		return err
	}
	if _, err := optionalEnum(map[string]any{"resolution": resolution}, "resolution", []string{"source", "2160p", "1440p", "1080p", "720p", "480p"}); err != nil {
		return err
	}
	rateControl, err := requireString(body, "rateControl", 0, 0)
	if err != nil {
		return err
	}
	if _, err := optionalEnum(map[string]any{"rateControl": rateControl}, "rateControl", []string{"bitrate", "quality"}); err != nil {
		return err
	}
	preset, err := requireString(body, "preset", 0, 0)
	if err != nil {
		return err
	}
	if _, err := optionalEnum(map[string]any{"preset": preset}, "preset", []string{"fast", "medium", "slow"}); err != nil {
		return err
	}
	audioMode, err := requireString(body, "audioMode", 0, 0)
	if err != nil {
		return err
	}
	if _, err := optionalEnum(map[string]any{"audioMode": audioMode}, "audioMode", []string{"copy", "aac", "opus"}); err != nil {
		return err
	}
	hardware, err := requireString(body, "hardware", 0, 0)
	if err != nil {
		return err
	}
	if _, err := optionalEnum(map[string]any{"hardware": hardware}, "hardware", []string{"auto", "cpu", "nvenc", "qsv", "vaapi"}); err != nil {
		return err
	}
	bitrate, err := nullableIntField(body, "videoBitrateKbps", 100, 200000)
	if err != nil {
		return err
	}
	quality, err := nullableIntField(body, "quality", 0, 63)
	if err != nil {
		return err
	}
	audioBitrate, err := nullableIntField(body, "audioBitrateKbps", 32, 512)
	if err != nil {
		return err
	}
	// validateTranscodeProfile semantics.
	var finalBitrate, finalQuality, finalAudioBitrate any
	if rateControl == "bitrate" {
		if bitrate == nil {
			return apierr.BadRequest("Video bitrate must be between 100 and 200000 kbps", nil)
		}
		finalBitrate = *bitrate
	} else {
		maxQuality := 51
		if videoCodec == "av1" {
			maxQuality = 63
		}
		if quality == nil || *quality < 0 || *quality > maxQuality {
			return apierr.BadRequest("Quality must be between 0 and "+strconv.Itoa(maxQuality)+" for "+videoCodec, nil)
		}
		finalQuality = *quality
	}
	if audioMode != "copy" {
		if audioBitrate != nil {
			finalAudioBitrate = *audioBitrate
		} else if audioMode == "opus" {
			finalAudioBitrate = 128
		} else {
			finalAudioBitrate = 192
		}
	}
	id := ids.NewULID()
	if value, err := nullableStringField(body, "id"); err != nil {
		return err
	} else if value != nil && *value != "" {
		id = *value
	}
	now := time.Now().UnixMilli()
	if _, err := s.db.Exec(r.Context(),
		`INSERT INTO transcode_profiles (id, name, video_codec, resolution, rate_control, video_bitrate_kbps, quality, preset, audio_mode, audio_bitrate_kbps, hardware, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET name = excluded.name, video_codec = excluded.video_codec, resolution = excluded.resolution,
		   rate_control = excluded.rate_control, video_bitrate_kbps = excluded.video_bitrate_kbps, quality = excluded.quality,
		   preset = excluded.preset, audio_mode = excluded.audio_mode, audio_bitrate_kbps = excluded.audio_bitrate_kbps,
		   hardware = excluded.hardware, updated_at = excluded.updated_at`,
		id, strings.TrimSpace(name), videoCodec, resolution, rateControl, finalBitrate, finalQuality, preset, audioMode, finalAudioBitrate, hardware, now, now); err != nil {
		return err
	}
	profile, err := scanTranscodeProfile(s.db.QueryRow(r.Context(), `SELECT `+transcodeColumns+` FROM transcode_profiles tp WHERE tp.id = ?`, id))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return apierr.NotFound("Transcode profile")
		}
		return err
	}
	writeJSON(w, http.StatusOK, profile)
	return nil
}

func (s *Server) handleDeleteTranscodeProfile(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	id := r.PathValue("id")
	var existing string
	err := s.db.QueryRow(r.Context(), `SELECT id FROM transcode_profiles WHERE id = ?`, id).Scan(&existing)
	if errors.Is(err, sql.ErrNoRows) {
		return apierr.NotFound("Transcode profile")
	}
	if err != nil {
		return err
	}
	var used int64
	if err := s.db.QueryRow(r.Context(), `SELECT COUNT(*) AS n FROM library_items WHERE transcode_profile_id = ?`, id).Scan(&used); err != nil {
		return err
	}
	if used > 0 {
		return apierr.BadRequest("Profile is assigned to "+strconv.FormatInt(used, 10)+" item(s)", nil)
	}
	if _, err := s.db.Exec(r.Context(), `DELETE FROM transcode_profiles WHERE id = ?`, id); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}
