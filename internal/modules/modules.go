// Package modules ports the Node module manifest and resolution rules used at
// startup and during first-run setup.
package modules

import "strings"

// ID identifies a Whydah module.
type ID string

// Module identifiers.
const (
	Core            ID = "core"
	EmbeddedEngines ID = "embedded-engines"
	VPN             ID = "vpn"
	Anime           ID = "anime"
	Playback        ID = "playback"
	Requests        ID = "requests"
	Subtitles       ID = "subtitles"
	Music           ID = "music"
	MusicServer     ID = "music-server"
)

// Kind classifies a module.
type Kind string

// Module kinds.
const (
	KindCore       Kind = "core"
	KindFeature    Kind = "feature"
	KindDeployment Kind = "deployment"
)

// Manifest describes a module.
type Manifest struct {
	ID             ID
	Name           string
	Description    string
	Kind           Kind
	DependsOn      []ID
	DefaultEnabled bool
}

// Manifest is the canonical module list.
var Manifests = []Manifest{
	{Core, "Core", "Libraries, metadata, indexers, search, announcements, download clients and imports.", KindCore, nil, true},
	{EmbeddedEngines, "Embedded download engines", "Runs qBittorrent and SABnzbd inside the Whydah container. Without this, connect to existing clients.", KindDeployment, []ID{Core}, true},
	{VPN, "Embedded VPN", "WireGuard tunnel and killswitch for the embedded download engines.", KindDeployment, []ID{Core, EmbeddedEngines}, true},
	{Anime, "Anime", "Anime library, absolute numbering, and English dub / dual-audio acquisition policy.", KindFeature, []ID{Core}, true},
	{Playback, "Playback tracking", "Media-server watch history, live sessions, statistics, watched-state sync and delete-after-watch timers.", KindFeature, []ID{Core}, true},
	{Requests, "Requests", "Non-admin request intake and approval, request lists, watched-request cleanup and request notifications.", KindFeature, []ID{Core}, true},
	{Subtitles, "Subtitles", "Automatic subtitle downloading from providers like OpenSubtitles.", KindFeature, []ID{Core}, false},
	{Music, "Music", "Music catalog, library scanning and import, Tidal/YouTube acquisition, tagging, playback and quality profiles.", KindFeature, []ID{Core}, false},
	{MusicServer, "Music server (Subsonic)", "Subsonic-compatible API for existing music clients, served on the same port at /rest/*.", KindFeature, []ID{Core, Music}, false},
}

// Availability mirrors moduleAvailability(env).
func Availability(env map[string]string) map[ID]bool {
	return map[ID]bool{
		Core:            true,
		EmbeddedEngines: env["WHYDAH_EMBEDDED_ENGINES"] == "1",
		VPN:             env["WHYDAH_VPN_EMBEDDED"] == "1" && env["WHYDAH_VPN_CONTROL_URL"] != "" && env["WHYDAH_VPN_CONTROL_TOKEN"] != "",
		Anime:           true,
		Playback:        true,
		Requests:        true,
		Subtitles:       true,
		Music:           true,
		MusicServer:     true,
	}
}

// State is the resolved state of one module.
type State struct {
	ID          ID      `json:"id"`
	Name        string  `json:"name"`
	Description string  `json:"description"`
	Kind        Kind    `json:"kind"`
	DependsOn   []ID    `json:"dependsOn"`
	Available   bool    `json:"available"`
	Enabled     bool    `json:"enabled"`
	Reason      *string `json:"reason"`
}

// ResolutionInput configures Resolve.
type ResolutionInput struct {
	Available    map[ID]bool
	Requested    string
	BaseDefaults bool
	Overrides    map[string]bool
}

// Registry is a resolved module set.
type Registry struct {
	byID      map[ID]State
	requested map[string]bool
}

func parseRequested(value string) map[string]bool {
	raw := strings.ToLower(strings.TrimSpace(value))
	if raw == "" || raw == "all" || raw == "base" {
		return nil
	}
	if raw == "core" {
		return map[string]bool{"core": true}
	}
	out := map[string]bool{}
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if part == "base" {
			part = "core"
		}
		out[part] = true
	}
	return out
}

// Resolve computes all module states.
func Resolve(input ResolutionInput) *Registry {
	requested := parseRequested(input.Requested)
	overrides := input.Overrides
	memo := map[ID]State{}
	var resolveOne func(manifest Manifest, stack map[ID]bool) State
	resolveOne = func(manifest Manifest, stack map[ID]bool) State {
		if existing, ok := memo[manifest.ID]; ok {
			return existing
		}
		available := manifest.ID == Core
		if input.Available != nil {
			if value, ok := input.Available[manifest.ID]; ok {
				available = value
			} else {
				available = manifest.ID == Core
			}
		}
		enabled := available
		var reason *string
		setReason := func(value string) { reason = &value }
		if !available {
			enabled = false
			setReason("Not included in this deployment")
		} else if manifest.Kind == KindCore {
			enabled = true
		} else if requested != nil && !requested[string(manifest.ID)] {
			enabled = false
			setReason("Not selected by WHYDAH_MODULES")
		} else {
			override, hasOverride := overrides[string(manifest.ID)]
			if !hasOverride {
				if requested != nil {
					enabled = true
				} else if input.BaseDefaults {
					enabled = false
					setReason("Opt-in in the base profile")
				} else {
					enabled = manifest.DefaultEnabled
				}
			} else {
				enabled = override
			}
		}
		if enabled && stack[manifest.ID] {
			enabled = false
			setReason("Dependency cycle")
		}
		if enabled {
			nextStack := make(map[ID]bool, len(stack)+1)
			for key := range stack {
				nextStack[key] = true
			}
			nextStack[manifest.ID] = true
			for _, dependency := range manifest.DependsOn {
				if dependency == Core {
					continue
				}
				var depManifest *Manifest
				for i := range Manifests {
					if Manifests[i].ID == dependency {
						depManifest = &Manifests[i]
						break
					}
				}
				if depManifest == nil {
					continue
				}
				dep := resolveOne(*depManifest, nextStack)
				if !dep.Enabled {
					enabled = false
					setReason("Requires " + dep.Name)
					break
				}
			}
		}
		dependsOn := make([]ID, 0, len(manifest.DependsOn))
		dependsOn = append(dependsOn, manifest.DependsOn...)
		state := State{
			ID: manifest.ID, Name: manifest.Name, Description: manifest.Description,
			Kind: manifest.Kind, DependsOn: dependsOn, Available: available, Enabled: enabled, Reason: reason,
		}
		memo[manifest.ID] = state
		return state
	}
	for _, manifest := range Manifests {
		resolveOne(manifest, map[ID]bool{})
	}
	return &Registry{byID: memo, requested: requested}
}

// All returns all module states in manifest order.
func (r *Registry) All() []State {
	out := make([]State, 0, len(Manifests))
	for _, manifest := range Manifests {
		out = append(out, r.byID[manifest.ID])
	}
	return out
}

// State returns one module state.
func (r *Registry) State(id string) (State, bool) {
	state, ok := r.byID[ID(id)]
	return state, ok
}

// IsEnabled reports whether a module is enabled.
func (r *Registry) IsEnabled(id string) bool {
	state, ok := r.byID[ID(id)]
	return ok && state.Enabled
}

// Enabled returns enabled modules in manifest order.
func (r *Registry) Enabled() []State {
	var out []State
	for _, state := range r.All() {
		if state.Enabled {
			out = append(out, state)
		}
	}
	return out
}

// IsRequested reports whether a module was allowed by WHYDAH_MODULES.
func (r *Registry) IsRequested(id string) bool {
	return r.requested == nil || r.requested[id]
}

// KindCapabilities describes library-kind features.
type KindCapabilities struct {
	Episodic          bool `json:"episodic"`
	MovieVersions     bool `json:"movieVersions"`
	AbsoluteNumbering bool `json:"absoluteNumbering"`
	AnimeAudioPolicy  bool `json:"animeAudioPolicy"`
}

// StatusFilter is a library status filter option.
type StatusFilter struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// KindDescriptor describes a library kind (movie/series/anime).
type KindDescriptor struct {
	ID            string           `json:"id"`
	Module        ID               `json:"module"`
	Route         string           `json:"route"`
	Label         string           `json:"label"`
	Noun          string           `json:"noun"`
	Singular      string           `json:"singular"`
	SearchNoun    string           `json:"searchNoun"`
	StatusFilters []StatusFilter   `json:"statusFilters"`
	Capabilities  KindCapabilities `json:"capabilities"`
}

// LibraryKinds is the canonical kind descriptor list.
var LibraryKinds = []KindDescriptor{
	{ID: "movie", Module: Core, Route: "movies", Label: "Movies", Noun: "movies", Singular: "Movie", SearchNoun: "movie",
		StatusFilters: []StatusFilter{{"all", "All"}, {"released", "Released"}, {"upcoming", "Not yet released"}},
		Capabilities:  KindCapabilities{Episodic: false, MovieVersions: true, AbsoluteNumbering: false, AnimeAudioPolicy: false}},
	{ID: "series", Module: Core, Route: "series", Label: "TV Shows", Noun: "TV shows", Singular: "TV Show", SearchNoun: "TV show",
		StatusFilters: []StatusFilter{{"all", "All"}, {"airing", "Airing & upcoming"}, {"completed", "Completed"}},
		Capabilities:  KindCapabilities{Episodic: true, MovieVersions: false, AbsoluteNumbering: false, AnimeAudioPolicy: false}},
	{ID: "anime", Module: Anime, Route: "anime", Label: "Anime", Noun: "anime", Singular: "Anime", SearchNoun: "anime",
		StatusFilters: []StatusFilter{{"all", "All"}, {"airing", "Airing & upcoming"}, {"completed", "Completed"}},
		Capabilities:  KindCapabilities{Episodic: true, MovieVersions: false, AbsoluteNumbering: true, AnimeAudioPolicy: true}},
}

// LibraryKindsForModules returns descriptors whose module is enabled.
func (r *Registry) LibraryKindsForModules() []KindDescriptor {
	var out []KindDescriptor
	for _, kind := range LibraryKinds {
		if r.IsEnabled(string(kind.Module)) {
			out = append(out, kind)
		}
	}
	if out == nil {
		out = []KindDescriptor{}
	}
	return out
}

// KindEnabled reports whether a library kind's module is enabled.
func (r *Registry) KindEnabled(kind string) bool {
	for _, descriptor := range LibraryKinds {
		if descriptor.ID == kind {
			return r.IsEnabled(string(descriptor.Module))
		}
	}
	return false
}
