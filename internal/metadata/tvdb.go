package metadata

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/faaaaq/whydah/internal/httpclient"
)

const (
	tvdbBaseURL = "https://api4.thetvdb.com/v4"
	tvdbArtURL  = "https://artworks.thetvdb.com/banners"
)

// TVDBProvider is the TheTVDB metadata adapter, mirroring TvdbProvider.
type TVDBProvider struct {
	APIKey  string
	BaseURL string
	ArtBase string

	mu        sync.Mutex
	token     string
	expiresAt int64
}

// NewTVDBProvider creates a TVDB provider with production endpoints.
func NewTVDBProvider(apiKey string) *TVDBProvider {
	return &TVDBProvider{APIKey: apiKey, BaseURL: tvdbBaseURL, ArtBase: tvdbArtURL}
}

func (p *TVDBProvider) ID() string      { return "tvdb" }
func (p *TVDBProvider) Version() string { return "1.0.0" }
func (p *TVDBProvider) Label() string   { return "TheTVDB" }
func (p *TVDBProvider) DefaultPriority() int {
	return 20
}
func (p *TVDBProvider) Capabilities() []Capability {
	return []Capability{CapabilitySearch, CapabilitySeries, CapabilityEpisodes}
}

func (p *TVDBProvider) base() string {
	if p.BaseURL != "" {
		return strings.TrimRight(p.BaseURL, "/")
	}
	return tvdbBaseURL
}

func (p *TVDBProvider) artBase() string {
	if p.ArtBase != "" {
		return strings.TrimRight(p.ArtBase, "/")
	}
	return tvdbArtURL
}

func (p *TVDBProvider) auth(ctx context.Context) (string, error) {
	p.mu.Lock()
	if p.token != "" && p.expiresAt > time.Now().UnixMilli() {
		token := p.token
		p.mu.Unlock()
		return token, nil
	}
	p.mu.Unlock()
	res, err := httpclient.Request(ctx, p.base()+"/login", httpclient.Options{
		Method:  http.MethodPost,
		Body:    map[string]any{"apikey": p.APIKey},
		Timeout: 20 * time.Second,
		Expect:  "text",
	})
	if err != nil {
		return "", err
	}
	var data struct {
		Data struct {
			Token string `json:"token"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(res.Text), &data); err != nil {
		return "", err
	}
	p.mu.Lock()
	p.token = data.Data.Token
	p.expiresAt = time.Now().Add(20 * 24 * time.Hour).UnixMilli()
	p.mu.Unlock()
	return data.Data.Token, nil
}

func (p *TVDBProvider) get(ctx context.Context, path string, query url.Values, out any) error {
	token, err := p.auth(ctx)
	if err != nil {
		return err
	}
	res, err := httpclient.Request(ctx, p.base()+path, httpclient.Options{
		Headers: map[string]string{"authorization": "Bearer " + token},
		Query:   query,
		Timeout: 20 * time.Second,
		Expect:  "text",
	})
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal([]byte(res.Text), out)
}

type tvdbRemoteID struct {
	ID         string `json:"id"`
	Type       int    `json:"type"`
	SourceName string `json:"sourceName"`
}

type tvdbSeries struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	Slug     string `json:"slug"`
	Overview string `json:"overview"`
	Year     string `json:"year"`
	Image    string `json:"image"`
	Status   *struct {
		Name string `json:"name"`
	} `json:"status"`
	Genres []struct {
		Name string `json:"name"`
	} `json:"genres"`
	FirstAired     string         `json:"firstAired"`
	AverageRuntime *int           `json:"averageRuntime"`
	Score          *float64       `json:"score"`
	RemoteIDs      []tvdbRemoteID `json:"remoteIds"`
	Seasons        []struct {
		Number int `json:"number"`
		ID     int `json:"id"`
		Type   *struct {
			ID   int    `json:"id"`
			Name string `json:"name"`
		} `json:"type"`
	} `json:"seasons"`
	Artworks []struct {
		Image    string `json:"image"`
		Type     int    `json:"type"`
		Language string `json:"language"`
	} `json:"artworks"`
	Aliases []struct {
		Name     string `json:"name"`
		Language string `json:"language"`
	} `json:"aliases"`
}

func (p *TVDBProvider) Search(ctx context.Context, query string, kind Kind) ([]SearchResult, error) {
	typ := "series"
	if kind == KindMovie {
		typ = "movie"
	}
	var data struct {
		Data []struct {
			TvSeries []struct {
				ID       int    `json:"id"`
				Name     string `json:"name"`
				Year     string `json:"year"`
				Image    string `json:"image"`
				Overview string `json:"overview"`
			} `json:"tvSeries"`
		} `json:"data"`
	}
	path := "/search?type=" + typ + "&query=" + strings.ReplaceAll(url.QueryEscape(query), "+", "%20")
	if err := p.get(ctx, path, nil, &data); err != nil {
		return nil, err
	}
	out := []SearchResult{}
	for _, group := range data.Data {
		for _, s := range group.TvSeries {
			result := SearchResult{
				Provider: p.ID(),
				IDs:      ExternalIds{Tvdb: s.ID},
				Title:    s.Name,
				Overview: s.Overview,
				Kind:     kind,
			}
			if s.Year != "" {
				if year, err := strconv.Atoi(s.Year); err == nil {
					result.Year = &year
				}
			}
			if s.Image != "" {
				result.Poster = p.artURL(s.Image)
			}
			out = append(out, result)
		}
	}
	return out, nil
}

func (p *TVDBProvider) GetMovie(ctx context.Context, ids ExternalIds) (*MetadataItem, error) {
	return nil, nil
}

func (p *TVDBProvider) artURL(image string) string {
	if strings.HasPrefix(image, "http") {
		return image
	}
	return p.artBase() + image
}

func (p *TVDBProvider) GetSeries(ctx context.Context, ids ExternalIds) (*MetadataItem, error) {
	if ids.Tvdb == 0 {
		return nil, nil
	}
	var data struct {
		Data tvdbSeries `json:"data"`
	}
	params := url.Values{}
	params.Set("meta", "translations")
	if err := p.get(ctx, "/series/"+strconv.Itoa(ids.Tvdb)+"/extended", params, &data); err != nil {
		return nil, err
	}
	s := data.Data
	item := &MetadataItem{
		Provider:        p.ID(),
		Kind:            KindSeries,
		IDs:             ExternalIds{Tvdb: s.ID},
		Title:           s.Name,
		SortTitle:       normalizeSortTitle(s.Name),
		AlternateTitles: make([]AlternateTitle, 0, len(s.Aliases)),
		Overview:        s.Overview,
		RuntimeMinutes:  s.AverageRuntime,
		Genres:          make([]string, 0, len(s.Genres)),
		Rating:          s.Score,
		FirstAirDate:    s.FirstAired,
		Images:          make([]ImageRef, 0),
	}
	if s.Year != "" {
		if year, err := strconv.Atoi(s.Year); err == nil {
			item.Year = &year
		}
	}
	if s.Status != nil {
		item.Status = s.Status.Name
	}
	for _, remote := range s.RemoteIDs {
		source := strings.ToLower(remote.SourceName)
		switch source {
		case "imdb":
			item.IDs.Imdb = remote.ID
		case "anidb":
			if value, err := strconv.Atoi(remote.ID); err == nil {
				item.IDs.Anidb = value
			}
		}
	}
	for _, alias := range s.Aliases {
		item.AlternateTitles = append(item.AlternateTitles, AlternateTitle{Title: alias.Name, Language: alias.Language})
	}
	for _, genre := range s.Genres {
		item.Genres = append(item.Genres, genre.Name)
	}
	seasons := 0
	for _, season := range s.Seasons {
		if season.Type != nil && season.Type.ID == 1 {
			seasons++
		}
	}
	item.Seasons = &seasons
	if s.Image != "" {
		item.Images = append(item.Images, ImageRef{URL: p.artURL(s.Image), Type: "poster"})
	}
	artworkCount := 0
	for _, artwork := range s.Artworks {
		if artwork.Type != 3 && artwork.Type != 2 {
			continue
		}
		if artworkCount >= 4 {
			break
		}
		artworkCount++
		kind := "poster"
		if artwork.Type == 3 {
			kind = "fanart"
		}
		item.Images = append(item.Images, ImageRef{URL: p.artURL(artwork.Image), Type: kind, Language: artwork.Language})
	}
	return item, nil
}

func (p *TVDBProvider) GetEpisodes(ctx context.Context, ids ExternalIds, season int) ([]EpisodeMetadata, error) {
	if ids.Tvdb == 0 {
		return []EpisodeMetadata{}, nil
	}
	var data struct {
		Data struct {
			Episodes []struct {
				ID             int    `json:"id"`
				Number         int    `json:"number"`
				SeasonNumber   int    `json:"seasonNumber"`
				Name           string `json:"name"`
				Overview       string `json:"overview"`
				Aired          string `json:"aired"`
				Runtime        *int   `json:"runtime"`
				AbsoluteNumber *int   `json:"absoluteNumber"`
				Image          string `json:"image"`
			} `json:"episodes"`
		} `json:"data"`
	}
	params := url.Values{}
	params.Set("season", strconv.Itoa(season))
	if err := p.get(ctx, "/series/"+strconv.Itoa(ids.Tvdb)+"/episodes/default", params, &data); err != nil {
		return nil, err
	}
	out := []EpisodeMetadata{}
	for _, e := range data.Data.Episodes {
		if e.SeasonNumber != season {
			continue
		}
		ep := EpisodeMetadata{
			Provider:       p.ID(),
			IDs:            ExternalIds{Tvdb: e.ID},
			Season:         e.SeasonNumber,
			Episode:        e.Number,
			Absolute:       e.AbsoluteNumber,
			Title:          e.Name,
			Overview:       e.Overview,
			AirDate:        e.Aired,
			RuntimeMinutes: e.Runtime,
			Images:         make([]ImageRef, 0),
		}
		if e.Image != "" {
			ep.Images = append(ep.Images, ImageRef{URL: p.artBase() + e.Image, Type: "thumb"})
		}
		out = append(out, ep)
	}
	return out, nil
}
