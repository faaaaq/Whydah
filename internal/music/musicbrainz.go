package music

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/faaaaq/whydah/internal/db"
)

// DefaultMusicBrainzBaseURL mirrors musicbrainz.ts.
const DefaultMusicBrainzBaseURL = "https://musicbrainz.org/ws/2"

const (
	mbPublicInterval = 1000 * time.Millisecond
	mbLocalInterval  = 50 * time.Millisecond
	mbPositiveTTL    = 30 * 24 * time.Hour
	mbSearchTTL      = 7 * 24 * time.Hour
	mbNegativeTTL    = 24 * time.Hour
)

// MbArtist mirrors MbArtist.
type MbArtist struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	SortName       string `json:"sortName"`
	Disambiguation string `json:"disambiguation"`
	Country        string `json:"country"`
	Type           string `json:"type"`
	Overview       string `json:"overview"`
	ImageURL       string `json:"imageUrl"`
}

// MbAlbum mirrors MbAlbum.
type MbAlbum struct {
	MusicBrainzID  string `json:"musicbrainzId"`
	Title          string `json:"title"`
	PrimaryType    string `json:"primaryType"`
	SecondaryTypes string `json:"secondaryTypes"`
	Year           *int   `json:"year"`
	ReleaseDate    string `json:"releaseDate"`
	CoverURL       string `json:"coverUrl"`
	ArtistID       string `json:"artistId,omitempty"`
	ArtistName     string `json:"artistName,omitempty"`
	ReleaseID      string `json:"releaseId,omitempty"`
}

// MbTrack mirrors MbTrack.
type MbTrack struct {
	MusicBrainzID string `json:"musicbrainzId"`
	RecordingID   string `json:"recordingId"`
	Disc          int    `json:"disc"`
	Number        int    `json:"number"`
	Title         string `json:"title"`
	DurationMs    int64  `json:"durationMs"`
}

// MbRecordingHit mirrors MbRecordingHit.
type MbRecordingHit struct {
	RecordingID     string   `json:"recordingId"`
	Title           string   `json:"title"`
	Artist          string   `json:"artist"`
	DurationMs      int64    `json:"durationMs"`
	Score           float64  `json:"score"`
	ReleaseGroupIDs []string `json:"releaseGroupIds"`
}

// MbStatus mirrors MbStatus.
type MbStatus struct {
	BaseURL        string `json:"baseUrl"`
	DefaultBaseURL string `json:"defaultBaseUrl"`
	UsingDefault   bool   `json:"usingDefault"`
	CooldownUntil  int64  `json:"cooldownUntil"`
	Message        string `json:"message"`
	CacheEntries   int    `json:"cacheEntries"`
}

// MusicBrainzError mirrors MusicBrainzError.
type MusicBrainzError struct {
	Code         string
	Message      string
	RetryAfterMs int64
}

func (e *MusicBrainzError) Error() string { return e.Message }

func mbErr(code, message string) *MusicBrainzError {
	return &MusicBrainzError{Code: code, Message: message}
}

func isPrivateHost(host string) bool {
	lower := strings.ToLower(host)
	if lower == "localhost" {
		return true
	}
	if ip := net.ParseIP(lower); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			a, b := ip4[0], ip4[1]
			if a == 127 || a == 10 || (a == 192 && b == 168) || (a == 172 && b >= 16 && b <= 31) || (a == 169 && b == 254) {
				return true
			}
			return false
		}
		return lower == "::1" || strings.HasPrefix(lower, "fc") || strings.HasPrefix(lower, "fd") || strings.HasPrefix(lower, "fe80")
	}
	return false
}

var mbControlPattern = regexp.MustCompile(`[\x00-\x1f]`)

// NormalizeMusicBrainzBaseURL mirrors normalizeMusicBrainzBaseUrl.
func NormalizeMusicBrainzBaseURL(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" || len(value) > 2048 || strings.ContainsAny(value, "\r\n\t") {
		return "", mbErr("musicbrainz_invalid_url", "Enter a MusicBrainz base URL.")
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme == "" || parsed.Hostname() == "" {
		return "", mbErr("musicbrainz_invalid_url", "Enter a complete MusicBrainz URL such as https://musicbrainz.org or a local mirror address.")
	}
	if parsed.Hostname() == "" {
		return "", mbErr("musicbrainz_invalid_url", "Enter a MusicBrainz URL with a hostname.")
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", mbErr("musicbrainz_invalid_url", "MusicBrainz base URLs must use HTTPS. Plain HTTP is allowed only for localhost or a private LAN address.")
	}
	if parsed.User != nil {
		return "", mbErr("musicbrainz_invalid_url", "MusicBrainz base URLs cannot include a username or password.")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", mbErr("musicbrainz_invalid_url", "MusicBrainz base URLs cannot include a query string or fragment.")
	}
	if scheme == "http" && !isPrivateHost(parsed.Hostname()) {
		return "", mbErr("musicbrainz_invalid_url", "Plain HTTP is only allowed for localhost or a private LAN address. Use HTTPS for a public MusicBrainz base URL.")
	}
	if strings.Contains(parsed.EscapedPath(), "\\") || strings.Contains(parsed.Path, "\\") {
		return "", mbErr("musicbrainz_invalid_url", "MusicBrainz base URLs cannot contain a backslash in the path.")
	}
	for _, segment := range strings.Split(strings.Trim(parsed.Path, "/"), "/") {
		if segment == "" {
			continue
		}
		decoded, err := url.PathUnescape(segment)
		if err != nil {
			return "", mbErr("musicbrainz_invalid_url", "MusicBrainz base URLs cannot contain invalid encoding.")
		}
		if decoded == "." || decoded == ".." || strings.ContainsAny(decoded, "/\\") || mbControlPattern.MatchString(decoded) {
			return "", mbErr("musicbrainz_invalid_url", "MusicBrainz base URLs cannot contain path traversal or control characters.")
		}
	}
	cleanPath := strings.TrimRight(parsed.Path, "/")
	if cleanPath == "" || cleanPath == "/" {
		cleanPath = "/ws/2"
	} else if !strings.HasSuffix(cleanPath, "/ws/2") {
		cleanPath += "/ws/2"
	}
	return scheme + "://" + parsed.Host + cleanPath, nil
}

// MusicBrainzBaseIsLocal mirrors musicBrainzBaseIsLocal.
func MusicBrainzBaseIsLocal(base string) bool {
	parsed, err := url.Parse(base)
	if err != nil {
		return false
	}
	return isPrivateHost(parsed.Hostname())
}

func parseRetryAfter(value string, now time.Time) int64 {
	if value == "" {
		return 0
	}
	trimmed := strings.TrimSpace(value)
	if n, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
		if n < 0 {
			n = 0
		}
		return n * 1000
	}
	if parsed, err := http.ParseTime(trimmed); err == nil {
		delay := parsed.Sub(now).Milliseconds()
		if delay < 0 {
			return 0
		}
		return delay
	}
	return 0
}

func endpointIsSearch(endpoint string) bool {
	return endpoint == "/artist" || endpoint == "/release-group" || endpoint == "/recording" || endpoint == "/release"
}

func emptyResponse(body []byte) bool {
	var parsed map[string]any
	if err := json.Unmarshal(body, &parsed); err != nil {
		return false
	}
	for _, key := range []string{"artists", "release-groups", "recordings", "releases", "media", "tracks"} {
		if list, ok := parsed[key].([]any); ok {
			return len(list) == 0
		}
	}
	return false
}

func mbCacheKey(base, endpoint, query string) string {
	sum := sha256.Sum256([]byte(base + "\n" + endpoint + "\n" + query))
	return hex.EncodeToString(sum[:])
}

func sanitizeQuery(query map[string]any) string {
	keys := make([]string, 0, len(query))
	for key, value := range query {
		if value == nil || fmt.Sprint(value) == "" {
			continue
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, url.QueryEscape(key)+"="+url.QueryEscape(fmt.Sprint(query[key])))
	}
	return strings.Join(parts, "&")
}

// MusicBrainzClient ports MusicBrainzClient.
type MusicBrainzClient struct {
	db     *db.Raw
	logger *slog.Logger
	fetch  func(ctx context.Context, req *http.Request) (*http.Response, error)

	mu            sync.Mutex
	base          string
	lastRequestAt int64
	cleanupCount  int
}

// NewMusicBrainzClient creates a client.
func NewMusicBrainzClient(raw *db.Raw, logger *slog.Logger) *MusicBrainzClient {
	return &MusicBrainzClient{db: raw, logger: logger, base: DefaultMusicBrainzBaseURL}
}

// SetFetchImpl overrides HTTP for tests.
func (c *MusicBrainzClient) SetFetchImpl(fetch func(ctx context.Context, req *http.Request) (*http.Response, error)) {
	c.fetch = fetch
}

// BaseURL returns the active base URL.
func (c *MusicBrainzClient) BaseURL() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.base
}

// SetBase mirrors MusicBrainzClient.setBase.
func (c *MusicBrainzClient) SetBase(raw string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if raw == "" {
		c.base = DefaultMusicBrainzBaseURL
		return nil
	}
	normalized, err := NormalizeMusicBrainzBaseURL(raw)
	if err != nil {
		return err
	}
	c.base = normalized
	return nil
}

// Cooldown returns the active cooldown.
func (c *MusicBrainzClient) Cooldown(ctx context.Context) (int64, string, error) {
	var until int64
	var message string
	err := c.db.QueryRow(ctx, `SELECT cooldown_until, message FROM musicbrainz_provider_state WHERE id = 1`).Scan(&until, &message)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", nil
	}
	if err != nil {
		return 0, "", err
	}
	if until <= nowMs() {
		return 0, "", nil
	}
	return until, message, nil
}

// Status mirrors status.
func (c *MusicBrainzClient) Status(ctx context.Context) (MbStatus, error) {
	until, message, err := c.Cooldown(ctx)
	if err != nil {
		return MbStatus{}, err
	}
	var count int
	if err := c.db.QueryRow(ctx, `SELECT COUNT(*) AS n FROM musicbrainz_cache WHERE expires_at > ?`, nowMs()).Scan(&count); err != nil {
		return MbStatus{}, err
	}
	base := c.BaseURL()
	return MbStatus{
		BaseURL: base, DefaultBaseURL: DefaultMusicBrainzBaseURL, UsingDefault: base == DefaultMusicBrainzBaseURL,
		CooldownUntil: until, Message: message, CacheEntries: count,
	}, nil
}

func (c *MusicBrainzClient) waitForPacing(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	interval := mbPublicInterval
	if MusicBrainzBaseIsLocal(c.base) {
		interval = mbLocalInterval
	}
	wait := time.Until(time.UnixMilli(c.lastRequestAt).Add(interval))
	if wait > 0 {
		select {
		case <-ctx.Done():
			return mbErr("musicbrainz_cancelled", "MusicBrainz request cancelled")
		case <-time.After(wait):
		}
	}
	c.lastRequestAt = time.Now().UnixMilli()
	return nil
}

func (c *MusicBrainzClient) cleanupExpired(ctx context.Context) {
	c.mu.Lock()
	c.cleanupCount++
	count := c.cleanupCount
	c.mu.Unlock()
	if count%50 != 0 {
		return
	}
	if _, err := c.db.Exec(ctx, `DELETE FROM musicbrainz_cache WHERE key IN (SELECT key FROM musicbrainz_cache WHERE expires_at <= ? LIMIT 500)`, nowMs()); err != nil && c.logger != nil {
		c.logger.Warn("musicbrainz cache cleanup failed", "err", err)
	}
}

func (c *MusicBrainzClient) saveCooldown(ctx context.Context, untilMs int64, message string) {
	if len(message) > 500 {
		message = message[:500]
	}
	if _, err := c.db.Exec(ctx,
		`INSERT INTO musicbrainz_provider_state (id, cooldown_until, message, updated_at) VALUES (1, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET cooldown_until = excluded.cooldown_until, message = excluded.message, updated_at = excluded.updated_at`,
		untilMs, message, nowMs()); err != nil && c.logger != nil {
		c.logger.Warn("could not persist musicbrainz cooldown", "err", err)
	}
}

type mbRequestOptions struct {
	MaxBytes int
	Signal   context.Context
	Allow404 *bool
}

func (c *MusicBrainzClient) requestJSON(ctx context.Context, endpoint string, query map[string]any, opts mbRequestOptions) (map[string]any, error) {
	until, cooldownMessage, err := c.Cooldown(ctx)
	if err != nil {
		return nil, err
	}
	now := nowMs()
	if until > now {
		message := cooldownMessage
		if message == "" {
			message = fmt.Sprintf("MusicBrainz asked to wait until %s.", time.UnixMilli(until).UTC().Format(time.RFC3339Nano))
		}
		return nil, &MusicBrainzError{Code: "music_rate_limited", Message: message, RetryAfterMs: until - now}
	}
	combined := map[string]any{}
	for key, value := range query {
		combined[key] = value
	}
	combined["fmt"] = "json"
	normalizedQuery := sanitizeQuery(combined)
	base := c.BaseURL()
	key := mbCacheKey(base, endpoint, normalizedQuery)
	var cachedBody string
	var expiresAt int64
	err = c.db.QueryRow(ctx, `SELECT body, expires_at FROM musicbrainz_cache WHERE key = ?`, key).Scan(&cachedBody, &expiresAt)
	if err == nil && expiresAt > now {
		var parsed map[string]any
		if json.Unmarshal([]byte(cachedBody), &parsed) == nil {
			return parsed, nil
		}
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err := c.waitForPacing(ctx); err != nil {
		return nil, err
	}
	requestURL := base + endpoint + "?" + normalizedQuery
	reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, requestURL, nil)
	if err != nil {
		return nil, mbErr("musicbrainz_unavailable", "MusicBrainz could not be reached: "+err.Error())
	}
	userAgent := os.Getenv("WHYDAH_MUSICBRAINZ_USER_AGENT")
	if userAgent == "" {
		userAgent = "Whydah/1.2 (https://github.com/faaaaq/Whydah)"
	}
	req.Header.Set("user-agent", userAgent)
	req.Header.Set("accept", "application/json")
	var response *http.Response
	if c.fetch != nil {
		response, err = c.fetch(reqCtx, req)
	} else {
		client := &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		response, err = client.Do(req)
	}
	if err != nil {
		return nil, mbErr("musicbrainz_unavailable", "MusicBrainz could not be reached: "+err.Error())
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusTooManyRequests || response.StatusCode == http.StatusServiceUnavailable {
		delay := parseRetryAfter(response.Header.Get("retry-after"), time.Now())
		if delay == 0 {
			delay = 60_000
		}
		until := nowMs() + delay
		message := fmt.Sprintf("MusicBrainz is rate limiting requests. Try again after %s.", time.UnixMilli(until).UTC().Format(time.RFC3339Nano))
		c.saveCooldown(ctx, until, message)
		return nil, &MusicBrainzError{Code: "music_rate_limited", Message: message, RetryAfterMs: delay}
	}
	if response.StatusCode == http.StatusNotFound {
		allow404 := true
		if opts.Allow404 != nil {
			allow404 = *opts.Allow404
		}
		if allow404 {
			return nil, nil
		}
		return nil, mbErr("musicbrainz_not_found", "MusicBrainz does not know that item.")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, mbErr("musicbrainz_unavailable", fmt.Sprintf("MusicBrainz returned HTTP %d.", response.StatusCode))
	}
	maxBytes := opts.MaxBytes
	if maxBytes == 0 {
		maxBytes = 2 * 1024 * 1024
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, int64(maxBytes)+1))
	if err != nil {
		return nil, mbErr("musicbrainz_unavailable", "MusicBrainz returned an unreadable response.")
	}
	if len(body) > maxBytes {
		return nil, mbErr("musicbrainz_unavailable", "MusicBrainz response exceeded the size limit.")
	}
	var parsed map[string]any
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, mbErr("musicbrainz_unavailable", "MusicBrainz returned an unreadable response.")
	}
	ttl := mbPositiveTTL
	if emptyResponse(body) {
		ttl = mbNegativeTTL
	} else if endpointIsSearch(endpoint) {
		ttl = mbSearchTTL
	}
	expires := nowMs() + ttl.Milliseconds()
	if _, err := c.db.Exec(ctx,
		`INSERT INTO musicbrainz_cache (key, base_url, endpoint, query, body, expires_at, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(key) DO UPDATE SET body = excluded.body, expires_at = excluded.expires_at, created_at = excluded.created_at`,
		key, base, endpoint, normalizedQuery, string(body), expires, nowMs()); err != nil && c.logger != nil {
		c.logger.Warn("could not write musicbrainz cache", "err", err)
	}
	go c.cleanupExpired(context.Background())
	return parsed, nil
}

func objMap(value any) map[string]any {
	if m, ok := value.(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

func objList(value any) []map[string]any {
	list, ok := value.([]any)
	if !ok {
		return nil
	}
	out := make([]map[string]any, 0, len(list))
	for _, entry := range list {
		if m, ok := entry.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func strVal(value any) string {
	if value == nil {
		return ""
	}
	if s, ok := value.(string); ok {
		return s
	}
	return fmt.Sprint(value)
}

func numVal(value any) float64 {
	switch v := value.(type) {
	case float64:
		return v
	case int:
		return float64(v)
	case int64:
		return float64(v)
	case json.Number:
		f, _ := v.Float64()
		return f
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(v), 64)
		return f
	default:
		return 0
	}
}

func artistFromRaw(raw map[string]any) MbArtist {
	relations := objList(raw["relations"])
	imageURL := ""
	for _, rel := range relations {
		if strVal(rel["type"]) == "image" {
			imageURL = strVal(rel["url"])
			break
		}
	}
	country := strVal(raw["country"])
	if country == "" {
		if begin := objMap(raw["begin-area"]); len(begin) > 0 {
			if codes := begin["iso-3166-1-codes"]; codes != nil {
				country = strVal(codes)
			}
		}
	}
	if country == "" {
		if area := objMap(raw["area"]); len(area) > 0 {
			country = strVal(area["name"])
		}
	}
	name := strVal(raw["name"])
	sortName := strVal(raw["sort-name"])
	if sortName == "" {
		sortName = name
	}
	return MbArtist{
		ID: strVal(raw["id"]), Name: name, SortName: sortName,
		Disambiguation: strVal(raw["disambiguation"]), Country: country,
		Type: strVal(raw["type"]), Overview: strVal(raw["disambiguation"]), ImageURL: imageURL,
	}
}

func albumFromRaw(raw map[string]any) MbAlbum {
	credits := objList(raw["artist-credit"])
	artistID, artistName := "", ""
	if len(credits) > 0 {
		artist := objMap(credits[0]["artist"])
		artistID = strVal(artist["id"])
		artistName = strVal(artist["name"])
	}
	secondary := ""
	if list, ok := raw["secondary-types"].([]any); ok {
		parts := make([]string, 0, len(list))
		for _, item := range list {
			parts = append(parts, strVal(item))
		}
		secondary = strings.Join(parts, ",")
	}
	date := strVal(raw["first-release-date"])
	var year *int
	if match := yearPattern.FindStringSubmatch(date); len(match) > 1 {
		if parsed, err := strconv.Atoi(match[1]); err == nil {
			year = &parsed
		}
	}
	id := strVal(raw["id"])
	coverURL := ""
	if id != "" {
		coverURL = "https://coverartarchive.org/release-group/" + id + "/front-500"
	}
	if artistID == "" {
		return MbAlbum{MusicBrainzID: id, Title: strVal(raw["title"]), PrimaryType: strVal(raw["primary-type"]), SecondaryTypes: secondary, Year: year, ReleaseDate: date, CoverURL: coverURL}
	}
	return MbAlbum{MusicBrainzID: id, Title: strVal(raw["title"]), PrimaryType: strVal(raw["primary-type"]), SecondaryTypes: secondary, Year: year, ReleaseDate: date, CoverURL: coverURL, ArtistID: artistID, ArtistName: artistName}
}

// SearchArtistsResult is the response of SearchArtists.
type SearchArtistsResult struct {
	Artists []MbArtist `json:"artists"`
	Total   int        `json:"total"`
	Page    int        `json:"page"`
}

// SearchArtists mirrors searchArtists.
func (c *MusicBrainzClient) SearchArtists(ctx context.Context, query string, page, limit int) (SearchArtistsResult, error) {
	if page < 1 {
		page = 1
	}
	offset := (page - 1) * limit
	data, err := c.requestJSON(ctx, "/artist", map[string]any{"query": query, "limit": limit, "offset": offset}, mbRequestOptions{})
	if err != nil {
		return SearchArtistsResult{}, err
	}
	artists := []MbArtist{}
	for _, raw := range objList(data["artists"]) {
		artists = append(artists, artistFromRaw(raw))
	}
	total := 0
	if data != nil {
		total = int(numVal(data["count"]))
	}
	return SearchArtistsResult{Artists: artists, Total: total, Page: page}, nil
}

// GetArtist mirrors getArtist.
func (c *MusicBrainzClient) GetArtist(ctx context.Context, mbid string) (*MbArtist, error) {
	allow404 := true
	data, err := c.requestJSON(ctx, "/artist/"+url.PathEscape(mbid), map[string]any{"inc": "url-rels"}, mbRequestOptions{Allow404: &allow404})
	if err != nil || data == nil {
		return nil, err
	}
	artist := artistFromRaw(data)
	return &artist, nil
}

// GetArtistReleaseGroups mirrors getArtistReleaseGroups.
func (c *MusicBrainzClient) GetArtistReleaseGroups(ctx context.Context, artistMbid string) ([]MbAlbum, error) {
	albums := []MbAlbum{}
	const limit = 100
	for offset := 0; offset < 1000; offset += limit {
		data, err := c.requestJSON(ctx, "/release-group", map[string]any{"artist": artistMbid, "inc": "artist-credits", "limit": limit, "offset": offset}, mbRequestOptions{MaxBytes: 4 * 1024 * 1024})
		if err != nil {
			return nil, err
		}
		rows := objList(data["release-groups"])
		for _, raw := range rows {
			albums = append(albums, albumFromRaw(raw))
		}
		if len(rows) < limit {
			break
		}
	}
	return albums, nil
}

// ReleaseGroupDetail mirrors getReleaseGroup result.
type ReleaseGroupDetail struct {
	Album  MbAlbum   `json:"album"`
	Artist *MbArtist `json:"artist"`
}

// GetReleaseGroup mirrors getReleaseGroup.
func (c *MusicBrainzClient) GetReleaseGroup(ctx context.Context, mbid string) (*ReleaseGroupDetail, error) {
	allow404 := true
	data, err := c.requestJSON(ctx, "/release-group/"+url.PathEscape(mbid), map[string]any{"inc": "artist-credits"}, mbRequestOptions{Allow404: &allow404})
	if err != nil || data == nil {
		return nil, err
	}
	album := albumFromRaw(data)
	var artist *MbArtist
	credits := objList(data["artist-credit"])
	if len(credits) > 0 {
		if rawArtist := objMap(credits[0]["artist"]); len(rawArtist) > 0 {
			mapped := artistFromRaw(rawArtist)
			artist = &mapped
		}
	}
	return &ReleaseGroupDetail{Album: album, Artist: artist}, nil
}

// ReleaseSummary mirrors getReleaseGroupReleases entry.
type ReleaseSummary struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Date   string `json:"date"`
	Status string `json:"status"`
	Tracks int    `json:"tracks"`
}

// GetReleaseGroupReleases mirrors getReleaseGroupReleases.
func (c *MusicBrainzClient) GetReleaseGroupReleases(ctx context.Context, releaseGroupID string) ([]ReleaseSummary, error) {
	data, err := c.requestJSON(ctx, "/release", map[string]any{"release-group": releaseGroupID, "inc": "media", "limit": 100}, mbRequestOptions{MaxBytes: 8 * 1024 * 1024})
	if err != nil {
		return nil, err
	}
	out := []ReleaseSummary{}
	for _, raw := range objList(data["releases"]) {
		tracks := 0
		if media, ok := raw["media"].([]any); ok {
			for _, medium := range media {
				tracks += int(numVal(objMap(medium)["track-count"]))
			}
		}
		out = append(out, ReleaseSummary{
			ID: strVal(raw["id"]), Title: strVal(raw["title"]), Date: strVal(raw["date"]),
			Status: strVal(raw["status"]), Tracks: tracks,
		})
	}
	return out, nil
}

// GetReleaseTracks mirrors getReleaseTracks.
func (c *MusicBrainzClient) GetReleaseTracks(ctx context.Context, releaseID string) ([]MbTrack, error) {
	data, err := c.requestJSON(ctx, "/release/"+url.PathEscape(releaseID), map[string]any{"inc": "recordings+artist-credits"}, mbRequestOptions{MaxBytes: 8 * 1024 * 1024})
	if err != nil {
		return nil, err
	}
	tracks := []MbTrack{}
	for index, medium := range objList(data["media"]) {
		disc := int(numVal(medium["position"]))
		if disc == 0 {
			disc = index + 1
		}
		if disc == 0 {
			disc = 1
		}
		for _, raw := range objList(medium["tracks"]) {
			recording := objMap(raw["recording"])
			title := strVal(raw["title"])
			if title == "" {
				title = strVal(recording["title"])
			}
			if title == "" {
				continue
			}
			recordingID := strVal(recording["id"])
			if recordingID == "" {
				recordingID = strVal(raw["id"])
			}
			number := int(numVal(raw["position"]))
			if number == 0 {
				number = int(numVal(raw["number"]))
			}
			if number == 0 {
				number = len(tracks) + 1
			}
			duration := int64(numVal(raw["length"]))
			if duration == 0 {
				duration = int64(numVal(recording["length"]))
			}
			tracks = append(tracks, MbTrack{MusicBrainzID: strVal(raw["id"]), RecordingID: recordingID, Disc: disc, Number: number, Title: title, DurationMs: duration})
		}
	}
	return tracks, nil
}

// GetReleaseGroupTracks mirrors getReleaseGroupTracks.
func (c *MusicBrainzClient) GetReleaseGroupTracks(ctx context.Context, releaseGroupID string) ([]MbTrack, error) {
	releases, err := c.GetReleaseGroupReleases(ctx, releaseGroupID)
	if err != nil {
		return nil, err
	}
	official := []ReleaseSummary{}
	for _, release := range releases {
		if strings.ToLower(release.Status) == "official" {
			official = append(official, release)
		}
	}
	pool := official
	if len(pool) == 0 {
		pool = releases
	}
	if len(pool) == 0 {
		return []MbTrack{}, nil
	}
	sort.SliceStable(pool, func(i, j int) bool {
		a, b := pool[i].Date, pool[j].Date
		if a == "" {
			a = "9999"
		}
		if b == "" {
			b = "9999"
		}
		if a != b {
			return a < b
		}
		return pool[i].ID < pool[j].ID
	})
	return c.GetReleaseTracks(ctx, pool[0].ID)
}

// SearchRecordings mirrors searchRecordings.
func (c *MusicBrainzClient) SearchRecordings(ctx context.Context, query string, limit int) ([]MbRecordingHit, error) {
	data, err := c.requestJSON(ctx, "/recording", map[string]any{"query": query, "limit": limit}, mbRequestOptions{})
	if err != nil {
		return nil, err
	}
	out := []MbRecordingHit{}
	for _, raw := range objList(data["recordings"]) {
		credits := objList(raw["artist-credit"])
		names := []string{}
		for _, credit := range credits {
			artist := objMap(credit["artist"])
			name := strVal(artist["name"])
			if name == "" {
				name = strVal(credit["name"])
			}
			if name != "" {
				names = append(names, name)
			}
		}
		seenGroups := map[string]bool{}
		groups := []string{}
		for _, release := range objList(raw["releases"]) {
			groupID := strVal(objMap(release["release-group"])["id"])
			if groupID != "" && !seenGroups[groupID] {
				seenGroups[groupID] = true
				groups = append(groups, groupID)
			}
		}
		out = append(out, MbRecordingHit{
			RecordingID: strVal(raw["id"]), Title: strVal(raw["title"]), Artist: strings.Join(names, ", "),
			DurationMs: int64(numVal(raw["length"])), Score: numVal(raw["score"]), ReleaseGroupIDs: groups,
		})
	}
	return out, nil
}

// SearchReleaseGroupSummaries mirrors the private requestJson usage in searchMusicBrainzAlbums.
func (c *MusicBrainzClient) SearchReleaseGroupSummaries(ctx context.Context, query string, limit int) ([]map[string]any, error) {
	data, err := c.requestJSON(ctx, "/release-group", map[string]any{"query": query, "inc": "artist-credits", "limit": limit}, mbRequestOptions{})
	if err != nil {
		return nil, err
	}
	rows := objList(data["release-groups"])
	out := make([]map[string]any, 0, len(rows))
	for _, raw := range rows {
		credits := objList(raw["artist-credit"])
		artistName := ""
		if len(credits) > 0 {
			artistName = strVal(objMap(credits[0]["artist"])["name"])
		}
		date := strVal(raw["first-release-date"])
		var year any
		if match := yearPattern.FindStringSubmatch(date); len(match) > 1 {
			parsed, _ := strconv.Atoi(match[1])
			year = parsed
		}
		out = append(out, map[string]any{
			"musicbrainzId": strVal(raw["id"]), "title": strVal(raw["title"]),
			"artistName": artistName, "year": year, "primaryType": strVal(raw["primary-type"]),
		})
	}
	return out, nil
}
