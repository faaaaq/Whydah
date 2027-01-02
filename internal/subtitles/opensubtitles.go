package subtitles

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
)

const (
	openSubtitlesAPIBase   = "https://api.opensubtitles.com/api/v1"
	openSubtitlesUserAgent = "Whydah/1.4.10"
	openSubtitlesTimeout   = 20 * time.Second
)

var subtitleExtensionPattern = regexp.MustCompile(`(?i)^\.[a-z0-9]+$`)

// SubtitleFileExtension extracts a normalized subtitle extension from a file
// name, falling back to the provided format or .srt.
func SubtitleFileExtension(fileName *string, fallback string) string {
	cleanName := ""
	if fileName != nil {
		cleanName = *fileName
	}
	if index := strings.IndexAny(cleanName, "?#"); index >= 0 {
		cleanName = cleanName[:index]
	}
	if index := strings.LastIndexAny(cleanName, "\\/"); index >= 0 {
		cleanName = cleanName[index+1:]
	}
	baseName := cleanName
	dot := strings.LastIndex(baseName, ".")
	if dot >= 0 && dot < len(baseName)-1 {
		extension := baseName[dot:]
		if subtitleExtensionPattern.MatchString(extension) {
			return strings.ToLower(extension)
		}
	}
	normalizedFallback := fallback
	if !strings.HasPrefix(normalizedFallback, ".") {
		normalizedFallback = "." + normalizedFallback
	}
	if subtitleExtensionPattern.MatchString(normalizedFallback) {
		return strings.ToLower(normalizedFallback)
	}
	return ".srt"
}

// OpenSubtitlesOptions configures an OpenSubtitles adapter.
type OpenSubtitlesOptions struct {
	APIKey   string
	Logger   *slog.Logger
	Username string
	Password string
	Client   *http.Client
	BaseURL  string
}

// OpenSubtitlesAdapter implements the OpenSubtitles.com REST API contract.
type OpenSubtitlesAdapter struct {
	apiKey   string
	logger   *slog.Logger
	username string
	password string
	client   *http.Client
	baseURL  string
	apiToken string
}

// NewOpenSubtitlesAdapter creates an OpenSubtitles adapter.
func NewOpenSubtitlesAdapter(opts OpenSubtitlesOptions) *OpenSubtitlesAdapter {
	client := opts.Client
	if client == nil {
		client = http.DefaultClient
	}
	baseURL := opts.BaseURL
	if baseURL == "" {
		baseURL = openSubtitlesAPIBase
	}
	return &OpenSubtitlesAdapter{
		apiKey: opts.APIKey, logger: opts.Logger, username: opts.Username, password: opts.Password,
		client: client, baseURL: strings.TrimSuffix(baseURL, "/"),
	}
}

func (a *OpenSubtitlesAdapter) ID() string   { return "opensubtitles" }
func (a *OpenSubtitlesAdapter) Name() string { return "OpenSubtitles" }

// Search searches OpenSubtitles subtitles.
func (a *OpenSubtitlesAdapter) Search(ctx context.Context, opts SearchOptions) ([]SubtitleSearchResult, error) {
	return a.searchSubtitles(ctx, opts, "search")
}

// Download requests a download link for a numeric OpenSubtitles file ID.
func (a *OpenSubtitlesAdapter) Download(ctx context.Context, id, _ string) (SubtitleDownload, error) {
	fileID := toFileID(id)
	if fileID == nil {
		return SubtitleDownload{}, apierr.New("subtitle_download_failed", "OpenSubtitles download requires a numeric file ID", http.StatusBadRequest, map[string]any{"fileId": id})
	}
	payload, err := a.apiRequest(ctx, "/download", "download", http.MethodPost, map[string]any{"file_id": *fileID})
	if err != nil {
		return SubtitleDownload{}, err
	}
	data, _ := payload.(map[string]any)
	downloadURL := ""
	if link := stringValue(data["link"]); link != nil {
		downloadURL = strings.TrimSpace(*link)
	}
	if downloadURL == "" {
		return SubtitleDownload{}, apierr.New("subtitle_download_failed", "OpenSubtitles download returned no download link", http.StatusBadGateway, map[string]any{"fileId": *fileID, "response": payload})
	}
	fileName := stringValue(data["file_name"])
	extension := SubtitleFileExtension(fileName, ".srt")
	return SubtitleDownload{
		Language: "unknown", Format: strings.TrimPrefix(extension, "."), Flags: []string{},
		DownloadURL: downloadURL, ProviderID: a.ID(), FileName: fileName,
		Requests: intValue(data["requests"]), Remaining: intValue(data["remaining"]),
		Message: stringValue(data["message"]), ResetTime: stringValue(data["reset_time"]), ResetTimeUTC: stringValue(data["reset_time_utc"]),
	}, nil
}

// Test performs a minimal search request to verify credentials.
func (a *OpenSubtitlesAdapter) Test(ctx context.Context) error {
	limit := 1
	_, err := a.searchSubtitles(ctx, SearchOptions{Language: "en", Limit: &limit}, "test")
	return err
}

func (a *OpenSubtitlesAdapter) searchSubtitles(ctx context.Context, opts SearchOptions, operation string) ([]SubtitleSearchResult, error) {
	query := a.buildQuery(opts)
	payload, err := a.apiRequest(ctx, "/subtitles?"+query, operation, http.MethodGet, nil)
	if err != nil {
		return nil, err
	}
	records := []any{}
	if object, ok := payload.(map[string]any); ok {
		if list, ok := object["data"].([]any); ok {
			records = list
		}
	}
	return a.parseResults(records, opts.Language), nil
}

func (a *OpenSubtitlesAdapter) apiRequest(ctx context.Context, path, operation, method string, body any) (any, error) {
	if a.hasCredentials() && a.apiToken == "" {
		if err := a.login(ctx); err != nil {
			return nil, err
		}
	}
	response, err := a.perform(ctx, path, method, body, true)
	if err != nil {
		return nil, err
	}
	if response.StatusCode == http.StatusUnauthorized && a.hasCredentials() {
		a.apiToken = ""
		if a.logger != nil {
			a.logger.Warn("OpenSubtitles token expired; logging in again", "provider", a.ID())
		}
		if err := a.login(ctx); err != nil {
			return nil, err
		}
		response, err = a.perform(ctx, path, method, body, true)
		if err != nil {
			return nil, err
		}
		if response.StatusCode == http.StatusUnauthorized {
			a.apiToken = ""
		}
	}
	payload, err := readJSONBody(response)
	if err != nil {
		return nil, err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, a.httpError(operation, response, payload)
	}
	return payload, nil
}

type cancelOnCloseBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b cancelOnCloseBody) Close() error {
	err := b.ReadCloser.Close()
	b.cancel()
	return err
}

func (a *OpenSubtitlesAdapter) perform(ctx context.Context, path, method string, body any, authenticated bool) (*http.Response, error) {
	reqCtx, cancel := context.WithTimeout(ctx, openSubtitlesTimeout)
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			cancel()
			return nil, err
		}
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(reqCtx, method, a.baseURL+path, reader)
	if err != nil {
		cancel()
		return nil, err
	}
	req.Header.Set("Api-Key", a.apiKey)
	req.Header.Set("User-Agent", openSubtitlesUserAgent)
	req.Header.Set("Accept", "application/json")
	if authenticated && a.apiToken != "" {
		req.Header.Set("Authorization", "Bearer "+a.apiToken)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	response, err := a.client.Do(req)
	if err != nil {
		cancel()
		return nil, err
	}
	response.Body = cancelOnCloseBody{ReadCloser: response.Body, cancel: cancel}
	return response, nil
}

func (a *OpenSubtitlesAdapter) login(ctx context.Context) error {
	if !a.hasCredentials() {
		return nil
	}
	response, err := a.perform(ctx, "/login", http.MethodPost, map[string]any{"username": a.username, "password": a.password}, false)
	if err != nil {
		return err
	}
	payload, err := readJSONBody(response)
	if err != nil {
		return err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return a.httpError("login", response, payload)
	}
	var token string
	if object, ok := payload.(map[string]any); ok {
		if value := stringValue(object["token"]); value != nil {
			token = *value
		}
	}
	if token == "" {
		return apierr.New("subtitle_auth_failed", "OpenSubtitles login returned no token", http.StatusBadGateway, map[string]any{"response": payload})
	}
	a.apiToken = token
	return nil
}

func (a *OpenSubtitlesAdapter) hasCredentials() bool {
	return a.username != "" && a.password != ""
}

func (a *OpenSubtitlesAdapter) buildQuery(opts SearchOptions) string {
	params := url.Values{}
	episodeSearch := opts.SeasonNumber != nil || opts.EpisodeNumber != nil
	params.Set("languages", opts.Language)
	params.Set("order_by", "download_count")
	params.Set("order_direction", "desc")
	limit := 10
	if opts.Limit != nil {
		limit = clampInteger(*opts.Limit, 1, 100)
	} else {
		limit = clampInteger(limit, 1, 100)
	}
	page := 1
	if opts.Page != nil {
		page = clampInteger(*opts.Page, 1, math.MaxInt32)
	} else {
		page = clampInteger(page, 1, math.MaxInt32)
	}
	params.Set("limit", strconv.Itoa(limit))
	params.Set("page", strconv.Itoa(page))
	if opts.Title != nil && *opts.Title != "" {
		params.Set("query", *opts.Title)
	}
	if opts.ImdbID != nil && *opts.ImdbID != "" {
		if episodeSearch {
			params.Set("parent_imdb_id", *opts.ImdbID)
		} else {
			params.Set("imdb_id", *opts.ImdbID)
		}
	}
	if opts.TmdbID != nil {
		if episodeSearch {
			params.Set("parent_tmdb_id", strconv.Itoa(*opts.TmdbID))
		} else {
			params.Set("tmdb_id", strconv.Itoa(*opts.TmdbID))
		}
	}
	if opts.Year != nil {
		params.Set("year", strconv.Itoa(*opts.Year))
	}
	if opts.SeasonNumber != nil {
		params.Set("season_number", strconv.Itoa(*opts.SeasonNumber))
	}
	if opts.EpisodeNumber != nil {
		params.Set("episode_number", strconv.Itoa(*opts.EpisodeNumber))
	}
	if opts.VideoHash != nil && *opts.VideoHash != "" {
		params.Set("moviehash", *opts.VideoHash)
	}
	if opts.VideoSize != nil {
		params.Set("file_size", strconv.FormatInt(*opts.VideoSize, 10))
	}
	return params.Encode()
}

func (a *OpenSubtitlesAdapter) parseResults(records []any, language string) []SubtitleSearchResult {
	results := []SubtitleSearchResult{}
	for _, item := range records {
		record, ok := item.(map[string]any)
		if !ok {
			continue
		}
		attributes, _ := record["attributes"].(map[string]any)
		if attributes == nil {
			attributes = map[string]any{}
		}
		feature, _ := attributes["feature_details"].(map[string]any)
		if feature == nil {
			feature = map[string]any{}
		}
		files, _ := attributes["files"].([]any)
		var fileID *int
		var selectedFile map[string]any
		for _, entry := range files {
			file, ok := entry.(map[string]any)
			if !ok {
				continue
			}
			candidate := anyToFileID(file["file_id"])
			if candidate == nil {
				continue
			}
			fileID = candidate
			selectedFile = file
			break
		}
		if fileID == nil {
			continue
		}
		fileName := firstStringPtr(stringValue(selectedFile["file_name"]), stringValue(attributes["file_name"]))
		release := stringValue(attributes["release"])
		hearingImpaired := booleanValue(attributes["hearing_impaired"])
		foreignPartsOnly := booleanValue(attributes["foreign_parts_only"])
		releaseGroups := []string{}
		if groups, ok := attributes["release_groups"].([]any); ok {
			for _, group := range groups {
				if text, ok := group.(string); ok {
					releaseGroups = append(releaseGroups, text)
				}
			}
		}
		fallbackFormat := "srt"
		if value := stringValue(attributes["format"]); value != nil {
			fallbackFormat = *value
		}
		id := firstStringPtr(stringValue(attributes["subtitle_id"]), stringValue(record["id"]))
		if id == nil {
			value := strconv.Itoa(*fileID)
			id = &value
		}
		resultLanguage := language
		if value := stringValue(attributes["language"]); value != nil {
			resultLanguage = *value
		}
		format := strings.TrimPrefix(SubtitleFileExtension(fileName, fallbackFormat), ".")
		isForced := foreignPartsOnly || booleanValue(attributes["forced"])
		movieName := firstStringPtr(
			stringValue(feature["movie_name"]), stringValue(feature["title"]),
			stringValue(attributes["movie_name"]), release,
		)
		movieNameValue := ""
		if movieName != nil {
			movieNameValue = *movieName
		}
		hi := hearingImpaired
		fpo := foreignPartsOnly
		ai := booleanValue(attributes["ai_translated"])
		mt := booleanValue(attributes["machine_translated"])
		results = append(results, SubtitleSearchResult{
			ID: *id, ProviderID: a.ID(), FileID: fileID, FileName: fileName, Release: release,
			Language: resultLanguage, Format: format,
			Flags:           a.parseFlags(releaseGroups, isForced, hearingImpaired),
			MovieName:       movieNameValue,
			MovieYear:       intValue(firstAny(feature["year"], attributes["movie_year"])),
			SeasonNumber:    intValue(firstAny(feature["season_number"], feature["season"], attributes["season_number"])),
			EpisodeNumber:   intValue(firstAny(feature["episode_number"], feature["episode"], attributes["episode_number"])),
			DownloadCount:   intValue(attributes["download_count"]),
			Score:           numberValue(firstAny(attributes["score"], attributes["ratings"], attributes["rating"])),
			HearingImpaired: &hi, ForeignPartsOnly: &fpo, AITranslated: &ai, MachineTranslated: &mt,
			Bytes: 0, DownloadURL: "",
		})
	}
	return results
}

func (a *OpenSubtitlesAdapter) parseFlags(releaseGroups []string, isForced, hearingImpaired bool) []string {
	flags := []string{}
	if isForced {
		flags = append(flags, FlagForced)
	}
	sdh := hearingImpaired
	if !sdh {
		for _, group := range releaseGroups {
			if strings.Contains(strings.ToLower(group), "sdh") {
				sdh = true
				break
			}
		}
	}
	if sdh {
		flags = append(flags, FlagSDH)
	}
	for _, group := range releaseGroups {
		if strings.Contains(strings.ToLower(group), "cc") {
			flags = append(flags, FlagCC)
			break
		}
	}
	return flags
}

func (a *OpenSubtitlesAdapter) httpError(operation string, response *http.Response, payload any) *apierr.Error {
	data, _ := payload.(map[string]any)
	if data == nil {
		data = map[string]any{}
	}
	code := "subtitle_" + operation + "_failed"
	label := operation
	if operation == "login" {
		code = "subtitle_auth_failed"
		label = "login"
	}
	apiMessage := ""
	if value := stringValue(data["message"]); value != nil {
		apiMessage = *value
	}
	var retryAfterSeconds *int
	if response.StatusCode == http.StatusTooManyRequests {
		retryAfterSeconds = parseRetryAfter(response.Header.Get("retry-after"))
	}
	remaining := intValue(data["remaining"])
	resetTime := stringValue(data["reset_time"])
	resetTimeUTC := stringValue(data["reset_time_utc"])
	var bodyValue any = payload
	if text, ok := payload.(string); ok {
		runes := []rune(text)
		if len(runes) > 500 {
			runes = runes[:500]
		}
		bodyValue = string(runes)
	}
	details := map[string]any{"status": response.StatusCode, "body": bodyValue}
	if retryAfterSeconds != nil {
		details["retryAfter"] = *retryAfterSeconds
		details["retryAfterSeconds"] = *retryAfterSeconds
		details["retryAfterMs"] = *retryAfterSeconds * 1000
	}
	if remaining != nil {
		details["remaining"] = *remaining
	}
	if resetTime != nil {
		details["resetTime"] = *resetTime
	}
	if resetTimeUTC != nil {
		details["resetTimeUtc"] = *resetTimeUTC
	}
	if value := stringValue(data["message"]); value != nil {
		details["message"] = *value
	}
	message := "OpenSubtitles " + label + " failed: " + strconv.Itoa(response.StatusCode)
	if apiMessage != "" {
		message += " " + apiMessage
	}
	transient := response.StatusCode >= 500 || (response.StatusCode == http.StatusTooManyRequests && operation != "download" && (remaining == nil || *remaining != 0))
	err := apierr.New(code, message, response.StatusCode, details)
	err.Transient = transient
	return err
}

func readJSONBody(response *http.Response) (any, error) {
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, nil
	}
	if len(raw) == 0 {
		return nil, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return string(raw), nil
	}
	return value, nil
}

func isRecord(value any) (map[string]any, bool) {
	object, ok := value.(map[string]any)
	return object, ok
}

func stringValue(value any) *string {
	switch typed := value.(type) {
	case string:
		return &typed
	case json.Number:
		if number, err := typed.Float64(); err == nil && !math.IsNaN(number) && !math.IsInf(number, 0) {
			text := strconv.FormatFloat(number, 'f', -1, 64)
			return &text
		}
	case float64:
		if !math.IsNaN(typed) && !math.IsInf(typed, 0) {
			text := strconv.FormatFloat(typed, 'f', -1, 64)
			return &text
		}
	case int:
		text := strconv.Itoa(typed)
		return &text
	case int64:
		text := strconv.FormatInt(typed, 10)
		return &text
	}
	return nil
}

func numberValue(value any) *float64 {
	switch typed := value.(type) {
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) {
			return nil
		}
		return &typed
	case float32:
		number := float64(typed)
		return &number
	case int:
		number := float64(typed)
		return &number
	case int64:
		number := float64(typed)
		return &number
	case json.Number:
		number, err := typed.Float64()
		if err != nil || math.IsNaN(number) || math.IsInf(number, 0) {
			return nil
		}
		return &number
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return nil
		}
		number, err := strconv.ParseFloat(trimmed, 64)
		if err != nil || math.IsNaN(number) || math.IsInf(number, 0) {
			return nil
		}
		return &number
	}
	return nil
}

func intValue(value any) *int {
	number := numberValue(value)
	if number == nil || math.IsNaN(*number) || math.IsInf(*number, 0) {
		return nil
	}
	converted := int(*number)
	return &converted
}

func anyToFileID(value any) *int {
	number := numberValue(value)
	if number == nil {
		return nil
	}
	if math.Trunc(*number) != *number || *number <= 0 || *number > 9007199254740991 {
		return nil
	}
	converted := int(*number)
	return &converted
}

func toFileID(id string) *int {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return nil
	}
	parsed, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil || parsed <= 0 {
		return nil
	}
	value := int(parsed)
	return &value
}

func booleanValue(value any) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case float64:
		return typed == 1
	case int:
		return typed == 1
	case int64:
		return typed == 1
	case json.Number:
		parsed, err := typed.Float64()
		return err == nil && parsed == 1
	case string:
		return typed == "1" || typed == "true"
	}
	return false
}

func clampInteger(value, minimum, maximum int) int {
	if value < minimum {
		return minimum
	}
	if value > maximum {
		return maximum
	}
	return value
}

func parseRetryAfter(value string) *int {
	if value == "" {
		return nil
	}
	if seconds, err := strconv.ParseFloat(strings.TrimSpace(value), 64); err == nil && !math.IsNaN(seconds) && !math.IsInf(seconds, 0) {
		converted := int(math.Ceil(seconds))
		if converted < 0 {
			converted = 0
		}
		return &converted
	}
	for _, layout := range []string{http.TimeFormat, time.RFC1123, time.RFC1123Z, time.RFC850, time.ANSIC, time.RFC3339} {
		if date, err := time.Parse(layout, value); err == nil {
			converted := int(math.Ceil(float64(date.Sub(time.Now()).Milliseconds()) / 1000))
			if converted < 0 {
				converted = 0
			}
			return &converted
		}
	}
	return nil
}

func firstStringPtr(values ...*string) *string {
	for _, value := range values {
		if value != nil {
			return value
		}
	}
	return nil
}

func firstAny(values ...any) any {
	for _, value := range values {
		if value != nil {
			return value
		}
	}
	return nil
}
