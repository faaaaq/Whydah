package downloads

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
)

var transmissionStateMap = map[int]State{
	0: StatePaused, 1: StateQueued, 2: StateDownloading, 3: StateQueued, 4: StateDownloading, 5: StateSeeding, 6: StateSeeding,
}

// TransmissionOptions configures a Transmission adapter.
type TransmissionOptions struct {
	ID       string
	Label    string
	URL      string
	Username string
	Password string
}

// TransmissionAdapter talks to Transmission's JSON-RPC endpoint.
type TransmissionAdapter struct {
	id        string
	label     string
	url       string
	username  string
	password  string
	mu        sync.Mutex
	sessionID string
}

// NewTransmissionAdapter creates a Transmission adapter.
func NewTransmissionAdapter(opts TransmissionOptions) *TransmissionAdapter {
	id := opts.ID
	if id == "" {
		id = "transmission"
	}
	label := opts.Label
	if label == "" {
		label = "Transmission"
	}
	return &TransmissionAdapter{id: id, label: label, url: strings.TrimRight(opts.URL, "/"), username: opts.Username, password: opts.Password}
}

func (p *TransmissionAdapter) ID() string      { return p.id }
func (p *TransmissionAdapter) Version() string { return "1.0.0" }
func (p *TransmissionAdapter) Label() string   { return p.label }
func (p *TransmissionAdapter) Kind() string    { return "torrent" }

func (p *TransmissionAdapter) base() string { return p.url + "/transmission/rpc" }

func (p *TransmissionAdapter) authHeader() map[string]string {
	if p.username == "" {
		return nil
	}
	token := base64.StdEncoding.EncodeToString([]byte(p.username + ":" + p.password))
	return map[string]string{"authorization": "Basic " + token}
}

func (p *TransmissionAdapter) rpc(ctx context.Context, method string, args map[string]any) (json.RawMessage, error) {
	if args == nil {
		args = map[string]any{}
	}
	send := func() ([]byte, int, http.Header, error) {
		encoded, err := json.Marshal(map[string]any{"method": method, "arguments": args})
		if err != nil {
			return nil, 0, nil, err
		}
		reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, p.base(), bytes.NewReader(encoded))
		if err != nil {
			return nil, 0, nil, err
		}
		req.Header.Set("content-type", "application/json")
		for key, value := range p.authHeader() {
			req.Header.Set(key, value)
		}
		p.mu.Lock()
		sessionID := p.sessionID
		p.mu.Unlock()
		if sessionID != "" {
			req.Header.Set("x-transmission-session-id", sessionID)
		}
		res, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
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
	data, status, headers, err := send()
	if err != nil {
		return nil, err
	}
	if status == http.StatusConflict {
		p.mu.Lock()
		p.sessionID = headers.Get("x-transmission-session-id")
		p.mu.Unlock()
		data, status, _, err = send()
		if err != nil {
			return nil, err
		}
	}
	if status < 200 || status >= 300 {
		return nil, apierr.New("transmission_error", fmt.Sprintf("Transmission %s failed (%d)", method, status), http.StatusBadGateway, nil)
	}
	var payload struct {
		Result    string          `json:"result"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, err
	}
	if payload.Result != "success" {
		return nil, apierr.New("transmission_error", "Transmission: "+payload.Result, http.StatusBadGateway, nil)
	}
	if len(payload.Arguments) == 0 || string(payload.Arguments) == "null" {
		return json.RawMessage("{}"), nil
	}
	return payload.Arguments, nil
}

func (p *TransmissionAdapter) Test(ctx context.Context) TestResult {
	raw, err := p.rpc(ctx, "session-get", nil)
	if err != nil {
		return TestResult{OK: false, Error: err.Error()}
	}
	var data struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return TestResult{OK: false, Error: err.Error()}
	}
	return TestResult{OK: true, Version: data.Version}
}

func (p *TransmissionAdapter) DefaultSavePath(ctx context.Context) *string {
	raw, err := p.rpc(ctx, "session-get", nil)
	if err != nil {
		return nil
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil
	}
	dir := stringFromAny(data["download-dir"])
	if dir == "" {
		return nil
	}
	return &dir
}

func (p *TransmissionAdapter) Add(ctx context.Context, request AddRequest) (AddResult, error) {
	args := map[string]any{}
	if isTruthyString(request.SavePath) {
		args["download-dir"] = *request.SavePath
	}
	if request.Paused {
		args["paused"] = true
	}
	if request.Source.Type == "file" {
		args["metainfo"] = base64.StdEncoding.EncodeToString(request.Source.Bytes)
	} else {
		args["filename"] = request.Source.Value
	}
	raw, err := p.rpc(ctx, "torrent-add", args)
	if err != nil {
		return AddResult{}, err
	}
	var data struct {
		TorrentAdded *struct {
			HashString string `json:"hashString"`
		} `json:"torrent-added"`
		TorrentDuplicate *struct {
			HashString string `json:"hashString"`
		} `json:"torrent-duplicate"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return AddResult{}, err
	}
	added := data.TorrentAdded
	if added == nil {
		added = data.TorrentDuplicate
	}
	if added == nil {
		return AddResult{}, apierr.New("transmission_add_failed", "Transmission did not add the torrent", http.StatusBadGateway, nil)
	}
	return AddResult{ID: added.HashString}, nil
}

var transmissionFields = []string{
	"id", "hashString", "name", "status", "totalSize", "percentDone", "rateDownload", "rateUpload",
	"uploadRatio", "eta", "downloadDir", "error", "errorString", "isPrivate", "secondsSeeding",
	"peersConnected", "peersSendingToUs", "peersGettingFromUs", "trackerStats",
}

type transmissionTrackerStat struct {
	Host                  string  `json:"host"`
	Announce              string  `json:"announce"`
	LastAnnounceSucceeded bool    `json:"lastAnnounceSucceeded"`
	LastAnnounceResult    *string `json:"lastAnnounceResult"`
	SeederCount           *int    `json:"seederCount"`
	LeecherCount          *int    `json:"leecherCount"`
}

type transmissionTorrent struct {
	ID                 int                       `json:"id"`
	HashString         string                    `json:"hashString"`
	Name               string                    `json:"name"`
	Status             int                       `json:"status"`
	TotalSize          int64                     `json:"totalSize"`
	PercentDone        float64                   `json:"percentDone"`
	RateDownload       int64                     `json:"rateDownload"`
	RateUpload         int64                     `json:"rateUpload"`
	UploadRatio        float64                   `json:"uploadRatio"`
	ETA                int64                     `json:"eta"`
	DownloadDir        string                    `json:"downloadDir"`
	Error              int                       `json:"error"`
	ErrorString        string                    `json:"errorString"`
	IsPrivate          *bool                     `json:"isPrivate"`
	SecondsSeeding     *int64                    `json:"secondsSeeding"`
	PeersConnected     *int                      `json:"peersConnected"`
	PeersSendingToUs   *int                      `json:"peersSendingToUs"`
	PeersGettingFromUs *int                      `json:"peersGettingFromUs"`
	TrackerStats       []transmissionTrackerStat `json:"trackerStats"`
}

func (p *TransmissionAdapter) mapTorrent(torrent transmissionTorrent) Download {
	state, ok := transmissionStateMap[torrent.Status]
	if !ok {
		state = StateQueued
	}
	if torrent.Status == 0 && torrent.PercentDone >= 1 {
		state = StateSeeding
	}
	if torrent.Error != 0 {
		state = StateFailed
	}
	ratio := torrent.UploadRatio
	download := Download{
		ID: torrent.HashString, Title: torrent.Name, Kind: "torrent", State: state,
		Size: torrent.TotalSize, Downloaded: roundInt64(float64(torrent.TotalSize) * torrent.PercentDone),
		Ratio: &ratio, DownSpeed: torrent.RateDownload, UpSpeed: torrent.RateUpload,
		Progress: torrent.PercentDone, SavePath: stringPtr(torrent.DownloadDir), ContentPath: stringPtr(torrent.DownloadDir),
		SeedingTimeSeconds: torrent.SecondsSeeding, IsPrivate: torrent.IsPrivate,
		Seeds: torrent.PeersSendingToUs, Leechers: torrent.PeersGettingFromUs,
	}
	if torrent.ETA > 0 {
		download.ETA = int64Ptr(torrent.ETA)
	}
	trackers := make([]TrackerInfo, 0, len(torrent.TrackerStats))
	for _, tracker := range torrent.TrackerStats {
		status := "error"
		if tracker.LastAnnounceSucceeded {
			status = "working"
		}
		trackers = append(trackers, TrackerInfo{
			URL: tracker.Announce, Status: status, Message: tracker.LastAnnounceResult,
			Seeds: tracker.SeederCount, Peers: tracker.LeecherCount,
		})
	}
	download.Trackers = &trackers
	if torrent.ErrorString != "" {
		download.Error = torrent.ErrorString
	}
	return download
}

func (p *TransmissionAdapter) List(ctx context.Context) ([]Download, error) {
	raw, err := p.rpc(ctx, "torrent-get", map[string]any{"fields": transmissionFields})
	if err != nil {
		return nil, err
	}
	var data struct {
		Torrents []transmissionTorrent `json:"torrents"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, err
	}
	out := make([]Download, 0, len(data.Torrents))
	for _, torrent := range data.Torrents {
		out = append(out, p.mapTorrent(torrent))
	}
	return out, nil
}

func (p *TransmissionAdapter) Get(ctx context.Context, id string) (*Download, error) {
	raw, err := p.rpc(ctx, "torrent-get", map[string]any{"ids": []string{id}, "fields": transmissionFields})
	if err != nil {
		return nil, err
	}
	var data struct {
		Torrents []transmissionTorrent `json:"torrents"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, err
	}
	if len(data.Torrents) == 0 {
		return nil, nil
	}
	mapped := p.mapTorrent(data.Torrents[0])
	return &mapped, nil
}

func (p *TransmissionAdapter) Pause(ctx context.Context, ids []string) error {
	_, err := p.rpc(ctx, "torrent-stop", map[string]any{"ids": ids})
	return err
}

func (p *TransmissionAdapter) Resume(ctx context.Context, ids []string) error {
	_, err := p.rpc(ctx, "torrent-start", map[string]any{"ids": ids})
	return err
}

func (p *TransmissionAdapter) Remove(ctx context.Context, id string, deleteFiles bool) error {
	_, err := p.rpc(ctx, "torrent-remove", map[string]any{"ids": []string{id}, "delete-local-data": deleteFiles})
	return err
}

func (p *TransmissionAdapter) Recheck(ctx context.Context, ids []string) error {
	_, err := p.rpc(ctx, "torrent-verify", map[string]any{"ids": ids})
	return err
}

func (p *TransmissionAdapter) Reannounce(ctx context.Context, ids []string) error {
	_, err := p.rpc(ctx, "torrent-reannounce", map[string]any{"ids": ids})
	return err
}

func (p *TransmissionAdapter) SetLocation(ctx context.Context, ids []string, path string) error {
	_, err := p.rpc(ctx, "torrent-set-location", map[string]any{"ids": ids, "location": path, "move": true})
	return err
}

func (p *TransmissionAdapter) Limits(ctx context.Context) (*Limits, error) {
	raw, err := p.rpc(ctx, "session-get", nil)
	if err != nil {
		return nil, err
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, err
	}
	downloadLimit := 0.0
	if jsTruthy(data["speed-limit-down-enabled"]) {
		downloadLimit = numberFromAny(data["speed-limit-down"], 0) * 1024
	}
	uploadLimit := 0.0
	if jsTruthy(data["speed-limit-up-enabled"]) {
		uploadLimit = numberFromAny(data["speed-limit-up"], 0) * 1024
	}
	return &Limits{
		DownloadLimit:   float64Ptr(downloadLimit),
		UploadLimit:     float64Ptr(uploadLimit),
		AltSpeedEnabled: boolPtr(jsTruthy(data["alt-speed-enabled"])),
	}, nil
}

func (p *TransmissionAdapter) SetLimits(ctx context.Context, limits *Limits) error {
	if limits == nil {
		return nil
	}
	args := map[string]any{}
	if limits.DownloadLimit != nil {
		args["speed-limit-down-enabled"] = *limits.DownloadLimit > 0
		args["speed-limit-down"] = roundInt64(*limits.DownloadLimit / 1024)
	}
	if limits.UploadLimit != nil {
		args["speed-limit-up-enabled"] = *limits.UploadLimit > 0
		args["speed-limit-up"] = roundInt64(*limits.UploadLimit / 1024)
	}
	if len(args) == 0 {
		return nil
	}
	_, err := p.rpc(ctx, "session-set", args)
	return err
}

func (p *TransmissionAdapter) Stats(ctx context.Context) (*Stats, error) {
	raw, err := p.rpc(ctx, "session-stats", nil)
	if err != nil {
		return nil, err
	}
	var data struct {
		TorrentCount       int64   `json:"torrentCount"`
		ActiveTorrentCount int64   `json:"activeTorrentCount"`
		DownloadSpeed      float64 `json:"downloadSpeed"`
		UploadSpeed        float64 `json:"uploadSpeed"`
		PausedTorrentCount int64   `json:"pausedTorrentCount"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, err
	}
	queued := data.TorrentCount - data.ActiveTorrentCount - data.PausedTorrentCount
	if queued < 0 {
		queued = 0
	}
	return &Stats{
		DownSpeed: data.DownloadSpeed, UpSpeed: data.UploadSpeed,
		ActiveDownloads: int(data.ActiveTorrentCount), Queued: int(queued), Seeding: 0, Paused: int(data.PausedTorrentCount),
	}, nil
}

var _ Adapter = (*TransmissionAdapter)(nil)
var _ Rechecker = (*TransmissionAdapter)(nil)
var _ Reannouncer = (*TransmissionAdapter)(nil)
var _ LocationSetter = (*TransmissionAdapter)(nil)
