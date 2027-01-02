package music

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	tidalAuthBase        = "https://auth.tidal.com/v1/oauth2"
	tidalAPIBase         = "https://api.tidal.com/v1"
	tidalScope           = "r_usr+w_usr+w_sub"
	defaultTidalClientID = "4N3n6Q1x95LL5K7p"
	defaultTidalKey      = "oKOXfJW371cX6xaZ0PyhgGNBdNLlBZd4AKKYougMjik="
)

// DefaultTidalQuality mirrors DEFAULT_TIDAL_QUALITY.
const DefaultTidalQuality = "HI_RES_LOSSLESS"

var tidalQualities = map[string]bool{"LOW": true, "HIGH": true, "LOSSLESS": true, "HI_RES_LOSSLESS": true}
var tidalTrackURLPattern = regexp.MustCompile(`^https://(?:www\.)?tidal\.com/(?:browse/)?track/[0-9]{1,20}$`)
var tidalAlbumURLPattern = regexp.MustCompile(`^https://(?:www\.)?tidal\.com/(?:browse/)?album/[0-9]{1,20}$`)
var tidalTrackIDPattern = regexp.MustCompile(`tidal\.com/(?:browse/)?track/(\d{1,20})`)
var tidalAlbumIDPattern = regexp.MustCompile(`tidal\.com/(?:browse/)?album/(\d{1,20})`)

// TidalToken mirrors TidalToken.
type TidalToken struct {
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken"`
	ExpiresAt    int64  `json:"expiresAt"`
	UserID       string `json:"userId,omitempty"`
}

// TidalLoginState mirrors TidalLoginState.
type TidalLoginState struct {
	Phase                   string   `json:"phase"`
	Result                  *string  `json:"result,omitempty"`
	Error                   *string  `json:"error,omitempty"`
	Lines                   []string `json:"lines"`
	VerificationURI         string   `json:"verificationUri,omitempty"`
	VerificationURIComplete string   `json:"verificationUriComplete,omitempty"`
	UserCode                string   `json:"userCode,omitempty"`
	StartedAt               *int64   `json:"startedAt,omitempty"`
}

// TidalStatus mirrors TidalStatus.
type TidalStatus struct {
	Available         bool             `json:"available"`
	LoggedIn          bool             `json:"loggedIn"`
	TokenPresent      bool             `json:"tokenPresent"`
	Quality           string           `json:"quality"`
	VerificationState string           `json:"verificationState"`
	VerifiedAt        *int64           `json:"verifiedAt,omitempty"`
	Detail            string           `json:"detail,omitempty"`
	Login             *TidalLoginState `json:"login,omitempty"`
}

// TidalError mirrors TidalError.
type TidalError struct {
	Code    string
	Message string
}

func (e *TidalError) Error() string { return e.Message }

func tidalErr(code, message string) *TidalError { return &TidalError{Code: code, Message: message} }

// TidalIntegrationData mirrors TidalIntegrationData.
type TidalIntegrationData struct {
	Token             *TidalToken      `json:"token,omitempty"`
	VerifiedAt        *int64           `json:"verifiedAt,omitempty"`
	VerificationState string           `json:"verificationState,omitempty"`
	Quality           string           `json:"quality,omitempty"`
	Login             *TidalLoginState `json:"login,omitempty"`
}

// TidalStore mirrors TidalStore.
type TidalStore interface {
	Load(ctx context.Context) (*TidalIntegrationData, error)
	Save(ctx context.Context, data *TidalIntegrationData) error
}

// TidalArtistSummary mirrors TidalArtistSummary.
type TidalArtistSummary struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// TidalAlbumSummary mirrors TidalAlbumSummary.
type TidalAlbumSummary struct {
	TidalID     string `json:"tidalId"`
	Title       string `json:"title"`
	ReleaseDate string `json:"releaseDate"`
	Year        *int   `json:"year"`
	PrimaryType string `json:"primaryType"`
	TrackCount  *int   `json:"trackCount"`
	CoverURL    string `json:"coverUrl"`
	ArtistName  string `json:"artistName"`
}

// TidalTrackSummary mirrors TidalTrackSummary.
type TidalTrackSummary struct {
	TidalID    string `json:"tidalId"`
	Title      string `json:"title"`
	Disc       int    `json:"disc"`
	Number     int    `json:"number"`
	DurationMs int64  `json:"durationMs"`
}

// TidalAlbumDetail mirrors TidalAlbumDetail.
type TidalAlbumDetail struct {
	Album  TidalAlbumSummary   `json:"album"`
	Tracks []TidalTrackSummary `json:"tracks"`
}

// TidalTrackSearchItem mirrors TidalTrackSearchItem.
type TidalTrackSearchItem struct {
	TidalID       string `json:"tidalId"`
	Title         string `json:"title"`
	Artist        string `json:"artist"`
	PrimaryArtist string `json:"primaryArtist"`
	Album         string `json:"album"`
	AlbumArtist   string `json:"albumArtist"`
	DurationMs    int64  `json:"durationMs"`
	CoverURL      string `json:"coverUrl"`
}

func tidalCoverURL(value any) string {
	raw := strings.TrimSpace(anyToString(value))
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(raw), "http://") || strings.HasPrefix(strings.ToLower(raw), "https://") {
		return raw
	}
	if !uuidLikePattern.MatchString(raw) {
		return ""
	}
	return "https://resources.tidal.com/images/" + strings.ReplaceAll(raw, "-", "/") + "/640x640.jpg"
}

func tidalYear(value any) *int {
	match := yearPattern.FindStringSubmatch(anyToString(value))
	if len(match) < 2 {
		return nil
	}
	parsed, err := strconv.Atoi(match[1])
	if err != nil {
		return nil
	}
	return &parsed
}

func tidalAlbumType(item map[string]any) string {
	raw := strings.ToUpper(strings.TrimSpace(firstNonEmpty(strVal(item["type"]), strVal(item["albumType"]))))
	if raw != "" {
		return raw
	}
	tracks := int(numVal(item["numberOfTracks"]))
	if tracks > 0 && tracks <= 3 {
		return "SINGLE"
	}
	if tracks > 0 && tracks <= 6 {
		return "EP"
	}
	return "ALBUM"
}

func albumItemPayload(entry map[string]any) map[string]any {
	if wrapped, ok := entry["item"].(map[string]any); ok {
		typ := strings.ToLower(strVal(entry["type"]))
		if typ != "" && typ != "track" {
			return nil
		}
		return wrapped
	}
	if strings.ToLower(strVal(entry["type"])) == "video" {
		return nil
	}
	return entry
}

var tidalNumericID = regexp.MustCompile(`^\d{1,20}$`)

func tidalAlbumSummary(item map[string]any) *TidalAlbumSummary {
	tidalID := strings.TrimSpace(strVal(item["id"]))
	title := strings.TrimSpace(strVal(item["title"]))
	if !tidalNumericID.MatchString(tidalID) || title == "" {
		return nil
	}
	artist := objMap(item["artist"])
	artistName := strings.TrimSpace(valString(artist, "name"))
	if artistName == "" {
		if artists, ok := item["artists"].([]any); ok && len(artists) > 0 {
			artistName = strings.TrimSpace(valString(objMap(artists[0]), "name"))
		}
	}
	releaseDate := strVal(item["releaseDate"])
	var trackCount *int
	if n := int(numVal(item["numberOfTracks"])); n != 0 {
		trackCount = &n
	}
	return &TidalAlbumSummary{
		TidalID: tidalID, Title: title, ReleaseDate: releaseDate, Year: tidalYear(releaseDate),
		PrimaryType: tidalAlbumType(item), TrackCount: trackCount, CoverURL: tidalCoverURL(item["cover"]), ArtistName: artistName,
	}
}

func tidalCredentials() (string, string) {
	envID := strings.TrimSpace(os.Getenv("WHYDAH_TIDAL_CLIENT_ID"))
	envSecret := strings.TrimSpace(os.Getenv("WHYDAH_TIDAL_CLIENT_SECRET"))
	if envID != "" && envSecret != "" {
		return envID, envSecret
	}
	combo := strings.TrimSpace(os.Getenv("TIDDL_AUTH"))
	if combo != "" && strings.Contains(combo, ";") {
		parts := strings.SplitN(combo, ";", 2)
		id := strings.TrimSpace(parts[0])
		secret := strings.TrimSpace(parts[1])
		if id != "" && secret != "" {
			return id, secret
		}
	}
	return defaultTidalClientID, defaultTidalKey
}

func tidalBasicAuth(id, secret string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(id+":"+secret))
}

// TidalTrackID mirrors tidalTrackId.
func TidalTrackID(id string) *string {
	match := tidalTrackIDPattern.FindStringSubmatch(id)
	if len(match) < 2 {
		return nil
	}
	value := match[1]
	return &value
}

// TidalAlbumID mirrors tidalAlbumId.
func TidalAlbumID(id string) *string {
	match := tidalAlbumIDPattern.FindStringSubmatch(id)
	if len(match) < 2 {
		return nil
	}
	value := match[1]
	return &value
}

// TidalClient mirrors TidalClient.
type TidalClient struct {
	Store     TidalStore
	Fetch     func(ctx context.Context, req *http.Request) (*http.Response, error)
	clientID  string
	clientKey string

	mu      sync.Mutex
	quality string
	login   TidalLoginState
	pending *pendingDevice
}

type pendingDevice struct {
	deviceCode string
	expiresAt  int64
	intervalMs int64
}

// NewTidalClient creates a TidalClient.
func NewTidalClient(store TidalStore) *TidalClient {
	id, secret := tidalCredentials()
	return &TidalClient{Store: store, clientID: id, clientKey: secret, quality: DefaultTidalQuality, login: TidalLoginState{Phase: "idle", Lines: []string{}}}
}

func (c *TidalClient) SetQuality(quality string) {
	value := strings.ToUpper(strings.TrimSpace(quality))
	c.mu.Lock()
	defer c.mu.Unlock()
	if tidalQualities[value] {
		c.quality = value
	} else {
		c.quality = DefaultTidalQuality
	}
}

func (c *TidalClient) GetQuality() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.quality
}

func (c *TidalClient) LoadState(ctx context.Context) (*TidalIntegrationData, error) {
	data, err := c.Store.Load(ctx)
	if err != nil {
		return nil, err
	}
	if data == nil {
		return &TidalIntegrationData{}, nil
	}
	return data, nil
}

func (c *TidalClient) fetchDo(ctx context.Context, req *http.Request) (*http.Response, error) {
	if c.Fetch != nil {
		return c.Fetch(ctx, req)
	}
	return (&http.Client{Timeout: 30 * time.Second}).Do(req)
}

// Status mirrors TidalClient.status.
func (c *TidalClient) Status(ctx context.Context) (TidalStatus, error) {
	data, err := c.LoadState(ctx)
	if err != nil {
		return TidalStatus{}, err
	}
	tokenPresent := data.Token != nil && data.Token.AccessToken != ""
	state := data.VerificationState
	if state == "" {
		state = "not_checked"
	}
	detail := "No TIDAL session is stored. Connect TIDAL to authorize this server."
	if tokenPresent {
		if state == "verified" {
			detail = "TIDAL accepted the stored session."
		} else {
			detail = "A TIDAL session is stored but has not been verified."
		}
	}
	c.mu.Lock()
	var login TidalLoginState
	if c.login.Phase == "idle" && data.Login != nil {
		login = *data.Login
	} else {
		login = c.login
	}
	quality := c.quality
	c.mu.Unlock()
	return TidalStatus{
		Available: true, LoggedIn: tokenPresent && state == "verified", TokenPresent: tokenPresent,
		Quality: quality, VerificationState: state, VerifiedAt: data.VerifiedAt, Detail: detail, Login: &login,
	}, nil
}

func (c *TidalClient) saveData(ctx context.Context, mutate func(*TidalIntegrationData)) (*TidalIntegrationData, error) {
	existing, err := c.LoadState(ctx)
	if err != nil {
		return nil, err
	}
	copyData := *existing
	mutate(&copyData)
	if err := c.Store.Save(ctx, &copyData); err != nil {
		return nil, err
	}
	return &copyData, nil
}

func (c *TidalClient) refreshIfNeeded(ctx context.Context, data *TidalIntegrationData) (*TidalToken, error) {
	token := data.Token
	if token == nil || token.AccessToken == "" {
		return nil, tidalErr("tidal_session", "No valid TIDAL session. Connect TIDAL in Settings.")
	}
	if token.ExpiresAt > nowMs()+60_000 {
		return token, nil
	}
	if token.RefreshToken == "" {
		return token, nil
	}
	form := url.Values{}
	form.Set("client_id", c.clientID)
	form.Set("refresh_token", token.RefreshToken)
	form.Set("grant_type", "refresh_token")
	form.Set("scope", tidalScope)
	reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, tidalAuthBase+"/token", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, tidalErr("tidal_unavailable", "TIDAL could not be reached: "+err.Error())
	}
	req.Header.Set("content-type", "application/x-www-form-urlencoded")
	req.Header.Set("authorization", tidalBasicAuth(c.clientID, c.clientKey))
	response, err := c.fetchDo(reqCtx, req)
	if err != nil {
		return nil, tidalErr("tidal_unavailable", "TIDAL could not be reached: "+err.Error())
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, tidalErr("tidal_session", "TIDAL did not accept the stored session. Reconnect TIDAL.")
	}
	var payload struct {
		AccessToken  string  `json:"access_token"`
		RefreshToken string  `json:"refresh_token"`
		ExpiresIn    float64 `json:"expires_in"`
		UserID       string  `json:"user_id"`
	}
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil || payload.AccessToken == "" {
		return nil, tidalErr("tidal_session", "TIDAL returned no access token while refreshing.")
	}
	refreshToken := payload.RefreshToken
	if refreshToken == "" {
		refreshToken = token.RefreshToken
	}
	expiresIn := int64(payload.ExpiresIn)
	if expiresIn == 0 {
		expiresIn = 3600
	}
	userID := payload.UserID
	if userID == "" {
		userID = token.UserID
	}
	refreshed := &TidalToken{AccessToken: payload.AccessToken, RefreshToken: refreshToken, ExpiresAt: nowMs() + expiresIn*1000, UserID: userID}
	if _, err := c.saveData(ctx, func(d *TidalIntegrationData) { d.Token = refreshed }); err != nil {
		return nil, err
	}
	return refreshed, nil
}

func (c *TidalClient) apiGet(ctx context.Context, path string, params map[string]string) (map[string]any, error) {
	query := url.Values{}
	query.Set("countryCode", "US")
	for key, value := range params {
		if value != "" {
			query.Set(key, value)
		}
	}
	data, err := c.LoadState(ctx)
	if err != nil {
		return nil, err
	}
	token, err := c.refreshIfNeeded(ctx, data)
	if err != nil {
		return nil, err
	}
	doFetch := func(bearer string) (*http.Response, error) {
		reqCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, tidalAPIBase+path+"?"+query.Encode(), nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("authorization", "Bearer "+bearer)
		req.Header.Set("accept", "application/json")
		response, err := c.fetchDo(reqCtx, req)
		if err != nil {
			return nil, tidalErr("tidal_unavailable", "TIDAL could not be reached: "+err.Error())
		}
		return response, nil
	}
	response, err := doFetch(token.AccessToken)
	if err != nil {
		return nil, err
	}
	if response.StatusCode == http.StatusUnauthorized && token.RefreshToken != "" {
		response.Body.Close()
		stale, _ := c.LoadState(ctx)
		if stale.Token != nil {
			_, _ = c.saveData(ctx, func(d *TidalIntegrationData) {
				copied := *stale.Token
				copied.ExpiresAt = 0
				d.Token = &copied
			})
			reloaded, _ := c.LoadState(ctx)
			token, err = c.refreshIfNeeded(ctx, reloaded)
			if err != nil {
				return nil, err
			}
			response, err = doFetch(token.AccessToken)
			if err != nil {
				return nil, err
			}
		}
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusUnauthorized:
		return nil, tidalErr("tidal_session", "TIDAL did not accept the stored session. Reconnect TIDAL.")
	case http.StatusNotFound:
		return nil, tidalErr("tidal_not_found", "TIDAL does not have this item.")
	case http.StatusForbidden:
		return nil, tidalErr("tidal_forbidden", "TIDAL refused this request for the connected account.")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, tidalErr("tidal_error", fmt.Sprintf("TIDAL returned HTTP %d.", response.StatusCode))
	}
	var parsed map[string]any
	if err := json.NewDecoder(response.Body).Decode(&parsed); err != nil {
		return nil, tidalErr("tidal_error", "TIDAL returned an unreadable response.")
	}
	return parsed, nil
}

// Verify mirrors TidalClient.verify.
func (c *TidalClient) Verify(ctx context.Context) (TidalStatus, error) {
	data, err := c.LoadState(ctx)
	if err != nil {
		return TidalStatus{}, err
	}
	if data.Token == nil || data.Token.AccessToken == "" {
		return c.Status(ctx)
	}
	if _, err := c.apiGet(ctx, "/search", map[string]string{"query": "tidal", "types": "TRACKS", "limit": "1"}); err != nil {
		_, _ = c.saveData(ctx, func(d *TidalIntegrationData) { d.VerificationState = "failed" })
		status, _ := c.Status(ctx)
		status.LoggedIn = false
		status.VerificationState = "failed"
		status.Detail = "TIDAL did not accept the stored session: " + err.Error()
		return status, nil
	}
	now := nowMs()
	_, _ = c.saveData(ctx, func(d *TidalIntegrationData) {
		d.VerificationState = "verified"
		d.VerifiedAt = &now
	})
	status, err := c.Status(ctx)
	if err != nil {
		return status, err
	}
	status.LoggedIn = true
	status.VerificationState = "verified"
	return status, nil
}

// BeginLoginResult mirrors beginLogin return shape.
type TidalBeginLoginResult struct {
	Started bool            `json:"started"`
	Reason  string          `json:"reason,omitempty"`
	Error   string          `json:"error,omitempty"`
	State   TidalLoginState `json:"state"`
}

// BeginLogin mirrors TidalClient.beginLogin.
func (c *TidalClient) BeginLogin(ctx context.Context) TidalBeginLoginResult {
	c.mu.Lock()
	if c.login.Phase == "waiting" && c.pending != nil && c.pending.expiresAt > nowMs() {
		state := c.login
		c.mu.Unlock()
		return TidalBeginLoginResult{Started: false, Reason: "already_running", State: state}
	}
	currentLogin := c.login
	c.mu.Unlock()
	form := url.Values{}
	form.Set("client_id", c.clientID)
	form.Set("scope", tidalScope)
	reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, tidalAuthBase+"/device_authorization", strings.NewReader(form.Encode()))
	if err != nil {
		return TidalBeginLoginResult{Started: false, Reason: "request_failed", Error: "TIDAL could not be reached: " + err.Error(), State: currentLogin}
	}
	req.Header.Set("content-type", "application/x-www-form-urlencoded")
	req.Header.Set("accept", "application/json")
	response, err := c.fetchDo(reqCtx, req)
	if err != nil {
		return TidalBeginLoginResult{Started: false, Reason: "request_failed", Error: "TIDAL could not be reached: " + err.Error(), State: currentLogin}
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return TidalBeginLoginResult{Started: false, Reason: "request_failed", Error: fmt.Sprintf("TIDAL device login failed (HTTP %d).", response.StatusCode), State: currentLogin}
	}
	var payload struct {
		DeviceCode              string  `json:"deviceCode"`
		UserCode                string  `json:"userCode"`
		VerificationURI         string  `json:"verificationUri"`
		VerificationURIComplete string  `json:"verificationUriComplete"`
		ExpiresIn               float64 `json:"expiresIn"`
		Interval                float64 `json:"interval"`
	}
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil || payload.DeviceCode == "" {
		return TidalBeginLoginResult{Started: false, Reason: "request_failed", Error: "TIDAL returned no device code.", State: currentLogin}
	}
	interval := int64(payload.Interval)
	if interval < 1 {
		interval = 5
	}
	expiresIn := int64(payload.ExpiresIn)
	if expiresIn == 0 {
		expiresIn = 300
	}
	now := nowMs()
	pending := &pendingDevice{deviceCode: payload.DeviceCode, expiresAt: now + expiresIn*1000, intervalMs: interval * 1000}
	verification := payload.VerificationURIComplete
	if verification == "" {
		verification = payload.VerificationURI
	}
	if verification == "" {
		verification = "https://link.tidal.com"
	}
	login := TidalLoginState{
		Phase: "waiting", Lines: []string{"Open: " + verification, "Code: " + payload.UserCode},
		VerificationURI: payload.VerificationURI, VerificationURIComplete: payload.VerificationURIComplete,
		UserCode: payload.UserCode, StartedAt: &now,
	}
	c.mu.Lock()
	c.pending = pending
	c.login = login
	c.mu.Unlock()
	savedLogin := login
	_, _ = c.saveData(ctx, func(d *TidalIntegrationData) { d.Login = &savedLogin })
	go c.pollDeviceLogin(context.Background(), pending, login)
	return TidalBeginLoginResult{Started: true, State: login}
}

func (c *TidalClient) finishLogin(ctx context.Context, result string, errorMsg string, line string) {
	c.mu.Lock()
	lines := append([]string{}, c.login.Lines...)
	if line != "" {
		lines = append(lines, line)
	}
	updated := c.login
	updated.Phase = "done"
	updated.Result = &result
	if errorMsg != "" {
		updated.Error = &errorMsg
	} else {
		updated.Error = nil
	}
	updated.Lines = lines
	c.login = updated
	c.mu.Unlock()
	saved := updated
	_, _ = c.saveData(ctx, func(d *TidalIntegrationData) { d.Login = &saved })
}

func (c *TidalClient) pollDeviceLogin(ctx context.Context, pending *pendingDevice, login TidalLoginState) {
	if pending == nil {
		return
	}
	if nowMs() >= pending.expiresAt {
		c.mu.Lock()
		same := c.pending == pending
		c.mu.Unlock()
		if same {
			c.finishLogin(ctx, "failed", "TIDAL device authorization expired. Try again.", "")
		}
		return
	}
	form := url.Values{}
	form.Set("client_id", c.clientID)
	form.Set("device_code", pending.deviceCode)
	form.Set("grant_type", "urn:ietf:params:oauth:grant-type:device_code")
	form.Set("scope", tidalScope)
	stop := func() bool {
		reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, tidalAuthBase+"/token", strings.NewReader(form.Encode()))
		if err != nil {
			return false
		}
		req.Header.Set("content-type", "application/x-www-form-urlencoded")
		req.Header.Set("authorization", tidalBasicAuth(c.clientID, c.clientKey))
		response, err := c.fetchDo(reqCtx, req)
		if err != nil {
			return false
		}
		defer response.Body.Close()
		if response.StatusCode >= 200 && response.StatusCode < 300 {
			var payload struct {
				AccessToken  string  `json:"access_token"`
				RefreshToken string  `json:"refresh_token"`
				ExpiresIn    float64 `json:"expires_in"`
				UserID       string  `json:"user_id"`
			}
			if json.NewDecoder(response.Body).Decode(&payload) == nil && payload.AccessToken != "" {
				expiresIn := int64(payload.ExpiresIn)
				if expiresIn == 0 {
					expiresIn = 3600
				}
				token := &TidalToken{AccessToken: payload.AccessToken, RefreshToken: payload.RefreshToken, ExpiresAt: nowMs() + expiresIn*1000, UserID: payload.UserID}
				c.mu.Lock()
				c.pending = nil
				c.mu.Unlock()
				_, _ = c.saveData(ctx, func(d *TidalIntegrationData) {
					d.Token = token
					d.VerificationState = "not_checked"
					zero := int64(0)
					d.VerifiedAt = &zero
				})
				c.finishLogin(ctx, "success", "", "TIDAL connected.")
				_, _ = c.Verify(ctx)
				return true
			}
			return false
		}
		if response.StatusCode == http.StatusBadRequest {
			var payload struct {
				Error string `json:"error"`
			}
			_ = json.NewDecoder(response.Body).Decode(&payload)
			if payload.Error != "" && payload.Error != "authorization_pending" && payload.Error != "slow_down" {
				message := "TIDAL device authorization did not complete. Try again."
				if payload.Error == "access_denied" {
					message = "TIDAL authorization was denied."
				}
				c.finishLogin(ctx, "failed", message, "")
				return true
			}
		}
		return false
	}()
	if stop {
		return
	}
	time.Sleep(time.Duration(pending.intervalMs) * time.Millisecond)
	c.mu.Lock()
	same := c.pending == pending
	c.mu.Unlock()
	if same {
		c.pollDeviceLogin(ctx, pending, login)
	}
}

// LoginStatus mirrors TidalClient.loginStatus.
func (c *TidalClient) LoginStatus() TidalLoginState {
	c.mu.Lock()
	expired := c.login.Phase == "waiting" && c.pending != nil && c.pending.expiresAt <= nowMs()
	c.mu.Unlock()
	if expired {
		c.finishLogin(context.Background(), "failed", "TIDAL device authorization expired. Try again.", "")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.login
}

// Disconnect mirrors TidalClient.disconnect.
func (c *TidalClient) Disconnect(ctx context.Context) error {
	c.mu.Lock()
	c.pending = nil
	c.login = TidalLoginState{Phase: "idle", Lines: []string{}}
	c.mu.Unlock()
	return c.Store.Save(ctx, nil)
}

// SearchTrackDetails mirrors searchTrackDetails.
func (c *TidalClient) SearchTrackDetails(ctx context.Context, query string, limit int) ([]TidalTrackSearchItem, error) {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" || len([]rune(trimmed)) > 300 {
		return nil, tidalErr("tidal_search", "TIDAL search needs a query between 1 and 300 characters.")
	}
	capped := limit
	if capped < 1 {
		capped = 1
	}
	if capped > 25 {
		capped = 25
	}
	data, err := c.apiGet(ctx, "/search", map[string]string{"query": trimmed, "types": "TRACKS", "limit": strconv.Itoa(capped)})
	if err != nil {
		return nil, err
	}
	items := []map[string]any{}
	if tracks, ok := data["tracks"].(map[string]any); ok {
		items = objList(tracks["items"])
	}
	if len(items) == 0 {
		items = objList(data["items"])
	}
	tracks := []TidalTrackSearchItem{}
	for _, item := range items {
		id := strings.TrimSpace(strVal(item["id"]))
		title := strings.TrimSpace(firstNonEmpty(strVal(item["title"]), strVal(item["name"])))
		if !tidalNumericID.MatchString(id) || title == "" {
			continue
		}
		names := []string{}
		if artists, ok := item["artists"].([]any); ok {
			for _, artist := range artists {
				name := strings.TrimSpace(valString(objMap(artist), "name"))
				if name != "" {
					names = append(names, name)
				}
			}
		}
		fallback := strings.TrimSpace(valString(objMap(item["artist"]), "name"))
		primaryArtist := fallback
		if len(names) > 0 {
			primaryArtist = names[0]
		}
		artist := fallback
		if len(names) > 0 {
			artist = strings.Join(names, ", ")
		}
		album := objMap(item["album"])
		albumArtist := primaryArtist
		if albumArtist == "" {
			albumArtist = artist
		}
		tracks = append(tracks, TidalTrackSearchItem{
			TidalID: id, Title: title, Artist: artist, PrimaryArtist: primaryArtist,
			Album: strings.TrimSpace(valString(album, "title")), AlbumArtist: albumArtist,
			DurationMs: int64(math.Round(numVal(item["duration"]) * 1000)),
			CoverURL:   tidalCoverURL(firstAny(album["cover"], item["cover"])),
		})
		if len(tracks) >= capped {
			break
		}
	}
	return tracks, nil
}

func firstAny(values ...any) any {
	for _, value := range values {
		if value != nil && anyToString(value) != "" {
			return value
		}
	}
	return nil
}

// SearchTracks mirrors TidalClient.searchTracks.
func (c *TidalClient) SearchTracks(ctx context.Context, query string, limit int) ([]AudioCandidate, error) {
	tracks, err := c.SearchTrackDetails(ctx, query, limit)
	if err != nil {
		return nil, err
	}
	out := make([]AudioCandidate, 0, len(tracks))
	for _, track := range tracks {
		out = append(out, AudioCandidate{
			ID: "https://tidal.com/browse/track/" + track.TidalID, Title: track.Title,
			Channel: track.Artist, DurationSeconds: int(track.DurationMs / 1000),
		})
	}
	return out, nil
}

// SearchArtists mirrors TidalClient.searchArtists.
func (c *TidalClient) SearchArtists(ctx context.Context, query string, limit int) ([]TidalArtistSummary, error) {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" || len([]rune(trimmed)) > 300 || regexp.MustCompile(`[\x00-\x1f\x7f]`).MatchString(trimmed) {
		return nil, tidalErr("tidal_search", "TIDAL artist search needs a query between 1 and 300 characters.")
	}
	capped := limit
	if capped < 1 {
		capped = 1
	}
	if capped > 25 {
		capped = 25
	}
	data, err := c.apiGet(ctx, "/search", map[string]string{"query": trimmed, "types": "ARTISTS", "limit": strconv.Itoa(capped)})
	if err != nil {
		return nil, err
	}
	items := []map[string]any{}
	if artists, ok := data["artists"].(map[string]any); ok {
		items = objList(artists["items"])
	}
	if len(items) == 0 {
		items = objList(data["items"])
	}
	artists := []TidalArtistSummary{}
	for _, item := range items {
		id := strings.TrimSpace(strVal(item["id"]))
		name := strings.TrimSpace(firstNonEmpty(strVal(item["name"]), strVal(item["title"])))
		if tidalNumericID.MatchString(id) && name != "" {
			artists = append(artists, TidalArtistSummary{ID: id, Name: name})
		}
		if len(artists) >= capped {
			break
		}
	}
	return artists, nil
}

// GetArtistAlbums mirrors getArtistAlbums.
func (c *TidalClient) GetArtistAlbums(ctx context.Context, artistID string) ([]TidalAlbumSummary, error) {
	if !tidalNumericID.MatchString(artistID) {
		return nil, tidalErr("tidal_link", "Invalid TIDAL artist id.")
	}
	albums := []TidalAlbumSummary{}
	seen := map[string]bool{}
	for offset := 0; offset < 2000; offset += 100 {
		data, err := c.apiGet(ctx, "/artists/"+artistID+"/albums", map[string]string{"limit": "100", "offset": strconv.Itoa(offset)})
		if err != nil {
			return nil, err
		}
		items := objList(data["items"])
		for _, item := range items {
			summary := tidalAlbumSummary(item)
			if summary == nil || seen[summary.TidalID] {
				continue
			}
			seen[summary.TidalID] = true
			albums = append(albums, *summary)
		}
		if len(items) < 100 || len(albums) >= 2000 {
			break
		}
	}
	return albums, nil
}

// GetAlbum mirrors getAlbum.
func (c *TidalClient) GetAlbum(ctx context.Context, albumID string) (TidalAlbumDetail, error) {
	if !tidalNumericID.MatchString(albumID) {
		return TidalAlbumDetail{}, tidalErr("tidal_link", "Invalid TIDAL album id.")
	}
	raw, err := c.apiGet(ctx, "/albums/"+albumID, nil)
	if err != nil {
		return TidalAlbumDetail{}, err
	}
	if strVal(raw["id"]) == "" {
		raw["id"] = albumID
	}
	summary := tidalAlbumSummary(raw)
	if summary == nil {
		return TidalAlbumDetail{}, tidalErr("tidal_not_found", "TIDAL returned an unreadable album.")
	}
	tracks := []TidalTrackSummary{}
	seen := map[string]bool{}
	for offset := 0; offset < 2000; offset += 100 {
		data, err := c.apiGet(ctx, "/albums/"+albumID+"/items", map[string]string{"limit": "100", "offset": strconv.Itoa(offset)})
		if err != nil {
			return TidalAlbumDetail{}, err
		}
		items := objList(data["items"])
		for _, entry := range items {
			item := albumItemPayload(entry)
			if item == nil {
				continue
			}
			tidalID := strings.TrimSpace(strVal(item["id"]))
			title := strings.TrimSpace(strVal(item["title"]))
			if !tidalNumericID.MatchString(tidalID) || title == "" || seen[tidalID] {
				continue
			}
			seen[tidalID] = true
			disc := int(numVal(firstAny(item["volumeNumber"], item["discNumber"], 1)))
			if disc < 1 {
				disc = 1
			}
			number := int(numVal(firstAny(item["trackNumber"], item["number"])))
			if number == 0 {
				number = len(tracks) + 1
			}
			if number < 1 {
				number = 1
			}
			tracks = append(tracks, TidalTrackSummary{
				TidalID: tidalID, Title: title, Disc: disc, Number: number,
				DurationMs: int64(math.Round(numVal(item["duration"]) * 1000)),
			})
		}
		if len(items) < 100 || len(tracks) >= 2000 {
			break
		}
	}
	sort.SliceStable(tracks, func(i, j int) bool {
		if tracks[i].Disc != tracks[j].Disc {
			return tracks[i].Disc < tracks[j].Disc
		}
		return tracks[i].Number < tracks[j].Number
	})
	used := map[string]bool{}
	for i := range tracks {
		for used[fmt.Sprintf("%d:%d", tracks[i].Disc, tracks[i].Number)] {
			tracks[i].Number++
		}
		used[fmt.Sprintf("%d:%d", tracks[i].Disc, tracks[i].Number)] = true
	}
	if summary.TrackCount == nil && len(tracks) > 0 {
		count := len(tracks)
		summary.TrackCount = &count
	}
	return TidalAlbumDetail{Album: *summary, Tracks: tracks}, nil
}

// InspectRaw mirrors inspectRaw.
func (c *TidalClient) InspectRaw(ctx context.Context, rawURL string) (AudioInspection, error) {
	trackID := TidalTrackID(rawURL)
	albumID := TidalAlbumID(rawURL)
	if trackID == nil && albumID == nil {
		return AudioInspection{}, tidalErr("tidal_link", "Only TIDAL track and album links are supported.")
	}
	if trackID != nil {
		data, err := c.apiGet(ctx, "/tracks/"+*trackID, nil)
		if err != nil {
			return AudioInspection{}, err
		}
		artist := objMap(data["artist"])
		return AudioInspection{Kind: "track", Title: strVal(data["title"]), Channel: strVal(artist["name"]), Entries: []AudioCandidate{}}, nil
	}
	album, err := c.apiGet(ctx, "/albums/"+*albumID, nil)
	if err != nil {
		return AudioInspection{}, err
	}
	entries := []AudioCandidate{}
	for offset := 0; offset < 100; offset += 100 {
		data, err := c.apiGet(ctx, "/albums/"+*albumID+"/items", map[string]string{"limit": "100", "offset": strconv.Itoa(offset)})
		if err != nil {
			return AudioInspection{}, err
		}
		items := objList(data["items"])
		for _, entry := range items {
			item := albumItemPayload(entry)
			if item == nil || item["id"] == nil {
				continue
			}
			names := []string{}
			if artists, ok := item["artists"].([]any); ok {
				for _, artist := range artists {
					name := valString(objMap(artist), "name")
					if name != "" {
						names = append(names, name)
					}
				}
			}
			entries = append(entries, AudioCandidate{
				ID: "https://tidal.com/browse/track/" + anyToString(item["id"]), Title: strVal(item["title"]),
				Channel: strings.Join(names, ", "), DurationSeconds: int(numVal(item["duration"])),
			})
			if len(entries) >= 100 {
				break
			}
		}
		if len(items) < 100 || len(entries) >= 100 {
			break
		}
	}
	return AudioInspection{Kind: "album", Title: strVal(album["title"]), Channel: "", Entries: entries}, nil
}

func extensionFor(codecs, mimeType string) string {
	parts := strings.Split(strings.ToLower(codecs), ".")
	codec := parts[0]
	switch {
	case codec == "flac":
		return ".flac"
	case strings.HasPrefix(codec, "mp4") || strings.Contains(codec, "aac") || codec == "alac":
		return ".m4a"
	case strings.HasPrefix(codec, "opus"):
		return ".opus"
	case strings.HasPrefix(codec, "mp3"):
		return ".mp3"
	}
	mime := strings.ToLower(mimeType)
	if strings.Contains(mime, "flac") {
		return ".flac"
	}
	if strings.Contains(mime, "mp4") || strings.Contains(mime, "m4a") || strings.Contains(mime, "aac") {
		return ".m4a"
	}
	return ".flac"
}

func (c *TidalClient) fetchStreamURLs(ctx context.Context, trackID string) ([]string, string, error) {
	info, err := c.apiGet(ctx, "/tracks/"+trackID+"/playbackinfopostpaywall", map[string]string{
		"audioquality": c.GetQuality(), "playbackmode": "STREAM", "assetpresentation": "FULL",
	})
	if err != nil {
		return nil, "", err
	}
	manifest := strVal(info["manifest"])
	if manifest == "" {
		return nil, "", tidalErr("tidal_stream", "TIDAL returned no playback manifest for this track.")
	}
	mime := strings.ToLower(strVal(info["manifestMimeType"]))
	decodedBytes, err := base64.StdEncoding.DecodeString(manifest)
	if err != nil {
		return nil, "", tidalErr("tidal_stream", "TIDAL returned an unreadable stream manifest.")
	}
	decoded := string(decodedBytes)
	if strings.Contains(mime, "bts") || strings.Contains(mime, "json") {
		var parsed struct {
			URLs           []string `json:"urls"`
			Codecs         string   `json:"codecs"`
			MimeType       string   `json:"mimeType"`
			EncryptionType string   `json:"encryptionType"`
		}
		if err := json.Unmarshal(decodedBytes, &parsed); err != nil {
			return nil, "", tidalErr("tidal_stream", "TIDAL returned an unreadable stream manifest.")
		}
		encryption := strings.ToUpper(parsed.EncryptionType)
		if encryption == "" {
			encryption = "NONE"
		}
		if encryption != "NONE" {
			return nil, "", tidalErr("tidal_encrypted", "TIDAL returned an encrypted stream ("+encryption+"). The native client cannot decrypt it; configure WHYDAH_TIDAL_PROVIDER to use an external provider.")
		}
		if len(parsed.URLs) == 0 {
			return nil, "", tidalErr("tidal_stream", "TIDAL stream manifest contained no media URLs.")
		}
		return parsed.URLs, extensionFor(parsed.Codecs, parsed.MimeType), nil
	}
	if strings.Contains(mime, "dash") || strings.HasPrefix(strings.TrimSpace(decoded), "<?xml") || strings.Contains(decoded, "<MPD") {
		urls, codecs, mimeType := parseDashManifest(decoded)
		if len(urls) == 0 {
			return nil, "", tidalErr("tidal_stream", "TIDAL DASH manifest contained no segments.")
		}
		return urls, extensionFor(codecs, mimeType), nil
	}
	return nil, "", tidalErr("tidal_stream", "Unsupported TIDAL manifest type: "+firstNonEmpty(strVal(info["manifestMimeType"]), "unknown")+".")
}

var (
	dashRepTag    = regexp.MustCompile(`<Representation\b[^>]*>`)
	dashSegTag    = regexp.MustCompile(`<SegmentTemplate\b[^>]*>`)
	dashTimeline  = regexp.MustCompile(`(?s)<SegmentTimeline>([\s\S]*?)</SegmentTimeline>`)
	dashSegment   = regexp.MustCompile(`<S\b[^>]*>`)
	dashTotalDur  = regexp.MustCompile(`mediaPresentationDuration="PT([\d.]+)S"`)
	dashAttrCache = regexp.MustCompile(`([A-Za-z]+)="([^"]*)"`)
)

func dashAttr(tag, name string) string {
	pattern := regexp.MustCompile(name + `="([^"]*)"`)
	match := pattern.FindStringSubmatch(tag)
	if len(match) > 1 {
		return match[1]
	}
	return ""
}

func parseDashManifest(xml string) ([]string, string, string) {
	repTag := ""
	if match := dashRepTag.FindString(xml); match != "" {
		repTag = match
	}
	codecs := dashAttr(repTag, "codecs")
	mimeType := dashAttr(repTag, "mimeType")
	segTag := ""
	if match := dashSegTag.FindString(xml); match != "" {
		segTag = match
	}
	media := dashAttr(segTag, "media")
	inline := dashAttr(repTag, "media")
	urls := []string{}
	if media == "" && inline == "" {
		return urls, codecs, mimeType
	}
	template := media
	if template == "" {
		template = inline
	}
	initTemplate := dashAttr(segTag, "initialization")
	if initTemplate == "" {
		initTemplate = dashAttr(repTag, "initialization")
	}
	startNumber := int(numVal(firstNonEmpty(dashAttr(segTag, "startNumber"), "1")))
	if startNumber == 0 {
		startNumber = 1
	}
	timescale := numVal(firstNonEmpty(dashAttr(segTag, "timescale"), "1000"))
	if timescale == 0 {
		timescale = 1000
	}
	duration := numVal(dashAttr(segTag, "duration"))
	if initTemplate != "" {
		urls = append(urls, strings.ReplaceAll(initTemplate, "$RepresentationID$", "0"))
	}
	timeline := ""
	if match := dashTimeline.FindStringSubmatch(xml); len(match) > 1 {
		timeline = match[1]
	}
	segments := dashSegment.FindAllString(timeline, -1)
	if len(segments) > 0 {
		number := startNumber
		timeValue := 0.0
		dRe := regexp.MustCompile(`d="(\d+)"`)
		rRe := regexp.MustCompile(`r="(-?\d+)"`)
		for _, segment := range segments {
			if tMatch := dashAttr(segment, "t"); tMatch != "" {
				timeValue = numVal(tMatch)
			}
			d := duration
			if match := dRe.FindStringSubmatch(segment); len(match) > 1 {
				d = numVal(match[1])
			}
			r := 0
			if match := rRe.FindStringSubmatch(segment); len(match) > 1 {
				r = int(numVal(match[1]))
			}
			count := r + 1
			if count < 1 {
				count = 1
			}
			for i := 0; i < count; i++ {
				url := strings.ReplaceAll(template, "$Number$", strconv.Itoa(number))
				url = strings.ReplaceAll(url, "$Time$", formatNumber(timeValue))
				urls = append(urls, url)
				number++
				timeValue += d
			}
		}
		return urls, codecs, mimeType
	}
	totalDuration := 0.0
	if match := dashTotalDur.FindStringSubmatch(xml); len(match) > 1 {
		totalDuration = numVal(match[1])
	}
	if duration > 0 && totalDuration > 0 {
		count := int(math.Ceil(totalDuration * timescale / duration))
		if count < 1 {
			count = 1
		}
		for i := 0; i < count; i++ {
			urls = append(urls, strings.ReplaceAll(template, "$Number$", strconv.Itoa(startNumber+i)))
		}
	}
	return urls, codecs, mimeType
}

// DownloadTrack mirrors downloadTrack.
func (c *TidalClient) DownloadTrack(ctx context.Context, trackURL, directory string) (AudioFile, error) {
	trackID := TidalTrackID(trackURL)
	if trackID == nil {
		return AudioFile{}, tidalErr("tidal_link", "Only single TIDAL track links can be downloaded here.")
	}
	urls, extension, err := c.fetchStreamURLs(ctx, *trackID)
	if err != nil {
		return AudioFile{}, err
	}
	var buffer bytes.Buffer
	for _, rawURL := range urls {
		reqCtx, cancel := context.WithTimeout(ctx, 120*time.Second)
		req, reqErr := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
		if reqErr != nil {
			cancel()
			return AudioFile{}, tidalErr("tidal_stream", "TIDAL media download failed: "+reqErr.Error())
		}
		response, fetchErr := c.fetchDo(reqCtx, req)
		if fetchErr != nil {
			cancel()
			return AudioFile{}, tidalErr("tidal_stream", "TIDAL media download failed: "+fetchErr.Error())
		}
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			response.Body.Close()
			cancel()
			return AudioFile{}, tidalErr("tidal_stream", fmt.Sprintf("TIDAL media segment returned HTTP %d.", response.StatusCode))
		}
		_, copyErr := io.Copy(&buffer, response.Body)
		response.Body.Close()
		cancel()
		if copyErr != nil {
			return AudioFile{}, tidalErr("tidal_stream", "TIDAL media download failed: "+copyErr.Error())
		}
	}
	full := filepath.Join(directory, *trackID+extension)
	if err := os.WriteFile(full, buffer.Bytes(), 0o644); err != nil {
		return AudioFile{}, err
	}
	return AudioFile{Path: full, Format: strings.TrimPrefix(extension, ".")}, nil
}

// TidalAudioSource mirrors TidalAudioSource.
type TidalAudioSource struct {
	Client *TidalClient
}

func (t *TidalAudioSource) Name() string { return "TIDAL" }
func (t *TidalAudioSource) Owns(id string) bool {
	return tidalTrackURLPattern.MatchString(id) || tidalAlbumURLPattern.MatchString(id)
}
func (t *TidalAudioSource) Available(ctx context.Context) (bool, error) {
	status, err := t.Client.Status(ctx)
	if err != nil {
		return false, err
	}
	return status.TokenPresent, nil
}
func (t *TidalAudioSource) Search(ctx context.Context, query string, limit int) ([]AudioCandidate, error) {
	return t.Client.SearchTracks(ctx, query, limit)
}
func (t *TidalAudioSource) Download(ctx context.Context, id, directory, format string) (AudioFile, error) {
	if !tidalTrackURLPattern.MatchString(id) {
		return AudioFile{}, tidalErr("tidal_link", "Only single TIDAL track links can be downloaded here.")
	}
	return t.Client.DownloadTrack(ctx, id, directory)
}
func (t *TidalAudioSource) Inspect(ctx context.Context, rawURL string) (AudioInspection, error) {
	return t.Client.InspectRaw(ctx, rawURL)
}

var _ = errors.Is
var _ = dashAttrCache
