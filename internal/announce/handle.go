package announce

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/acquisition"
	"github.com/faaaaq/whydah/internal/evaluation"
	"github.com/faaaaq/whydah/internal/filters"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/indexers"
	"github.com/faaaaq/whydah/internal/release"
	"github.com/faaaaq/whydah/internal/search"
)

// Start begins maintaining IRC source connections.
func (s *Service) Start(ctx context.Context) {
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return
	}
	s.started = true
	s.stopping = false
	s.mu.Unlock()
	s.syncIrc(ctx)
}

// Stop disconnects all IRC sources and cancels reconnects.
func (s *Service) Stop() {
	s.mu.Lock()
	s.stopping = true
	s.started = false
	timers := make([]*time.Timer, 0, len(s.reconnectTimers))
	for id, timer := range s.reconnectTimers {
		timer.Stop()
		delete(s.reconnectTimers, id)
		timers = append(timers, timer)
	}
	clients := make([]*IrcClient, 0, len(s.clients))
	for id, client := range s.clients {
		clients = append(clients, client)
		delete(s.clients, id)
	}
	s.mu.Unlock()
	for _, client := range clients {
		client.Close()
	}
}

func (s *Service) syncIrc(ctx context.Context) {
	s.mu.Lock()
	started := s.started
	s.mu.Unlock()
	if !started {
		return
	}
	sources, err := s.ListSources(ctx)
	if err != nil {
		if s.logger != nil {
			s.logger.Warn("could not list announce sources", "err", err)
		}
		return
	}
	wanted := map[string]AnnounceSourceRecord{}
	order := []string{}
	for _, source := range sources {
		if source.Kind != "irc" || !source.Enabled {
			continue
		}
		wanted[source.ID] = source
		order = append(order, source.ID)
	}
	s.mu.Lock()
	dropIDs := []string{}
	for id := range s.clients {
		if _, ok := wanted[id]; !ok {
			dropIDs = append(dropIDs, id)
		}
	}
	active := map[string]bool{}
	for id := range s.clients {
		active[id] = true
	}
	s.mu.Unlock()
	for _, id := range dropIDs {
		s.dropIrc(id)
	}
	for _, id := range order {
		if active[id] {
			continue
		}
		source := wanted[id]
		go s.connectIrc(source)
	}
}

func (s *Service) connectIrc(source AnnounceSourceRecord) {
	ctx := context.Background()
	s.mu.Lock()
	if s.stopping || s.clients[source.ID] != nil {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	host, port, tlsEnabled, nick, channels, _, _, _ := s.sourceIrcSettings(source)
	secrets, err := s.decryptSourceSecrets(ctx, source.ID)
	if err != nil {
		if s.logger != nil {
			s.logger.Warn("could not decrypt IRC source secrets", "source", source.Name, "err", err)
		}
		s.scheduleReconnect(source)
		return
	}
	serverPassword, _ := secretString(secrets, "serverPassword")
	nickservPassword, _ := secretString(secrets, "nickservPassword")
	client := NewIrcClient(IrcClientOptions{
		Host: host, Port: port, TLS: tlsEnabled, Nick: nick,
		ServerPassword: serverPassword, NickServPassword: nickservPassword,
		Channels: channels, Logger: s.logger,
		OnMessage: func(message IrcMessage) {
			go func() {
				_, err := s.HandleIrcLine(context.Background(), source, message.Text)
				if err != nil && s.logger != nil {
					s.logger.Warn("could not handle IRC announce line", "source", source.Name, "err", err)
				}
			}()
		},
		OnState: func(state, detail string) {
			s.setStatus(context.Background(), source.ID, state, detail)
			if state == "disconnected" {
				s.mu.Lock()
				stopping := s.stopping
				delete(s.clients, source.ID)
				s.mu.Unlock()
				if !stopping {
					s.scheduleReconnect(source)
				}
			}
		},
	})
	if err := client.Connect(); err != nil {
		if s.logger != nil {
			s.logger.Warn("IRC announce source failed to connect", "source", source.Name, "err", err)
		}
		s.scheduleReconnect(source)
		return
	}
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		client.Close()
		return
	}
	s.clients[source.ID] = client
	delete(s.reconnectAttempts, source.ID)
	s.mu.Unlock()
	if s.logger != nil {
		s.logger.Info("IRC announce source connected", "source", source.Name, "host", host, "channels", channels)
	}
}

func (s *Service) scheduleReconnect(source AnnounceSourceRecord) {
	s.mu.Lock()
	if s.stopping || s.reconnectTimers[source.ID] != nil {
		s.mu.Unlock()
		return
	}
	attempt := s.reconnectAttempts[source.ID]
	s.reconnectAttempts[source.ID] = attempt + 1
	exponent := attempt
	if exponent > 4 {
		exponent = 4
	}
	delayMs := 15_000 * (1 << exponent)
	if delayMs > 300_000 {
		delayMs = 300_000
	}
	timer := time.AfterFunc(time.Duration(delayMs)*time.Millisecond, func() {
		s.mu.Lock()
		delete(s.reconnectTimers, source.ID)
		s.mu.Unlock()
		go s.connectIrc(source)
	})
	s.reconnectTimers[source.ID] = timer
	s.mu.Unlock()
}

func (s *Service) dropIrc(id string) {
	s.mu.Lock()
	client := s.clients[id]
	delete(s.clients, id)
	timer := s.reconnectTimers[id]
	if timer != nil {
		timer.Stop()
		delete(s.reconnectTimers, id)
	}
	s.mu.Unlock()
	if client != nil {
		client.Close()
	}
}

// PollResult is returned by Poll.
type PollResult struct {
	Processed int   `json:"processed"`
	Matched   int   `json:"matched"`
	Grabbed   int   `json:"grabbed"`
	Entries   []any `json:"entries"`
}

// Poll fetches RSS sources and processes new releases.
func (s *Service) Poll(ctx context.Context) (PollResult, error) {
	sources, err := s.ListSources(ctx)
	if err != nil {
		return PollResult{}, err
	}
	result := PollResult{Entries: []any{}}
	for _, source := range sources {
		if !source.Enabled || source.Kind != "rss" {
			continue
		}
		indexerID, _ := settingsString(source.Settings, "indexerId")
		if indexerID == "" && source.IndexerID != nil {
			indexerID = *source.IndexerID
		}
		if indexerID == "" {
			continue
		}
		adapter, err := s.indexers.AdapterFor(ctx, indexerID)
		if err != nil {
			s.setStatus(ctx, source.ID, "error", err.Error())
			if s.logger != nil {
				s.logger.Warn("announcement RSS poll failed", "source", source.Name, "err", err)
			}
			continue
		}
		results, err := adapter.RSS(ctx, nil)
		if err != nil {
			s.setStatus(ctx, source.ID, "error", err.Error())
			if s.logger != nil {
				s.logger.Warn("announcement RSS poll failed", "source", source.Name, "err", err)
			}
			continue
		}
		s.setStatus(ctx, source.ID, "connected", "")
		_, _ = s.db.Exec(ctx, `UPDATE announce_sources SET last_event_at = ? WHERE id = ?`, s.now(), source.ID)
		for _, raw := range results {
			result.Processed++
			parsed := indexers.ToParsedRelease(raw, nil)
			outcome, err := s.handleRelease(ctx, source, parsed, raw.GUID, nil)
			if err != nil {
				if s.logger != nil {
					s.logger.Warn("announcement handling failed", "source", source.Name, "err", err)
				}
				continue
			}
			result.Matched += outcome.matched
			result.Grabbed += outcome.grabbed
			result.Entries = append(result.Entries, outcome.entries...)
		}
	}
	if result.Matched > 0 && s.events != nil {
		s.events.Emit(ctx, "announcement.matched", map[string]any{
			"announcementId": ids.NewULID(), "filterId": "batch",
			"releaseTitle": fmt.Sprintf("%d matches", result.Matched),
		})
	}
	return result, nil
}

// IrcHandleResult is returned by HandleIrcLine.
type IrcHandleResult struct {
	Matched int            `json:"matched"`
	Grabbed int            `json:"grabbed"`
	Parsed  ParsedAnnounce `json:"parsed"`
}

// HandleIrcLine parses and evaluates one IRC announce line.
func (s *Service) HandleIrcLine(ctx context.Context, source AnnounceSourceRecord, text string) (IrcHandleResult, error) {
	_, _, _, _, _, regex, tracker, settingsIndexer := s.sourceIrcSettings(source)
	parsed := ParseAnnounceLine(text, regex)
	if parsed.Title == "" || len(parsed.Title) < 3 {
		return IrcHandleResult{Matched: 0, Grabbed: 0, Parsed: parsed}, nil
	}
	_, _ = s.db.Exec(ctx, `UPDATE announce_sources SET last_event_at = ? WHERE id = ?`, s.now(), source.ID)
	var downloadURL *string
	preset := IrcPreset(tracker)
	if preset != nil && preset.Details != nil && parsed.DetailsURL != nil {
		if re, err := regexp.Compile("(?i)" + preset.Details.Pattern); err == nil {
			if match := re.FindStringSubmatch(*parsed.DetailsURL); len(match) > 1 {
				value := strings.ReplaceAll(preset.Details.DownloadTemplate, "{id}", match[1])
				downloadURL = &value
			}
		}
	}
	rel := release.ParseReleaseName(parsed.Title, release.ParseContext{})
	if parsed.SizeBytes != nil {
		rel.SizeBytes = *parsed.SizeBytes
	} else {
		rel.SizeBytes = 0
	}
	if settingsIndexer != nil && *settingsIndexer != "" {
		rel.IndexerID = settingsIndexer
	} else if source.IndexerID != nil {
		value := *source.IndexerID
		rel.IndexerID = &value
	}
	indexerName := source.Name
	rel.IndexerName = &indexerName
	rel.Freeleech = parsed.Freeleech
	rel.DownloadURL = downloadURL
	guid := "irc:" + parsed.Title
	outcome, err := s.handleRelease(ctx, source, rel, guid, &parsed)
	if err != nil {
		return IrcHandleResult{Matched: 0, Grabbed: 0, Parsed: parsed}, err
	}
	return IrcHandleResult{Matched: outcome.matched, Grabbed: outcome.grabbed, Parsed: parsed}, nil
}

type releaseOutcome struct {
	matched int
	grabbed int
	entries []any
}

func (s *Service) handleRelease(ctx context.Context, source AnnounceSourceRecord, rel release.ParsedRelease, guid string, parsed *ParsedAnnounce) (releaseOutcome, error) {
	dbGuid := source.ID + ":" + guid
	if len(dbGuid) > 500 {
		dbGuid = dbGuid[:500]
	}
	if s.isSeen(ctx, source.ID, dbGuid) {
		return releaseOutcome{entries: []any{}}, nil
	}
	s.markSeen(ctx, source.ID, dbGuid)
	allFilters, err := s.ListFilters(ctx)
	if err != nil {
		return releaseOutcome{}, err
	}
	filterList := []FilterRow{}
	for _, filter := range allFilters {
		if filter.Enabled && FilterApplies(filter.SourceIDs, source) {
			filterList = append(filterList, filter)
		}
	}
	outcome := releaseOutcome{entries: []any{}}
	for _, filter := range filterList {
		ageDays := 0.0
		if rel.PublishDate != nil {
			ageDays = float64(s.now()-*rel.PublishDate) / 86_400_000
		}
		tracker := source.Name
		evaluationResult := EvaluateFilter(filter.Filter, FilterContext{Release: rel, Tracker: &tracker, AgeDays: &ageDays})
		partial := false
		for _, condition := range evaluationResult.Conditions {
			if condition.Passed {
				partial = true
				break
			}
		}
		if !evaluationResult.Matched {
			if partial {
				if err := s.record(ctx, source, rel, guid, filter, evaluationResult, false, evaluationResult.Reason, "rejected"); err != nil {
					return outcome, err
				}
			}
			continue
		}
		outcome.matched++
		if filter.DryRun {
			if err := s.record(ctx, source, rel, guid, filter, evaluationResult, false, "Simulation only (dry run)", "simulated"); err != nil {
				return outcome, err
			}
			outcome.entries = append(outcome.entries, map[string]any{
				"filter": filter.Name, "release": rel.Title, "evaluation": evaluationResult, "dryRun": true,
			})
			continue
		}
		if filter.Action.Type != "acquire" && s.inCooldown(filter) {
			if err := s.record(ctx, source, rel, guid, filter, evaluationResult, false, fmt.Sprintf("Cooldown active (%ds)", filter.CooldownSec), "cooldown"); err != nil {
				return outcome, err
			}
			continue
		}
		if filter.Action.Type == "notify" {
			if s.notify != nil {
				s.notify(ctx, "Announcement matched: "+filter.Name, rel.Title)
			}
			if err := s.record(ctx, source, rel, guid, filter, evaluationResult, false, "Notification sent", "notified"); err != nil {
				return outcome, err
			}
			continue
		}
		if filter.Action.Type == "acquire" {
			acquireOutcome := s.acquireForLibrary(ctx, source, rel, guid, filter, evaluationResult)
			if acquireOutcome.Grabbed {
				outcome.grabbed++
			}
			outcome.entries = append(outcome.entries, map[string]any{
				"filter": filter.Name, "release": rel.Title, "evaluation": evaluationResult,
				"grabbed": acquireOutcome.Grabbed, "status": acquireOutcome.Status, "reason": acquireOutcome.Reason,
			})
			continue
		}
		resolved, err := s.resolveRelease(ctx, rel, filter)
		if err != nil {
			if recordErr := s.record(ctx, source, rel, guid, filter, evaluationResult, false, "Grab failed: "+err.Error(), "failed"); recordErr != nil {
				return outcome, recordErr
			}
			continue
		}
		if resolved == nil {
			if err := s.record(ctx, source, rel, guid, filter, evaluationResult, false, "Could not resolve a download link from the tracker", "failed"); err != nil {
				return outcome, err
			}
			continue
		}
		if filter.Action.ItemID != nil && *filter.Action.ItemID != "" {
			_, err = s.acquisition.GrabParsed(ctx, *filter.Action.ItemID, *resolved, "announcement", acquisition.GrabExtra{
				Score: evaluationResult.Score, EvaluationReasons: evaluationResult.Conditions,
			})
		} else {
			clientID := filter.ClientID
			if clientID == nil {
				clientID = filter.Action.ClientID
			}
			_, err = s.acquisition.GrabStandalone(ctx, *resolved, "announcement", acquisition.GrabStandaloneOptions{
				ClientID: clientID, Score: evaluationResult.Score, Reasons: evaluationResult.Conditions,
			})
		}
		if err != nil {
			if recordErr := s.record(ctx, source, rel, guid, filter, evaluationResult, false, "Grab failed: "+err.Error(), "failed"); recordErr != nil {
				return outcome, recordErr
			}
			continue
		}
		outcome.grabbed++
		s.mu.Lock()
		s.lastAction[filter.ID] = s.now()
		s.mu.Unlock()
		detail := "Grabbed standalone"
		if filter.Action.ItemID != nil && *filter.Action.ItemID != "" {
			detail = "Grabbed for item"
		}
		if err := s.record(ctx, source, rel, guid, filter, evaluationResult, true, detail, "grabbed"); err != nil {
			return outcome, err
		}
		outcome.entries = append(outcome.entries, map[string]any{
			"filter": filter.Name, "release": rel.Title, "evaluation": evaluationResult, "grabbed": true,
		})
	}
	_ = parsed
	return outcome, nil
}

func (s *Service) inCooldown(filter FilterRow) bool {
	s.mu.Lock()
	last := s.lastAction[filter.ID]
	s.mu.Unlock()
	return last != 0 && s.now()-last < int64(filter.CooldownSec)*1000
}

// AcquireOutcome is the result of library-aware acquisition.
type AcquireOutcome struct {
	Grabbed bool   `json:"grabbed"`
	Status  string `json:"status"`
	Reason  string `json:"reason"`
}

func (s *Service) acquireForLibrary(ctx context.Context, source AnnounceSourceRecord, rel release.ParsedRelease, guid string, filter FilterRow, evaluationResult FilterResult) AcquireOutcome {
	record := func(grabbed bool, reason, status string) AcquireOutcome {
		_ = s.record(ctx, source, rel, guid, filter, evaluationResult, grabbed, reason, status)
		return AcquireOutcome{Grabbed: grabbed, Status: status, Reason: reason}
	}
	if s.search == nil {
		return record(false, "Library-aware acquisition is not configured", "failed")
	}
	rows, err := s.db.Query(ctx, `SELECT id, title, year FROM library_items WHERE monitored = 1`)
	if err != nil {
		return record(false, err.Error(), "failed")
	}
	type candidateItem struct {
		id    string
		title string
		year  *int
	}
	items := []candidateItem{}
	for rows.Next() {
		var item candidateItem
		var year sql.NullInt64
		if err := rows.Scan(&item.id, &item.title, &year); err != nil {
			rows.Close()
			return record(false, err.Error(), "failed")
		}
		if year.Valid {
			value := int(year.Int64)
			item.year = &value
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return record(false, err.Error(), "failed")
	}
	rows.Close()
	type matchedItem struct {
		item  candidateItem
		match evaluation.TitleMatch
	}
	matched := []matchedItem{}
	for _, item := range items {
		match := evaluation.MatchTitle(rel.CleanTitle, evaluation.TitleTarget{Titles: []string{item.title}, Year: item.year}, rel.Year)
		if match.Matched && match.Score >= 85 {
			matched = append(matched, matchedItem{item: item, match: match})
		}
	}
	sort.SliceStable(matched, func(i, j int) bool { return matched[i].match.Score > matched[j].match.Score })
	if len(matched) == 0 {
		return record(false, "No monitored library item matches this release", "unmatched")
	}
	evaluations := []*search.AnnouncedReleaseEvaluation{}
	for _, entry := range matched {
		result, err := s.search.EvaluateAnnouncedRelease(ctx, entry.item.id, rel)
		if err != nil {
			if s.logger != nil {
				s.logger.Warn("announcement evaluation failed", "err", err, "itemId", entry.item.id, "release", rel.Title)
			}
			continue
		}
		if result != nil {
			evaluations = append(evaluations, result)
		}
	}
	if len(evaluations) == 0 {
		return record(false, fmt.Sprintf(`Matched "%s" but it has no monitored missing episode for this release`, matched[0].item.title), "unmatched")
	}
	accepted := []*search.AnnouncedReleaseEvaluation{}
	for _, entry := range evaluations {
		if entry.Evaluation.Accepted {
			accepted = append(accepted, entry)
		}
	}
	sort.SliceStable(accepted, func(i, j int) bool { return accepted[i].Evaluation.Score > accepted[j].Evaluation.Score })
	if len(accepted) > 0 {
		chosen := accepted[0]
		label := strings.TrimSpace(chosen.Item.Title + " " + chosen.Label)
		var queueErr error
		tryGrab := func() (AcquireOutcome, error) {
			if len(chosen.EpisodeIDs) > 0 {
				active, err := s.acquisition.HasActiveEpisode(ctx, chosen.Item.ID, chosen.EpisodeIDs)
				if err != nil {
					return AcquireOutcome{}, err
				}
				if active {
					return record(false, label+" is already downloading", "skipped"), nil
				}
			} else {
				active, err := s.acquisition.ActiveReleaseTitles(ctx, chosen.Item.ID)
				if err != nil {
					return AcquireOutcome{}, err
				}
				if len(active) > 0 {
					return record(false, label+" is already downloading", "skipped"), nil
				}
			}
			resolved, err := s.resolveRelease(ctx, rel, filter)
			if err != nil {
				return AcquireOutcome{}, err
			}
			if resolved == nil {
				queued := s.requestFallbackSearch(ctx, chosen)
				reason := fmt.Sprintf(`Accepted for "%s" but no download link could be resolved`, chosen.Item.Title)
				if queued {
					reason += "; queued a targeted search"
				}
				status := "failed"
				if queued {
					status = "searched"
				}
				return record(false, reason, status), nil
			}
			if _, err := s.acquisition.GrabParsed(ctx, chosen.Item.ID, *resolved, "announcement", acquisition.GrabExtra{
				EpisodeIDs: chosen.EpisodeIDs, Season: chosen.Season,
				Score: chosen.Evaluation.Score, EvaluationReasons: chosen.Evaluation.Reasons,
			}); err != nil {
				return AcquireOutcome{}, err
			}
			s.mu.Lock()
			s.lastAction[filter.ID] = s.now()
			s.mu.Unlock()
			return record(true, fmt.Sprintf(`Grabbed for "%s" (%s)`, chosen.Item.Title, chosen.Label), "grabbed"), nil
		}
		outcome, err := tryGrab()
		if err != nil {
			queueErr = err
		}
		if err == nil {
			return outcome
		}
		queued := s.requestFallbackSearch(ctx, chosen)
		reason := fmt.Sprintf(`Grab failed for "%s": %s`, chosen.Item.Title, queueErr.Error())
		if queued {
			reason += "; queued a targeted search"
		}
		status := "failed"
		if queued {
			status = "searched"
		}
		return record(false, reason, status)
	}
	bestList := append([]*search.AnnouncedReleaseEvaluation{}, evaluations...)
	sort.SliceStable(bestList, func(i, j int) bool { return bestList[i].Evaluation.Score > bestList[j].Evaluation.Score })
	best := bestList[0]
	queued := s.requestFallbackSearch(ctx, best)
	summary := best.Evaluation.Summary
	if summary == "" {
		for _, reason := range best.Evaluation.Reasons {
			if reason.Status == "fail" {
				summary = reason.Detail
				break
			}
		}
	}
	if summary == "" {
		summary = "rejected"
	}
	reason := fmt.Sprintf(`Rejected for "%s" (%s): %s`, best.Item.Title, best.Label, summary)
	if queued {
		reason += "; queued a targeted search"
	}
	status := "rejected"
	if queued {
		status = "searched"
	}
	return record(false, reason, status)
}

func (s *Service) requestFallbackSearch(ctx context.Context, entry *search.AnnouncedReleaseEvaluation) bool {
	if s.requestSearch == nil {
		return false
	}
	complete := entry.Target != nil && entry.Target.CompleteSeriesAllowed
	pack := entry.Target != nil && (entry.Target.SeasonPackAllowed || complete)
	var episode *int
	if !pack && entry.Target != nil && len(entry.Target.Episodes) > 0 {
		value := entry.Target.Episodes[0]
		episode = &value
	}
	scope := "auto"
	if complete {
		scope = "series"
	} else if episode != nil {
		scope = "episode"
	} else if entry.Season != nil {
		scope = "season"
	}
	seasonLabel := "all"
	if entry.Season != nil {
		seasonLabel = strconv.Itoa(*entry.Season)
	}
	episodeLabel := "all"
	if episode != nil {
		episodeLabel = strconv.Itoa(*episode)
	}
	key := fmt.Sprintf("%s:%s:%s:%s", entry.Item.ID, scope, seasonLabel, episodeLabel)
	now := s.now()
	s.mu.Lock()
	last := s.searchFallback[key]
	s.mu.Unlock()
	if last != 0 && now-last < 10*60_000 {
		return false
	}
	if err := s.requestSearch(ctx, entry.Item.ID, entry.Season, episode, scope); err != nil {
		if s.logger != nil {
			s.logger.Warn("could not queue announcement fallback search", "err", err, "itemId", entry.Item.ID)
		}
		return false
	}
	s.mu.Lock()
	s.searchFallback[key] = now
	if len(s.searchFallback) > 1000 {
		cutoff := now - 6*3_600_000
		for fallbackKey, at := range s.searchFallback {
			if at < cutoff {
				delete(s.searchFallback, fallbackKey)
			}
		}
	}
	s.mu.Unlock()
	return true
}

func hasReleaseLink(rel release.ParsedRelease) bool {
	return (rel.DownloadURL != nil && *rel.DownloadURL != "") ||
		(rel.MagnetURL != nil && *rel.MagnetURL != "") ||
		(rel.InfoHash != nil && *rel.InfoHash != "")
}

func (s *Service) resolveRelease(ctx context.Context, rel release.ParsedRelease, filter FilterRow) (*release.ParsedRelease, error) {
	if hasReleaseLink(rel) {
		return &rel, nil
	}
	var indexerID *string
	if rel.IndexerID != nil && *rel.IndexerID != "" {
		value := *rel.IndexerID
		indexerID = &value
	} else {
		indexerID = extractIndexerID(filter)
	}
	if indexerID == nil || *indexerID == "" || s.indexers == nil {
		return nil, nil
	}
	adapter, err := s.indexers.AdapterFor(ctx, *indexerID)
	if err != nil {
		return nil, err
	}
	var found *indexers.Result
	if resolver, ok := adapter.(indexers.TitleResolver); ok {
		found, err = resolver.ResolveByTitle(ctx, rel.Title)
	} else {
		limit := 10
		results, searchErr := adapter.Search(ctx, indexers.SearchRequest{Query: rel.Title, Limit: &limit})
		err = searchErr
		if len(results) > 0 {
			match := results[0]
			found = &match
		}
	}
	if err != nil {
		return nil, err
	}
	if found == nil {
		return nil, nil
	}
	parsed := indexers.ToParsedRelease(*found, nil)
	parsed.IndexerID = indexerID
	indexerName := found.IndexerName
	parsed.IndexerName = &indexerName
	return &parsed, nil
}

// SimulateEntry is one simulated filter result.
type SimulateEntry struct {
	Title      string       `json:"title"`
	Evaluation FilterResult `json:"evaluation"`
}

// Simulate evaluates a filter against source samples.
func (s *Service) Simulate(ctx context.Context, filter filters.Node, sourceIDs []string, lines []string) []SimulateEntry {
	out := []SimulateEntry{}
	sources, err := s.ListSources(ctx)
	if err != nil {
		return out
	}
	containsID := func(id string) bool {
		if len(sourceIDs) == 0 {
			return false
		}
		for _, candidate := range sourceIDs {
			if candidate == id {
				return true
			}
		}
		return false
	}
	for _, source := range sources {
		if !source.Enabled || (len(sourceIDs) > 0 && !containsID(source.ID)) {
			continue
		}
		if source.Kind == "rss" {
			indexerID, _ := settingsString(source.Settings, "indexerId")
			if indexerID == "" && source.IndexerID != nil {
				indexerID = *source.IndexerID
			}
			if indexerID == "" || s.indexers == nil {
				continue
			}
			adapter, err := s.indexers.AdapterFor(ctx, indexerID)
			if err != nil {
				if s.logger != nil {
					s.logger.Warn("simulation fetch failed", "source", source.Name, "err", err)
				}
				continue
			}
			results, err := adapter.RSS(ctx, nil)
			if err != nil {
				if s.logger != nil {
					s.logger.Warn("simulation fetch failed", "source", source.Name, "err", err)
				}
				continue
			}
			if len(results) > 100 {
				results = results[:100]
			}
			tracker := source.Name
			for _, raw := range results {
				parsed := indexers.ToParsedRelease(raw, nil)
				out = append(out, SimulateEntry{Title: raw.Title, Evaluation: EvaluateFilter(filter, FilterContext{Release: parsed, Tracker: &tracker})})
			}
		} else if len(lines) > 0 {
			_, _, _, _, _, regex, _, settingsIndexer := s.sourceIrcSettings(source)
			tracker := source.Name
			for _, line := range lines {
				parsedLine := ParseAnnounceLine(line, regex)
				parsed := release.ParseReleaseName(parsedLine.Title, release.ParseContext{})
				if parsedLine.SizeBytes != nil {
					parsed.SizeBytes = *parsedLine.SizeBytes
				} else {
					parsed.SizeBytes = 0
				}
				if settingsIndexer != nil && *settingsIndexer != "" {
					parsed.IndexerID = settingsIndexer
				} else if source.IndexerID != nil {
					value := *source.IndexerID
					parsed.IndexerID = &value
				}
				indexerName := source.Name
				parsed.IndexerName = &indexerName
				parsed.Freeleech = parsedLine.Freeleech
				out = append(out, SimulateEntry{Title: parsedLine.Title, Evaluation: EvaluateFilter(filter, FilterContext{Release: parsed, Tracker: &tracker})})
			}
		}
	}
	return out
}
