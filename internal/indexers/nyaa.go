package indexers

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/htmlutil"
)

// NyaaAdapter searches nyaa.si HTML and RSS.
type NyaaAdapter struct {
	config   Config
	base     string
	category string
	sort     string
}

// NewNyaaAdapter creates a Nyaa adapter.
func NewNyaaAdapter(config Config) *NyaaAdapter {
	settings, _ := config.Settings.(map[string]any)
	base := ""
	if settings != nil {
		if value, ok := settings["baseUrl"].(string); ok {
			base = value
		}
	}
	if base == "" {
		base = "https://nyaa.si"
	}
	base = strings.TrimRight(base, "/")
	category := "1_2"
	if settings != nil {
		if value, ok := settings["category"].(string); ok {
			category = value
		}
	}
	sort := "seeders"
	if settings != nil {
		if value, ok := settings["sort"].(string); ok {
			sort = value
		}
	}
	return &NyaaAdapter{config: config, base: base, category: category, sort: sort}
}

func (a *NyaaAdapter) Caps(ctx context.Context) (Caps, error) {
	return Caps{
		Search: true, TvSearch: true, MovieSearch: true, MusicSearch: false, BookSearch: false,
		AnimeSearch: true, TvRss: true, MovieRss: true, Categories: []int{5070, 2000},
		Limits: &Limits{Default: 75, Max: 75},
	}, nil
}

var nyaaItemPattern = regexp.MustCompile(`<item>`)

func (a *NyaaAdapter) Test(ctx context.Context) TestResult {
	target := fmt.Sprintf("%s/?page=rss&c=%s&f=0", a.base, a.category)
	text, err := requestText(ctx, target, 20*time.Second, nil, nil)
	if err != nil {
		return TestResult{OK: false, Error: err.Error()}
	}
	if len(nyaaItemPattern.FindAllStringIndex(text, -1)) == 0 {
		return TestResult{OK: false, Error: "Feed returned no items"}
	}
	caps, _ := a.Caps(ctx)
	return TestResult{OK: true, Caps: &caps}
}

func (a *NyaaAdapter) Search(ctx context.Context, request SearchRequest) ([]Result, error) {
	query := BuildQuery(request)
	fetchPage := func(term, sort string) ([]Result, error) {
		params := url.Values{}
		params.Set("c", a.category)
		params.Set("f", "0")
		if sort == "seeders" {
			params.Set("s", "seeders")
		} else {
			params.Set("s", "id")
		}
		params.Set("o", "desc")
		if term != "" {
			params.Set("q", term)
		}
		text, err := requestText(ctx, a.base+"/?"+params.Encode(), 25*time.Second, nil, nil)
		if err != nil {
			return nil, err
		}
		return ParseNyaaSearch(text, a.base, a.config), nil
	}
	results, err := fetchPage(query, a.sort)
	if err != nil {
		return nil, err
	}
	if len(results) > 0 {
		return results, nil
	}
	titleOnly := BuildQuery(SearchRequest{
		Query: request.Query, MediaType: request.MediaType, Season: request.Season,
		Episode: nil, AbsoluteEpisode: nil, PackType: "",
	})
	if titleOnly != "" && titleOnly != query {
		return fetchPage(titleOnly, "date")
	}
	return results, nil
}

func (a *NyaaAdapter) ResolveByTitle(ctx context.Context, title string) (*Result, error) {
	limit := 75
	results, err := a.Search(ctx, SearchRequest{Query: title, Limit: &limit})
	if err != nil {
		return nil, err
	}
	return BestTitleMatch(results, title), nil
}

func (a *NyaaAdapter) RSS(ctx context.Context, categories []int) ([]Result, error) {
	target := fmt.Sprintf("%s/?page=rss&c=%s&f=0", a.base, a.category)
	text, err := requestText(ctx, target, 25*time.Second, nil, nil)
	if err != nil {
		return nil, err
	}
	return ParseNyaaRss(text, a.base, a.config), nil
}

func (a *NyaaAdapter) FetchTorrent(ctx context.Context, rawURL string) ([]byte, error) {
	return requestBuffer(ctx, rawURL, 30*time.Second, nil)
}

var quoteStripper = strings.NewReplacer("'", "", "\u2019", "", "\u2018", "", "`", "", "\u201c", "", "\u201d", "")
var querySplitPattern = regexp.MustCompile(`[:\-]`)
var multiSpacePattern = regexp.MustCompile(`\s{2,}`)

// BuildQuery mirrors buildQuery in indexers/nyaa.ts.
func BuildQuery(request SearchRequest) string {
	base := strings.TrimSpace(request.Query)
	primary := strings.TrimSpace(querySplitPattern.Split(base, -1)[0])
	if len(primary) >= 3 {
		base = primary
	}
	base = strings.TrimSpace(multiSpacePattern.ReplaceAllString(quoteStripper.Replace(base), " "))
	base = strings.TrimSpace(base)
	if base == "" {
		return ""
	}
	if request.MediaType == "series" && request.Season != nil && request.Episode != nil {
		return fmt.Sprintf("%s S%02dE%02d", base, *request.Season, *request.Episode)
	}
	if request.MediaType == "series" && request.Season != nil {
		return fmt.Sprintf("%s S%02d", base, *request.Season)
	}
	if request.MediaType == "series" && request.PackType == "series" {
		return base + " Complete"
	}
	if request.MediaType == "anime" && request.PackType == "series" {
		return base + " Batch"
	}
	var episode *int
	if request.AbsoluteEpisode != nil {
		episode = request.AbsoluteEpisode
	} else if request.Season != nil && *request.Season <= 1 {
		episode = request.Episode
	}
	if episode == nil {
		return base
	}
	return fmt.Sprintf("%s %02d", base, *episode)
}

func mapNyaaCategory(categoryID string) int {
	if categoryID == "" {
		return 5070
	}
	if strings.HasPrefix(categoryID, "1_") {
		return 5070
	}
	if strings.HasPrefix(categoryID, "4_") {
		return 2000
	}
	return 5070
}

type nyaaResultFields struct {
	Title       string
	GUID        string
	InfoURL     string
	DownloadURL string
	Magnet      string
	Size        int64
	PublishDate int64
	CategoryID  string
	Seeders     *int
	Leechers    *int
	Grabs       *int
}

func nyaaResult(config Config, fields nyaaResultFields) Result {
	result := Result{
		Title: fields.Title, GUID: fields.GUID, InfoURL: fields.InfoURL,
		DownloadURL: fields.DownloadURL, MagnetURL: fields.Magnet,
		InfoHash: htmlutil.MagnetInfoHash(fields.Magnet), Size: fields.Size,
		PublishDate: fields.PublishDate, Categories: []int{mapNyaaCategory(fields.CategoryID)},
		IndexerID: config.ID, IndexerName: config.Name, IndexerPriority: config.Priority,
		Seeders: fields.Seeders, Leechers: fields.Leechers, Grabs: fields.Grabs,
		Freeleech: false, Flags: []string{}, Attributes: map[string]string{},
	}
	if fields.Seeders != nil {
		result.Attributes["seeders"] = strconv.Itoa(*fields.Seeders)
	}
	if fields.Leechers != nil {
		result.Attributes["peers"] = strconv.Itoa(*fields.Leechers)
	}
	if fields.Grabs != nil {
		result.Attributes["grabs"] = strconv.Itoa(*fields.Grabs)
	}
	return result
}

var nyaaRowPattern = regexp.MustCompile(`(?is)<tr[^>]*>([\s\S]*?)</tr>`)
var nyaaHeaderPattern = regexp.MustCompile(`(?i)<th[^>]*>`)
var nyaaViewPattern = regexp.MustCompile(`(?i)<a href="/view/(\d+)"([^>]*)>([\s\S]*?)</a>`)
var nyaaCommentsClass = regexp.MustCompile(`(?i)class="comments"`)
var nyaaTitleAttr = regexp.MustCompile(`(?i)title="([^"]*)"`)
var nyaaCategoryPattern = regexp.MustCompile(`(?i)<a href="/\?c=([\d_]+)"`)
var nyaaTorrentPattern = regexp.MustCompile(`(?i)href="(/download/\d+\.torrent)"`)
var nyaaMagnetPattern = regexp.MustCompile(`(?i)href="(magnet:\?[^"]+)"`)
var nyaaSizePattern = regexp.MustCompile(`(?i)<td class="text-center">([\d.,]+\s*[KMGT]i?B)</td>`)
var nyaaTimestampPattern = regexp.MustCompile(`(?i)data-timestamp="(\d+)"`)
var nyaaNumericPattern = regexp.MustCompile(`(?i)<td class="text-center">\s*([\d,]+)\s*</td>`)

func decodeNyaaTitle(attribute string) string {
	if attribute == "" {
		return ""
	}
	decoded := strings.TrimSpace(multiSpacePattern.ReplaceAllString(htmlutil.DecodeEntities(attribute), " "))
	return decoded
}

// ParseNyaaSearch parses nyaa.si HTML search results.
func ParseNyaaSearch(html, base string, config Config) []Result {
	rows := nyaaRowPattern.FindAllStringSubmatch(html, -1)
	results := []Result{}
	for _, match := range rows {
		if len(match) < 2 {
			continue
		}
		row := match[1]
		if nyaaHeaderPattern.MatchString(row) {
			continue
		}
		view := nyaaViewPattern.FindStringSubmatch(row)
		if len(view) < 4 {
			continue
		}
		if nyaaCommentsClass.MatchString(view[2]) {
			continue
		}
		id := view[1]
		title := ""
		if attr := nyaaTitleAttr.FindStringSubmatch(view[2]); len(attr) > 1 {
			title = decodeNyaaTitle(attr[1])
		}
		if title == "" {
			title = htmlutil.StripTags(view[3])
		}
		if title == "" {
			continue
		}
		categoryID := ""
		if category := nyaaCategoryPattern.FindStringSubmatch(row); len(category) > 1 {
			categoryID = category[1]
		}
		torrent := ""
		if match := nyaaTorrentPattern.FindStringSubmatch(row); len(match) > 1 {
			torrent = match[1]
		}
		magnet := ""
		if match := nyaaMagnetPattern.FindStringSubmatch(row); len(match) > 1 {
			magnet = match[1]
		}
		sizeText := ""
		if match := nyaaSizePattern.FindStringSubmatch(row); len(match) > 1 {
			sizeText = match[1]
		}
		timestamp := ""
		if match := nyaaTimestampPattern.FindStringSubmatch(row); len(match) > 1 {
			timestamp = match[1]
		}
		numbers := []int{}
		for _, match := range nyaaNumericPattern.FindAllStringSubmatch(row, -1) {
			value := strings.ReplaceAll(match[1], ",", "")
			if parsed, err := strconv.Atoi(value); err == nil {
				numbers = append(numbers, parsed)
			}
		}
		var seedersPtr, leechersPtr, grabsPtr *int
		if len(numbers) >= 3 {
			seeders := numbers[len(numbers)-3]
			leechers := numbers[len(numbers)-2]
			grabs := numbers[len(numbers)-1]
			seedersPtr, leechersPtr, grabsPtr = &seeders, &leechers, &grabs
		}
		publishDate := time.Now().UnixMilli()
		if timestamp != "" {
			if parsed, err := strconv.ParseInt(timestamp, 10, 64); err == nil {
				publishDate = parsed * 1000
			}
		}
		fields := nyaaResultFields{
			Title: title, GUID: base + "/view/" + id, InfoURL: base + "/view/" + id,
			Size: htmlutil.ParseSizeToBytes(sizeText), PublishDate: publishDate,
			CategoryID: categoryID, Seeders: seedersPtr, Leechers: leechersPtr, Grabs: grabsPtr,
		}
		if torrent != "" {
			fields.DownloadURL = htmlutil.AbsoluteURL(base, htmlutil.DecodeMagnet(torrent))
		}
		if magnet != "" {
			fields.Magnet = htmlutil.DecodeMagnet(magnet)
		}
		results = append(results, nyaaResult(config, fields))
	}
	return results
}

var nyaaRSSItemPattern = regexp.MustCompile(`(?is)<item>([\s\S]*?)</item>`)
var nyaaRSSMagnetPattern = regexp.MustCompile(`(?is)<nyaa:magnet>([\s\S]*?)</nyaa:magnet>`)

func parseNonZeroInt(value string) *int {
	if value == "" {
		return nil
	}
	parsed, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || parsed == 0 {
		return nil
	}
	return &parsed
}

// ParseNyaaRss parses the nyaa.si RSS feed.
func ParseNyaaRss(xml, base string, config Config) []Result {
	items := nyaaRSSItemPattern.FindAllStringSubmatch(xml, -1)
	results := []Result{}
	for _, match := range items {
		if len(match) < 2 {
			continue
		}
		item := match[1]
		title := htmlutil.XMLText(item, "title")
		if title == "" {
			continue
		}
		link := htmlutil.XMLText(item, "link")
		guid := htmlutil.XMLText(item, "guid")
		if guid == "" {
			guid = link
		}
		sizeText := htmlutil.XMLText(item, "nyaa:size")
		if sizeText == "" {
			sizeText = htmlutil.XMLText(item, "size")
		}
		seeders := parseNonZeroInt(htmlutil.XMLText(item, "nyaa:seeders"))
		leechers := parseNonZeroInt(htmlutil.XMLText(item, "nyaa:leechers"))
		grabs := parseNonZeroInt(htmlutil.XMLText(item, "nyaa:downloads"))
		categoryText := strings.ToLower(htmlutil.XMLText(item, "nyaa:category"))
		pub := htmlutil.XMLText(item, "pubDate")
		published := time.Now().UnixMilli()
		if pub != "" {
			published = parseFeedDate(pub)
		}
		categoryID := ""
		if strings.HasPrefix(categoryText, "anime") {
			categoryID = "1_2"
		} else if strings.HasPrefix(categoryText, "live action") {
			categoryID = "4_0"
		}
		magnet := ""
		if magnetMatch := nyaaRSSMagnetPattern.FindStringSubmatch(item); len(magnetMatch) > 1 {
			magnet = htmlutil.DecodeMagnet(strings.TrimSpace(magnetMatch[1]))
		}
		resultGUID := guid
		if resultGUID == "" {
			resultGUID = base + "/view/unknown"
		}
		fields := nyaaResultFields{
			Title: title, GUID: resultGUID, InfoURL: guid, DownloadURL: link,
			Magnet: magnet, Size: htmlutil.ParseSizeToBytes(sizeText), PublishDate: published,
			CategoryID: categoryID, Seeders: seeders, Leechers: leechers, Grabs: grabs,
		}
		results = append(results, nyaaResult(config, fields))
	}
	return results
}

var _ Adapter = (*NyaaAdapter)(nil)
var _ TorrentFetcher = (*NyaaAdapter)(nil)
var _ TitleResolver = (*NyaaAdapter)(nil)
