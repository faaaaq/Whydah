package music

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// PreviewTrack mirrors PreviewTrack.
type PreviewTrack struct {
	Position    int    `json:"position"`
	Title       string `json:"title"`
	Artist      string `json:"artist"`
	Album       string `json:"album"`
	AlbumArtist string `json:"albumArtist"`
	Year        *int   `json:"year"`
	TrackNumber int    `json:"trackNumber"`
	DiscNumber  int    `json:"discNumber"`
	DurationMs  int64  `json:"durationMs"`
	CoverURL    string `json:"coverUrl"`
	SourceURL   string `json:"sourceUrl"`
	SearchQuery string `json:"searchQuery"`
}

// LinkPreview mirrors LinkPreview.
type LinkPreview struct {
	Kind      string         `json:"kind"`
	Provider  string         `json:"provider"`
	Title     string         `json:"title"`
	SourceURL string         `json:"sourceUrl"`
	Tracks    []PreviewTrack `json:"tracks"`
}

// LinkDeps mirrors LinkDeps.
type LinkDeps struct {
	Fetch          func(ctx context.Context, req *http.Request) (*http.Response, error)
	YoutubedlpPath string
	Tidal          AudioSource
}

// ChartTrack mirrors ChartTrack.
type ChartTrack struct {
	Position    int    `json:"position"`
	Title       string `json:"title"`
	Artist      string `json:"artist"`
	Album       string `json:"album"`
	AlbumArtist string `json:"albumArtist"`
	DurationMs  int64  `json:"durationMs"`
	CoverURL    string `json:"coverUrl"`
	SourceURL   string `json:"sourceUrl"`
	SearchQuery string `json:"searchQuery"`
}

func parsePreviewYear(value any) *int {
	match := yearPattern.FindStringSubmatch(anyToString(value))
	if len(match) < 2 {
		return nil
	}
	parsed, err := strconv.Atoi(match[1])
	if err != nil {
		return nil
	}
	return &parsed
}

func linkFetch(reqCtx context.Context, fetch func(context.Context, *http.Request) (*http.Response, error)) func(*http.Request) (*http.Response, error) {
	if fetch != nil {
		return func(req *http.Request) (*http.Response, error) { return fetch(reqCtx, req) }
	}
	client := &http.Client{Timeout: 20 * time.Second}
	return client.Do
}

func linkFetchJSON(ctx context.Context, deps LinkDeps, rawURL string, timeout time.Duration) (map[string]any, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("accept", "application/json")
	req.Header.Set("user-agent", "Whydah/1.2")
	var response *http.Response
	if deps.Fetch != nil {
		response, err = deps.Fetch(reqCtx, req)
	} else {
		client := &http.Client{Timeout: timeout}
		response, err = client.Do(req)
	}
	if err != nil {
		return nil, errors.New("Could not reach " + parsed.Host + ": " + err.Error())
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, errors.New(parsed.Host + " returned HTTP " + strconv.Itoa(response.StatusCode))
	}
	var out map[string]any
	if err := json.NewDecoder(response.Body).Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

// DetectLink mirrors detectLink.
func DetectLink(raw string) (string, string) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "search", ""
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme == "" || parsed.Hostname() == "" {
		return "search", ""
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "open.spotify.com" || host == "play.spotify.com" {
		return "spotify", parsed.String()
	}
	if host == "deezer.com" || strings.HasSuffix(host, ".deezer.com") || host == "deezer.app.link" {
		return "deezer", parsed.String()
	}
	if host == "youtube.com" || strings.HasSuffix(host, ".youtube.com") || host == "youtu.be" || host == "music.youtube.com" {
		return "youtube", parsed.String()
	}
	return "deezer", parsed.String()
}

func deezerTrackToPreview(raw map[string]any, position int) PreviewTrack {
	artist := objMap(raw["artist"])
	album := objMap(raw["album"])
	title := strings.TrimSpace(valString(raw, "title"))
	artistName := strings.TrimSpace(valString(artist, "name"))
	trackNumber := int(numVal(firstAny(raw["track_position"], position)))
	if trackNumber == 0 {
		trackNumber = position
	}
	discNumber := int(numVal(firstAny(raw["disk_number"], 1)))
	if discNumber == 0 {
		discNumber = 1
	}
	cover := firstNonEmpty(strVal(album["cover_xl"]), strVal(album["cover_big"]))
	return PreviewTrack{
		Position: position, Title: title, Artist: artistName, Album: valString(album, "title"), AlbumArtist: artistName,
		TrackNumber: trackNumber, DiscNumber: discNumber,
		DurationMs: int64(math.Round(numVal(raw["duration"]) * 1000)), CoverURL: cover,
		SourceURL: valString(raw, "link"), SearchQuery: strings.TrimSpace(artistName + " " + title),
	}
}

var deezerLinkPattern = regexp.MustCompile(`deezer\.com/(?:(?:[a-z]{2,3})/)?(track|album|playlist|artist)/(\d+)`)

func resolveDeezerLink(ctx context.Context, deps LinkDeps, link string) (LinkPreview, error) {
	match := deezerLinkPattern.FindStringSubmatch(link)
	if len(match) < 3 {
		return LinkPreview{}, errors.New("Unrecognized Deezer link. Use a track, album, playlist or artist link.")
	}
	kind, id := match[1], match[2]
	if kind == "track" {
		raw, err := linkFetchJSON(ctx, deps, "https://api.deezer.com/track/"+id, 20*time.Second)
		if err != nil {
			return LinkPreview{}, err
		}
		if raw["error"] != nil {
			return LinkPreview{}, errors.New("Deezer does not have that track.")
		}
		track := deezerTrackToPreview(raw, 1)
		return LinkPreview{Kind: kind, Provider: "deezer", Title: track.Title, SourceURL: link, Tracks: []PreviewTrack{track}}, nil
	}
	if kind == "album" {
		raw, err := linkFetchJSON(ctx, deps, "https://api.deezer.com/album/"+id, 20*time.Second)
		if err != nil {
			return LinkPreview{}, err
		}
		if raw["error"] != nil {
			return LinkPreview{}, errors.New("Deezer does not have that album.")
		}
		artist := objMap(raw["artist"])
		albumArtist := strings.TrimSpace(valString(artist, "name"))
		albumTitle := strings.TrimSpace(valString(raw, "title"))
		cover := firstNonEmpty(strVal(raw["cover_xl"]), strVal(raw["cover_big"]))
		year := parsePreviewYear(raw["release_date"])
		tracksRaw := objList(objMap(raw["tracks"])["data"])
		if len(tracksRaw) > 200 {
			tracksRaw = tracksRaw[:200]
		}
		tracks := make([]PreviewTrack, 0, len(tracksRaw))
		for index, entry := range tracksRaw {
			trackArtist := valString(objMap(entry["artist"]), "name")
			if trackArtist == "" {
				trackArtist = albumArtist
			}
			title := strings.TrimSpace(valString(entry, "title"))
			position := index + 1
			trackNumber := int(numVal(firstAny(entry["track_position"], position)))
			if trackNumber == 0 {
				trackNumber = position
			}
			discNumber := int(numVal(firstAny(entry["disk_number"], 1)))
			if discNumber == 0 {
				discNumber = 1
			}
			tracks = append(tracks, PreviewTrack{
				Position: position, Title: title, Artist: trackArtist, Album: albumTitle, AlbumArtist: albumArtist,
				Year: year, TrackNumber: trackNumber, DiscNumber: discNumber,
				DurationMs: int64(math.Round(numVal(entry["duration"]) * 1000)), CoverURL: cover,
				SearchQuery: strings.TrimSpace(albumArtist + " " + title),
			})
		}
		if len(tracks) == 0 {
			return LinkPreview{}, errors.New("Deezer returned no tracks for that album.")
		}
		return LinkPreview{Kind: kind, Provider: "deezer", Title: strings.TrimSpace(albumArtist + " — " + albumTitle), SourceURL: link, Tracks: tracks}, nil
	}
	if kind == "playlist" {
		raw, err := linkFetchJSON(ctx, deps, "https://api.deezer.com/playlist/"+id, 20*time.Second)
		if err != nil {
			return LinkPreview{}, err
		}
		if raw["error"] != nil {
			return LinkPreview{}, errors.New("Deezer does not have that playlist.")
		}
		tracksRaw := objList(objMap(raw["tracks"])["data"])
		if len(tracksRaw) > 200 {
			tracksRaw = tracksRaw[:200]
		}
		tracks := make([]PreviewTrack, 0, len(tracksRaw))
		for index, entry := range tracksRaw {
			tracks = append(tracks, deezerTrackToPreview(entry, index+1))
		}
		if len(tracks) == 0 {
			return LinkPreview{}, errors.New("Deezer returned no tracks for that playlist.")
		}
		title := valString(raw, "title")
		if title == "" {
			title = "Deezer playlist"
		}
		return LinkPreview{Kind: kind, Provider: "deezer", Title: title, SourceURL: link, Tracks: tracks}, nil
	}
	raw, err := linkFetchJSON(ctx, deps, "https://api.deezer.com/artist/"+id+"/top?limit=20", 20*time.Second)
	if err != nil {
		return LinkPreview{}, err
	}
	if raw["error"] != nil {
		return LinkPreview{}, errors.New("Deezer does not have that artist.")
	}
	data := objList(raw["data"])
	if len(data) > 200 {
		data = data[:200]
	}
	tracks := make([]PreviewTrack, 0, len(data))
	for index, entry := range data {
		tracks = append(tracks, deezerTrackToPreview(entry, index+1))
	}
	if len(tracks) == 0 {
		return LinkPreview{}, errors.New("Deezer returned no tracks for that artist.")
	}
	return LinkPreview{Kind: kind, Provider: "deezer", Title: tracks[0].Artist, SourceURL: link, Tracks: tracks}, nil
}

var spotifyLinkPattern = regexp.MustCompile(`open\.spotify\.com/(?:intl-[a-z-]+/)?(track|album|playlist|artist)/([A-Za-z0-9]{10,40})`)
var spotifyNextDataPattern = regexp.MustCompile(`(?s)<script[^>]+id="__NEXT_DATA__"[^>]*>([\s\S]*?)</script>`)

func resolveSpotifyLink(ctx context.Context, deps LinkDeps, link string) (LinkPreview, error) {
	match := spotifyLinkPattern.FindStringSubmatch(link)
	if len(match) < 3 {
		return LinkPreview{}, errors.New("Unrecognized Spotify link. Use a track, album, playlist or artist link.")
	}
	kind, id := match[1], match[2]
	reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "https://open.spotify.com/embed/"+kind+"/"+id, nil)
	if err != nil {
		return LinkPreview{}, err
	}
	req.Header.Set("user-agent", "Mozilla/5.0 (Whydah music link preview)")
	var response *http.Response
	if deps.Fetch != nil {
		response, err = deps.Fetch(reqCtx, req)
	} else {
		response, err = (&http.Client{Timeout: 20 * time.Second}).Do(req)
	}
	if err != nil {
		return LinkPreview{}, errors.New("Spotify could not be reached: " + err.Error())
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return LinkPreview{}, fmt.Errorf("Spotify embed returned HTTP %d.", response.StatusCode)
	}
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return LinkPreview{}, errors.New("Spotify returned an unreadable page. Paste a Deezer or YouTube link instead.")
	}
	script := spotifyNextDataPattern.FindSubmatch(body)
	var entity map[string]any
	if len(script) > 1 {
		var parsed map[string]any
		if json.Unmarshal(script[1], &parsed) == nil {
			data := objMap(objMap(objMap(objMap(parsed["props"])["pageProps"])["state"])["data"])
			if candidate, ok := data["entity"].(map[string]any); ok {
				entity = candidate
			} else if len(data) > 0 {
				entity = data
			}
		}
	}
	if entity == nil {
		return LinkPreview{}, errors.New("Spotify returned an unreadable page. Paste a Deezer or YouTube link instead.")
	}
	cover := ""
	if sources := objList(objMap(entity["coverArt"])["sources"]); len(sources) > 0 {
		cover = valString(sources[0], "url")
	}
	if cover == "" {
		if images := objList(objMap(entity["visualIdentity"])["image"]); len(images) > 0 {
			cover = valString(images[0], "url")
		}
	}
	title := strings.TrimSpace(firstNonEmpty(valString(entity, "name"), valString(entity, "title")))
	subtitleParts := strings.Split(valString(entity, "subtitle"), "•")
	for i := range subtitleParts {
		subtitleParts[i] = strings.TrimSpace(subtitleParts[i])
	}
	artistNames := []string{}
	for _, artist := range objList(entity["artists"]) {
		if name := valString(artist, "name"); name != "" {
			artistNames = append(artistNames, name)
		}
	}
	fallbackArtist := strings.Join(artistNames, ", ")
	if fallbackArtist == "" && len(subtitleParts) > 0 {
		fallbackArtist = subtitleParts[0]
	}
	if kind == "track" {
		artist := fallbackArtist
		if artist == "" && len(objList(entity["artists"])) > 0 {
			artist = valString(objList(entity["artists"])[0], "name")
		}
		album := ""
		if len(subtitleParts) > 1 {
			album = subtitleParts[1]
		}
		track := PreviewTrack{
			Position: 1, Title: title, Artist: artist, Album: album, AlbumArtist: artist,
			TrackNumber: 1, DiscNumber: 1, CoverURL: cover, SearchQuery: strings.TrimSpace(artist + " " + title),
		}
		return LinkPreview{Kind: kind, Provider: "spotify", Title: title, SourceURL: link, Tracks: []PreviewTrack{track}}, nil
	}
	list := objList(entity["trackList"])
	if len(list) == 0 {
		return LinkPreview{}, errors.New("Spotify returned no tracks for that link.")
	}
	if len(list) > 200 {
		list = list[:200]
	}
	tracks := make([]PreviewTrack, 0, len(list))
	for index, entry := range list {
		entryTitle := strings.TrimSpace(valString(entry, "title"))
		entryArtist := strings.TrimSpace(firstNonEmpty(valString(entry, "subtitle"), fallbackArtist))
		if entryArtist == "" {
			entryArtist = fallbackArtist
		}
		album := ""
		albumArtist := entryArtist
		if kind == "album" {
			album = title
			albumArtist = fallbackArtist
		} else if len(subtitleParts) > 1 {
			album = subtitleParts[1]
		}
		tracks = append(tracks, PreviewTrack{
			Position: index + 1, Title: entryTitle, Artist: entryArtist, Album: album, AlbumArtist: albumArtist,
			TrackNumber: index + 1, DiscNumber: 1, DurationMs: int64(numVal(entry["duration"])),
			CoverURL: cover, SearchQuery: strings.TrimSpace(entryArtist + " " + entryTitle),
		})
	}
	if title == "" {
		title = "Spotify link"
	}
	return LinkPreview{Kind: kind, Provider: "spotify", Title: title, SourceURL: link, Tracks: tracks}, nil
}

var ytLinkVideoPattern = regexp.MustCompile(`(?:youtube\.com/watch\?v=|youtu\.be/|music\.youtube\.com/watch\?v=)([A-Za-z0-9_-]{11})`)
var ytLinkListPattern = regexp.MustCompile(`[?&]list=([A-Za-z0-9_-]{10,50})`)

func youTubeVideoMeta(ctx context.Context, executable, rawURL string) (title, channel string, durationSeconds float64, err error) {
	bin := executable
	if bin == "" {
		bin = "yt-dlp"
	}
	args := append(ytBaseArgs(), "--skip-download", "--dump-single-json", "--", rawURL)
	runCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, bin, args...)
	cmd.Env = ytEnv()
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if runErr := cmd.Run(); runErr != nil {
		message := strings.TrimSpace(stderr.String())
		if message == "" {
			message = runErr.Error()
		}
		if len(message) > 300 {
			message = message[:300]
		}
		return "", "", 0, errors.New("YouTube video could not be read: " + message)
	}
	var parsed map[string]any
	if jsonErr := json.Unmarshal([]byte(stdout.String()), &parsed); jsonErr != nil {
		return "", "", 0, errors.New("YouTube video could not be read: invalid output")
	}
	title = strings.TrimSpace(valString(parsed, "title"))
	if title == "" {
		title = "YouTube video"
	}
	channel = strings.TrimSpace(firstNonEmpty(valString(parsed, "channel"), valString(parsed, "uploader")))
	return title, channel, numVal(parsed["duration"]), nil
}

func resolveYouTubeLink(ctx context.Context, deps LinkDeps, link string) (LinkPreview, error) {
	videoMatch := ytLinkVideoPattern.FindStringSubmatch(link)
	listMatch := ytLinkListPattern.FindStringSubmatch(link)
	if len(videoMatch) < 2 && len(listMatch) < 2 {
		return LinkPreview{}, errors.New("Unrecognized YouTube link. Use a video or playlist link.")
	}
	if len(videoMatch) >= 2 && len(listMatch) < 2 {
		videoID := videoMatch[1]
		if deps.Tidal != nil {
			if title, _, _, err := youTubeVideoMeta(ctx, deps.Youtubepath(), link); err == nil && title != "" {
				if candidates, err := deps.Tidal.Search(ctx, title, 10); err == nil && len(candidates) > 0 {
					candidate := candidates[0]
					artist := candidate.Channel
					track := PreviewTrack{
						Position: 1, Title: candidate.Title, Artist: artist, Album: "", AlbumArtist: artist,
						TrackNumber: 1, DiscNumber: 1, DurationMs: int64(candidate.DurationSeconds) * 1000,
						SourceURL: videoID, SearchQuery: title,
					}
					return LinkPreview{Kind: "track", Provider: "youtube", Title: candidate.Title, SourceURL: link, Tracks: []PreviewTrack{track}}, nil
				}
			}
		}
		title, channel, durationSeconds, err := youTubeVideoMeta(ctx, deps.YoutubedlpPath, link)
		if err != nil {
			return LinkPreview{}, err
		}
		track := PreviewTrack{
			Position: 1, Title: title, Artist: channel, Album: "", AlbumArtist: channel,
			TrackNumber: 1, DiscNumber: 1, DurationMs: int64(math.Round(durationSeconds * 1000)),
			SourceURL: videoID, SearchQuery: strings.TrimSpace(channel + " " + title),
		}
		return LinkPreview{Kind: "track", Provider: "youtube", Title: title, SourceURL: link, Tracks: []PreviewTrack{track}}, nil
	}
	executable := deps.YoutubedlpPath
	if executable == "" {
		executable = "yt-dlp"
	}
	args := append(ytBaseArgs(), "--skip-download", "--flat-playlist", "--dump-single-json", "--", link)
	runCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, executable, args...)
	cmd.Env = ytEnv()
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		message := strings.TrimSpace(stderr.String())
		if message == "" {
			message = err.Error()
		}
		if len(message) > 300 {
			message = message[:300]
		}
		return LinkPreview{}, errors.New("YouTube playlist could not be read: " + message)
	}
	var parsed struct {
		Title   string           `json:"title"`
		Entries []map[string]any `json:"entries"`
	}
	if err := json.Unmarshal([]byte(stdout.String()), &parsed); err != nil {
		return LinkPreview{}, errors.New("YouTube returned an unreadable playlist.")
	}
	entries := []map[string]any{}
	for _, entry := range parsed.Entries {
		if ytVideoIDPattern.MatchString(valString(entry, "id")) {
			entries = append(entries, entry)
		}
	}
	if len(entries) == 0 {
		return LinkPreview{}, errors.New("YouTube returned no videos for that playlist.")
	}
	if len(entries) > 200 {
		entries = entries[:200]
	}
	tracks := make([]PreviewTrack, 0, len(entries))
	for index, entry := range entries {
		id := valString(entry, "id")
		title := strings.TrimSpace(valString(entry, "title"))
		channel := strings.TrimSpace(firstNonEmpty(valString(entry, "channel"), valString(entry, "uploader")))
		tracks = append(tracks, PreviewTrack{
			Position: index + 1, Title: title, Artist: channel, Album: parsed.Title, AlbumArtist: channel,
			TrackNumber: index + 1, DiscNumber: 1, DurationMs: int64(numVal(entry["duration"])) * 1000,
			SourceURL: id, SearchQuery: strings.TrimSpace(channel + " " + title),
		})
	}
	title := parsed.Title
	if title == "" {
		title = "YouTube playlist"
	}
	return LinkPreview{Kind: "playlist", Provider: "youtube", Title: title, SourceURL: link, Tracks: tracks}, nil
}

func freeTextSearch(ctx context.Context, deps LinkDeps, query string, limit int) (LinkPreview, error) {
	lim := limit
	if lim < 1 {
		lim = 1
	}
	if lim > 50 {
		lim = 50
	}
	raw, err := linkFetchJSON(ctx, deps, "https://api.deezer.com/search?q="+url.QueryEscape(query)+"&limit="+strconv.Itoa(lim), 20*time.Second)
	if err != nil {
		return LinkPreview{}, err
	}
	rows := objList(raw["data"])
	tracks := make([]PreviewTrack, 0, len(rows))
	for index, row := range rows {
		tracks = append(tracks, deezerTrackToPreview(row, index+1))
	}
	return LinkPreview{Kind: "playlist", Provider: "search", Title: query, SourceURL: "", Tracks: tracks}, nil
}

func (d LinkDeps) Youtubepath() string {
	if d.YoutubedlpPath != "" {
		return d.YoutubedlpPath
	}
	if value := os.Getenv("WHYDAH_YTDLP_PATH"); value != "" {
		return value
	}
	return "yt-dlp"
}

// PreviewLink mirrors previewLink.
func PreviewLink(ctx context.Context, input string, opts LinkDeps) (LinkPreview, error) {
	value := strings.TrimSpace(input)
	if value == "" {
		return LinkPreview{}, errors.New("Paste a public link or enter a search query.")
	}
	if len([]rune(value)) > 2048 {
		return LinkPreview{}, errors.New("The link is too long.")
	}
	provider, detectedURL := DetectLink(value)
	switch provider {
	case "search":
		if len([]rune(value)) < 2 {
			return LinkPreview{}, errors.New("Enter at least two characters to search.")
		}
		return freeTextSearch(ctx, opts, value, 25)
	case "spotify":
		return resolveSpotifyLink(ctx, opts, detectedURL)
	case "deezer":
		return resolveDeezerLink(ctx, opts, detectedURL)
	default:
		return resolveYouTubeLink(ctx, opts, detectedURL)
	}
}

// FetchDeezerChart mirrors fetchDeezerChart.
func FetchDeezerChart(ctx context.Context, limit int, opts LinkDeps) ([]ChartTrack, error) {
	lim := limit
	if lim < 1 {
		lim = 1
	}
	if lim > 100 {
		lim = 100
	}
	raw, err := linkFetchJSON(ctx, opts, "https://api.deezer.com/chart/0/tracks?limit="+strconv.Itoa(lim), 20*time.Second)
	if err != nil {
		return nil, err
	}
	rows := objList(raw["data"])
	tracks := make([]ChartTrack, 0, len(rows))
	for index, row := range rows {
		preview := deezerTrackToPreview(row, index+1)
		tracks = append(tracks, ChartTrack{
			Position: preview.Position, Title: preview.Title, Artist: preview.Artist, Album: preview.Album,
			AlbumArtist: preview.AlbumArtist, DurationMs: preview.DurationMs, CoverURL: preview.CoverURL,
			SourceURL: preview.SourceURL, SearchQuery: preview.SearchQuery,
		})
	}
	return tracks, nil
}

// InspectWithSource mirrors inspectWithSource.
func InspectWithSource(ctx context.Context, source AudioSource, rawURL string) (*AudioInspection, error) {
	if source == nil || !source.Owns(rawURL) {
		return nil, nil
	}
	inspection, err := source.Inspect(ctx, rawURL)
	if err != nil {
		if strings.Contains(err.Error(), "cannot inspect links") {
			return nil, nil
		}
		return nil, err
	}
	return &inspection, nil
}
