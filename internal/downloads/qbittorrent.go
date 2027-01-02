package downloads

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
)

var qbtStateMap = map[string]State{
	"error": "failed", "missingFiles": "missing", "uploading": "seeding", "pausedUP": "paused",
	"queuedUP": "queued", "stalledUP": "seeding", "checkingUP": "seeding", "forcedUP": "seeding",
	"allocating": "downloading", "downloading": "downloading", "metaDL": "downloading",
	"forcedMetaDL": "downloading", "pausedDL": "paused", "queuedDL": "queued", "stalledDL": "stalled",
	"checkingDL": "downloading", "forcedDL": "downloading", "checkingResumeData": "downloading",
	"moving": "moving", "unknown": "queued",
}

// QbittorrentOptions configures a qBittorrent adapter.
type QbittorrentOptions struct {
	ID       string
	Label    string
	URL      string
	Username string
	Password string
}

// QbittorrentAdapter is the qBittorrent WebUI v2 adapter.
type QbittorrentAdapter struct {
	id       string
	label    string
	url      string
	username string
	password string

	mu              sync.Mutex
	cookie          string
	knownMu         sync.Mutex
	knownCategories map[string]bool
	addMu           sync.Mutex
}

// NewQbittorrentAdapter creates a qBittorrent adapter.
func NewQbittorrentAdapter(opts QbittorrentOptions) *QbittorrentAdapter {
	id := opts.ID
	if id == "" {
		id = "qbittorrent"
	}
	label := opts.Label
	if label == "" {
		label = "qBittorrent"
	}
	return &QbittorrentAdapter{
		id: id, label: label, url: strings.TrimRight(opts.URL, "/"),
		username: opts.Username, password: opts.Password,
	}
}

func (p *QbittorrentAdapter) ID() string      { return p.id }
func (p *QbittorrentAdapter) Version() string { return "1.0.0" }
func (p *QbittorrentAdapter) Label() string   { return p.label }
func (p *QbittorrentAdapter) Kind() string    { return "torrent" }

func (p *QbittorrentAdapter) base(path string) string {
	return p.url + "/api/v2" + path
}

type qbtCallOptions struct {
	method      string
	query       map[string]string
	form        map[string]string
	body        []byte
	contentType string
	expect      string
	timeout     time.Duration
}

func (p *QbittorrentAdapter) login(ctx context.Context) error {
	form := url.Values{}
	form.Set("username", p.username)
	form.Set("password", p.password)
	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, p.base("/auth/login"), strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("content-type", "application/x-www-form-urlencoded")
	res, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, res.Body)
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return apierr.New("qbt_login_failed", fmt.Sprintf("qBittorrent login failed (%d)", res.StatusCode), http.StatusBadGateway, nil)
	}
	setCookie := ""
	if values := res.Header.Values("Set-Cookie"); len(values) > 0 {
		setCookie = values[0]
	}
	if setCookie == "" {
		return apierr.New("qbt_login_failed", "qBittorrent did not return a session cookie", http.StatusBadGateway, nil)
	}
	p.mu.Lock()
	p.cookie = strings.Split(setCookie, ";")[0]
	p.mu.Unlock()
	return nil
}

func (p *QbittorrentAdapter) getCookie() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cookie
}

func (p *QbittorrentAdapter) doRequest(ctx context.Context, method, target string, headers map[string]string, body []byte, timeout time.Duration) ([]byte, int, http.Header, error) {
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(reqCtx, method, target, reader)
	if err != nil {
		return nil, 0, nil, err
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	res, err := (&http.Client{Timeout: timeout}).Do(req)
	if err != nil {
		return nil, 0, nil, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, res.StatusCode, res.Header, err
	}
	return data, res.StatusCode, res.Header, nil
}

func (p *QbittorrentAdapter) call(ctx context.Context, path string, opts qbtCallOptions) ([]byte, error) {
	attempt := func() ([]byte, int, error) {
		headers := map[string]string{}
		if p.username != "" {
			headers["cookie"] = p.getCookie()
		}
		body := opts.body
		if opts.form != nil {
			values := url.Values{}
			for key, value := range opts.form {
				values.Set(key, value)
			}
			body = []byte(values.Encode())
			headers["content-type"] = "application/x-www-form-urlencoded"
		} else if opts.contentType != "" {
			headers["content-type"] = opts.contentType
		}
		target := p.base(path)
		if len(opts.query) > 0 {
			query := url.Values{}
			for key, value := range opts.query {
				query.Set(key, value)
			}
			target += "?" + query.Encode()
		}
		method := opts.method
		if method == "" {
			method = http.MethodGet
		}
		data, status, _, err := p.doRequest(ctx, method, target, headers, body, opts.timeout)
		return data, status, err
	}
	if p.username != "" && p.getCookie() == "" {
		if err := p.login(ctx); err != nil {
			return nil, err
		}
	}
	data, status, err := attempt()
	if err != nil {
		return nil, err
	}
	if status == http.StatusForbidden {
		if err := p.login(ctx); err != nil {
			return nil, err
		}
		data, status, err = attempt()
		if err != nil {
			return nil, err
		}
	}
	if status < 200 || status >= 300 {
		code := "http_error"
		if status == http.StatusTooManyRequests {
			code = "http_rate_limited"
		}
		return nil, apierr.New(code, fmt.Sprintf("qBittorrent %s returned %d", path, status), http.StatusBadGateway, nil)
	}
	if opts.expect == "none" {
		return nil, nil
	}
	if opts.expect == "text" {
		return data, nil
	}
	if len(data) == 0 {
		return nil, nil
	}
	return data, nil
}

func (p *QbittorrentAdapter) Test(ctx context.Context) TestResult {
	data, err := p.call(ctx, "/app/version", qbtCallOptions{expect: "text"})
	if err != nil {
		return TestResult{OK: false, Error: err.Error()}
	}
	return TestResult{OK: true, Version: string(data)}
}

func (p *QbittorrentAdapter) DefaultSavePath(ctx context.Context) *string {
	data, err := p.call(ctx, "/app/defaultSavePath", qbtCallOptions{expect: "text"})
	if err != nil {
		return nil
	}
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func (p *QbittorrentAdapter) Add(ctx context.Context, request AddRequest) (AddResult, error) {
	p.addMu.Lock()
	defer p.addMu.Unlock()
	return p.addNow(ctx, request)
}

func (p *QbittorrentAdapter) addNow(ctx context.Context, request AddRequest) (AddResult, error) {
	if isTruthyString(request.Category) {
		_ = p.EnsureCategory(ctx, *request.Category)
	}
	fileHash := ""
	if request.Source.Type == "file" {
		fileHash = InfoHashFromTorrent(request.Source.Bytes)
	}
	hash := ""
	if request.Source.Type == "magnet" {
		hash = MagnetInfoHash(request.Source.Value)
	}
	if hash == "" {
		hash = fileHash
	}
	var before map[string]bool
	if hash == "" {
		if ids, err := p.torrentIDs(ctx); err == nil {
			before = ids
		}
	}
	form := map[string]string{}
	if isTruthyString(request.Category) {
		form["category"] = *request.Category
	}
	if len(request.Tags) > 0 {
		form["tags"] = strings.Join(request.Tags, ",")
	}
	if isTruthyString(request.SavePath) {
		form["savepath"] = *request.SavePath
	}
	if request.Paused {
		form["paused"] = "true"
	}
	if request.Sequential {
		form["sequentialDownload"] = "true"
	}
	if request.Priority == "high" {
		form["upLimit"] = ""
	}
	title := ""
	if request.Title != nil {
		title = *request.Title
	}
	responseText := ""
	if request.Source.Type == "file" {
		var buf bytes.Buffer
		writer := multipart.NewWriter(&buf)
		keys := make([]string, 0, len(form))
		for key := range form {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			if err := writer.WriteField(key, form[key]); err != nil {
				return AddResult{}, err
			}
		}
		filename := "upload.torrent"
		if title != "" {
			filename = title + ".torrent"
		}
		part, err := writer.CreateFormFile("torrents", filename)
		if err != nil {
			return AddResult{}, err
		}
		if _, err := part.Write(request.Source.Bytes); err != nil {
			return AddResult{}, err
		}
		if err := writer.Close(); err != nil {
			return AddResult{}, err
		}
		headers := map[string]string{"content-type": writer.FormDataContentType()}
		if cookie := p.getCookie(); cookie != "" {
			headers["cookie"] = cookie
		}
		data, status, _, err := p.doRequest(ctx, http.MethodPost, p.base("/torrents/add"), headers, buf.Bytes(), 60*time.Second)
		if err != nil {
			return AddResult{}, err
		}
		if status < 200 || status >= 300 {
			return AddResult{}, apierr.New("qbt_add_failed", fmt.Sprintf("qBittorrent rejected the torrent (%d)", status), http.StatusBadGateway, nil)
		}
		responseText = string(data)
	} else {
		value := request.Source.Value
		form["urls"] = value
		data, err := p.call(ctx, "/torrents/add", qbtCallOptions{method: http.MethodPost, form: form, expect: "text"})
		if err != nil {
			return AddResult{}, err
		}
		responseText = string(data)
	}
	if qbtFailPattern.MatchString(responseText) {
		existing := ""
		if hash != "" {
			found, err := p.findByHash(ctx, hash)
			if err != nil {
				return AddResult{}, err
			}
			existing = found
		}
		if existing == "" {
			found, err := p.findByTitle(ctx, title)
			if err != nil {
				return AddResult{}, err
			}
			existing = found
		}
		if existing != "" {
			return AddResult{ID: existing}, nil
		}
		message := strings.TrimSpace(responseText)
		if message == "" {
			message = "Fails."
		}
		return AddResult{}, apierr.New("qbt_add_failed", "qBittorrent rejected the torrent: "+message, http.StatusBadGateway, nil)
	}
	if hash != "" {
		return AddResult{ID: hash}, nil
	}
	found := p.waitForAddedTorrent(ctx, before, title)
	if found == "" {
		byTitle, err := p.findByTitle(ctx, title)
		if err != nil {
			return AddResult{}, err
		}
		found = byTitle
	}
	if found == "" {
		return AddResult{}, apierr.New("qbt_add_unresolved", "Torrent was added but could not be located in qBittorrent", http.StatusBadGateway, nil)
	}
	return AddResult{ID: found}, nil
}

var qbtFailPattern = regexp.MustCompile(`(?i)fail`)

func (p *QbittorrentAdapter) torrentIDs(ctx context.Context) (map[string]bool, error) {
	items, err := p.List(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, item := range items {
		out[strings.ToLower(item.ID)] = true
	}
	return out, nil
}

func (p *QbittorrentAdapter) waitForAddedTorrent(ctx context.Context, before map[string]bool, title string) string {
	if before == nil {
		return ""
	}
	deadline := time.Now().Add(15 * time.Second)
	fallback := ""
	for time.Now().Before(deadline) {
		items, err := p.List(ctx)
		if err != nil {
			items = nil
		}
		fresh := []Download{}
		for _, item := range items {
			if !before[strings.ToLower(item.ID)] {
				fresh = append(fresh, item)
			}
		}
		if len(fresh) == 1 {
			return fresh[0].ID
		}
		if len(fresh) > 1 {
			if byTitle := pickByTitle(fresh, title); byTitle != nil {
				return byTitle.ID
			}
			if fallback == "" {
				fallback = fresh[0].ID
			}
		}
		select {
		case <-ctx.Done():
			return fallback
		case <-time.After(500 * time.Millisecond):
		}
	}
	return fallback
}

var qbtEpisodePattern = regexp.MustCompile(`(?i)(?:^|\s)s\d{1,3}e\d{1,4}(?:\s|$)`)
var qbtExtensionPattern = regexp.MustCompile(`(?i)\.[a-z0-9]{2,4}$`)

func episodeMarker(value string) string {
	match := qbtEpisodePattern.FindString(value)
	return strings.ToLower(strings.TrimSpace(match))
}

func tokenSet(value string) map[string]bool {
	out := map[string]bool{}
	for _, token := range strings.Fields(value) {
		out[token] = true
	}
	return out
}

func pickByTitle(list []Download, title string) *Download {
	if title == "" {
		return nil
	}
	for i := range list {
		if list[i].Title == title {
			return &list[i]
		}
	}
	wanted := NormalizeTitle(title)
	if wanted == "" {
		return nil
	}
	wantedTokens := tokenSet(wanted)
	wantedEp := episodeMarker(wanted)
	var best *Download
	bestScore := 0
	for i := range list {
		candidate := NormalizeTitle(qbtExtensionPattern.ReplaceAllString(list[i].Title, ""))
		if candidate == "" {
			continue
		}
		score := 0
		if candidate == wanted {
			score = 100
		} else if strings.Contains(candidate, wanted) || strings.Contains(wanted, candidate) {
			score = 80
		} else {
			candidateTokens := tokenSet(candidate)
			common := 0
			for token := range wantedTokens {
				if candidateTokens[token] {
					common++
				}
			}
			denominator := len(wantedTokens)
			if len(candidateTokens) < denominator {
				denominator = len(candidateTokens)
			}
			if denominator < 1 {
				denominator = 1
			}
			score = int(math.Round(float64(common) / float64(denominator) * 70))
		}
		candidateEp := episodeMarker(candidate)
		if wantedEp != "" && candidateEp != "" && wantedEp != candidateEp {
			score = 0
		}
		if score > 0 && (best == nil || score > bestScore) {
			best = &list[i]
			bestScore = score
		}
	}
	if best != nil && bestScore >= 55 {
		return best
	}
	return nil
}

func (p *QbittorrentAdapter) findByHash(ctx context.Context, hash string) (string, error) {
	items, err := p.List(ctx)
	if err != nil {
		return "", err
	}
	for _, item := range items {
		if strings.EqualFold(item.ID, hash) {
			return item.ID, nil
		}
	}
	return "", nil
}

func (p *QbittorrentAdapter) findByTitle(ctx context.Context, title string) (string, error) {
	if title == "" {
		return "", nil
	}
	for i := 0; i < 10; i++ {
		items, err := p.List(ctx)
		if err != nil {
			return "", err
		}
		if hit := pickByTitle(items, title); hit != nil {
			return hit.ID, nil
		}
		select {
		case <-ctx.Done():
			return "", nil
		case <-time.After(500 * time.Millisecond):
		}
	}
	return "", nil
}

type qbtTrackerJSON struct {
	URL     string  `json:"url"`
	Status  int     `json:"status"`
	NumPeer *int    `json:"num_peers"`
	NumSeed *int    `json:"num_seeds"`
	Tier    *int    `json:"tier"`
	Msg     *string `json:"msg"`
}

func mapQbtTracker(tracker qbtTrackerJSON) TrackerInfo {
	status := "unknown"
	switch tracker.Status {
	case 2:
		status = "working"
	case 1:
		status = "updating"
	case 4:
		status = "error"
	}
	return TrackerInfo{URL: tracker.URL, Status: status, Peers: tracker.NumPeer, Seeds: tracker.NumSeed, Tier: tracker.Tier, Message: tracker.Msg}
}

func (p *QbittorrentAdapter) Trackers(ctx context.Context, id string) ([]TrackerInfo, error) {
	data, err := p.call(ctx, "/torrents/trackers", qbtCallOptions{query: map[string]string{"hash": id}})
	if err != nil {
		return nil, err
	}
	var trackers []qbtTrackerJSON
	if len(data) > 0 {
		if err := json.Unmarshal(data, &trackers); err != nil {
			return nil, err
		}
	}
	out := make([]TrackerInfo, 0, len(trackers))
	for _, tracker := range trackers {
		out = append(out, mapQbtTracker(tracker))
	}
	return out, nil
}

type qbtTorrent struct {
	Hash         string  `json:"hash"`
	Name         string  `json:"name"`
	State        string  `json:"state"`
	Size         int64   `json:"size"`
	Completed    int64   `json:"completed"`
	Uploaded     int64   `json:"uploaded"`
	Ratio        float64 `json:"ratio"`
	DownSpeed    int64   `json:"dlspeed"`
	UpSpeed      int64   `json:"upspeed"`
	ETA          int64   `json:"eta"`
	Progress     float64 `json:"progress"`
	Category     string  `json:"category"`
	Tags         string  `json:"tags"`
	SavePath     string  `json:"save_path"`
	ContentPath  string  `json:"content_path"`
	Priority     int     `json:"priority"`
	SeedingTime  *int64  `json:"seeding_time"`
	AddedOn      int64   `json:"added_on"`
	CompletionOn int64   `json:"completion_on"`
	Tracker      string  `json:"tracker"`
	NumSeeds     *int    `json:"num_seeds"`
	NumLeechs    *int    `json:"num_leechs"`
}

func (p *QbittorrentAdapter) mapTorrent(t qbtTorrent) Download {
	trackerURL := strings.TrimSpace(t.Tracker)
	trackerPrivacy := ClassifyTrackerPrivacy(trackerURL)
	isPrivate := trackerPrivacy != "public"
	isPublic := !isPrivate
	state, ok := qbtStateMap[t.State]
	if !ok {
		state = StateQueued
	}
	tags := []string{}
	if t.Tags != "" {
		for _, tag := range strings.Split(t.Tags, ",") {
			trimmed := strings.TrimSpace(tag)
			if trimmed != "" {
				tags = append(tags, trimmed)
			}
		}
	}
	download := Download{
		ID: t.Hash, Title: t.Name, Kind: "torrent", State: state, Size: t.Size, Downloaded: t.Completed,
		Uploaded: int64Ptr(t.Uploaded), Ratio: float64Ptr(t.Ratio),
		DownSpeed: t.DownSpeed, UpSpeed: t.UpSpeed, Progress: t.Progress,
		Tags: &tags, SavePath: stringPtr(t.SavePath), ContentPath: stringPtr(t.ContentPath),
		SeedingTimeSeconds: t.SeedingTime, Seeds: t.NumSeeds, Leechers: t.NumLeechs,
		IsPrivate: boolPtr(isPrivate), IsPublic: boolPtr(isPublic), TrackerPrivacy: trackerPrivacy,
	}
	if t.Category != "" {
		download.Category = stringPtr(t.Category)
	}
	if t.ETA > 0 {
		download.ETA = int64Ptr(t.ETA)
	}
	if trackerURL != "" {
		download.TrackerURL = trackerURL
	}
	if t.AddedOn != 0 {
		download.AddedAt = int64Ptr(t.AddedOn * 1000)
	}
	if t.CompletionOn > 0 {
		download.CompletedAt = int64Ptr(t.CompletionOn * 1000)
	}
	return download
}

func (p *QbittorrentAdapter) List(ctx context.Context) ([]Download, error) {
	data, err := p.call(ctx, "/torrents/info", qbtCallOptions{})
	if err != nil {
		return nil, err
	}
	var torrents []qbtTorrent
	if len(data) > 0 {
		if err := json.Unmarshal(data, &torrents); err != nil {
			return nil, err
		}
	}
	out := make([]Download, 0, len(torrents))
	for _, torrent := range torrents {
		out = append(out, p.mapTorrent(torrent))
	}
	return out, nil
}

func (p *QbittorrentAdapter) Get(ctx context.Context, id string) (*Download, error) {
	data, err := p.call(ctx, "/torrents/info", qbtCallOptions{query: map[string]string{"hashes": id}})
	if err != nil {
		return nil, err
	}
	var torrents []qbtTorrent
	if len(data) > 0 {
		if err := json.Unmarshal(data, &torrents); err != nil {
			return nil, err
		}
	}
	if len(torrents) == 0 {
		return nil, nil
	}
	mapped := p.mapTorrent(torrents[0])
	return &mapped, nil
}

func (p *QbittorrentAdapter) Pause(ctx context.Context, ids []string) error {
	_, err := p.call(ctx, "/torrents/pause", qbtCallOptions{method: http.MethodPost, form: map[string]string{"hashes": strings.Join(ids, "|")}})
	return err
}

func (p *QbittorrentAdapter) Resume(ctx context.Context, ids []string) error {
	_, err := p.call(ctx, "/torrents/resume", qbtCallOptions{method: http.MethodPost, form: map[string]string{"hashes": strings.Join(ids, "|")}})
	return err
}

func (p *QbittorrentAdapter) PauseAll(ctx context.Context) error {
	items, err := p.List(ctx)
	if err != nil {
		return err
	}
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	return p.Pause(ctx, ids)
}

func (p *QbittorrentAdapter) ResumeAll(ctx context.Context) error {
	items, err := p.List(ctx)
	if err != nil {
		return err
	}
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	return p.Resume(ctx, ids)
}

func (p *QbittorrentAdapter) Remove(ctx context.Context, id string, deleteFiles bool) error {
	_, err := p.call(ctx, "/torrents/delete", qbtCallOptions{method: http.MethodPost, form: map[string]string{
		"hashes": id, "deleteFiles": strconv.FormatBool(deleteFiles),
	}})
	return err
}

func (p *QbittorrentAdapter) Recheck(ctx context.Context, ids []string) error {
	_, err := p.call(ctx, "/torrents/recheck", qbtCallOptions{method: http.MethodPost, form: map[string]string{"hashes": strings.Join(ids, "|")}})
	return err
}

func (p *QbittorrentAdapter) Reannounce(ctx context.Context, ids []string) error {
	_, err := p.call(ctx, "/torrents/reannounce", qbtCallOptions{method: http.MethodPost, form: map[string]string{"hashes": strings.Join(ids, "|")}})
	return err
}

func (p *QbittorrentAdapter) SetPriority(ctx context.Context, ids []string, priority string) error {
	path := "/torrents/bottomPrio"
	if priority == "high" {
		path = "/torrents/topPrio"
	}
	_, err := p.call(ctx, path, qbtCallOptions{method: http.MethodPost, form: map[string]string{"hashes": strings.Join(ids, "|")}})
	return err
}

func (p *QbittorrentAdapter) SetCategory(ctx context.Context, ids []string, category string) error {
	_, err := p.call(ctx, "/torrents/setCategory", qbtCallOptions{method: http.MethodPost, form: map[string]string{
		"hashes": strings.Join(ids, "|"), "category": category,
	}})
	return err
}

func (p *QbittorrentAdapter) EnsureCategory(ctx context.Context, category string) CategoryResult {
	p.knownMu.Lock()
	defer p.knownMu.Unlock()
	if p.knownCategories == nil {
		data, err := p.call(ctx, "/torrents/categories", qbtCallOptions{})
		if err != nil {
			return CategoryResult{Created: false, Error: err.Error()}
		}
		known := map[string]bool{}
		if len(data) > 0 {
			var categories map[string]any
			if err := json.Unmarshal(data, &categories); err != nil {
				return CategoryResult{Created: false, Error: err.Error()}
			}
			for key := range categories {
				known[key] = true
			}
		}
		p.knownCategories = known
	}
	if p.knownCategories[category] {
		return CategoryResult{Created: false}
	}
	if _, err := p.call(ctx, "/torrents/createCategory", qbtCallOptions{method: http.MethodPost, form: map[string]string{"category": category}}); err != nil {
		return CategoryResult{Created: false, Error: err.Error()}
	}
	p.knownCategories[category] = true
	return CategoryResult{Created: true}
}

func (p *QbittorrentAdapter) SetTags(ctx context.Context, ids []string, tags []string) error {
	_, err := p.call(ctx, "/torrents/addTags", qbtCallOptions{method: http.MethodPost, form: map[string]string{
		"hashes": strings.Join(ids, "|"), "tags": strings.Join(tags, ","),
	}})
	return err
}

func (p *QbittorrentAdapter) SetLocation(ctx context.Context, ids []string, path string) error {
	_, err := p.call(ctx, "/torrents/setLocation", qbtCallOptions{method: http.MethodPost, form: map[string]string{
		"hashes": strings.Join(ids, "|"), "location": path,
	}})
	return err
}

func (p *QbittorrentAdapter) SetSequential(ctx context.Context, id string, sequential bool) error {
	_, err := p.call(ctx, "/torrents/setSequentialDownload", qbtCallOptions{method: http.MethodPost, form: map[string]string{
		"hashes": id, "value": strconv.FormatBool(sequential),
	}})
	return err
}

func (p *QbittorrentAdapter) MoveQueue(ctx context.Context, id string, position string) error {
	_, err := p.call(ctx, "/torrents/"+position+"Prio", qbtCallOptions{method: http.MethodPost, form: map[string]string{"hashes": id}})
	return err
}

func (p *QbittorrentAdapter) Limits(ctx context.Context) (*Limits, error) {
	data, err := p.call(ctx, "/app/preferences", qbtCallOptions{})
	if err != nil {
		return nil, err
	}
	prefs := map[string]any{}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &prefs); err != nil {
			return nil, err
		}
	}
	altLimit := numberFromAny(prefs["alt_dl_limit"], 0)
	return &Limits{
		DownloadLimit:              float64Ptr(numberFromAny(prefs["dl_limit"], 0)),
		UploadLimit:                float64Ptr(numberFromAny(prefs["up_limit"], 0)),
		AlternativeLimit:           float64Ptr(altLimit),
		AltSpeedEnabled:            boolPtr(jsTruthy(prefs["alt_dl_limit"])),
		QueueingEnabled:            boolPtr(prefs["queueing_enabled"] != false),
		MaxActiveDownloads:         float64Ptr(numberFromAny(prefs["max_active_downloads"], 3)),
		MaxActiveUploads:           float64Ptr(numberFromAny(prefs["max_active_uploads"], 3)),
		MaxActiveTorrents:          float64Ptr(numberFromAny(prefs["max_active_torrents"], 5)),
		MaxActiveCheckingTorrents:  float64Ptr(numberFromAny(prefs["max_active_checking_torrents"], 1)),
		DontCountSlowTorrents:      boolPtr(prefs["dont_count_slow_torrents"] == true),
		SlowTorrentDlRateThreshold: float64Ptr(numberFromAny(prefs["slow_torrent_dl_rate_threshold"], 2)),
		SlowTorrentUpRateThreshold: float64Ptr(numberFromAny(prefs["slow_torrent_ul_rate_threshold"], 2)),
		MaxConnections:             float64Ptr(numberFromAny(prefs["max_connec"], 500)),
		MaxConnectionsPerTorrent:   float64Ptr(numberFromAny(prefs["max_connec_per_torrent"], 100)),
		MaxUploads:                 float64Ptr(numberFromAny(prefs["max_uploads"], 20)),
		MaxUploadsPerTorrent:       float64Ptr(numberFromAny(prefs["max_uploads_per_torrent"], 4)),
		ListenPort:                 float64Ptr(numberFromAny(prefs["listen_port"], 6881)),
	}, nil
}

func jsTruthy(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case bool:
		return v
	case float64:
		return v != 0 && !math.IsNaN(v)
	case string:
		return v != ""
	default:
		return true
	}
}

func formatNumber(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, 64)
}

func (p *QbittorrentAdapter) SetLimits(ctx context.Context, limits *Limits) error {
	if limits == nil {
		return nil
	}
	prefs := map[string]any{}
	if limits.DownloadLimit != nil {
		prefs["dl_limit"] = *limits.DownloadLimit
	}
	if limits.UploadLimit != nil {
		prefs["up_limit"] = *limits.UploadLimit
	}
	if limits.AlternativeLimit != nil {
		prefs["alt_dl_limit"] = *limits.AlternativeLimit
	}
	if limits.QueueingEnabled != nil {
		prefs["queueing_enabled"] = *limits.QueueingEnabled
	}
	if limits.MaxActiveDownloads != nil {
		prefs["max_active_downloads"] = *limits.MaxActiveDownloads
	}
	if limits.MaxActiveUploads != nil {
		prefs["max_active_uploads"] = *limits.MaxActiveUploads
	}
	if limits.MaxActiveTorrents != nil {
		prefs["max_active_torrents"] = *limits.MaxActiveTorrents
	}
	if limits.MaxActiveCheckingTorrents != nil {
		prefs["max_active_checking_torrents"] = *limits.MaxActiveCheckingTorrents
	}
	if limits.DontCountSlowTorrents != nil {
		prefs["dont_count_slow_torrents"] = *limits.DontCountSlowTorrents
	}
	if limits.SlowTorrentDlRateThreshold != nil {
		prefs["slow_torrent_dl_rate_threshold"] = *limits.SlowTorrentDlRateThreshold
	}
	if limits.SlowTorrentUpRateThreshold != nil {
		prefs["slow_torrent_ul_rate_threshold"] = *limits.SlowTorrentUpRateThreshold
	}
	if limits.MaxConnections != nil {
		prefs["max_connec"] = *limits.MaxConnections
	}
	if limits.MaxConnectionsPerTorrent != nil {
		prefs["max_connec_per_torrent"] = *limits.MaxConnectionsPerTorrent
	}
	if limits.MaxUploads != nil {
		prefs["max_uploads"] = *limits.MaxUploads
	}
	if limits.MaxUploadsPerTorrent != nil {
		prefs["max_uploads_per_torrent"] = *limits.MaxUploadsPerTorrent
	}
	if limits.ListenPort != nil {
		prefs["listen_port"] = *limits.ListenPort
		prefs["random_port"] = false
	}
	if limits.AltSpeedEnabled != nil {
		if _, err := p.call(ctx, "/transfer/setAlternativeSpeedLimitsMode", qbtCallOptions{
			method: http.MethodPost, form: map[string]string{"enabled": strconv.FormatBool(*limits.AltSpeedEnabled)},
		}); err != nil {
			return err
		}
	}
	if len(prefs) > 0 {
		encoded, err := json.Marshal(prefs)
		if err != nil {
			return err
		}
		if _, err := p.call(ctx, "/app/setPreferences", qbtCallOptions{
			method: http.MethodPost, form: map[string]string{"json": string(encoded)},
		}); err != nil {
			return err
		}
	}
	return nil
}

func (p *QbittorrentAdapter) Stats(ctx context.Context) (*Stats, error) {
	data, err := p.call(ctx, "/transfer/info", qbtCallOptions{})
	if err != nil {
		return nil, err
	}
	transfer := map[string]any{}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &transfer); err != nil {
			return nil, err
		}
	}
	items, err := p.List(ctx)
	if err != nil {
		return nil, err
	}
	stats := &Stats{
		DownSpeed: numberFromAny(transfer["dl_info_speed"], 0),
		UpSpeed:   numberFromAny(transfer["up_info_speed"], 0),
	}
	for _, item := range items {
		switch item.State {
		case StateDownloading, StateStalled:
			stats.ActiveDownloads++
		case StateQueued:
			stats.Queued++
		case StateSeeding:
			stats.Seeding++
		case StatePaused:
			stats.Paused++
		}
	}
	if value, ok := transfer["free_space_on_disk"]; ok && value != nil {
		stats.FreeSpaceBytes = int64Ptr(roundInt64(numberFromAny(value, 0)))
	}
	return stats, nil
}

func (p *QbittorrentAdapter) Details(ctx context.Context, id string) (map[string]any, error) {
	filesData, err := p.call(ctx, "/torrents/files", qbtCallOptions{query: map[string]string{"hash": id}})
	if err != nil {
		return nil, err
	}
	var filesJSON []struct {
		Name     string  `json:"name"`
		Size     int64   `json:"size"`
		Progress float64 `json:"progress"`
		Priority int     `json:"priority"`
	}
	if len(filesData) > 0 {
		if err := json.Unmarshal(filesData, &filesJSON); err != nil {
			return nil, err
		}
	}
	priorities := []string{"skip", "low", "normal", "high"}
	files := make([]FileInfo, 0, len(filesJSON))
	for _, file := range filesJSON {
		priority := "normal"
		if file.Priority >= 0 && file.Priority < len(priorities) {
			priority = priorities[file.Priority]
		}
		files = append(files, FileInfo{Name: file.Name, Size: file.Size, Progress: file.Progress, Priority: priority})
	}
	trackers, err := p.Trackers(ctx, id)
	if err != nil {
		return nil, err
	}
	peersData, err := p.call(ctx, "/sync/torrentPeers", qbtCallOptions{query: map[string]string{"hash": id}})
	if err != nil {
		return nil, err
	}
	var peersPayload struct {
		Peers map[string]struct {
			IP       string  `json:"ip"`
			Client   string  `json:"client"`
			Progress float64 `json:"progress"`
			DLSpeed  int64   `json:"dl_speed"`
			UPSpeed  int64   `json:"up_speed"`
			Flags    *string `json:"flags"`
			Country  *string `json:"country"`
		} `json:"peers"`
	}
	if len(peersData) > 0 {
		if err := json.Unmarshal(peersData, &peersPayload); err != nil {
			return nil, err
		}
	}
	peers := []PeerInfo{}
	for _, peer := range peersPayload.Peers {
		peers = append(peers, PeerInfo{
			IP: peer.IP, Client: peer.Client, Progress: peer.Progress,
			DownSpeed: peer.DLSpeed, UpSpeed: peer.UPSpeed, Flags: peer.Flags, Country: peer.Country,
		})
	}
	return map[string]any{"files": files, "trackers": trackers, "peers": peers}, nil
}

var _ Adapter = (*QbittorrentAdapter)(nil)
var _ DetailsProvider = (*QbittorrentAdapter)(nil)
var _ CategoryEnsurer = (*QbittorrentAdapter)(nil)
var _ PauseAllResumer = (*QbittorrentAdapter)(nil)
