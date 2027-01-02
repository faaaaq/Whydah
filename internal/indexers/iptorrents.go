package indexers

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/htmlutil"
)

const iptBrowserUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

// IptorrentsAdapter searches iptorrents.com with cookies or credentials.
type IptorrentsAdapter struct {
	config   Config
	base     string
	settings map[string]any
	secrets  map[string]any
	cookies  string
}

// NewIptorrentsAdapter creates an IPTorrents adapter.
func NewIptorrentsAdapter(config Config) *IptorrentsAdapter {
	settings, _ := config.Settings.(map[string]any)
	base := ""
	if settings != nil {
		if value, ok := settings["baseUrl"].(string); ok {
			base = value
		}
	}
	if base == "" {
		base = "https://iptorrents.com"
	}
	cookies := ""
	if config.SecretSettings != nil {
		if value, ok := config.SecretSettings["cookies"].(string); ok {
			cookies = value
		}
	}
	return &IptorrentsAdapter{
		config: config, base: strings.TrimRight(base, "/"), settings: settings,
		secrets: config.SecretSettings, cookies: cookies,
	}
}

func (a *IptorrentsAdapter) Caps(ctx context.Context) (Caps, error) {
	return Caps{
		Search: true, TvSearch: true, MovieSearch: true, MusicSearch: false, BookSearch: false,
		TvRss: true, MovieRss: true, Categories: []int{2000, 5000},
		Limits: &Limits{Default: 50, Max: 50},
	}, nil
}

func (a *IptorrentsAdapter) Test(ctx context.Context) TestResult {
	html, err := a.searchPage(ctx, "test")
	if err != nil {
		return TestResult{OK: false, Error: err.Error()}
	}
	rows := ParseIptorrentsTable(html, a.base, a.config)
	if len(rows) == 0 && !regexp.MustCompile(`do-login\.php`).MatchString(html) && LooksLoggedIn(html) {
		caps, _ := a.Caps(ctx)
		return TestResult{OK: true, Caps: &caps}
	}
	if len(rows) == 0 {
		return TestResult{OK: false, Error: "Not logged in (IPTorrents returned the sign-in page). Add credentials."}
	}
	caps, _ := a.Caps(ctx)
	return TestResult{OK: true, Caps: &caps}
}

var iptPenaltyPattern = regexp.MustCompile("['\u2018\u2019`]")
var iptNonWordPattern = regexp.MustCompile(`[^\p{L}\p{N}\s-]+`)
var iptSpacePattern = regexp.MustCompile(`\s+`)

// CleanSearchTerm mirrors cleanSearchTerm in iptorrents.ts.
func CleanSearchTerm(input string) string {
	value := iptPenaltyPattern.ReplaceAllString(input, "")
	value = strings.ReplaceAll(value, "&", " and ")
	value = iptNonWordPattern.ReplaceAllString(value, " ")
	value = iptSpacePattern.ReplaceAllString(value, " ")
	return strings.TrimSpace(value)
}

// LooksLoggedIn reports whether an IPTorrents page has a session.
func LooksLoggedIn(html string) bool {
	patterns := []*regexp.Regexp{
		regexp.MustCompile(`/t/\d+`),
		regexp.MustCompile(`(?i)logout\.php`),
		regexp.MustCompile(`(?i)class="tli`),
		regexp.MustCompile(`(?i)<table[^>]*id=["']?torrents`),
	}
	for _, pattern := range patterns {
		if pattern.MatchString(html) {
			return true
		}
	}
	return false
}

func (a *IptorrentsAdapter) Search(ctx context.Context, request SearchRequest) ([]Result, error) {
	query := CleanSearchTerm(request.Query)
	if request.MediaType == "series" && request.Season != nil && request.Episode != nil {
		query += " S" + pad2(*request.Season) + "E" + pad2(*request.Episode)
	} else if request.MediaType == "series" && request.Season != nil {
		query += " S" + pad2(*request.Season)
	} else if request.PackType == "series" && request.MediaType == "series" {
		query += " Complete"
	} else if request.AbsoluteEpisode != nil {
		query += " " + pad2(*request.AbsoluteEpisode)
	}
	html, err := a.searchPage(ctx, strings.TrimSpace(query))
	if err != nil {
		return nil, err
	}
	results := ParseIptorrentsTable(html, a.base, a.config)
	limit := 50
	if request.Limit != nil {
		limit = *request.Limit
	}
	if limit >= 0 && len(results) > limit {
		results = results[:limit]
	}
	return results, nil
}

func pad2(value int) string {
	if value < 10 {
		if value < 0 {
			return strconv.Itoa(value)
		}
		return "0" + strconv.Itoa(value)
	}
	return strconv.Itoa(value)
}

func (a *IptorrentsAdapter) ResolveByTitle(ctx context.Context, title string) (*Result, error) {
	limit := 20
	results, err := a.Search(ctx, SearchRequest{Query: title, Limit: &limit})
	if err != nil {
		return nil, err
	}
	return BestTitleMatch(results, title), nil
}

func (a *IptorrentsAdapter) RSS(ctx context.Context, categories []int) ([]Result, error) {
	rssURL := ""
	if a.secrets != nil {
		if value, ok := a.secrets["rssUrl"].(string); ok {
			rssURL = value
		}
	}
	if rssURL == "" && a.settings != nil {
		if value, ok := a.settings["rssUrl"].(string); ok {
			rssURL = value
		}
	}
	if rssURL == "" {
		return []Result{}, nil
	}
	text, err := requestText(ctx, rssURL, 25*time.Second, a.cookieHeaders(), nil)
	if err != nil {
		return nil, err
	}
	return ParseIptorrentsRss(text, a.base, a.config), nil
}

func (a *IptorrentsAdapter) FetchTorrent(ctx context.Context, rawURL string) ([]byte, error) {
	if err := a.ensureLogin(ctx); err != nil {
		return nil, err
	}
	return requestBuffer(ctx, rawURL, 30*time.Second, a.cookieHeaders())
}

func (a *IptorrentsAdapter) cookieHeaders() map[string]string {
	headers := map[string]string{
		"user-agent":      iptBrowserUA,
		"accept":          "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
		"accept-language": "en-US,en;q=0.9",
	}
	if a.cookies != "" {
		headers["cookie"] = a.cookies
	}
	return headers
}

func (a *IptorrentsAdapter) searchPage(ctx context.Context, query string) (string, error) {
	if err := a.ensureLogin(ctx); err != nil {
		return "", err
	}
	params := url.Values{}
	params.Set("q", query)
	return requestText(ctx, a.base+"/t?"+params.Encode(), 25*time.Second, a.cookieHeaders(), nil)
}

func (a *IptorrentsAdapter) ensureLogin(ctx context.Context) error {
	if a.cookies != "" {
		if a.sessionWorks(ctx) {
			return nil
		}
		return apierr.New("ipt_cookie_invalid", "IPTorrents session cookie is invalid or expired. Log in to IPTorrents in your browser and paste a fresh Cookie header (pass=. and uid=.).", http.StatusUnauthorized, nil)
	}
	username := ""
	if a.settings != nil {
		if value, ok := a.settings["username"].(string); ok {
			username = value
		}
	}
	password := ""
	if a.secrets != nil {
		if value, ok := a.secrets["password"].(string); ok {
			password = value
		}
	}
	if username == "" || password == "" {
		return apierr.New("ipt_not_configured", "IPTorrents now requires a Cloudflare Turnstile challenge for password login. Paste a browser session cookie instead (or configure a personal RSS URL).", http.StatusBadRequest, nil)
	}
	cookies, err := IptLogin(ctx, a.base, username, password)
	if err != nil {
		return apierr.New("ipt_login_failed", "IPTorrents password login was rejected. IPTorrents uses a Cloudflare Turnstile challenge that a background app cannot solve - paste a browser session cookie instead.", http.StatusUnauthorized, nil)
	}
	a.cookies = cookies
	return nil
}

func (a *IptorrentsAdapter) sessionWorks(ctx context.Context) bool {
	zero := 0
	text, err := requestText(ctx, a.base+"/t?q=", 20*time.Second, a.cookieHeaders(), &zero)
	if err != nil {
		return false
	}
	return LooksLoggedIn(text)
}

// IptLogin signs in with a username and password and returns the cookie jar.
func IptLogin(ctx context.Context, base, username, password string) (string, error) {
	values := url.Values{}
	values.Set("username", username)
	values.Set("password", password)
	values.Set("submit", "Log in")
	values.Set("torrents", "1")
	reqCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, base+"/do-login.php", strings.NewReader(values.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("content-type", "application/x-www-form-urlencoded")
	req.Header.Set("user-agent", "Mozilla/5.0 (X11; Linux x86_64) Whydah/0.1")
	req.Header.Set("referer", base+"/login.php")
	client := &http.Client{
		Timeout: 30 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	res, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, res.Body)
	setCookies := res.Header.Values("Set-Cookie")
	jar := []string{}
	for _, header := range setCookies {
		first := strings.TrimSpace(strings.Split(header, ";")[0])
		if first != "" {
			jar = append(jar, first)
		}
	}
	hasPass := false
	for _, cookie := range jar {
		if strings.HasPrefix(cookie, "pass=") {
			hasPass = true
			break
		}
	}
	if !hasPass {
		return "", apierr.New("ipt_login_failed", "IPTorrents password login was rejected (Cloudflare Turnstile may be required; use a pasted session cookie).", http.StatusUnauthorized, nil)
	}
	return strings.Join(jar, "; "), nil
}

var iptRelativeAgePattern = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)\s*(min(?:ute)?|hour|day|week|month|year)s?\s+ago`)
var iptYesterdayPattern = regexp.MustCompile(`(?i)yesterday`)

func relativeAgeMs(text string) *int64 {
	if match := iptRelativeAgePattern.FindStringSubmatch(text); len(match) > 1 {
		value, err := strconv.ParseFloat(match[1], 64)
		if err == nil {
			unit := strings.ToLower(match[2])
			ms := float64(365 * 86_400_000)
			switch {
			case strings.HasPrefix(unit, "min"):
				ms = 60_000
			case strings.HasPrefix(unit, "hour"):
				ms = 3_600_000
			case strings.HasPrefix(unit, "day"):
				ms = 86_400_000
			case strings.HasPrefix(unit, "week"):
				ms = 7 * 86_400_000
			case strings.HasPrefix(unit, "month"):
				ms = 30 * 86_400_000
			}
			value := time.Now().UnixMilli() - int64(value*ms)
			return &value
		}
	}
	if iptYesterdayPattern.MatchString(text) {
		value := time.Now().UnixMilli() - 86_400_000
		return &value
	}
	return nil
}

func classifyIptCategory(categoryText string) int {
	value := strings.ToLower(categoryText)
	if strings.Contains(value, "anime") {
		return 5070
	}
	if strings.Contains(value, "movie") {
		return 2000
	}
	if strings.Contains(value, "tv") || strings.Contains(value, "series") {
		return 5000
	}
	return 0
}

var iptTableStartPattern = regexp.MustCompile(`(?i)<table[^>]*id=["']?torrents`)
var iptRowPattern = regexp.MustCompile(`(?is)<tr[^>]*>[\s\S]*?</tr>`)
var iptAnchorPattern = regexp.MustCompile(`(?i)<a\b[^>]*href="([^"]+)"[^>]*>([\s\S]*?)</a>`)
var iptTorrentPathPattern = regexp.MustCompile(`/t/(\d+)(?:/[^?#]*)?$`)
var iptAnchorTitleAttr = regexp.MustCompile(`(?i)title="([^"]+)"`)
var iptDownloadTitlePattern = regexp.MustCompile(`(?i)^\[?download`)
var iptMagnetHref = regexp.MustCompile(`(?i)href="(magnet:\?[^"]+)"`)
var iptSizeCell = regexp.MustCompile(`(?i)<td[^>]*class="[^"]*\btsi\b[^"]*"[^>]*>([\s\S]*?)</td>`)
var iptSizeFallback = regexp.MustCompile(`(?i)([\d.,]+\s*[KMGT]i?B)`)
var iptDateCell = regexp.MustCompile(`(?i)<td[^>]*class="[^"]*\bttr\b[^"]*"[^>]*>([\s\S]*?)</td>`)
var iptDateFallback = regexp.MustCompile(`(\d{4}-\d{2}-\d{2}[ T]\d{2}:\d{2}(?::\d{2})?)`)
var iptSeedersCell = regexp.MustCompile(`(?i)<td[^>]*class="[^"]*\btsn\b[^"]*"[^>]*>\s*([\d,]+)\s*</td>`)
var iptLeechersCell = regexp.MustCompile(`(?i)<td[^>]*class="[^"]*\btle\b[^"]*"[^>]*>\s*([\d,]+)\s*</td>`)
var iptTdStart = regexp.MustCompile(`(?i)<td\b[^>]*>`)
var iptTdBoundary = regexp.MustCompile(`(?i)<td\b|</tr>|</td>`)
var iptImgAlt = regexp.MustCompile(`(?i)<img[^>]*alt="([^"]+)"`)
var iptCategoryHref = regexp.MustCompile(`(?i)<a href="/t\?([^"]*)"[^>]*>`)
var iptDownloadPrimary = regexp.MustCompile(`(?i)href="([^"]*download\.php/[^"]+\.torrent[^"]*)"`)
var iptDownloadSecondary = regexp.MustCompile(`(?i)href="([^"]*(?:download[^"]*\.torrent|download\.php\?torrent=\d+)[^"]*)"`)
var iptFreeleechPattern = regexp.MustCompile(`(?i)freeleech`)
var iptAbsolutePattern = regexp.MustCompile(`(?i)^https?:`)

func iptNumericCells(row string) []int {
	starts := iptTdStart.FindAllStringIndex(row, -1)
	out := []int{}
	for _, start := range starts {
		contentStart := start[1]
		boundaryPos := len(row)
		if loc := iptTdBoundary.FindStringIndex(row[contentStart:]); loc != nil {
			boundaryPos = contentStart + loc[0]
		}
		content := row[contentStart:boundaryPos]
		text := strings.TrimSpace(htmlutil.StripTags(content))
		if text == "" {
			continue
		}
		digitsOnly := true
		for _, r := range text {
			if (r < '0' || r > '9') && r != ',' {
				digitsOnly = false
				break
			}
		}
		if !digitsOnly {
			continue
		}
		value, err := strconv.Atoi(strings.ReplaceAll(text, ",", ""))
		if err == nil {
			out = append(out, value)
		}
	}
	return out
}

func parseIptDate(text string) (int64, bool) {
	trimmed := strings.TrimSpace(htmlutil.StripTags(text))
	layouts := []string{"2006-01-02 15:04:05", "2006-01-02T15:04:05", "2006-01-02 15:04", "2006-01-02T15:04"}
	for _, layout := range layouts {
		if parsed, err := time.ParseInLocation(layout, trimmed, time.Local); err == nil {
			return parsed.UnixMilli(), true
		}
	}
	if parsed, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return parsed.UnixMilli(), true
	}
	return 0, false
}

func parseIntOrNil(value string) *int {
	if value == "" {
		return nil
	}
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed == 0 {
		return nil
	}
	return &parsed
}

// ParseIptorrentsTable parses IPTorrents search result rows.
func ParseIptorrentsTable(html, base string, config Config) []Result {
	scope := html
	if loc := iptTableStartPattern.FindStringIndex(html); loc != nil {
		scope = html[loc[0]:]
	}
	rows := iptRowPattern.FindAllString(scope, -1)
	results := []Result{}
	for _, row := range rows {
		type linkInfo struct {
			id, title, href string
		}
		var link *linkInfo
		for _, anchor := range iptAnchorPattern.FindAllStringSubmatch(row, -1) {
			if len(anchor) < 3 {
				continue
			}
			href := htmlutil.DecodeEntities(anchor[1])
			match := iptTorrentPathPattern.FindStringSubmatch(href)
			if len(match) < 2 || strings.Contains(href, "?") {
				continue
			}
			text := strings.TrimSpace(htmlutil.DecodeEntities(htmlutil.StripTags(anchor[2])))
			title := text
			if title == "" {
				if titleAttr := iptAnchorTitleAttr.FindStringSubmatch(anchor[0]); len(titleAttr) > 1 {
					title = strings.TrimSpace(htmlutil.DecodeEntities(titleAttr[1]))
				}
			}
			if title == "" || iptDownloadTitlePattern.MatchString(title) {
				continue
			}
			if link == nil || len(title) > len(link.title) {
				link = &linkInfo{id: match[1], title: title, href: href}
			}
		}
		if link == nil {
			continue
		}
		id := link.id
		title := link.title
		magnet := ""
		if match := iptMagnetHref.FindStringSubmatch(row); len(match) > 1 {
			magnet = match[1]
		}
		sizeText := ""
		if match := iptSizeCell.FindStringSubmatch(row); len(match) > 1 {
			sizeText = match[1]
		} else if match := iptSizeFallback.FindStringSubmatch(row); len(match) > 1 {
			sizeText = match[1]
		}
		dateText := ""
		if match := iptDateCell.FindStringSubmatch(row); len(match) > 1 {
			dateText = match[1]
		} else if match := iptDateFallback.FindStringSubmatch(row); len(match) > 1 {
			dateText = match[1]
		}
		var parsedDate int64
		hasParsedDate := false
		if dateText != "" {
			parsedDate, hasParsedDate = parseIptDate(dateText)
		}
		relative := relativeAgeMs(htmlutil.StripTags(row))
		seeders := (*int)(nil)
		if match := iptSeedersCell.FindStringSubmatch(row); len(match) > 1 {
			seeders = parseIntOrNil(strings.ReplaceAll(match[1], ",", ""))
		}
		leechers := (*int)(nil)
		if match := iptLeechersCell.FindStringSubmatch(row); len(match) > 1 {
			leechers = parseIntOrNil(strings.ReplaceAll(match[1], ",", ""))
		}
		numbers := iptNumericCells(row)
		fallbackSeeders := seeders
		if fallbackSeeders == nil && len(numbers) >= 2 {
			value := numbers[len(numbers)-2]
			fallbackSeeders = &value
		}
		fallbackLeechers := leechers
		if fallbackLeechers == nil && len(numbers) >= 1 {
			value := numbers[len(numbers)-1]
			fallbackLeechers = &value
		}
		categoryText := ""
		if match := iptImgAlt.FindStringSubmatch(row); len(match) > 1 {
			categoryText = match[1]
		} else if match := iptCategoryHref.FindStringSubmatch(row); len(match) > 1 {
			categoryText = match[1]
		}
		category := classifyIptCategory(categoryText)
		freeleech := iptFreeleechPattern.MatchString(row)
		download := ""
		if match := iptDownloadPrimary.FindStringSubmatch(row); len(match) > 1 {
			download = match[1]
		} else if match := iptDownloadSecondary.FindStringSubmatch(row); len(match) > 1 {
			download = match[1]
		} else {
			download = "/download.php?torrent=" + id
		}
		publishDate := time.Now().UnixMilli()
		if hasParsedDate {
			publishDate = parsedDate
		} else if relative != nil {
			publishDate = *relative
		}
		infoPath := "/t/" + id
		if iptAbsolutePattern.MatchString(link.href) {
			infoPath = link.href
		}
		magnetDecoded := ""
		if magnet != "" {
			magnetDecoded = htmlutil.DecodeMagnet(magnet)
		}
		categories := []int{}
		if category != 0 {
			categories = []int{category}
		}
		attributes := map[string]string{}
		if fallbackSeeders != nil {
			attributes["seeders"] = strconv.Itoa(*fallbackSeeders)
		}
		if fallbackLeechers != nil {
			attributes["peers"] = strconv.Itoa(*fallbackLeechers)
		}
		flags := []string{}
		if freeleech {
			flags = []string{"freeleech"}
		}
		results = append(results, Result{
			Title: title, GUID: base + "/t/" + id,
			InfoURL:     htmlutil.AbsoluteURL(base, infoPath),
			DownloadURL: htmlutil.AbsoluteURL(base, htmlutil.DecodeMagnet(htmlutil.DecodeEntities(download))),
			MagnetURL:   magnetDecoded,
			InfoHash:    htmlutil.MagnetInfoHash(magnetDecoded),
			Size:        htmlutil.ParseSizeToBytes(sizeText), PublishDate: publishDate,
			Categories: categories, IndexerID: config.ID, IndexerName: config.Name, IndexerPriority: config.Priority,
			Seeders: fallbackSeeders, Leechers: fallbackLeechers, Freeleech: freeleech, Flags: flags, Attributes: attributes,
		})
	}
	return results
}

var iptRSSItemPattern = regexp.MustCompile(`(?is)<item>([\s\S]*?)</item>`)
var iptEnclosureTagPattern = regexp.MustCompile(`(?i)<enclosure[^>]*>`)
var iptEnclosureURLPattern = regexp.MustCompile(`url="([^"]+)"`)
var iptEnclosureLengthPattern = regexp.MustCompile(`length="(\d+)"`)

// ParseIptorrentsRss parses the personal RSS feed.
func ParseIptorrentsRss(xml, base string, config Config) []Result {
	items := iptRSSItemPattern.FindAllStringSubmatch(xml, -1)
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
		enclosureTag := ""
		if tag := iptEnclosureTagPattern.FindString(item); tag != "" {
			enclosureTag = tag
		}
		enclosureURL := ""
		if m := iptEnclosureURLPattern.FindStringSubmatch(enclosureTag); len(m) > 1 {
			enclosureURL = m[1]
		}
		size := int64(0)
		if m := iptEnclosureLengthPattern.FindStringSubmatch(enclosureTag); len(m) > 1 {
			if parsed, err := strconv.ParseInt(m[1], 10, 64); err == nil && parsed != 0 {
				size = parsed
			}
		}
		if size == 0 {
			size = htmlutil.ParseSizeToBytes(htmlutil.XMLText(item, "size"))
		}
		pub := htmlutil.XMLText(item, "pubDate")
		published := time.Now().UnixMilli()
		if pub != "" {
			published = parseFeedDate(pub)
		}
		category := htmlutil.XMLText(item, "category")
		downloadURL := link
		if enclosureURL != "" {
			downloadURL = htmlutil.DecodeEntities(enclosureURL)
		}
		categories := []int{}
		if mapped := classifyIptCategory(category); mapped != 0 {
			categories = []int{mapped}
		}
		freeleech := iptFreeleechPattern.MatchString(item)
		flags := []string{}
		if freeleech {
			flags = []string{"freeleech"}
		}
		results = append(results, Result{
			Title: title, GUID: guid, InfoURL: guid, DownloadURL: downloadURL,
			Size: size, PublishDate: published, Categories: categories,
			IndexerID: config.ID, IndexerName: config.Name, IndexerPriority: config.Priority,
			Freeleech: freeleech, Flags: flags, Attributes: map[string]string{},
		})
	}
	return results
}

var _ Adapter = (*IptorrentsAdapter)(nil)
var _ TorrentFetcher = (*IptorrentsAdapter)(nil)
var _ TitleResolver = (*IptorrentsAdapter)(nil)
