package announce

import (
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/faaaaq/whydah/internal/filters"
	"github.com/faaaaq/whydah/internal/release"
)

// FilterContext is the release context for announcement filter evaluation.
type FilterContext struct {
	Release release.ParsedRelease
	Tracker *string
	Indexer *string
	AgeDays *float64
	Seeders *int
}

// ConditionResult is one evaluated condition.
type ConditionResult struct {
	Node     filters.Node `json:"node"`
	Passed   bool         `json:"passed"`
	Actual   string       `json:"actual"`
	Expected string       `json:"expected"`
}

// FilterResult is the result of evaluating a filter tree.
type FilterResult struct {
	Matched    bool              `json:"matched"`
	Score      int               `json:"score"`
	Conditions []ConditionResult `json:"conditions"`
	Reason     string            `json:"reason"`
}

func jsString(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	case bool:
		if v {
			return "true"
		}
		return "false"
	case int:
		return strconv.Itoa(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case int32:
		return strconv.FormatInt(int64(v), 10)
	case uint32:
		return strconv.FormatUint(uint64(v), 10)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(v), 'f', -1, 64)
	case json.Number:
		return v.String()
	case []string:
		return strings.Join(v, ",")
	case []int:
		parts := make([]string, 0, len(v))
		for _, item := range v {
			parts = append(parts, strconv.Itoa(item))
		}
		return strings.Join(parts, ",")
	case []any:
		parts := make([]string, 0, len(v))
		for _, item := range v {
			parts = append(parts, jsString(item))
		}
		return strings.Join(parts, ",")
	default:
		encoded, err := json.Marshal(v)
		if err == nil {
			return string(encoded)
		}
		return ""
	}
}

func strValue(value any) string {
	return strings.ToLower(jsString(value))
}

func fieldValue(ctx FilterContext, field string) any {
	r := ctx.Release
	switch field {
	case "title":
		return r.CleanTitle
	case "releaseName":
		return r.Title
	case "releaseGroup":
		if r.ReleaseGroup != nil {
			return *r.ReleaseGroup
		}
		return ""
	case "resolution":
		return r.Resolution
	case "source":
		return r.Source
	case "videoCodec":
		return r.VideoCodec
	case "audioCodec":
		return r.AudioCodec
	case "hdr":
		return r.Hdr
	case "audioLanguage":
		out := make([]string, 0, len(r.AudioLanguages))
		for _, entry := range r.AudioLanguages {
			out = append(out, entry.Language)
		}
		return out
	case "dualAudio":
		return r.IsDualAudio
	case "subtitleLanguage":
		return append([]string{}, r.SubtitleLanguages...)
	case "season":
		if r.Season == nil {
			return -1
		}
		return *r.Season
	case "episode":
		if len(r.Episodes) == 0 {
			return -1
		}
		return r.Episodes[0]
	case "category":
		parts := make([]string, 0, len(r.Categories))
		for _, category := range r.Categories {
			parts = append(parts, strconv.Itoa(category))
		}
		return strings.Join(parts, ",")
	case "tracker":
		if ctx.Tracker != nil {
			return *ctx.Tracker
		}
		if r.IndexerName != nil {
			return *r.IndexerName
		}
		return ""
	case "size":
		return r.SizeBytes
	case "freeleech":
		return r.Freeleech
	case "age":
		if ctx.AgeDays != nil {
			return *ctx.AgeDays
		}
		return 0
	case "uncensored":
		return r.IsUncensored
	case "batch":
		return r.IsBatch || r.IsSeasonPack
	case "seeders":
		if ctx.Seeders != nil {
			return *ctx.Seeders
		}
		return 0
	}
	return ""
}

func asArray(value any) []any {
	switch v := value.(type) {
	case []any:
		return v
	case []string:
		out := make([]any, 0, len(v))
		for _, item := range v {
			out = append(out, item)
		}
		return out
	case []int:
		out := make([]any, 0, len(v))
		for _, item := range v {
			out = append(out, item)
		}
		return out
	default:
		return []any{value}
	}
}

func actualArray(value any) ([]string, bool) {
	list, ok := value.([]string)
	return list, ok
}

func numberValue(value any) float64 {
	switch v := value.(type) {
	case nil:
		return 0
	case bool:
		if v {
			return 1
		}
		return 0
	case int:
		return float64(v)
	case int64:
		return float64(v)
	case float64:
		return v
	case float32:
		return float64(v)
	case json.Number:
		parsed, _ := v.Float64()
		return parsed
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return 0
		}
		parsed, err := strconv.ParseFloat(trimmed, 64)
		if err != nil {
			return math.NaN()
		}
		return parsed
	default:
		return math.NaN()
	}
}

// EvaluateCondition mirrors evaluateCondition in announce/filter.ts.
func EvaluateCondition(cond filters.Node, ctx FilterContext) ConditionResult {
	actual := fieldValue(ctx, cond.Field)
	expected := cond.Value
	list, isList := actualArray(actual)
	expectedList := asArray(expected)
	passed := false
	switch cond.Operator {
	case "is":
		if isList {
			for _, entry := range expectedList {
				wanted := jsString(entry)
				for _, item := range list {
					if item == wanted {
						passed = true
					}
				}
			}
		} else {
			passed = strValue(actual) == strValue(expected)
		}
	case "isNot":
		if isList {
			matched := false
			for _, entry := range expectedList {
				wanted := jsString(entry)
				for _, item := range list {
					if item == wanted {
						matched = true
					}
				}
			}
			passed = !matched
		} else {
			passed = strValue(actual) != strValue(expected)
		}
	case "contains":
		if isList {
			for _, item := range list {
				if strings.Contains(strings.ToLower(item), strValue(expected)) {
					passed = true
				}
			}
		} else {
			passed = strings.Contains(strValue(actual), strValue(expected))
		}
	case "notContains":
		if isList {
			found := false
			for _, item := range list {
				if strings.Contains(strings.ToLower(item), strValue(expected)) {
					found = true
				}
			}
			passed = !found
		} else {
			passed = !strings.Contains(strValue(actual), strValue(expected))
		}
	case "matches":
		pattern := jsString(expected)
		if re, err := regexp.Compile("(?i)" + pattern); err == nil {
			text := jsString(actual)
			if isList {
				text = strings.Join(list, " ")
			}
			passed = re.MatchString(text)
		}
	case "greaterThan":
		passed = numberValue(actual) > numberValue(expected)
	case "lessThan":
		passed = numberValue(actual) < numberValue(expected)
	case "in":
		lowerActual := strValue(actual)
		for _, entry := range expectedList {
			if jsString(entry) == lowerActual {
				passed = true
			}
		}
	case "notIn":
		lowerActual := strValue(actual)
		found := false
		for _, entry := range expectedList {
			if jsString(entry) == lowerActual {
				found = true
			}
		}
		passed = !found
	}
	actualText := ""
	if isList {
		actualText = strings.Join(list, ", ")
	} else {
		actualText = jsString(actual)
	}
	expectedText := ""
	if _, ok := expected.([]any); ok {
		parts := make([]string, 0, len(expectedList))
		for _, entry := range expectedList {
			parts = append(parts, jsString(entry))
		}
		expectedText = strings.Join(parts, ", ")
	} else if _, ok := expected.([]string); ok {
		expectedText = strings.Join(expected.([]string), ", ")
	} else if _, ok := expected.([]int); ok {
		parts := make([]string, 0, len(expectedList))
		for _, entry := range expectedList {
			parts = append(parts, jsString(entry))
		}
		expectedText = strings.Join(parts, ", ")
	} else {
		expectedText = jsString(expected)
	}
	return ConditionResult{Node: cond, Passed: passed, Actual: actualText, Expected: expectedText}
}

// EvaluateFilter mirrors evaluateFilter in announce/filter.ts.
func EvaluateFilter(node filters.Node, ctx FilterContext) FilterResult {
	conditions := []ConditionResult{}
	var walk func(node filters.Node) bool
	walk = func(n filters.Node) bool {
		if n.Type == "condition" {
			result := EvaluateCondition(n, ctx)
			conditions = append(conditions, result)
			return result.Passed
		}
		results := make([]bool, 0, len(n.Children))
		for _, child := range n.Children {
			results = append(results, walk(child))
		}
		value := false
		if n.Logic == "and" {
			value = true
			for _, result := range results {
				if !result {
					value = false
					break
				}
			}
		} else {
			for _, result := range results {
				if result {
					value = true
					break
				}
			}
		}
		if n.Negate {
			return !value
		}
		return value
	}
	matched := walk(node)
	passed := 0
	failed := []ConditionResult{}
	for _, condition := range conditions {
		if condition.Passed {
			passed++
		} else {
			failed = append(failed, condition)
		}
	}
	score := 0
	if len(conditions) > 0 {
		score = int(math.Round(float64(passed) / float64(len(conditions)) * 100))
	}
	reason := ""
	if matched {
		reason = "Matched " + strconv.Itoa(passed) + "/" + strconv.Itoa(len(conditions)) + " conditions"
	} else if len(failed) > 0 {
		parts := []string{}
		limit := len(failed)
		if limit > 3 {
			limit = 3
		}
		for _, fail := range failed[:limit] {
			parts = append(parts, fail.Node.Field+" "+fail.Node.Operator+" "+fail.Expected+" (was "+fail.Actual+")")
		}
		reason = "Rejected: " + strings.Join(parts, "; ")
	} else {
		reason = "No conditions"
	}
	return FilterResult{Matched: matched, Score: score, Conditions: conditions, Reason: reason}
}
