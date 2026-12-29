package metadata

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func tmdbTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/search/movie", func(w http.ResponseWriter, r *http.Request) {
		assertQuery(t, r, "api_key", "test-key")
		assertQuery(t, r, "language", "en-US")
		assertQuery(t, r, "query", "fight club")
		assertQuery(t, r, "include_adult", "false")
		_, _ = w.Write([]byte(`{"results":[{"id":550,"title":"Fight Club","original_title":"Fight Club","release_date":"1999-10-15","overview":"Masculinity","poster_path":"/poster.jpg","popularity":50.5}]}`))
	})
	mux.HandleFunc("/search/tv", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"results":[{"id":1396,"name":"Breaking Bad","original_name":"Breaking Bad","first_air_date":"2008-01-20","overview":"Chemistry","poster_path":"/tvposter.jpg"}]}`))
	})
	mux.HandleFunc("/find/tt0137523", func(w http.ResponseWriter, r *http.Request) {
		assertQuery(t, r, "external_source", "imdb_id")
		_, _ = w.Write([]byte(`{"movie_results":[{"id":550}],"tv_results":[{"id":1396}]}`))
	})
	mux.HandleFunc("/find/tvdb-81189", func(w http.ResponseWriter, r *http.Request) {
		assertQuery(t, r, "external_source", "tvdb_id")
		_, _ = w.Write([]byte(`{"tv_results":[{"id":1396}]}`))
	})
	mux.HandleFunc("/movie/550", func(w http.ResponseWriter, r *http.Request) {
		assertQuery(t, r, "append_to_response", "images,alternative_titles,external_ids,release_dates")
		assertQuery(t, r, "include_image_language", "en,null")
		_, _ = w.Write([]byte(`{
			"id":550,"imdb_id":"tt0137523","title":"The Fight Club","original_title":"Fight Club",
			"release_date":"1999-10-15","overview":"Masculinity","runtime":139,"status":"Released",
			"genres":[{"name":"Drama"},{"name":"Thriller"}],
			"production_companies":[{"name":"Fox 2000 Pictures"}],
			"vote_average":8.4,"vote_count":29000,"poster_path":"/poster.jpg","backdrop_path":"/backdrop.jpg",
			"images":{"posters":[{"file_path":"/p1.jpg","iso_639_1":"en","width":1000,"height":1500}],"backdrops":[{"file_path":"/b1.jpg","width":1920,"height":1080}]},
			"alternative_titles":{"titles":[{"title":"Fight Club","iso_3166_1":"US"}]},
			"release_dates":{"results":[
				{"iso_3166_1":"US","release_dates":[{"release_date":"1999-10-15","type":3},{"release_date":"2000-01-01","type":4},{"release_date":"2000-06-01","type":5}]},
				{"iso_3166_1":"GB","release_dates":[{"release_date":"1999-09-10","type":2}]}
			]},
			"belongs_to_collection":{"id":10,"name":"Fight Collection","poster_path":"/cp.jpg","backdrop_path":"/cb.jpg"}
		}`))
	})
	mux.HandleFunc("/movie/550/release_dates", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"results":[{"iso_3166_1":"US","release_dates":[{"release_date":"1999-10-15","type":3},{"release_date":"2000-01-01","type":4},{"release_date":"2000-06-01","type":5}]}]}`))
	})
	mux.HandleFunc("/collection/10", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":10,"name":"Fight Collection","overview":"Collection","poster_path":"/cp.jpg","backdrop_path":"/cb.jpg","parts":[
			{"id":2,"title":"Sequel","release_date":"2005-01-01","poster_path":"/2.jpg"},
			{"id":1,"title":"Alpha","release_date":"1999-01-01","vote_average":7.1,"vote_count":10},
			{"id":3,"title":"Another 1999","release_date":"1999-05-01"}
		]}`))
	})
	mux.HandleFunc("/tv/1396", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":1396,"name":"Breaking Bad","original_name":"Breaking Bad","first_air_date":"2008-01-20","overview":"Chemistry","status":"Ended",
			"number_of_seasons":5,"number_of_episodes":62,
			"genres":[{"name":"Drama"}],"networks":[{"name":"AMC"}],"production_companies":[{"name":"Sony"}],
			"vote_average":8.9,"vote_count":10000,"poster_path":"/tvposter.jpg","backdrop_path":"/tvbackdrop.jpg",
			"images":{"posters":[{"file_path":"/tp.jpg","iso_639_1":null}],"backdrops":[]},
			"alternative_titles":{"results":[{"title":"Breaking Bad ES","iso_3166_1":"ES"}]},
			"external_ids":{"tvdb_id":81189,"imdb_id":"tt0903747"},"popularity":100}`))
	})
	mux.HandleFunc("/tv/1396/season/1", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"episodes":[{"episode_number":1,"season_number":1,"name":"Pilot","overview":"Start","air_date":"2008-01-20","runtime":58,"still_path":"/still.jpg"}]}`))
	})
	mux.HandleFunc("/trending/movie/week", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"results":[{"id":550,"title":"Fight Club","release_date":"1999-10-15"}]}`))
	})
	mux.HandleFunc("/tv/popular", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"results":[{"id":1396,"name":"Breaking Bad","first_air_date":"2008-01-20"}]}`))
	})
	mux.HandleFunc("/discover/tv", func(w http.ResponseWriter, r *http.Request) {
		assertQuery(t, r, "with_genres", "18")
		if r.URL.Query().Get("mediaType") != "" {
			t.Errorf("mediaType must not be forwarded")
		}
		_, _ = w.Write([]byte(`{"results":[{"id":1396,"name":"Breaking Bad","first_air_date":"2008-01-20"}]}`))
	})
	mux.HandleFunc("/movie/550/recommendations", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"results":[]}`))
	})
	mux.HandleFunc("/movie/550/similar", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"results":[{"id":807,"title":"Se7en","release_date":"1995-09-22"}]}`))
	})
	mux.HandleFunc("/movie/550/images", func(w http.ResponseWriter, r *http.Request) {
		assertQuery(t, r, "include_image_language", "en,null")
		_, _ = w.Write([]byte(`{"posters":[{"file_path":"/p1.jpg","iso_639_1":"en","width":1000,"height":1500}],"backdrops":[{"file_path":"/b1.jpg","iso_639_1":null,"width":1920,"height":1080}]}`))
	})
	mux.HandleFunc("/movie/550/credits", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"cast":[{"id":1,"name":"Edward Norton","character":"Narrator","order":0,"profile_path":"/ed.jpg"},{"id":2,"name":"Brad Pitt","character":"Tyler","profile_path":"/brad.jpg"}],
			"crew":[{"id":3,"name":"David Fincher","job":"Director","department":"Directing","profile_path":"/df.jpg"}]}`))
	})
	mux.HandleFunc("/tv/1396/aggregate_credits", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"cast":[{"id":1,"name":"Bryan Cranston","roles":[{"character":"Walter White"},{"character":"Heisenberg"}],"order":0,"profile_path":"/bc.jpg"}],
			"crew":[{"id":2,"name":"Vince Gilligan","jobs":[{"job":"Creator"},{"job":"Writer"}],"department":"Writing","profile_path":"/vg.jpg"}]}`))
	})
	mux.HandleFunc("/tv/999/aggregate_credits", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"cast":[],"crew":[]}`))
	})
	mux.HandleFunc("/tv/999/credits", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"cast":[{"id":5,"name":"Fallback Actor","character":"Role","order":3}],"crew":[]}`))
	})
	mux.HandleFunc("/search/person", func(w http.ResponseWriter, r *http.Request) {
		assertQuery(t, r, "query", "norton")
		assertQuery(t, r, "page", "2")
		assertQuery(t, r, "include_adult", "false")
		_, _ = w.Write([]byte(`{"results":[{"id":287,"name":"Brad Pitt","profile_path":"/bp.jpg","known_for_department":"Acting","known_for":[{"title":"Fight Club"},{"title":"Fight Club"},{"name":"Friends"}],"popularity":10.2}]}`))
	})
	mux.HandleFunc("/person/popular", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"results":[{"id":1,"name":"Adult","adult":true},{"id":287,"name":"Brad Pitt","known_for":[]}]}`))
	})
	mux.HandleFunc("/person/287", func(w http.ResponseWriter, r *http.Request) {
		assertQuery(t, r, "append_to_response", "combined_credits")
		_, _ = w.Write([]byte(`{"id":287,"name":"Brad Pitt","biography":"Bio","birthday":"1963-12-18","deathday":null,"place_of_birth":"Shawnee","known_for_department":"Acting","profile_path":"/bp.jpg","popularity":10.2,
			"combined_credits":{"cast":[
				{"id":550,"media_type":"movie","title":"Fight Club","release_date":"1999-10-15","character":"Tyler","vote_count":29000,"poster_path":"/p.jpg"},
				{"id":550,"media_type":"movie","title":"Fight Club","release_date":"1999-10-15","character":"Narrator","vote_count":30000},
				{"id":551,"media_type":"movie","title":"Future Film","release_date":"2999-01-01","character":"X","vote_count":100000},
				{"id":1396,"media_type":"tv","name":"Breaking Bad","first_air_date":"2008-01-20","character":"Guest","vote_count":500},
				{"id":200,"media_type":"tv","name":"Talk Show","genre_ids":[10767],"vote_count":1},
				{"id":300,"media_type":"person","name":"Invalid"}
			]}}`))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected TMDB request: %s %s", r.Method, r.URL.String())
		http.NotFound(w, r)
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

func assertQuery(t *testing.T, r *http.Request, key, want string) {
	t.Helper()
	if got := r.URL.Query().Get(key); got != want {
		t.Errorf("%s %s: query %s = %q, want %q", r.Method, r.URL.Path, key, got, want)
	}
}

func newTestTMDB(t *testing.T) (*TMDBProvider, *httptest.Server) {
	t.Helper()
	server := tmdbTestServer(t)
	provider := &TMDBProvider{APIKey: "test-key", BaseURL: server.URL, ImageBase: "https://img.test/t/p"}
	return provider, server
}

func TestTMDBProviderSearchAndMovie(t *testing.T) {
	t.Setenv("WHYDAH_RELEASE_REGION", "GB")
	provider, _ := newTestTMDB(t)
	ctx := context.Background()
	results, err := provider.Search(ctx, "fight club", KindMovie)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("results = %+v", results)
	}
	result := results[0]
	if result.Provider != "tmdb" || result.Title != "Fight Club" || result.Year == nil || *result.Year != 1999 || result.Poster != "https://img.test/t/p/w342/poster.jpg" || result.Kind != KindMovie || result.IDs.Tmdb != 550 {
		t.Fatalf("result = %+v", result)
	}
	tvResults, err := provider.Search(ctx, "anything", KindSeries)
	if err != nil || len(tvResults) != 1 || tvResults[0].Title != "Breaking Bad" || tvResults[0].Kind != KindSeries {
		t.Fatalf("tv results = %+v err = %v", tvResults, err)
	}

	item, err := provider.GetMovie(ctx, ExternalIds{Tmdb: 550})
	if err != nil {
		t.Fatalf("get movie: %v", err)
	}
	if item.Title != "The Fight Club" || item.SortTitle != "fight club" || item.Year == nil || *item.Year != 1999 {
		t.Fatalf("item = %+v", item)
	}
	if item.IDs.Imdb != "tt0137523" || item.RuntimeMinutes == nil || *item.RuntimeMinutes != 139 || item.Votes == nil || *item.Votes != 29000 || *item.Rating != 8.4 {
		t.Fatalf("item ids/runtime = %+v", item)
	}
	if len(item.Genres) != 2 || item.Genres[0] != "Drama" || len(item.Studios) != 1 || len(item.AlternateTitles) != 1 || item.AlternateTitles[0].Language != "US" {
		t.Fatalf("item arrays = %+v", item)
	}
	if item.ReleaseDates == nil || item.ReleaseDates.Theatrical != "1999-09-10" || item.ReleaseDates.Digital != "2000-01-01" || item.ReleaseDates.Physical != "2000-06-01" {
		t.Fatalf("release dates = %+v", item.ReleaseDates)
	}
	if len(item.Images) != 4 || item.Images[0].URL != "https://img.test/t/p/w500/poster.jpg" || item.Images[1].Type != "fanart" || item.Images[2].Language != "en" || item.Images[3].Height != 1080 {
		t.Fatalf("images = %+v", item.Images)
	}
	if item.Collection == nil || item.Collection.ID != 10 || item.Collection.Poster != "https://img.test/t/p/w500/cp.jpg" || item.Collection.Backdrop != "https://img.test/t/p/w1280/cb.jpg" {
		t.Fatalf("collection = %+v", item.Collection)
	}

	byImdb, err := provider.GetMovie(ctx, ExternalIds{Imdb: "tt0137523"})
	if err != nil || byImdb == nil || byImdb.IDs.Tmdb != 550 {
		t.Fatalf("by imdb = %+v err = %v", byImdb, err)
	}
}

func TestTMDBProviderCollectionAndReleaseDates(t *testing.T) {
	provider, _ := newTestTMDB(t)
	ctx := context.Background()
	collection, err := provider.GetCollection(ctx, 10)
	if err != nil {
		t.Fatalf("collection: %v", err)
	}
	if collection == nil || collection.Name != "Fight Collection" || collection.Poster != "https://img.test/t/p/w500/cp.jpg" {
		t.Fatalf("collection = %+v", collection)
	}
	if len(collection.Parts) != 3 || collection.Parts[0].TmdbID != 1 || collection.Parts[1].TmdbID != 3 || collection.Parts[2].TmdbID != 2 {
		t.Fatalf("parts order = %+v", collection.Parts)
	}
	if collection.Parts[0].Poster != "" || collection.Parts[2].Poster != "https://img.test/t/p/w500/2.jpg" || collection.Parts[0].Rating == nil || *collection.Parts[0].Rating != 7.1 {
		t.Fatalf("parts = %+v", collection.Parts)
	}
	dates, err := provider.GetMovieReleaseDates(ctx, ExternalIds{Imdb: "tt0137523"})
	if err != nil {
		t.Fatalf("release dates: %v", err)
	}
	if dates == nil || dates.Theatrical != "1999-10-15" || dates.Digital != "2000-01-01" {
		t.Fatalf("dates = %+v", dates)
	}
}

func TestTMDBProviderSeriesEpisodesAndDiscovery(t *testing.T) {
	provider, _ := newTestTMDB(t)
	ctx := context.Background()
	item, err := provider.GetSeries(ctx, ExternalIds{Tvdb: 81189})
	if err != nil || item == nil {
		t.Fatalf("get series: %v %+v", err, item)
	}
	if item.IDs.Tmdb != 1396 || item.IDs.Tvdb != 81189 || item.IDs.Imdb != "tt0903747" || item.Title != "Breaking Bad" || item.SortTitle != "breaking bad" {
		t.Fatalf("item = %+v", item)
	}
	if item.Seasons == nil || *item.Seasons != 5 || item.EpisodeCount == nil || *item.EpisodeCount != 62 {
		t.Fatalf("seasons = %+v", item)
	}
	if len(item.Networks) != 1 || item.Networks[0] != "AMC" || len(item.AlternateTitles) != 1 || item.AlternateTitles[0].Language != "ES" {
		t.Fatalf("item arrays = %+v", item)
	}
	if len(item.Images) != 3 || item.Images[0].Type != "poster" || item.Images[0].Language != "" {
		t.Fatalf("images = %+v", item.Images)
	}
	byImdb, err := provider.GetSeries(ctx, ExternalIds{Imdb: "tt0137523"})
	if err != nil || byImdb == nil || byImdb.IDs.Tmdb != 1396 {
		t.Fatalf("series by imdb = %+v err = %v", byImdb, err)
	}

	eps, err := provider.GetEpisodes(ctx, ExternalIds{Tmdb: 1396}, 1)
	if err != nil || len(eps) != 1 {
		t.Fatalf("episodes = %+v err = %v", eps, err)
	}
	ep := eps[0]
	if ep.Season != 1 || ep.Episode != 1 || ep.Title != "Pilot" || ep.RuntimeMinutes == nil || *ep.RuntimeMinutes != 58 || len(ep.Images) != 1 || ep.Images[0].URL != "https://img.test/t/p/w300/still.jpg" {
		t.Fatalf("episode = %+v", ep)
	}

	trending, err := provider.Trending(ctx, KindMovie, "week")
	if err != nil || len(trending) != 1 || trending[0].Title != "Fight Club" {
		t.Fatalf("trending = %+v err = %v", trending, err)
	}
	popular, err := provider.Popular(ctx, KindSeries)
	if err != nil || len(popular) != 1 || popular[0].Title != "Breaking Bad" {
		t.Fatalf("popular = %+v err = %v", popular, err)
	}
	discover, err := provider.Discover(ctx, map[string]string{"mediaType": "series", "with_genres": "18"})
	if err != nil || len(discover) != 1 || discover[0].Kind != KindSeries {
		t.Fatalf("discover = %+v err = %v", discover, err)
	}
	recs, err := provider.Recommendations(ctx, ExternalIds{Tmdb: 550}, KindMovie)
	if err != nil || len(recs) != 1 || recs[0].Title != "Se7en" {
		t.Fatalf("recommendations = %+v err = %v", recs, err)
	}
	artwork, err := provider.GetArtwork(ctx, ExternalIds{Tmdb: 550}, KindMovie)
	if err != nil || len(artwork) != 2 || artwork[0].Type != "poster" || artwork[0].Language != "en" || artwork[1].Type != "fanart" || artwork[1].Language != "" {
		t.Fatalf("artwork = %+v err = %v", artwork, err)
	}
}

func TestTMDBProviderCreditsAndPeople(t *testing.T) {
	provider, _ := newTestTMDB(t)
	ctx := context.Background()
	credits, err := provider.GetCredits(ctx, ExternalIds{Tmdb: 550}, KindMovie)
	if err != nil || credits == nil {
		t.Fatalf("credits: %v", err)
	}
	if len(credits.Cast) != 2 || credits.Cast[0].Character != "Narrator" || credits.Cast[0].TmdbPersonID == nil || *credits.Cast[0].TmdbPersonID != 1 || credits.Cast[1].Order != 1 || credits.Cast[1].ProfileURL != "https://img.test/t/p/w185/brad.jpg" {
		t.Fatalf("cast = %+v", credits.Cast)
	}
	if len(credits.Crew) != 1 || credits.Crew[0].Job != "Director" {
		t.Fatalf("crew = %+v", credits.Crew)
	}
	tvCredits, err := provider.GetCredits(ctx, ExternalIds{Tmdb: 1396}, KindSeries)
	if err != nil || tvCredits == nil || len(tvCredits.Cast) != 1 || tvCredits.Cast[0].Character != "Walter White / Heisenberg" || tvCredits.Crew[0].Job != "Creator / Writer" {
		t.Fatalf("tv credits = %+v err = %v", tvCredits, err)
	}
	fallbackCredits, err := provider.GetCredits(ctx, ExternalIds{Tmdb: 999}, KindSeries)
	if err != nil || fallbackCredits == nil || len(fallbackCredits.Cast) != 1 || fallbackCredits.Cast[0].Order != 3 {
		t.Fatalf("fallback credits = %+v err = %v", fallbackCredits, err)
	}

	people, err := provider.SearchPeople(ctx, "norton", 2)
	if err != nil || len(people) != 1 {
		t.Fatalf("people = %+v err = %v", people, err)
	}
	person := people[0]
	if person.TmdbID != 287 || person.Name != "Brad Pitt" || person.ProfileURL != "https://img.test/t/p/w185/bp.jpg" || len(person.KnownFor) != 2 || person.KnownFor[0] != "Fight Club" || person.KnownFor[1] != "Friends" {
		t.Fatalf("person = %+v", person)
	}
	popularPeople, err := provider.PopularPeople(ctx, 1)
	if err != nil || len(popularPeople) != 1 || popularPeople[0].Name != "Brad Pitt" {
		t.Fatalf("popular people = %+v err = %v", popularPeople, err)
	}

	details, err := provider.GetPerson(ctx, 287)
	if err != nil || details == nil {
		t.Fatalf("person details: %v", err)
	}
	if details.TmdbID != 287 || details.Name != "Brad Pitt" || details.Biography != "Bio" || details.Birthday != "1963-12-18" || details.PlaceOfBirth != "Shawnee" || details.ProfileURL != "https://img.test/t/p/w185/bp.jpg" {
		t.Fatalf("details = %+v", details)
	}
	if len(details.Movies) != 2 {
		t.Fatalf("movies = %+v", details.Movies)
	}
	// Released Fight Club sorts before unreleased Future Film despite lower votes.
	if details.Movies[0].TmdbID != 550 || details.Movies[0].Character != "Tyler / Narrator" || details.Movies[0].Poster != "https://img.test/t/p/w342/p.jpg" {
		t.Fatalf("movies[0] = %+v", details.Movies[0])
	}
	if details.Movies[0].VoteCount == nil || *details.Movies[0].VoteCount != 30000 {
		t.Fatalf("movies[0] vote count = %+v", details.Movies[0].VoteCount)
	}
	if details.Movies[1].TmdbID != 551 {
		t.Fatalf("movies[1] = %+v", details.Movies[1])
	}
	if len(details.Shows) != 1 || details.Shows[0].Title != "Breaking Bad" || details.Shows[0].MediaType != "series" {
		t.Fatalf("shows = %+v", details.Shows)
	}
}

func TestTMDBProviderBearerTokenAndMissingKey(t *testing.T) {
	var sawBearer, sawAPIKey bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawBearer = strings.HasPrefix(r.Header.Get("authorization"), "Bearer eyJtoken")
		sawAPIKey = r.URL.Query().Has("api_key")
		_, _ = w.Write([]byte(`{"results":[]}`))
	}))
	defer server.Close()
	provider := &TMDBProvider{APIKey: "eyJtoken", BaseURL: server.URL, ImageBase: "https://img.test/t/p"}
	if _, err := provider.Search(context.Background(), "q", KindMovie); err != nil {
		t.Fatalf("search: %v", err)
	}
	if !sawBearer || sawAPIKey {
		t.Fatalf("bearer=%v apiKey=%v", sawBearer, sawAPIKey)
	}
	noKey := &TMDBProvider{BaseURL: server.URL}
	if _, err := noKey.Search(context.Background(), "q", KindMovie); err == nil {
		t.Fatal("expected error for missing API key")
	}
}
