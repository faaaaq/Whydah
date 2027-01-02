package music

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/ids"
)

var (
	safeNameReplace = regexp.MustCompile(`[/\\:|]`)
	safeNameRemove  = regexp.MustCompile(`[*?"<>]`)
	safeNameControl = regexp.MustCompile(`[\x00-\x1f\x7f]`)
	safeNameSpace   = regexp.MustCompile(`\s+`)
	safeNameTrim    = regexp.MustCompile(`^[.\s]+|[.\s]+$`)
)

// SafeName mirrors organize.ts safeName.
func SafeName(value string) string {
	name := safeNameReplace.ReplaceAllString(value, "-")
	name = safeNameRemove.ReplaceAllString(name, "")
	name = safeNameControl.ReplaceAllString(name, "")
	name = safeNameSpace.ReplaceAllString(name, " ")
	name = strings.TrimSpace(name)
	name = safeNameTrim.ReplaceAllString(name, "")
	runes := []rune(name)
	if len(runes) > 120 {
		name = string(runes[:120])
	}
	if name == "" {
		return "Unknown"
	}
	return name
}

// EditPlanEntry mirrors EditPlanEntry.
type EditPlanEntry struct {
	FileID                  string         `json:"fileId"`
	Root                    string         `json:"root"`
	SourceRelativePath      string         `json:"sourceRelativePath"`
	DestinationRelativePath string         `json:"destinationRelativePath"`
	Action                  string         `json:"action"`
	ArtistName              string         `json:"artistName"`
	AlbumTitle              string         `json:"albumTitle"`
	TrackTitle              string         `json:"trackTitle"`
	Fields                  TagWriteFields `json:"fields"`
	Changes                 []string       `json:"changes"`
}

// EditPlan mirrors EditPlan.
type EditPlan struct {
	Entries  []EditPlanEntry `json:"entries"`
	PlanHash string          `json:"planHash"`
	Summary  struct {
		Total int `json:"total"`
		Move  int `json:"move"`
		Retag int `json:"retag"`
		Noop  int `json:"noop"`
	} `json:"summary"`
}

// Organizer mirrors MusicOrganizer.
type Organizer struct {
	DB          *db.Raw
	Library     *MusicLibrary
	Logger      *slog.Logger
	FFmpegPath  string
	FFprobePath string
}

// NewOrganizer creates an organizer.
func NewOrganizer(raw *db.Raw, library *MusicLibrary, logger *slog.Logger, ffmpegPath, ffprobePath string) *Organizer {
	return &Organizer{DB: raw, Library: library, Logger: logger, FFmpegPath: ffmpegPath, FFprobePath: ffprobePath}
}

type fileContext struct {
	File       MusicFile
	Track      *MusicTrack
	Album      *MusicAlbum
	Artist     *MusicArtist
	MaxDisc    int
	TrackTotal int
}

func (o *Organizer) loadFileContext(ctx context.Context, fileID string) (fileContext, error) {
	fileRow, err := queryMapOne(ctx, o.DB, `SELECT * FROM music_files WHERE id = ?`, fileID)
	if err != nil {
		return fileContext{}, err
	}
	if fileRow == nil {
		return fileContext{}, apierr.New("music_file_not_found", "Music file not found", 404, nil)
	}
	file := mapFile(fileRow)
	ctxValue := fileContext{File: file, MaxDisc: 1}
	if file.TrackID != nil && *file.TrackID != "" {
		row, err := queryMapOne(ctx, o.DB, `SELECT * FROM music_tracks WHERE id = ?`, *file.TrackID)
		if err != nil {
			return fileContext{}, err
		}
		if row != nil {
			track := mapTrack(row)
			ctxValue.Track = &track
		}
	}
	albumRow, err := queryMapOne(ctx, o.DB, `SELECT * FROM music_albums WHERE id = ?`, file.AlbumID)
	if err != nil {
		return fileContext{}, err
	}
	if albumRow != nil {
		album := mapAlbum(albumRow)
		ctxValue.Album = &album
	}
	artistRow, err := queryMapOne(ctx, o.DB, `SELECT * FROM music_artists WHERE id = ?`, file.ArtistID)
	if err != nil {
		return fileContext{}, err
	}
	if artistRow != nil {
		artist := mapArtist(artistRow)
		ctxValue.Artist = &artist
	}
	stats, err := queryMapOne(ctx, o.DB, `SELECT MAX(disc) AS max_disc, COUNT(*) AS count FROM music_tracks WHERE album_id = ?`, file.AlbumID)
	if err != nil {
		return fileContext{}, err
	}
	if stats != nil {
		if maxDisc := rowInt(stats, "max_disc"); maxDisc > 0 {
			ctxValue.MaxDisc = maxDisc
		}
		ctxValue.TrackTotal = rowInt(stats, "count")
	}
	return ctxValue, nil
}

func baseNameNoExt(path string) string {
	name := filepath.Base(filepath.FromSlash(path))
	ext := filepath.Ext(name)
	return strings.TrimSuffix(name, ext)
}

func extOfPath(path string) string {
	return filepath.Ext(filepath.FromSlash(path))
}

func sameAbsPath(a, b string) bool {
	aa, _ := filepath.Abs(a)
	bb, _ := filepath.Abs(b)
	if strings.EqualFold(aa, bb) {
		return true
	}
	return aa == bb
}

func differsString(a, b string) bool { return a != b }

// Preview mirrors MusicOrganizer.preview.
func (o *Organizer) Preview(ctx context.Context, fileIDs []string, overrides *TagWriteFields, rootOverride string) (EditPlan, error) {
	entries := []EditPlanEntry{}
	seen := map[string]bool{}
	for _, fileID := range fileIDs {
		if seen[fileID] {
			continue
		}
		seen[fileID] = true
		fileCtx, err := o.loadFileContext(ctx, fileID)
		if err != nil {
			return EditPlan{}, err
		}
		file := fileCtx.File
		artistName := "Unknown"
		if fileCtx.Artist != nil {
			artistName = fileCtx.Artist.Name
		}
		if overrides != nil && overrides.Artist != nil {
			artistName = *overrides.Artist
		}
		albumTitle := "Unknown"
		if fileCtx.Album != nil {
			albumTitle = fileCtx.Album.Title
		}
		if overrides != nil && overrides.Album != nil {
			albumTitle = *overrides.Album
		}
		trackTitle := ""
		if fileCtx.Track != nil {
			trackTitle = fileCtx.Track.Title
		}
		if trackTitle == "" {
			var doc TagDocument
			if json.Unmarshal([]byte(file.TagJSON), &doc) == nil && doc.Title != "" {
				trackTitle = doc.Title
			} else {
				trackTitle = baseNameNoExt(file.RelativePath)
			}
		}
		if overrides != nil && overrides.Title != nil {
			trackTitle = *overrides.Title
		}
		disc := 1
		if fileCtx.Track != nil {
			disc = fileCtx.Track.Disc
		}
		if overrides != nil && overrides.Disc != nil {
			disc = *overrides.Disc
		}
		number := 1
		if fileCtx.Track != nil {
			number = fileCtx.Track.Number
		}
		if overrides != nil && overrides.Track != nil {
			number = *overrides.Track
		}
		prefix := fmt.Sprintf("%02d", number)
		if fileCtx.MaxDisc > 1 {
			prefix = fmt.Sprintf("%d-%02d", disc, number)
		}
		ext := extOfPath(file.RelativePath)
		rootDir := file.Root
		if rootOverride != "" {
			resolved, err := ResolveInsideRoot(rootOverride, ".")
			if err != nil {
				return EditPlan{}, err
			}
			rootDir = resolved
		}
		destinationRelative := SafeName(artistName) + "/" + SafeName(albumTitle) + "/" + prefix + " " + SafeName(trackTitle) + ext
		destinationAbsolute, err := ResolveInsideRoot(rootDir, destinationRelative)
		if err != nil {
			return EditPlan{}, err
		}
		sourceAbsolute, err := ResolveInsideRoot(file.Root, file.RelativePath)
		if err != nil {
			return EditPlan{}, err
		}
		fields := TagWriteFields{
			Artist: strPtr(artistName), AlbumArtist: strPtr(artistName), Album: strPtr(albumTitle), Title: strPtr(trackTitle),
			Track: intPtr(number), Disc: intPtr(disc),
		}
		if overrides != nil {
			if overrides.Artist != nil {
				fields.Artist = overrides.Artist
			}
			if overrides.AlbumArtist != nil {
				fields.AlbumArtist = overrides.AlbumArtist
			}
			if overrides.Album != nil {
				fields.Album = overrides.Album
			}
			if overrides.Title != nil {
				fields.Title = overrides.Title
			}
			if overrides.Track != nil {
				fields.Track = overrides.Track
			}
			if overrides.TrackTotal != nil {
				fields.TrackTotal = overrides.TrackTotal
			}
			if overrides.Disc != nil {
				fields.Disc = overrides.Disc
			}
			if overrides.DiscTotal != nil {
				fields.DiscTotal = overrides.DiscTotal
			}
			if overrides.Year != nil {
				fields.Year = overrides.Year
			}
			if overrides.MusicbrainzArtistID != nil {
				fields.MusicbrainzArtistID = overrides.MusicbrainzArtistID
			}
			if overrides.MusicbrainzReleaseGroupID != nil {
				fields.MusicbrainzReleaseGroupID = overrides.MusicbrainzReleaseGroupID
			}
			if overrides.MusicbrainzAlbumID != nil {
				fields.MusicbrainzAlbumID = overrides.MusicbrainzAlbumID
			}
			if overrides.MusicbrainzTrackID != nil {
				fields.MusicbrainzTrackID = overrides.MusicbrainzTrackID
			}
			if overrides.MusicbrainzRecordingID != nil {
				fields.MusicbrainzRecordingID = overrides.MusicbrainzRecordingID
			}
		}
		if fields.AlbumArtist == nil {
			if fileCtx.Artist != nil {
				fields.AlbumArtist = strPtr(fileCtx.Artist.Name)
			} else {
				fields.AlbumArtist = strPtr(artistName)
			}
		}
		if fields.Album == nil {
			fields.Album = strPtr(albumTitle)
		}
		if fields.Title == nil {
			fields.Title = strPtr(trackTitle)
		}
		if fields.Track == nil {
			fields.Track = intPtr(number)
		}
		if fields.Disc == nil {
			fields.Disc = intPtr(disc)
		}
		if fields.TrackTotal == nil && fileCtx.TrackTotal > 0 {
			fields.TrackTotal = intPtr(fileCtx.TrackTotal)
		}
		if fields.DiscTotal == nil && fileCtx.MaxDisc > 1 {
			fields.DiscTotal = intPtr(fileCtx.MaxDisc)
		}
		if fields.Year == nil && fileCtx.Album != nil && fileCtx.Album.Year != nil {
			fields.Year = intPtr(*fileCtx.Album.Year)
		}
		if fields.MusicbrainzArtistID == nil && fileCtx.Artist != nil && !strings.HasPrefix(fileCtx.Artist.MusicBrainzID, "local-") && fileCtx.Artist.MusicBrainzID != "" {
			fields.MusicbrainzArtistID = strPtr(fileCtx.Artist.MusicBrainzID)
		}
		if fields.MusicbrainzReleaseGroupID == nil && fileCtx.Album != nil && !strings.HasPrefix(fileCtx.Album.MusicBrainzID, "local-") && fileCtx.Album.MusicBrainzID != "" {
			fields.MusicbrainzReleaseGroupID = strPtr(fileCtx.Album.MusicBrainzID)
		}
		if fields.MusicbrainzTrackID == nil && fileCtx.Track != nil && !strings.HasPrefix(fileCtx.Track.MusicBrainzID, "local-") && fileCtx.Track.MusicBrainzID != "" {
			fields.MusicbrainzTrackID = strPtr(fileCtx.Track.MusicBrainzID)
		}
		if fields.MusicbrainzRecordingID == nil && fileCtx.Track != nil && fileCtx.Track.RecordingID != "" {
			fields.MusicbrainzRecordingID = strPtr(fileCtx.Track.RecordingID)
		}
		var current TagDocument
		_ = json.Unmarshal([]byte(file.TagJSON), &current)
		changes := []string{}
		differs := func(label, a, b string) {
			if a != b {
				changes = append(changes, label)
			}
		}
		differs("artist", derefString(fields.Artist), current.Artist)
		differs("albumArtist", derefString(fields.AlbumArtist), current.AlbumArtist)
		differs("album", derefString(fields.Album), current.Album)
		differs("title", derefString(fields.Title), current.Title)
		differs("track", derefInt(fields.Track), fmtNilInt(current.Track))
		differs("disc", derefInt(fields.Disc), fmtNilInt(current.Disc))
		if fields.Year != nil && *fields.Year != 0 {
			differs("year", fmt.Sprint(*fields.Year), fmtNilInt(current.Year))
		}
		needsRetag := len(changes) > 0
		needsMove := !sameAbsPath(sourceAbsolute, destinationAbsolute)
		action := "none"
		if needsMove && needsRetag {
			action = "move_retag"
		} else if needsMove {
			action = "move"
		} else if needsRetag {
			action = "retag"
		}
		entries = append(entries, EditPlanEntry{
			FileID: fileID, Root: rootDir, SourceRelativePath: file.RelativePath, DestinationRelativePath: destinationRelative,
			Action: action, ArtistName: artistName, AlbumTitle: albumTitle, TrackTitle: trackTitle,
			Fields: fields, Changes: changes,
		})
	}
	encoded, _ := json.Marshal(entries)
	sum := sha256.Sum256(encoded)
	plan := EditPlan{Entries: entries, PlanHash: hex.EncodeToString(sum[:])}
	plan.Summary.Total = len(entries)
	for _, entry := range entries {
		if entry.Action == "move" || entry.Action == "move_retag" {
			plan.Summary.Move++
		}
		if entry.Action == "retag" || entry.Action == "move_retag" {
			plan.Summary.Retag++
		}
		if entry.Action == "none" {
			plan.Summary.Noop++
		}
	}
	return plan, nil
}

func derefInt(v *int) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(*v)
}

func fmtNilInt(v *int) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(*v)
}

// CreateJob mirrors MusicOrganizer.createJob.
func (o *Organizer) CreateJob(ctx context.Context, plan EditPlan) (string, error) {
	id := ids.NewULID()
	now := nowMs()
	err := o.DB.Tx(ctx, func(tx *db.Raw) error {
		if _, err := tx.Exec(ctx,
			`INSERT INTO music_edit_jobs (id, kind, state, file_count, completed_count, message, error, plan_hash, created_at, updated_at)
			 VALUES (?, 'move_retag', 'queued', ?, 0, '', '', ?, ?, ?)`,
			id, len(plan.Entries), plan.PlanHash, now, now); err != nil {
			return err
		}
		for _, entry := range plan.Entries {
			encoded, _ := json.Marshal(entry)
			src := filepath.Join(entry.Root, filepath.FromSlash(entry.SourceRelativePath))
			dest := filepath.Join(entry.Root, filepath.FromSlash(entry.DestinationRelativePath))
			if _, err := tx.Exec(ctx,
				`INSERT INTO music_edit_files (id, job_id, file_id, relative_path, source_path, destination_path, action, state, plan_json, created_at, updated_at)
				 VALUES (?, ?, ?, ?, ?, ?, ?, 'pending', ?, ?, ?)`,
				ids.NewULID(), id, entry.FileID, entry.SourceRelativePath, src, dest, entry.Action, string(encoded), now, now); err != nil {
				return err
			}
		}
		return nil
	})
	return id, err
}

func sha256File(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func stagingName(ext string) string {
	buf := make([]byte, 8)
	_, _ = rand.Read(buf)
	return ".whydah-music-" + hex.EncodeToString(buf) + ext
}

func stagingBackupName() string { return ".whydah-music-" + randomHex(16) }

func randomHex(n int) string {
	buf := make([]byte, n)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

func exclusiveLinkOrCopy(source, destination string) error {
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		return err
	}
	err := os.Link(source, destination)
	if err == nil {
		return nil
	}
	if errors.Is(err, os.ErrExist) {
		return apierr.New("music_destination_exists", "The destination already exists. Nothing was overwritten.", 409, nil)
	}
	data, readErr := os.ReadFile(source)
	if readErr != nil {
		return err
	}
	file, openErr := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if openErr != nil {
		if errors.Is(openErr, os.ErrExist) {
			return apierr.New("music_destination_exists", "The destination already exists. Nothing was overwritten.", 409, nil)
		}
		return openErr
	}
	if _, writeErr := file.Write(data); writeErr != nil {
		_ = file.Close()
		return writeErr
	}
	_ = file.Sync()
	return file.Close()
}

// RunJob mirrors MusicOrganizer.runJob.
func (o *Organizer) RunJob(ctx context.Context, jobID string, onProgress func(completed int)) (map[string]any, error) {
	job, err := queryMapOne(ctx, o.DB, `SELECT * FROM music_edit_jobs WHERE id = ?`, jobID)
	if err != nil {
		return nil, err
	}
	if job == nil {
		return nil, apierr.New("music_edit_not_found", "Edit job not found", 404, nil)
	}
	now := nowMs()
	if _, err := o.DB.Exec(ctx, `UPDATE music_edit_jobs SET state = 'running', started_at = COALESCE(started_at, ?), updated_at = ? WHERE id = ?`, now, now, jobID); err != nil {
		return nil, err
	}
	files, err := queryMaps(ctx, o.DB, `SELECT * FROM music_edit_files WHERE job_id = ? ORDER BY created_at ASC, id ASC`, jobID)
	if err != nil {
		return nil, err
	}
	completed := 0
	failed := 0
	lastError := ""
	for _, editFile := range files {
		if valString(editFile, "state") == "completed" {
			completed++
			continue
		}
		if err := o.applyEditFile(ctx, jobID, editFile); err != nil {
			failed++
			lastError = err.Error()
			truncated := lastError
			if len(truncated) > 500 {
				truncated = truncated[:500]
			}
			_, _ = o.DB.Exec(ctx, `UPDATE music_edit_files SET state = 'failed', error = ?, updated_at = ? WHERE id = ?`, truncated, nowMs(), valString(editFile, "id"))
			if o.Logger != nil {
				o.Logger.Warn("music edit failed", "err", err, "fileId", valString(editFile, "file_id"), "jobId", jobID)
			}
		} else {
			completed++
		}
		_, _ = o.DB.Exec(ctx, `UPDATE music_edit_jobs SET completed_count = ?, updated_at = ? WHERE id = ?`, completed, nowMs(), jobID)
		if onProgress != nil {
			onProgress(completed)
		}
	}
	state := "completed"
	message := fmt.Sprintf("%d files edited.", completed)
	if failed > 0 {
		state = "failed"
		message = fmt.Sprintf("%d of %d files edited. %d failed; originals were retained.", completed, len(files), failed)
	}
	truncated := lastError
	if len(truncated) > 500 {
		truncated = truncated[:500]
	}
	finished := nowMs()
	if _, err := o.DB.Exec(ctx, `UPDATE music_edit_jobs SET state = ?, error = ?, message = ?, finished_at = ?, updated_at = ? WHERE id = ?`, state, truncated, message, finished, finished, jobID); err != nil {
		return nil, err
	}
	return map[string]any{"completed": completed, "failed": failed, "error": lastError}, nil
}

func (o *Organizer) applyEditFile(ctx context.Context, jobID string, editFile map[string]any) error {
	fileID := valString(editFile, "file_id")
	fileCtx, err := o.loadFileContext(ctx, fileID)
	if err != nil {
		return err
	}
	file := fileCtx.File
	sourceAbsolute, err := ResolveInsideRoot(file.Root, file.RelativePath)
	if err != nil {
		return err
	}
	var matching *EditPlanEntry
	var parsed EditPlanEntry
	if json.Unmarshal([]byte(valString(editFile, "plan_json")), &parsed) == nil && parsed.FileID != "" {
		matching = &parsed
	}
	if matching == nil {
		fresh, err := o.Preview(ctx, []string{fileID}, nil, "")
		if err != nil {
			return err
		}
		for i := range fresh.Entries {
			if fresh.Entries[i].FileID == fileID {
				matching = &fresh.Entries[i]
				break
			}
		}
	}
	if matching == nil {
		return errors.New("Could not plan the edit")
	}
	rootDir := matching.Root
	if rootDir == "" {
		rootDir = file.Root
	}
	destinationAbsolute, err := ResolveInsideRoot(rootDir, matching.DestinationRelativePath)
	if err != nil {
		return apierr.New("music_destination_invalid", "The destination is outside the music root.", 400, nil)
	}
	destinationRelative := matching.DestinationRelativePath
	rootAbs, _ := filepath.Abs(rootDir)
	destAbs, _ := filepath.Abs(destinationAbsolute)
	relCheck, _ := filepath.Rel(rootAbs, destAbs)
	if strings.HasPrefix(filepath.ToSlash(relCheck), "..") {
		return apierr.New("music_destination_invalid", "The destination is outside the music root.", 400, nil)
	}
	sourceInfo, err := os.Lstat(sourceAbsolute)
	if err != nil || !sourceInfo.Mode().IsRegular() || sourceInfo.Mode()&os.ModeSymlink != 0 {
		return apierr.New("music_file_missing", "The source file is no longer readable.", 409, nil)
	}
	shaBefore, err := sha256File(sourceAbsolute)
	if err != nil {
		return err
	}
	if file.Sha256 != "" && file.Sha256 != shaBefore {
		return apierr.New("music_file_changed", "The source file changed since it was registered. Nothing was edited.", 409, nil)
	}
	ext := extOfPath(sourceAbsolute)
	destinationDir := filepath.Dir(destinationAbsolute)
	if err := os.MkdirAll(destinationDir, 0o755); err != nil {
		return err
	}
	stagePath := filepath.Join(destinationDir, stagingName(ext))
	needsRetag := matching.Action == "retag" || matching.Action == "move_retag"
	needsMove := matching.Action == "move" || matching.Action == "move_retag"
	fields := matching.Fields
	artistName := "Unknown"
	if fileCtx.Artist != nil {
		artistName = fileCtx.Artist.Name
	}
	albumTitle := "Unknown"
	if fileCtx.Album != nil {
		albumTitle = fileCtx.Album.Title
	}
	trackTitle := "Unknown"
	if fileCtx.Track != nil {
		trackTitle = fileCtx.Track.Title
	}
	if fields.Artist == nil {
		fields.Artist = strPtr(artistName)
	}
	if fields.AlbumArtist == nil {
		fields.AlbumArtist = strPtr(artistName)
	}
	if fields.Album == nil {
		fields.Album = strPtr(albumTitle)
	}
	if fields.Title == nil {
		fields.Title = strPtr(trackTitle)
	}
	if fields.Track == nil {
		number := 1
		if fileCtx.Track != nil {
			number = fileCtx.Track.Number
		}
		fields.Track = intPtr(number)
	}
	if fields.TrackTotal == nil && fileCtx.TrackTotal > 0 {
		fields.TrackTotal = intPtr(fileCtx.TrackTotal)
	}
	if fields.Disc == nil {
		disc := 1
		if fileCtx.Track != nil {
			disc = fileCtx.Track.Disc
		}
		fields.Disc = intPtr(disc)
	}
	if fields.DiscTotal == nil && fileCtx.MaxDisc > 1 {
		fields.DiscTotal = intPtr(fileCtx.MaxDisc)
	}
	if fields.Year == nil && fileCtx.Album != nil && fileCtx.Album.Year != nil {
		fields.Year = intPtr(*fileCtx.Album.Year)
	}
	backupPath := ""
	var newTags TagDocument
	shaAfter := shaBefore
	sizeAfter := sourceInfo.Size()
	_ = jobID
	defer func() { _ = os.Remove(stagePath) }()
	if needsRetag {
		backupCandidate := sourceAbsolute + ".whydah-backup"
		if _, err := os.Lstat(backupCandidate); err == nil {
			return apierr.New("music_backup_exists", "A previous backup already exists next to this file; review it before retagging again.", 409, nil)
		}
		if err := copyFileExclusive(sourceAbsolute, backupCandidate); err != nil {
			return err
		}
		backupPath = backupCandidate
		if err := WriteTags(ctx, sourceAbsolute, stagePath, fields, ToolOptions{FFmpegPath: o.FFmpegPath}); err != nil {
			return err
		}
		newTags, err = ProbeTags(ctx, stagePath, ToolOptions{FFprobePath: o.FFprobePath})
		if err != nil {
			return err
		}
		if mismatch := VerifyTagDocument(newTags, fields); mismatch != nil {
			return apierr.New("music_tag_verify", "The written tags did not verify: "+*mismatch, 409, nil)
		}
	} else {
		if err := copyFileExclusive(sourceAbsolute, stagePath); err != nil {
			return err
		}
		newTags, err = ProbeTags(ctx, stagePath, ToolOptions{FFprobePath: o.FFprobePath})
		if err != nil {
			return err
		}
	}
	stageInfo, err := os.Lstat(stagePath)
	if err != nil {
		return err
	}
	shaAfter, err = sha256File(stagePath)
	if err != nil {
		return err
	}
	sizeAfter = stageInfo.Size()
	sourceChanged, err := sha256File(sourceAbsolute)
	if err != nil {
		return err
	}
	if sourceChanged != shaBefore {
		return apierr.New("music_file_changed", "The source file changed while editing. Nothing was overwritten.", 409, nil)
	}
	if needsMove {
		if err := exclusiveLinkOrCopy(stagePath, destinationAbsolute); err != nil {
			return err
		}
		_ = os.Remove(stagePath)
		if !sameAbsPath(sourceAbsolute, destinationAbsolute) {
			_ = os.Remove(sourceAbsolute)
		}
	} else {
		if err := os.Rename(stagePath, sourceAbsolute); err != nil {
			if renameErr := copyFileExclusive(stagePath, sourceAbsolute); renameErr != nil {
				return err
			}
			_ = os.Remove(stagePath)
		}
	}
	newRelative := file.RelativePath
	if needsMove {
		newRelative = destinationRelative
	}
	if err := o.Library.UpdateFileLocation(ctx, file.ID, rootDir, newRelative, newTags, shaAfter, sizeAfter); err != nil {
		return err
	}
	_ = backupPath
	_, err = o.DB.Exec(ctx,
		`UPDATE music_edit_files SET state = 'completed', phase = 'published', backup_path = ?, previous_path = ?, previous_tags_json = ?, sha256_before = ?, sha256_after = ?, relative_path = ?, source_path = ?, destination_path = ?, error = '', updated_at = ? WHERE id = ?`,
		backupPath, sourceAbsolute, file.TagJSON, shaBefore, shaAfter, newRelative, sourceAbsolute, filepath.Join(rootDir, filepath.FromSlash(newRelative)), nowMs(), valString(editFile, "id"))
	return err
}

func copyFileExclusive(source, destination string) error {
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		return err
	}
	data, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return apierr.New("music_destination_exists", "The destination already exists. Nothing was overwritten.", 409, nil)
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

func copyFileOverwrite(source, destination string) error {
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		return err
	}
	data, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	return os.WriteFile(destination, data, 0o644)
}

// Rollback mirrors MusicOrganizer.rollback.
func (o *Organizer) Rollback(ctx context.Context, jobID string) (map[string]any, error) {
	job, err := queryMapOne(ctx, o.DB, `SELECT * FROM music_edit_jobs WHERE id = ?`, jobID)
	if err != nil {
		return nil, err
	}
	if job == nil {
		return nil, apierr.New("music_edit_not_found", "Edit job not found", 404, nil)
	}
	files, err := queryMaps(ctx, o.DB, `SELECT * FROM music_edit_files WHERE job_id = ? ORDER BY created_at DESC, id DESC`, jobID)
	if err != nil {
		return nil, err
	}
	restored := 0
	failed := 0
	lastError := ""
	for _, editFile := range files {
		if valString(editFile, "state") != "completed" {
			continue
		}
		if err := o.rollbackFile(ctx, editFile); err != nil {
			failed++
			lastError = err.Error()
			truncated := lastError
			if len(truncated) > 500 {
				truncated = truncated[:500]
			}
			_, _ = o.DB.Exec(ctx, `UPDATE music_edit_files SET error = ?, updated_at = ? WHERE id = ?`, truncated, nowMs(), valString(editFile, "id"))
		} else {
			restored++
		}
	}
	state := "rolled_back"
	if failed > 0 {
		state = "failed"
	}
	truncated := lastError
	if len(truncated) > 500 {
		truncated = truncated[:500]
	}
	if _, err := o.DB.Exec(ctx, `UPDATE music_edit_jobs SET state = ?, error = ?, message = ?, updated_at = ? WHERE id = ?`, state, truncated, fmt.Sprintf("%d files restored.", restored), nowMs(), jobID); err != nil {
		return nil, err
	}
	return map[string]any{"restored": restored, "failed": failed, "error": lastError}, nil
}

func (o *Organizer) rollbackFile(ctx context.Context, editFile map[string]any) error {
	file, err := o.Library.GetFile(ctx, valString(editFile, "file_id"))
	if err != nil {
		return err
	}
	if file == nil {
		return errors.New("The catalog file row no longer exists.")
	}
	currentPath, err := ResolveInsideRoot(file.Root, file.RelativePath)
	if err != nil {
		return err
	}
	previousPath := firstNonEmpty(valString(editFile, "previous_path"), valString(editFile, "source_path"))
	backupPath := valString(editFile, "backup_path")
	if backupPath != "" {
		if _, err := os.Lstat(backupPath); err != nil {
			return errors.New("The retained backup is missing.")
		}
		originalTarget := currentPath
		if previousPath != "" && !sameAbsPath(previousPath, currentPath) {
			originalTarget = previousPath
		}
		if !sameAbsPath(originalTarget, currentPath) {
			if _, err := os.Lstat(originalTarget); err == nil {
				return apierr.New("music_destination_exists", "The original path is occupied; nothing was overwritten.", 409, nil)
			}
			_ = os.MkdirAll(filepath.Dir(originalTarget), 0o755)
		}
		if err := copyFileOverwrite(backupPath, originalTarget); err != nil {
			return err
		}
		if !sameAbsPath(currentPath, originalTarget) {
			_ = os.Remove(currentPath)
		}
		_ = os.Remove(backupPath)
	} else if previousPath != "" && !sameAbsPath(previousPath, currentPath) {
		if _, err := os.Lstat(previousPath); err == nil {
			return apierr.New("music_destination_exists", "The original path is occupied; nothing was overwritten.", 409, nil)
		}
		_ = os.MkdirAll(filepath.Dir(previousPath), 0o755)
		if err := os.Rename(currentPath, previousPath); err != nil {
			return err
		}
	}
	var previousTags *TagDocument
	var parsedTags TagDocument
	if json.Unmarshal([]byte(valString(editFile, "previous_tags_json")), &parsedTags) == nil && valString(editFile, "previous_tags_json") != "" {
		previousTags = &parsedTags
	}
	restoredAbsolute := currentPath
	if previousPath != "" && !sameAbsPath(previousPath, currentPath) {
		restoredAbsolute = previousPath
	}
	finalTags := parsedTags
	if previousTags == nil {
		finalTags, err = ProbeTags(ctx, restoredAbsolute, ToolOptions{FFprobePath: o.FFprobePath})
		if err != nil {
			return err
		}
	}
	rootAbs, _ := filepath.Abs(file.Root)
	restoredAbs, _ := filepath.Abs(restoredAbsolute)
	rel, err := filepath.Rel(rootAbs, restoredAbs)
	if err != nil {
		return err
	}
	restoredRelative := filepath.ToSlash(rel)
	restoredSha, err := sha256File(restoredAbsolute)
	if err != nil {
		return err
	}
	restoredInfo, err := os.Lstat(restoredAbsolute)
	if err != nil {
		return err
	}
	if err := o.Library.UpdateFileLocation(ctx, file.ID, file.Root, restoredRelative, finalTags, restoredSha, restoredInfo.Size()); err != nil {
		return err
	}
	_, err = o.DB.Exec(ctx, `UPDATE music_edit_files SET state = 'rolled_back', updated_at = ? WHERE id = ?`, nowMs(), valString(editFile, "id"))
	return err
}

func editJobSummary(row map[string]any) map[string]any {
	return map[string]any{
		"id": valString(row, "id"), "kind": valString(row, "kind"), "state": valString(row, "state"),
		"fileCount": rowInt(row, "file_count"), "completedCount": rowInt(row, "completed_count"),
		"message": valString(row, "message"), "error": valString(row, "error"), "planHash": valString(row, "plan_hash"),
		"createdAt": anyInt64(row["created_at"]), "startedAt": row["started_at"], "finishedAt": row["finished_at"],
		"updatedAt": anyInt64(row["updated_at"]),
	}
}

var _ = time.Second
