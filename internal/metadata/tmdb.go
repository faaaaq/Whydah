package metadata

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/httpclient"
)

const (
	tmdbBaseURL      = "https://api.themoviedb.org/3"
	tmdbImageBaseURL = "https://image.tmdb.org/t/p"
)

// TMDBProvider is the TMDB metadata adapter, mirroring TmdbProvider.
type TMDBProvider struct {
	APIKey    string
	BaseURL   string
	ImageBase string
}

// NewTMDBProvider creates a TMDB provider with production endpoints.
func NewTMDBProvider(apiKey string) *TMDBProvider {
	return &TMDBProvider{APIKey: apiKey, BaseURL: tmdbBaseURL, ImageBase: tmdbImageBaseURL}
}

func (p *TMDBProvider) ID() string      { return "tmdb" }
func (p *TMDBProvider) Version() string { return "1.0.0" }
func (p *TMDBProvider) Label() string   { return "TMDB" }
func (p *TMDBProvider) DefaultPriority() int {
	return 10
}
func (p *TMDBProvider) Capabilities() []Capability {
	return []Capability{CapabilitySearch, CapabilityMovie, CapabilitySeries, CapabilityEpisodes, CapabilityTrending, CapabilityDiscover, CapabilityCredits, CapabilityPeople}
}

func (p *TMDBProvider) base() string {
	if p.BaseURL != "" {
		return strings.TrimRight(p.BaseURL, "/")
	}
	return tmdbBaseURL
}

func (p *TMDBProvider) imageBase() string {
	if p.ImageBase != "" {
		return strings.TrimRight(p.ImageBase, "/")
	}
	return tmdbImageBaseURL
}

func (p *TMDBProvider) get(ctx context.Context, path string, query url.Values, out any) error {
	if p.APIKey == "" {
		return apierr.New("tmdb_no_key", "TMDB API key is not configured", http.StatusBadRequest, nil)
	}
	isBearer := strings.HasPrefix(p.APIKey, "eyJ")
	params := url.Values{}
	if !isBearer {
		params.Set("api_key", p.APIKey)
	}
	params.Set("language", "en-US")
	for key, list := range query {
		params[key] = append([]string(nil), list...)
	}
	var headers map[string]string
	if isBearer {
		headers = map[string]string{"authorization": "Bearer " + p.APIKey}
	}
	res, err := httpclient.Request(ctx, p.base()+path, httpclient.Options{
		Headers: headers,
		Query:   params,
		Timeout: 20 * time.Second,
		Expect:  "text",
	})
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal([]byte(res.Text), out); err != nil {
		return err
	}
	return nil
}

type tmdbImageEntry struct {
	FilePath string  `json:"file_path"`
	Iso639   *string `json:"iso_639_1"`
	Width    *int    `json:"width"`
	Height   *int    `json:"height"`
}

type tmdbImages struct {
	Posters   []tmdbImageEntry `json:"posters"`
	Backdrops []tmdbImageEntry `json:"backdrops"`
}

type tmdbAlternativeTitles struct {
	Titles []struct {
		Title   string `json:"title"`
		Iso3166 string `json:"iso_3166_1"`
	} `json:"titles"`
	Results []struct {
		Title   string `json:"title"`
		Iso3166 string `json:"iso_3166_1"`
	} `json:"results"`
}

type tmdbMovie struct {
	ID            int     `json:"id"`
	ImdbID        *string `json:"imdb_id"`
	Title         string  `json:"title"`
	OriginalTitle string  `json:"original_title"`
	ReleaseDate   string  `json:"release_date"`
	Overview      string  `json:"overview"`
	Runtime       *int    `json:"runtime"`
	Status        string  `json:"status"`
	Genres        []struct {
		Name string `json:"name"`
	} `json:"genres"`
	ProductionCompanies []struct {
		Name string `json:"name"`
	} `json:"production_companies"`
	VoteAverage       *float64               `json:"vote_average"`
	VoteCount         *int                   `json:"vote_count"`
	PosterPath        *string                `json:"poster_path"`
	BackdropPath      *string                `json:"backdrop_path"`
	Images            *tmdbImages            `json:"images"`
	AlternativeTitles *tmdbAlternativeTitles `json:"alternative_titles"`
	ExternalIDs       *struct {
		ImdbID *string `json:"imdb_id"`
		TvdbID *int    `json:"tvdb_id"`
	} `json:"external_ids"`
	ReleaseDates        *tmdbReleaseDatesPayload `json:"release_dates"`
	Popularity          *float64                 `json:"popularity"`
	BelongsToCollection *struct {
		ID           int     `json:"id"`
		Name         string  `json:"name"`
		PosterPath   *string `json:"poster_path"`
		BackdropPath *string `json:"backdrop_path"`
	} `json:"belongs_to_collection"`
}

type tmdbSeries struct {
	ID               int    `json:"id"`
	Name             string `json:"name"`
	OriginalName     string `json:"original_name"`
	FirstAirDate     string `json:"first_air_date"`
	Overview         string `json:"overview"`
	Status           string `json:"status"`
	NumberOfSeasons  *int   `json:"number_of_seasons"`
	NumberOfEpisodes *int   `json:"number_of_episodes"`
	Genres           []struct {
		Name string `json:"name"`
	} `json:"genres"`
	Networks []struct {
		Name string `json:"name"`
	} `json:"networks"`
	ProductionCompanies []struct {
		Name string `json:"name"`
	} `json:"production_companies"`
	VoteAverage  *float64 `json:"vote_average"`
	VoteCount    *int     `json:"vote_count"`
	PosterPath   *string  `json:"poster_path"`
	BackdropPath *string  `json:"backdrop_path"`
	Seasons      []struct {
		SeasonNumber int `json:"season_number"`
		EpisodeCount int `json:"episode_count"`
	} `json:"seasons"`
	Images            *tmdbImages            `json:"images"`
	AlternativeTitles *tmdbAlternativeTitles `json:"alternative_titles"`
	ExternalIDs       *struct {
		TvdbID *int    `json:"tvdb_id"`
		ImdbID *string `json:"imdb_id"`
	} `json:"external_ids"`
	Popularity *float64 `json:"popularity"`
}

type tmdbReleaseDatesPayload struct {
	Results []struct {
		Iso3166      string `json:"iso_3166_1"`
		ReleaseDates []struct {
			ReleaseDate string `json:"release_date"`
			Type        int    `json:"type"`
		} `json:"release_dates"`
	} `json:"results"`
}

func (p *TMDBProvider) Search(ctx context.Context, query string, kind Kind) ([]SearchResult, error) {
	endpoint := "/search/tv"
	if kind == KindMovie {
		endpoint = "/search/movie"
	}
	var data struct {
		Results []json.RawMessage `json:"results"`
	}
	params := url.Values{}
	params.Set("query", query)
	params.Set("include_adult", "false")
	if err := p.get(ctx, endpoint, params, &data); err != nil {
		return nil, err
	}
	out := make([]SearchResult, 0, len(data.Results))
	for _, raw := range data.Results {
		result, err := p.toSearch(raw, kind)
		if err != nil {
			continue
		}
		out = append(out, result)
	}
	return out, nil
}

func (p *TMDBProvider) GetMovie(ctx context.Context, ids ExternalIds) (*MetadataItem, error) {
	if ids.Tmdb == 0 {
		if ids.Imdb == "" {
			return nil, nil
		}
		var found struct {
			MovieResults []struct {
				ID int `json:"id"`
			} `json:"movie_results"`
		}
		params := url.Values{}
		params.Set("external_source", "imdb_id")
		if err := p.get(ctx, "/find/"+url.PathEscape(ids.Imdb), params, &found); err != nil {
			return nil, err
		}
		if len(found.MovieResults) == 0 || found.MovieResults[0].ID == 0 {
			return nil, nil
		}
		ids.Tmdb = found.MovieResults[0].ID
	}
	var m tmdbMovie
	params := url.Values{}
	params.Set("append_to_response", "images,alternative_titles,external_ids,release_dates")
	params.Set("include_image_language", "en,null")
	if err := p.get(ctx, "/movie/"+strconv.Itoa(ids.Tmdb), params, &m); err != nil {
		return nil, err
	}
	item := &MetadataItem{
		Provider:        p.ID(),
		Kind:            KindMovie,
		IDs:             ExternalIds{Tmdb: m.ID, Imdb: firstString(m.ImdbID, externalImdb(m.ExternalIDs), stringPtr(ids.Imdb))},
		Title:           m.Title,
		OriginalTitle:   m.OriginalTitle,
		SortTitle:       normalizeSortTitle(m.Title),
		AlternateTitles: make([]AlternateTitle, 0),
		Year:            yearOf(m.ReleaseDate),
		Status:          m.Status,
		Overview:        m.Overview,
		RuntimeMinutes:  m.Runtime,
		Genres:          make([]string, 0, len(m.Genres)),
		Studios:         make([]string, 0, len(m.ProductionCompanies)),
		Rating:          m.VoteAverage,
		Votes:           m.VoteCount,
		ReleaseDate:     m.ReleaseDate,
		ReleaseDates:    pickMovieReleaseDates(m.ReleaseDates, regionCode()),
		Images:          p.images(m.PosterPath, m.BackdropPath, m.Images),
	}
	if m.AlternativeTitles != nil {
		for _, t := range m.AlternativeTitles.Titles {
			item.AlternateTitles = append(item.AlternateTitles, AlternateTitle{Title: t.Title, Language: t.Iso3166})
		}
	}
	for _, g := range m.Genres {
		item.Genres = append(item.Genres, g.Name)
	}
	for _, c := range m.ProductionCompanies {
		item.Studios = append(item.Studios, c.Name)
	}
	if m.BelongsToCollection != nil {
		collection := &CollectionRef{
			ID:   m.BelongsToCollection.ID,
			Name: m.BelongsToCollection.Name,
		}
		if m.BelongsToCollection.PosterPath != nil {
			collection.Poster = p.imageBase() + "/w500" + *m.BelongsToCollection.PosterPath
		}
		if m.BelongsToCollection.BackdropPath != nil {
			collection.Backdrop = p.imageBase() + "/w1280" + *m.BelongsToCollection.BackdropPath
		}
		item.Collection = collection
	}
	return item, nil
}

func (p *TMDBProvider) GetCollection(ctx context.Context, collectionID int) (*MetadataCollection, error) {
	var data struct {
		ID           int         `json:"id"`
		Name         string      `json:"name"`
		Overview     string      `json:"overview"`
		PosterPath   *string     `json:"poster_path"`
		BackdropPath *string     `json:"backdrop_path"`
		Parts        []tmdbMovie `json:"parts"`
	}
	if err := p.get(ctx, "/collection/"+strconv.Itoa(collectionID), nil, &data); err != nil {
		return nil, err
	}
	if data.ID == 0 {
		return nil, nil
	}
	collection := &MetadataCollection{
		ID:       data.ID,
		Name:     data.Name,
		Overview: data.Overview,
		Parts:    make([]MetadataCollectionPart, 0, len(data.Parts)),
	}
	if data.PosterPath != nil {
		collection.Poster = p.imageBase() + "/w500" + *data.PosterPath
	}
	if data.BackdropPath != nil {
		collection.Backdrop = p.imageBase() + "/w1280" + *data.BackdropPath
	}
	for _, part := range data.Parts {
		partView := MetadataCollectionPart{
			TmdbID:   part.ID,
			Title:    part.Title,
			Year:     yearOf(part.ReleaseDate),
			Overview: part.Overview,
			Rating:   part.VoteAverage,
			Votes:    part.VoteCount,
		}
		if part.PosterPath != nil {
			partView.Poster = p.imageBase() + "/w500" + *part.PosterPath
		}
		collection.Parts = append(collection.Parts, partView)
	}
	sortCollectionParts(collection.Parts)
	return collection, nil
}

func (p *TMDBProvider) GetMovieReleaseDates(ctx context.Context, ids ExternalIds) (*MovieReleaseDates, error) {
	tmdbID := ids.Tmdb
	if tmdbID == 0 && ids.Imdb != "" {
		var found struct {
			MovieResults []struct {
				ID int `json:"id"`
			} `json:"movie_results"`
		}
		params := url.Values{}
		params.Set("external_source", "imdb_id")
		if err := p.get(ctx, "/find/"+url.PathEscape(ids.Imdb), params, &found); err != nil {
			return nil, err
		}
		if len(found.MovieResults) > 0 {
			tmdbID = found.MovieResults[0].ID
		}
	}
	if tmdbID == 0 {
		return nil, nil
	}
	var data tmdbReleaseDatesPayload
	if err := p.get(ctx, "/movie/"+strconv.Itoa(tmdbID)+"/release_dates", nil, &data); err != nil {
		return nil, err
	}
	return pickMovieReleaseDates(&data, regionCode()), nil
}

func (p *TMDBProvider) GetSeries(ctx context.Context, ids ExternalIds) (*MetadataItem, error) {
	if ids.Tmdb == 0 {
		var tmdbID int
		if ids.Imdb != "" {
			var found struct {
				TvResults []struct {
					ID int `json:"id"`
				} `json:"tv_results"`
			}
			params := url.Values{}
			params.Set("external_source", "imdb_id")
			if err := p.get(ctx, "/find/"+url.PathEscape(ids.Imdb), params, &found); err != nil {
				return nil, err
			}
			if len(found.TvResults) > 0 {
				tmdbID = found.TvResults[0].ID
			}
		}
		if tmdbID == 0 && ids.Tvdb != 0 {
			var found struct {
				TvResults []struct {
					ID int `json:"id"`
				} `json:"tv_results"`
			}
			params := url.Values{}
			params.Set("external_source", "tvdb_id")
			if err := p.get(ctx, "/find/tvdb-"+strconv.Itoa(ids.Tvdb), params, &found); err != nil {
				return nil, err
			}
			if len(found.TvResults) > 0 {
				tmdbID = found.TvResults[0].ID
			}
		}
		if tmdbID == 0 {
			return nil, nil
		}
		ids.Tmdb = tmdbID
	}
	var s tmdbSeries
	params := url.Values{}
	params.Set("append_to_response", "images,alternative_titles,external_ids")
	params.Set("include_image_language", "en,null")
	if err := p.get(ctx, "/tv/"+strconv.Itoa(ids.Tmdb), params, &s); err != nil {
		return nil, err
	}
	item := &MetadataItem{
		Provider:        p.ID(),
		Kind:            KindSeries,
		IDs:             ExternalIds{Tmdb: s.ID, Imdb: externalImdbString(s.ExternalIDs)},
		Title:           s.Name,
		OriginalTitle:   s.OriginalName,
		SortTitle:       normalizeSortTitle(s.Name),
		AlternateTitles: make([]AlternateTitle, 0),
		Year:            yearOf(s.FirstAirDate),
		Status:          s.Status,
		Overview:        s.Overview,
		Genres:          make([]string, 0, len(s.Genres)),
		Networks:        make([]string, 0, len(s.Networks)),
		Studios:         make([]string, 0, len(s.ProductionCompanies)),
		Rating:          s.VoteAverage,
		Votes:           s.VoteCount,
		FirstAirDate:    s.FirstAirDate,
		Seasons:         s.NumberOfSeasons,
		EpisodeCount:    s.NumberOfEpisodes,
		Images:          p.images(s.PosterPath, s.BackdropPath, s.Images),
	}
	if s.ExternalIDs != nil && s.ExternalIDs.TvdbID != nil {
		item.IDs.Tvdb = *s.ExternalIDs.TvdbID
	} else {
		item.IDs.Tvdb = ids.Tvdb
	}
	if s.AlternativeTitles != nil {
		for _, t := range s.AlternativeTitles.Results {
			item.AlternateTitles = append(item.AlternateTitles, AlternateTitle{Title: t.Title, Language: t.Iso3166})
		}
	}
	for _, g := range s.Genres {
		item.Genres = append(item.Genres, g.Name)
	}
	for _, n := range s.Networks {
		item.Networks = append(item.Networks, n.Name)
	}
	for _, c := range s.ProductionCompanies {
		item.Studios = append(item.Studios, c.Name)
	}
	return item, nil
}

func (p *TMDBProvider) GetEpisodes(ctx context.Context, ids ExternalIds, season int) ([]EpisodeMetadata, error) {
	if ids.Tmdb == 0 {
		return []EpisodeMetadata{}, nil
	}
	var data struct {
		Episodes []struct {
			EpisodeNumber int     `json:"episode_number"`
			SeasonNumber  int     `json:"season_number"`
			Name          string  `json:"name"`
			Overview      string  `json:"overview"`
			AirDate       string  `json:"air_date"`
			Runtime       *int    `json:"runtime"`
			StillPath     *string `json:"still_path"`
		} `json:"episodes"`
	}
	path := "/tv/" + strconv.Itoa(ids.Tmdb) + "/season/" + strconv.Itoa(season)
	if err := p.get(ctx, path, nil, &data); err != nil {
		return nil, err
	}
	out := make([]EpisodeMetadata, 0, len(data.Episodes))
	for _, e := range data.Episodes {
		ep := EpisodeMetadata{
			Provider:       p.ID(),
			IDs:            ExternalIds{Tmdb: ids.Tmdb},
			Season:         e.SeasonNumber,
			Episode:        e.EpisodeNumber,
			Title:          e.Name,
			Overview:       e.Overview,
			AirDate:        e.AirDate,
			RuntimeMinutes: e.Runtime,
			Images:         make([]ImageRef, 0),
		}
		if e.StillPath != nil {
			ep.Images = append(ep.Images, ImageRef{URL: p.imageBase() + "/w300" + *e.StillPath, Type: "thumb"})
		}
		out = append(out, ep)
	}
	return out, nil
}

func (p *TMDBProvider) Trending(ctx context.Context, kind Kind, window string) ([]SearchResult, error) {
	if window == "" {
		window = "week"
	}
	media := "tv"
	if kind == KindMovie {
		media = "movie"
	}
	var data struct {
		Results []json.RawMessage `json:"results"`
	}
	if err := p.get(ctx, "/trending/"+media+"/"+window, nil, &data); err != nil {
		return nil, err
	}
	return p.mapSearchResults(data.Results, kind), nil
}

func (p *TMDBProvider) Popular(ctx context.Context, kind Kind) ([]SearchResult, error) {
	media := "tv"
	if kind == KindMovie {
		media = "movie"
	}
	var data struct {
		Results []json.RawMessage `json:"results"`
	}
	if err := p.get(ctx, "/"+media+"/popular", nil, &data); err != nil {
		return nil, err
	}
	return p.mapSearchResults(data.Results, kind), nil
}

func (p *TMDBProvider) Discover(ctx context.Context, params map[string]string) ([]SearchResult, error) {
	kind := KindSeries
	if params["mediaType"] == "movie" {
		kind = KindMovie
	}
	media := "tv"
	if kind == KindMovie {
		media = "movie"
	}
	query := url.Values{}
	for key, value := range params {
		if key == "mediaType" {
			continue
		}
		query.Set(key, value)
	}
	var data struct {
		Results []json.RawMessage `json:"results"`
	}
	if err := p.get(ctx, "/discover/"+media, query, &data); err != nil {
		return nil, err
	}
	return p.mapSearchResults(data.Results, kind), nil
}

func (p *TMDBProvider) Recommendations(ctx context.Context, ids ExternalIds, kind Kind) ([]SearchResult, error) {
	tmdbID, err := p.resolveTmdbID(ctx, ids, kind)
	if err != nil {
		return nil, err
	}
	if tmdbID == 0 {
		return []SearchResult{}, nil
	}
	media := "tv"
	if kind == KindMovie {
		media = "movie"
	}
	var data struct {
		Results []json.RawMessage `json:"results"`
	}
	if err := p.get(ctx, "/"+media+"/"+strconv.Itoa(tmdbID)+"/recommendations", nil, &data); err != nil {
		return nil, err
	}
	results := p.mapSearchResults(data.Results, kind)
	if len(results) > 0 {
		return results, nil
	}
	var similar struct {
		Results []json.RawMessage `json:"results"`
	}
	if err := p.get(ctx, "/"+media+"/"+strconv.Itoa(tmdbID)+"/similar", nil, &similar); err != nil {
		return nil, err
	}
	return p.mapSearchResults(similar.Results, kind), nil
}

func (p *TMDBProvider) GetArtwork(ctx context.Context, ids ExternalIds, kind Kind) ([]ImageRef, error) {
	tmdbID, err := p.resolveTmdbID(ctx, ids, kind)
	if err != nil {
		return nil, err
	}
	if tmdbID == 0 {
		return []ImageRef{}, nil
	}
	media := "tv"
	if kind == KindMovie {
		media = "movie"
	}
	var data struct {
		Posters   []tmdbImageEntry `json:"posters"`
		Backdrops []tmdbImageEntry `json:"backdrops"`
	}
	params := url.Values{}
	params.Set("include_image_language", "en,null")
	if err := p.get(ctx, "/"+media+"/"+strconv.Itoa(tmdbID)+"/images", params, &data); err != nil {
		return nil, err
	}
	out := make([]ImageRef, 0, len(data.Posters)+len(data.Backdrops))
	for _, image := range data.Posters {
		out = append(out, p.imageRef(image, "poster", "/w500"))
	}
	for _, image := range data.Backdrops {
		out = append(out, p.imageRef(image, "fanart", "/w1280"))
	}
	return out, nil
}

func (p *TMDBProvider) resolveTmdbID(ctx context.Context, ids ExternalIds, kind Kind) (int, error) {
	if ids.Tmdb != 0 {
		return ids.Tmdb, nil
	}
	if ids.Imdb != "" {
		var found struct {
			MovieResults []struct {
				ID int `json:"id"`
			} `json:"movie_results"`
			TvResults []struct {
				ID int `json:"id"`
			} `json:"tv_results"`
		}
		params := url.Values{}
		params.Set("external_source", "imdb_id")
		if err := p.get(ctx, "/find/"+url.PathEscape(ids.Imdb), params, &found); err != nil {
			return 0, err
		}
		if kind == KindMovie {
			if len(found.MovieResults) > 0 {
				return found.MovieResults[0].ID, nil
			}
			return 0, nil
		}
		if len(found.TvResults) > 0 {
			return found.TvResults[0].ID, nil
		}
		return 0, nil
	}
	if kind != KindMovie && ids.Tvdb != 0 {
		var found struct {
			TvResults []struct {
				ID int `json:"id"`
			} `json:"tv_results"`
		}
		params := url.Values{}
		params.Set("external_source", "tvdb_id")
		if err := p.get(ctx, "/find/tvdb-"+strconv.Itoa(ids.Tvdb), params, &found); err != nil {
			return 0, err
		}
		if len(found.TvResults) > 0 {
			return found.TvResults[0].ID, nil
		}
	}
	return 0, nil
}

func (p *TMDBProvider) mapSearchResults(raw []json.RawMessage, kind Kind) []SearchResult {
	out := make([]SearchResult, 0, len(raw))
	for _, entry := range raw {
		result, err := p.toSearch(entry, kind)
		if err != nil {
			continue
		}
		out = append(out, result)
	}
	return out
}

func (p *TMDBProvider) imageRef(entry tmdbImageEntry, kind, size string) ImageRef {
	ref := ImageRef{URL: p.imageBase() + size + entry.FilePath, Type: kind}
	if entry.Iso639 != nil {
		ref.Language = *entry.Iso639
	}
	if entry.Width != nil {
		ref.Width = *entry.Width
	}
	if entry.Height != nil {
		ref.Height = *entry.Height
	}
	return ref
}

func (p *TMDBProvider) images(poster, backdrop *string, images *tmdbImages) []ImageRef {
	out := make([]ImageRef, 0)
	if poster != nil {
		out = append(out, ImageRef{URL: p.imageBase() + "/w500" + *poster, Type: "poster"})
	}
	if backdrop != nil {
		out = append(out, ImageRef{URL: p.imageBase() + "/w1280" + *backdrop, Type: "fanart"})
	}
	if images != nil {
		for i, entry := range images.Posters {
			if i >= 4 {
				break
			}
			out = append(out, p.imageRef(entry, "poster", "/w500"))
		}
		for i, entry := range images.Backdrops {
			if i >= 2 {
				break
			}
			ref := ImageRef{URL: p.imageBase() + "/w1280" + entry.FilePath, Type: "fanart"}
			if entry.Width != nil {
				ref.Width = *entry.Width
			}
			if entry.Height != nil {
				ref.Height = *entry.Height
			}
			out = append(out, ref)
		}
	}
	return out
}

func regionCode() string {
	if value := getenv("WHYDAH_RELEASE_REGION"); value != "" {
		return value
	}
	return "US"
}
