package indexers

import (
	"context"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
)

// TorznabAdapter implements torznab, newznab and custom XML feeds.
type TorznabAdapter struct {
	config Config
}

// NewTorznabAdapter creates a Torznab adapter.
func NewTorznabAdapter(config Config) *TorznabAdapter { return &TorznabAdapter{config: config} }

func (a *TorznabAdapter) url(params map[string]string) string {
	base := strings.TrimRight(a.config.BaseURL, "/")
	endpoint := base
	if !strings.HasSuffix(base, "/api") {
		endpoint = base + "/api"
	}
	values := url.Values{}
	values.Set("t", "caps")
	key := ""
	if a.config.APIKey != nil {
		key = *a.config.APIKey
	}
	values.Set("apikey", key)
	for name, value := range params {
		if value != "" {
			values.Set(name, value)
		}
	}
	return endpoint + "?" + values.Encode()
}

var torznabCategoryPattern = regexp.MustCompile(`<category\s+id="(\d+)"[^>]*>`)
var torznabSearchingPattern = regexp.MustCompile(`(?is)<searching>([\s\S]*?)</searching>`)
var torznabSearchAvail = regexp.MustCompile(`search available="yes"`)
var torznabTvSearchAvail = regexp.MustCompile(`tv-search available="yes"`)
var torznabMovieSearchAvail = regexp.MustCompile(`movie-search available="yes"`)
var torznabMusicSearchAvail = regexp.MustCompile(`music-search available="yes"`)
var torznabBookSearchAvail = regexp.MustCompile(`book-search available="yes"`)

func (a *TorznabAdapter) Caps(ctx context.Context) (Caps, error) {
	xml, err := requestText(ctx, a.url(nil), 20*time.Second, nil, nil)
	if err != nil {
		return Caps{}, err
	}
	categoryMatches := torznabCategoryPattern.FindAllStringSubmatch(xml, -1)
	categories := []int{}
	for _, match := range categoryMatches {
		if value, err := strconv.Atoi(match[1]); err == nil {
			categories = append(categories, value)
		}
	}
	searching := ""
	if match := torznabSearchingPattern.FindStringSubmatch(xml); len(match) > 1 {
		searching = match[1]
	}
	if len(categories) == 0 {
		categories = []int{2000, 5000}
	}
	return Caps{
		Search:      torznabSearchAvail.MatchString(searching),
		TvSearch:    torznabTvSearchAvail.MatchString(searching),
		MovieSearch: torznabMovieSearchAvail.MatchString(searching),
		MusicSearch: torznabMusicSearchAvail.MatchString(searching),
		BookSearch:  torznabBookSearchAvail.MatchString(searching),
		TvRss:       true,
		MovieRss:    true,
		Categories:  categories,
	}, nil
}

func (a *TorznabAdapter) Test(ctx context.Context) TestResult {
	caps, err := a.Caps(ctx)
	if err != nil {
		return TestResult{OK: false, Error: err.Error()}
	}
	return TestResult{OK: true, Caps: &caps}
}

func intListCSV(values []int) string {
	if len(values) == 0 {
		return ""
	}
	parts := make([]string, len(values))
	for i, value := range values {
		parts[i] = strconv.Itoa(value)
	}
	return strings.Join(parts, ",")
}

func (a *TorznabAdapter) Search(ctx context.Context, request SearchRequest) ([]Result, error) {
	var usable *Caps
	if capsValue, err := a.Caps(ctx); err == nil {
		usable = &capsValue
	}
	limit := 100
	if request.Limit != nil {
		limit = *request.Limit
	}
	offset := 0
	if request.Offset != nil {
		offset = *request.Offset
	}
	params := map[string]string{
		"t":      "search",
		"q":      request.Query,
		"limit":  strconv.Itoa(limit),
		"offset": strconv.Itoa(offset),
		"cat":    intListCSV(request.Categories),
	}
	if request.Season != nil && usable != nil && usable.TvSearch {
		params["t"] = "tvsearch"
		params["season"] = strconv.Itoa(*request.Season)
		if request.Episode != nil {
			params["ep"] = strconv.Itoa(*request.Episode)
		}
		if request.AbsoluteEpisode != nil {
			params["ep"] = strconv.Itoa(*request.AbsoluteEpisode)
		}
		if request.TvdbID != "" {
			params["tvdbid"] = request.TvdbID
		}
		if request.TmdbID != "" {
			params["tmdbid"] = request.TmdbID
		}
		if request.ImdbID != "" {
			params["imdbid"] = request.ImdbID
		}
	} else if usable != nil && usable.MovieSearch && (request.ImdbID != "" || request.TmdbID != "" || request.Query != "") {
		params["t"] = "movie"
		if request.ImdbID != "" {
			params["imdbid"] = request.ImdbID
		}
		if request.TmdbID != "" {
			params["tmdbid"] = request.TmdbID
		}
	}
	text, err := requestText(ctx, a.url(params), 30*time.Second, nil, nil)
	if err != nil {
		return nil, err
	}
	return a.ParseItems(text), nil
}

func (a *TorznabAdapter) RSS(ctx context.Context, categories []int) ([]Result, error) {
	text, err := requestText(ctx, a.url(map[string]string{"t": "search", "cat": intListCSV(categories)}), 30*time.Second, nil, nil)
	if err != nil {
		return nil, err
	}
	return a.ParseItems(text), nil
}

var torznabItemPattern = regexp.MustCompile(`(?is)<item>([\s\S]*?)</item>`)
var torznabEnclosurePattern = regexp.MustCompile(`<enclosure[^>]*url="([^"]+)"[^>]*\/?>`)
var torznabMagnetPattern = regexp.MustCompile(`<torznab:attr\s+name="magneturl"\s+value="([^"]+)"`)
var torznabInfoHashPattern = regexp.MustCompile(`<torznab:attr\s+name="infohash"\s+value="([^"]+)"`)
var torznabAttrPattern = regexp.MustCompile(`<torznab:attr\s+name="([^"]+)"\s+value="([^"]*)"`)
var torznabItemCategoryPattern = regexp.MustCompile(`<category>(\d+)</category>`)

func decodeXML(value string) string {
	replacer := strings.NewReplacer("&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", "\"", "&#39;", "'")
	return replacer.Replace(value)
}

func torznabTag(item, name string) string {
	pattern := regexp.MustCompile(`(?is)<` + regexp.QuoteMeta(name) + `[^>]*>([\s\S]*?)</` + regexp.QuoteMeta(name) + `>`)
	match := pattern.FindStringSubmatch(item)
	value := ""
	if len(match) > 1 {
		value = match[1]
	}
	cdata := regexp.MustCompile(`<!\[CDATA\[|\]\]>`)
	return decodeXML(strings.TrimSpace(cdata.ReplaceAllString(value, "")))
}

func parseFeedDate(value string) int64 {
	if value == "" {
		return time.Now().UnixMilli()
	}
	layouts := []string{
		time.RFC1123Z, time.RFC1123, time.RFC822Z, time.RFC822,
		"Mon, 2 Jan 2006 15:04:05 -0700", time.RFC3339,
	}
	for _, layout := range layouts {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed.UnixMilli()
		}
	}
	return time.Now().UnixMilli()
}

func atoiOrNil(value string) *int {
	if value == "" {
		return nil
	}
	parsed, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || parsed == 0 {
		return nil
	}
	return &parsed
}

func (a *TorznabAdapter) ParseItems(xml string) []Result {
	items := torznabItemPattern.FindAllStringSubmatch(xml, -1)
	results := make([]Result, 0, len(items))
	for _, match := range items {
		if len(match) < 2 {
			continue
		}
		item := match[1]
		enclosure := torznabEnclosurePattern.FindStringSubmatch(item)
		magnet := torznabMagnetPattern.FindStringSubmatch(item)
		infoHash := torznabInfoHashPattern.FindStringSubmatch(item)
		attrs := map[string]string{}
		for _, attr := range torznabAttrPattern.FindAllStringSubmatch(item, -1) {
			attrs[attr[1]] = attr[2]
		}
		cats := []int{}
		for _, category := range torznabItemCategoryPattern.FindAllStringSubmatch(item, -1) {
			if value, err := strconv.Atoi(category[1]); err == nil {
				cats = append(cats, value)
			}
		}
		sizeText := torznabTag(item, "size")
		if sizeText == "" {
			sizeText = attrs["size"]
		}
		size := int64(0)
		if sizeText != "" {
			if parsed, err := strconv.ParseFloat(sizeText, 64); err == nil {
				size = int64(parsed)
			}
		}
		pub := torznabTag(item, "pubDate")
		publishDate := time.Now().UnixMilli()
		if pub != "" {
			publishDate = parseFeedDate(pub)
		}
		title := torznabTag(item, "title")
		link := torznabTag(item, "link")
		guid := torznabTag(item, "guid")
		if guid == "" {
			guid = link
		}
		if guid == "" {
			guid = a.config.ID + ":" + title
		}
		result := Result{
			Title: title, GUID: guid, InfoURL: torznabTag(item, "comments"),
			InfoHash: func() string {
				if len(infoHash) > 1 {
					return infoHash[1]
				}
				return ""
			}(),
			Size: size, PublishDate: publishDate, Categories: cats,
			IndexerID: a.config.ID, IndexerName: a.config.Name, IndexerPriority: a.config.Priority,
			Freeleech:  attrs["freeleech"] == "1" || attrs["downloadvolumefactor"] == "0",
			Attributes: attrs,
		}
		if result.InfoURL == "" {
			result.InfoURL = link
		}
		if len(enclosure) > 1 && enclosure[1] != "" {
			result.DownloadURL = decodeXML(enclosure[1])
		}
		if len(magnet) > 1 {
			result.MagnetURL = decodeXML(magnet[1])
		}
		if attrs["seeders"] != "" || attrs["seed"] != "" {
			value := attrs["seeders"]
			if value == "" {
				value = attrs["seed"]
			}
			if parsed, err := strconv.Atoi(strings.TrimSpace(value)); err == nil && parsed != 0 {
				result.Seeders = &parsed
			}
		}
		if value := attrs["peers"]; value != "" {
			if parsed, err := strconv.Atoi(strings.TrimSpace(value)); err == nil && parsed != 0 {
				result.Leechers = &parsed
			}
		}
		if value := attrs["grabs"]; value != "" {
			if parsed, err := strconv.Atoi(strings.TrimSpace(value)); err == nil && parsed != 0 {
				result.Grabs = &parsed
			}
		}
		if result.Freeleech {
			result.Flags = []string{"freeleech"}
		} else {
			result.Flags = []string{}
		}
		results = append(results, result)
	}
	return results
}

func (a *TorznabAdapter) FetchTorrent(ctx context.Context, rawURL string) ([]byte, error) {
	return requestBuffer(ctx, rawURL, 30*time.Second, nil)
}

// ValidateConfig mirrors validateIndexerConfig.
func ValidateConfig(name, kind, baseURL string) error {
	if name == "" {
		return apierr.New("invalid_indexer", "Indexer name is required", 400, nil)
	}
	if kind == "nyaa" || kind == "iptorrents" {
		return nil
	}
	if baseURL == "" || !(strings.HasPrefix(baseURL, "http://") || strings.HasPrefix(baseURL, "https://")) {
		return apierr.New("invalid_indexer", "Indexer base URL must be http(s)", 400, nil)
	}
	return nil
}
