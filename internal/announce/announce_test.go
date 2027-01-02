package announce

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/faaaaq/whydah/internal/acquisition"
	"github.com/faaaaq/whydah/internal/catalog"
	"github.com/faaaaq/whydah/internal/filters"
	"github.com/faaaaq/whydah/internal/indexers"
	"github.com/faaaaq/whydah/internal/release"
	"github.com/faaaaq/whydah/internal/search"
	"github.com/faaaaq/whydah/internal/testutil"
)

func TestParseAnnounceLine(t *testing.T) {
	parsed := ParseAnnounceLine("New: [TV] Show.Name.S01E02.1080p.WEB-DL-GRP [1.4 GB]", nil)
	if parsed.Title != "Show.Name.S01E02.1080p.WEB-DL-GRP" || parsed.Category == nil || *parsed.Category != "TV" ||
		parsed.SizeBytes == nil || *parsed.SizeBytes <= 1_300_000_000 || parsed.Freeleech {
		t.Fatalf("parsed = %+v", parsed)
	}
	parsed = ParseAnnounceLine("[New] [Movies] Movie.2024.2160p.REMUX-GRP [Freeleech]", nil)
	if !parsed.Freeleech || !strings.HasPrefix(parsed.Title, "Movie.2024") || parsed.Category == nil || *parsed.Category != "Movies" {
		t.Fatalf("freeleech = %+v", parsed)
	}
	pattern := `^(?<group>\S+) :: (?<title>.+?) :: (?<size>[\d.]+[KMGT]i?B)$`
	parsed = ParseAnnounceLine("GRP :: Movie.2024.1080p :: 2.5GB", &pattern)
	if parsed.Title != "Movie.2024.1080p" || parsed.SizeBytes == nil || *parsed.SizeBytes <= 2_400_000_000 {
		t.Fatalf("custom = %+v", parsed)
	}
	bad := `([`
	parsed = ParseAnnounceLine("[TV] Show.S01E01-GRP", &bad)
	if parsed.Title != "Show.S01E01-GRP" {
		t.Fatalf("invalid regex = %+v", parsed)
	}
	line := "\u000355[Anime]\u000310 Digimon Data Squad 2006 S01E01 VOSTFR 480p WEB-DL H264-2B1C - https://www.iptorrents.com/details.php?id=7905380 -\u000344 116.61 MB"
	parsed = ParseAnnounceLine(line, nil)
	if parsed.Category == nil || *parsed.Category != "Anime" ||
		parsed.Title != "Digimon Data Squad 2006 S01E01 VOSTFR 480p WEB-DL H264-2B1C" ||
		parsed.SizeBytes == nil || *parsed.SizeBytes <= 116_000_000 ||
		parsed.DetailsURL == nil || *parsed.DetailsURL != "https://www.iptorrents.com/details.php?id=7905380" {
		t.Fatalf("iptorrents = %+v", parsed)
	}
	preset := IrcPreset(strPtr("iptorrents"))
	if preset == nil || preset.Host != "irc.iptorrents.com" || len(preset.Channels) != 1 || preset.Channels[0] != "#ipt.announce" || preset.RequiresAccount {
		t.Fatalf("preset = %+v", preset)
	}
	parsed = ParseAnnounceLine(line, &preset.Regex)
	if parsed.Title != "Digimon Data Squad 2006 S01E01 VOSTFR 480p WEB-DL H264-2B1C" || parsed.SizeBytes == nil || *parsed.SizeBytes <= 116_000_000 {
		t.Fatalf("preset parsed = %+v", parsed)
	}
}

func TestFilterPresetsAndBindings(t *testing.T) {
	dualAnime := release.ParseReleaseName("[EMBER] Frieren - 12 [1080p] [Dual-Audio].mkv", release.ParseContext{Anime: true})
	dualAnime.Categories = []int{5070}
	japAnime := release.ParseReleaseName("[SubsPlease] Frieren - 12 (1080p).mkv", release.ParseContext{Anime: true})
	japAnime.Categories = []int{5070}
	preset := FilterPresets[0].Filter
	result := EvaluateFilter(preset, FilterContext{Release: dualAnime})
	if !result.Matched || result.Score <= 0 {
		t.Fatalf("dual = %+v", result)
	}
	result = EvaluateFilter(preset, FilterContext{Release: japAnime})
	if result.Matched || !strings.Contains(result.Reason, "Rejected") {
		t.Fatalf("japanese = %+v", result)
	}
	movie4k := release.ParseReleaseName("Movie.2024.2160p.WEB-DL.DV.HDR.x265-GRP", release.ParseContext{})
	nested := filters.Node{Type: "group", Logic: "or", Children: []filters.Node{
		{Type: "condition", Field: "resolution", Operator: "is", Value: 2160},
		{Type: "condition", Field: "freeleech", Operator: "is", Value: true},
	}}
	if !EvaluateFilter(nested, FilterContext{Release: movie4k}).Matched {
		t.Fatal("nested or failed")
	}
	japAnime.Resolution = 720
	if EvaluateFilter(nested, FilterContext{Release: japAnime}).Matched {
		t.Fatal("nested or accepted")
	}
	movie4k.Categories = []int{2040}
	if !EvaluateFilter(FilterPresets[1].Filter, FilterContext{Release: movie4k}).Matched {
		t.Fatal("4k hdr preset failed")
	}

	if !reflect.DeepEqual(FilterSourceIds([]any{map[string]any{"type": "indexer", "indexerId": "abc"}}), []string{"indexer:abc"}) ||
		!reflect.DeepEqual(FilterSourceIds([]any{"src1", map[string]any{"sourceId": "src2"}}), []string{"src1", "src2"}) ||
		len(FilterSourceIds(nil)) != 0 {
		t.Fatal("source ids")
	}
	indexerID := "ipt"
	source := AnnounceSourceRecord{ID: "src1", Kind: "irc", Name: "IPT IRC", IndexerID: &indexerID, Settings: map[string]any{"indexerId": "ipt"}, Enabled: true}
	if !FilterApplies([]string{}, source) || !FilterApplies([]string{"src1"}, source) ||
		!FilterApplies([]string{"indexer:ipt"}, source) || FilterApplies([]string{"other"}, source) {
		t.Fatal("filter applies")
	}
}

type fakeIrcAdapter struct {
	found       *indexers.Result
	rssResults  []indexers.Result
	resolveFunc func(title string) *indexers.Result
	requests    []indexers.SearchRequest
	mu          sync.Mutex
}

func (f *fakeIrcAdapter) Caps(ctx context.Context) (indexers.Caps, error) {
	return indexers.Caps{}, nil
}
func (f *fakeIrcAdapter) Test(ctx context.Context) indexers.TestResult {
	return indexers.TestResult{OK: true}
}
func (f *fakeIrcAdapter) Search(ctx context.Context, request indexers.SearchRequest) ([]indexers.Result, error) {
	f.mu.Lock()
	f.requests = append(f.requests, request)
	f.mu.Unlock()
	if f.found != nil {
		return []indexers.Result{*f.found}, nil
	}
	return nil, nil
}
func (f *fakeIrcAdapter) RSS(ctx context.Context, categories []int) ([]indexers.Result, error) {
	return f.rssResults, nil
}
func (f *fakeIrcAdapter) ResolveByTitle(ctx context.Context, title string) (*indexers.Result, error) {
	if f.resolveFunc != nil {
		return f.resolveFunc(title), nil
	}
	if f.found != nil {
		copy := *f.found
		copy.Title = title
		return &copy, nil
	}
	return nil, nil
}

type fakeProvider struct {
	adapter *fakeIrcAdapter
	err     error
}

func (f *fakeProvider) AdapterFor(ctx context.Context, id string) (indexers.Adapter, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.adapter, nil
}
func (f *fakeProvider) Search(ctx context.Context, kind string, request indexers.SearchRequest) (indexers.SearchOutcome, error) {
	return indexers.SearchOutcome{Results: []indexers.Result{}, Errors: []indexers.SearchError{}}, nil
}

type fakeAcquisition struct {
	active map[string]bool
	grabs  []fakeGrab
}

type fakeGrab struct {
	itemID     string
	title      string
	episodeIDs []string
}

func (f *fakeAcquisition) HasActiveEpisode(ctx context.Context, itemID string, episodeIDs []string) (bool, error) {
	for _, id := range episodeIDs {
		if f.active[id] {
			return true, nil
		}
	}
	return false, nil
}
func (f *fakeAcquisition) ActiveReleaseTitles(ctx context.Context, itemID string) (map[string]bool, error) {
	return map[string]bool{}, nil
}
func (f *fakeAcquisition) GrabParsed(ctx context.Context, itemID string, rel release.ParsedRelease, source string, extra acquisition.GrabExtra) (acquisition.GrabResult, error) {
	f.grabs = append(f.grabs, fakeGrab{itemID: itemID, title: rel.Title, episodeIDs: extra.EpisodeIDs})
	if f.active == nil {
		f.active = map[string]bool{}
	}
	for _, id := range extra.EpisodeIDs {
		f.active[id] = true
	}
	return acquisition.GrabResult{}, nil
}
func (f *fakeAcquisition) GrabStandalone(ctx context.Context, rel release.ParsedRelease, source string, opts acquisition.GrabStandaloneOptions) (acquisition.GrabResult, error) {
	return acquisition.GrabResult{}, nil
}

func setupAnnounceLibrary(t *testing.T, airDate int64) (*Service, *fakeProvider, *fakeAcquisition, *[]search.SearchOptions, func()) {
	t.Helper()
	raw := testutil.MigratedSQLite(t)
	ctx := context.Background()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := catalog.SeedDefaults(ctx, raw, []string{"movie", "series", "anime"}); err != nil {
		t.Fatal(err)
	}
	catalogSvc := catalog.NewService(raw)
	upgrade := false
	cutoff := 10
	if _, err := catalogSvc.SaveQualityProfile(ctx, catalog.SaveQualityProfileInput{
		ID: strPtr("hd"), Name: "HD-1080p", Items: []int{10}, CutoffQualityID: &cutoff, UpgradeAllowed: &upgrade,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(ctx,
		`INSERT INTO library_items (id, kind, title, sort_title, year, status, monitored, quality_profile_id, added_at, updated_at)
		 VALUES (?, 'series', 'Abbott Elementary', 'abbott elementary', 2021, 'continuing', 1, 'hd', ?, ?)`,
		"item-abbott", airDate, airDate); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(ctx,
		`INSERT INTO episodes (id, item_id, season_number, episode_number, air_date, title, monitored, has_file, mapping_source, mapping_confidence)
		 VALUES (?, ?, 6, 8, ?, 'Parents', 1, 0, 'provider', 'high')`,
		"ep-s06e08", "item-abbott", airDate); err != nil {
		t.Fatal(err)
	}
	fixedNow := int64(2_000_000_000_000)
	adapter := &fakeIrcAdapter{resolveFunc: func(title string) *indexers.Result {
		return &indexers.Result{
			Title: title, GUID: "guid:" + title, DownloadURL: "https://tracker.example/download/1",
			Size: 1_500_000_000, PublishDate: fixedNow, Categories: []int{5030}, IndexerID: "idx",
			IndexerName: "IPTorrents", IndexerPriority: 25, Flags: []string{}, Attributes: map[string]string{},
		}
	}}
	provider := &fakeProvider{adapter: adapter}
	searchSvc := search.NewService(search.Options{
		DB: raw, Logger: logger, Catalog: catalogSvc, Indexers: provider, Now: func() int64 { return fixedNow },
	})
	// A separate provider for search would be needed for search calls; announced
	// evaluation does not touch it.
	acq := &fakeAcquisition{active: map[string]bool{}}
	searches := []search.SearchOptions{}
	service := NewService(Options{
		DB: raw, Logger: logger, Indexers: provider, Acquisition: acq, Search: searchSvc,
		RequestSearch: func(ctx context.Context, itemID string, season *int, episode *int, scope string) error {
			searches = append(searches, search.SearchOptions{Season: season, Episode: episode, Scope: scope})
			return nil
		},
		Now: func() int64 { return fixedNow },
	})
	return service, provider, acq, &searches, func() {}
}

func TestAnnounceAcquireGrabsOnceAndSkipsBurst(t *testing.T) {
	fixedNow := int64(2_000_000_000_000)
	service, _, acq, _, cleanup := setupAnnounceLibrary(t, fixedNow-86_400_000)
	defer cleanup()
	ctx := context.Background()
	source := AnnounceSourceRecord{
		ID: "source-ipt", Kind: "irc", Name: "IPTorrents IRC", IndexerID: strPtr("idx"),
		Settings: map[string]any{"host": "irc.example", "channels": []any{"#announce"}, "indexerId": "idx"}, Enabled: true,
	}
	if _, err := service.SaveFilter(ctx, SaveFilterInput{
		Name: "IPT acquire", SourceIDs: []string{source.ID},
		Filter: filters.Node{Type: "group", Logic: "and", Children: []filters.Node{
			{Type: "condition", Field: "resolution", Operator: "greaterThan", Value: 0},
		}},
		Action: AnnouncementAction{Type: "acquire"},
	}); err != nil {
		t.Fatal(err)
	}
	first, err := service.HandleIrcLine(ctx, source, "New: [TV] Abbott.Elementary.S06E08.1080p.WEB.h264-ETHEL [1.4 GB]")
	if err != nil {
		t.Fatalf("first line: %v", err)
	}
	if first.Matched != 1 || first.Grabbed != 1 || len(acq.grabs) != 1 {
		t.Fatalf("first = %+v grabs=%+v", first, acq.grabs)
	}
	if acq.grabs[0].itemID != "item-abbott" || !reflect.DeepEqual(acq.grabs[0].episodeIDs, []string{"ep-s06e08"}) {
		t.Fatalf("grab = %+v", acq.grabs[0])
	}
	second, err := service.HandleIrcLine(ctx, source, "New: [TV] Abbott.Elementary.S06E08.1080p.HEVC.x265-MeGusta [1.4 GB]")
	if err != nil {
		t.Fatal(err)
	}
	if second.Matched != 1 || second.Grabbed != 0 || len(acq.grabs) != 1 {
		t.Fatalf("second = %+v grabs=%+v", second, acq.grabs)
	}
}

func TestAnnounceAcquireRejectedQueuesSearch(t *testing.T) {
	fixedNow := int64(2_000_000_000_000)
	service, _, acq, searches, cleanup := setupAnnounceLibrary(t, fixedNow-86_400_000)
	defer cleanup()
	ctx := context.Background()
	source := AnnounceSourceRecord{
		ID: "source-ipt", Kind: "irc", Name: "IPTorrents IRC", IndexerID: strPtr("idx"),
		Settings: map[string]any{"host": "irc.example", "channels": []any{"#announce"}, "indexerId": "idx"}, Enabled: true,
	}
	if _, err := service.SaveFilter(ctx, SaveFilterInput{
		Name: "IPT acquire", SourceIDs: []string{source.ID},
		Filter: filters.Node{Type: "group", Logic: "and", Children: []filters.Node{
			{Type: "condition", Field: "resolution", Operator: "greaterThan", Value: 0},
		}},
		Action: AnnouncementAction{Type: "acquire"},
	}); err != nil {
		t.Fatal(err)
	}
	result, err := service.HandleIrcLine(ctx, source, "New: [TV] Abbott.Elementary.S06E08.720p.WEB.h264-ETHEL [700 MB]")
	if err != nil {
		t.Fatal(err)
	}
	if result.Matched != 1 || result.Grabbed != 0 || len(acq.grabs) != 0 {
		t.Fatalf("result = %+v grabs=%+v", result, acq.grabs)
	}
	if len(*searches) != 1 {
		t.Fatalf("searches = %+v", *searches)
	}
	entry := (*searches)[0]
	if entry.Scope != "episode" || entry.Season == nil || *entry.Season != 6 || entry.Episode == nil || *entry.Episode != 8 {
		t.Fatalf("search = %+v", entry)
	}
}

func TestIrcClientRegistersJoinsAndReceivesLines(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	var mu sync.Mutex
	lines := []string{}
	joined := []string{}
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		reader := bufio.NewReader(conn)
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			mu.Lock()
			lines = append(lines, line)
			mu.Unlock()
			if strings.HasPrefix(line, "NICK ") {
				_, _ = conn.Write([]byte(":fake 001 whydah :Welcome to FakeNet\r\n"))
			} else if strings.HasPrefix(line, "JOIN ") {
				channel := strings.TrimSpace(strings.TrimPrefix(line, "JOIN "))
				mu.Lock()
				joined = append(joined, channel)
				mu.Unlock()
				_, _ = conn.Write([]byte(":whydah!w@host JOIN " + channel + "\r\n"))
				time.Sleep(30 * time.Millisecond)
				_, _ = conn.Write([]byte(":announcer!a@b PRIVMSG #announce :New: [TV] Show.S01E01.1080p.WEB-DL-GRP [1.4 GB]\r\n"))
				_, _ = conn.Write([]byte("PING :keepalive\r\n"))
			} else if strings.HasPrefix(line, "QUIT") {
				return
			}
		}
	}()
	address := listener.Addr().(*net.TCPAddr)
	messages := make(chan IrcMessage, 4)
	client := NewIrcClient(IrcClientOptions{
		Host: "127.0.0.1", Port: address.Port, TLS: false, Nick: "whydah", Channels: []string{"#announce"},
		OnMessage: func(message IrcMessage) { messages <- message }, ConnectTimeoutMs: 5_000,
	})
	if err := client.Connect(); err != nil {
		t.Fatalf("connect: %v", err)
	}
	if !client.IsReady() {
		t.Fatal("not ready")
	}
	var message IrcMessage
	select {
	case message = <-messages:
	case <-time.After(3 * time.Second):
		t.Fatal("no message")
	}
	if message.Channel != "#announce" || !strings.Contains(message.Text, "Show.S01E01") {
		t.Fatalf("message = %+v", message)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		hasPong := false
		for _, line := range lines {
			if strings.HasPrefix(line, "PONG") {
				hasPong = true
			}
		}
		mu.Unlock()
		if hasPong {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if !reflect.DeepEqual(joined, []string{"#announce"}) {
		t.Fatalf("joined = %v", joined)
	}
	foundPong := false
	for _, line := range lines {
		if strings.HasPrefix(line, "PONG") {
			foundPong = true
		}
	}
	if !foundPong {
		t.Fatalf("lines = %v", lines)
	}
	client.Close()
	parsed := ParseAnnounceLine(message.Text, nil)
	if parsed.Title != "Show.S01E01.1080p.WEB-DL-GRP" {
		t.Fatalf("parsed = %+v", parsed)
	}
}

func TestEvaluatePresetMatchesDate(t *testing.T) {
	// Ensure audio filter compares language arrays.
	rel := release.ParseReleaseName("[EMBER] Frieren - 12 [1080p] [Dual-Audio].mkv", release.ParseContext{Anime: true})
	ctx := FilterContext{Release: rel}
	if val := fieldValue(ctx, "audioLanguage"); !reflect.DeepEqual(val, []string{"en", "ja"}) {
		t.Fatalf("audio languages = %#v", val)
	}
	result := EvaluateFilter(filters.Node{Type: "condition", Field: "audioLanguage", Operator: "is", Value: "ja"}, ctx)
	if !result.Matched {
		t.Fatalf("audio filter = %+v", result)
	}
}

func strPtr(v string) *string { return &v }
