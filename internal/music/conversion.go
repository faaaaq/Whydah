package music

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/settings"
)

// ConversionJobView mirrors ConversionJobView.
type ConversionJobView struct {
	ID           string  `json:"id"`
	FileID       string  `json:"fileId"`
	Kind         string  `json:"kind"`
	ProfileKey   string  `json:"profileKey"`
	State        string  `json:"state"`
	Progress     int     `json:"progress"`
	Attempts     int     `json:"attempts"`
	Error        string  `json:"error"`
	Message      string  `json:"message"`
	OutputFileID *string `json:"outputFileId"`
	CreatedAt    int64   `json:"createdAt"`
	UpdatedAt    int64   `json:"updatedAt"`
}

func mapConversionJob(row map[string]any) ConversionJobView {
	state := valString(row, "state")
	if state == "" {
		state = "queued"
	}
	kind := valString(row, "kind")
	if kind == "" {
		kind = "library"
	}
	return ConversionJobView{
		ID: valString(row, "id"), FileID: valString(row, "file_id"), Kind: kind, ProfileKey: valString(row, "profile_key"),
		State: state, Progress: rowInt(row, "progress"), Attempts: rowInt(row, "attempts"),
		Error: valString(row, "error"), Message: valString(row, "message"), OutputFileID: nullableString(row, "output_file_id"),
		CreatedAt: anyInt64(row["created_at"]), UpdatedAt: anyInt64(row["updated_at"]),
	}
}

// ConversionService mirrors MusicConversionService.
type ConversionService struct {
	DB          *db.Raw
	Logger      *slog.Logger
	Library     *MusicLibrary
	Profiles    *ProfileStore
	Streaming   *StreamingService
	Settings    *settings.Store
	FFprobePath string
	FFmpegPath  string
}

// NewConversionService creates a conversion service.
func NewConversionService(raw *db.Raw, logger *slog.Logger, library *MusicLibrary, profiles *ProfileStore, streaming *StreamingService, store *settings.Store, ffprobePath, ffmpegPath string) *ConversionService {
	return &ConversionService{
		DB: raw, Logger: logger, Library: library, Profiles: profiles, Streaming: streaming,
		Settings: store, FFprobePath: ffprobePath, FFmpegPath: ffmpegPath,
	}
}

// Enqueue mirrors MusicConversionService.enqueue.
func (s *ConversionService) Enqueue(ctx context.Context, fileID, profileKey, kind string) (ConversionJobView, bool, error) {
	if kind == "" {
		kind = "library"
	}
	file, err := s.Library.GetFile(ctx, fileID)
	if err != nil {
		return ConversionJobView{}, false, err
	}
	if file == nil {
		return ConversionJobView{}, false, apierr.New("music_file_not_found", "Music file not found", 404, nil)
	}
	profile, err := s.Profiles.Find(ctx, profileKey)
	if err != nil {
		return ConversionJobView{}, false, err
	}
	if profile == nil {
		return ConversionJobView{}, false, apierr.New("music_profile_not_found", "Quality profile not found", 404, nil)
	}
	if profile.Codec == CodecOriginal {
		return ConversionJobView{}, false, apierr.New("music_nothing_to_do", "The original profile does not convert files.", 400, nil)
	}
	active, err := queryMapOne(ctx, s.DB,
		`SELECT * FROM music_conversion_jobs WHERE kind = ? AND file_id = ? AND profile_key = ? AND state IN ('queued','processing') LIMIT 1`,
		kind, fileID, profile.Key)
	if err != nil {
		return ConversionJobView{}, false, err
	}
	if active != nil {
		return mapConversionJob(active), true, nil
	}
	id := ids.NewULID()
	now := nowMs()
	if _, err := s.DB.Exec(ctx,
		`INSERT INTO music_conversion_jobs (id, file_id, kind, profile_key, state, progress, attempts, next_run, lease_until, error, message, created_at, updated_at)
		 VALUES (?, ?, ?, ?, 'queued', 0, 0, 0, 0, '', '', ?, ?)`,
		id, fileID, kind, profile.Key, now, now); err != nil {
		return ConversionJobView{}, false, err
	}
	row, err := queryMapOne(ctx, s.DB, `SELECT * FROM music_conversion_jobs WHERE id = ?`, id)
	if err != nil || row == nil {
		return ConversionJobView{}, false, err
	}
	return mapConversionJob(row), false, nil
}

// ListJobs mirrors listJobs.
func (s *ConversionService) ListJobs(ctx context.Context, page, limit int) (map[string]any, error) {
	if limit <= 0 {
		limit = 25
	}
	if limit > 100 {
		limit = 100
	}
	if page < 1 {
		page = 1
	}
	offset := (page - 1) * limit
	totalRow, err := queryMapOne(ctx, s.DB, `SELECT COUNT(*) AS n FROM music_conversion_jobs`)
	if err != nil {
		return nil, err
	}
	rows, err := queryMaps(ctx, s.DB, `SELECT * FROM music_conversion_jobs ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, err
	}
	items := make([]ConversionJobView, 0, len(rows))
	for _, row := range rows {
		items = append(items, mapConversionJob(row))
	}
	total := 0
	if totalRow != nil {
		total = rowInt(totalRow, "n")
	}
	return map[string]any{"items": items, "total": total}, nil
}

// Cancel mirrors cancel.
func (s *ConversionService) Cancel(ctx context.Context, id string) (ConversionJobView, error) {
	row, err := queryMapOne(ctx, s.DB, `SELECT * FROM music_conversion_jobs WHERE id = ?`, id)
	if err != nil {
		return ConversionJobView{}, err
	}
	if row == nil {
		return ConversionJobView{}, apierr.New("music_conversion_not_found", "Conversion job not found", 404, nil)
	}
	state := valString(row, "state")
	if state != "queued" && state != "processing" && state != "failed" {
		return ConversionJobView{}, apierr.New("music_conversion_state", "This conversion job cannot be cancelled.", 409, nil)
	}
	if _, err := s.DB.Exec(ctx, `UPDATE music_conversion_jobs SET state = 'cancelled', updated_at = ? WHERE id = ?`, nowMs(), id); err != nil {
		return ConversionJobView{}, err
	}
	updated, err := queryMapOne(ctx, s.DB, `SELECT * FROM music_conversion_jobs WHERE id = ?`, id)
	if err != nil || updated == nil {
		return ConversionJobView{}, err
	}
	return mapConversionJob(updated), nil
}

// Retry mirrors retry.
func (s *ConversionService) Retry(ctx context.Context, id string) (ConversionJobView, error) {
	row, err := queryMapOne(ctx, s.DB, `SELECT * FROM music_conversion_jobs WHERE id = ?`, id)
	if err != nil {
		return ConversionJobView{}, err
	}
	if row == nil {
		return ConversionJobView{}, apierr.New("music_conversion_not_found", "Conversion job not found", 404, nil)
	}
	state := valString(row, "state")
	if state != "failed" && state != "cancelled" {
		return ConversionJobView{}, apierr.New("music_conversion_state", "Only failed or cancelled jobs can be retried.", 409, nil)
	}
	if _, err := s.DB.Exec(ctx, `UPDATE music_conversion_jobs SET state = 'queued', error = '', next_run = 0, lease_until = 0, updated_at = ? WHERE id = ?`, nowMs(), id); err != nil {
		return ConversionJobView{}, err
	}
	updated, err := queryMapOne(ctx, s.DB, `SELECT * FROM music_conversion_jobs WHERE id = ?`, id)
	if err != nil || updated == nil {
		return ConversionJobView{}, err
	}
	return mapConversionJob(updated), nil
}

// ProcessQueue mirrors processQueue.
func (s *ConversionService) ProcessQueue(ctx context.Context, maxJobs int) (map[string]any, error) {
	if maxJobs <= 0 {
		maxJobs = 25
	}
	processed, completed, failed := 0, 0, 0
	for processed < maxJobs {
		now := nowMs()
		next, err := queryMapOne(ctx, s.DB,
			`SELECT * FROM music_conversion_jobs
			 WHERE (state = 'queued' AND next_run <= ?)
			    OR (state = 'failed' AND attempts < 3 AND next_run <= ?)
			    OR (state = 'processing' AND lease_until < ? AND attempts < 3)
			 ORDER BY created_at ASC, id ASC LIMIT 1`, now, now, now)
		if err != nil {
			return nil, err
		}
		if next == nil {
			break
		}
		id := valString(next, "id")
		attempts := rowInt(next, "attempts") + 1
		if _, err := s.DB.Exec(ctx, `UPDATE music_conversion_jobs SET state = 'processing', attempts = ?, lease_until = ?, error = '', updated_at = ? WHERE id = ?`, attempts, now+5*60_000, now, id); err != nil {
			return nil, err
		}
		processed++
		if err := s.runJob(ctx, id); err != nil {
			failed++
			message := err.Error()
			if len(message) > 800 {
				message = message[:800]
			}
			backoff := math.Min(5*math.Pow(2, float64(attempts-1)), 300) * 1000
			_, _ = s.DB.Exec(ctx, `UPDATE music_conversion_jobs SET state = 'failed', error = ?, next_run = ?, updated_at = ? WHERE id = ?`, message, nowMs()+int64(backoff), nowMs(), id)
			if s.Logger != nil {
				s.Logger.Warn("music conversion failed", "err", err, "jobId", id)
			}
		} else {
			completed++
		}
	}
	return map[string]any{"processed": processed, "completed": completed, "failed": failed}, nil
}

func (s *ConversionService) runJob(ctx context.Context, jobID string) error {
	job, err := queryMapOne(ctx, s.DB, `SELECT * FROM music_conversion_jobs WHERE id = ?`, jobID)
	if err != nil {
		return err
	}
	if job == nil {
		return nil
	}
	file, err := s.Library.GetFile(ctx, valString(job, "file_id"))
	if err != nil {
		return err
	}
	if file == nil {
		return errors.New("The registered file no longer exists.")
	}
	profile, err := s.Profiles.Find(ctx, valString(job, "profile_key"))
	if err != nil {
		return err
	}
	if profile == nil || profile.Codec == CodecOriginal {
		_, err = s.DB.Exec(ctx, `UPDATE music_conversion_jobs SET state = 'completed', progress = 100, message = ?, updated_at = ? WHERE id = ?`, "No conversion needed.", nowMs(), jobID)
		return err
	}
	sourcePath, err := AbsoluteMusicPath(*file)
	if err != nil {
		return errors.New("The source file is missing or unreadable.")
	}
	sourceInfo, err := os.Lstat(sourcePath)
	if err != nil || !sourceInfo.Mode().IsRegular() {
		return errors.New("The source file is missing or unreadable.")
	}
	current, err := queryMapOne(ctx, s.DB, `SELECT * FROM music_conversion_jobs WHERE id = ?`, jobID)
	if err != nil {
		return err
	}
	if current != nil && valString(current, "state") == "cancelled" {
		return nil
	}
	probe, err := ProbeTags(ctx, sourcePath, ToolOptions{FFprobePath: s.FFprobePath})
	if err != nil {
		return err
	}
	decision := DecideConversion(probe.Format, probe.Bitrate, *profile)
	if !decision.Needed {
		message := decision.Reason
		state := "completed"
		errorText := ""
		if decision.Skipped != "" {
			state = "failed"
			errorText = decision.Skipped
			if decision.Skipped == "lossless_required" {
				message = "Skipped: the source is lossy and this profile requires lossless."
			}
		}
		_, err = s.DB.Exec(ctx, `UPDATE music_conversion_jobs SET state = ?, progress = 100, message = ?, error = ?, updated_at = ? WHERE id = ?`, state, message, errorText, nowMs(), jobID)
		return err
	}
	ext := ProfileFileExtension(*profile)
	dir := filepath.Dir(sourcePath)
	sourceExt := extOfPath(sourcePath)
	base := strings.TrimSuffix(filepath.Base(sourcePath), sourceExt)
	relativeDir := filepath.ToSlash(filepath.Dir(filepath.FromSlash(file.RelativePath)))
	if relativeDir == "." {
		relativeDir = ""
	}
	destinationBase := base
	if !strings.HasSuffix(base, " ["+profile.Key+"]") {
		destinationBase = base + " [" + profile.Key + "]"
	}
	prefixDir := ""
	if relativeDir != "" {
		prefixDir = relativeDir + "/"
	}
	destinationRelative := prefixDir + destinationBase + ext
	destinationAbsolute := filepath.Join(dir, destinationBase+ext)
	counter := 2
	for {
		if _, err := os.Lstat(destinationAbsolute); err != nil {
			break
		}
		destinationBase = fmt.Sprintf("%s [%s] (%d)", base, profile.Key, counter)
		destinationRelative = prefixDir + destinationBase + ext
		destinationAbsolute = filepath.Join(dir, destinationBase+ext)
		if counter > 99 {
			return errors.New("Could not find a free destination filename for the converted file.")
		}
		counter++
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	randBytes := make([]byte, 8)
	_, _ = rand.Read(randBytes)
	stagePath := filepath.Join(dir, ".whydah-music-conv-"+hex.EncodeToString(randBytes)+ext)
	_, _ = s.DB.Exec(ctx, `UPDATE music_conversion_jobs SET progress = 25, message = ?, updated_at = ? WHERE id = ?`, "Converting to "+profile.Name+".", nowMs(), jobID)
	defer os.Remove(stagePath)
	if err := s.Streaming.ConvertToFile(ctx, sourcePath, stagePath, *profile); err != nil {
		return err
	}
	stageProbe, err := ProbeTags(ctx, stagePath, ToolOptions{FFprobePath: s.FFprobePath})
	if err != nil {
		return err
	}
	stageInfo, err := os.Lstat(stagePath)
	if err != nil {
		return err
	}
	if stageInfo.Size() <= 0 {
		return errors.New("The converted file is empty.")
	}
	if err := publishExclusive(stagePath, destinationAbsolute); err != nil {
		return err
	}
	destBytes, err := os.ReadFile(destinationAbsolute)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(destBytes)
	variant, err := s.Library.RegisterFile(ctx, RegisterFileInput{
		ArtistID: file.ArtistID, AlbumID: file.AlbumID, TrackID: file.TrackID,
		Root: file.Root, RelativePath: destinationRelative, SizeBytes: int64(len(destBytes)),
		Sha256: hex.EncodeToString(sum[:]), Tags: stageProbe, Origin: "conversion",
		SourceName: filepath.Base(sourcePath), VariantRole: "variant", VariantProfile: profile.Key,
	}, true)
	if err != nil {
		return err
	}
	message := "Converted to " + profile.Name + "."
	if s.Settings != nil && !boolValue(profile.KeepOriginal) {
		loaded, err := s.Settings.Load(ctx, false)
		if err == nil && loaded.Music.OriginalRetention == "delete" {
			variantInfo, statErr := os.Lstat(destinationAbsolute)
			if statErr == nil && variantInfo.Size() > 0 {
				_, _ = s.DB.Exec(ctx, `UPDATE music_files SET variant_role = 'primary' WHERE id = ?`, variant.ID)
				_, _ = s.DB.Exec(ctx, `DELETE FROM music_files WHERE id = ?`, file.ID)
				_ = os.Remove(sourcePath)
				message = "Converted to " + profile.Name + "; the original was removed."
			}
		}
	}
	_, err = s.DB.Exec(ctx, `UPDATE music_conversion_jobs SET state = 'completed', progress = 100, message = ?, output_file_id = ?, updated_at = ? WHERE id = ?`, message, variant.ID, nowMs(), jobID)
	return err
}

func boolValue(v *bool) bool { return v != nil && *v }

func publishExclusive(sourcePath, destination string) error {
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		return err
	}
	if err := os.Link(sourcePath, destination); err == nil {
		return nil
	} else if errors.Is(err, os.ErrExist) {
		return errors.New("The destination already exists. Nothing was overwritten.")
	}
	data, err := os.ReadFile(sourcePath)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return errors.New("The destination already exists. Nothing was overwritten.")
		}
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	_ = file.Sync()
	return file.Close()
}

// OptimizePreviewInput mirrors optimizePreview input.
type OptimizePreviewInput struct {
	FileIDs    []string
	ProfileKey string
	All        bool
}

// OptimizePreview mirrors optimizePreview.
func (s *ConversionService) OptimizePreview(ctx context.Context, input OptimizePreviewInput) (map[string]any, error) {
	profile, err := s.Profiles.Find(ctx, input.ProfileKey)
	if err != nil {
		return nil, err
	}
	if profile == nil || profile.Codec == CodecOriginal {
		return nil, apierr.New("music_profile_invalid", "Choose a converting quality profile.", 400, nil)
	}
	type optFile struct {
		id, relativePath, format, variantRole string
		bitrate                               int
		sizeBytes, durationMs                 int64
	}
	files := []optFile{}
	if len(input.FileIDs) > 0 {
		capped := input.FileIDs
		if len(capped) > 500 {
			capped = capped[:500]
		}
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(capped)), ",")
		args := make([]any, len(capped))
		for i, id := range capped {
			args[i] = id
		}
		rows, err := queryMaps(ctx, s.DB, `SELECT * FROM music_files WHERE id IN (`+placeholders+`)`, args...)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			file := mapFile(row)
			files = append(files, optFile{id: file.ID, relativePath: file.RelativePath, format: file.Format, bitrate: file.Bitrate, sizeBytes: file.SizeBytes, durationMs: file.DurationMs, variantRole: file.VariantRole})
		}
	} else {
		rows, err := queryMaps(ctx, s.DB, `SELECT * FROM music_files WHERE variant_role = 'primary' ORDER BY relative_path ASC LIMIT 1000`)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			file := mapFile(row)
			files = append(files, optFile{id: file.ID, relativePath: file.RelativePath, format: file.Format, bitrate: file.Bitrate, sizeBytes: file.SizeBytes, durationMs: file.DurationMs, variantRole: file.VariantRole})
		}
	}
	entries := make([]map[string]any, 0, len(files))
	eligible := 0
	for _, file := range files {
		decision := DecideConversion(file.format, file.bitrate, *profile)
		estimatedBytes := int64(0)
		if profile.Codec == CodecFLAC {
			estimatedBytes = file.sizeBytes
		} else {
			estimatedBytes = int64(math.Max(1024, math.Round(float64(file.durationMs)/1000*float64(maxInt(1, profile.BitrateKbps))*125)))
		}
		isEligible := decision.Needed && file.variantRole != "variant"
		if isEligible {
			eligible++
		}
		entries = append(entries, map[string]any{
			"fileId": file.id, "path": file.relativePath, "format": file.format, "bitrate": file.bitrate,
			"eligible": isEligible, "reason": decision.Reason, "estimatedBytes": estimatedBytes,
		})
	}
	return map[string]any{"profile": profile, "entries": entries, "eligible": eligible}, nil
}

// OptimizeApply mirrors optimizeApply.
func (s *ConversionService) OptimizeApply(ctx context.Context, input OptimizePreviewInput) (map[string]any, error) {
	preview, err := s.OptimizePreview(ctx, input)
	if err != nil {
		return nil, err
	}
	profile := preview["profile"].(*MusicQualityProfile)
	entries := preview["entries"].([]map[string]any)
	queued := 0
	count := 0
	for _, entry := range entries {
		if eligible, _ := entry["eligible"].(bool); !eligible {
			continue
		}
		if count >= 500 {
			break
		}
		count++
		fileID, _ := entry["fileId"].(string)
		_, deduplicated, err := s.Enqueue(ctx, fileID, profile.Key, "library")
		if err != nil {
			if s.Logger != nil {
				s.Logger.Warn("could not enqueue library conversion", "err", err, "fileId", fileID)
			}
			continue
		}
		if !deduplicated {
			queued++
		}
	}
	return map[string]any{"queued": queued}, nil
}

var _ = strconv.Itoa
var _ = time.Second
