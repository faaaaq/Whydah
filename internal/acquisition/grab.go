package acquisition

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	whydahdb "github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/downloads"
	"github.com/faaaaq/whydah/internal/evaluation"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/release"
)

// GrabResult is returned by grab operations.
type GrabResult struct {
	GrabID             string `json:"grabId"`
	DownloadID         string `json:"downloadId"`
	ClientID           string `json:"clientId"`
	ClientName         string `json:"clientName"`
	DownloadIDExternal string `json:"downloadIdExternal"`
}

// GrabExtra holds optional grab metadata.
type GrabExtra struct {
	EpisodeIDs        []string
	VersionID         *string
	EvaluationReasons any
	Score             int
	Season            *int
	TorrentSource     *downloads.AddSource
}

// GrabManualInput is the input for GrabManualTorrent.
type GrabManualInput struct {
	Title   string
	Source  downloads.AddSource
	Season  *int
	Episode *int
}

// GrabStandaloneOptions configures GrabStandalone.
type GrabStandaloneOptions struct {
	ClientID *string
	Score    int
	Reasons  any
}

type clientRow struct {
	ID          string
	Name        string
	Kind        string
	Engine      string
	Priority    int
	Category    *string
	DownloadDir *string
}

func missingClientError(kind string) error {
	label := "torrent"
	if kind == "usenet" {
		label = "Usenet"
	}
	return apierr.New("no_download_client", fmt.Sprintf("No %s download client is configured. Add one in Settings → Download Clients.", label), 400, nil)
}

func nonEmpty(value *string) bool { return value != nil && *value != "" }

func nonEmptyAny(values ...*string) bool {
	for _, value := range values {
		if nonEmpty(value) {
			return true
		}
	}
	return false
}

func nullableString(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}

func releaseKind(rel release.ParsedRelease) string {
	if nonEmpty(rel.NzbURL) || (rel.DownloadURL != nil && strings.Contains(*rel.DownloadURL, "nzb")) {
		return "usenet"
	}
	return "torrent"
}

func (s *Service) emitGrabbed(ctx context.Context, grabID string, itemID *string, title, clientID string) {
	if s.events == nil {
		return
	}
	payload := map[string]any{
		"grabId": grabID, "releaseTitle": title, "clientId": clientID,
	}
	if itemID != nil {
		payload["itemId"] = *itemID
	}
	s.events.Emit(ctx, "release.grabbed", payload)
}

func (s *Service) defaultCategoryValue(ctx context.Context) (string, error) {
	if s.defaultCategory != nil {
		return s.defaultCategory(ctx), nil
	}
	if s.settings != nil {
		loaded, err := s.settings.Load(ctx, false)
		if err != nil {
			return "", err
		}
		if loaded.Downloads.Category != "" {
			return loaded.Downloads.Category, nil
		}
	}
	return "whydah", nil
}

// GrabParsed grabs a parsed release for a library item.
func (s *Service) GrabParsed(ctx context.Context, itemID string, rel release.ParsedRelease, source string, extra GrabExtra) (GrabResult, error) {
	if !nonEmptyAny(rel.DownloadURL, rel.MagnetURL, rel.InfoHash) && extra.TorrentSource == nil {
		return GrabResult{}, apierr.BadRequest("Release has no download link (magnet, torrent or NZB)", nil)
	}
	if source != "manual" && s.settings != nil {
		var itemKind string
		err := s.db.QueryRow(ctx, `SELECT kind FROM library_items WHERE id = ?`, itemID).Scan(&itemKind)
		if err == nil && itemKind == "anime" {
			loaded, err := s.settings.Load(ctx, false)
			if err != nil {
				return GrabResult{}, err
			}
			if loaded.Anime.AudioPolicy != "" && loaded.Anime.AudioPolicy != "any" {
				audio := evaluation.EvaluateAudioPolicy(
					evaluation.NamedAudioPolicy(loaded.Anime.AudioPolicy),
					rel.AudioLanguages,
					evaluation.AudioPolicyOptions{AllowUnverified: loaded.Anime.AllowUnverifiedAudio, TitleText: rel.Title},
				)
				if !audio.Satisfied {
					return GrabResult{}, apierr.New("audio_policy_blocked", audio.Reason, 409, audio)
				}
			}
		}
	}
	kind := releaseKind(rel)
	client, err := s.route(ctx, rel, kind)
	if err != nil {
		return GrabResult{}, err
	}
	decisionID := ids.NewULID()
	grabID := ids.NewULID()
	now := nowMillis()
	decisionRelease := map[string]any{
		"title":   rel.Title,
		"size":    rel.SizeBytes,
		"quality": rel.Resolution,
		"audio":   rel.AudioLanguages,
	}
	if rel.ReleaseGroup != nil {
		decisionRelease["group"] = *rel.ReleaseGroup
	}
	releaseJSON, _ := json.Marshal(decisionRelease)
	reasons := extra.EvaluationReasons
	if reasons == nil {
		reasons = []any{}
	}
	reasonsJSON, _ := json.Marshal(reasons)
	var episodeID any
	if len(extra.EpisodeIDs) > 0 {
		episodeID = extra.EpisodeIDs[0]
	}
	if _, err := s.db.Exec(ctx,
		`INSERT INTO release_decisions (id, item_id, episode_id, version_id, source, indexer_id, release, score, accepted, reasons, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?)`,
		decisionID, itemID, episodeID, nullableString(extra.VersionID), source, nullableString(rel.IndexerID),
		string(releaseJSON), extra.Score, string(reasonsJSON), now); err != nil {
		return GrabResult{}, err
	}
	added, err := s.addToClient(ctx, client, rel, kind, []string{"whydah", itemID}, extra.TorrentSource)
	if err != nil {
		if _, insertErr := s.db.Exec(ctx,
			`INSERT INTO grabs (id, decision_id, download_client_id, download_id, added_at, status, failure_reason)
			 VALUES (?, ?, ?, NULL, ?, 'failed', ?)`, grabID, decisionID, client.ID, now, err.Error()); insertErr != nil && s.logger != nil {
			s.logger.Warn("could not record failed grab", "err", insertErr)
		}
		_ = s.activity(ctx, "error", "grab", fmt.Sprintf(`Failed to add "%s"`, rel.Title), err.Error(), &itemID, &grabID)
		return GrabResult{}, err
	}
	var existingID string
	var existingGrab sql.NullString
	err = s.db.QueryRow(ctx, `SELECT id, grab_id FROM downloads WHERE client_id = ? AND external_id = ?`, client.ID, added.ID).Scan(&existingID, &existingGrab)
	if err == nil {
		resultGrab := grabID
		if existingGrab.Valid && existingGrab.String != "" {
			resultGrab = existingGrab.String
		}
		return GrabResult{GrabID: resultGrab, DownloadID: existingID, ClientID: client.ID, ClientName: client.Name, DownloadIDExternal: added.ID}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return GrabResult{}, err
	}
	downloadRowID := ids.NewULID()
	err = s.db.Tx(ctx, func(tx *whydahdb.Raw) error {
		if _, err := tx.Exec(ctx,
			`INSERT INTO grabs (id, decision_id, download_client_id, download_id, added_at, status) VALUES (?, ?, ?, ?, ?, 'queued')`,
			grabID, decisionID, client.ID, added.ID, now); err != nil {
			return err
		}
		_, err := tx.Exec(ctx,
			`INSERT INTO downloads (id, grab_id, client_id, external_id, title, kind, size, status, category, last_update_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, 'downloading', ?, ?)`,
			downloadRowID, grabID, client.ID, added.ID, rel.Title, kind, rel.SizeBytes, nullableString(client.Category), now)
		return err
	})
	if err != nil {
		return GrabResult{}, err
	}
	if err := s.activity(ctx, "info", "grab", fmt.Sprintf(`Grabbed "%s"`, rel.Title),
		fmt.Sprintf("via %s → %s", valueOr(rel.IndexerName, "manual"), client.Name), &itemID, &grabID); err != nil {
		return GrabResult{}, err
	}
	s.emitGrabbed(ctx, grabID, &itemID, rel.Title, client.ID)
	return GrabResult{GrabID: grabID, DownloadID: downloadRowID, ClientID: client.ID, ClientName: client.Name, DownloadIDExternal: added.ID}, nil
}

// GrabManualTorrent grabs a user-supplied torrent/link for an item.
func (s *Service) GrabManualTorrent(ctx context.Context, itemID string, input GrabManualInput) (GrabResult, error) {
	var itemKind string
	err := s.db.QueryRow(ctx, `SELECT kind FROM library_items WHERE id = ?`, itemID).Scan(&itemKind)
	if errors.Is(err, sql.ErrNoRows) {
		return GrabResult{}, apierr.NotFound("Library item")
	}
	if err != nil {
		return GrabResult{}, err
	}
	rel := release.ParseReleaseName(input.Title, release.ParseContext{})
	title := input.Title
	rel.Title = title
	rel.SizeBytes = 0
	rel.Freeleech = false
	switch input.Source.Type {
	case "file":
		hash := downloads.InfoHashFromTorrent(input.Source.Bytes)
		if hash == "" {
			return GrabResult{}, apierr.BadRequest("That file is not a valid .torrent", nil)
		}
		rel.InfoHash = &hash
	case "magnet":
		value := input.Source.Value
		rel.MagnetURL = &value
	case "url":
		value := input.Source.Value
		rel.DownloadURL = &value
	}
	var episodeIDs []string
	if itemKind != "movie" && input.Season != nil && input.Episode != nil {
		var episodeID string
		err := s.db.QueryRow(ctx,
			`SELECT id FROM episodes WHERE item_id = ? AND season_number = ? AND episode_number = ?`,
			itemID, *input.Season, *input.Episode).Scan(&episodeID)
		if err == nil {
			episodeIDs = []string{episodeID}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return GrabResult{}, err
		}
	}
	torrentSource := input.Source
	return s.GrabParsed(ctx, itemID, rel, "manual", GrabExtra{
		EpisodeIDs: episodeIDs, Season: input.Season, TorrentSource: &torrentSource,
		EvaluationReasons: []any{map[string]any{"rule": "Manual torrent", "status": "pass", "detail": "User-supplied .torrent or link"}},
		Score:             0,
	})
}

// GrabStandalone grabs a release that is not tied to a library item.
func (s *Service) GrabStandalone(ctx context.Context, rel release.ParsedRelease, source string, opts GrabStandaloneOptions) (GrabResult, error) {
	if !nonEmptyAny(rel.DownloadURL, rel.MagnetURL, rel.InfoHash) {
		return GrabResult{}, apierr.BadRequest("Release has no download link (magnet, torrent or NZB)", nil)
	}
	kind := releaseKind(rel)
	var client clientRow
	var err error
	if opts.ClientID != nil && *opts.ClientID != "" {
		client, err = s.clientByID(ctx, *opts.ClientID, kind)
	} else {
		client, err = s.route(ctx, rel, kind)
	}
	if err != nil {
		return GrabResult{}, err
	}
	decisionID := ids.NewULID()
	grabID := ids.NewULID()
	now := nowMillis()
	decisionRelease := map[string]any{
		"title":      rel.Title,
		"size":       rel.SizeBytes,
		"quality":    rel.Resolution,
		"audio":      rel.AudioLanguages,
		"standalone": true,
	}
	if rel.ReleaseGroup != nil {
		decisionRelease["group"] = *rel.ReleaseGroup
	}
	releaseJSON, _ := json.Marshal(decisionRelease)
	reasons := opts.Reasons
	if reasons == nil {
		reasons = []any{}
	}
	reasonsJSON, _ := json.Marshal(reasons)
	if _, err := s.db.Exec(ctx,
		`INSERT INTO release_decisions (id, item_id, episode_id, version_id, source, indexer_id, release, score, accepted, reasons, created_at)
		 VALUES (?, NULL, NULL, NULL, ?, ?, ?, ?, 1, ?, ?)`,
		decisionID, source, nullableString(rel.IndexerID), string(releaseJSON), opts.Score, string(reasonsJSON), now); err != nil {
		return GrabResult{}, err
	}
	added, err := s.addToClient(ctx, client, rel, kind, []string{"whydah", "announcement"}, nil)
	if err != nil {
		if _, insertErr := s.db.Exec(ctx,
			`INSERT INTO grabs (id, decision_id, download_client_id, download_id, added_at, status, failure_reason)
			 VALUES (?, ?, ?, NULL, ?, 'failed', ?)`, grabID, decisionID, client.ID, now, err.Error()); insertErr != nil && s.logger != nil {
			s.logger.Warn("could not record failed grab", "err", insertErr)
		}
		return GrabResult{}, err
	}
	downloadRowID := ids.NewULID()
	err = s.db.Tx(ctx, func(tx *whydahdb.Raw) error {
		if _, err := tx.Exec(ctx,
			`INSERT INTO grabs (id, decision_id, download_client_id, download_id, added_at, status) VALUES (?, ?, ?, ?, ?, 'queued')`,
			grabID, decisionID, client.ID, added.ID, now); err != nil {
			return err
		}
		_, err := tx.Exec(ctx,
			`INSERT INTO downloads (id, grab_id, client_id, external_id, title, kind, size, status, category, last_update_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, 'downloading', ?, ?)`,
			downloadRowID, grabID, client.ID, added.ID, rel.Title, kind, rel.SizeBytes, nullableString(client.Category), now)
		return err
	})
	if err != nil {
		return GrabResult{}, err
	}
	if err := s.activity(ctx, "info", "grab", fmt.Sprintf(`Grabbed "%s"`, rel.Title),
		fmt.Sprintf("announcement → %s", client.Name), rel.IndexerID, &grabID); err != nil {
		return GrabResult{}, err
	}
	s.emitGrabbed(ctx, grabID, nil, rel.Title, client.ID)
	return GrabResult{GrabID: grabID, DownloadID: downloadRowID, ClientID: client.ID, ClientName: client.Name, DownloadIDExternal: added.ID}, nil
}

func nowMillis() int64 { return time.Now().UnixMilli() }

func valueOr(value *string, fallback string) string {
	if value != nil && *value != "" {
		return *value
	}
	return fallback
}

func (s *Service) addToClient(ctx context.Context, client clientRow, rel release.ParsedRelease, kind string, tags []string, torrentSource *downloads.AddSource) (downloads.AddResult, error) {
	if s.clients == nil {
		return downloads.AddResult{}, missingClientError(kind)
	}
	adapter, ok := s.clients.TryGet(client.ID)
	if !ok || adapter == nil {
		return downloads.AddResult{}, apierr.New("no_download_client", fmt.Sprintf("Download client %q is not available", client.Name), 400, nil)
	}
	var category *string
	if client.Category != nil {
		category = client.Category
	} else {
		value, err := s.defaultCategoryValue(ctx)
		if err != nil {
			return downloads.AddResult{}, err
		}
		category = &value
	}
	title := rel.Title
	base := downloads.AddRequest{
		Kind: kind, Title: &title, Category: category, Tags: tags, SavePath: client.DownloadDir,
	}
	if torrentSource != nil {
		base.Source = *torrentSource
		return adapter.Add(ctx, base)
	}
	if nonEmpty(rel.MagnetURL) {
		base.Source = downloads.AddSource{Type: "magnet", Value: *rel.MagnetURL}
		return adapter.Add(ctx, base)
	}
	var url string
	if rel.NzbURL != nil {
		url = *rel.NzbURL
	} else if rel.DownloadURL != nil {
		url = *rel.DownloadURL
	}
	if url == "" {
		return downloads.AddResult{}, apierr.BadRequest("Release has no download link (magnet, torrent or NZB)", nil)
	}
	if kind == "torrent" && rel.IndexerID != nil && s.indexers != nil {
		bytes, err := s.indexers.FetchTorrent(ctx, *rel.IndexerID, url)
		if err != nil {
			if s.logger != nil {
				s.logger.Warn("could not fetch torrent with the indexer session; falling back to URL", "err", err, "indexer", *rel.IndexerID)
			}
		} else if len(bytes) > 0 {
			base.Source = downloads.AddSource{Type: "file", Bytes: bytes}
			return adapter.Add(ctx, base)
		}
	}
	base.Source = downloads.AddSource{Type: "url", Value: url}
	return adapter.Add(ctx, base)
}

func scanClientRow(row *sql.Row) (clientRow, error) {
	var client clientRow
	var category, downloadDir sql.NullString
	err := row.Scan(&client.ID, &client.Name, &client.Kind, &client.Engine, &client.Priority, &category, &downloadDir)
	if err != nil {
		return client, err
	}
	if category.Valid {
		value := category.String
		client.Category = &value
	}
	if downloadDir.Valid {
		value := downloadDir.String
		client.DownloadDir = &value
	}
	return client, nil
}

func (s *Service) clientByID(ctx context.Context, id, kind string) (clientRow, error) {
	row := s.db.QueryRow(ctx,
		`SELECT id, name, kind, engine, priority, category, download_dir FROM download_clients WHERE id = ? AND enabled = 1`, id)
	client, err := scanClientRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return clientRow{}, missingClientError(kind)
	}
	return client, err
}

func jsTruthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		return typed != ""
	case float64:
		return typed != 0
	case int:
		return typed != 0
	case int64:
		return typed != 0
	default:
		return true
	}
}

func asNumber(value any) (float64, bool) {
	switch typed := value.(type) {
	case float64:
		return typed, true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	default:
		return 0, false
	}
}

func (s *Service) route(ctx context.Context, rel release.ParsedRelease, kind string) (clientRow, error) {
	rows, err := s.db.Query(ctx,
		`SELECT id, name, kind, engine, priority, category, download_dir FROM download_clients WHERE enabled = 1 AND kind = ? ORDER BY priority ASC`, kind)
	if err != nil {
		return clientRow{}, err
	}
	clients := []clientRow{}
	for rows.Next() {
		var client clientRow
		var category, downloadDir sql.NullString
		if err := rows.Scan(&client.ID, &client.Name, &client.Kind, &client.Engine, &client.Priority, &category, &downloadDir); err != nil {
			rows.Close()
			return clientRow{}, err
		}
		if category.Valid {
			value := category.String
			client.Category = &value
		}
		if downloadDir.Valid {
			value := downloadDir.String
			client.DownloadDir = &value
		}
		clients = append(clients, client)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return clientRow{}, err
	}
	rows.Close()
	if len(clients) == 0 {
		return clientRow{}, missingClientError(kind)
	}
	type routingRule struct {
		when     *string
		prefer   string
		clientID *string
	}
	ruleRows, err := s.db.Query(ctx, `SELECT "when" AS "when", prefer, client_id, sort_order FROM download_routing_rules WHERE enabled = 1 ORDER BY sort_order`)
	if err != nil {
		return clientRow{}, err
	}
	rules := []routingRule{}
	for ruleRows.Next() {
		var whenRaw, clientID sql.NullString
		var prefer string
		var sortOrder sql.NullInt64
		if err := ruleRows.Scan(&whenRaw, &prefer, &clientID, &sortOrder); err != nil {
			ruleRows.Close()
			return clientRow{}, err
		}
		rule := routingRule{prefer: prefer}
		if whenRaw.Valid && whenRaw.String != "" {
			value := whenRaw.String
			rule.when = &value
		}
		if clientID.Valid && clientID.String != "" {
			value := clientID.String
			rule.clientID = &value
		}
		rules = append(rules, rule)
	}
	if err := ruleRows.Err(); err != nil {
		ruleRows.Close()
		return clientRow{}, err
	}
	ruleRows.Close()
	for _, rule := range rules {
		condition := map[string]any{}
		if rule.when != nil {
			if err := json.Unmarshal([]byte(*rule.when), &condition); err != nil {
				continue
			}
		}
		if value, ok := condition["kind"]; ok && jsTruthy(value) {
			text, isText := value.(string)
			if !isText || text != kind {
				continue
			}
		}
		if value, ok := condition["freeleech"]; ok && jsTruthy(value) && !rel.Freeleech {
			continue
		}
		if value, ok := condition["indexerId"]; ok && jsTruthy(value) {
			text, isText := value.(string)
			if !isText || rel.IndexerID == nil || *rel.IndexerID != text {
				continue
			}
		}
		if value, ok := condition["resolution"]; ok && jsTruthy(value) {
			number, isNumber := asNumber(value)
			if !isNumber || int(number) != rel.Resolution {
				continue
			}
		}
		if rule.clientID != nil {
			for _, client := range clients {
				if client.ID == *rule.clientID {
					return client, nil
				}
			}
		}
		for _, client := range clients {
			if client.Kind == rule.prefer {
				return client, nil
			}
		}
	}
	return clients[0], nil
}

// ActiveReleaseTitles lists titles already downloading for an item.
func (s *Service) ActiveReleaseTitles(ctx context.Context, itemID string) (map[string]bool, error) {
	rows, err := s.db.Query(ctx,
		`SELECT d.title FROM downloads d
		 JOIN grabs g ON g.id = d.grab_id
		 JOIN release_decisions rd ON rd.id = g.decision_id
		 WHERE rd.item_id = ? AND d.status IN ('queued','downloading','completed','paused','stalled','moving')`, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string]bool{}
	for rows.Next() {
		var title string
		if err := rows.Scan(&title); err != nil {
			return nil, err
		}
		result[strings.ToLower(strings.TrimSpace(title))] = true
	}
	return result, rows.Err()
}

// HasActiveEpisode reports whether any of the episodes is already downloading.
func (s *Service) HasActiveEpisode(ctx context.Context, itemID string, episodeIDs []string) (bool, error) {
	if len(episodeIDs) == 0 {
		return false, nil
	}
	placeholders := strings.TrimRight(strings.Repeat("?,", len(episodeIDs)), ",")
	args := []any{itemID}
	for _, id := range episodeIDs {
		args = append(args, id)
	}
	var id string
	err := s.db.QueryRow(ctx,
		`SELECT d.id FROM downloads d
		 JOIN grabs g ON g.id = d.grab_id
		 JOIN release_decisions rd ON rd.id = g.decision_id
		 WHERE rd.item_id = ? AND rd.episode_id IN (`+placeholders+`)
		   AND d.status IN ('queued','downloading','completed','paused','stalled','moving')
		 LIMIT 1`, args...).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}
