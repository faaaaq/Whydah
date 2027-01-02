package indexers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/events"
	"github.com/faaaaq/whydah/internal/security/secretbox"
	"github.com/faaaaq/whydah/internal/testutil"
)

func apiErrCode(err error) string {
	var apiErr *apierr.Error
	if errors.As(err, &apiErr) {
		return apiErr.Code
	}
	return ""
}

func harusNyaaConfig() Config {
	return Config{ID: "nyaa", Name: "Nyaa", Kind: "nyaa", BaseURL: "https://nyaa.si", Priority: 10, Enabled: true, EnableMovies: true, EnableTv: true, EnableAnime: true}
}

func TestNyaaParsingAndQuery(t *testing.T) {
	searchFixture, err := os.ReadFile("../../packages/core/test/fixtures/nyaa-search.html")
	if err != nil {
		t.Fatalf("read search fixture: %v", err)
	}
	rssFixture, err := os.ReadFile("../../packages/core/test/fixtures/nyaa.rss")
	if err != nil {
		t.Fatalf("read rss fixture: %v", err)
	}
	config := harusNyaaConfig()
	results := ParseNyaaSearch(string(searchFixture), "https://nyaa.si", config)
	if len(results) != 2 {
		t.Fatalf("nyaa search results = %d", len(results))
	}
	first := results[0]
	if !strings.Contains(first.Title, "Sousou no Frieren") || first.Size <= 0 || first.Seeders == nil || *first.Seeders <= 0 {
		t.Fatalf("nyaa first = %+v", first)
	}
	if len(first.InfoHash) != 40 || !strings.HasPrefix(first.DownloadURL, "https://nyaa.si/download/") ||
		!strings.HasSuffix(first.DownloadURL, ".torrent") || len(first.Categories) == 0 || first.Categories[0] != 5070 ||
		first.IndexerName != "Nyaa" || first.IndexerID != "nyaa" || first.IndexerPriority != 10 ||
		first.Freeleech || len(first.Flags) != 0 || first.Attributes["seeders"] == "" {
		t.Fatalf("nyaa first fields = %+v", first)
	}
	if !strings.HasPrefix(first.MagnetURL, "magnet:?xt=urn:btih:") || first.GUID != "https://nyaa.si/view/2088335" {
		t.Fatalf("nyaa guid/magnet = %+v", first)
	}
	rssResults := ParseNyaaRss(string(rssFixture), "https://nyaa.si", config)
	if len(rssResults) != 2 {
		t.Fatalf("nyaa rss results = %d", len(rssResults))
	}
	if rssResults[0].Size <= 0 || len(rssResults[0].Categories) != 1 || rssResults[0].Categories[0] != 5070 ||
		rssResults[0].Seeders == nil || *rssResults[0].Seeders != 24 || rssResults[0].Leechers == nil || *rssResults[0].Leechers != 17 ||
		rssResults[0].Grabs == nil || *rssResults[0].Grabs != 30 ||
		rssResults[0].GUID != "https://nyaa.si/view/2194591" || rssResults[0].InfoURL != "https://nyaa.si/view/2194591" ||
		rssResults[0].DownloadURL != "https://nyaa.si/download/2194591.torrent" {
		t.Fatalf("nyaa rss first = %+v", rssResults[0])
	}
	// buildQuery cases from native-indexers.test.ts.
	intPtr := func(v int) *int { return &v }
	if got := BuildQuery(SearchRequest{Query: "Frieren", Season: intPtr(1), Episode: intPtr(9)}); got != "Frieren 09" {
		t.Fatalf("buildQuery 1 = %q", got)
	}
	if got := BuildQuery(SearchRequest{Query: "Frieren", AbsoluteEpisode: intPtr(28)}); got != "Frieren 28" {
		t.Fatalf("buildQuery 2 = %q", got)
	}
	if got := BuildQuery(SearchRequest{Query: "Frieren"}); got != "Frieren" {
		t.Fatalf("buildQuery 3 = %q", got)
	}
	if got := BuildQuery(SearchRequest{Query: "Frieren: Beyond Journey's End", AbsoluteEpisode: intPtr(38)}); got != "Frieren 38" {
		t.Fatalf("buildQuery 4 = %q", got)
	}
	if got := BuildQuery(SearchRequest{Query: "Re:Zero", Season: intPtr(1), Episode: intPtr(5)}); got != "Re:Zero 05" {
		t.Fatalf("buildQuery 5 = %q", got)
	}
	if got := BuildQuery(SearchRequest{Query: "The Simpsons", MediaType: "series", Season: intPtr(38), Episode: intPtr(10)}); got != "The Simpsons S38E10" {
		t.Fatalf("buildQuery 6 = %q", got)
	}
	if got := BuildQuery(SearchRequest{Query: "The Simpsons", MediaType: "series", Season: intPtr(38)}); got != "The Simpsons S38" {
		t.Fatalf("buildQuery 7 = %q", got)
	}
	if got := BuildQuery(SearchRequest{Query: "The Simpsons", MediaType: "series", PackType: "series"}); got != "The Simpsons Complete" {
		t.Fatalf("buildQuery 8 = %q", got)
	}
	if got := BuildQuery(SearchRequest{Query: "Frieren", MediaType: "anime", PackType: "series"}); got != "Frieren Batch" {
		t.Fatalf("buildQuery 9 = %q", got)
	}
}

const iptHTML = `<html><body><table id="torrents"><tbody>
<tr class="alt1">
  <td class="tli"><a href="/t/1234567/Show.Name.S02E03.1080p.WEB-DL" title="Show.Name.S02E03.1080p.WEB-DL.DDP5.1.H.264-GRP">Show.Name.S02E03.1080p.WEB-DL.DDP5.1.H.264-GRP</a></td>
  <td class="tsi">1.6 GB</td>
  <td class="ttr">2026-11-28 10:15:00</td>
  <td class="tsn">214</td>
  <td class="tle">12</td>
  <td>5</td>
</tr>
<tr class="freeleech">
  <td class="tli"><a href="/t/7654321/Movie.2024.2160p.WEB-DL" title="Movie.2024.2160p.WEB-DL.DV.HDR.HEVC-GRP">Movie.2024.2160p.WEB-DL.DV.HDR.HEVC-GRP</a></td>
  <td class="tsi">8.2 GB</td>
  <td class="ttr">2026-11-30 08:00:00</td>
  <td class="tsn">42</td>
  <td class="tle">1</td>
</tr>
</tbody></table></body></html>`

const iptHTMLV2 = `<html><body>
<table id="topTables"><tbody>
<tr><td><a href="/t/9999999">Unrelated Staff Pick S01E01</a></td><td>9 GB</td></tr>
</tbody></table>
<div id="torrents"></div>
<form><table id="torrents" class="t1"><thead><tr><th class="ac">Type<th class="al">Name</thead><tbody>
<tr>
<td class="i p73"><a href="?22"><img src="/img/cats/tvwebdl.png" alt="TV/Web-DL"></a>
<td class="al">
<a class="b hv" href="/t/7906188">The Simpsons S38E10 1080p x265-ELiTE</a> <span class="tag">New</span>
<div class="sub">8.0 1989 Animation Comedy 1080p | 10.5 hours ago by Lama</div>
<td><a href="/t/7906188?bookmark"><i class="fa fa-star"></i></a>
<td><a href="/download.php/7906188/The Simpsons S38E10 1080p x265-ELiTE.torrent"><i class="fa fa-download"></i></a>
<td><a href="/t/7906188?page=0#startcomments">0</a>
<td>398 MB<td>55<td>37<td>0</tr>
</tbody></table></form>
</body></html>`

func TestIptorrentsParsing(t *testing.T) {
	config := Config{ID: "ipt", Name: "IPTorrents", Kind: "iptorrents", BaseURL: "https://iptorrents.com", Priority: 20, Enabled: true, EnableMovies: true, EnableTv: true, EnableAnime: true}
	results := ParseIptorrentsTable(iptHTML, "https://iptorrents.com", config)
	if len(results) != 2 {
		t.Fatalf("ipt classic results = %d", len(results))
	}
	first := results[0]
	expectedTime, _ := time.ParseInLocation("2006-01-02 15:04:05", "2026-11-28 10:15:00", time.Local)
	if !strings.Contains(first.Title, "Show.Name.S02E03") || first.Size <= 1_500_000_000 ||
		first.Seeders == nil || *first.Seeders != 214 || first.Leechers == nil || *first.Leechers != 12 ||
		!strings.Contains(first.DownloadURL, "download.php?torrent=1234567") ||
		first.PublishDate != expectedTime.UnixMilli() || first.Freeleech {
		t.Fatalf("ipt classic first = %+v (want time %d)", first, expectedTime.UnixMilli())
	}
	if !results[1].Freeleech || results[1].Size <= 8_000_000_000 || len(results[1].Flags) != 1 || results[1].Flags[0] != "freeleech" ||
		results[1].DownloadURL != "https://iptorrents.com/download.php?torrent=7654321" {
		t.Fatalf("ipt classic second = %+v", results[1])
	}
	v2 := ParseIptorrentsTable(iptHTMLV2, "https://iptorrents.com", config)
	if len(v2) != 1 {
		t.Fatalf("ipt v2 results = %d", len(v2))
	}
	hit := v2[0]
	if hit.Title != "The Simpsons S38E10 1080p x265-ELiTE" || hit.InfoURL != "https://iptorrents.com/t/7906188" ||
		hit.Size != 398*1024*1024 || hit.Seeders == nil || *hit.Seeders != 37 || hit.Leechers == nil || *hit.Leechers != 0 ||
		len(hit.Categories) != 1 || hit.Categories[0] != 5000 || !strings.Contains(hit.DownloadURL, "/download.php/7906188/") {
		t.Fatalf("ipt v2 hit = %+v", hit)
	}
	now := time.Now().UnixMilli()
	if hit.PublishDate > now-10*3_600_000 || hit.PublishDate < now-11*3_600_000 {
		t.Fatalf("ipt v2 relative publish date = %d now=%d", hit.PublishDate, now)
	}
	if CleanSearchTerm("Georgie & Mandy's First Marriage") != "Georgie and Mandys First Marriage" ||
		CleanSearchTerm("Bob's Burgers") != "Bobs Burgers" ||
		CleanSearchTerm("  Law & Order: SVU ") != "Law and Order SVU" {
		t.Fatalf("cleanSearchTerm mismatch: %q %q %q", CleanSearchTerm("Georgie & Mandy's First Marriage"), CleanSearchTerm("Bob's Burgers"), CleanSearchTerm("  Law & Order: SVU "))
	}
	if !LooksLoggedIn(iptHTML) || LooksLoggedIn(`<form action="do-login.php"><input name="username"></form>`) {
		t.Fatal("looksLoggedIn mismatch")
	}
	rss := `<?xml version="1.0"?><rss><channel><item><title>Show.S01E01.1080p</title><link>https://iptorrents.com/download.php?torrent=42</link><guid>https://iptorrents.com/t/42</guid><pubDate>Thu, 28 Nov 2026 10:00:00 GMT</pubDate><enclosure url="https://iptorrents.com/download.php?torrent=42" length="1500000000" type="application/x-bittorrent"/><category>TV</category></item></channel></rss>`
	rssResults := ParseIptorrentsRss(rss, "https://iptorrents.com", config)
	if len(rssResults) != 1 || rssResults[0].Size != 1_500_000_000 || len(rssResults[0].Categories) != 1 ||
		rssResults[0].Categories[0] != 5000 || !strings.Contains(rssResults[0].DownloadURL, "torrent=42") {
		t.Fatalf("ipt rss = %+v", rssResults)
	}
	// Live search without cookies or credentials fails with the Turnstile message.
	adapter := NewIptorrentsAdapter(config)
	_, err := adapter.Search(context.Background(), SearchRequest{Query: "anything"})
	if !strings.Contains(fmt.Sprint(err), "Cloudflare Turnstile") || apiErrCode(err) != "ipt_not_configured" {
		t.Fatalf("ipt unconfigured err = %v", err)
	}
}

func TestIptorrentsSessionMock(t *testing.T) {
	var mu sync.Mutex
	var lastQuery string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path == "/t" {
			lastQuery = r.URL.Query().Get("q")
			if r.Header.Get("cookie") != "pass=abc; uid=1" {
				_, _ = w.Write([]byte(`<form action="do-login.php"></form>`))
				return
			}
			_, _ = w.Write([]byte(iptHTML))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()
	config := Config{
		ID: "ipt", Name: "IPT", Kind: "iptorrents", BaseURL: server.URL, Settings: map[string]any{"baseUrl": server.URL},
		SecretSettings: map[string]any{"cookies": "pass=abc; uid=1"}, Priority: 20, Enabled: true,
	}
	adapter := NewIptorrentsAdapter(config)
	if test := adapter.Test(context.Background()); !test.OK || test.Caps == nil || test.Caps.LimitMax() != 50 {
		t.Fatalf("ipt mock test = %+v", test)
	}
	limit := 1
	results, err := adapter.Search(context.Background(), SearchRequest{Query: "Show Name", MediaType: "series", Season: intPtrVal(2), Episode: intPtrVal(3), Limit: &limit})
	if err != nil || len(results) != 1 || lastQuery != "Show Name S02E03" {
		t.Fatalf("ipt mock search = %+v err=%v lastQuery=%q", results, err, lastQuery)
	}
	badConfig := Config{ID: "ipt-bad", Name: "IPT", Kind: "iptorrents", BaseURL: server.URL, Settings: map[string]any{"baseUrl": server.URL}, SecretSettings: map[string]any{"cookies": "pass=wrong"}, Priority: 20}
	_, err = NewIptorrentsAdapter(badConfig).Search(context.Background(), SearchRequest{Query: "x"})
	if apiErrCode(err) != "ipt_cookie_invalid" {
		t.Fatalf("ipt bad cookie err = %v", err)
	}
}

func intPtrVal(v int) *int { return &v }

func (c Caps) LimitMax() int {
	if c.Limits != nil {
		return c.Limits.Max
	}
	return 0
}

func TestTorznabAdapter(t *testing.T) {
	var mu sync.Mutex
	queries := map[string]map[string]string{}
	var capsAvailable = true
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path != "/api" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		query := map[string]string{}
		for key := range r.URL.Query() {
			query[key] = r.URL.Query().Get(key)
		}
		queries[query["t"]] = query
		w.Header().Set("content-type", "application/xml")
		if query["t"] == "caps" {
			if !capsAvailable {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte(`<caps><searching><search available="yes"/><tv-search available="yes"/><movie-search available="yes"/></searching><categories><category id="2000" name="Movies"/><category id="5000" name="TV"/></categories></caps>`))
			return
		}
		_, _ = w.Write([]byte(`<rss><channel><item>
			<title>Matrix (1999) 1080p</title>
			<guid>guid-1</guid>
			<link>https://example.invalid/info/1</link>
			<comments>https://example.invalid/comments/1</comments>
			<enclosure url="https://example.invalid/dl/1.torrent?x=1&amp;y=2" length="123" type="application/x-bittorrent"/>
			<size>1500000000</size>
			<pubDate>Sat, 01 Jan 2022 00:00:00 +0000</pubDate>
			<category>2000</category>
			<torznab:attr name="magneturl" value="magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567"/>
			<torznab:attr name="infohash" value="0123456789abcdef0123456789abcdef01234567"/>
			<torznab:attr name="seeders" value="12"/>
			<torznab:attr name="peers" value="3"/>
			<torznab:attr name="grabs" value="40"/>
			<torznab:attr name="freeleech" value="1"/>
			<torznab:attr name="size" value="2000"/>
		</item></channel></rss>`))
	}))
	defer server.Close()

	config := Config{ID: "torz", Name: "Torznab", Kind: "torznab", BaseURL: server.URL, APIKey: strPtr("key"), Priority: 30, Enabled: true}
	adapter := NewTorznabAdapter(config)
	ctx := context.Background()
	caps, err := adapter.Caps(ctx)
	if err != nil || !caps.Search || !caps.TvSearch || !caps.MovieSearch || caps.MusicSearch || caps.BookSearch ||
		len(caps.Categories) != 2 || caps.Categories[0] != 2000 || !caps.TvRss {
		t.Fatalf("torznab caps = %+v err=%v", caps, err)
	}
	if queries["caps"]["apikey"] != "key" {
		t.Fatalf("torznab caps query = %v", queries["caps"])
	}
	if test := adapter.Test(ctx); !test.OK || test.Caps == nil {
		t.Fatalf("torznab test = %+v", test)
	}
	season := 2
	episode := 3
	tvdb := "81189"
	cat := []int{5000}
	results, err := adapter.Search(ctx, SearchRequest{Query: "Matrix", Season: &season, Episode: &episode, TvdbID: tvdb, Categories: cat})
	if err != nil || len(results) != 1 {
		t.Fatalf("torznab search = %+v err=%v", results, err)
	}
	query := queries["tvsearch"]
	if query["t"] != "tvsearch" || query["season"] != "2" || query["ep"] != "3" || query["tvdbid"] != "81189" ||
		query["cat"] != "5000" || query["apikey"] != "key" || query["limit"] != "100" || query["offset"] != "0" {
		t.Fatalf("torznab tvsearch query = %v", query)
	}
	item := results[0]
	if item.Title != "Matrix (1999) 1080p" || item.GUID != "guid-1" || item.InfoURL != "https://example.invalid/comments/1" ||
		item.DownloadURL != "https://example.invalid/dl/1.torrent?x=1&y=2" ||
		item.MagnetURL != "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567" ||
		item.InfoHash != "0123456789abcdef0123456789abcdef01234567" ||
		item.Size != 1500000000 || item.PublishDate != time.Date(2022, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli() ||
		len(item.Categories) != 1 || item.Categories[0] != 2000 ||
		item.Seeders == nil || *item.Seeders != 12 || item.Leechers == nil || *item.Leechers != 3 ||
		item.Grabs == nil || *item.Grabs != 40 || !item.Freeleech || len(item.Flags) != 1 || item.Flags[0] != "freeleech" ||
		item.Attributes["size"] != "2000" || item.IndexerID != "torz" || item.IndexerName != "Torznab" || item.IndexerPriority != 30 {
		t.Fatalf("torznab item = %+v", item)
	}
	// Movie search branch.
	_, err = adapter.Search(ctx, SearchRequest{Query: "Matrix", ImdbID: "tt0133093"})
	if err != nil || queries["movie"]["imdbid"] != "tt0133093" || queries["movie"]["t"] != "movie" {
		t.Fatalf("torznab movie query = %v err=%v", queries["movie"], err)
	}
	// RSS.
	if _, err := adapter.RSS(ctx, []int{2000}); err != nil || queries["search"]["cat"] != "2000" {
		t.Fatalf("torznab rss query = %v err=%v", queries["search"], err)
	}
	// Caps failure: test returns error and search falls back to plain search.
	mu.Lock()
	capsAvailable = false
	mu.Unlock()
	if bad := adapter.Test(ctx); bad.OK || bad.Error == "" {
		t.Fatalf("torznab failing test = %+v", bad)
	}
	queriesCopy := map[string]map[string]string{}
	mu.Lock()
	for key, value := range queries {
		queriesCopy[key] = value
	}
	mu.Unlock()
	if _, err := adapter.Search(ctx, SearchRequest{Query: "Plain", Season: &season}); err != nil {
		t.Fatalf("torznab plain search: %v", err)
	}
	mu.Lock()
	if queries["search"]["t"] != "search" || queries["search"]["q"] != "Plain" {
		t.Fatalf("torznab fallback search query = %v", queries["search"])
	}
	mu.Unlock()
	_ = queriesCopy
	// Validation.
	if err := ValidateConfig("", "torznab", "https://x"); apiErrCode(err) != "invalid_indexer" || !strings.Contains(err.Error(), "Indexer name is required") {
		t.Fatalf("validate name err = %v", err)
	}
	if err := ValidateConfig("X", "torznab", "ftp://x"); apiErrCode(err) != "invalid_indexer" || !strings.Contains(err.Error(), "must be http(s)") {
		t.Fatalf("validate url err = %v", err)
	}
	if err := ValidateConfig("X", "nyaa", ""); err != nil {
		t.Fatalf("validate nyaa err = %v", err)
	}
}

func TestIndexerServicePersistenceAndHealth(t *testing.T) {
	raw := testutil.MigratedSQLite(t)
	box, err := secretbox.FromEnvOrFile(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	bus := events.New(raw, logger)
	service := NewService(Options{DB: raw, Logger: logger, Secrets: box, Events: bus})
	empty, err := service.List(ctx)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty list = %+v err=%v", empty, err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("t") == "caps" {
			_, _ = w.Write([]byte(`<caps><searching><search available="yes"/></searching><category id="2000"/></categories></caps>`))
			return
		}
		_, _ = w.Write([]byte(`<rss><channel><item><title>Result One</title><guid>g1</guid><size>100</size><pubDate>Sat, 01 Jan 2022 00:00:00 +0000</pubDate><category>2000</category></item></channel></rss>`))
	}))
	defer server.Close()

	apiKey := "plain-api-key"
	priority := 10
	saved, err := service.Save(ctx, SaveInput{
		Name: "Torznab", Kind: "torznab", BaseURL: server.URL, APIKey: &apiKey,
		Categories: map[string][]int{"movies": {2000}}, Settings: map[string]any{"region": "US"}, SettingsSet: true,
		Secrets: Secrets{"password": "secret-password", "cookies": "sid=1", "passkey": "pass-key", "rssUrl": ""}, SecretsSet: true,
		Priority: priority, Enabled: boolPtr(true), EnableMovies: boolPtr(true), EnableTv: boolPtr(false), EnableAnime: boolPtr(false),
	})
	if err != nil {
		t.Fatalf("save indexer: %v", err)
	}
	if saved.ID == "" || saved.Name != "Torznab" || saved.Kind != "torznab" || saved.BaseURL != server.URL ||
		saved.APIKey == nil || *saved.APIKey != "plain-api-key" || saved.Priority != 10 ||
		!saved.Enabled || !saved.EnableMovies || saved.EnableTv || saved.EnableAnime ||
		!saved.HasCredentials || saved.Health != nil || saved.LastTestAt != nil {
		t.Fatalf("saved indexer = %+v", saved)
	}
	savedJSON, _ := json.Marshal(saved)
	if strings.Contains(string(savedJSON), "secret-password") || strings.Contains(string(savedJSON), "sid=1") || strings.Contains(string(savedJSON), "pass-key") {
		t.Fatalf("saved indexer leaked secrets: %s", savedJSON)
	}
	categories, ok := saved.Categories.(map[string]any)
	if !ok || categories["movies"] == nil {
		t.Fatalf("saved categories = %#v", saved.Categories)
	}
	var settingsEnc, passwordEnc string
	if err := raw.QueryRow(ctx, `SELECT settings_enc, api_key_enc FROM indexers WHERE id = ?`, saved.ID).Scan(&settingsEnc, &passwordEnc); err != nil {
		t.Fatalf("read encrypted columns: %v", err)
	}
	decryptedKey, err := box.Decrypt(passwordEnc)
	if err != nil || string(decryptedKey) != "plain-api-key" {
		t.Fatalf("api key decrypt = %q err=%v", decryptedKey, err)
	}
	var secretMap map[string]any
	if err := box.DecryptJSON(settingsEnc, &secretMap); err != nil {
		t.Fatalf("settings decrypt: %v", err)
	}
	if secretMap["password"] != "secret-password" || secretMap["cookies"] != "sid=1" || secretMap["passkey"] != "pass-key" || secretMap["rssUrl"] != nil {
		t.Fatalf("secrets map = %v", secretMap)
	}
	internal, err := service.GetInternal(ctx, saved.ID)
	if err != nil || internal.SecretSettings["password"] != "secret-password" || internal.APIKey == nil || *internal.APIKey != "plain-api-key" {
		t.Fatalf("internal indexer = %+v err=%v", internal, err)
	}

	// Updating with partial secrets merges old secrets; omitted secrets and
	// apiKey keep existing encrypted values.
	updated, err := service.Save(ctx, SaveInput{
		ID: &saved.ID, Name: "Torznab Updated", Kind: "torznab", BaseURL: server.URL,
		Secrets: Secrets{"cookies": "sid=2"}, SecretsSet: true, Priority: 7,
	})
	if err != nil {
		t.Fatalf("update indexer: %v", err)
	}
	if updated.Name != "Torznab Updated" || updated.Priority != 7 || !updated.EnableMovies || !updated.EnableTv || !updated.EnableAnime ||
		updated.APIKey == nil || *updated.APIKey != "plain-api-key" || !updated.HasCredentials {
		t.Fatalf("updated indexer = %+v", updated)
	}
	internal, _ = service.GetInternal(ctx, saved.ID)
	if internal.SecretSettings["password"] != "secret-password" || internal.SecretSettings["cookies"] != "sid=2" || internal.SecretSettings["passkey"] != "pass-key" {
		t.Fatalf("merged secrets = %v", internal.SecretSettings)
	}
	// Omitting secrets keeps them; omitting settings keeps existing settings.
	kept, err := service.Save(ctx, SaveInput{ID: &saved.ID, Name: "Torznab Updated", Kind: "torznab", BaseURL: server.URL, Priority: 7, SettingsSet: false})
	if err != nil {
		t.Fatalf("second update: %v", err)
	}
	if kept.Settings == nil {
		t.Fatalf("settings were not preserved: %+v", kept)
	}
	internal, _ = service.GetInternal(ctx, saved.ID)
	if internal.SecretSettings["cookies"] != "sid=2" {
		t.Fatalf("secrets were not preserved: %v", internal.SecretSettings)
	}
	// Categories omitted are cleared to null.
	if kept.Categories != nil {
		t.Fatalf("categories should be null after omission: %#v", kept.Categories)
	}

	// Test stores health/caps and emits indexer.unavailable on failure.
	testRes, err := service.Test(ctx, saved.ID)
	if err != nil || !testRes.OK || testRes.Caps == nil || !testRes.Caps.Search || testRes.Error != "" || testRes.LatencyMs < 0 {
		t.Fatalf("test result = %+v err=%v", testRes, err)
	}
	var healthRaw, capsRaw string
	var lastTestAt int64
	if err := raw.QueryRow(ctx, `SELECT health, caps, last_test_at FROM indexers WHERE id = ?`, saved.ID).Scan(&healthRaw, &capsRaw, &lastTestAt); err != nil {
		t.Fatalf("read test columns: %v", err)
	}
	var healthMap map[string]any
	if err := json.Unmarshal([]byte(healthRaw), &healthMap); err != nil || healthMap["ok"] != true || healthMap["at"] == nil || healthMap["latencyMs"] == nil || healthMap["error"] != nil {
		t.Fatalf("health = %s err=%v", healthRaw, err)
	}
	if lastTestAt == 0 || !strings.Contains(capsRaw, `"search":true`) {
		t.Fatalf("caps/last_test_at = %s / %d", capsRaw, lastTestAt)
	}
	listed, err := service.List(ctx)
	if err != nil || len(listed) != 1 || listed[0].Health == nil || listed[0].LastTestAt == nil || *listed[0].LastTestAt != lastTestAt {
		t.Fatalf("listed after test = %+v err=%v", listed, err)
	}

	// Failing indexer: test records error and emits event.
	badBase := "http://127.0.0.1:1"
	bad, err := service.Save(ctx, SaveInput{ID: &saved.ID, Name: "Broken", Kind: "torznab", BaseURL: badBase, APIKey: &apiKey, Priority: 7})
	if err != nil {
		t.Fatalf("save broken: %v", err)
	}
	badTest, err := service.Test(ctx, bad.ID)
	if err != nil || badTest.OK || badTest.Error == "" || badTest.Caps != nil {
		t.Fatalf("bad test = %+v err=%v", badTest, err)
	}
	var eventPayload string
	if err := raw.QueryRow(ctx, `SELECT payload FROM events_outbox WHERE type = 'indexer.unavailable'`).Scan(&eventPayload); err != nil ||
		!strings.Contains(eventPayload, `"indexerId":"`+saved.ID+`"`) || !strings.Contains(eventPayload, `"name":"Broken"`) {
		t.Fatalf("unavailable event = %s err=%v", eventPayload, err)
	}
	if err := raw.QueryRow(ctx, `SELECT health FROM indexers WHERE id = ?`, saved.ID).Scan(&healthRaw); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(healthRaw), &healthMap); err != nil || healthMap["ok"] != false || healthMap["error"] == "" {
		t.Fatalf("failing health = %s err=%v", healthRaw, err)
	}

	// Search includes eligible indexers and reports failures.
	search, err := service.Search(ctx, "movie", SearchRequest{Query: "Result"})
	if err != nil || len(search.Errors) != 1 || search.Errors[0].Indexer != "Broken" || len(search.Results) != 0 {
		t.Fatalf("search outcome = %+v err=%v", search, err)
	}
	if err := service.Remove(ctx, saved.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Get(ctx, saved.ID); apiErrCode(err) != "not_found" {
		t.Fatalf("get after remove err = %v", err)
	}
	if _, err := service.Test(ctx, "nope"); apiErrCode(err) != "not_found" {
		t.Fatalf("test missing err = %v", err)
	}
}

func boolPtr(value bool) *bool    { return &value }
func strPtr(value string) *string { return &value }
