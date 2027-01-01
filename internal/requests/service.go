// Package requests ports packages/core/src/requests (RequestService and
// RequestListService).
package requests

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/catalog"
	"github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/jobs"
	"github.com/faaaaq/whydah/internal/metadata"
)

// MediaRequest is the API representation of a media_requests row.
type MediaRequest struct {
	ID          string  `json:"id"`
	UserID      string  `json:"userId"`
	Username    string  `json:"username,omitempty"`
	Kind        string  `json:"kind"`
	TmdbID      *int64  `json:"tmdbId"`
	TvdbID      *int64  `json:"tvdbId"`
	ImdbID      *string `json:"imdbId"`
	Title       string  `json:"title"`
	Year        *int64  `json:"year"`
	Seasons     []int   `json:"seasons"`
	Note        *string `json:"note"`
	Status      string  `json:"status"`
	ItemID      *string `json:"itemId"`
	DecidedBy   *string `json:"decidedBy"`
	DecidedAt   *int64  `json:"decidedAt"`
	CleanupDays *int64  `json:"cleanupDays"`
	CreatedAt   int64   `json:"createdAt"`
}

type requestRow struct {
	id          string
	userID      string
	kind        string
	tmdbID      sql.NullInt64
	tvdbID      sql.NullInt64
	imdbID      sql.NullString
	title       string
	year        sql.NullInt64
	seasonsJSON sql.NullString
	note        sql.NullString
	status      string
	itemID      sql.NullString
	decidedBy   sql.NullString
	decidedAt   sql.NullInt64
	cleanupDays sql.NullInt64
	createdAt   int64
}

const requestColumns = `r.id, r.user_id, r.kind, r.tmdb_id, r.tvdb_id, r.imdb_id, r.title, r.year,
  r.seasons_json, r.note, r.status, r.item_id, r.decided_by, r.decided_at, r.cleanup_days, r.created_at`

type scanner interface{ Scan(...any) error }

func scanRequest(row scanner) (requestRow, error) {
	var r requestRow
	err := row.Scan(&r.id, &r.userID, &r.kind, &r.tmdbID, &r.tvdbID, &r.imdbID, &r.title, &r.year,
		&r.seasonsJSON, &r.note, &r.status, &r.itemID, &r.decidedBy, &r.decidedAt, &r.cleanupDays, &r.createdAt)
	return r, err
}

func nullInt64(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	value := v.Int64
	return &value
}

func nullInt(v sql.NullInt64) *int {
	if !v.Valid {
		return nil
	}
	value := int(v.Int64)
	return &value
}

func nullString(v sql.NullString) *string {
	if !v.Valid {
		return nil
	}
	value := v.String
	return &value
}

func parseSeasons(raw sql.NullString) []int {
	if !raw.Valid || raw.String == "" {
		return []int{}
	}
	var seasons []int
	if err := json.Unmarshal([]byte(raw.String), &seasons); err != nil || seasons == nil {
		return []int{}
	}
	return seasons
}

func (r requestRow) mapRequest() MediaRequest {
	return MediaRequest{
		ID:          r.id,
		UserID:      r.userID,
		Kind:        r.kind,
		TmdbID:      nullInt64(r.tmdbID),
		TvdbID:      nullInt64(r.tvdbID),
		ImdbID:      nullString(r.imdbID),
		Title:       r.title,
		Year:        nullInt64(r.year),
		Seasons:     parseSeasons(r.seasonsJSON),
		Note:        nullString(r.note),
		Status:      r.status,
		ItemID:      nullString(r.itemID),
		DecidedBy:   nullString(r.decidedBy),
		DecidedAt:   nullInt64(r.decidedAt),
		CleanupDays: nullInt64(r.cleanupDays),
		CreatedAt:   r.createdAt,
	}
}

// Options configures a RequestService.
type Options struct {
	DB       *db.Raw
	Logger   *slog.Logger
	Metadata *metadata.Service
	Catalog  *catalog.Service
	Now      func() int64
}

// Service is the RequestService port.
type Service struct {
	db       *db.Raw
	logger   *slog.Logger
	metadata *metadata.Service
	catalog  *catalog.Service
	now      func() int64
}

// NewService creates a request service.
func NewService(opts Options) *Service {
	now := opts.Now
	if now == nil {
		now = func() int64 { return time.Now().UnixMilli() }
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	catalogSvc := opts.Catalog
	if catalogSvc == nil && opts.DB != nil {
		catalogSvc = catalog.NewService(opts.DB)
	}
	return &Service{db: opts.DB, logger: logger, metadata: opts.Metadata, catalog: catalogSvc, now: now}
}

// CreateRequestInput is the input accepted by Service.Create.
type CreateRequestInput struct {
	UserID      string
	Kind        string
	TmdbID      *int
	TvdbID      *int
	ImdbID      *string
	Title       string
	Year        *int
	Seasons     []int
	Note        *string
	CleanupDays *int
}

// CreateOptions controls notification silence during automatic approval.
type CreateOptions struct {
	Silent bool
}

// List returns requests ordered pending-first then newest first. An empty
// userID lists every user's requests (admin view).
func (s *Service) List(ctx context.Context, userID string) ([]MediaRequest, error) {
	query := `SELECT ` + requestColumns + `, u.username FROM media_requests r LEFT JOIN users u ON u.id = r.user_id`
	var args []any
	if userID != "" {
		query += ` WHERE r.user_id = ?`
		args = append(args, userID)
	}
	query += ` ORDER BY CASE r.status WHEN 'pending' THEN 0 ELSE 1 END, r.created_at DESC`
	rows, err := s.db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MediaRequest{}
	for rows.Next() {
		var r requestRow
		var username sql.NullString
		if err := rows.Scan(&r.id, &r.userID, &r.kind, &r.tmdbID, &r.tvdbID, &r.imdbID, &r.title, &r.year,
			&r.seasonsJSON, &r.note, &r.status, &r.itemID, &r.decidedBy, &r.decidedAt, &r.cleanupDays, &r.createdAt,
			&username); err != nil {
			return nil, err
		}
		request := r.mapRequest()
		if username.Valid {
			request.Username = username.String
		}
		out = append(out, request)
	}
	return out, rows.Err()
}

func (s *Service) getRow(ctx context.Context, id string) (requestRow, error) {
	row := s.db.QueryRow(ctx, `SELECT `+requestColumns+` FROM media_requests r WHERE r.id = ?`, id)
	r, err := scanRequest(row)
	if errors.Is(err, sql.ErrNoRows) {
		return r, apierr.NotFound("Request")
	}
	return r, err
}

func nullableIntPointer(v *int) any {
	if v == nil {
		return nil
	}
	return *v
}

// Create submits a request and automatically approves it when the requesting
// user has request_auto_approve enabled.
func (s *Service) Create(ctx context.Context, input CreateRequestInput, opts CreateOptions) (MediaRequest, error) {
	var username string
	var autoApprove int
	err := s.db.QueryRow(ctx, `SELECT username, request_auto_approve FROM users WHERE id = ?`, input.UserID).
		Scan(&username, &autoApprove)
	if errors.Is(err, sql.ErrNoRows) {
		return MediaRequest{}, apierr.NotFound("User")
	}
	if err != nil {
		return MediaRequest{}, err
	}
	var imdbID any
	if input.ImdbID != nil {
		imdbID = *input.ImdbID
	}
	var note any
	if input.Note != nil {
		note = *input.Note
	}
	var seasonsJSON any
	if len(input.Seasons) > 0 {
		encoded, err := json.Marshal(input.Seasons)
		if err != nil {
			return MediaRequest{}, err
		}
		seasonsJSON = string(encoded)
	}
	var cleanupDays any
	if input.CleanupDays != nil {
		cleanupDays = *input.CleanupDays
	}
	id := ids.NewULID()
	now := s.now()
	if _, err := s.db.Exec(ctx,
		`INSERT INTO media_requests (id, user_id, kind, tmdb_id, tvdb_id, imdb_id, title, year, seasons_json, note, status, cleanup_days, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'pending', ?, ?)`,
		id, input.UserID, input.Kind, nullableIntPointer(input.TmdbID), nullableIntPointer(input.TvdbID), imdbID,
		input.Title, nullableIntPointer(input.Year), seasonsJSON, note, cleanupDays, now); err != nil {
		return MediaRequest{}, err
	}
	if autoApprove != 0 {
		if _, err := s.Approve(ctx, id, input.UserID, ApproveOptions{Automatic: true, Silent: opts.Silent}); err != nil {
			return MediaRequest{}, err
		}
	}
	row, err := s.getRow(ctx, id)
	if err != nil {
		return MediaRequest{}, err
	}
	return row.mapRequest(), nil
}

// ApproveOptions controls approval behaviour.
type ApproveOptions struct {
	Automatic   bool
	Silent      bool
	CleanupDays *int
}

func containsInt(values []int, target int) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func selectQualityProfile(profiles []catalog.QualityProfile, kind string) *catalog.QualityProfile {
	usable := make([]catalog.QualityProfile, 0, len(profiles))
	for _, candidate := range profiles {
		if len(candidate.Items) > 0 {
			usable = append(usable, candidate)
		}
	}
	var chosen *catalog.QualityProfile
	pick := func(match func(name string) bool) {
		if chosen != nil {
			return
		}
		for i := range usable {
			if match(usable[i].Name) {
				chosen = &usable[i]
				return
			}
		}
	}
	if kind == "anime" {
		pick(func(name string) bool { return strings.Contains(strings.ToLower(name), "anime") })
		pick(func(name string) bool { return !strings.Contains(strings.ToLower(name), "anime") })
	} else {
		pick(func(name string) bool {
			lower := strings.ToLower(name)
			return strings.Contains(lower, "1080p") && !strings.Contains(lower, "anime")
		})
		pick(func(name string) bool { return !strings.Contains(strings.ToLower(name), "anime") })
	}
	if chosen != nil {
		return chosen
	}
	if len(profiles) > 0 {
		copyProfile := profiles[0]
		return &copyProfile
	}
	return nil
}

// Approve adds the requested title to the library and marks the request
// approved. Already-decided requests are returned unchanged.
func (s *Service) Approve(ctx context.Context, id, adminID string, opts ApproveOptions) (MediaRequest, error) {
	row, err := s.getRow(ctx, id)
	if err != nil {
		return MediaRequest{}, err
	}
	if row.status != "pending" {
		return row.mapRequest(), nil
	}
	autoMonitor := true
	autoSearch := true
	var monitor, search sql.NullInt64
	err = s.db.QueryRow(ctx, `SELECT request_auto_monitor, request_auto_search FROM users WHERE id = ?`, row.userID).
		Scan(&monitor, &search)
	if err == nil {
		autoMonitor = monitor.Valid && monitor.Int64 != 0
		autoSearch = search.Valid && search.Int64 != 0
	} else if !errors.Is(err, sql.ErrNoRows) {
		return MediaRequest{}, err
	}
	extIDs := metadata.ExternalIds{}
	if row.tmdbID.Valid {
		extIDs.Tmdb = int(row.tmdbID.Int64)
	}
	if row.tvdbID.Valid {
		extIDs.Tvdb = int(row.tvdbID.Int64)
	}
	if row.imdbID.Valid {
		extIDs.Imdb = row.imdbID.String
	}
	if s.metadata == nil {
		return MediaRequest{}, apierr.BadRequest("Could not fetch metadata for this request", nil)
	}
	var meta *metadata.MetadataItem
	if row.kind == "movie" {
		meta, err = s.metadata.GetMovie(ctx, extIDs, metadata.PriorityNewItem)
	} else {
		meta, err = s.metadata.GetSeries(ctx, extIDs, metadata.PriorityNewItem)
	}
	if err != nil {
		return MediaRequest{}, err
	}
	if meta == nil {
		return MediaRequest{}, apierr.BadRequest("Could not fetch metadata for this request", nil)
	}
	roots, err := s.catalog.RootFolders(ctx)
	if err != nil {
		return MediaRequest{}, err
	}
	category := "series"
	if row.kind == "movie" {
		category = "movies"
	}
	var root *catalog.RootFolder
	for i := range roots {
		if roots[i].Category == category {
			root = &roots[i]
			break
		}
	}
	if root == nil && len(roots) > 0 {
		root = &roots[0]
	}
	profiles, err := s.catalog.QualityProfiles(ctx)
	if err != nil {
		return MediaRequest{}, err
	}
	profile := selectQualityProfile(profiles, row.kind)
	if root == nil || profile == nil {
		return MediaRequest{}, apierr.BadRequest("Add a root folder and quality profile before approving requests", nil)
	}
	monitored := autoMonitor
	added, err := s.catalog.AddItem(ctx, catalog.AddItemInput{
		Kind:             row.kind,
		Metadata:         *meta,
		RootFolderID:     root.ID,
		QualityProfileID: profile.ID,
		Monitored:        &monitored,
	})
	if err != nil {
		return MediaRequest{}, err
	}
	seasons := parseSeasons(row.seasonsJSON)
	if row.kind != "movie" && len(seasons) > 0 {
		existing, err := s.catalog.Seasons(ctx, added.ID)
		if err != nil {
			return MediaRequest{}, err
		}
		for _, season := range existing {
			if !containsInt(seasons, season.SeasonNumber) {
				if err := s.catalog.SetSeasonMonitoring(ctx, added.ID, season.SeasonNumber, false); err != nil {
					return MediaRequest{}, err
				}
			}
		}
	}
	var cleanupValue any
	if opts.CleanupDays != nil {
		cleanupValue = *opts.CleanupDays
	}
	now := s.now()
	if _, err := s.db.Exec(ctx,
		`UPDATE media_requests SET status = 'approved', item_id = ?, decided_by = ?, decided_at = ?, cleanup_days = COALESCE(?, cleanup_days) WHERE id = ?`,
		added.ID, adminID, now, cleanupValue, id); err != nil {
		return MediaRequest{}, err
	}
	if opts.CleanupDays != nil && *opts.CleanupDays != 0 {
		days := int64(*opts.CleanupDays)
		if err := s.catalog.UpdateItem(ctx, added.ID, catalog.UpdateItemInput{CleanupDays: &days}); err != nil {
			return MediaRequest{}, err
		}
	}
	if autoSearch {
		dedupeKey := "search:" + added.ID + ":auto:all:all"
		if _, err := jobs.Enqueue(ctx, s.db, jobs.EnqueueInput{
			Type:      "search.item",
			Payload:   map[string]any{"itemId": added.ID},
			Category:  "user",
			DedupeKey: &dedupeKey,
		}); err != nil {
			return MediaRequest{}, err
		}
	}
	message := "Approved by " + adminID
	if opts.Automatic {
		message = "Automatically approved by the user's policy"
	}
	if _, err := s.db.Exec(ctx,
		`INSERT INTO activity (id, at, level, category, title, message, item_id) VALUES (?, ?, 'info', 'request', ?, ?, ?)`,
		ids.NewULID(), now, "Request approved: "+row.title, message, added.ID); err != nil {
		return MediaRequest{}, err
	}
	updated, err := s.getRow(ctx, id)
	if err != nil {
		return MediaRequest{}, err
	}
	return updated.mapRequest(), nil
}

// Reject marks a request rejected.
func (s *Service) Reject(ctx context.Context, id, adminID string, note *string) (MediaRequest, error) {
	row, err := s.getRow(ctx, id)
	if err != nil {
		return MediaRequest{}, err
	}
	var noteValue any
	if note != nil {
		noteValue = *note
	}
	if _, err := s.db.Exec(ctx,
		`UPDATE media_requests SET status = 'rejected', decided_by = ?, decided_at = ?, note = COALESCE(?, note) WHERE id = ?`,
		adminID, s.now(), noteValue, id); err != nil {
		return MediaRequest{}, err
	}
	updated, err := s.getRow(ctx, row.id)
	if err != nil {
		return MediaRequest{}, err
	}
	return updated.mapRequest(), nil
}

// Remove deletes a request row.
func (s *Service) Remove(ctx context.Context, id string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM media_requests WHERE id = ?`, id)
	return err
}

// RefreshAvailability moves approved requests to available when a file exists.
func (s *Service) RefreshAvailability(ctx context.Context) (int, error) {
	rows, err := s.db.Query(ctx,
		`SELECT id, item_id, user_id, title, year FROM media_requests WHERE status = 'approved' AND item_id IS NOT NULL`)
	if err != nil {
		return 0, err
	}
	type pendingRow struct {
		id, itemID, userID, title string
		year                      sql.NullInt64
	}
	var candidates []pendingRow
	for rows.Next() {
		var row pendingRow
		if err := rows.Scan(&row.id, &row.itemID, &row.userID, &row.title, &row.year); err != nil {
			rows.Close()
			return 0, err
		}
		candidates = append(candidates, row)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	changed := 0
	for _, row := range candidates {
		var fileID string
		err := s.db.QueryRow(ctx,
			`SELECT f.id FROM media_files f WHERE f.item_id = ? AND f.status != 'missing' LIMIT 1`, row.itemID).Scan(&fileID)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return changed, err
		}
		if _, err := s.db.Exec(ctx, `UPDATE media_requests SET status = 'available' WHERE id = ?`, row.id); err != nil {
			return changed, err
		}
		if _, err := s.db.Exec(ctx, `UPDATE library_items SET cleanup_watched_at = NULL WHERE id = ?`, row.itemID); err != nil {
			return changed, err
		}
		changed++
	}
	return changed, nil
}
