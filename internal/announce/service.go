package announce

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/faaaaq/whydah/internal/acquisition"
	"github.com/faaaaq/whydah/internal/apierr"
	whydahdb "github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/events"
	"github.com/faaaaq/whydah/internal/filters"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/indexers"
	"github.com/faaaaq/whydah/internal/release"
	"github.com/faaaaq/whydah/internal/search"
)

// SecretBox encrypts/decrypts JSON secrets.
type SecretBox interface {
	EncryptJSON(value any) (string, error)
	DecryptJSON(payload string, target any) error
}

// IndexerProvider looks up configured indexer adapters.
type IndexerProvider interface {
	AdapterFor(ctx context.Context, id string) (indexers.Adapter, error)
}

// AcquisitionClient is the acquisition subset used by announcements.
type AcquisitionClient interface {
	GrabParsed(ctx context.Context, itemID string, rel release.ParsedRelease, source string, extra acquisition.GrabExtra) (acquisition.GrabResult, error)
	GrabStandalone(ctx context.Context, rel release.ParsedRelease, source string, opts acquisition.GrabStandaloneOptions) (acquisition.GrabResult, error)
	HasActiveEpisode(ctx context.Context, itemID string, episodeIDs []string) (bool, error)
	ActiveReleaseTitles(ctx context.Context, itemID string) (map[string]bool, error)
}

// SearchEvaluator evaluates announced releases against library items.
type SearchEvaluator interface {
	EvaluateAnnouncedRelease(ctx context.Context, itemID string, rel release.ParsedRelease) (*search.AnnouncedReleaseEvaluation, error)
}

// RequestSearch queues a targeted search fallback.
type RequestSearch func(ctx context.Context, itemID string, season *int, episode *int, scope string) error

// Notify sends an announcement notification.
type Notify func(ctx context.Context, title, message string)

// Options configures the announcement service.
type Options struct {
	DB            *whydahdb.Raw
	Logger        *slog.Logger
	Secrets       SecretBox
	Events        *events.Bus
	Indexers      IndexerProvider
	Acquisition   AcquisitionClient
	Search        SearchEvaluator
	RequestSearch RequestSearch
	Notify        Notify
	Now           func() int64
}

// AnnounceSourceRecord is one announce source row.
type AnnounceSourceRecord struct {
	ID          string         `json:"id"`
	Kind        string         `json:"kind"`
	Name        string         `json:"name"`
	IndexerID   *string        `json:"indexerId"`
	Settings    map[string]any `json:"settings"`
	Enabled     bool           `json:"enabled"`
	Status      string         `json:"status"`
	LastEventAt *int64         `json:"lastEventAt"`
	LastError   *string        `json:"lastError"`
	HasSecrets  bool           `json:"hasSecrets"`
}

// SaveSourceInput is the input for SaveSource.
type SaveSourceInput struct {
	ID        *string        `json:"id,omitempty"`
	Name      string         `json:"name"`
	Kind      string         `json:"kind"`
	Tracker   *string        `json:"tracker,omitempty"`
	IndexerID *string        `json:"indexerId,omitempty"`
	Settings  map[string]any `json:"settings"`
	Secrets   map[string]any `json:"secrets,omitempty"`
	Enabled   *bool          `json:"enabled,omitempty"`
}

// AnnouncementAction is a filter action.
type AnnouncementAction struct {
	Type     string  `json:"type"`
	ClientID *string `json:"clientId,omitempty"`
	ItemID   *string `json:"itemId,omitempty"`
}

// FilterRow is a persisted announcement filter.
type FilterRow struct {
	ID          string             `json:"id"`
	Name        string             `json:"name"`
	Enabled     bool               `json:"enabled"`
	SourceIDs   []string           `json:"sourceIds"`
	Sources     any                `json:"sources"`
	Filter      filters.Node       `json:"filter"`
	Action      AnnouncementAction `json:"action"`
	ClientID    *string            `json:"clientId"`
	CooldownSec int                `json:"cooldownSec"`
	DryRun      bool               `json:"dryRun"`
}

// SaveFilterInput is the input for SaveFilter.
type SaveFilterInput struct {
	ID          *string            `json:"id,omitempty"`
	Name        string             `json:"name"`
	Enabled     *bool              `json:"enabled,omitempty"`
	SourceIDs   []string           `json:"sourceIds"`
	Filter      filters.Node       `json:"filter"`
	Action      AnnouncementAction `json:"action"`
	ClientID    *string            `json:"clientId,omitempty"`
	CooldownSec *int               `json:"cooldownSec,omitempty"`
	Priority    *int               `json:"priority,omitempty"`
	DryRun      bool               `json:"dryRun,omitempty"`
}

// Service handles announcement sources, filters, polling and IRC.
type Service struct {
	db            *whydahdb.Raw
	logger        *slog.Logger
	secrets       SecretBox
	events        *events.Bus
	indexers      IndexerProvider
	acquisition   AcquisitionClient
	search        SearchEvaluator
	requestSearch RequestSearch
	notify        Notify
	now           func() int64

	mu                sync.Mutex
	clients           map[string]*IrcClient
	reconnectTimers   map[string]*time.Timer
	reconnectAttempts map[string]int
	lastAction        map[string]int64
	seen              map[string]int64
	searchFallback    map[string]int64
	stopping          bool
	started           bool
}

// NewService creates an announcement service.
func NewService(opts Options) *Service {
	now := opts.Now
	if now == nil {
		now = func() int64 { return time.Now().UnixMilli() }
	}
	return &Service{
		db: opts.DB, logger: opts.Logger, secrets: opts.Secrets, events: opts.Events,
		indexers: opts.Indexers, acquisition: opts.Acquisition, search: opts.Search,
		requestSearch: opts.RequestSearch, notify: opts.Notify, now: now,
		clients:           map[string]*IrcClient{},
		reconnectTimers:   map[string]*time.Timer{},
		reconnectAttempts: map[string]int{},
		lastAction:        map[string]int64{},
		seen:              map[string]int64{},
		searchFallback:    map[string]int64{},
	}
}

// TrackerPresets returns the known tracker IRC presets.
func (s *Service) TrackerPresets() []TrackerIrcPreset {
	return append([]TrackerIrcPreset{}, TrackerIrcPresets...)
}

// IrcAttempt is one IRC detect attempt.
type IrcAttempt struct {
	Port      int    `json:"port"`
	TLS       bool   `json:"tls"`
	OK        bool   `json:"ok"`
	Error     string `json:"error,omitempty"`
	LatencyMs int64  `json:"latencyMs"`
}

// IrcDetectResult is returned by DetectIrc.
type IrcDetectResult struct {
	OK        bool         `json:"ok"`
	Host      string       `json:"host"`
	Port      *int         `json:"port,omitempty"`
	TLS       *bool        `json:"tls,omitempty"`
	Channels  []string     `json:"channels"`
	LatencyMs int64        `json:"latencyMs"`
	Attempts  []IrcAttempt `json:"attempts"`
}

// DetectIrc probes the preset's candidate endpoints.
func (s *Service) DetectIrc(ctx context.Context, trackerID string, nick *string) (IrcDetectResult, error) {
	preset := IrcPreset(&trackerID)
	if preset == nil {
		return IrcDetectResult{}, apierr.BadRequest(fmt.Sprintf(`No IRC preset for tracker %q`, trackerID), nil)
	}
	attempts := []IrcAttempt{}
	for _, candidate := range preset.Candidates {
		started := s.now()
		chosenNick := PresetNick(*preset, fmt.Sprintf("%d", s.now()))
		if nick != nil && *nick != "" {
			chosenNick = *nick
		}
		client := NewIrcClient(IrcClientOptions{
			Host: preset.Host, Port: candidate.Port, TLS: candidate.TLS, Nick: chosenNick,
			Channels: preset.Channels, OnMessage: func(IrcMessage) {}, ConnectTimeoutMs: 10_000,
		})
		err := client.Connect()
		latency := s.now() - started
		client.Close()
		if err == nil {
			port := candidate.Port
			tlsValue := candidate.TLS
			attempts = append(attempts, IrcAttempt{Port: candidate.Port, TLS: candidate.TLS, OK: true, LatencyMs: latency})
			return IrcDetectResult{
				OK: true, Host: preset.Host, Port: &port, TLS: &tlsValue, Channels: preset.Channels,
				LatencyMs: latency, Attempts: attempts,
			}, nil
		}
		attempts = append(attempts, IrcAttempt{Port: candidate.Port, TLS: candidate.TLS, OK: false, Error: err.Error(), LatencyMs: latency})
	}
	var total int64
	for _, attempt := range attempts {
		total += attempt.LatencyMs
	}
	return IrcDetectResult{OK: false, Host: preset.Host, Channels: preset.Channels, LatencyMs: total, Attempts: attempts}, nil
}

func (s *Service) firstIndexerForKind(ctx context.Context, kind string) (*string, error) {
	var id string
	err := s.db.QueryRow(ctx, `SELECT id FROM indexers WHERE kind = ? ORDER BY priority LIMIT 1`, kind).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &id, nil
}

// EnsureTrackerSource creates a default IRC source for a tracker preset.
func (s *Service) EnsureTrackerSource(ctx context.Context, trackerID string) (id string, created bool, err error) {
	preset := IrcPreset(&trackerID)
	if preset == nil {
		return "", false, apierr.BadRequest(fmt.Sprintf(`No IRC preset for tracker %q`, trackerID), nil)
	}
	var existing string
	err = s.db.QueryRow(ctx, `SELECT id FROM announce_sources WHERE settings LIKE ?`, `%"tracker":"`+preset.ID+`"%`).Scan(&existing)
	if err == nil {
		return existing, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", false, err
	}
	indexerID, err := s.firstIndexerForKind(ctx, preset.ID)
	if err != nil {
		return "", false, err
	}
	primary := preset.Candidates[0]
	seed := preset.ID
	if indexerID != nil {
		seed = *indexerID
	}
	settings := map[string]any{
		"host": preset.Host, "port": primary.Port, "tls": primary.TLS,
		"nick": PresetNick(*preset, seed), "channels": preset.Channels, "regex": preset.Regex,
	}
	if indexerID != nil {
		settings["indexerId"] = *indexerID
	}
	enabled := true
	saved, err := s.SaveSource(ctx, SaveSourceInput{
		Name: preset.Name + " IRC", Kind: "irc", Tracker: &preset.ID, IndexerID: indexerID,
		Settings: settings, Enabled: &enabled,
	})
	if err != nil {
		return "", false, err
	}
	return saved.ID, true, nil
}

// ListSources lists announce sources ordered by kind and name.
func (s *Service) ListSources(ctx context.Context) ([]AnnounceSourceRecord, error) {
	rows, err := s.db.Query(ctx,
		`SELECT id, kind, name, indexer_id, settings, settings_enc, enabled, status, last_event_at, last_error FROM announce_sources ORDER BY kind, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AnnounceSourceRecord{}
	for rows.Next() {
		var record AnnounceSourceRecord
		var indexerID, settingsRaw, settingsEnc, status, lastError sql.NullString
		var lastEvent sql.NullInt64
		var enabled int64
		if err := rows.Scan(&record.ID, &record.Kind, &record.Name, &indexerID, &settingsRaw, &settingsEnc, &enabled, &status, &lastEvent, &lastError); err != nil {
			return nil, err
		}
		if indexerID.Valid {
			value := indexerID.String
			record.IndexerID = &value
		}
		record.Settings = map[string]any{}
		if settingsRaw.Valid && strings.TrimSpace(settingsRaw.String) != "" {
			var parsed map[string]any
			if err := json.Unmarshal([]byte(settingsRaw.String), &parsed); err == nil && parsed != nil {
				record.Settings = parsed
			}
		}
		record.Enabled = enabled != 0
		record.Status = status.String
		if record.Status == "" {
			record.Status = "idle"
		}
		if lastEvent.Valid {
			value := lastEvent.Int64
			record.LastEventAt = &value
		}
		if lastError.Valid {
			value := lastError.String
			record.LastError = &value
		}
		record.HasSecrets = settingsEnc.Valid && settingsEnc.String != ""
		out = append(out, record)
	}
	return out, rows.Err()
}

func settingsString(settings map[string]any, key string) (string, bool) {
	value, ok := settings[key]
	if !ok || value == nil {
		return "", false
	}
	text, ok := value.(string)
	return text, ok
}

func settingsBool(settings map[string]any, key string) bool {
	value, ok := settings[key]
	if !ok {
		return false
	}
	boolean, ok := value.(bool)
	return ok && boolean
}

func settingsInt(settings map[string]any, key string, fallback int) int {
	value, ok := settings[key]
	if !ok || value == nil {
		return fallback
	}
	switch typed := value.(type) {
	case float64:
		return int(typed)
	case int:
		return typed
	case int64:
		return int(typed)
	case json.Number:
		if parsed, err := typed.Int64(); err == nil {
			return int(parsed)
		}
	}
	return fallback
}

func settingsStringSlice(settings map[string]any, key string) []string {
	value, ok := settings[key]
	if !ok || value == nil {
		return nil
	}
	switch typed := value.(type) {
	case []string:
		return append([]string{}, typed...)
	case []any:
		out := make([]string, 0, len(typed))
		for _, entry := range typed {
			if text, ok := entry.(string); ok {
				out = append(out, text)
			}
		}
		return out
	default:
		return nil
	}
}

func anyTruthy(value any) bool {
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

// SaveSource creates or updates an announce source.
func (s *Service) SaveSource(ctx context.Context, input SaveSourceInput) (AnnounceSourceRecord, error) {
	settings := map[string]any{}
	for key, value := range input.Settings {
		settings[key] = value
	}
	preset := IrcPreset(input.Tracker)
	if preset != nil {
		primary := preset.Candidates[0]
		var bound *string
		if input.IndexerID != nil {
			bound = input.IndexerID
		} else if value, ok := settings["indexerId"]; ok && value != nil {
			if text, ok := value.(string); ok {
				bound = &text
			} else {
				indexerID, err := s.firstIndexerForKind(ctx, preset.ID)
				if err != nil {
					return AnnounceSourceRecord{}, err
				}
				bound = indexerID
			}
		} else {
			indexerID, err := s.firstIndexerForKind(ctx, preset.ID)
			if err != nil {
				return AnnounceSourceRecord{}, err
			}
			bound = indexerID
		}
		seed := preset.ID
		if bound != nil {
			seed = *bound
		}
		merged := map[string]any{
			"host": preset.Host, "port": primary.Port, "tls": primary.TLS,
			"nick": PresetNick(*preset, seed), "channels": preset.Channels, "regex": preset.Regex,
		}
		for key, value := range settings {
			merged[key] = value
		}
		merged["tracker"] = preset.ID
		if bound != nil && *bound != "" {
			merged["indexerId"] = *bound
		}
		settings = merged
		input.IndexerID = bound
		if strings.TrimSpace(input.Name) == "" {
			input.Name = preset.Name + " IRC"
		}
	}
	if strings.TrimSpace(input.Name) == "" {
		return AnnounceSourceRecord{}, apierr.BadRequest("Source name is required", nil)
	}
	if input.Kind == "irc" {
		hostValue, ok := settingsString(settings, "host")
		if !ok || hostValue == "" {
			return AnnounceSourceRecord{}, apierr.BadRequest("IRC sources need a server host", nil)
		}
		channels := settingsStringSlice(settings, "channels")
		if len(channels) == 0 {
			return AnnounceSourceRecord{}, apierr.BadRequest("IRC sources need at least one channel", nil)
		}
	}
	if input.Kind == "rss" {
		settingsIndexer, _ := settingsString(settings, "indexerId")
		inputIndexer := ""
		if input.IndexerID != nil {
			inputIndexer = *input.IndexerID
		}
		if settingsIndexer == "" && inputIndexer == "" {
			return AnnounceSourceRecord{}, apierr.BadRequest("RSS sources need an indexer", nil)
		}
	}
	id := ids.NewULID()
	if input.ID != nil && *input.ID != "" {
		id = *input.ID
	}
	var secretsEnc any
	if input.Secrets != nil {
		if s.secrets == nil {
			return AnnounceSourceRecord{}, errors.New("secret storage is not configured")
		}
		encrypted, err := s.secrets.EncryptJSON(input.Secrets)
		if err != nil {
			return AnnounceSourceRecord{}, err
		}
		secretsEnc = encrypted
	}
	settingsJSON, err := json.Marshal(settings)
	if err != nil {
		return AnnounceSourceRecord{}, err
	}
	indexerValue := any(nil)
	if input.IndexerID != nil {
		indexerValue = *input.IndexerID
	}
	enabledValue := 0
	if input.Enabled == nil || *input.Enabled {
		enabledValue = 1
	}
	var existing string
	err = s.db.QueryRow(ctx, `SELECT id FROM announce_sources WHERE id = ?`, id).Scan(&existing)
	if err == nil {
		if _, err := s.db.Exec(ctx,
			`UPDATE announce_sources SET kind = ?, name = ?, indexer_id = ?, settings = ?, settings_enc = COALESCE(?, settings_enc), enabled = ? WHERE id = ?`,
			input.Kind, input.Name, indexerValue, string(settingsJSON), secretsEnc, enabledValue, id); err != nil {
			return AnnounceSourceRecord{}, err
		}
	} else if errors.Is(err, sql.ErrNoRows) {
		if _, err := s.db.Exec(ctx,
			`INSERT INTO announce_sources (id, kind, name, indexer_id, settings, settings_enc, enabled, status, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, 'idle', ?)`,
			id, input.Kind, input.Name, indexerValue, string(settingsJSON), secretsEnc, enabledValue, s.now()); err != nil {
			return AnnounceSourceRecord{}, err
		}
	} else {
		return AnnounceSourceRecord{}, err
	}
	s.syncIrc(ctx)
	sources, err := s.ListSources(ctx)
	if err != nil {
		return AnnounceSourceRecord{}, err
	}
	for _, source := range sources {
		if source.ID == id {
			return source, nil
		}
	}
	return AnnounceSourceRecord{}, apierr.NotFound("Announcement source")
}

// DeleteSource removes an announce source.
func (s *Service) DeleteSource(ctx context.Context, id string) error {
	s.dropIrc(id)
	_, err := s.db.Exec(ctx, `DELETE FROM announce_sources WHERE id = ?`, id)
	return err
}

func (s *Service) sourceSecrets(ctx context.Context, id string) (string, error) {
	var encrypted sql.NullString
	err := s.db.QueryRow(ctx, `SELECT settings_enc FROM announce_sources WHERE id = ?`, id).Scan(&encrypted)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return encrypted.String, nil
}

func (s *Service) decryptSourceSecrets(ctx context.Context, id string) (map[string]any, error) {
	encrypted, err := s.sourceSecrets(ctx, id)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	if encrypted == "" || s.secrets == nil {
		return out, nil
	}
	if err := s.secrets.DecryptJSON(encrypted, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]any{}
	}
	return out, nil
}

// SourceTestResult is returned by TestSource.
type SourceTestResult struct {
	OK        bool   `json:"ok"`
	Detail    string `json:"detail"`
	LatencyMs int64  `json:"latencyMs"`
}

// TestSource tests connectivity for one source.
func (s *Service) TestSource(ctx context.Context, id string) (SourceTestResult, error) {
	source, err := s.getSource(ctx, id)
	if err != nil {
		return SourceTestResult{}, err
	}
	started := s.now()
	if source.Kind == "irc" {
		host, _ := settingsString(source.Settings, "host")
		tlsEnabled := settingsBool(source.Settings, "tls")
		defaultPort := 6667
		if tlsEnabled {
			defaultPort = 6697
		}
		port := settingsInt(source.Settings, "port", defaultPort)
		nick, ok := settingsString(source.Settings, "nick")
		if !ok || nick == "" {
			nick = "whydah"
		}
		secrets, err := s.decryptSourceSecrets(ctx, id)
		if err != nil {
			return SourceTestResult{OK: false, Detail: err.Error(), LatencyMs: s.now() - started}, nil
		}
		serverPassword, _ := secretString(secrets, "serverPassword")
		nickservPassword, _ := secretString(secrets, "nickservPassword")
		channels := settingsStringSlice(source.Settings, "channels")
		client := NewIrcClient(IrcClientOptions{
			Host: host, Port: port, TLS: tlsEnabled, Nick: nick,
			ServerPassword: serverPassword, NickServPassword: nickservPassword,
			Channels: channels, OnMessage: func(IrcMessage) {}, ConnectTimeoutMs: 15_000,
		})
		err = client.Connect()
		client.Close()
		if err != nil {
			return SourceTestResult{OK: false, Detail: err.Error(), LatencyMs: s.now() - started}, nil
		}
		return SourceTestResult{OK: true, Detail: fmt.Sprintf("Connected to %s and joined %s", host, strings.Join(channels, ", ")), LatencyMs: s.now() - started}, nil
	}
	indexerID, _ := settingsString(source.Settings, "indexerId")
	if indexerID == "" && source.IndexerID != nil {
		indexerID = *source.IndexerID
	}
	if indexerID == "" {
		return SourceTestResult{OK: false, Detail: "No indexer configured for this source", LatencyMs: 0}, nil
	}
	adapter, err := s.indexers.AdapterFor(ctx, indexerID)
	if err != nil {
		return SourceTestResult{OK: false, Detail: err.Error(), LatencyMs: s.now() - started}, nil
	}
	items, err := adapter.RSS(ctx, nil)
	if err != nil {
		return SourceTestResult{OK: false, Detail: err.Error(), LatencyMs: s.now() - started}, nil
	}
	return SourceTestResult{OK: true, Detail: fmt.Sprintf("Feed returned %d items", len(items)), LatencyMs: s.now() - started}, nil
}

func secretString(secrets map[string]any, key string) (string, bool) {
	value, ok := secrets[key]
	if !ok || value == nil {
		return "", false
	}
	text, ok := value.(string)
	return text, ok
}

func (s *Service) getSource(ctx context.Context, id string) (AnnounceSourceRecord, error) {
	sources, err := s.ListSources(ctx)
	if err != nil {
		return AnnounceSourceRecord{}, err
	}
	for _, source := range sources {
		if source.ID == id {
			return source, nil
		}
	}
	return AnnounceSourceRecord{}, apierr.NotFound("Announcement source")
}

// Presets returns the filter presets.
func (s *Service) Presets() []FilterPreset {
	return append([]FilterPreset{}, FilterPresets...)
}

// ListFilters lists filters ordered by priority then name.
func (s *Service) ListFilters(ctx context.Context) ([]FilterRow, error) {
	rows, err := s.db.Query(ctx,
		`SELECT id, name, enabled, sources, filter, action, client_id, cooldown_sec, dry_run FROM announcement_filters ORDER BY priority DESC, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []FilterRow{}
	for rows.Next() {
		var row FilterRow
		var enabled, dryRun int64
		var sourcesRaw, filterRaw, actionRaw, clientID sql.NullString
		var cooldown sql.NullInt64
		if err := rows.Scan(&row.ID, &row.Name, &enabled, &sourcesRaw, &filterRaw, &actionRaw, &clientID, &cooldown, &dryRun); err != nil {
			return nil, err
		}
		row.Enabled = enabled != 0
		row.DryRun = dryRun != 0
		var rawSources any = []any{}
		if sourcesRaw.Valid && strings.TrimSpace(sourcesRaw.String) != "" {
			if err := json.Unmarshal([]byte(sourcesRaw.String), &rawSources); err != nil {
				rawSources = []any{}
			}
		}
		if rawSources == nil {
			rawSources = []any{}
		}
		row.Sources = rawSources
		row.SourceIDs = FilterSourceIds(rawSources)
		row.Filter = filters.Node{Type: "group", Logic: "and", Children: []filters.Node{}}
		if filterRaw.Valid && strings.TrimSpace(filterRaw.String) != "" {
			var parsed filters.Node
			if err := json.Unmarshal([]byte(filterRaw.String), &parsed); err == nil {
				row.Filter = parsed
			}
		}
		row.Action = AnnouncementAction{Type: "notify"}
		if actionRaw.Valid && strings.TrimSpace(actionRaw.String) != "" {
			var parsed AnnouncementAction
			if err := json.Unmarshal([]byte(actionRaw.String), &parsed); err == nil && parsed.Type != "" {
				row.Action = parsed
			}
		}
		if clientID.Valid {
			value := clientID.String
			row.ClientID = &value
		}
		if cooldown.Valid {
			row.CooldownSec = int(cooldown.Int64)
		} else {
			row.CooldownSec = 600
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// SaveFilter upserts a filter.
func (s *Service) SaveFilter(ctx context.Context, input SaveFilterInput) (string, error) {
	id := ids.NewULID()
	if input.ID != nil && *input.ID != "" {
		id = *input.ID
	}
	enabled := 1
	if input.Enabled != nil && !*input.Enabled {
		enabled = 0
	}
	sourceIDs := input.SourceIDs
	if sourceIDs == nil {
		sourceIDs = []string{}
	}
	sourcesJSON, err := json.Marshal(sourceIDs)
	if err != nil {
		return "", err
	}
	filterJSON, err := json.Marshal(input.Filter)
	if err != nil {
		return "", err
	}
	actionJSON, err := json.Marshal(input.Action)
	if err != nil {
		return "", err
	}
	clientValue := any(nil)
	if input.ClientID != nil {
		clientValue = *input.ClientID
	}
	cooldown := 600
	if input.CooldownSec != nil {
		cooldown = *input.CooldownSec
	}
	priority := 10
	if input.Priority != nil {
		priority = *input.Priority
	}
	dryRun := 0
	if input.DryRun {
		dryRun = 1
	}
	if _, err := s.db.Exec(ctx,
		`INSERT INTO announcement_filters (id, name, enabled, sources, filter, action, client_id, cooldown_sec, priority, dry_run)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET name = excluded.name, enabled = excluded.enabled, sources = excluded.sources, filter = excluded.filter,
		   action = excluded.action, client_id = excluded.client_id, cooldown_sec = excluded.cooldown_sec, priority = excluded.priority, dry_run = excluded.dry_run`,
		id, input.Name, enabled, string(sourcesJSON), string(filterJSON), string(actionJSON), clientValue, cooldown, priority, dryRun); err != nil {
		return "", err
	}
	return id, nil
}

// DeleteFilter removes a filter.
func (s *Service) DeleteFilter(ctx context.Context, id string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM announcement_filters WHERE id = ?`, id)
	return err
}

// FilterSourceIds normalizes direct and legacy indexer bindings.
func FilterSourceIds(raw any) []string {
	idsOut := []string{}
	switch list := raw.(type) {
	case []any:
		for _, entry := range list {
			switch typed := entry.(type) {
			case string:
				idsOut = append(idsOut, typed)
			case map[string]any:
				if sourceID, ok := typed["sourceId"].(string); ok {
					idsOut = append(idsOut, sourceID)
				} else if indexerID, ok := typed["indexerId"].(string); ok {
					idsOut = append(idsOut, "indexer:"+indexerID)
				}
			}
		}
	case []string:
		idsOut = append(idsOut, list...)
	}
	return idsOut
}

// FilterApplies reports whether a filter binding applies to a source.
func FilterApplies(sourceIDs []string, source AnnounceSourceRecord) bool {
	if len(sourceIDs) == 0 {
		return true
	}
	for _, id := range sourceIDs {
		if id == source.ID {
			return true
		}
	}
	if source.IndexerID != nil && *source.IndexerID != "" {
		for _, id := range sourceIDs {
			if id == "indexer:"+*source.IndexerID {
				return true
			}
		}
	}
	if settingsIndexer, ok := settingsString(source.Settings, "indexerId"); ok && settingsIndexer != "" {
		for _, id := range sourceIDs {
			if id == "indexer:"+settingsIndexer {
				return true
			}
		}
	}
	return false
}

func extractIndexerID(filter FilterRow) *string {
	for _, id := range filter.SourceIDs {
		if strings.HasPrefix(id, "indexer:") {
			value := strings.TrimPrefix(id, "indexer:")
			return &value
		}
	}
	return nil
}

func (s *Service) setStatus(ctx context.Context, id, status, errorMessage string) {
	var errorValue any
	if errorMessage != "" {
		errorValue = errorMessage
	}
	_, _ = s.db.Exec(ctx, `UPDATE announce_sources SET status = ?, last_error = ? WHERE id = ?`, status, errorValue, id)
}

func (s *Service) sourceIrcSettings(source AnnounceSourceRecord) (host string, port int, tlsEnabled bool, nick string, channels []string, regex *string, tracker *string, indexerID *string) {
	host, _ = settingsString(source.Settings, "host")
	tlsEnabled = settingsBool(source.Settings, "tls")
	port = settingsInt(source.Settings, "port", map[bool]int{true: 6697, false: 6667}[tlsEnabled])
	nick, ok := settingsString(source.Settings, "nick")
	if !ok || nick == "" {
		nick = "whydah"
	}
	channels = settingsStringSlice(source.Settings, "channels")
	if value, ok := settingsString(source.Settings, "regex"); ok {
		regex = &value
	}
	if value, ok := settingsString(source.Settings, "tracker"); ok {
		tracker = &value
	}
	if value, ok := settingsString(source.Settings, "indexerId"); ok {
		indexerID = &value
	}
	return
}

// Feed lists recent announcements.
func (s *Service) Feed(ctx context.Context, limit int) ([]map[string]any, error) {
	rows, err := s.db.Query(ctx, `SELECT * FROM announcements ORDER BY at DESC LIMIT ?`, limit)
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
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			return nil, err
		}
		row := map[string]any{}
		for i, column := range columns {
			value := values[i]
			if bytes, ok := value.([]byte); ok {
				value = string(bytes)
			}
			if column == "release" {
				if text, ok := value.(string); ok && text != "" {
					var parsed any
					if err := json.Unmarshal([]byte(text), &parsed); err == nil {
						value = parsed
					} else {
						value = nil
					}
				} else if text == "" || value == nil {
					value = nil
				}
			}
			row[column] = value
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (s *Service) isSeen(ctx context.Context, sourceID, guid string) bool {
	now := s.now()
	key := sourceID + "|" + guid
	s.mu.Lock()
	memory := s.seen[key]
	s.mu.Unlock()
	if memory != 0 && now-memory < 6*3_600_000 {
		return true
	}
	var found string
	err := s.db.QueryRow(ctx, `SELECT guid FROM announce_seen WHERE source = ? AND guid = ?`, sourceID, guid).Scan(&found)
	return err == nil
}

func (s *Service) markSeen(ctx context.Context, sourceID, guid string) {
	now := s.now()
	key := sourceID + "|" + guid
	s.mu.Lock()
	s.seen[key] = now
	if len(s.seen) > 10_000 {
		cutoff := now - 6*3_600_000
		for seenKey, at := range s.seen {
			if at < cutoff {
				delete(s.seen, seenKey)
			}
		}
	}
	s.mu.Unlock()
	_, _ = s.db.Exec(ctx, `INSERT INTO announce_seen (source, guid, at) VALUES (?, ?, ?)`, sourceID, guid, now)
}

func (s *Service) record(ctx context.Context, source AnnounceSourceRecord, rel release.ParsedRelease, guid string, filter FilterRow, evaluation FilterResult, grabbed bool, reason, status string) error {
	now := s.now()
	releasePayload := map[string]any{"title": rel.Title, "size": rel.SizeBytes}
	if rel.IndexerName != nil {
		releasePayload["indexer"] = *rel.IndexerName
	}
	releaseJSON, _ := json.Marshal(releasePayload)
	grabbedValue := 0
	if grabbed {
		grabbedValue = 1
	}
	if _, err := s.db.Exec(ctx,
		`INSERT INTO announcements (id, at, source, guid, release, matched_filter_id, match_score, grabbed, rejected_reason, status)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ids.NewULID(), now, source.Name, guid, string(releaseJSON), filter.ID, evaluation.Score, grabbedValue, reason, status); err != nil {
		return err
	}
	if _, err := s.db.Exec(ctx, `UPDATE announce_sources SET last_event_at = ? WHERE id = ?`, now, source.ID); err != nil {
		return err
	}
	return nil
}
