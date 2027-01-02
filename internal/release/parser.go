package release

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

func intPtr(v int) *int       { return &v }
func strPtr(v string) *string { return &v }

var (
	dualAudioHint  = regexp.MustCompile(`(?i)\bdual[\s._+/-]?audio\b|\bdualaudio\b|\[dual\]|\(dual\)`)
	multiAudioBase = regexp.MustCompile(`(?i)\bmulti[\s._-]?audio\b|\bmulti\b`)
	subsHint       = regexp.MustCompile(`(?i)\bsub(?:s|bed|title[sd]?)?\b|\beng(?:lish)?[\s._-]?subs?\b|\besub`)
	tagKeywords    = regexp.MustCompile(`(?i)^(?:dual[\s._-]?audio|multi[\s._-]?audio|uncensored|censored|batch|complete|proper|repack|uncut|unc|subs?|multi|hdr|dv|10-?bit|8-?bit|bd|web|eng|jpn|jap|en|ja|opus|aac|flac|hevc|x26[45]|av1)$`)
	uncensoredPat  = regexp.MustCompile(`(?i)\buncensored\b|\buncut\b|\bunrated\b`)
	censoredPat    = regexp.MustCompile(`(?i)\bcensored\b`)
	videoExtPat    = regexp.MustCompile(`(?i)\.(mkv|mp4|avi|m4v|mov|ts|m2ts|webm|wmv|mpg|mpeg|flv|iso|vob)$`)
	pathWinPat     = regexp.MustCompile(`^[A-Za-z]:[\\/]`)
)

func isMultiAudio(haystack string) bool {
	if regexp.MustCompile(`(?i)\bmulti[\s._-]?audio\b`).MatchString(haystack) {
		return true
	}
	for _, loc := range multiAudioBase.FindAllStringIndex(haystack, -1) {
		matched := haystack[loc[0]:loc[1]]
		if !strings.HasSuffix(strings.ToLower(matched), "multi") {
			continue
		}
		rest := haystack[loc[1]:]
		restLower := strings.ToLower(rest)
		trimmed := restLower
		if len(trimmed) > 0 && (trimmed[0] == ' ' || trimmed[0] == '.' || trimmed[0] == '_' || trimmed[0] == '-') {
			trimmed = trimmed[1:]
		}
		if strings.HasPrefix(trimmed, "sub") {
			continue
		}
		return true
	}
	return false
}

// ParseReleaseName parses a release name into structured metadata.
func ParseReleaseName(rawName string, ctx ParseContext) ParsedRelease {
	name := rawName
	if strings.Contains(rawName, `\`) || strings.HasPrefix(rawName, "/") || pathWinPat.MatchString(rawName) ||
		(strings.Contains(rawName, "/") && videoExtPat.MatchString(rawName)) {
		parts := regexp.MustCompile(`[/\\]`).Split(rawName, -1)
		if len(parts) > 0 {
			name = parts[len(parts)-1]
		}
	}
	name = videoExtPat.ReplaceAllString(name, "")
	original := name
	fansub := regexp.MustCompile(`^\[([^\]]+)\]\s*(.+)$`).FindStringSubmatch(name)
	var releaseGroup *string
	body := name
	if len(fansub) > 2 {
		group := strings.TrimSpace(fansub[1])
		releaseGroup = &group
		body = strings.TrimSpace(fansub[2])
		trailingPattern := regexp.MustCompile(`\[([^\]]+)\]\s*$`)
		if trailing := trailingPattern.FindStringSubmatchIndex(body); trailing != nil {
			candidate := body[trailing[2]:trailing[3]]
			if len(candidate) < 24 && !regexp.MustCompile(`^\d`).MatchString(candidate) && !tagKeywords.MatchString(candidate) {
				body = strings.TrimSpace(body[:trailing[0]])
			}
		}
	}
	bracketMatches := regexp.MustCompile(`\[([^\]]+)\]`).FindAllStringSubmatch(body, -1)
	brackets := make([]string, 0, len(bracketMatches))
	for _, match := range bracketMatches {
		brackets = append(brackets, match[1])
	}
	tagsText := strings.Join(brackets, " ")
	episodeInfo := ExtractEpisodes(body)
	titleInfo := ExtractTitle(body, episodeInfo.Season, episodeInfo.Episodes, episodeInfo.Absolute, ctx.KnownTitles)
	haystack := body + " " + tagsText
	resolution := DetectResolution(haystack)
	source := DetectSource(haystack)
	videoCodec := DetectVideoCodec(haystack)
	audioCodec, audioChannels := DetectAudio(haystack)
	hdr := DetectHdr(haystack)
	edition := detectEdition(haystack)
	isProper := regexp.MustCompile(`(?i)\bproper\b`).MatchString(haystack)
	isRepack := regexp.MustCompile(`(?i)\brepack\b`).MatchString(haystack)
	isReal := regexp.MustCompile(`(?i)\breal\b`).MatchString(haystack)
	isRemux := regexp.MustCompile(`(?i)\bremux\b`).MatchString(haystack)
	container := ""
	if match := videoExtPat.FindStringSubmatch(rawName); len(match) > 1 {
		container = strings.ToLower(match[1])
	} else if detected := detectContainer(haystack); detected != "" {
		container = strings.ToLower(detected)
	}
	isDualAudio := dualAudioHint.MatchString(haystack)
	isMultiAudioValue := isMultiAudio(haystack)
	audioLanguages := DetectAudioLanguages(haystack, releaseGroup, isDualAudio, isMultiAudioValue)
	subtitleLanguages := DetectSubtitleLanguages(haystack)
	isBatch := episodeInfo.IsSeasonPack || regexp.MustCompile(`(?i)\bbatch\b`).MatchString(haystack)
	mediaType := MediaSeries
	if ctx.MediaType != "" {
		mediaType = ctx.MediaType
	}
	if ctx.Anime || ctx.MediaType == MediaAnime {
		mediaType = MediaAnime
	}
	resolvedType := mediaType
	if episodeInfo.Season == nil && len(episodeInfo.Episodes) == 0 && len(episodeInfo.Absolute) == 0 && !isBatch {
		if ctx.MediaType == MediaAnime {
			resolvedType = MediaAnime
		} else {
			resolvedType = MediaMovie
		}
	}
	if releaseGroup == nil {
		releaseGroup = detectSceneGroup(body)
	}
	result := ParsedRelease{
		Title: original, CleanTitle: titleInfo.Title, Year: titleInfo.Year, MediaType: resolvedType,
		Season: episodeInfo.Season, Episodes: episodeInfo.Episodes, AbsoluteEpisodes: episodeInfo.Absolute,
		IsSeasonPack: episodeInfo.IsSeasonPack || (episodeInfo.IsCompleteSeries && resolvedType != MediaMovie),
		IsBatch:      isBatch && !episodeInfo.IsSeasonPack, IsCompleteSeries: episodeInfo.IsCompleteSeries,
		Edition: edition, Resolution: resolution, Source: source, VideoCodec: videoCodec, AudioCodec: audioCodec,
		AudioChannels: audioChannels, Hdr: hdr, IsRemux: isRemux, IsProper: isProper, IsRepack: isRepack, IsReal: isReal,
		IsUncensored: uncensoredPat.MatchString(haystack), IsCensored: censoredPat.MatchString(haystack),
		IsDualAudio: isDualAudio, IsMultiAudio: isMultiAudioValue,
		AudioLanguages: audioLanguages, SubtitleLanguages: subtitleLanguages,
		ReleaseGroup: releaseGroup, SizeBytes: 0, Freeleech: false,
	}
	if container != "" {
		result.Container = &container
	}
	if episodeInfo.Daily {
		result.Attributes = map[string]string{"daily": "1"}
	}
	return result
}

var (
	sxePattern            = regexp.MustCompile(`[Ss](\d{1,2})[Ee](\d{1,3})((?:[-–]?[Ee]?\d{1,3})*)`)
	sxeRangePattern       = regexp.MustCompile(`^[-–](?:[Ee])?(\d{1,3})`)
	digitsPattern         = regexp.MustCompile(`\d{1,3}`)
	nxnPattern            = regexp.MustCompile(`\b(\d{1,2})[xX](\d{1,3})(?:[-–](\d{1,2})[xX](\d{1,3}))?`)
	ordinalSeasonPattern  = regexp.MustCompile(`(?i)\b(\d{1,2})(?:st|nd|rd|th)\s+season\s*[-–:]\s*(\d{1,4})\b`)
	seasonEpisodePattern  = regexp.MustCompile(`(?i)\bseason\s*(\d{1,2})\s*(?:[-–:]\s*|episode\s*)(\d{1,4})\b`)
	seasonOnlyPattern     = regexp.MustCompile(`(?i)\b(?:season|series)[\s._]+(\d{1,2})\b`)
	sxxPattern            = regexp.MustCompile(`\bS(\d{2})\b`)
	completePattern       = regexp.MustCompile(`(?i)\bcomplete\b`)
	dailyPattern          = regexp.MustCompile(`\b(19|20)\d{2}[.\s-]\d{2}[.\s-]\d{2}\b`)
	absDashPattern        = regexp.MustCompile(`\s-\s(\d{1,4})(?:v\d)?(?:\s|\[|$)`)
	bracketEpPattern      = regexp.MustCompile(`\[(\d{1,4})(?:v\d)?\]`)
	qualityResolutionTest = regexp.MustCompile(`(?i)\d{3,4}p`)
	trailingEpPattern     = regexp.MustCompile(`\s(\d{1,3})(?:v\d)?\s*(?:\[|\(|$)`)
)

// ExtractEpisodes parses season/episode/absolute numbering.
func ExtractEpisodes(body string) EpisodeInfo {
	result := EpisodeInfo{Episodes: []int{}, Absolute: []int{}}
	if match := sxePattern.FindStringSubmatch(body); len(match) > 2 {
		season, _ := strconv.Atoi(match[1])
		first, _ := strconv.Atoi(match[2])
		result.Season = &season
		result.Episodes = append(result.Episodes, first)
		rest := ""
		if len(match) > 3 {
			rest = match[3]
		}
		if rangeMatch := sxeRangePattern.FindStringSubmatch(rest); len(rangeMatch) > 1 {
			end, _ := strconv.Atoi(rangeMatch[1])
			for e := first + 1; e <= end && e-first < 100; e++ {
				result.Episodes = append(result.Episodes, e)
			}
		} else {
			for _, part := range digitsPattern.FindAllString(rest, -1) {
				n, err := strconv.Atoi(part)
				if err == nil && n != first {
					result.Episodes = append(result.Episodes, n)
				}
			}
		}
		return result
	}
	if match := nxnPattern.FindStringSubmatch(body); len(match) > 2 {
		season, _ := strconv.Atoi(match[1])
		first, _ := strconv.Atoi(match[2])
		result.Season = &season
		result.Episodes = append(result.Episodes, first)
		if len(match) > 4 && match[3] != "" && match[4] != "" {
			end, _ := strconv.Atoi(match[4])
			for e := first + 1; e <= end && e-first < 50; e++ {
				result.Episodes = append(result.Episodes, e)
			}
		}
		return result
	}
	if match := ordinalSeasonPattern.FindStringSubmatch(body); len(match) > 2 {
		season, _ := strconv.Atoi(match[1])
		episode, _ := strconv.Atoi(match[2])
		result.Season = &season
		result.Episodes = append(result.Episodes, episode)
		return result
	}
	if match := seasonEpisodePattern.FindStringSubmatch(body); len(match) > 2 {
		season, _ := strconv.Atoi(match[1])
		episode, _ := strconv.Atoi(match[2])
		result.Season = &season
		result.Episodes = append(result.Episodes, episode)
		return result
	}
	if match := seasonOnlyPattern.FindStringSubmatch(body); len(match) > 1 {
		season, _ := strconv.Atoi(match[1])
		result.Season = &season
		result.IsSeasonPack = true
		result.IsCompleteSeries = completePattern.MatchString(body)
		return result
	}
	if match := sxxPattern.FindStringSubmatch(body); len(match) > 1 {
		season, _ := strconv.Atoi(match[1])
		result.Season = &season
		result.IsSeasonPack = true
		result.IsCompleteSeries = completePattern.MatchString(body)
		return result
	}
	if daily := dailyPattern.FindString(body); daily != "" {
		result.Daily = true
		normalized := regexp.MustCompile(`[.\s]`).ReplaceAllString(daily, "-")
		if parsed, err := time.Parse("2006-01-02", normalized); err == nil {
			year := parsed.Year()
			result.Season = &year
			start := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)
			ordinal := int(parsed.Sub(start).Hours()/24) + 1
			result.Episodes = []int{ordinal}
		}
		return result
	}
	if match := absDashPattern.FindStringSubmatch(body); len(match) > 1 {
		n, _ := strconv.Atoi(match[1])
		result.Absolute = append(result.Absolute, n)
		result.Episodes = append(result.Episodes, n)
		return result
	}
	if match := bracketEpPattern.FindStringSubmatch(body); len(match) > 1 && !qualityResolutionTest.MatchString(match[1]) {
		n, _ := strconv.Atoi(match[1])
		if n > 0 && n < 2000 {
			result.Absolute = append(result.Absolute, n)
			result.Episodes = append(result.Episodes, n)
			return result
		}
	}
	if match := trailingEpPattern.FindStringSubmatchIndex(body); len(match) > 2 {
		raw := body[match[2]:match[3]]
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n < 1000 {
			result.Absolute = append(result.Absolute, n)
			result.Episodes = append(result.Episodes, n)
		}
	}
	return result
}

var (
	qualityStopwords = regexp.MustCompile(`(?i)(?:^|[\s.\-_])(?:` + strings.Join([]string{
		`\d{3,4}p`, `4k`, `uhd`, `2160p`, `1080p`, `720p`, `480p`, `bluray`, `blu-ray`, `bdrip`, `brrip`,
		`webrip`, `web-dl`, `webdl`, `web`, `hdtv`, `dvdrip`, `dvd`, `remux`, `hdcam`, `cam`, `telesync`, `ts`,
		`x264`, `x265`, `h264`, `h265`, `hevc`, `avc`, `av1`, `xvid`, `aac`, `ac3`, `eac3`, `dts(?:-hd)?`,
		`truehd`, `atmos`, `flac`, `opus`, `mp3`, `ddp?5[.\s]?1`, `5[.\s]1`, `7[.\s]1`, `2[.\s]0`,
		`hdr10\+?`, `hdr`, `dv`, `dolby[.\s]vision`, `proper`, `repack`, `real`, `extended`, `unrated`,
		`directors?[.\s]cut`, `imax`, `remastered`, `uncensored`, `multi`, `dual[.\s]?audio`, `eng(?:lish)?[.\s]?dub`,
		`subs?`, `hardsub`, `softsub`,
	}, "|") + `)`)
	trailingTech = regexp.MustCompile(`(?i)\b(?:bluray|blu-ray|bdrip|brrip|webrip|web-dl|webdl|web|hdtv|dvdrip|remux|hdcam|x264|x265|h264|h265|hevc|avc|aac|ac3|eac3|dts(?:-hd)?|truehd|atmos|flac|opus|proper|repack|real|complete|batch|uncensored|multi|dual)\b`)
	yearPattern  = regexp.MustCompile(`(?:19|20)\d{2}`)
	knownDelim   = regexp.MustCompile(`^[\s\-–—|:()\[\]{}]+$`)
	titleYearPat = regexp.MustCompile(`^(?:[\s.\-(\[]*)((?:19|20)\d{2})`)
)

func stripYear(t string) (string, *int) {
	locations := yearPattern.FindAllStringIndex(t, -1)
	type candidate struct{ start, end int }
	valid := []candidate{}
	delimiters := " \t\n\r\f\v._(["
	afterDelimiters := " \t\n\r\f\v._)]"
	for _, loc := range locations {
		start, end := loc[0], loc[1]
		beforeOK := start == 0 || strings.ContainsRune(delimiters, rune(t[start-1]))
		afterOK := end == len(t) || strings.ContainsRune(afterDelimiters, rune(t[end]))
		if beforeOK && afterOK {
			valid = append(valid, candidate{start, end})
		}
	}
	if len(valid) == 0 {
		return t, nil
	}
	last := valid[len(valid)-1]
	// Node's match index starts at the leading delimiter when present.
	matchStart := last.start
	if last.start > 0 {
		matchStart = last.start - 1
	}
	rest := t[last.end:]
	if trailingTech.MatchString(rest) || strings.TrimSpace(rest) == "" {
		year, _ := strconv.Atoi(t[last.start:last.end])
		return t[:matchStart], &year
	}
	return t, nil
}

// ExtractTitle extracts the clean title and optional year.
func ExtractTitle(body string, season *int, episodes, absolute []int, knownTitles []string) TitleInfo {
	if len(knownTitles) > 0 {
		lower := regexp.MustCompile(`[._]`).ReplaceAllString(strings.ToLower(body), " ")
		sorted := append([]string{}, knownTitles...)
		sort.SliceStable(sorted, func(i, j int) bool { return len(sorted[i]) > len(sorted[j]) })
		var match string
		for _, candidate := range sorted {
			needle := strings.ToLower(candidate)
			idx := strings.Index(lower, needle)
			if idx < 0 {
				continue
			}
			before := strings.TrimSpace(lower[:idx])
			if before == "" || knownDelim.MatchString(before) {
				match = candidate
				break
			}
		}
		if match != "" {
			idx := strings.Index(lower, strings.ToLower(match))
			after := body[idx+len(match):]
			year := (*int)(nil)
			if yearMatch := titleYearPat.FindStringSubmatch(after); len(yearMatch) > 1 {
				parsed, _ := strconv.Atoi(yearMatch[1])
				year = &parsed
			}
			return TitleInfo{Title: match, Year: year}
		}
	}
	t := body
	for _, loc := range qualityStopwords.FindAllStringIndex(body, -1) {
		end := loc[1]
		if end < len(body) && !strings.ContainsRune(" \t\n._-[(", rune(body[end])) {
			continue
		}
		if loc[0] > 0 {
			t = body[:loc[0]]
		}
		break
	}
	replacements := []struct {
		pattern string
		repl    string
	}{
		{`[Ss]\d{1,2}[Ee]\d{1,3}(?:[-–]?[Ee]?\d{1,3})*`, " "},
		{`(?i)\b\d{1,2}[xX]\d{1,3}\b`, " "},
		{`(?i)\b(?:season|series)\s*\d{1,2}\b`, " "},
		{`\bS\d{2}\b`, " "},
		{`\b(?:19|20)\d{2}[.\s-]\d{2}[.\s-]\d{2}\b`, " "},
		{`\s-\s\d{1,4}(?:v\d)?\b.*$`, " "},
		{`\s\d{1,3}(?:v\d)?\s*$`, " "},
	}
	for _, item := range replacements {
		t = regexp.MustCompile(item.pattern).ReplaceAllString(t, item.repl)
	}
	titleWithoutYear, year := stripYear(t)
	t = titleWithoutYear
	title := regexp.MustCompile(`[._]`).ReplaceAllString(t, " ")
	title = regexp.MustCompile(`[\[\](){}]`).ReplaceAllString(title, " ")
	title = regexp.MustCompile(`\s{2,}`).ReplaceAllString(title, " ")
	title = strings.TrimSpace(title)
	if title == "" {
		title = strings.TrimSpace(body)
	}
	return TitleInfo{Title: title, Year: year}
}

// DetectResolution detects a resolution label.
func DetectResolution(text string) int {
	t := regexp.MustCompile(`[\[\](){}]`).ReplaceAllString(text, " ")
	if regexp.MustCompile(`(?i)\b(?:2160p|4k|uhd)\b`).MatchString(t) {
		return 2160
	}
	if regexp.MustCompile(`(?i)\b1080[pi]\b`).MatchString(t) {
		return 1080
	}
	if regexp.MustCompile(`(?i)\b720p\b`).MatchString(t) {
		return 720
	}
	if regexp.MustCompile(`(?i)\b(?:480p|576p|dvd)\b`).MatchString(t) {
		return 480
	}
	return 0
}

// DetectSource detects the release source.
func DetectSource(text string) string {
	if regexp.MustCompile(`(?i)\bremux\b`).MatchString(text) {
		return "remux"
	}
	if regexp.MustCompile(`(?i)\bblu-?ray\b|\bbdrip\b|\bbrrip\b|\bbd(?:25|50)\b|\bbdmv\b`).MatchString(text) {
		return "bluray"
	}
	if regexp.MustCompile(`(?i)\bweb-?dl\b`).MatchString(text) {
		return "webdl"
	}
	if regexp.MustCompile(`(?i)\bweb-?rip\b`).MatchString(text) {
		return "webrip"
	}
	if regexp.MustCompile(`(?i)\b(?:hd|sd)tv\b|\bhdtv\b`).MatchString(text) {
		return "hdtv"
	}
	if regexp.MustCompile(`(?i)\bdvd(?:rip)?\b`).MatchString(text) {
		return "dvd"
	}
	if regexp.MustCompile(`(?i)\b(?:hdcam|cam|telesync|hdts|\bts\b)\b`).MatchString(text) {
		return "telesync"
	}
	return "unknown"
}

// DetectVideoCodec detects the video codec.
func DetectVideoCodec(text string) string {
	if regexp.MustCompile(`(?i)\b(?:x265|h\.?265|hevc)\b`).MatchString(text) {
		return "x265"
	}
	if regexp.MustCompile(`(?i)\b(?:x264|h\.?264|avc)\b`).MatchString(text) {
		return "x264"
	}
	if regexp.MustCompile(`(?i)\bav1\b`).MatchString(text) {
		return "av1"
	}
	if regexp.MustCompile(`(?i)\bxvid\b`).MatchString(text) {
		return "xvid"
	}
	if regexp.MustCompile(`(?i)\bmpeg-?2\b`).MatchString(text) {
		return "mpeg2"
	}
	if regexp.MustCompile(`(?i)\bvc-?1\b`).MatchString(text) {
		return "vc1"
	}
	return "unknown"
}

// DetectAudio detects audio codec and channels.
func DetectAudio(text string) (string, *string) {
	codec := "unknown"
	switch {
	case regexp.MustCompile(`(?i)\btruehd\b`).MatchString(text):
		codec = "truehd"
	case regexp.MustCompile(`(?i)\bdts-?hd\b`).MatchString(text):
		codec = "dts-hd"
	case regexp.MustCompile(`(?i)\bdts\b`).MatchString(text):
		codec = "dts"
	case regexp.MustCompile(`(?i)\b(?:e-?ac-?3|dd\+|ddp\d?(?:\.\d)?)\b`).MatchString(text):
		codec = "eac3"
	case regexp.MustCompile(`(?i)\b(?:ac-?3|dd5\.1|dd\b)`).MatchString(text):
		codec = "ac3"
	case regexp.MustCompile(`(?i)\bflac\b`).MatchString(text):
		codec = "flac"
	case regexp.MustCompile(`(?i)\baac\b`).MatchString(text):
		codec = "aac"
	case regexp.MustCompile(`(?i)\bopus\b`).MatchString(text):
		codec = "opus"
	case regexp.MustCompile(`(?i)\bmp3\b`).MatchString(text):
		codec = "mp3"
	case regexp.MustCompile(`(?i)\b(?:pcm|lpcm)\b`).MatchString(text):
		codec = "pcm"
	}
	channels := regexp.MustCompile(`\b(7\.1|5\.1|2\.0|1\.0)\b`).FindStringSubmatch(text)
	if len(channels) > 1 {
		return codec, &channels[1]
	}
	return codec, nil
}

// DetectHdr detects the HDR format.
func DetectHdr(text string) string {
	if regexp.MustCompile(`\bdolby[.\s]?vision\b|\bDoVi\b|\bDV\b`).MatchString(text) {
		return "dolby_vision"
	}
	if regexp.MustCompile(`(?i)\bhdr10\+\b|\bhdr10plus\b`).MatchString(text) {
		return "hdr10_plus"
	}
	if regexp.MustCompile(`(?i)\bhdr10\b`).MatchString(text) {
		return "hdr10"
	}
	if regexp.MustCompile(`(?i)\bhdr\b`).MatchString(text) {
		return "hdr10"
	}
	if regexp.MustCompile(`(?i)\bhlg\b`).MatchString(text) {
		return "hlg"
	}
	return "sdr"
}

func detectEdition(text string) *string {
	patterns := []struct {
		re    string
		label string
	}{
		{`(?i)\bdirector'?s?[.\s-]?cut\b`, "Directors Cut"},
		{`(?i)\bextended(?:[.\s-]?(?:cut|edition))?\b`, "Extended"},
		{`(?i)\bunrated\b`, "Unrated"},
		{`(?i)\btheatrical\b`, "Theatrical"},
		{`(?i)\bimax\b`, "IMAX"},
		{`(?i)\bremastered\b`, "Remastered"},
		{`(?i)\bcriterion\b`, "Criterion"},
		{`(?i)\bspecial[.\s-]?edition\b`, "Special Edition"},
		{`(?i)\bcollector'?s?[.\s-]?edition\b`, "Collectors Edition"},
		{`(?i)\bfinal[.\s-]?cut\b`, "Final Cut"},
	}
	for _, entry := range patterns {
		if regexp.MustCompile(entry.re).MatchString(text) {
			label := entry.label
			return &label
		}
	}
	return nil
}

func detectContainer(text string) string {
	match := regexp.MustCompile(`(?i)\b(mkv|mp4|avi|m4v|mov|ts)\b`).FindStringSubmatch(text)
	if len(match) > 1 {
		return match[1]
	}
	return ""
}

func detectSceneGroup(body string) *string {
	match := regexp.MustCompile(`-([A-Za-z0-9@._]+)$`).FindStringSubmatch(strings.TrimSpace(body))
	if len(match) < 2 {
		return nil
	}
	candidate := match[1]
	if regexp.MustCompile(`^\d`).MatchString(candidate) {
		return nil
	}
	if matchIndex := findQualityStopword("-" + candidate); matchIndex >= 0 {
		return nil
	}
	return &candidate
}

func findQualityStopword(text string) int {
	locations := qualityStopwords.FindAllStringIndex(text, -1)
	for _, loc := range locations {
		end := loc[1]
		if end >= len(text) {
			return loc[0]
		}
		next := text[end]
		if strings.ContainsRune(" \t\n._-[(", rune(next)) {
			return loc[0]
		}
	}
	return -1
}

type languagePattern struct {
	code    string
	pattern *regexp.Regexp
}

var languageNames = []languagePattern{
	{"en", regexp.MustCompile(`(?i)\benglish\b`)},
	{"ja", regexp.MustCompile(`(?i)\bjapanese\b`)},
	{"es", regexp.MustCompile(`(?i)\bspanish\b|\bespanol\b|español|\bcastellano\b`)},
	{"fr", regexp.MustCompile(`(?i)\bfrench\b|français|francais`)},
	{"de", regexp.MustCompile(`(?i)\bgerman\b|\bdeutsch\b`)},
	{"it", regexp.MustCompile(`(?i)\bitalian\b|\bitaliano\b`)},
	{"pt", regexp.MustCompile(`(?i)\bportuguese\b|português|portugues`)},
	{"ru", regexp.MustCompile(`(?i)\brussian\b|русский`)},
	{"ar", regexp.MustCompile(`(?i)\barabic\b|العربية`)},
	{"fi", regexp.MustCompile(`(?i)\bfinnish\b|\bsuomi\b`)},
	{"sv", regexp.MustCompile(`(?i)\bswedish\b|\bsvenska\b`)},
	{"no", regexp.MustCompile(`(?i)\bnorwegian\b|\bnorsk\b`)},
	{"da", regexp.MustCompile(`(?i)\bdanish\b|\bdansk\b`)},
	{"nl", regexp.MustCompile(`(?i)\bdutch\b|\bnederlands\b`)},
	{"pl", regexp.MustCompile(`(?i)\bpolish\b|\bpolski\b`)},
	{"tr", regexp.MustCompile(`(?i)\bturkish\b|türkçe|turkce`)},
	{"ko", regexp.MustCompile(`(?i)\bkorean\b|한국어`)},
	{"zh", regexp.MustCompile(`(?i)\bchinese\b|\bmandarin\b|\bcantonese\b|中文`)},
	{"cs", regexp.MustCompile(`(?i)\bczech\b`)},
	{"hu", regexp.MustCompile(`(?i)\bhungarian\b|\bmagyar\b`)},
	{"he", regexp.MustCompile(`(?i)\bhebrew\b`)},
	{"el", regexp.MustCompile(`(?i)\bgreek\b`)},
	{"ro", regexp.MustCompile(`(?i)\bromanian\b`)},
	{"id", regexp.MustCompile(`(?i)\bindonesian\b`)},
	{"th", regexp.MustCompile(`(?i)\bthai\b`)},
	{"vi", regexp.MustCompile(`(?i)\bvietnamese\b`)},
	{"uk", regexp.MustCompile(`(?i)\bukrainian\b`)},
	{"hr", regexp.MustCompile(`(?i)\bcroatian\b`)},
	{"ms", regexp.MustCompile(`(?i)\bmalay\b`)},
	{"fil", regexp.MustCompile(`(?i)\bfilipino\b`)},
}

var languageCodes = map[string]string{
	"ENG": "en", "JAP": "ja", "JPN": "ja", "SPA": "es", "ESP": "es", "FRE": "fr", "FRA": "fr",
	"GER": "de", "DEU": "de", "ITA": "it", "POR": "pt", "PTBR": "pt", "PT-BR": "pt", "RUS": "ru",
	"ARA": "ar", "FIN": "fi", "SWE": "sv", "NOR": "no", "NOB": "no", "DAN": "da", "DUT": "nl",
	"NLD": "nl", "POL": "pl", "TUR": "tr", "KOR": "ko", "CHI": "zh", "ZHO": "zh", "CZE": "cs",
	"HUN": "hu", "HEB": "he", "GRE": "el", "RUM": "ro", "IND": "id", "THA": "th", "VIE": "vi",
	"UKR": "uk", "HRV": "hr", "MAY": "ms", "FIL": "fil",
}

func stripSubtitleText(text string) string {
	out := text
	if parts := regexp.MustCompile(`(?i)multiple[ ._-]?subtitle`).Split(text, -1); len(parts) > 0 {
		out = parts[0]
	}
	out = regexp.MustCompile(`(?i)\b(?:eng(?:lish)?[ ._-]?)?subs?\s*[/+-]\s*(dub(?:bed|s)?)\b`).ReplaceAllString(out, "$1")
	out = regexp.MustCompile(`(?i)\b(?:[A-Za-zÀ-ÿ]+\s*[/,+-]\s*){1,}[A-Za-zÀ-ÿ]+\s+(?:subs?|subtitles?)\b`).ReplaceAllString(out, " ")
	out = regexp.MustCompile(`(?i)\b(?:english|spanish|french|german|italian|portuguese|russian|arabic|finnish|swedish|norwegian|danish|dutch|polish|turkish|korean|chinese|japanese|multi)\s+(?:subs?|subtitles?)\b`).ReplaceAllString(out, " ")
	bracketRe := regexp.MustCompile(`\[([^\]]*)\]`)
	replacer := func(re *regexp.Regexp) func(string) string {
		return func(full string) string {
			sub := re.FindStringSubmatch(full)
			if len(sub) < 2 {
				return full
			}
			inner := sub[1]
			if !regexp.MustCompile(`(?i)\bsub(?:s|titles?|bed)?\b`).MatchString(inner) {
				return full
			}
			if regexp.MustCompile(`(?i)\b(?:dub(?:bed|s)?|funi[ ._-]?dub|e-?dub)\b`).MatchString(inner) {
				return full
			}
			return " "
		}
	}
	out = bracketRe.ReplaceAllStringFunc(out, replacer(bracketRe))
	out = regexp.MustCompile(`(?i)\bsub(?:s|titles?|bed)?\b[^.;)\]]*`).ReplaceAllString(out, " ")
	return regexp.MustCompile(`(?i)\b(?:eng(?:lish)?[.\s-]?subs?|multi[.\s-]?subs?|subs?|subtitles?|subbed|hardsubs?|softsubs?)\b`).ReplaceAllString(out, " ")
}

func audioTokens(text string) []string {
	tokens := regexp.MustCompile(`[\s,+/|()\[\]{} .]+`).Split(text, -1)
	out := []string{}
	for _, token := range tokens {
		if token == "" {
			continue
		}
		if strings.ToUpper(token) == "PT-BR" {
			out = append(out, token)
		} else {
			for _, part := range strings.Split(token, "-") {
				if part != "" {
					out = append(out, part)
				}
			}
		}
	}
	return out
}

func explicitAudioLanguages(text string) []string {
	found := map[string]bool{}
	order := []string{}
	add := func(code string) {
		if !found[code] {
			found[code] = true
			order = append(order, code)
		}
	}
	for _, entry := range languageNames {
		if entry.pattern.MatchString(text) {
			add(entry.code)
		}
	}
	for _, token := range audioTokens(text) {
		if token == strings.ToUpper(token) {
			if code, ok := languageCodes[token]; ok {
				add(code)
			}
		}
	}
	segments := regexp.MustCompile(`\[[^\]]*\]|\([^)]*\)`).FindAllString(text, -1)
	for _, segment := range segments {
		codes := map[string]bool{}
		for _, token := range audioTokens(segment) {
			if code, ok := languageCodes[strings.ToUpper(token)]; ok {
				codes[code] = true
			}
		}
		if len(codes) >= 2 {
			for code := range codes {
				add(code)
			}
		}
	}
	return order
}

// DetectAudioLanguages infers audio language evidence.
func DetectAudioLanguages(text string, group *string, dualAudio, multiAudio bool) []AudioLanguageEvidence {
	out := []AudioLanguageEvidence{}
	audioText := stripSubtitleText(text)
	explicit := explicitAudioLanguages(audioText)
	langs := map[string]bool{}
	langOrder := []string{}
	addLang := func(code string) {
		if !langs[code] {
			langs[code] = true
			langOrder = append(langOrder, code)
		}
	}
	for _, code := range explicit {
		addLang(code)
	}
	pairPattern := regexp.MustCompile(`(?i)(?:\beng(?:lish)?\b|\bjap(?:anese)?\b|\bjpn\b)\s*[.,/+&_-]\s*(?:\beng(?:lish)?\b|\bjap(?:anese)?\b|\bjpn\b)`)
	if pair := pairPattern.FindString(audioText); pair != "" {
		if regexp.MustCompile(`(?i)\beng`).MatchString(pair) {
			addLang("en")
		}
		if regexp.MustCompile(`(?i)\bjap|\bjpn`).MatchString(pair) {
			addLang("ja")
		}
	}
	explicitEnglishDub := regexp.MustCompile(`(?i)\beng(?:lish)?[.\s-]?(?:dub(?:bed|s)?|audio)\b|\bfuni[ ._-]?dub\b|\be-?dub\b`).MatchString(audioText)
	genericDub := regexp.MustCompile(`(?i)\bdub(?:bed|s)?\b`).MatchString(audioText)
	other := []string{}
	for _, code := range langOrder {
		if code != "en" && code != "ja" {
			other = append(other, code)
		}
	}
	add := func(language, detail string) {
		for _, entry := range out {
			if entry.Language == language {
				return
			}
		}
		out = append(out, AudioLanguageEvidence{Language: language, Source: "title", Confidence: "likely", Detail: detail})
	}
	if dualAudio {
		if len(langs) == 0 {
			add("en", "Dual audio tag")
			add("ja", "Dual audio tag")
		} else {
			for _, code := range langOrder {
				add(code, "Explicit dual-audio language")
			}
		}
	} else if explicitEnglishDub || langs["en"] {
		if !langs["en"] {
			add("en", "English dub tag")
		}
		for _, code := range langOrder {
			detail := "Explicit audio language"
			if code == "en" {
				detail = "English audio tag"
			}
			add(code, detail)
		}
	} else if genericDub && len(other) == 0 {
		add("en", "English dub tag")
	} else if len(langs) > 0 {
		for _, code := range langOrder {
			add(code, "Explicit audio language")
		}
	} else if multiAudio {
		add("multi", "Multi-audio tag")
	}
	if len(out) == 0 && group != nil {
		groupLower := strings.ToLower(*group)
		groupAudio := ""
		for _, entry := range []struct{ group, audio string }{
			{"horriblesubs", "jap"}, {"subsplease", "jap"}, {"erai-raws", "jap"}, {"judas", "jap"},
			{"ember", "dual"}, {"dub", "dub"}, {"kwg", "dual"}, {"ntb", "dual"}, {"utw", "jap"}, {"commie", "jap"},
		} {
			if entry.group == groupLower {
				groupAudio = entry.audio
				break
			}
		}
		switch groupAudio {
		case "dub":
			add("en", "Group "+*group+" releases dubs")
		case "jap":
			add("ja", "Group "+*group+" releases subs")
		case "dual":
			add("en", "Group "+*group+" dual audio")
			add("ja", "Group "+*group+" dual audio")
		}
	}
	if len(out) == 0 {
		out = append(out, AudioLanguageEvidence{Language: "unknown", Source: "title", Confidence: "unknown"})
	}
	return out
}

// DetectSubtitleLanguages infers subtitle languages.
func DetectSubtitleLanguages(text string) []string {
	langs := map[string]bool{}
	order := []string{}
	add := func(code string) {
		if !langs[code] {
			langs[code] = true
			order = append(order, code)
		}
	}
	if regexp.MustCompile(`(?i)\b(?:eng(?:lish)?[.\s-]?subs?|esubs?|softsubs?|subbed|hardsubs?|subs?)\b`).MatchString(text) {
		add("en")
	}
	if regexp.MustCompile(`(?i)\b(?:multi[.\s-]?subs?|multisub)\b`).MatchString(text) {
		add("en")
		add("multi")
	}
	if len(langs) == 0 && regexp.MustCompile(`\[[A-Za-z0-9@.]+\]`).MatchString(text) {
		add("en")
	}
	if subsHint.MatchString(text) && len(langs) == 0 {
		add("en")
	}
	return order
}

// QualityLabel mirrors qualityLabel.
func QualityLabel(resolution int, source, hdr string, isRemux bool, videoCodec string) string {
	parts := []string{}
	if resolution != 0 {
		parts = append(parts, strconv.Itoa(resolution)+"p")
	}
	if isRemux {
		parts = append(parts, "REMUX")
	} else if source != "unknown" {
		parts = append(parts, strings.ToUpper(source))
	}
	if hdr != "sdr" {
		parts = append(parts, strings.ToUpper(strings.ReplaceAll(hdr, "_", " ")))
	}
	if videoCodec != "unknown" {
		parts = append(parts, strings.ToUpper(videoCodec))
	}
	if len(parts) == 0 {
		return "Unknown"
	}
	return strings.Join(parts, " ")
}
