// Package importer ports packages/core/src/import (media import service and helpers).
package importer

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/faaaaq/whydah/internal/catalog"
	"github.com/faaaaq/whydah/internal/evaluation"
	"github.com/faaaaq/whydah/internal/release"
)

// EpisodePair is a provider season/episode pair.
type EpisodePair struct {
	Season  int `json:"season"`
	Episode int `json:"episode"`
}

// AnimeEpisodePairs mirrors animeEpisodePairs.
func AnimeEpisodePairs(season *int, episodes, absoluteEpisodes []int, absoluteMap map[int]catalog.AbsoluteEpisode, seasonOffsets map[int]int) []EpisodePair {
	numbers := []int{}
	seenNumbers := map[int]bool{}
	addNumber := func(number int) {
		if !seenNumbers[number] {
			seenNumbers[number] = true
			numbers = append(numbers, number)
		}
	}
	if len(absoluteEpisodes) > 0 {
		for _, absolute := range absoluteEpisodes {
			addNumber(absolute)
		}
	} else if season != nil {
		offset, ok := seasonOffsets[*season]
		if !ok {
			return []EpisodePair{}
		}
		for _, episode := range episodes {
			addNumber(offset + episode)
		}
	} else {
		for _, episode := range episodes {
			addNumber(episode)
		}
	}
	pairs := []EpisodePair{}
	seenPairs := map[string]bool{}
	for _, absolute := range numbers {
		mapped, ok := absoluteMap[absolute]
		if !ok {
			continue
		}
		key := strings.Join([]string{itoa(mapped.Season), itoa(mapped.Episode)}, ":")
		if seenPairs[key] {
			continue
		}
		seenPairs[key] = true
		pairs = append(pairs, EpisodePair{Season: mapped.Season, Episode: mapped.Episode})
	}
	return pairs
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	negative := value < 0
	if negative {
		value = -value
	}
	digits := []byte{}
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	if negative {
		return "-" + string(digits)
	}
	return string(digits)
}

// AnimeAudioConfig is the import-time anime audio policy.
type AnimeAudioConfig struct {
	Policy          string
	AllowUnverified bool
}

// AnimeAudioVerdict mirrors animeAudioVerdict.
func AnimeAudioVerdict(analyzedLanguages []string, parsedEvidence []release.AudioLanguageEvidence, config AnimeAudioConfig, titleText string) evaluation.AudioPolicyResult {
	evidence := []release.AudioLanguageEvidence{}
	if len(analyzedLanguages) > 0 {
		for _, language := range analyzedLanguages {
			evidence = append(evidence, release.AudioLanguageEvidence{
				Language: language, Source: "analysis", Confidence: "verified", Detail: "ffprobe audio track",
			})
		}
	} else {
		evidence = parsedEvidence
	}
	policy := config.Policy
	if policy == "" {
		policy = evaluation.AudioAny
	}
	return evaluation.EvaluateAudioPolicy(evaluation.NamedAudioPolicy(policy), evidence, evaluation.AudioPolicyOptions{
		AllowUnverified: config.AllowUnverified, TitleText: titleText,
	})
}

var subtitleExtensions = map[string]bool{
	".srt": true, ".ass": true, ".ssa": true, ".vtt": true, ".sub": true, ".idx": true, ".sup": true,
}

// DiscoverSidecarFiles mirrors discoverSidecarFiles.
func DiscoverSidecarFiles(sourcePath string) []string {
	base := strings.TrimSuffix(filepath.Base(sourcePath), filepath.Ext(sourcePath))
	found := []string{}
	seen := map[string]bool{}
	add := func(path string) {
		if !seen[path] {
			seen[path] = true
			found = append(found, path)
		}
	}
	collect := func(dir string) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, entry := range entries {
			if entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			extension := strings.ToLower(filepath.Ext(entry.Name()))
			if !subtitleExtensions[extension] {
				continue
			}
			if entry.Name() == base+extension || strings.HasPrefix(entry.Name(), base+".") {
				add(filepath.Join(dir, entry.Name()))
			}
		}
	}
	root := filepath.Dir(sourcePath)
	collect(root)
	entries, err := os.ReadDir(root)
	if err == nil {
		subtitleDir := regexp.MustCompile(`(?i)^(subs?|subtitles?)$`)
		for _, entry := range entries {
			if entry.IsDir() && subtitleDir.MatchString(entry.Name()) {
				collect(filepath.Join(root, entry.Name()))
			}
		}
	}
	return found
}

var subtitleLanguages = map[string]string{
	"en": "en", "eng": "en", "english": "en", "ja": "ja", "jpn": "ja", "japanese": "ja",
	"es": "es", "spa": "es", "spanish": "es", "fr": "fr", "fre": "fr", "fra": "fr", "french": "fr",
	"de": "de", "ger": "de", "deu": "de", "german": "de", "it": "it", "ita": "it", "italian": "it",
	"pt": "pt", "por": "pt", "portuguese": "pt", "ru": "ru", "rus": "ru", "russian": "ru",
	"ko": "ko", "kor": "ko", "korean": "ko", "zh": "zh", "chi": "zh", "zho": "zh", "chinese": "zh",
}

var subtitleFlags = map[string]bool{"forced": true, "sdh": true, "cc": true, "default": true, "foreign": true}

// SubtitleSuffix mirrors subtitleSuffix.
func SubtitleSuffix(name, videoBase string) *string {
	ext := strings.ToLower(filepath.Ext(name))
	if !subtitleExtensions[ext] {
		return nil
	}
	if name == videoBase+ext {
		value := ext
		return &value
	}
	if !strings.HasPrefix(name, videoBase+".") || len(name) < len(videoBase)+1+len(ext) {
		return nil
	}
	rawTags := name[len(videoBase)+1 : len(name)-len(ext)]
	tags := strings.Split(rawTags, ".")
	language := ""
	flags := []string{}
	for _, tag := range tags {
		if tag == "" {
			continue
		}
		lower := strings.ToLower(tag)
		if language == "" {
			if mapped, ok := subtitleLanguages[lower]; ok {
				language = mapped
				continue
			}
		}
		if subtitleFlags[lower] {
			flags = append(flags, lower)
		}
	}
	parts := []string{}
	if language != "" {
		parts = append(parts, language)
	}
	parts = append(parts, flags...)
	if len(parts) == 0 {
		value := ext
		return &value
	}
	value := "." + strings.Join(parts, ".") + ext
	return &value
}

// CollectVideoFiles mirrors collectVideoFiles.
func CollectVideoFiles(contentPath string, videoExtensions []string) ([]string, error) {
	info, err := os.Stat(contentPath)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return []string{contentPath}, nil
	}
	files := []string{}
	lowerExts := make([]string, 0, len(videoExtensions))
	for _, extension := range videoExtensions {
		lowerExts = append(lowerExts, strings.ToLower(extension))
	}
	var collect func(dir string) error
	collect = func(dir string) error {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			full := filepath.Join(dir, entry.Name())
			if entry.IsDir() {
				if err := collect(full); err != nil {
					return err
				}
				continue
			}
			lower := strings.ToLower(entry.Name())
			for _, extension := range lowerExts {
				if strings.HasSuffix(lower, extension) {
					files = append(files, full)
					break
				}
			}
		}
		return nil
	}
	if err := collect(contentPath); err != nil {
		return nil, err
	}
	return files, nil
}

// IsStillAiringStatus mirrors isStillAiringStatus.
func IsStillAiringStatus(status string) bool {
	value := strings.ToLower(strings.TrimSpace(status))
	if value == "" {
		return false
	}
	for _, candidate := range []string{"returning series", "continuing", "in production", "running", "ongoing", "airing"} {
		if strings.Contains(value, candidate) {
			return true
		}
	}
	return false
}

// ShouldMonitorImport mirrors shouldMonitorImport.
func ShouldMonitorImport(status, kind, policy string) bool {
	if policy == "monitored" {
		return true
	}
	if policy == "unmonitored" {
		return false
	}
	return kind != "movie" && IsStillAiringStatus(status)
}

// EpisodeTitleCandidate is one episode with a title.
type EpisodeTitleCandidate struct {
	ID      string `json:"id"`
	Season  int    `json:"season"`
	Episode int    `json:"episode"`
	Title   string `json:"title"`
}

// EpisodeTitleMatch is returned by MatchEpisodeByTitle.
type EpisodeTitleMatch struct {
	Episode   EpisodeTitleCandidate `json:"episode"`
	Score     float64               `json:"score"`
	Candidate string                `json:"candidate"`
	Title     string                `json:"title"`
}

var qualityWords = map[string]bool{
	"480p": true, "576p": true, "720p": true, "1080p": true, "2160p": true, "4k": true, "uhd": true,
	"hdr": true, "hdr10": true, "hdr10+": true, "dv": true, "dolby": true, "vision": true, "web": true,
	"webdl": true, "web-dl": true, "webrip": true, "bluray": true, "blu-ray": true, "bdrip": true,
	"brrip": true, "remux": true, "hdtv": true, "dvdrip": true, "x264": true, "x265": true, "h264": true,
	"h265": true, "hevc": true, "avc": true, "av1": true, "xvid": true, "divx": true, "10bit": true,
	"8bit": true, "aac": true, "ac3": true, "eac3": true, "ddp": true, "dd": true, "dts": true,
	"truehd": true, "atmos": true, "flac": true, "opus": true, "mp3": true, "proper": true, "repack": true,
}

var (
	fileExtPattern    = regexp.MustCompile(`\.[A-Za-z0-9]{2,5}$`)
	episodeSxePattern = regexp.MustCompile(`[Ss]\d{1,2}[Ee]\d{1,3}((?:[-–]?[Ee]?\d{1,3})*)`)
	absoluteEpPattern = regexp.MustCompile(`(?:^|[\s._-])-?\s*(\d{1,4})(?:v\d)?\s*[-.]\s+(.+)$`)
	restLeadStrip     = regexp.MustCompile(`^[\s._-]+`)
	firstBracket      = regexp.MustCompile(`^\[([^\]]+)\]`)
	anyBracket        = regexp.MustCompile(`\[[^\]]*\]`)
	tokenSplit        = regexp.MustCompile(`[.\s_]+`)
	tokenTrimDash     = regexp.MustCompile(`^-+|-+$`)
	upperGroupToken   = regexp.MustCompile(`^[A-Z0-9]{2,15}$`)
	resolutionToken   = regexp.MustCompile(`^\d{3,4}p$`)
	trailingTitleTrim = regexp.MustCompile(`[-.]+$`)
	trailingGroupTrim = regexp.MustCompile(`-[A-Z0-9]{2,15}$`)
)

// ExtractEpisodeTitle mirrors extractEpisodeTitle.
func ExtractEpisodeTitle(fileName string) *string {
	text := fileExtPattern.ReplaceAllString(fileName, "")
	rest := ""
	hasRest := false
	if loc := episodeSxePattern.FindStringSubmatchIndex(text); loc != nil {
		rest = text[loc[1]:]
		hasRest = true
	} else if match := absoluteEpPattern.FindStringSubmatch(text); len(match) > 2 {
		rest = match[2]
		hasRest = true
	}
	if !hasRest {
		return nil
	}
	rest = restLeadStrip.ReplaceAllString(rest, "")
	rest = firstBracket.ReplaceAllString(rest, "$1")
	rest = anyBracket.ReplaceAllString(rest, " ")
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return nil
	}
	tokens := tokenSplit.Split(rest, -1)
	kept := []string{}
	for _, token := range tokens {
		clean := tokenTrimDash.ReplaceAllString(token, "")
		lower := strings.ToLower(clean)
		if clean == "" {
			continue
		}
		if len(kept) > 0 && upperGroupToken.MatchString(clean) && strings.ToLower(clean) != clean && strings.ToUpper(clean) == clean {
			break
		}
		if qualityWords[lower] {
			break
		}
		if resolutionToken.MatchString(lower) {
			break
		}
		if qualityWords[strings.ReplaceAll(lower, ".", "")] {
			break
		}
		kept = append(kept, clean)
	}
	title := strings.Join(kept, " ")
	title = trailingTitleTrim.ReplaceAllString(title, "")
	title = trailingGroupTrim.ReplaceAllString(title, "")
	title = strings.TrimSpace(title)
	if len(title) < 3 {
		return nil
	}
	return &title
}

var titleStopwords = map[string]bool{
	"the": true, "and": true, "a": true, "an": true, "of": true, "to": true, "in": true, "on": true,
	"for": true, "with": true, "is": true, "it": true, "at": true, "by": true,
}

func significantTokens(text string) map[string]bool {
	out := map[string]bool{}
	for _, word := range strings.Fields(evaluation.NormalizeTitle(text)) {
		if len(word) >= 3 && !titleStopwords[word] {
			out[word] = true
		}
	}
	return out
}

func titleSimilarity(left, right string) float64 {
	a := evaluation.NormalizeTitle(left)
	b := evaluation.NormalizeTitle(right)
	if a == "" || b == "" {
		return 0
	}
	if a == b {
		return 1
	}
	if len(a) >= 8 && len(b) >= 8 && (strings.Contains(a, b) || strings.Contains(b, a)) {
		return 0.92
	}
	ta := significantTokens(left)
	tb := significantTokens(right)
	if len(ta) == 0 || len(tb) == 0 {
		return 0
	}
	overlap := 0
	for word := range ta {
		if tb[word] {
			overlap++
		}
	}
	if overlap == 0 {
		return 0
	}
	minSize := len(ta)
	if len(tb) < minSize {
		minSize = len(tb)
	}
	containment := float64(overlap) / float64(minSize)
	jaccard := float64(overlap) / float64(len(ta)+len(tb)-overlap)
	if overlap == 1 && minSize == 1 {
		v := containment * 0.9
		if v > 0.8 {
			v = 0.8
		}
		return v
	}
	aValue := containment * 0.97
	if jaccard > aValue {
		return jaccard
	}
	return aValue
}

// MatchEpisodeByTitle mirrors matchEpisodeByTitle.
func MatchEpisodeByTitle(candidates []string, episodes []EpisodeTitleCandidate, minScore float64) *EpisodeTitleMatch {
	if minScore == 0 {
		minScore = 0.85
	}
	cleaned := []string{}
	seen := map[string]bool{}
	for _, candidate := range candidates {
		trimmed := strings.TrimSpace(candidate)
		if len(trimmed) >= 3 && !seen[trimmed] {
			seen[trimmed] = true
			cleaned = append(cleaned, trimmed)
		}
	}
	if len(cleaned) == 0 {
		return nil
	}
	scored := []EpisodeTitleMatch{}
	for _, candidate := range cleaned {
		var best *EpisodeTitleMatch
		for _, episode := range episodes {
			if episode.Title == "" {
				continue
			}
			score := titleSimilarity(candidate, episode.Title)
			if best == nil || score > best.Score {
				copy := EpisodeTitleMatch{Episode: episode, Score: score, Candidate: candidate, Title: episode.Title}
				best = &copy
			}
		}
		if best != nil && best.Score >= minScore {
			scored = append(scored, *best)
		}
	}
	if len(scored) == 0 {
		return nil
	}
	sort.SliceStable(scored, func(i, j int) bool { return scored[i].Score > scored[j].Score })
	top := scored[0]
	for _, match := range scored {
		if match.Episode.ID != top.Episode.ID && match.Score >= top.Score-0.05 {
			return nil
		}
	}
	for _, episode := range episodes {
		if episode.ID != top.Episode.ID && titleSimilarity(top.Candidate, episode.Title) >= top.Score-0.02 {
			return nil
		}
	}
	return &top
}
