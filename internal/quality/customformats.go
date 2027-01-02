package quality

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/faaaaq/whydah/internal/release"
)

// FormatSpec mirrors the FormatSpec union in quality/customFormats.ts.
type FormatSpec struct {
	Kind       string       `json:"kind"`
	Pattern    string       `json:"pattern,omitempty"`
	Negate     bool         `json:"negate,omitempty"`
	Groups     []string     `json:"groups,omitempty"`
	Values     []any        `json:"values,omitempty"`
	Languages  []string     `json:"languages,omitempty"`
	Expected   bool         `json:"expected,omitempty"`
	MinBytes   *int64       `json:"minBytes,omitempty"`
	MaxBytes   *int64       `json:"maxBytes,omitempty"`
	QualityIDs []int        `json:"qualityIds,omitempty"`
	Flag       string       `json:"flag,omitempty"`
	Specs      []FormatSpec `json:"specs,omitempty"`
}

// CustomFormat mirrors CustomFormat in quality/customFormats.ts.
type CustomFormat struct {
	ID           string      `json:"id"`
	Name         string      `json:"name"`
	IncludeWhen  FormatSpec  `json:"includeWhen"`
	ExcludeWhen  *FormatSpec `json:"excludeWhen"`
	ScoreDefault int         `json:"scoreDefault"`
	BuiltinKey   string      `json:"builtinKey,omitempty"`
}

// SpecResult is one evaluated format spec.
type SpecResult struct {
	OK     bool    `json:"ok"`
	Label  string  `json:"label"`
	Detail *string `json:"detail,omitempty"`
}

// FormatEvaluation is the result of evaluating one custom format.
type FormatEvaluation struct {
	FormatID string      `json:"formatId"`
	Name     string      `json:"name"`
	Matched  bool        `json:"matched"`
	Score    int         `json:"score"`
	Include  SpecResult  `json:"include"`
	Exclude  *SpecResult `json:"exclude,omitempty"`
}

// EvaluateSpec evaluates a format spec against a release.
func EvaluateSpec(spec FormatSpec, rel release.ParsedRelease, qualities []QualityDefinition) SpecResult {
	neg := spec.Negate
	finish := func(ok bool, label string, detail *string) SpecResult {
		if neg {
			ok = !ok
			label = "NOT " + label
		}
		return SpecResult{OK: ok, Label: label, Detail: detail}
	}
	strDetail := func(value string) *string { return &value }
	switch spec.Kind {
	case "releaseTitle":
		re, err := regexp.Compile("(?i)" + spec.Pattern)
		ok := false
		if err == nil {
			ok = re.MatchString(rel.Title)
		}
		return finish(ok, fmt.Sprintf("title ~ /%s/", spec.Pattern), nil)
	case "releaseGroup":
		ok := false
		if rel.ReleaseGroup != nil {
			lower := strings.ToLower(*rel.ReleaseGroup)
			for _, group := range spec.Groups {
				if strings.ToLower(group) == lower {
					ok = true
					break
				}
			}
		}
		return finish(ok, fmt.Sprintf("group ∈ [%s]", strings.Join(spec.Groups, ", ")), rel.ReleaseGroup)
	case "resolution":
		ok := containsInt(spec.Values, rel.Resolution)
		return finish(ok, fmt.Sprintf("resolution ∈ [%s]", joinValues(spec.Values)), strDetail(strconv.Itoa(rel.Resolution)))
	case "source":
		ok := containsValueString(spec.Values, rel.Source)
		return finish(ok, fmt.Sprintf("source ∈ [%s]", joinValues(spec.Values)), strDetail(rel.Source))
	case "videoCodec":
		ok := containsValueString(spec.Values, rel.VideoCodec)
		return finish(ok, fmt.Sprintf("video ∈ [%s]", joinValues(spec.Values)), strDetail(rel.VideoCodec))
	case "audioCodec":
		ok := containsValueString(spec.Values, rel.AudioCodec)
		return finish(ok, fmt.Sprintf("audio ∈ [%s]", joinValues(spec.Values)), strDetail(rel.AudioCodec))
	case "audioChannels":
		ok := rel.AudioChannels != nil && containsValueString(spec.Values, *rel.AudioChannels)
		var detail *string
		if rel.AudioChannels != nil {
			detail = strDetail(*rel.AudioChannels)
		}
		return finish(ok, fmt.Sprintf("channels ∈ [%s]", joinValues(spec.Values)), detail)
	case "hdr":
		ok := containsValueString(spec.Values, rel.Hdr)
		return finish(ok, fmt.Sprintf("hdr ∈ [%s]", joinValues(spec.Values)), strDetail(rel.Hdr))
	case "language":
		langs := make([]string, 0, len(rel.AudioLanguages))
		for _, entry := range rel.AudioLanguages {
			langs = append(langs, entry.Language)
		}
		ok := false
		for _, wanted := range spec.Languages {
			if containsString(langs, wanted) {
				ok = true
				break
			}
		}
		return finish(ok, fmt.Sprintf("audio language ∈ [%s]", strings.Join(spec.Languages, ",")), strDetail(strings.Join(langs, ",")))
	case "subtitleLanguage":
		ok := false
		for _, wanted := range spec.Languages {
			if containsString(rel.SubtitleLanguages, wanted) {
				ok = true
				break
			}
		}
		return finish(ok, fmt.Sprintf("subtitle language ∈ [%s]", strings.Join(spec.Languages, ",")), strDetail(strings.Join(rel.SubtitleLanguages, ",")))
	case "dualAudio":
		return finish(rel.IsDualAudio == spec.Expected, fmt.Sprintf("dual audio = %t", spec.Expected), nil)
	case "multiAudio":
		return finish(rel.IsMultiAudio == spec.Expected, fmt.Sprintf("multi audio = %t", spec.Expected), nil)
	case "uncensored":
		return finish(rel.IsUncensored == spec.Expected, fmt.Sprintf("uncensored = %t", spec.Expected), nil)
	case "edition":
		ok := false
		if rel.Edition != nil {
			lower := strings.ToLower(*rel.Edition)
			for _, value := range spec.Values {
				if text, isText := value.(string); isText && strings.ToLower(text) == lower {
					ok = true
					break
				}
			}
		}
		return finish(ok, fmt.Sprintf("edition ∈ [%s]", joinValues(spec.Values)), rel.Edition)
	case "size":
		ok := (spec.MinBytes == nil || rel.SizeBytes >= *spec.MinBytes) &&
			(spec.MaxBytes == nil || rel.SizeBytes <= *spec.MaxBytes)
		label := fmt.Sprintf("size within [%d, ∞]", int64(0))
		if spec.MinBytes != nil {
			label = fmt.Sprintf("size within [%d, ∞]", *spec.MinBytes)
		}
		if spec.MaxBytes != nil {
			label = fmt.Sprintf("size within [%d, %d]", derefInt64(spec.MinBytes), *spec.MaxBytes)
		}
		return finish(ok, label, strDetail(strconv.FormatInt(rel.SizeBytes, 10)))
	case "quality":
		q := ResolveQuality(rel, qualities)
		ok := false
		for _, id := range spec.QualityIDs {
			if id == q.ID {
				ok = true
				break
			}
		}
		return finish(ok, fmt.Sprintf("quality ∈ [%s]", joinInts(spec.QualityIDs)), strDetail(q.Name))
	case "indexerFlag":
		ok := containsString(rel.IndexerFlags, spec.Flag)
		return finish(ok, "flag "+spec.Flag, nil)
	case "all", "any", "none":
		results := make([]SpecResult, 0, len(spec.Specs))
		labels := make([]string, 0, len(spec.Specs))
		allOK := true
		anyOK := false
		allNotOK := true
		for _, nested := range spec.Specs {
			result := EvaluateSpec(nested, rel, qualities)
			results = append(results, result)
			labels = append(labels, result.Label)
			if !result.OK {
				allOK = false
			}
			if result.OK {
				anyOK = true
				allNotOK = false
			}
		}
		var ok bool
		switch spec.Kind {
		case "all":
			ok = allOK
		case "any":
			ok = anyOK
		default:
			ok = allNotOK
		}
		if neg {
			ok = !ok
		}
		return SpecResult{OK: ok, Label: fmt.Sprintf("%s(%s)", strings.ToUpper(spec.Kind), strings.Join(labels, ", "))}
	default:
		return SpecResult{OK: false, Label: "unknown spec"}
	}
}

// EvaluateCustomFormat evaluates a single custom format.
func EvaluateCustomFormat(format CustomFormat, rel release.ParsedRelease, qualities []QualityDefinition, scoreOverride *int) FormatEvaluation {
	include := EvaluateSpec(format.IncludeWhen, rel, qualities)
	var exclude *SpecResult
	if format.ExcludeWhen != nil {
		result := EvaluateSpec(*format.ExcludeWhen, rel, qualities)
		exclude = &result
	}
	matched := include.OK && !(exclude != nil && exclude.OK)
	score := format.ScoreDefault
	if scoreOverride != nil {
		score = *scoreOverride
	}
	if !matched {
		score = 0
	}
	return FormatEvaluation{
		FormatID: format.ID, Name: format.Name, Matched: matched, Score: score,
		Include: include, Exclude: exclude,
	}
}

// EvaluateAllFormats evaluates formats with per-format score overrides.
func EvaluateAllFormats(formats []CustomFormat, rel release.ParsedRelease, scores map[string]int, qualities []QualityDefinition) []FormatEvaluation {
	out := make([]FormatEvaluation, 0, len(formats))
	for _, format := range formats {
		var override *int
		if scores != nil {
			if value, ok := scores[format.ID]; ok {
				v := value
				override = &v
			}
		}
		out = append(out, EvaluateCustomFormat(format, rel, qualities, override))
	}
	return out
}

func derefInt64(value *int64) int64 {
	if value == nil {
		return 0
	}
	return *value
}

func containsString(list []string, wanted string) bool {
	for _, item := range list {
		if item == wanted {
			return true
		}
	}
	return false
}

func containsValueString(values []any, wanted string) bool {
	for _, value := range values {
		switch typed := value.(type) {
		case string:
			if typed == wanted {
				return true
			}
		case json.Number:
			if typed.String() == wanted {
				return true
			}
		}
	}
	return false
}

func containsInt(values []any, wanted int) bool {
	for _, value := range values {
		switch typed := value.(type) {
		case int:
			if typed == wanted {
				return true
			}
		case int64:
			if int(typed) == wanted {
				return true
			}
		case float64:
			if int(typed) == wanted {
				return true
			}
		case json.Number:
			if n, err := typed.Int64(); err == nil && int(n) == wanted {
				return true
			}
		}
	}
	return false
}

func joinValues(values []any) string {
	parts := make([]string, 0, len(values))
	for _, value := range values {
		switch typed := value.(type) {
		case string:
			parts = append(parts, typed)
		case json.Number:
			parts = append(parts, typed.String())
		default:
			parts = append(parts, fmt.Sprint(typed))
		}
	}
	return strings.Join(parts, ",")
}

func joinInts(values []int) string {
	parts := make([]string, 0, len(values))
	for _, value := range values {
		parts = append(parts, strconv.Itoa(value))
	}
	return strings.Join(parts, ",")
}

// BuiltinCustomFormats mirrors BUILTIN_CUSTOM_FORMATS.
var BuiltinCustomFormats = []CustomFormat{
	{BuiltinKey: "dual-audio", Name: "Dual Audio", IncludeWhen: FormatSpec{Kind: "dualAudio", Expected: true}, ScoreDefault: 50},
	{BuiltinKey: "english-dub", Name: "English Dub", IncludeWhen: FormatSpec{Kind: "language", Languages: []string{"en"}}, ExcludeWhen: &FormatSpec{Kind: "dualAudio", Expected: true}, ScoreDefault: 40},
	{BuiltinKey: "japanese-audio", Name: "Japanese Audio", IncludeWhen: FormatSpec{Kind: "language", Languages: []string{"ja"}}, ScoreDefault: 0},
	{BuiltinKey: "uncensored", Name: "Uncensored", IncludeWhen: FormatSpec{Kind: "uncensored", Expected: true}, ScoreDefault: 25},
	{BuiltinKey: "x265", Name: "HEVC / x265", IncludeWhen: FormatSpec{Kind: "videoCodec", Values: []any{"x265"}}, ScoreDefault: 20},
	{BuiltinKey: "x264", Name: "AVC / x264", IncludeWhen: FormatSpec{Kind: "videoCodec", Values: []any{"x264"}}, ScoreDefault: 0},
	{BuiltinKey: "dolby-vision", Name: "Dolby Vision", IncludeWhen: FormatSpec{Kind: "hdr", Values: []any{"dolby_vision"}}, ScoreDefault: 30},
	{BuiltinKey: "hdr10", Name: "HDR10", IncludeWhen: FormatSpec{Kind: "hdr", Values: []any{"hdr10", "hdr10_plus"}}, ScoreDefault: 20},
	{BuiltinKey: "atmos", Name: "Atmos / TrueHD", IncludeWhen: FormatSpec{Kind: "audioCodec", Values: []any{"truehd"}}, ScoreDefault: 15},
	{BuiltinKey: "multi-audio", Name: "Multi Audio", IncludeWhen: FormatSpec{Kind: "multiAudio", Expected: true}, ScoreDefault: 10},
	{BuiltinKey: "remux", Name: "Remux", IncludeWhen: FormatSpec{Kind: "source", Values: []any{"remux"}}, ScoreDefault: 35},
	{BuiltinKey: "season-batch", Name: "Season Pack", IncludeWhen: FormatSpec{Kind: "releaseTitle", Pattern: `\b(complete|batch|S\d{2})\b`}, ScoreDefault: 5},
}
