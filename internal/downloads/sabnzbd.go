package downloads

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
)

var sabStatusMap = map[string]State{
	"Downloading": StateDownloading, "Queued": StateQueued, "Paused": StatePaused,
	"Checking": StateDownloading, "Repairing": StateDownloading, "Extracting": StateMoving,
	"Fetching": StateDownloading, "Verifying": StateDownloading, "Completed": StateCompleted,
	"Failed": StateFailed, "Deleted": StateFailed,
}

// SabnzbdOptions configures a SABnzbd adapter.
type SabnzbdOptions struct {
	ID       string
	Label    string
	URL      string
	APIKey   string
	Category string
}

// SabnzbdAdapter talks to SABnzbd's JSON API.
type SabnzbdAdapter struct {
	id       string
	label    string
	url      string
	apiKey   string
	category string
}

// NewSabnzbdAdapter creates a SABnzbd adapter.
func NewSabnzbdAdapter(opts SabnzbdOptions) *SabnzbdAdapter {
	id := opts.ID
	if id == "" {
		id = "sabnzbd"
	}
	label := opts.Label
	if label == "" {
		label = "SABnzbd"
	}
	return &SabnzbdAdapter{id: id, label: label, url: strings.TrimRight(opts.URL, "/"), apiKey: opts.APIKey, category: opts.Category}
}

func (p *SabnzbdAdapter) ID() string      { return p.id }
func (p *SabnzbdAdapter) Version() string { return "1.0.0" }
func (p *SabnzbdAdapter) Label() string   { return p.label }
func (p *SabnzbdAdapter) Kind() string    { return "usenet" }

func (p *SabnzbdAdapter) base() string { return p.url + "/api" }

func sabQueryValue(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case bool:
		if v {
			return "true"
		}
		return "false"
	case float64:
		return formatNumber(v)
	case float32:
		return formatNumber(float64(v))
	case int:
		return strconv.Itoa(v)
	case int64:
		return strconv.FormatInt(v, 10)
	default:
		return fmt.Sprint(v)
	}
}

func (p *SabnzbdAdapter) call(ctx context.Context, mode string, extra map[string]any) (json.RawMessage, error) {
	query := url.Values{}
	query.Set("mode", mode)
	query.Set("output", "json")
	query.Set("apikey", p.apiKey)
	for key, value := range extra {
		if value == nil {
			continue
		}
		query.Set(key, sabQueryValue(value))
	}
	target := p.base() + "?" + query.Encode()
	reqCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("user-agent", "Whydah/0.1")
	res, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}
	host := hostFromURL(target)
	if res.StatusCode == http.StatusTooManyRequests {
		return nil, apierr.New("http_rate_limited", "Rate limited by "+host, http.StatusBadGateway, nil)
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, apierr.New("http_error", fmt.Sprintf("HTTP %d from %s", res.StatusCode, host), http.StatusBadGateway, nil)
	}
	var payload map[string]any
	if len(data) > 0 && json.Unmarshal(data, &payload) == nil {
		if statusValue, present := payload["status"]; present {
			if flag, ok := statusValue.(bool); ok && !flag {
				if message, ok := payload["error"].(string); ok && message != "" {
					return nil, apierr.New("sab_error", "SABnzbd: "+message, http.StatusBadGateway, nil)
				}
			}
		}
	}
	return json.RawMessage(data), nil
}

func hostFromURL(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	return parsed.Host
}

func (p *SabnzbdAdapter) Test(ctx context.Context) TestResult {
	raw, err := p.call(ctx, "version", nil)
	if err != nil {
		return TestResult{OK: false, Error: err.Error()}
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		return TestResult{OK: false, Error: err.Error()}
	}
	version := stringFromAny(data["version"])
	return TestResult{OK: true, Version: version}
}

func nestedMap(root map[string]any, keys ...string) map[string]any {
	current := root
	for _, key := range keys {
		next, ok := current[key].(map[string]any)
		if !ok {
			return nil
		}
		current = next
	}
	return current
}

func (p *SabnzbdAdapter) DefaultSavePath(ctx context.Context) *string {
	raw, err := p.call(ctx, "get_config", map[string]any{"section": "misc"})
	if err != nil {
		return nil
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil
	}
	misc := nestedMap(data, "config", "misc")
	if misc == nil {
		return nil
	}
	value, _ := misc["download_dir"].(string)
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func (p *SabnzbdAdapter) Add(ctx context.Context, request AddRequest) (AddResult, error) {
	if request.Source.Type == "magnet" {
		return AddResult{}, apierr.New("sab_invalid", "Magnet links are not supported by Usenet clients", http.StatusBadRequest, nil)
	}
	value := request.Source.Value
	mode := "addurl"
	if request.Source.Type == "file" {
		value = string(request.Source.Bytes)
		mode = "addloc"
	}
	extra := map[string]any{
		"name": value,
		"pp":   3,
	}
	if request.Title != nil {
		extra["nzbname"] = *request.Title
	}
	if request.Category != nil {
		extra["cat"] = *request.Category
	} else if p.category != "" {
		extra["cat"] = p.category
	}
	priority := 1
	if request.Priority == "high" {
		priority = 2
	} else if request.Priority == "low" {
		priority = 0
	}
	extra["priority"] = priority
	raw, err := p.call(ctx, mode, extra)
	if err != nil {
		return AddResult{}, err
	}
	var data struct {
		NzoIDs []string `json:"nzo_ids"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return AddResult{}, err
	}
	if len(data.NzoIDs) == 0 || data.NzoIDs[0] == "" {
		return AddResult{}, apierr.New("sab_add_failed", "SABnzbd did not return an NZO id", http.StatusBadGateway, nil)
	}
	return AddResult{ID: data.NzoIDs[0]}, nil
}

type sabSlot struct {
	NZOID      string  `json:"nzo_id"`
	Filename   string  `json:"filename"`
	Status     string  `json:"status"`
	MB         any     `json:"mb"`
	MBLeft     any     `json:"mbleft"`
	Percentage any     `json:"percentage"`
	MBMissing  any     `json:"mbmissing"`
	Category   *string `json:"category"`
}

func (p *SabnzbdAdapter) mapSlot(slot sabSlot, fromHistory bool, index int) Download {
	size := roundInt64(numberFromAny(slot.MB, 0) * 1024 * 1024)
	left := roundInt64(numberFromAny(slot.MBLeft, 0) * 1024 * 1024)
	pct := numberFromAny(slot.Percentage, 0)
	state, ok := sabStatusMap[slot.Status]
	if !ok {
		if fromHistory {
			state = StateCompleted
		} else {
			state = StateDownloading
		}
	}
	if fromHistory && state == StateCompleted {
		pct = 100
	}
	downloaded := size - left
	if downloaded < 0 {
		downloaded = 0
	}
	download := Download{
		ID: slot.NZOID, Title: slot.Filename, Kind: "usenet", State: state,
		Size: size, Downloaded: downloaded, DownSpeed: 0, UpSpeed: 0,
		Progress: pct / 100,
	}
	if slot.Category != nil {
		download.Category = slot.Category
	}
	if !fromHistory {
		download.QueuePosition = intPtr(index)
	}
	if slot.Status == "Failed" {
		missing := stringFromAny(slot.MBMissing)
		if missing != "" {
			download.Error = "Missing " + missing + " MB"
		} else {
			download.Error = "Download failed"
		}
	}
	return download
}

func (p *SabnzbdAdapter) List(ctx context.Context) ([]Download, error) {
	queueRaw, err := p.call(ctx, "queue", nil)
	if err != nil {
		return nil, err
	}
	var queueData struct {
		Queue struct {
			Slots []sabSlot `json:"slots"`
		} `json:"queue"`
	}
	if err := json.Unmarshal(queueRaw, &queueData); err != nil {
		return nil, err
	}
	historyRaw, err := p.call(ctx, "history", map[string]any{"limit": 50})
	if err != nil {
		return nil, err
	}
	var historyData struct {
		History struct {
			Slots []sabSlot `json:"slots"`
		} `json:"history"`
	}
	if err := json.Unmarshal(historyRaw, &historyData); err != nil {
		return nil, err
	}
	out := make([]Download, 0, len(queueData.Queue.Slots)+len(historyData.History.Slots))
	for index, slot := range queueData.Queue.Slots {
		out = append(out, p.mapSlot(slot, false, index))
	}
	for index, slot := range historyData.History.Slots {
		out = append(out, p.mapSlot(slot, true, index))
	}
	return out, nil
}

func (p *SabnzbdAdapter) Get(ctx context.Context, id string) (*Download, error) {
	items, err := p.List(ctx)
	if err != nil {
		return nil, err
	}
	for i := range items {
		if items[i].ID == id {
			return &items[i], nil
		}
	}
	return nil, nil
}

func (p *SabnzbdAdapter) Pause(ctx context.Context, ids []string) error {
	for _, id := range ids {
		if _, err := p.call(ctx, "queue", map[string]any{"name": "pause", "value": id}); err != nil {
			return err
		}
	}
	return nil
}

func (p *SabnzbdAdapter) Resume(ctx context.Context, ids []string) error {
	for _, id := range ids {
		if _, err := p.call(ctx, "queue", map[string]any{"name": "resume", "value": id}); err != nil {
			return err
		}
	}
	return nil
}

func (p *SabnzbdAdapter) Remove(ctx context.Context, id string, deleteFiles bool) error {
	items, err := p.List(ctx)
	if err != nil {
		return err
	}
	inQueue := false
	for _, item := range items {
		if item.ID == id && (item.State == StateDownloading || item.State == StateQueued || item.State == StatePaused) {
			inQueue = true
			break
		}
	}
	delFiles := 0
	if deleteFiles {
		delFiles = 1
	}
	if inQueue {
		_, err = p.call(ctx, "queue", map[string]any{"name": "delete", "value": id, "del_files": delFiles})
		return err
	}
	_, err = p.call(ctx, "history", map[string]any{"name": "delete", "value": id, "del_files": delFiles})
	return err
}

func (p *SabnzbdAdapter) SetPriority(ctx context.Context, ids []string, priority string) error {
	value := 1
	if priority == "high" {
		value = 2
	} else if priority == "low" {
		value = 0
	}
	for _, id := range ids {
		if _, err := p.call(ctx, "queue", map[string]any{"name": "priority", "value": id, "value2": value}); err != nil {
			return err
		}
	}
	return nil
}

func (p *SabnzbdAdapter) MoveQueue(ctx context.Context, id string, position string) error {
	action := "switch"
	switch position {
	case "up":
		action = "switch_prev"
	case "down":
		action = "switch_next"
	}
	_, err := p.call(ctx, "queue", map[string]any{"name": action, "value": id, "value2": "switch"})
	return err
}

func (p *SabnzbdAdapter) Limits(ctx context.Context) (*Limits, error) {
	raw, err := p.call(ctx, "get_config", map[string]any{"section": "misc"})
	if err != nil {
		return nil, err
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, err
	}
	limit := 0.0
	if misc := nestedMap(data, "config", "misc"); misc != nil {
		limit = numberFromAny(misc["speedlimit"], 0)
	}
	downloadLimit := 0.0
	if limit > 0 {
		downloadLimit = limit * 1024
	}
	return &Limits{DownloadLimit: float64Ptr(downloadLimit), UploadLimit: float64Ptr(0)}, nil
}

func (p *SabnzbdAdapter) SetLimits(ctx context.Context, limits *Limits) error {
	if limits == nil || limits.DownloadLimit == nil {
		return nil
	}
	value := 0
	if *limits.DownloadLimit > 0 {
		value = int(roundInt64(*limits.DownloadLimit / 1024))
	}
	_, err := p.call(ctx, "config", map[string]any{"name": "set_speedlimit", "value": value})
	return err
}

func (p *SabnzbdAdapter) Stats(ctx context.Context) (*Stats, error) {
	raw, err := p.call(ctx, "queue", nil)
	if err != nil {
		return nil, err
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, err
	}
	kb := 0.0
	if queue := nestedMap(data, "queue"); queue != nil {
		kb = numberFromAny(queue["kbpersec"], 0)
	}
	items, err := p.List(ctx)
	if err != nil {
		return nil, err
	}
	stats := &Stats{DownSpeed: float64(roundInt64(kb * 1024)), UpSpeed: 0, Seeding: 0}
	for _, item := range items {
		switch item.State {
		case StateDownloading:
			stats.ActiveDownloads++
		case StateQueued:
			stats.Queued++
		case StatePaused:
			stats.Paused++
		}
	}
	return stats, nil
}

func (p *SabnzbdAdapter) PauseAll(ctx context.Context) error {
	_, err := p.call(ctx, "pause", nil)
	return err
}

func (p *SabnzbdAdapter) ResumeAll(ctx context.Context) error {
	_, err := p.call(ctx, "resume", nil)
	return err
}

func (p *SabnzbdAdapter) Servers(ctx context.Context) ([]UsenetServerConfig, error) {
	raw, err := p.call(ctx, "get_config", map[string]any{"section": "servers"})
	if err != nil {
		return nil, err
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, err
	}
	config := nestedMap(data, "config")
	servers, _ := config["servers"].([]any)
	out := make([]UsenetServerConfig, 0, len(servers))
	for _, entry := range servers {
		item, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		server := UsenetServerConfig{
			Name:        stringFromAny(item["name"]),
			Host:        stringFromAny(item["host"]),
			Port:        numberFromAny(item["port"], 0),
			SSL:         jsTruthy(item["ssl"]),
			Priority:    numberFromAny(item["priority"], 0),
			Connections: numberFromAny(item["connections"], 0),
			Enabled:     jsTruthy(item["enable"]),
		}
		if rawUsername, present := item["username"]; present {
			username := stringFromAny(rawUsername)
			server.Username = &username
		}
		out = append(out, server)
	}
	return out, nil
}

func (p *SabnzbdAdapter) SetServers(ctx context.Context, servers []UsenetServerConfig) error {
	raw, err := p.call(ctx, "get_config", map[string]any{"section": "servers"})
	if err != nil {
		return err
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		return err
	}
	existing := []map[string]any{}
	if config := nestedMap(data, "config"); config != nil {
		if list, ok := config["servers"].([]any); ok {
			for _, entry := range list {
				if item, ok := entry.(map[string]any); ok {
					existing = append(existing, item)
				}
			}
		}
	}
	for _, server := range servers {
		username := ""
		if server.Username != nil {
			username = *server.Username
		}
		ssl := 0
		if server.SSL {
			ssl = 1
		}
		enable := 0
		if server.Enabled {
			enable = 1
		}
		payload := map[string]any{
			"name": server.Name, "host": server.Host, "port": server.Port,
			"username": username, "password": server.Password, "ssl": ssl,
			"priority": server.Priority, "connections": server.Connections, "enable": enable,
		}
		var match map[string]any
		for _, candidate := range existing {
			if stringFromAny(candidate["name"]) == server.Name || stringFromAny(candidate["host"]) == server.Host {
				match = candidate
				break
			}
		}
		extra := map[string]any{"section": "servers"}
		if match != nil {
			if section, ok := match["section"]; ok && stringFromAny(section) != "" {
				extra["keyword"] = stringFromAny(section)
			}
		} else {
			extra["name"] = "create"
		}
		for key, value := range payload {
			extra[key] = value
		}
		if _, err := p.call(ctx, "config", extra); err != nil {
			return err
		}
	}
	return nil
}

var _ Adapter = (*SabnzbdAdapter)(nil)
var _ Prioritizer = (*SabnzbdAdapter)(nil)
var _ QueueMover = (*SabnzbdAdapter)(nil)
var _ PauseAllResumer = (*SabnzbdAdapter)(nil)
var _ ServerManager = (*SabnzbdAdapter)(nil)
