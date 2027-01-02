package indexers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/events"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/security/secretbox"
)

// Options configures the IndexerService.
type Options struct {
	DB      *db.Raw
	Logger  *slog.Logger
	Secrets *secretbox.Box
	Events  *events.Bus
}

// Service manages indexer configurations and adapters.
type Service struct {
	db      *db.Raw
	logger  *slog.Logger
	secrets *secretbox.Box
	events  *events.Bus
}

// NewService creates an IndexerService.
func NewService(opts Options) *Service {
	return &Service{db: opts.DB, logger: opts.Logger, secrets: opts.Secrets, events: opts.Events}
}

type indexerRow struct {
	id, name, kind, baseURL                                    string
	apiKeyEnc, settings, settingsEnc, categories, caps, health sql.NullString
	priority                                                   int
	enabled, enableMovies, enableTv, enableAnime               int
	lastTestAt                                                 sql.NullInt64
}

const indexerColumns = `id, name, kind, base_url, api_key_enc, settings, settings_enc, categories, caps, priority, enabled, enable_movies, enable_tv, enable_anime, health, last_test_at`

func scanIndexerRow(scanner interface{ Scan(...any) error }) (indexerRow, error) {
	var row indexerRow
	err := scanner.Scan(
		&row.id, &row.name, &row.kind, &row.baseURL, &row.apiKeyEnc, &row.settings, &row.settingsEnc,
		&row.categories, &row.caps, &row.priority, &row.enabled, &row.enableMovies, &row.enableTv,
		&row.enableAnime, &row.health, &row.lastTestAt,
	)
	return row, err
}

func decryptNullable(box *secretbox.Box, value sql.NullString) (string, error) {
	if !value.Valid || value.String == "" {
		return "", nil
	}
	if box == nil {
		return "", errors.New("secret box is not configured")
	}
	plaintext, err := box.Decrypt(value.String)
	if err != nil {
		return "", err
	}
	return string(plaintext), nil
}

func parseJSONColumn(value sql.NullString) (any, error) {
	if !value.Valid || strings.TrimSpace(value.String) == "" {
		return nil, nil
	}
	var parsed any
	if err := json.Unmarshal([]byte(value.String), &parsed); err != nil {
		return nil, err
	}
	return parsed, nil
}

func (s *Service) base(row indexerRow) (Config, error) {
	config := Config{
		ID: row.id, Name: row.name, Kind: row.kind, BaseURL: row.baseURL,
		Priority: row.priority, Enabled: row.enabled != 0, EnableMovies: row.enableMovies != 0,
		EnableTv: row.enableTv != 0, EnableAnime: row.enableAnime != 0,
	}
	if row.apiKeyEnc.Valid && row.apiKeyEnc.String != "" {
		decrypted, err := decryptNullable(s.secrets, row.apiKeyEnc)
		if err != nil {
			return config, err
		}
		config.APIKey = &decrypted
	}
	categories, err := parseJSONColumn(row.categories)
	if err != nil {
		return config, err
	}
	config.Categories = categories
	settings, err := parseJSONColumn(row.settings)
	if err != nil {
		return config, err
	}
	config.Settings = settings
	return config, nil
}

func (s *Service) mapPublic(row indexerRow) (Config, error) {
	config, err := s.base(row)
	if err != nil {
		return config, err
	}
	health, err := parseJSONColumn(row.health)
	if err != nil {
		return config, err
	}
	config.Health = health
	if row.lastTestAt.Valid && row.lastTestAt.Int64 != 0 {
		value := row.lastTestAt.Int64
		config.LastTestAt = &value
	}
	config.HasCredentials = (row.settingsEnc.Valid && row.settingsEnc.String != "") || (row.apiKeyEnc.Valid && row.apiKeyEnc.String != "")
	if caps, err := parseJSONColumn(row.caps); err == nil {
		config.Caps = caps
	}
	return config, nil
}

func (s *Service) mapInternal(row indexerRow) (Config, error) {
	config, err := s.base(row)
	if err != nil {
		return config, err
	}
	if row.settingsEnc.Valid && row.settingsEnc.String != "" {
		if s.secrets == nil {
			return config, errors.New("secret box is not configured")
		}
		var secretsMap map[string]any
		if err := s.secrets.DecryptJSON(row.settingsEnc.String, &secretsMap); err != nil {
			return config, err
		}
		if secretsMap != nil {
			config.SecretSettings = secretsMap
		}
	}
	return config, nil
}

// List returns all indexers ordered by priority then name.
func (s *Service) List(ctx context.Context) ([]Config, error) {
	rows, err := s.db.Query(ctx, `SELECT `+indexerColumns+` FROM indexers ORDER BY priority, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Config{}
	for rows.Next() {
		row, err := scanIndexerRow(rows)
		if err != nil {
			return nil, err
		}
		mapped, err := s.mapPublic(row)
		if err != nil {
			return nil, err
		}
		out = append(out, mapped)
	}
	return out, rows.Err()
}

// Get returns one public indexer view.
func (s *Service) Get(ctx context.Context, id string) (Config, error) {
	row, err := scanIndexerRow(s.db.QueryRow(ctx, `SELECT `+indexerColumns+` FROM indexers WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Config{}, apierr.NotFound("Indexer")
	}
	if err != nil {
		return Config{}, err
	}
	return s.mapPublic(row)
}

// GetInternal returns an indexer with decrypted credentials.
func (s *Service) GetInternal(ctx context.Context, id string) (Config, error) {
	row, err := scanIndexerRow(s.db.QueryRow(ctx, `SELECT `+indexerColumns+` FROM indexers WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Config{}, apierr.NotFound("Indexer")
	}
	if err != nil {
		return Config{}, err
	}
	return s.mapInternal(row)
}

func boolDefaultTrue(value *bool) int {
	if value != nil && !*value {
		return 0
	}
	return 1
}

func encryptJSON(box *secretbox.Box, value any) (any, error) {
	if box == nil {
		return nil, errors.New("secret box is not configured")
	}
	encoded, err := box.EncryptJSON(value)
	if err != nil {
		return nil, err
	}
	return encoded, nil
}

// Save creates or updates an indexer, preserving secrets and settings like
// IndexerService.save.
func (s *Service) Save(ctx context.Context, input SaveInput) (Config, error) {
	if err := ValidateConfig(input.Name, input.Kind, input.BaseURL); err != nil {
		return Config{}, err
	}
	kind := input.Kind
	if kind == "" {
		kind = "torznab"
	}
	id := ""
	if input.ID != nil {
		id = *input.ID
	} else {
		id = ids.NewULID()
	}
	var apiKeyEnc any
	if input.APIKey != nil && *input.APIKey != "" {
		if s.secrets == nil {
			return Config{}, errors.New("secret box is not configured")
		}
		encrypted, err := s.secrets.EncryptString(*input.APIKey)
		if err != nil {
			return Config{}, err
		}
		apiKeyEnc = encrypted
	}
	var existingID string
	var existingSettingsEnc sql.NullString
	err := s.db.QueryRow(ctx, `SELECT id, settings_enc FROM indexers WHERE id = ?`, id).Scan(&existingID, &existingSettingsEnc)
	existing := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Config{}, err
	}
	var secretsEnc any
	if input.SecretsSet {
		merged := map[string]any{}
		if existing && existingSettingsEnc.Valid && existingSettingsEnc.String != "" && s.secrets != nil {
			var existingSecrets map[string]any
			if err := s.secrets.DecryptJSON(existingSettingsEnc.String, &existingSecrets); err != nil {
				return Config{}, err
			}
			for key, value := range existingSecrets {
				merged[key] = value
			}
		}
		for key, value := range input.Secrets {
			if value == nil {
				continue
			}
			if str, ok := value.(string); ok && str == "" {
				continue
			}
			merged[key] = value
		}
		if len(merged) > 0 {
			encrypted, err := encryptJSON(s.secrets, merged)
			if err != nil {
				return Config{}, err
			}
			secretsEnc = encrypted
		}
	}
	var settingsParam any
	if input.SettingsSet {
		encoded, err := json.Marshal(input.Settings)
		if err != nil {
			return Config{}, err
		}
		settingsParam = string(encoded)
	}
	categoriesEncoded, err := json.Marshal(input.Categories)
	if err != nil {
		return Config{}, err
	}
	priority := input.Priority
	if priority == 0 {
		priority = 25
	}
	if existing {
		if _, err := s.db.Exec(ctx,
			`UPDATE indexers SET name = ?, kind = ?, base_url = ?, api_key_enc = COALESCE(?, api_key_enc),
			   settings = COALESCE(?, settings), settings_enc = COALESCE(?, settings_enc),
			   categories = ?, priority = ?, enabled = ?, enable_movies = ?, enable_tv = ?, enable_anime = ? WHERE id = ?`,
			input.Name, kind, input.BaseURL, apiKeyEnc, settingsParam, secretsEnc,
			string(categoriesEncoded), priority, boolDefaultTrue(input.Enabled), boolDefaultTrue(input.EnableMovies),
			boolDefaultTrue(input.EnableTv), boolDefaultTrue(input.EnableAnime), id); err != nil {
			return Config{}, err
		}
	} else {
		if _, err := s.db.Exec(ctx,
			`INSERT INTO indexers (id, name, kind, base_url, api_key_enc, settings, settings_enc, categories, priority, enabled, enable_movies, enable_tv, enable_anime)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, input.Name, kind, input.BaseURL, apiKeyEnc, settingsParam, secretsEnc,
			string(categoriesEncoded), priority, boolDefaultTrue(input.Enabled), boolDefaultTrue(input.EnableMovies),
			boolDefaultTrue(input.EnableTv), boolDefaultTrue(input.EnableAnime)); err != nil {
			return Config{}, err
		}
	}
	return s.Get(ctx, id)
}

// Remove deletes an indexer.
func (s *Service) Remove(ctx context.Context, id string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM indexers WHERE id = ?`, id)
	return err
}

// Adapter creates an adapter for a config.
func (s *Service) Adapter(config Config) Adapter {
	switch config.Kind {
	case "nyaa":
		return NewNyaaAdapter(config)
	case "iptorrents":
		return NewIptorrentsAdapter(config)
	default:
		return NewTorznabAdapter(config)
	}
}

// AdapterFor loads an indexer and returns its adapter.
func (s *Service) AdapterFor(ctx context.Context, id string) (Adapter, error) {
	config, err := s.GetInternal(ctx, id)
	if err != nil {
		return nil, err
	}
	return s.Adapter(config), nil
}

// TestResponse is returned by Test.
type TestResponse struct {
	OK        bool   `json:"ok"`
	Caps      *Caps  `json:"caps,omitempty"`
	Error     string `json:"error,omitempty"`
	LatencyMs int64  `json:"latencyMs"`
}

// Test runs an adapter health check and records health/caps.
func (s *Service) Test(ctx context.Context, id string) (TestResponse, error) {
	config, err := s.GetInternal(ctx, id)
	if err != nil {
		return TestResponse{}, err
	}
	started := time.Now().UnixMilli()
	result := s.Adapter(config).Test(ctx)
	latency := time.Now().UnixMilli() - started
	now := time.Now().UnixMilli()
	health := map[string]any{"ok": result.OK, "latencyMs": latency, "at": now}
	if result.Error != "" {
		health["error"] = result.Error
	}
	encoded, err := json.Marshal(health)
	if err != nil {
		return TestResponse{}, err
	}
	if _, err := s.db.Exec(ctx, `UPDATE indexers SET health = ?, last_test_at = ? WHERE id = ?`, string(encoded), now, id); err != nil {
		return TestResponse{}, err
	}
	if !result.OK {
		if s.events != nil {
			reason := result.Error
			if reason == "" {
				reason = "test failed"
			}
			s.events.Emit(ctx, "indexer.unavailable", map[string]any{"indexerId": id, "name": config.Name, "reason": reason})
		}
	} else if result.Caps != nil {
		capsJSON, err := json.Marshal(result.Caps)
		if err == nil {
			if _, err := s.db.Exec(ctx, `UPDATE indexers SET caps = ? WHERE id = ?`, string(capsJSON), id); err != nil {
				return TestResponse{}, err
			}
		}
	}
	return TestResponse{OK: result.OK, Caps: result.Caps, Error: result.Error, LatencyMs: latency}, nil
}

// SearchError describes one failed indexer search.
type SearchError struct {
	Indexer string `json:"indexer"`
	Error   string `json:"error"`
}

// SearchOutcome is the combined search result.
type SearchOutcome struct {
	Results []Result      `json:"results"`
	Errors  []SearchError `json:"errors"`
}

func usesAbsoluteNumbering(kind string) bool { return kind == "anime" }

func categoriesFromAny(value any) map[string][]int {
	out := map[string][]int{}
	switch v := value.(type) {
	case map[string][]int:
		for key, list := range v {
			out[key] = list
		}
	case map[string]any:
		for key, raw := range v {
			switch list := raw.(type) {
			case []int:
				out[key] = list
			case []any:
				converted := []int{}
				for _, entry := range list {
					switch number := entry.(type) {
					case float64:
						converted = append(converted, int(number))
					case int:
						converted = append(converted, number)
					}
				}
				out[key] = converted
			}
		}
	}
	return out
}

func (s *Service) categoriesFor(config Config, kind string) []int {
	if config.Kind == "nyaa" {
		if usesAbsoluteNumbering(kind) {
			return []int{5070}
		}
		if kind == "movie" {
			return []int{2000}
		}
		return []int{2000, 5070}
	}
	categories := categoriesFromAny(config.Categories)
	if kind == "movie" {
		if values, ok := categories["movies"]; ok {
			return values
		}
		return []int{2000}
	}
	if usesAbsoluteNumbering(kind) {
		if values, ok := categories["anime"]; ok {
			return values
		}
		return []int{5070}
	}
	if values, ok := categories["tv"]; ok {
		return values
	}
	return []int{5000}
}

// Search queries all enabled indexers eligible for the given kind.
func (s *Service) Search(ctx context.Context, kind string, request SearchRequest) (SearchOutcome, error) {
	outcome := SearchOutcome{Results: []Result{}, Errors: []SearchError{}}
	all, err := s.List(ctx)
	if err != nil {
		return outcome, err
	}
	eligible := []Config{}
	for _, config := range all {
		if !config.Enabled {
			continue
		}
		if kind == "movie" && !config.EnableMovies {
			continue
		}
		if kind == "series" && !config.EnableTv {
			continue
		}
		if usesAbsoluteNumbering(kind) && !config.EnableAnime {
			continue
		}
		eligible = append(eligible, config)
	}
	for _, config := range eligible {
		internal, err := s.GetInternal(ctx, config.ID)
		if err != nil {
			outcome.Errors = append(outcome.Errors, SearchError{Indexer: config.Name, Error: err.Error()})
			if logErr := s.recordHealth(ctx, config.ID, false, err.Error()); logErr != nil && s.logger != nil {
				s.logger.Warn("could not record indexer health", "indexer", config.Name, "err", logErr)
			}
			continue
		}
		searchRequest := request
		if len(searchRequest.Categories) == 0 {
			searchRequest.Categories = s.categoriesFor(config, kind)
		}
		results, err := s.Adapter(internal).Search(ctx, searchRequest)
		if err != nil {
			outcome.Errors = append(outcome.Errors, SearchError{Indexer: config.Name, Error: err.Error()})
			if logErr := s.recordHealth(ctx, config.ID, false, err.Error()); logErr != nil && s.logger != nil {
				s.logger.Warn("could not record indexer health", "indexer", config.Name, "err", logErr)
			}
			if s.logger != nil {
				s.logger.Warn("indexer search failed", "indexer", config.Name, "err", err)
			}
			continue
		}
		if err := s.recordHealth(ctx, config.ID, true, ""); err != nil && s.logger != nil {
			s.logger.Warn("could not record indexer health", "indexer", config.Name, "err", err)
		}
		outcome.Results = append(outcome.Results, results...)
	}
	return outcome, nil
}

// FetchTorrent downloads a torrent with the indexer session when supported.
func (s *Service) FetchTorrent(ctx context.Context, indexerID, rawURL string) ([]byte, error) {
	adapter, err := s.AdapterFor(ctx, indexerID)
	if err != nil {
		return nil, err
	}
	fetcher, ok := adapter.(TorrentFetcher)
	if !ok {
		return nil, nil
	}
	return fetcher.FetchTorrent(ctx, rawURL)
}

func (s *Service) recordHealth(ctx context.Context, id string, ok bool, errorMessage string) error {
	var healthRaw sql.NullString
	err := s.db.QueryRow(ctx, `SELECT health FROM indexers WHERE id = ?`, id).Scan(&healthRaw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	health := map[string]any{"failures": 0}
	if healthRaw.Valid && healthRaw.String != "" {
		var parsed map[string]any
		if err := json.Unmarshal([]byte(healthRaw.String), &parsed); err == nil && parsed != nil {
			health = parsed
		}
	}
	failures := 0
	if existing, ok := health["failures"].(float64); ok {
		failures = int(existing)
	} else if existing, ok := health["failures"].(int); ok {
		failures = existing
	}
	if ok {
		failures = 0
	} else {
		failures++
	}
	health["failures"] = failures
	health["ok"] = ok
	if errorMessage != "" {
		health["error"] = errorMessage
	} else {
		health["error"] = nil
	}
	health["at"] = time.Now().UnixMilli()
	encoded, err := json.Marshal(health)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(ctx, `UPDATE indexers SET health = ? WHERE id = ?`, string(encoded), id)
	return err
}
