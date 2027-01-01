package requests

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/metadata"
	"github.com/faaaaq/whydah/internal/security/secretbox"
	"github.com/faaaaq/whydah/internal/settings"
)

const maxListItems = 500

// ListCandidate is one title parsed from a request list.
type ListCandidate struct {
	Kind   string `json:"kind"`
	TmdbID *int   `json:"tmdbId,omitempty"`
	ImdbID string `json:"imdbId,omitempty"`
	Title  string `json:"title"`
	Year   *int   `json:"year,omitempty"`
}

// ListResult is the summary recorded after a list sync.
type ListResult struct {
	Found            int `json:"found"`
	Requested        int `json:"requested"`
	AlreadyOwned     int `json:"alreadyOwned"`
	AlreadyRequested int `json:"alreadyRequested"`
	Unresolved       int `json:"unresolved"`
	SkippedKind      int `json:"skippedKind"`
}

// RequestList is the API representation of a request_lists row.
type RequestList struct {
	ID           string      `json:"id"`
	UserID       string      `json:"userId"`
	Username     string      `json:"username,omitempty"`
	Provider     string      `json:"provider"`
	Reference    string      `json:"reference"`
	Name         string      `json:"name"`
	Kind         string      `json:"kind"`
	Enabled      bool        `json:"enabled"`
	AutoRequest  bool        `json:"autoRequest"`
	PendingItems int         `json:"pendingItems"`
	LastSyncAt   *int64      `json:"lastSyncAt"`
	LastError    *string     `json:"lastError"`
	LastResult   *ListResult `json:"lastResult"`
	CreatedAt    int64       `json:"createdAt"`
}

type listRow struct {
	id             string
	userID         string
	provider       string
	reference      string
	name           string
	kind           string
	enabled        int64
	autoRequest    int64
	itemsJSON      sql.NullString
	lastSyncAt     sql.NullInt64
	lastError      sql.NullString
	lastResultJSON sql.NullString
	createdAt      int64
	username       sql.NullString
}

const listColumns = `l.id, l.user_id, l.provider, l.reference, l.name, l.kind, l.enabled, l.auto_request,
  l.items_json, l.last_sync_at, l.last_error, l.last_result_json, l.created_at, u.username`

func scanList(row scanner) (listRow, error) {
	var r listRow
	err := row.Scan(&r.id, &r.userID, &r.provider, &r.reference, &r.name, &r.kind, &r.enabled, &r.autoRequest,
		&r.itemsJSON, &r.lastSyncAt, &r.lastError, &r.lastResultJSON, &r.createdAt, &r.username)
	return r, err
}

func (r listRow) mapList() RequestList {
	list := RequestList{
		ID:          r.id,
		UserID:      r.userID,
		Provider:    r.provider,
		Reference:   r.reference,
		Name:        r.name,
		Kind:        r.kind,
		Enabled:     r.enabled != 0,
		AutoRequest: r.autoRequest != 0,
		LastSyncAt:  nullInt64(r.lastSyncAt),
		LastError:   nullString(r.lastError),
		CreatedAt:   r.createdAt,
	}
	if r.username.Valid {
		list.Username = r.username.String
	}
	if r.lastResultJSON.Valid && r.lastResultJSON.String != "" {
		var result ListResult
		if err := json.Unmarshal([]byte(r.lastResultJSON.String), &result); err == nil {
			list.LastResult = &result
		}
	}
	if r.itemsJSON.Valid && r.itemsJSON.String != "" {
		var items []ListCandidate
		if err := json.Unmarshal([]byte(r.itemsJSON.String), &items); err == nil {
			list.PendingItems = len(items)
		}
	}
	return list
}

func jsTrim(value string) string {
	return strings.TrimFunc(value, func(r rune) bool {
		return unicode.IsSpace(r) || r == '\uFEFF'
	})
}

var (
	tmdbListURL       = regexp.MustCompile(`(?i)themoviedb\.org/list/`)
	tmdbListIDSegment = regexp.MustCompile(`(?i)list/(\d+)`)
	tmdbPrefix        = regexp.MustCompile(`(?i)^tmdb:`)
	traktListURL      = regexp.MustCompile(`(?i)trakt\.tv/users/`)
	traktPrefix       = regexp.MustCompile(`(?i)^trakt:`)
	httpHostPrefix    = regexp.MustCompile(`(?i)^https?://[^/]+`)
	fragmentOrQuery   = regexp.MustCompile(`[?#].*$`)
	imdbListURL       = regexp.MustCompile(`(?i)imdb\.com/list/`)
	imdbListIDSegment = regexp.MustCompile(`(?i)list/(ls\d+)`)
	imdbPrefix        = regexp.MustCompile(`(?i)^imdb:`)
	digitsOnly        = regexp.MustCompile(`^\d+$`)
	imdbListID        = regexp.MustCompile(`(?i)^ls\d+$`)
	imdbTitleID       = regexp.MustCompile(`^tt\d+$`)
	imdbTypeSeparator = regexp.MustCompile(`[\s_-]+`)
	imdbConstHeader   = regexp.MustCompile(`(?i)^const$`)
	yearPattern       = regexp.MustCompile(`\d{4}`)
)

// ParseRequestListReference parses a TMDB/Trakt/IMDb list URL or id.
func ParseRequestListReference(input string, provider string) (string, string, error) {
	value := jsTrim(input)
	if value == "" {
		return "", "", apierr.BadRequest("Enter a list URL or id", nil)
	}
	if tmdbListURL.MatchString(value) || tmdbPrefix.MatchString(value) || (provider == "tmdb" && digitsOnly.MatchString(value)) {
		id := ""
		if match := tmdbListIDSegment.FindStringSubmatch(value); match != nil {
			id = match[1]
		} else {
			id = jsTrim(tmdbPrefix.ReplaceAllString(value, ""))
		}
		if !digitsOnly.MatchString(id) {
			return "", "", apierr.BadRequest("That does not look like a TMDB list id", nil)
		}
		return "tmdb", id, nil
	}
	if traktListURL.MatchString(value) || traktPrefix.MatchString(value) {
		replaced := traktPrefix.ReplaceAllString(value, "")
		replaced = httpHostPrefix.ReplaceAllString(replaced, "")
		replaced = fragmentOrQuery.ReplaceAllString(replaced, "")
		rawParts := strings.Split(replaced, "/")
		parts := make([]string, 0, len(rawParts))
		for _, part := range rawParts {
			if part != "" {
				parts = append(parts, part)
			}
		}
		if len(parts) > 0 && parts[0] == "users" {
			parts = parts[1:]
		}
		user := ""
		if len(parts) > 0 {
			user = parts[0]
		}
		listIndex := -1
		for i, part := range parts {
			if part == "lists" {
				listIndex = i
				break
			}
		}
		slug := ""
		if listIndex >= 0 {
			if listIndex+1 < len(parts) {
				slug = parts[listIndex+1]
			}
		} else if len(parts) > 1 {
			slug = parts[1]
		}
		if user == "" || slug == "" {
			return "", "", apierr.BadRequest("Use a Trakt list URL like https://trakt.tv/users/name/lists/slug", nil)
		}
		return "trakt", user + "/" + slug, nil
	}
	if imdbListURL.MatchString(value) || imdbPrefix.MatchString(value) || (provider == "imdb" && imdbListID.MatchString(value)) || imdbListID.MatchString(value) {
		id := ""
		if match := imdbListIDSegment.FindStringSubmatch(value); match != nil {
			id = match[1]
		} else {
			id = jsTrim(imdbPrefix.ReplaceAllString(value, ""))
		}
		if !imdbListID.MatchString(id) {
			return "", "", apierr.BadRequest("That does not look like an IMDb list id (ls…)", nil)
		}
		return "imdb", strings.ToLower(id), nil
	}
	return "", "", apierr.BadRequest("Paste a TMDB, Trakt or IMDb list URL (or a list id)", nil)
}

// ParseCsv splits CSV text into rows, matching the parser in lists.ts.
func ParseCsv(text string) [][]string {
	rows := [][]string{}
	row := []string{}
	field := strings.Builder{}
	quoted := false
	runes := []rune(text)
	rowHasCells := func(cells []string) bool {
		for _, cell := range cells {
			if len(cell) > 0 {
				return true
			}
		}
		return false
	}
	for i := 0; i < len(runes); i++ {
		ch := runes[i]
		if quoted {
			if ch == '"' {
				if i+1 < len(runes) && runes[i+1] == '"' {
					field.WriteRune('"')
					i++
				} else {
					quoted = false
				}
			} else {
				field.WriteRune(ch)
			}
			continue
		}
		switch ch {
		case '"':
			quoted = true
		case ',':
			row = append(row, field.String())
			field.Reset()
		case '\n', '\r':
			if ch == '\r' && i+1 < len(runes) && runes[i+1] == '\n' {
				i++
			}
			row = append(row, field.String())
			field.Reset()
			if rowHasCells(row) {
				rows = append(rows, row)
			}
			row = []string{}
		default:
			field.WriteRune(ch)
		}
	}
	row = append(row, field.String())
	if rowHasCells(row) {
		rows = append(rows, row)
	}
	return rows
}

// ParseImdbCsv parses an IMDb list CSV export into candidates.
func ParseImdbCsv(csv string) ([]ListCandidate, error) {
	rows := ParseCsv(csv)
	if len(rows) == 0 {
		return []ListCandidate{}, nil
	}
	headerIndex := -1
	for i, row := range rows {
		for _, cell := range row {
			if imdbConstHeader.MatchString(jsTrim(cell)) {
				headerIndex = i
				break
			}
		}
		if headerIndex >= 0 {
			break
		}
	}
	if headerIndex < 0 {
		return nil, apierr.BadRequest("The CSV has no IMDb Const column. Export the list from IMDb and upload that file.", nil)
	}
	header := make([]string, len(rows[headerIndex]))
	for i, cell := range rows[headerIndex] {
		header[i] = strings.ToLower(jsTrim(cell))
	}
	col := func(name string) int {
		for i, cell := range header {
			if cell == name {
				return i
			}
		}
		return -1
	}
	constCol := col("const")
	titleCol := col("title")
	yearCol := col("year")
	typeCol := col("title type")
	cellAt := func(row []string, index int) string {
		if index < 0 || index >= len(row) {
			return ""
		}
		return row[index]
	}
	candidates := []ListCandidate{}
	seen := map[string]bool{}
	for _, row := range rows[headerIndex+1:] {
		imdbID := jsTrim(cellAt(row, constCol))
		if !imdbTitleID.MatchString(imdbID) || seen[imdbID] {
			continue
		}
		rawType := ""
		if typeCol >= 0 {
			rawType = strings.ToLower(jsTrim(cellAt(row, typeCol)))
			rawType = imdbTypeSeparator.ReplaceAllString(rawType, "")
		}
		if rawType == "tvepisode" || rawType == "videogame" {
			continue
		}
		kind := "movie"
		if strings.HasPrefix(rawType, "tvseries") || strings.HasPrefix(rawType, "tvminiseries") {
			kind = "series"
		}
		var year *int
		if yearCol >= 0 {
			if match := yearPattern.FindString(cellAt(row, yearCol)); match != "" {
				parsed, err := strconv.Atoi(match)
				if err == nil && parsed != 0 {
					year = &parsed
				}
			}
		}
		title := ""
		if titleCol >= 0 {
			title = jsTrim(cellAt(row, titleCol))
		}
		seen[imdbID] = true
		candidates = append(candidates, ListCandidate{ImdbID: imdbID, Kind: kind, Title: title, Year: year})
		if len(candidates) >= maxListItems {
			break
		}
	}
	if len(candidates) == 0 {
		return nil, apierr.BadRequest("No titles were found in that CSV", nil)
	}
	return candidates, nil
}

// ListOptions configures a ListService.
type ListOptions struct {
	DB           *db.Raw
	Logger       *slog.Logger
	Metadata     *metadata.Service
	Requests     *Service
	Settings     *settings.Store
	Secrets      *secretbox.Box
	Now          func() int64
	TMDBBaseURL  string
	TraktBaseURL string
	HTTPClient   *http.Client
}

// ListService is the RequestListService port.
type ListService struct {
	db           *db.Raw
	logger       *slog.Logger
	metadata     *metadata.Service
	requests     *Service
	settings     *settings.Store
	secrets      *secretbox.Box
	now          func() int64
	tmdbBaseURL  string
	traktBaseURL string
	httpClient   *http.Client
}

// NewListService creates a request list service.
func NewListService(opts ListOptions) *ListService {
	now := opts.Now
	if now == nil {
		now = func() int64 { return time.Now().UnixMilli() }
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	tmdbBase := opts.TMDBBaseURL
	if tmdbBase == "" {
		tmdbBase = "https://api.themoviedb.org/3"
	}
	traktBase := opts.TraktBaseURL
	if traktBase == "" {
		traktBase = "https://api.trakt.tv"
	}
	requestsSvc := opts.Requests
	if requestsSvc == nil && opts.DB != nil {
		requestsSvc = NewService(Options{DB: opts.DB, Logger: logger, Metadata: opts.Metadata})
	}
	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{}
	}
	return &ListService{
		db:           opts.DB,
		logger:       logger,
		metadata:     opts.Metadata,
		requests:     requestsSvc,
		settings:     opts.Settings,
		secrets:      opts.Secrets,
		now:          now,
		tmdbBaseURL:  strings.TrimRight(tmdbBase, "/"),
		traktBaseURL: strings.TrimRight(traktBase, "/"),
		httpClient:   client,
	}
}

func (l *ListService) tmdbKey(ctx context.Context) string {
	if l.db != nil {
		var encrypted sql.NullString
		err := l.db.QueryRow(ctx, `SELECT api_key_enc FROM metadata_providers WHERE kind = 'tmdb'`).Scan(&encrypted)
		if err == nil && encrypted.Valid && encrypted.String != "" && l.secrets != nil {
			if plaintext, decErr := l.secrets.Decrypt(encrypted.String); decErr == nil && len(plaintext) > 0 {
				return string(plaintext)
			}
		}
	}
	return os.Getenv("WHYDAH_TMDB_KEY")
}

func (l *ListService) traktClientID(ctx context.Context) (string, error) {
	if l.settings == nil {
		return "", nil
	}
	current, err := l.settings.Load(ctx, false)
	if err != nil {
		return "", err
	}
	return current.RequestLists.TraktClientID, nil
}

// ProviderStatus mirrors RequestListService.providers.
type ProviderStatus struct {
	Tmdb  bool   `json:"tmdb"`
	Trakt bool   `json:"trakt"`
	Imdb  string `json:"imdb"`
}

// Providers reports which list providers are configured.
func (l *ListService) Providers(ctx context.Context) (ProviderStatus, error) {
	status := ProviderStatus{Imdb: "csv"}
	status.Tmdb = strings.TrimSpace(l.tmdbKey(ctx)) != ""
	if clientID, err := l.traktClientID(ctx); err == nil {
		status.Trakt = strings.TrimSpace(clientID) != ""
	}
	return status, nil
}

// List returns request lists newest first.
func (l *ListService) List(ctx context.Context, userID string) ([]RequestList, error) {
	query := `SELECT ` + listColumns + ` FROM request_lists l LEFT JOIN users u ON u.id = l.user_id`
	var args []any
	if userID != "" {
		query += ` WHERE l.user_id = ?`
		args = append(args, userID)
	}
	query += ` ORDER BY l.created_at DESC`
	rows, err := l.db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RequestList{}
	for rows.Next() {
		row, err := scanList(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, row.mapList())
	}
	return out, rows.Err()
}

// Get returns a list by id, or nil when missing.
func (l *ListService) Get(ctx context.Context, id string) (*RequestList, error) {
	row := l.db.QueryRow(ctx, `SELECT `+listColumns+` FROM request_lists l LEFT JOIN users u ON u.id = l.user_id WHERE l.id = ?`, id)
	listRow, err := scanList(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	mapped := listRow.mapList()
	return &mapped, nil
}

// CreateListInput is the input for ListService.Create.
type CreateListInput struct {
	UserID      string
	URL         string
	Provider    *string
	Name        *string
	Kind        *string
	AutoRequest *bool
}

func truncateUTF16(value string, max int) string {
	units := utf16.Encode([]rune(value))
	if len(units) <= max {
		return value
	}
	return string(utf16.Decode(units[:max]))
}

// Create validates the list reference, fetches provider metadata when needed,
// and stores the list.
func (l *ListService) Create(ctx context.Context, input CreateListInput) (RequestList, error) {
	providerValue := ""
	if input.Provider != nil {
		providerValue = *input.Provider
	}
	provider, reference, err := ParseRequestListReference(input.URL, providerValue)
	if err != nil {
		return RequestList{}, err
	}
	var duplicate string
	err = l.db.QueryRow(ctx,
		`SELECT id FROM request_lists WHERE user_id = ? AND provider = ? AND reference = ?`,
		input.UserID, provider, reference).Scan(&duplicate)
	if err == nil {
		return RequestList{}, apierr.BadRequest("You already have this list", nil)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return RequestList{}, err
	}
	name := ""
	if input.Name != nil {
		name = jsTrim(*input.Name)
	}
	kind := "mixed"
	if input.Kind != nil {
		kind = *input.Kind
	}
	switch provider {
	case "tmdb":
		body, err := l.fetchTMDBList(ctx, reference, 1)
		if err != nil {
			return RequestList{}, err
		}
		if name == "" {
			name = body.Name
		}
		if input.Kind == nil {
			kind = "mixed"
			if len(body.Items) > 0 {
				firstKind := body.Items[0].Kind
				allSame := true
				for _, item := range body.Items {
					if item.Kind != firstKind {
						allSame = false
						break
					}
				}
				if allSame && firstKind != "" {
					kind = firstKind
				}
			}
		}
	case "trakt":
		info, err := l.fetchTraktList(ctx, reference, true)
		if err != nil {
			return RequestList{}, err
		}
		if name == "" {
			name = info.Name
		}
	}
	if name == "" {
		name = reference
	}
	autoRequest := true
	if input.AutoRequest != nil && !*input.AutoRequest {
		autoRequest = false
	}
	enabled := 1
	if !autoRequest {
		enabled = 1
	}
	autoRequestValue := 0
	if autoRequest {
		autoRequestValue = 1
	}
	id := ids.NewULID()
	if _, err := l.db.Exec(ctx,
		`INSERT INTO request_lists (id, user_id, provider, reference, name, kind, enabled, auto_request, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, input.UserID, provider, reference, truncateUTF16(name, 200), kind, enabled, autoRequestValue, l.now()); err != nil {
		return RequestList{}, err
	}
	list, err := l.Get(ctx, id)
	if err != nil {
		return RequestList{}, err
	}
	if list == nil {
		return RequestList{}, apierr.NotFound("Request list")
	}
	return *list, nil
}

// ListActor identifies who is mutating a list.
type ListActor struct {
	UserID string
	Admin  bool
}

// UpdateListInput holds optional list patches.
type UpdateListInput struct {
	Name        *string
	Kind        *string
	Enabled     *bool
	AutoRequest *bool
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

// RequireOwned loads a list and checks ownership.
func (l *ListService) RequireOwned(ctx context.Context, id string, actor ListActor) (RequestList, error) {
	list, err := l.Get(ctx, id)
	if err != nil {
		return RequestList{}, err
	}
	if list == nil || (!actor.Admin && list.UserID != actor.UserID) {
		return RequestList{}, apierr.NotFound("Request list")
	}
	return *list, nil
}

// Update patches a list.
func (l *ListService) Update(ctx context.Context, id string, actor ListActor, patch UpdateListInput) (RequestList, error) {
	list, err := l.RequireOwned(ctx, id, actor)
	if err != nil {
		return RequestList{}, err
	}
	name := list.Name
	if patch.Name != nil {
		name = *patch.Name
	}
	kind := list.Kind
	if patch.Kind != nil {
		kind = *patch.Kind
	}
	enabled := list.Enabled
	if patch.Enabled != nil {
		enabled = *patch.Enabled
	}
	autoRequest := list.AutoRequest
	if patch.AutoRequest != nil {
		autoRequest = *patch.AutoRequest
	}
	if _, err := l.db.Exec(ctx,
		`UPDATE request_lists SET name = ?, kind = ?, enabled = ?, auto_request = ? WHERE id = ?`,
		truncateUTF16(name, 200), kind, boolInt(enabled), boolInt(autoRequest), id); err != nil {
		return RequestList{}, err
	}
	updated, err := l.Get(ctx, id)
	if err != nil {
		return RequestList{}, err
	}
	if updated == nil {
		return RequestList{}, apierr.NotFound("Request list")
	}
	return *updated, nil
}

// Remove deletes a list.
func (l *ListService) Remove(ctx context.Context, id string, actor ListActor) error {
	if _, err := l.RequireOwned(ctx, id, actor); err != nil {
		return err
	}
	_, err := l.db.Exec(ctx, `DELETE FROM request_lists WHERE id = ?`, id)
	return err
}

// ImportCsv stores parsed IMDb CSV candidates for a list.
func (l *ListService) ImportCsv(ctx context.Context, id string, actor ListActor, csv string) (int, error) {
	list, err := l.RequireOwned(ctx, id, actor)
	if err != nil {
		return 0, err
	}
	if list.Provider != "imdb" {
		return 0, apierr.BadRequest("CSV import is only used for IMDb lists", nil)
	}
	if len(utf16.Encode([]rune(csv))) > 1_000_000 {
		return 0, apierr.BadRequest("That CSV is too large (limit 1 MB)", nil)
	}
	items, err := ParseImdbCsv(csv)
	if err != nil {
		return 0, err
	}
	encoded, err := json.Marshal(items)
	if err != nil {
		return 0, err
	}
	if _, err := l.db.Exec(ctx,
		`UPDATE request_lists SET items_json = ?, items_at = ?, last_error = NULL WHERE id = ?`,
		string(encoded), l.now(), id); err != nil {
		return 0, err
	}
	return len(items), nil
}

// Sync refreshes a list, resolving and optionally requesting new titles.
func (l *ListService) Sync(ctx context.Context, id string) (ListResult, error) {
	list, err := l.Get(ctx, id)
	if err != nil {
		return ListResult{}, err
	}
	if list == nil {
		return ListResult{}, apierr.NotFound("Request list")
	}
	result, err := l.syncList(ctx, list)
	if err != nil {
		message := truncateUTF16(err.Error(), 500)
		_, _ = l.db.Exec(ctx, `UPDATE request_lists SET last_error = ? WHERE id = ?`, message, id)
		return ListResult{}, err
	}
	return result, nil
}

func (l *ListService) syncList(ctx context.Context, list *RequestList) (ListResult, error) {
	candidates, err := l.loadCandidates(ctx, list)
	if err != nil {
		return ListResult{}, err
	}
	result := ListResult{Found: len(candidates)}
	limit := len(candidates)
	if limit > maxListItems {
		limit = maxListItems
	}
	for _, candidate := range candidates[:limit] {
		if list.Kind != "mixed" && candidate.Kind != list.Kind {
			result.SkippedKind++
			continue
		}
		resolved, err := l.resolve(ctx, candidate)
		if err != nil {
			return ListResult{}, err
		}
		if resolved == nil {
			result.Unresolved++
			continue
		}
		if resolved.TmdbID != nil && *resolved.TmdbID != 0 {
			var ownedID string
			err := l.db.QueryRow(ctx, `SELECT id FROM library_items WHERE tmdb_id = ? LIMIT 1`, *resolved.TmdbID).Scan(&ownedID)
			if err == nil {
				result.AlreadyOwned++
				continue
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return ListResult{}, err
			}
		}
		var tmdbValue any
		if resolved.TmdbID != nil && *resolved.TmdbID != 0 {
			tmdbValue = *resolved.TmdbID
		}
		var imdbValue any
		if resolved.ImdbID != "" {
			imdbValue = resolved.ImdbID
		}
		var existingID string
		err = l.db.QueryRow(ctx,
			`SELECT id FROM media_requests WHERE user_id = ? AND ((tmdb_id IS NOT NULL AND tmdb_id = ?) OR (imdb_id IS NOT NULL AND imdb_id = ?)) LIMIT 1`,
			list.UserID, tmdbValue, imdbValue).Scan(&existingID)
		if err == nil {
			result.AlreadyRequested++
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return ListResult{}, err
		}
		if !list.AutoRequest {
			continue
		}
		title := resolved.Title
		if title == "" {
			title = candidate.Title
		}
		note := "From list “" + list.Name + "”"
		if _, err := l.requests.Create(ctx, CreateRequestInput{
			UserID: list.UserID,
			Kind:   resolved.Kind,
			TmdbID: resolved.TmdbID,
			ImdbID: stringOrNil(resolved.ImdbID),
			Title:  title,
			Year:   resolved.Year,
			Note:   &note,
		}, CreateOptions{Silent: true}); err != nil {
			return ListResult{}, err
		}
		result.Requested++
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return ListResult{}, err
	}
	now := l.now()
	if _, err := l.db.Exec(ctx,
		`UPDATE request_lists SET last_sync_at = ?, last_error = NULL, last_result_json = ? WHERE id = ?`,
		now, string(encoded), list.ID); err != nil {
		return ListResult{}, err
	}
	message := fmt.Sprintf("%d titles · %d requests · %d in library · %d already requested",
		result.Found, result.Requested, result.AlreadyOwned, result.AlreadyRequested)
	if _, err := l.db.Exec(ctx,
		`INSERT INTO activity (id, at, level, category, title, message) VALUES (?, ?, 'info', 'request', ?, ?)`,
		ids.NewULID(), now, "Request list synced: "+list.Name, message); err != nil {
		return ListResult{}, err
	}
	l.logger.Info("request list synced", "list", list.ID,
		"found", result.Found, "requested", result.Requested, "alreadyOwned", result.AlreadyOwned, "alreadyRequested", result.AlreadyRequested)
	return result, nil
}

func stringOrNil(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

// SyncDue syncs enabled lists not synced within the last 6 hours.
func (l *ListService) SyncDue(ctx context.Context) (int, error) {
	rows, err := l.db.Query(ctx, `SELECT id FROM request_lists WHERE enabled = 1`)
	if err != nil {
		return 0, err
	}
	var listIDs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		listIDs = append(listIDs, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	synced := 0
	for _, id := range listIDs {
		list, err := l.Get(ctx, id)
		if err != nil || list == nil {
			continue
		}
		if list.LastSyncAt != nil && l.now()-*list.LastSyncAt < 6*60*60_000 {
			continue
		}
		if _, err := l.Sync(ctx, id); err != nil {
			l.logger.Warn("scheduled request list sync failed", "err", err, "list", id)
		}
		synced++
	}
	return synced, nil
}

func (l *ListService) loadCandidates(ctx context.Context, list *RequestList) ([]ListCandidate, error) {
	switch list.Provider {
	case "imdb":
		var raw sql.NullString
		err := l.db.QueryRow(ctx, `SELECT items_json FROM request_lists WHERE id = ?`, list.ID).Scan(&raw)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if !raw.Valid || raw.String == "" {
			return nil, apierr.BadRequest("Upload the IMDb CSV export for this list before syncing", nil)
		}
		var items []ListCandidate
		if err := json.Unmarshal([]byte(raw.String), &items); err != nil {
			return nil, apierr.BadRequest("The stored IMDb list data is unreadable; upload the CSV again", nil)
		}
		return items, nil
	case "tmdb":
		id := list.Reference
		if index := strings.Index(id, "/"); index >= 0 {
			id = id[:index]
		}
		body, err := l.fetchTMDBList(ctx, id, maxListItems)
		if err != nil {
			return nil, err
		}
		return body.Items, nil
	default:
		info, err := l.fetchTraktList(ctx, list.Reference, false)
		if err != nil {
			return nil, err
		}
		return info.Items, nil
	}
}

func (l *ListService) resolve(ctx context.Context, candidate ListCandidate) (*ListCandidate, error) {
	if candidate.TmdbID != nil && *candidate.TmdbID != 0 {
		return &candidate, nil
	}
	if candidate.ImdbID == "" {
		return nil, nil
	}
	if l.metadata == nil {
		return nil, nil
	}
	ids := metadata.ExternalIds{Imdb: candidate.ImdbID}
	tryMovie := func() (*metadata.MetadataItem, error) {
		return l.metadata.GetMovie(ctx, ids, metadata.PriorityNewItem)
	}
	trySeries := func() (*metadata.MetadataItem, error) {
		return l.metadata.GetSeries(ctx, ids, metadata.PriorityNewItem)
	}
	var meta *metadata.MetadataItem
	var err error
	if candidate.Kind == "series" {
		meta, err = trySeries()
		if err != nil {
			return nil, err
		}
		if meta == nil {
			meta, err = tryMovie()
			if err != nil {
				return nil, err
			}
		}
	} else {
		meta, err = tryMovie()
		if err != nil {
			return nil, err
		}
		if meta == nil {
			meta, err = trySeries()
			if err != nil {
				return nil, err
			}
		}
	}
	if meta == nil {
		return nil, nil
	}
	kind := "movie"
	if meta.Kind == metadata.KindSeries {
		kind = "series"
	}
	var tmdbID *int
	if meta.IDs.Tmdb != 0 {
		value := meta.IDs.Tmdb
		tmdbID = &value
	}
	imdbID := meta.IDs.Imdb
	if imdbID == "" {
		imdbID = candidate.ImdbID
	}
	title := meta.Title
	if title == "" {
		title = candidate.Title
	}
	year := meta.Year
	if year == nil {
		year = candidate.Year
	}
	return &ListCandidate{Kind: kind, TmdbID: tmdbID, ImdbID: imdbID, Title: title, Year: year}, nil
}

type cancelReadCloser struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c *cancelReadCloser) Close() error {
	err := c.ReadCloser.Close()
	c.cancel()
	return err
}

func (l *ListService) rawFetch(ctx context.Context, rawURL string, headers map[string]string) (*http.Response, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		cancel()
		return nil, err
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := l.httpClient.Do(req)
	if err != nil {
		cancel()
		return nil, err
	}
	resp.Body = &cancelReadCloser{ReadCloser: resp.Body, cancel: cancel}
	return resp, nil
}

type tmdbListResponse struct {
	Name  *string `json:"name"`
	Items []struct {
		MediaType    string  `json:"media_type"`
		ID           int64   `json:"id"`
		Title        *string `json:"title"`
		Name         *string `json:"name"`
		ReleaseDate  *string `json:"release_date"`
		FirstAirDate *string `json:"first_air_date"`
	} `json:"items"`
}

type listFetchResult struct {
	Name  string
	Items []ListCandidate
}

func (l *ListService) fetchTMDBList(ctx context.Context, id string, limit int) (listFetchResult, error) {
	key := strings.TrimSpace(l.tmdbKey(ctx))
	if key == "" {
		return listFetchResult{}, apierr.BadRequest("TMDB is not configured. Add a TMDB key in Settings → Metadata.", nil)
	}
	bearer := strings.Contains(key, ".")
	parsed, err := url.Parse(l.tmdbBaseURL + "/list/" + url.PathEscape(id))
	if err != nil {
		return listFetchResult{}, err
	}
	query := parsed.Query()
	query.Set("language", "en-US")
	if !bearer {
		query.Set("api_key", key)
	}
	parsed.RawQuery = query.Encode()
	headers := map[string]string{}
	if bearer {
		headers["authorization"] = "Bearer " + key
	}
	resp, err := l.rawFetch(ctx, parsed.String(), headers)
	if err != nil {
		return listFetchResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return listFetchResult{}, apierr.BadRequest("TMDB could not find that list (it must be public)", nil)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return listFetchResult{}, apierr.BadRequest(fmt.Sprintf("TMDB list request failed (%d)", resp.StatusCode), nil)
	}
	var body tmdbListResponse
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return listFetchResult{}, err
	}
	name := "TMDB list " + id
	if body.Name != nil {
		name = *body.Name
	}
	items := []ListCandidate{}
	for _, item := range body.Items {
		if item.ID == 0 || (item.MediaType != "movie" && item.MediaType != "tv") {
			continue
		}
		kind := "movie"
		if item.MediaType == "tv" {
			kind = "series"
		}
		title := ""
		if item.Title != nil {
			title = *item.Title
		} else if item.Name != nil {
			title = *item.Name
		}
		date := ""
		if item.ReleaseDate != nil {
			date = *item.ReleaseDate
		} else if item.FirstAirDate != nil {
			date = *item.FirstAirDate
		}
		var year *int
		if len(date) >= 4 {
			if parsedYear, err := strconv.Atoi(date[:4]); err == nil && parsedYear != 0 {
				year = &parsedYear
			}
		}
		tmdbID := int(item.ID)
		items = append(items, ListCandidate{Kind: kind, TmdbID: &tmdbID, Title: title, Year: year})
		if len(items) >= limit {
			break
		}
	}
	return listFetchResult{Name: name, Items: items}, nil
}

type traktItem struct {
	Type  string `json:"type"`
	Movie *struct {
		Title string `json:"title"`
		Year  *int   `json:"year"`
		IDs   *struct {
			Tmdb *int   `json:"tmdb"`
			Imdb string `json:"imdb"`
		} `json:"ids"`
	} `json:"movie"`
	Show *struct {
		Title string `json:"title"`
		Year  *int   `json:"year"`
		IDs   *struct {
			Tmdb *int   `json:"tmdb"`
			Imdb string `json:"imdb"`
		} `json:"ids"`
	} `json:"show"`
}

func (l *ListService) fetchTraktList(ctx context.Context, reference string, metadataOnly bool) (listFetchResult, error) {
	clientID, err := l.traktClientID(ctx)
	if err != nil {
		return listFetchResult{}, err
	}
	clientID = strings.TrimSpace(clientID)
	if clientID == "" {
		return listFetchResult{}, apierr.BadRequest("Trakt lists need a Trakt API client id. Ask an admin to add one in Settings → Import Lists.", nil)
	}
	parts := strings.Split(reference, "/")
	user := parts[0]
	slug := ""
	if len(parts) > 1 {
		slug = parts[1]
	}
	headers := map[string]string{
		"content-type":      "application/json",
		"trakt-api-version": "2",
		"trakt-api-key":     clientID,
	}
	watchlist := slug == "watchlist"
	base := ""
	if watchlist {
		base = l.traktBaseURL + "/users/" + url.PathEscape(user) + "/watchlist"
	} else {
		base = l.traktBaseURL + "/users/" + url.PathEscape(user) + "/lists/" + url.PathEscape(slug)
	}
	fallbackName := user + "'s Trakt list"
	if watchlist {
		fallbackName = user + "'s Trakt watchlist"
	}
	if metadataOnly {
		if watchlist {
			return listFetchResult{Name: fallbackName, Items: []ListCandidate{}}, nil
		}
		if name := l.fetchTraktListName(ctx, base, headers); name != nil {
			return listFetchResult{Name: *name, Items: []ListCandidate{}}, nil
		}
		return listFetchResult{Name: fallbackName, Items: []ListCandidate{}}, nil
	}
	if watchlist {
		items := []ListCandidate{}
		for _, mediaType := range []string{"movies", "shows"} {
			pageItems, err := l.fetchTraktPages(ctx, base+"/"+mediaType, headers)
			if err != nil {
				return listFetchResult{}, err
			}
			items = append(items, pageItems...)
		}
		return listFetchResult{Name: fallbackName, Items: items}, nil
	}
	items, err := l.fetchTraktPages(ctx, base+"/items", headers)
	if err != nil {
		return listFetchResult{}, err
	}
	name := fallbackName
	if fetched := l.fetchTraktListName(ctx, base, headers); fetched != nil {
		name = *fetched
	}
	return listFetchResult{Name: name, Items: items}, nil
}

func (l *ListService) fetchTraktPages(ctx context.Context, baseURL string, headers map[string]string) ([]ListCandidate, error) {
	items := []ListCandidate{}
	for page := 1; page <= 5; page++ {
		separator := "?"
		if strings.Contains(baseURL, "?") {
			separator = "&"
		}
		pageURL := fmt.Sprintf("%s%sextended=full&limit=100&page=%d", baseURL, separator, page)
		resp, err := l.rawFetch(ctx, pageURL, headers)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode == http.StatusNotFound {
			resp.Body.Close()
			return nil, apierr.BadRequest("Trakt could not find that list (it must be public)", nil)
		}
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			resp.Body.Close()
			return nil, apierr.BadRequest("Trakt rejected the client id. Check Settings → Import Lists.", nil)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			status := resp.StatusCode
			resp.Body.Close()
			return nil, apierr.BadRequest(fmt.Sprintf("Trakt request failed (%d)", status), nil)
		}
		var body []traktItem
		decodeErr := json.NewDecoder(resp.Body).Decode(&body)
		pageCountHeader := resp.Header.Get("x-pagination-page-count")
		resp.Body.Close()
		if decodeErr != nil {
			return nil, decodeErr
		}
		items = append(items, mapTraktItems(body)...)
		if len(items) > maxListItems {
			items = items[:maxListItems]
		}
		pageCount := 1
		if pageCountHeader != "" {
			if parsed, err := strconv.Atoi(strings.TrimSpace(pageCountHeader)); err == nil {
				pageCount = parsed
			} else {
				pageCount = math.MaxInt
			}
		}
		if len(body) == 0 || page >= pageCount || len(items) >= maxListItems {
			break
		}
	}
	return items, nil
}

func (l *ListService) fetchTraktListName(ctx context.Context, baseURL string, headers map[string]string) *string {
	resp, err := l.rawFetch(ctx, baseURL, headers)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil
	}
	var body struct {
		Name *string `json:"name"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil
	}
	return body.Name
}

func mapTraktItems(items []traktItem) []ListCandidate {
	out := []ListCandidate{}
	for _, item := range items {
		var title string
		var year *int
		var idsTmdb *int
		var idsImdb string
		kind := "movie"
		if item.Movie != nil {
			title = item.Movie.Title
			year = item.Movie.Year
			if item.Movie.IDs != nil {
				idsTmdb = item.Movie.IDs.Tmdb
				idsImdb = item.Movie.IDs.Imdb
			}
		} else if item.Show != nil {
			kind = "series"
			title = item.Show.Title
			year = item.Show.Year
			if item.Show.IDs != nil {
				idsTmdb = item.Show.IDs.Tmdb
				idsImdb = item.Show.IDs.Imdb
			}
		} else {
			continue
		}
		if item.Type == "show" || item.Show != nil {
			kind = "series"
		}
		var tmdbID *int
		if idsTmdb != nil && *idsTmdb != 0 {
			value := *idsTmdb
			tmdbID = &value
		}
		out = append(out, ListCandidate{Kind: kind, TmdbID: tmdbID, ImdbID: idsImdb, Title: title, Year: year})
		if len(out) >= maxListItems {
			break
		}
	}
	return out
}
