package downloads

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
)

var nzbgetStateMap = map[string]State{
	"QUEUED": StateQueued, "PAUSED": StatePaused, "DOWNLOADING": StateDownloading,
	"FETCHING": StateDownloading, "PP_QUEUED": StateMoving, "LOADING_PARS": StateMoving,
	"VERIFYING_SOURCES": StateMoving, "REPAIRING": StateMoving, "VERIFYING_REPAIRED": StateMoving,
	"RENAMING": StateMoving, "UNPACKING": StateMoving, "MOVING": StateMoving,
	"EXECUTING": StateMoving, "FAILURE": StateFailed, "DELETED": StateFailed,
	"SUCCESS": StateCompleted, "POSTPROCESSING": StateMoving,
}

// NzbgetOptions configures an NZBGet adapter.
type NzbgetOptions struct {
	ID       string
	Label    string
	URL      string
	Username string
	Password string
	Category string
}

// NzbgetAdapter talks to NZBGet's JSON-RPC endpoint.
type NzbgetAdapter struct {
	id       string
	label    string
	url      string
	username string
	password string
	category string
}

// NewNzbgetAdapter creates an NZBGet adapter.
func NewNzbgetAdapter(opts NzbgetOptions) *NzbgetAdapter {
	id := opts.ID
	if id == "" {
		id = "nzbget"
	}
	label := opts.Label
	if label == "" {
		label = "NZBGet"
	}
	return &NzbgetAdapter{id: id, label: label, url: strings.TrimRight(opts.URL, "/"), username: opts.Username, password: opts.Password, category: opts.Category}
}

func (p *NzbgetAdapter) ID() string      { return p.id }
func (p *NzbgetAdapter) Version() string { return "1.0.0" }
func (p *NzbgetAdapter) Label() string   { return p.label }
func (p *NzbgetAdapter) Kind() string    { return "usenet" }

func (p *NzbgetAdapter) base() string { return p.url + "/jsonrpc" }

func (p *NzbgetAdapter) rpc(ctx context.Context, method string, params []any) (json.RawMessage, error) {
	if params == nil {
		params = []any{}
	}
	encoded, err := json.Marshal(map[string]any{"version": "1.1", "method": method, "params": params})
	if err != nil {
		return nil, err
	}
	reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, p.base(), bytes.NewReader(encoded))
	if err != nil {
		return nil, err
	}
	req.Header.Set("content-type", "application/json")
	if p.username != "" {
		token := base64.StdEncoding.EncodeToString([]byte(p.username + ":" + p.password))
		req.Header.Set("authorization", "Basic "+token)
	}
	res, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, apierr.New("nzbget_error", fmt.Sprintf("NZBGet %s failed (%d)", method, res.StatusCode), http.StatusBadGateway, nil)
	}
	var payload struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, err
	}
	if payload.Error != nil {
		message := payload.Error.Message
		if message == "" {
			message = "request failed"
		}
		return nil, apierr.New("nzbget_error", "NZBGet: "+message, http.StatusBadGateway, nil)
	}
	return payload.Result, nil
}

func (p *NzbgetAdapter) Test(ctx context.Context) TestResult {
	raw, err := p.rpc(ctx, "version", nil)
	if err != nil {
		return TestResult{OK: false, Error: err.Error()}
	}
	var version string
	_ = json.Unmarshal(raw, &version)
	return TestResult{OK: true, Version: version}
}

func (p *NzbgetAdapter) DefaultSavePath(ctx context.Context) *string {
	raw, err := p.rpc(ctx, "status", nil)
	if err != nil {
		return nil
	}
	var status map[string]any
	if err := json.Unmarshal(raw, &status); err != nil {
		return nil
	}
	dir := stringFromAny(status["DownloadDir"])
	if dir == "" {
		return nil
	}
	return &dir
}

func (p *NzbgetAdapter) Add(ctx context.Context, request AddRequest) (AddResult, error) {
	isFile := request.Source.Type == "file"
	filename := "download.nzb"
	if request.Title != nil && *request.Title != "" {
		filename = *request.Title + ".nzb"
	}
	category := ""
	if request.Category != nil {
		category = *request.Category
	} else {
		category = p.category
	}
	priority := 0
	if request.Priority == "high" {
		priority = 1
	} else if request.Priority == "low" {
		priority = -1
	}
	params := map[string]any{
		"NZBFilename": filename,
		"Category":    category,
		"Priority":    priority,
		"AddPaused":   request.Paused,
	}
	if isFile {
		params["Content"] = base64.StdEncoding.EncodeToString(request.Source.Bytes)
	} else {
		params["URL"] = request.Source.Value
	}
	raw, err := p.rpc(ctx, "append", []any{params})
	if err != nil {
		return AddResult{}, err
	}
	var result any
	if err := json.Unmarshal(raw, &result); err != nil {
		return AddResult{}, err
	}
	id := ""
	switch value := result.(type) {
	case float64:
		if value != 0 {
			if value == math.Trunc(value) {
				id = fmt.Sprintf("%.0f", value)
			} else {
				id = formatNumber(value)
			}
		}
	case string:
		id = value
	}
	if id == "" {
		return AddResult{}, apierr.New("nzbget_add_failed", "NZBGet did not return an NZB id", http.StatusBadGateway, nil)
	}
	return AddResult{ID: id}, nil
}

type nzbGroup struct {
	NZBID        any     `json:"NZBID"`
	ID           any     `json:"ID"`
	NZBName      string  `json:"NZBName"`
	Category     string  `json:"Category"`
	FileSizeMB   any     `json:"FileSizeMB"`
	DownloadedMB any     `json:"DownloadedMB"`
	Status       string  `json:"Status"`
	DestDir      *string `json:"DestDir"`
}

func (p *NzbgetAdapter) mapGroup(item nzbGroup, fromHistory bool) Download {
	size := roundInt64(numberFromAny(item.FileSizeMB, 0) * 1024 * 1024)
	downloaded := roundInt64(numberFromAny(item.DownloadedMB, 0) * 1024 * 1024)
	if fromHistory {
		downloaded = size
	} else if downloaded > size {
		downloaded = size
	}
	state, ok := nzbgetStateMap[item.Status]
	if !ok {
		state = StateQueued
	}
	if fromHistory && item.Status == "SUCCESS" {
		state = StateCompleted
	}
	idValue := item.NZBID
	if idValue == nil {
		idValue = item.ID
	}
	id := ""
	if idValue != nil {
		id = stringFromAny(idValue)
	}
	progress := 0.0
	if size != 0 {
		progress = float64(downloaded) / float64(size)
	}
	download := Download{
		ID: id, Title: item.NZBName, Kind: "usenet", State: state,
		Size: size, Downloaded: downloaded, DownSpeed: 0, UpSpeed: 0, Progress: progress,
		SavePath: item.DestDir, ContentPath: item.DestDir,
	}
	if item.Category != "" {
		download.Category = stringPtr(item.Category)
	}
	if item.Status == "FAILURE" {
		download.Error = "NZBGet reported a failure"
	}
	return download
}

func (p *NzbgetAdapter) List(ctx context.Context) ([]Download, error) {
	queueRaw, err := p.rpc(ctx, "listgroups", nil)
	if err != nil {
		return nil, err
	}
	var queue struct {
		Groups []nzbGroup `json:"groups"`
	}
	if err := json.Unmarshal(queueRaw, &queue); err != nil {
		return nil, err
	}
	history := struct {
		History []nzbGroup `json:"history"`
	}{}
	if historyRaw, err := p.rpc(ctx, "history", []any{false}); err == nil {
		_ = json.Unmarshal(historyRaw, &history)
	}
	out := make([]Download, 0, len(queue.Groups)+len(history.History))
	for _, group := range queue.Groups {
		out = append(out, p.mapGroup(group, false))
	}
	for _, item := range history.History {
		out = append(out, p.mapGroup(item, true))
	}
	return out, nil
}

func (p *NzbgetAdapter) Get(ctx context.Context, id string) (*Download, error) {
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

func numericID(id string) int {
	value := 0
	_, _ = fmt.Sscanf(id, "%d", &value)
	return value
}

func (p *NzbgetAdapter) Pause(ctx context.Context, ids []string) error {
	numeric := make([]int, len(ids))
	for i, id := range ids {
		numeric[i] = numericID(id)
	}
	_, err := p.rpc(ctx, "editqueue", []any{"GroupPause", "", numeric})
	return err
}

func (p *NzbgetAdapter) Resume(ctx context.Context, ids []string) error {
	numeric := make([]int, len(ids))
	for i, id := range ids {
		numeric[i] = numericID(id)
	}
	_, err := p.rpc(ctx, "editqueue", []any{"GroupResume", "", numeric})
	return err
}

func (p *NzbgetAdapter) Remove(ctx context.Context, id string, deleteFiles bool) error {
	numeric := numericID(id)
	action := "GroupPark"
	if deleteFiles {
		action = "GroupDelete"
	}
	if _, err := p.rpc(ctx, "editqueue", []any{action, "", []int{numeric}}); err != nil {
		historyAction := "HistoryPark"
		if deleteFiles {
			historyAction = "HistoryDelete"
		}
		_, err = p.rpc(ctx, "editqueue", []any{historyAction, "", []int{numeric}})
		return err
	}
	return nil
}

func (p *NzbgetAdapter) PauseAll(ctx context.Context) error {
	_, err := p.rpc(ctx, "pausedownload", nil)
	return err
}

func (p *NzbgetAdapter) ResumeAll(ctx context.Context) error {
	_, err := p.rpc(ctx, "resumedownload", nil)
	return err
}

func (p *NzbgetAdapter) Limits(ctx context.Context) (*Limits, error) {
	raw, err := p.rpc(ctx, "status", nil)
	if err != nil {
		return nil, err
	}
	var status map[string]any
	if err := json.Unmarshal(raw, &status); err != nil {
		return nil, err
	}
	return &Limits{
		DownloadLimit: float64Ptr(numberFromAny(status["DownloadLimit"], 0) * 1024),
		UploadLimit:   float64Ptr(0),
	}, nil
}

func (p *NzbgetAdapter) SetLimits(ctx context.Context, limits *Limits) error {
	if limits == nil || limits.UploadLimit != nil && limits.DownloadLimit == nil {
		return nil
	}
	if limits.DownloadLimit == nil {
		return nil
	}
	_, err := p.rpc(ctx, "config", []any{map[string]any{"DownloadLimit": roundInt64(*limits.DownloadLimit / 1024)}})
	return err
}

func (p *NzbgetAdapter) Stats(ctx context.Context) (*Stats, error) {
	raw, err := p.rpc(ctx, "status", nil)
	if err != nil {
		return nil, err
	}
	var status map[string]any
	if err := json.Unmarshal(raw, &status); err != nil {
		return nil, err
	}
	stats := &Stats{
		DownSpeed: numberFromAny(status["DownloadRate"], 0) * 1024, UpSpeed: 0,
	}
	if value := numberFromAny(status["FreeDiskSpaceMB"], 0); value != 0 {
		stats.FreeSpaceBytes = int64Ptr(roundInt64(value * 1024 * 1024))
	}
	return stats, nil
}

var _ Adapter = (*NzbgetAdapter)(nil)
var _ PauseAllResumer = (*NzbgetAdapter)(nil)
