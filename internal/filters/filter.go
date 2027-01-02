// Package filters holds the shared condition/group node shape used by
// automation rules and announcement filters.
package filters

import (
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// Node is a condition or group node. Unknown/omitted fields stay zero so a
// single struct can round-trip both variants.
type Node struct {
	Type     string `json:"type"`
	Field    string `json:"field,omitempty"`
	Operator string `json:"operator,omitempty"`
	Value    any    `json:"value,omitempty"`
	Label    string `json:"label,omitempty"`
	Logic    string `json:"logic,omitempty"`
	Children []Node `json:"children,omitempty"`
	Negate   bool   `json:"negate,omitempty"`
}

// ConditionMatches mirrors conditionMatches in automation/engine.ts.
func ConditionMatches(cond Node, context map[string]any) bool {
	actual := context[cond.Field]
	expected := cond.Value
	actualStr := ""
	if list, ok := actual.([]any); ok {
		parts := make([]string, 0, len(list))
		for _, item := range list {
			parts = append(parts, stringify(item))
		}
		actualStr = strings.Join(parts, ",")
	} else {
		actualStr = strings.ToLower(stringify(actual))
	}
	expectedList := expectedAsStrings(expected)
	lowerExpected := make([]string, len(expectedList))
	for i, item := range expectedList {
		lowerExpected[i] = strings.ToLower(item)
	}
	switch cond.Operator {
	case "is":
		if list, ok := actual.([]any); ok {
			for _, entry := range expectedList {
				for _, item := range list {
					if stringify(item) == entry {
						return true
					}
				}
			}
			return false
		}
		if len(lowerExpected) == 0 {
			return actualStr == ""
		}
		return actualStr == lowerExpected[0]
	case "isNot":
		if len(lowerExpected) == 0 {
			return actualStr != ""
		}
		return actualStr != lowerExpected[0]
	case "contains":
		if len(lowerExpected) == 0 {
			return strings.Contains(actualStr, "")
		}
		return strings.Contains(actualStr, lowerExpected[0])
	case "notContains":
		if len(lowerExpected) == 0 {
			return !strings.Contains(actualStr, "")
		}
		return !strings.Contains(actualStr, lowerExpected[0])
	case "matches":
		pattern := stringify(expected)
		re, err := regexp.Compile("(?i)" + pattern)
		if err != nil {
			return false
		}
		return re.MatchString(actualStr)
	case "greaterThan":
		return numberOf(actual) > numberofValue(expected)
	case "lessThan":
		return numberOf(actual) < numberofValue(expected)
	case "in":
		for _, entry := range lowerExpected {
			if entry == actualStr {
				return true
			}
		}
		return false
	case "notIn":
		for _, entry := range lowerExpected {
			if entry == actualStr {
				return false
			}
		}
		return true
	}
	return false
}

func stringify(value any) string {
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
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case json.Number:
		return v.String()
	default:
		encoded, err := json.Marshal(v)
		if err == nil {
			return string(encoded)
		}
		return ""
	}
}

func expectedAsStrings(value any) []string {
	switch v := value.(type) {
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			out = append(out, stringify(item))
		}
		return out
	case []string:
		return append([]string{}, v...)
	default:
		return []string{stringify(value)}
	}
}

func numberOf(value any) float64 {
	switch v := value.(type) {
	case float64:
		return v
	case float32:
		return float64(v)
	case int:
		return float64(v)
	case int64:
		return float64(v)
	case json.Number:
		parsed, _ := v.Float64()
		return parsed
	case bool:
		if v {
			return 1
		}
		return 0
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil {
			return math.NaN()
		}
		return parsed
	default:
		return math.NaN()
	}
}

func numberofValue(value any) float64 { return numberOf(value) }

// ConditionsMatch mirrors conditionsMatch in automation/engine.ts.
func ConditionsMatch(node Node, context map[string]any) bool {
	if node.Type == "condition" {
		return ConditionMatches(node, context)
	}
	results := make([]bool, 0, len(node.Children))
	all := true
	any := false
	for _, child := range node.Children {
		result := ConditionsMatch(child, context)
		results = append(results, result)
		if !result {
			all = false
		}
		if result {
			any = true
		}
	}
	value := any
	if node.Logic == "and" {
		value = all
	}
	if node.Negate {
		return !value
	}
	return value
}
