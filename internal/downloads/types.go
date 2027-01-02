// Package downloads ports packages/core/src/downloads: the qBittorrent,
// Transmission, SABnzbd and NZBGet adapters plus the shared download types.
package downloads

import "context"

// State is a download state.
type State string

// Download states.
const (
	StateQueued      State = "queued"
	StateDownloading State = "downloading"
	StateStalled     State = "stalled"
	StatePaused      State = "paused"
	StateSeeding     State = "seeding"
	StateCompleted   State = "completed"
	StateMoving      State = "moving"
	StateImporting   State = "importing"
	StateFailed      State = "failed"
	StateMissing     State = "missing"
)

// FileInfo describes one file inside a download.
type FileInfo struct {
	Name     string  `json:"name"`
	Size     int64   `json:"size"`
	Progress float64 `json:"progress"`
	Priority string  `json:"priority"`
}

// TrackerInfo describes one tracker.
type TrackerInfo struct {
	URL     string  `json:"url"`
	Status  string  `json:"status"`
	Message *string `json:"message,omitempty"`
	Peers   *int    `json:"peers,omitempty"`
	Seeds   *int    `json:"seeds,omitempty"`
	Tier    *int    `json:"tier,omitempty"`
}

// PeerInfo describes one peer.
type PeerInfo struct {
	IP        string  `json:"ip"`
	Client    string  `json:"client"`
	Progress  float64 `json:"progress"`
	DownSpeed int64   `json:"downSpeed"`
	UpSpeed   int64   `json:"upSpeed"`
	Flags     *string `json:"flags,omitempty"`
	Country   *string `json:"country,omitempty"`
}

// Download is the normalized EngineDownload view.
type Download struct {
	ID                 string         `json:"id"`
	Title              string         `json:"title"`
	Kind               string         `json:"kind"`
	State              State          `json:"state"`
	Size               int64          `json:"size"`
	Downloaded         int64          `json:"downloaded"`
	Uploaded           *int64         `json:"uploaded,omitempty"`
	Ratio              *float64       `json:"ratio,omitempty"`
	DownSpeed          int64          `json:"downSpeed"`
	UpSpeed            int64          `json:"upSpeed"`
	ETA                *int64         `json:"eta,omitempty"`
	Progress           float64        `json:"progress"`
	Category           *string        `json:"category,omitempty"`
	Tags               *[]string      `json:"tags,omitempty"`
	SavePath           *string        `json:"savePath,omitempty"`
	ContentPath        *string        `json:"contentPath,omitempty"`
	QueuePosition      *int           `json:"queuePosition,omitempty"`
	SeedingTimeSeconds *int64         `json:"seedingTimeSeconds,omitempty"`
	IsPrivate          *bool          `json:"isPrivate,omitempty"`
	IsPublic           *bool          `json:"isPublic,omitempty"`
	TrackerPrivacy     string         `json:"trackerPrivacy,omitempty"`
	Seeds              *int           `json:"seeds,omitempty"`
	Leechers           *int           `json:"leechers,omitempty"`
	TrackerURL         string         `json:"trackerUrl,omitempty"`
	Trackers           *[]TrackerInfo `json:"trackers,omitempty"`
	Files              *[]FileInfo    `json:"files,omitempty"`
	Peers              *[]PeerInfo    `json:"peers,omitempty"`
	Error              string         `json:"error,omitempty"`
	CompletedAt        *int64         `json:"completedAt,omitempty"`
	AddedAt            *int64         `json:"addedAt,omitempty"`
}

// AddSource is the magnet/URL/file payload of an add request.
type AddSource struct {
	Type  string
	Value string
	Bytes []byte
}

// AddRequest asks a client to add a torrent or NZB.
type AddRequest struct {
	Kind       string
	Source     AddSource
	Title      *string
	Category   *string
	Tags       []string
	SavePath   *string
	Paused     bool
	Sequential bool
	Priority   string
}

// AddResult is the client id of an added download.
type AddResult struct {
	ID string `json:"id"`
}

// Limits mirrors EngineLimits, with pointers so partial updates and sparse
// per-adapter responses are distinguishable.
type Limits struct {
	DownloadLimit              *float64 `json:"downloadLimit,omitempty"`
	UploadLimit                *float64 `json:"uploadLimit,omitempty"`
	AlternativeLimit           *float64 `json:"alternativeLimit,omitempty"`
	AltSpeedEnabled            *bool    `json:"altSpeedEnabled,omitempty"`
	QueueingEnabled            *bool    `json:"queueingEnabled,omitempty"`
	MaxActiveDownloads         *float64 `json:"maxActiveDownloads,omitempty"`
	MaxActiveUploads           *float64 `json:"maxActiveUploads,omitempty"`
	MaxActiveTorrents          *float64 `json:"maxActiveTorrents,omitempty"`
	MaxActiveCheckingTorrents  *float64 `json:"maxActiveCheckingTorrents,omitempty"`
	DontCountSlowTorrents      *bool    `json:"dontCountSlowTorrents,omitempty"`
	SlowTorrentDlRateThreshold *float64 `json:"slowTorrentDlRateThreshold,omitempty"`
	SlowTorrentUpRateThreshold *float64 `json:"slowTorrentUpRateThreshold,omitempty"`
	MaxConnections             *float64 `json:"maxConnections,omitempty"`
	MaxConnectionsPerTorrent   *float64 `json:"maxConnectionsPerTorrent,omitempty"`
	MaxUploads                 *float64 `json:"maxUploads,omitempty"`
	MaxUploadsPerTorrent       *float64 `json:"maxUploadsPerTorrent,omitempty"`
	ListenPort                 *float64 `json:"listenPort,omitempty"`
}

// Stats mirrors EngineStats.
type Stats struct {
	DownSpeed       float64 `json:"downSpeed"`
	UpSpeed         float64 `json:"upSpeed"`
	ActiveDownloads int     `json:"activeDownloads"`
	Queued          int     `json:"queued"`
	Seeding         int     `json:"seeding"`
	Paused          int     `json:"paused"`
	FreeSpaceBytes  *int64  `json:"freeSpaceBytes,omitempty"`
}

// UsenetServerConfig is one Usenet server entry.
type UsenetServerConfig struct {
	Host        string  `json:"host"`
	Port        float64 `json:"port"`
	Username    *string `json:"username,omitempty"`
	Password    string  `json:"password,omitempty"`
	SSL         bool    `json:"ssl"`
	Priority    float64 `json:"priority"`
	Connections float64 `json:"connections"`
	Enabled     bool    `json:"enabled"`
	Name        string  `json:"name"`
}

// TestResult is the health check result returned by adapters.
type TestResult struct {
	OK      bool   `json:"ok"`
	Version string `json:"version,omitempty"`
	Error   string `json:"error,omitempty"`
}

// CategoryResult is the result of ensuring a qBittorrent category.
type CategoryResult struct {
	Created bool   `json:"created"`
	Error   string `json:"error,omitempty"`
}

// Adapter is a download client adapter. Optional methods are discovered via
// the smaller interfaces below, mirroring Node's duck-typed dispatch.
type Adapter interface {
	ID() string
	Version() string
	Label() string
	Kind() string
	Test(ctx context.Context) TestResult
	DefaultSavePath(ctx context.Context) *string
	Add(ctx context.Context, request AddRequest) (AddResult, error)
	List(ctx context.Context) ([]Download, error)
	Get(ctx context.Context, id string) (*Download, error)
	Pause(ctx context.Context, ids []string) error
	Resume(ctx context.Context, ids []string) error
	Remove(ctx context.Context, id string, deleteFiles bool) error
	Limits(ctx context.Context) (*Limits, error)
	SetLimits(ctx context.Context, limits *Limits) error
	Stats(ctx context.Context) (*Stats, error)
}

// Rechecker supports torrent recheck.
type Rechecker interface {
	Recheck(ctx context.Context, ids []string) error
}

// Reannouncer supports tracker reannounce.
type Reannouncer interface {
	Reannounce(ctx context.Context, ids []string) error
}

// Prioritizer supports setting queue priority.
type Prioritizer interface {
	SetPriority(ctx context.Context, ids []string, priority string) error
}

// SequentialSetter supports sequential download toggling.
type SequentialSetter interface {
	SetSequential(ctx context.Context, id string, sequential bool) error
}

// QueueMover supports queue position changes.
type QueueMover interface {
	MoveQueue(ctx context.Context, id string, position string) error
}

// DetailsProvider returns files/trackers/peers for one download.
type DetailsProvider interface {
	Details(ctx context.Context, id string) (map[string]any, error)
}

// CategoryEnsurer supports qBittorrent category creation.
type CategoryEnsurer interface {
	EnsureCategory(ctx context.Context, category string) CategoryResult
	SetCategory(ctx context.Context, ids []string, category string) error
}

// PauseAllResumer supports pausing/resuming every download.
type PauseAllResumer interface {
	PauseAll(ctx context.Context) error
	ResumeAll(ctx context.Context) error
}

// ServerManager supports Usenet server listing/updating.
type ServerManager interface {
	Servers(ctx context.Context) ([]UsenetServerConfig, error)
	SetServers(ctx context.Context, servers []UsenetServerConfig) error
}

// TagsSetter supports qBittorrent tags.
type TagsSetter interface {
	SetTags(ctx context.Context, ids []string, tags []string) error
}

// LocationSetter supports moving downloads.
type LocationSetter interface {
	SetLocation(ctx context.Context, ids []string, path string) error
}

// TrackersProvider returns tracker details.
type TrackersProvider interface {
	Trackers(ctx context.Context, id string) ([]TrackerInfo, error)
}
