package metadata

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestTVDBProviderAuthSearchSeriesEpisodes(t *testing.T) {
	var logins atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/login", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("login method = %s", r.Method)
		}
		var body struct {
			APIKey string `json:"apikey"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.APIKey != "tvdb-key" {
			t.Errorf("login body = %+v err = %v", body, err)
		}
		logins.Add(1)
		_, _ = w.Write([]byte(`{"data":{"token":"tvdb-token"}}`))
	})
	mux.HandleFunc("/search", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("authorization") != "Bearer tvdb-token" {
			t.Errorf("auth = %q", r.Header.Get("authorization"))
		}
		if r.URL.Query().Get("type") != "series" || r.URL.Query().Get("query") != "breaking bad" {
			t.Errorf("search query = %s", r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(`{"data":[{"tvSeries":[{"id":81189,"name":"Breaking Bad","year":"2008","image":"/series.jpg","overview":"Chemistry"}]}]}`))
	})
	mux.HandleFunc("/series/81189/extended", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("meta") != "translations" {
			t.Errorf("meta = %q", r.URL.Query().Get("meta"))
		}
		_, _ = w.Write([]byte(`{"data":{
			"id":81189,"name":"The Breaking Bad","overview":"Chemistry","year":"2008","image":"https://cdn.test/series.jpg",
			"status":{"name":"Ended"},"genres":[{"name":"Drama"},{"name":"Crime"}],
			"firstAired":"2008-01-20","averageRuntime":47,"score":9.1,
			"remoteIds":[{"id":"tt0903747","type":1,"sourceName":"IMDB"},{"id":"1234","type":2,"sourceName":"AniDB"}],
			"seasons":[{"number":1,"id":1,"type":{"id":1,"name":"Aired Order"}},{"number":2,"id":2,"type":{"id":1,"name":"Aired Order"}},{"number":0,"id":3,"type":{"id":2,"name":"Specials"}}],
			"artworks":[{"image":"/art1.jpg","type":3,"language":"en"},{"image":"/art2.jpg","type":2},{"image":"/art3.jpg","type":4},{"image":"/art4.jpg","type":2},{"image":"/art5.jpg","type":3},{"image":"/art6.jpg","type":3}],
			"aliases":[{"name":"Breaking Bad ES","language":"es"}]
		}}`))
	})
	mux.HandleFunc("/series/81189/episodes/default", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("season") != "1" {
			t.Errorf("season = %q", r.URL.Query().Get("season"))
		}
		_, _ = w.Write([]byte(`{"data":{"episodes":[
			{"id":10,"number":1,"seasonNumber":1,"name":"Pilot","overview":"Start","aired":"2008-01-20","runtime":58,"absoluteNumber":1,"image":"/ep1.jpg"},
			{"id":11,"number":2,"seasonNumber":1,"name":"Cat's in the Bag","aired":"2008-01-27"},
			{"id":20,"number":1,"seasonNumber":2,"name":"Other Season"}
		]}}`))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected TVDB request: %s %s", r.Method, r.URL.String())
		http.NotFound(w, r)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	provider := &TVDBProvider{APIKey: "tvdb-key", BaseURL: server.URL, ArtBase: "https://art.test/banners"}

	results, err := provider.Search(context.Background(), "breaking bad", KindSeries)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("results = %+v", results)
	}
	result := results[0]
	if result.Provider != "tvdb" || result.IDs.Tvdb != 81189 || result.Title != "Breaking Bad" || result.Year == nil || *result.Year != 2008 || result.Poster != "https://art.test/banners/series.jpg" {
		t.Fatalf("result = %+v", result)
	}

	item, err := provider.GetSeries(context.Background(), ExternalIds{Tvdb: 81189})
	if err != nil || item == nil {
		t.Fatalf("series: %v", err)
	}
	if item.Title != "The Breaking Bad" || item.SortTitle != "breaking bad" || item.IDs.Imdb != "tt0903747" || item.IDs.Anidb != 1234 {
		t.Fatalf("item = %+v", item)
	}
	if item.Seasons == nil || *item.Seasons != 2 || item.RuntimeMinutes == nil || *item.RuntimeMinutes != 47 || item.Rating == nil || *item.Rating != 9.1 {
		t.Fatalf("item seasons = %+v", item)
	}
	if len(item.Genres) != 2 || len(item.AlternateTitles) != 1 || item.AlternateTitles[0].Language != "es" {
		t.Fatalf("item arrays = %+v", item)
	}
	// One series image + four artworks (types 3/2 only, capped at 4).
	if len(item.Images) != 5 {
		t.Fatalf("images = %+v", item.Images)
	}
	if item.Images[0].URL != "https://cdn.test/series.jpg" || item.Images[1].Type != "fanart" || item.Images[1].URL != "https://art.test/banners/art1.jpg" || item.Images[2].Type != "poster" || item.Images[2].URL != "https://art.test/banners/art2.jpg" {
		t.Fatalf("images = %+v", item.Images)
	}

	eps, err := provider.GetEpisodes(context.Background(), ExternalIds{Tvdb: 81189}, 1)
	if err != nil || len(eps) != 2 {
		t.Fatalf("episodes = %+v err = %v", eps, err)
	}
	if eps[0].Episode != 1 || eps[0].Title != "Pilot" || eps[0].Absolute == nil || *eps[0].Absolute != 1 || eps[0].RuntimeMinutes == nil || *eps[0].RuntimeMinutes != 58 || len(eps[0].Images) != 1 || eps[0].Images[0].URL != "https://art.test/banners/ep1.jpg" {
		t.Fatalf("episode 0 = %+v", eps[0])
	}
	if eps[1].Episode != 2 || len(eps[1].Images) != 0 || eps[1].RuntimeMinutes != nil {
		t.Fatalf("episode 1 = %+v", eps[1])
	}
	if logins.Load() != 1 {
		t.Fatalf("logins = %d, want 1 (token cached)", logins.Load())
	}

	movie, err := provider.GetMovie(context.Background(), ExternalIds{Tvdb: 1})
	if err != nil || movie != nil {
		t.Fatalf("get movie = %+v err = %v", movie, err)
	}
	empty, err := provider.GetSeries(context.Background(), ExternalIds{})
	if err != nil || empty != nil {
		t.Fatalf("series without id = %+v err = %v", empty, err)
	}
}
