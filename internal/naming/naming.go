// Package naming ports the filename template renderer from
// packages/core/src/import/naming.ts.
package naming

import (
	"fmt"
	"regexp"
	"strings"
)

// Release carries the subset of release metadata used by naming tokens.
type Release struct {
	Resolution    int
	HDR           string
	VideoCodec    string
	AudioCodec    string
	AudioChannels string
	ReleaseGroup  string
	QualityName   string
}

// Context holds token values for rendering a naming template.
type Context struct {
	Title             string
	Year              *int64
	Edition           *string
	ImdbID            *string
	TvdbID            *int64
	TmdbID            *int64
	Season            *int
	Episode           *int
	EpisodeEnd        *int
	EpisodeTitle      *string
	AirDate           *string
	Release           *Release
	QualityName       *string
	Resolution        *int
	VideoDynamicRange *string
	VideoCodec        *string
	AudioCodec        *string
	AudioChannels     *string
	HDR               *string
	Group             *string
	Absolute          *int
}

// Config mirrors NamingConfig.
type Config struct {
	MovieFolder      string
	MovieFile        string
	EditionSuffix    string
	SeriesFolder     string
	SeasonFolder     string
	EpisodeFile      string
	MultiEpisodeFile string
	SpecialsFolder   string
}

// PlannedPath is the output of a naming plan.
type PlannedPath struct {
	Folder       string `json:"folder"`
	FileName     string `json:"fileName"`
	RelativePath string `json:"relativePath"`
}

var (
	illegalChars  = regexp.MustCompile(`[<>:"/\\|?*\x00-\x1f]`)
	spaces2       = regexp.MustCompile(`\s{2,}`)
	trimDots      = regexp.MustCompile(`^[.\s]+|[.\s]+$`)
	tokenPattern  = regexp.MustCompile(`\{([^}]+)\}`)
	bracketPatter = regexp.MustCompile(`\[([^[\]]*)\]`)
	colonDigits   = regexp.MustCompile(`:\d+$`)
	spaceOrDot    = regexp.MustCompile(`[\s.]`)
	spaceSuffix   = regexp.MustCompile(`(?i) (title|edition|year|quality|codec|channels|group)$`)
	emptyPair     = regexp.MustCompile(`\(\s*\)|\[\s*\]`)
	leadingDash   = regexp.MustCompile(`^[-.](\s|$)\s*`)
	middleDash    = regexp.MustCompile(`(^|[\s(\[])-{2}\s*([-.)\]]|$)`)
	trailingDash  = regexp.MustCompile(`\s*[-.]+$`)
	spaceOpenPar  = regexp.MustCompile(`\(\s+`)
	spaceClosePar = regexp.MustCompile(`\s+\)`)
	spaceOpenBr   = regexp.MustCompile(`\[\s+`)
	spaceCloseBr  = regexp.MustCompile(`\s+\]`)
	emptyToken    = regexp.MustCompile(`\{\}`)
)

// SanitizeSegment mirrors sanitizeSegment.
func SanitizeSegment(value string) string {
	out := illegalChars.ReplaceAllString(value, "")
	out = spaces2.ReplaceAllString(out, " ")
	out = trimDots.ReplaceAllString(out, "")
	runes := []rune(out)
	if len(runes) > 200 {
		out = string(runes[:200])
	}
	return out
}

func dynamicRange(hdr string) *string {
	var value string
	switch hdr {
	case "dolby_vision":
		value = "DV"
	case "hdr10_plus":
		value = "HDR10+"
	case "hdr10":
		value = "HDR10"
	case "hlg":
		value = "HLG"
	case "sdr":
		value = "SDR"
	default:
		return nil
	}
	return &value
}

func known(value *string) *string {
	if value == nil || *value == "" {
		return nil
	}
	trimmed := strings.TrimSpace(*value)
	if trimmed == "" || strings.EqualFold(trimmed, "unknown") {
		return nil
	}
	return &trimmed
}

func strPtr(value string) *string { return &value }

func pad(n, width int) string {
	if width <= 0 {
		width = 2
	}
	return fmt.Sprintf("%0*d", width, n)
}

func token(name string, ctx Context) *string {
	key := strings.TrimSpace(name)
	lower := strings.ToLower(colonDigits.ReplaceAllString(key, ""))
	release := ctx.Release
	switch lower {
	case "movie title", "series title", "title":
		return strPtr(ctx.Title)
	case "release year":
		if ctx.Year != nil && *ctx.Year != 0 {
			return strPtr(fmt.Sprintf("%d", *ctx.Year))
		}
		return nil
	case "edition":
		return ctx.Edition
	case "imdbid":
		return ctx.ImdbID
	case "tvdbid":
		if ctx.TvdbID != nil && *ctx.TvdbID != 0 {
			return strPtr(fmt.Sprintf("%d", *ctx.TvdbID))
		}
		return nil
	case "tmdbid":
		if ctx.TmdbID != nil && *ctx.TmdbID != 0 {
			return strPtr(fmt.Sprintf("%d", *ctx.TmdbID))
		}
		return nil
	case "tmdb tag", "tmdbidtag", "tmdbtag":
		if ctx.TmdbID != nil && *ctx.TmdbID != 0 {
			return strPtr(fmt.Sprintf("[tmdbid-%d]", *ctx.TmdbID))
		}
		return nil
	case "tvdb tag", "tvdbidtag", "tvdbtag":
		if ctx.TvdbID != nil && *ctx.TvdbID != 0 {
			return strPtr(fmt.Sprintf("[tvdbid-%d]", *ctx.TvdbID))
		}
		return nil
	case "imdb tag", "imdbidtag", "imdbtag":
		if ctx.ImdbID != nil && *ctx.ImdbID != "" {
			return strPtr(fmt.Sprintf("[imdbid-%s]", *ctx.ImdbID))
		}
		return nil
	case "season":
		if ctx.Season != nil {
			return strPtr(pad(*ctx.Season, 2))
		}
		return nil
	case "episode":
		if ctx.Episode != nil {
			return strPtr(pad(*ctx.Episode, 2))
		}
		return nil
	case "episodeend":
		if ctx.EpisodeEnd != nil {
			return strPtr(pad(*ctx.EpisodeEnd, 2))
		}
		return nil
	case "episode title":
		return ctx.EpisodeTitle
	case "air date":
		return ctx.AirDate
	case "absolute":
		if ctx.Absolute != nil {
			return strPtr(fmt.Sprintf("%03d", *ctx.Absolute))
		}
		return nil
	case "resolution":
		resolution := 0
		if ctx.Resolution != nil {
			resolution = *ctx.Resolution
		} else if release != nil {
			resolution = release.Resolution
		}
		if resolution > 0 {
			return strPtr(fmt.Sprintf("%dp", resolution))
		}
		return nil
	case "dynamic range", "video dynamic range":
		if ctx.VideoDynamicRange != nil {
			return ctx.VideoDynamicRange
		}
		if release != nil {
			return dynamicRange(release.HDR)
		}
		return nil
	case "video format", "format":
		resolution := 0
		if ctx.Resolution != nil {
			resolution = *ctx.Resolution
		} else if release != nil {
			resolution = release.Resolution
		}
		resolutionText := ""
		if resolution > 0 {
			resolutionText = fmt.Sprintf("%dp", resolution)
		}
		var rangeValue string
		if ctx.VideoDynamicRange != nil {
			rangeValue = *ctx.VideoDynamicRange
		} else if release != nil {
			if rng := dynamicRange(release.HDR); rng != nil {
				rangeValue = *rng
			}
		}
		parts := []string{}
		if resolutionText != "" {
			parts = append(parts, resolutionText)
		}
		if rangeValue != "" {
			parts = append(parts, rangeValue)
		}
		if len(parts) == 0 {
			return nil
		}
		return strPtr(strings.Join(parts, " "))
	case "quality full", "quality":
		if ctx.QualityName != nil {
			return known(ctx.QualityName)
		}
		if release != nil {
			return known(&release.QualityName)
		}
		return nil
	case "mediainfo videocodec", "video codec":
		if ctx.VideoCodec != nil {
			return known(ctx.VideoCodec)
		}
		if release != nil {
			return known(&release.VideoCodec)
		}
		return nil
	case "mediainfo audiocodec", "audio codec":
		if ctx.AudioCodec != nil {
			return known(ctx.AudioCodec)
		}
		if release != nil {
			return known(&release.AudioCodec)
		}
		return nil
	case "mediainfo audiochannels":
		if ctx.AudioChannels != nil {
			return known(ctx.AudioChannels)
		}
		if release != nil {
			return known(&release.AudioChannels)
		}
		return nil
	case "mediainfo videodepth", "hdr":
		if ctx.HDR != nil {
			return ctx.HDR
		}
		if release != nil && release.HDR != "" && release.HDR != "sdr" {
			return strPtr(strings.ToUpper(release.HDR))
		}
		return nil
	case "release group":
		if ctx.Group != nil {
			return ctx.Group
		}
		if release != nil && release.ReleaseGroup != "" {
			return strPtr(release.ReleaseGroup)
		}
		return nil
	default:
		return nil
	}
}

func substituteTokens(template string, ctx Context) string {
	out := tokenPattern.ReplaceAllStringFunc(template, func(match string) string {
		sub := tokenPattern.FindStringSubmatch(match)
		if len(sub) < 2 {
			return ""
		}
		name := sub[1]
		value := token(name, ctx)
		if value == nil {
			return ""
		}
		if spaceOrDot.MatchString(*value) || spaceSuffix.MatchString(name) {
			return " " + *value + " "
		}
		return *value
	})
	out = emptyToken.ReplaceAllString(out, "")
	out = spaces2.ReplaceAllString(out, " ")
	out = spaceOpenPar.ReplaceAllString(out, "(")
	out = spaceClosePar.ReplaceAllString(out, ")")
	out = spaceOpenBr.ReplaceAllString(out, "[")
	out = spaceCloseBr.ReplaceAllString(out, "]")
	return strings.TrimSpace(out)
}

// RenderTemplate mirrors renderTemplate.
func RenderTemplate(template string, ctx Context) string {
	out := template
	for i := 0; i < 5; i++ {
		next := bracketPatter.ReplaceAllStringFunc(out, func(match string) string {
			sub := bracketPatter.FindStringSubmatch(match)
			inner := ""
			if len(sub) >= 2 {
				inner = sub[1]
			}
			matches := tokenPattern.FindAllStringSubmatch(inner, -1)
			if len(matches) > 0 {
				allMissing := true
				for _, m := range matches {
					if len(m) >= 2 && token(m[1], ctx) != nil {
						allMissing = false
						break
					}
				}
				if allMissing {
					return ""
				}
			}
			rendered := substituteTokens(inner, ctx)
			if rendered != "" {
				return " " + rendered
			}
			return ""
		})
		if next == out {
			break
		}
		out = next
	}
	out = substituteTokens(out, ctx)
	prev := ""
	for prev != out {
		prev = out
		out = emptyPair.ReplaceAllString(out, "")
		out = leadingDash.ReplaceAllString(out, "")
		out = middleDash.ReplaceAllString(out, "$1$2")
		out = trailingDash.ReplaceAllString(out, "")
		out = spaces2.ReplaceAllString(out, " ")
		out = strings.TrimSpace(out)
	}
	return out
}

// PlanMoviePath mirrors planMoviePath.
func PlanMoviePath(ctx Context, config Config) PlannedPath {
	folder := SanitizeSegment(RenderTemplate(config.MovieFolder, ctx))
	file := SanitizeSegment(RenderTemplate(config.MovieFile, ctx))
	return PlannedPath{Folder: folder, FileName: file, RelativePath: folder + "/" + file}
}

// PlanSeriesFolder mirrors planSeriesFolder.
func PlanSeriesFolder(ctx Context, config Config) string {
	return SanitizeSegment(RenderTemplate(config.SeriesFolder, ctx))
}

// PlanEpisodePath mirrors planEpisodePath.
func PlanEpisodePath(ctx Context, config Config) PlannedPath {
	series := SanitizeSegment(RenderTemplate(config.SeriesFolder, ctx))
	seasonFolder := SanitizeSegment(RenderTemplate(config.SeasonFolder, ctx))
	if ctx.Season != nil && *ctx.Season == 0 {
		seasonFolder = SanitizeSegment(RenderTemplate(config.SpecialsFolder, ctx))
	}
	template := config.EpisodeFile
	if ctx.EpisodeEnd != nil && (ctx.Episode == nil || *ctx.EpisodeEnd != *ctx.Episode) {
		template = config.MultiEpisodeFile
	}
	file := SanitizeSegment(RenderTemplate(template, ctx))
	return PlannedPath{
		Folder:       series + "/" + seasonFolder,
		FileName:     file,
		RelativePath: series + "/" + seasonFolder + "/" + file,
	}
}

// PreviewNaming mirrors previewNaming in import/naming.ts.
func PreviewNaming(config Config, kind string) PlannedPath {
	release := &Release{
		Resolution: 1080, HDR: "sdr", VideoCodec: "x264", AudioCodec: "eac3",
		AudioChannels: "5.1", ReleaseGroup: "GROUP", QualityName: "WEB-DL-1080p",
	}
	year := int64(2024)
	imdb := "tt1234567"
	tmdb := int64(12345)
	tvdb := int64(12345)
	ctx := Context{
		Title: "Example Movie", Year: &year, Edition: strPtr("Director's Cut"),
		ImdbID: &imdb, TmdbID: &tmdb, TvdbID: &tvdb, Release: release,
	}
	if kind != "movie" {
		seriesYear := int64(2022)
		season := 1
		episode := 2
		episodeTitle := "Pilot"
		ctx.Title = "Example Series"
		ctx.Year = &seriesYear
		ctx.Edition = nil
		ctx.Season = &season
		ctx.Episode = &episode
		ctx.EpisodeTitle = &episodeTitle
		return PlanEpisodePath(ctx, config)
	}
	return PlanMoviePath(ctx, config)
}
