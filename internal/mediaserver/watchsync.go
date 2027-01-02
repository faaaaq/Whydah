package mediaserver

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	whydahdb "github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/security/secretbox"
)

// Options configures the media server service.
type Options struct {
	DB      *whydahdb.Raw
	Logger  *slog.Logger
	Secrets *secretbox.Box
	Now     func() int64
}

// Service syncs watch history and playback sessions with media servers.
type Service struct {
	db      *whydahdb.Raw
	logger  *slog.Logger
	secrets *secretbox.Box
	now     func() int64
}

// NewService creates a media server sync service.
func NewService(opts Options) *Service {
	now := opts.Now
	if now == nil {
		now = func() int64 { return time.Now().UnixMilli() }
	}
	return &Service{db: opts.DB, logger: opts.Logger, secrets: opts.Secrets, now: now}
}

type connection struct {
	ID           string
	Provider     string
	Name         string
	URL          string
	ResolveIP    *string
	TokenEnc     *string
	ShareWatched bool
}

type watchRow struct {
	ID            string
	ItemID        string
	EpisodeID     *string
	UserID        *string
	WatchedAt     int64
	Kind          string
	Title         string
	TMDBID        *int64
	TVDBID        *int64
	IMDBID        *string
	SeasonNumber  *int
	EpisodeNumber *int
}

// WatchSyncResult is returned by SyncWatchedState.
type WatchSyncResult struct {
	Synced  int `json:"synced"`
	Failed  int `json:"failed"`
	Skipped int `json:"skipped"`
}

func (s *Service) decryptToken(encrypted *string) string {
	if encrypted == nil || *encrypted == "" || s.secrets == nil {
		return ""
	}
	plaintext, err := s.secrets.Decrypt(*encrypted)
	if err != nil {
		return ""
	}
	return string(plaintext)
}

func (s *Service) parseUserMap(raw sql.NullString) map[string]string {
	out := map[string]string{}
	if raw.Valid && strings.TrimSpace(raw.String) != "" {
		_ = jsonUnmarshal([]byte(raw.String), &out)
	}
	return out
}

// SyncWatchedState mirrors syncWatchedState in apps/server/src/watch-sync.ts.
func (s *Service) SyncWatchedState(ctx context.Context) (WatchSyncResult, error) {
	result := WatchSyncResult{}
	rows, err := s.db.Query(ctx,
		`SELECT id, provider, name, url, resolve_ip, token_enc, share_watched FROM media_server_connections WHERE enabled = 1 ORDER BY name`)
	if err != nil {
		return result, err
	}
	connections := []connection{}
	for rows.Next() {
		var conn connection
		var resolveIP, tokenEnc sql.NullString
		var share int64
		if err := rows.Scan(&conn.ID, &conn.Provider, &conn.Name, &conn.URL, &resolveIP, &tokenEnc, &share); err != nil {
			rows.Close()
			return result, err
		}
		if resolveIP.Valid {
			value := resolveIP.String
			conn.ResolveIP = &value
		}
		if tokenEnc.Valid {
			value := tokenEnc.String
			conn.TokenEnc = &value
		}
		conn.ShareWatched = share != 0
		connections = append(connections, conn)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return result, err
	}
	rows.Close()
	for _, source := range connections {
		if !source.ShareWatched {
			continue
		}
		targets := []connection{}
		for _, candidate := range connections {
			if candidate.ID != source.ID {
				targets = append(targets, candidate)
			}
		}
		if len(targets) == 0 {
			continue
		}
		watchRows, err := s.watchRowsForConnection(ctx, source.ID)
		if err != nil {
			return result, err
		}
		for _, target := range targets {
			resolvedCount := 0
			for _, row := range watchRows {
				if resolvedCount >= 500 {
					break
				}
				if row.UserID == nil || *row.UserID == "" {
					continue
				}
				var providerUserID string
				err := s.db.QueryRow(ctx,
					`SELECT provider_user_id FROM user_media_identities WHERE user_id = ? AND connection_id = ?`,
					*row.UserID, target.ID).Scan(&providerUserID)
				if errors.Is(err, sql.ErrNoRows) {
					result.Skipped++
					continue
				}
				if err != nil {
					return result, err
				}
				var logStatus sql.NullString
				var logAttempts int
				err = s.db.QueryRow(ctx,
					`SELECT status, attempts FROM watch_sync_log WHERE watch_id = ? AND target_connection_id = ? AND target_user_id = ?`,
					row.ID, target.ID, providerUserID).Scan(&logStatus, &logAttempts)
				if err == nil && (logStatus.String == "ok" || logAttempts >= 3) {
					result.Skipped++
					continue
				}
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return result, err
				}
				resolvedCount++
				targetItemID, resolveErr := s.resolveTargetItem(ctx, target, row)
				if resolveErr != nil {
					message := resolveErr.Error()
					_ = s.logSync(ctx, row, source, target, providerUserID, nil, &message)
					result.Failed++
					continue
				}
				if targetItemID == nil || *targetItemID == "" {
					message := "Item is not present on the target server"
					_ = s.logSync(ctx, row, source, target, providerUserID, nil, &message)
					result.Failed++
					continue
				}
				if markErr := s.markWatched(ctx, target, providerUserID, *targetItemID); markErr != nil {
					message := markErr.Error()
					_ = s.logSync(ctx, row, source, target, providerUserID, nil, &message)
					result.Failed++
					continue
				}
				_ = s.logSync(ctx, row, source, target, providerUserID, targetItemID, nil)
				result.Synced++
			}
		}
	}
	if (result.Synced > 0 || result.Failed > 0) && s.logger != nil {
		s.logger.Info("watched-state sync finished", "synced", result.Synced, "failed", result.Failed, "skipped", result.Skipped)
	}
	return result, nil
}

func (s *Service) watchRowsForConnection(ctx context.Context, connectionID string) ([]watchRow, error) {
	rows, err := s.db.Query(ctx,
		`SELECT w.id, w.item_id, w.episode_id, w.user_id, w.watched_at,
		   li.kind, li.title, li.tmdb_id, li.tvdb_id, li.imdb_id, e.season_number, e.episode_number
		 FROM watch_history w
		 JOIN library_items li ON li.id = w.item_id
		 LEFT JOIN episodes e ON e.id = w.episode_id
		 WHERE w.completed = 1 AND w.connection_id = ? AND w.user_id IS NOT NULL
		 ORDER BY w.watched_at DESC LIMIT 500`, connectionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []watchRow{}
	for rows.Next() {
		var row watchRow
		var episodeID, userID, imdb sql.NullString
		var tmdb, tvdb, season, episode sql.NullInt64
		if err := rows.Scan(&row.ID, &row.ItemID, &episodeID, &userID, &row.WatchedAt,
			&row.Kind, &row.Title, &tmdb, &tvdb, &imdb, &season, &episode); err != nil {
			return nil, err
		}
		if episodeID.Valid {
			value := episodeID.String
			row.EpisodeID = &value
		}
		if userID.Valid {
			value := userID.String
			row.UserID = &value
		}
		if tmdb.Valid {
			value := tmdb.Int64
			row.TMDBID = &value
		}
		if tvdb.Valid {
			value := tvdb.Int64
			row.TVDBID = &value
		}
		if imdb.Valid {
			value := imdb.String
			row.IMDBID = &value
		}
		if season.Valid {
			value := int(season.Int64)
			row.SeasonNumber = &value
		}
		if episode.Valid {
			value := int(episode.Int64)
			row.EpisodeNumber = &value
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (s *Service) resolveTargetItem(ctx context.Context, target connection, row watchRow) (*string, error) {
	token := s.decryptToken(target.TokenEnc)
	base := trimBase(target.URL)
	resolveIP := ""
	if target.ResolveIP != nil {
		resolveIP = *target.ResolveIP
	}
	if target.Provider == "plex" {
		return resolvePlexItem(ctx, base, token, resolveIP, row)
	}
	return resolveEmbyItem(ctx, base, token, resolveIP, row)
}

func matchesIDs(providerIDs map[string]string, row watchRow) bool {
	if providerIDs == nil {
		return false
	}
	lower := map[string]string{}
	for key, value := range providerIDs {
		lower[strings.ToLower(key)] = value
	}
	tmdb := 0
	if value := lower["tmdb"]; value != "" {
		tmdb, _ = strconv.Atoi(value)
	} else if value := lower["tmdbid"]; value != "" {
		tmdb, _ = strconv.Atoi(value)
	}
	tvdb := 0
	if value := lower["tvdb"]; value != "" {
		tvdb, _ = strconv.Atoi(value)
	} else if value := lower["tvdbid"]; value != "" {
		tvdb, _ = strconv.Atoi(value)
	}
	imdb := lower["imdb"]
	if imdb == "" {
		imdb = lower["imdbid"]
	}
	if row.TMDBID != nil && *row.TMDBID != 0 && tmdb == int(*row.TMDBID) {
		return true
	}
	if row.TVDBID != nil && *row.TVDBID != 0 && tvdb == int(*row.TVDBID) {
		return true
	}
	if row.IMDBID != nil && *row.IMDBID != "" && imdb == *row.IMDBID {
		return true
	}
	return false
}

func resolveEmbyItem(ctx context.Context, base, token, resolveIP string, row watchRow) (*string, error) {
	headers := map[string]string{"x-emby-token": token}
	include := "Series"
	if row.Kind == "movie" {
		include = "Movie"
	}
	searchURL := fmt.Sprintf("%s/Items?Recursive=true&IncludeItemTypes=%s&SearchTerm=%s&Limit=25&Fields=ProviderIds&api_key=%s",
		base, include, url.QueryEscape(row.Title), url.QueryEscape(token))
	search, err := Get(ctx, searchURL, resolveIP, headers)
	if err != nil {
		return nil, err
	}
	if !search.OK {
		return nil, fmt.Errorf("Target server search failed (%d)", search.Status)
	}
	var found struct {
		Items []struct {
			ID          string            `json:"Id"`
			ProviderIDs map[string]string `json:"ProviderIds"`
		} `json:"Items"`
	}
	_ = search.JSON(&found)
	var matchedID string
	for _, item := range found.Items {
		if matchesIDs(item.ProviderIDs, row) {
			matchedID = item.ID
			break
		}
	}
	if matchedID == "" {
		return nil, nil
	}
	if row.Kind == "movie" {
		return &matchedID, nil
	}
	if row.SeasonNumber == nil || row.EpisodeNumber == nil {
		return nil, nil
	}
	episodesURL := fmt.Sprintf("%s/Items?ParentId=%s&Recursive=true&IncludeItemTypes=Episode&Limit=5000&Fields=ProviderIds,ParentIndexNumber,IndexNumber&api_key=%s",
		base, url.QueryEscape(matchedID), url.QueryEscape(token))
	episodes, err := Get(ctx, episodesURL, resolveIP, headers)
	if err != nil {
		return nil, err
	}
	if !episodes.OK {
		return nil, fmt.Errorf("Target episode lookup failed (%d)", episodes.Status)
	}
	var body struct {
		Items []struct {
			ID                string `json:"Id"`
			ParentIndexNumber *int   `json:"ParentIndexNumber"`
			IndexNumber       *int   `json:"IndexNumber"`
		} `json:"Items"`
	}
	_ = episodes.JSON(&body)
	for _, episode := range body.Items {
		if episode.ParentIndexNumber != nil && *episode.ParentIndexNumber == *row.SeasonNumber &&
			episode.IndexNumber != nil && *episode.IndexNumber == *row.EpisodeNumber {
			value := episode.ID
			return &value, nil
		}
	}
	return nil, nil
}

type plexMeta struct {
	RatingKey   *string `json:"ratingKey"`
	Type        string  `json:"type"`
	Title       string  `json:"title"`
	GUID        *string `json:"guid"`
	ParentIndex *int    `json:"parentIndex"`
	Index       *int    `json:"index"`
	GuidList    []struct {
		ID string `json:"id"`
	} `json:"Guid"`
}

var plexTmdbRegex = regexp.MustCompile(`(?i)themoviedb|tmdb`)
var plexTvdbRegex = regexp.MustCompile(`(?i)thetvdb|tvdb`)

func resolvePlexItem(ctx context.Context, base, token, resolveIP string, row watchRow) (*string, error) {
	searchURL := fmt.Sprintf("%s/library/search?query=%s&X-Plex-Token=%s", base, url.QueryEscape(row.Title), url.QueryEscape(token))
	search, err := Get(ctx, searchURL, resolveIP, map[string]string{"accept": "application/json"})
	if err != nil {
		return nil, err
	}
	if search.Status == 404 {
		return nil, errors.New("This Plex server does not support library search")
	}
	if !search.OK {
		return nil, fmt.Errorf("Target server search failed (%d)", search.Status)
	}
	var body struct {
		MediaContainer struct {
			Hub []struct {
				Metadata []plexMeta `json:"Metadata"`
			} `json:"Hub"`
			Metadata []plexMeta `json:"Metadata"`
		} `json:"MediaContainer"`
	}
	_ = search.JSON(&body)
	metas := append([]plexMeta{}, body.MediaContainer.Metadata...)
	for _, hub := range body.MediaContainer.Hub {
		metas = append(metas, hub.Metadata...)
	}
	guids := func(meta plexMeta) []string {
		values := []string{}
		if meta.GUID != nil && *meta.GUID != "" {
			values = append(values, *meta.GUID)
		}
		for _, entry := range meta.GuidList {
			if entry.ID != "" {
				values = append(values, entry.ID)
			}
		}
		return values
	}
	hasID := func(meta plexMeta) bool {
		values := guids(meta)
		if row.TMDBID != nil && *row.TMDBID != 0 {
			needle := strconv.FormatInt(*row.TMDBID, 10)
			for _, value := range values {
				if strings.Contains(value, needle) && plexTmdbRegex.MatchString(value) {
					return true
				}
			}
		}
		if row.TVDBID != nil && *row.TVDBID != 0 {
			needle := strconv.FormatInt(*row.TVDBID, 10)
			for _, value := range values {
				if strings.Contains(value, needle) && plexTvdbRegex.MatchString(value) {
					return true
				}
			}
		}
		if row.IMDBID != nil && *row.IMDBID != "" {
			for _, value := range values {
				if strings.Contains(value, *row.IMDBID) {
					return true
				}
			}
		}
		return false
	}
	if row.Kind == "movie" {
		for _, meta := range metas {
			if meta.Type == "movie" && hasID(meta) && meta.RatingKey != nil {
				return meta.RatingKey, nil
			}
		}
		return nil, nil
	}
	var show *plexMeta
	for i := range metas {
		if metas[i].Type == "show" && hasID(metas[i]) {
			show = &metas[i]
			break
		}
	}
	if show == nil {
		for i := range metas {
			if metas[i].Type == "show" && metas[i].Title == row.Title {
				show = &metas[i]
				break
			}
		}
	}
	if show == nil || show.RatingKey == nil || row.SeasonNumber == nil || row.EpisodeNumber == nil {
		return nil, nil
	}
	leavesURL := fmt.Sprintf("%s/library/metadata/%s/allLeaves?X-Plex-Token=%s", base, url.PathEscape(*show.RatingKey), url.QueryEscape(token))
	leaves, err := Get(ctx, leavesURL, resolveIP, map[string]string{"accept": "application/json"})
	if err != nil {
		return nil, err
	}
	if !leaves.OK {
		return nil, fmt.Errorf("Target episode lookup failed (%d)", leaves.Status)
	}
	var episodes struct {
		MediaContainer struct {
			Metadata []plexMeta `json:"Metadata"`
		} `json:"MediaContainer"`
	}
	_ = leaves.JSON(&episodes)
	for _, episode := range episodes.MediaContainer.Metadata {
		if episode.ParentIndex != nil && *episode.ParentIndex == *row.SeasonNumber &&
			episode.Index != nil && *episode.Index == *row.EpisodeNumber && episode.RatingKey != nil {
			return episode.RatingKey, nil
		}
	}
	return nil, nil
}

func (s *Service) markWatched(ctx context.Context, target connection, providerUserID, itemID string) error {
	token := s.decryptToken(target.TokenEnc)
	base := trimBase(target.URL)
	resolveIP := ""
	if target.ResolveIP != nil {
		resolveIP = *target.ResolveIP
	}
	var response MediaResponse
	var err error
	if target.Provider == "plex" {
		scrobbleURL := fmt.Sprintf("%s/:/scrobble?identifier=com.plexapp.plugins.library&key=%s&X-Plex-Token=%s",
			base, url.QueryEscape(itemID), url.QueryEscape(token))
		response, err = Request(ctx, "PUT", scrobbleURL, resolveIP, map[string]string{"accept": "application/json"})
		if err == nil && !response.OK {
			response, err = Request(ctx, "GET", scrobbleURL, resolveIP, map[string]string{"accept": "application/json"})
		}
	} else {
		playedURL := fmt.Sprintf("%s/Users/%s/PlayedItems/%s?api_key=%s", base, url.PathEscape(providerUserID), url.PathEscape(itemID), url.QueryEscape(token))
		response, err = Request(ctx, "POST", playedURL, resolveIP, map[string]string{"x-emby-token": token})
	}
	if err != nil {
		return err
	}
	if !response.OK {
		return fmt.Errorf("Target server rejected the update (%d)", response.Status)
	}
	return nil
}

func (s *Service) logSync(ctx context.Context, row watchRow, source, target connection, targetUserID string, targetItemID *string, errorMessage *string) error {
	now := s.now()
	var itemValue any
	if targetItemID != nil {
		itemValue = *targetItemID
	}
	var errorValue any
	var syncedValue any
	status := "ok"
	if errorMessage != nil {
		status = "error"
		message := *errorMessage
		if len(message) > 500 {
			message = message[:500]
		}
		errorValue = message
	} else {
		syncedValue = now
	}
	_, err := s.db.Exec(ctx,
		`INSERT INTO watch_sync_log (id, watch_id, source_connection_id, target_connection_id, target_user_id, target_item_id, status, error, attempts, synced_at, last_attempt_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?)
		 ON CONFLICT(watch_id, target_connection_id, target_user_id) DO UPDATE SET
		   status = excluded.status, error = excluded.error, target_item_id = excluded.target_item_id,
		   attempts = watch_sync_log.attempts + 1, synced_at = excluded.synced_at, last_attempt_at = excluded.last_attempt_at`,
		ids.NewULID(), row.ID, source.ID, target.ID, targetUserID, itemValue, status, errorValue, syncedValue, now)
	return err
}
