// Package seeding ports packages/core/src/seeding.
package seeding

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/faaaaq/whydah/internal/catalog"
)

// SeedCondition is one seeding threshold.
type SeedCondition struct {
	Metric string  `json:"metric"`
	Value  float64 `json:"value"`
}

// PolicyMatch limits a seeding policy's scope.
type PolicyMatch struct {
	Categories []string `json:"categories,omitempty"`
	Trackers   []string `json:"trackers,omitempty"`
	InfoHashes []string `json:"infoHashes,omitempty"`
}

// Conditions is an all/any group of seeding conditions.
type Conditions struct {
	Logic string          `json:"logic"`
	Items []SeedCondition `json:"items"`
}

// Policy mirrors SeedingPolicyDef.
type Policy struct {
	ID         string       `json:"id"`
	Name       string       `json:"name"`
	Enabled    bool         `json:"enabled"`
	AppliesTo  string       `json:"appliesTo"`
	Match      *PolicyMatch `json:"match,omitempty"`
	Conditions *Conditions  `json:"conditions"`
	Action     string       `json:"action"`
	Priority   int          `json:"priority"`
}

// State is the torrent seed state.
type State struct {
	InfoHash         string   `json:"infoHash"`
	Ratio            float64  `json:"ratio"`
	SeedingTimeHours float64  `json:"seedingTimeHours"`
	UploadedBytes    float64  `json:"uploadedBytes"`
	IsPrivate        bool     `json:"isPrivate"`
	Category         *string  `json:"category,omitempty"`
	TrackerHosts     []string `json:"trackerHosts,omitempty"`
}

// ConditionResult is one evaluated condition.
type ConditionResult struct {
	Condition SeedCondition `json:"condition"`
	Met       bool          `json:"met"`
	Current   float64       `json:"current"`
}

// Evaluation mirrors PolicyEvaluation.
type Evaluation struct {
	Policy     *Policy           `json:"policy"`
	Satisfied  bool              `json:"satisfied"`
	Reason     string            `json:"reason"`
	Conditions []ConditionResult `json:"conditions"`
}

// FromCatalog converts a stored catalog policy.
func FromCatalog(stored catalog.SeedingPolicy) Policy {
	policy := Policy{
		ID: stored.ID, Name: stored.Name, Enabled: stored.Enabled, AppliesTo: stored.AppliesTo,
		Action: stored.Action, Priority: stored.Priority,
	}
	if len(stored.Match) > 0 {
		var match PolicyMatch
		if err := json.Unmarshal(stored.Match, &match); err == nil {
			policy.Match = &match
		}
	}
	if len(stored.Conditions) > 0 {
		var conditions Conditions
		if err := json.Unmarshal(stored.Conditions, &conditions); err == nil {
			policy.Conditions = &conditions
		}
	}
	return policy
}

// Applies mirrors policyApplies.
func Applies(policy Policy, torrent State) (bool, string) {
	if !policy.Enabled {
		return false, "policy disabled"
	}
	match := policy.Match
	if match == nil {
		match = &PolicyMatch{}
	}
	contains := func(list []string, value string) bool {
		for _, item := range list {
			if item == value {
				return true
			}
		}
		return false
	}
	switch policy.AppliesTo {
	case "any":
		return true, "applies to all torrents"
	case "public":
		if torrent.IsPrivate {
			return false, "public policy never applies to private torrents"
		}
		return true, "public tracker"
	case "private":
		if torrent.IsPrivate {
			return true, "private tracker"
		}
		return false, "private policy never applies to public torrents"
	case "category":
		hit := torrent.Category != nil && contains(match.Categories, *torrent.Category)
		if hit {
			return true, "category " + *torrent.Category
		}
		return false, "category does not match"
	case "tracker":
		for _, host := range torrent.TrackerHosts {
			for _, tracker := range match.Trackers {
				if strings.Contains(host, tracker) {
					return true, "tracker matches"
				}
			}
		}
		return false, "tracker does not match"
	case "torrent":
		if contains(match.InfoHashes, torrent.InfoHash) {
			return true, "torrent-specific policy"
		}
		return false, "not the target torrent"
	default:
		return false, "unknown scope"
	}
}

func specificity(policy Policy) int {
	if policy.AppliesTo == "any" {
		return 0
	}
	if policy.AppliesTo == "public" || policy.AppliesTo == "private" {
		return 1
	}
	return 2
}

// SelectPolicy mirrors selectPolicy.
func SelectPolicy(policies []Policy, torrent State) *Policy {
	applicable := []Policy{}
	for _, policy := range policies {
		if applies, _ := Applies(policy, torrent); applies {
			applicable = append(applicable, policy)
		}
	}
	sort.SliceStable(applicable, func(i, j int) bool {
		if applicable[i].Priority != applicable[j].Priority {
			return applicable[i].Priority > applicable[j].Priority
		}
		return specificity(applicable[i]) > specificity(applicable[j])
	})
	if len(applicable) == 0 {
		return nil
	}
	chosen := applicable[0]
	return &chosen
}

func currentValue(condition SeedCondition, torrent State) float64 {
	switch condition.Metric {
	case "ratio":
		return torrent.Ratio
	case "time":
		return torrent.SeedingTimeHours
	case "uploaded":
		return torrent.UploadedBytes
	default:
		return 0
	}
}

func formatMetric(value float64, metric string) string {
	switch metric {
	case "ratio":
		return fmt.Sprintf("%.2f", value)
	case "time":
		return fmt.Sprintf("%.1fh", value)
	case "uploaded":
		return fmt.Sprintf("%.2f GiB", value/math.Pow(1024, 3))
	default:
		return fmt.Sprintf("%g", value)
	}
}

// EvaluatePolicy mirrors evaluatePolicy.
func EvaluatePolicy(policy *Policy, torrent State) Evaluation {
	if policy == nil {
		return Evaluation{Policy: nil, Satisfied: false, Reason: "No seeding policy applies; torrent is left alone", Conditions: []ConditionResult{}}
	}
	if policy.Conditions == nil || len(policy.Conditions.Items) == 0 {
		return Evaluation{Policy: policy, Satisfied: true, Reason: fmt.Sprintf(`Policy "%s" has no conditions; applies immediately`, policy.Name), Conditions: []ConditionResult{}}
	}
	results := make([]ConditionResult, 0, len(policy.Conditions.Items))
	allMet := true
	anyMet := false
	for _, condition := range policy.Conditions.Items {
		value := currentValue(condition, torrent)
		met := value >= condition.Value
		results = append(results, ConditionResult{Condition: condition, Met: met, Current: value})
		if !met {
			allMet = false
		} else {
			anyMet = true
		}
	}
	satisfied := anyMet
	if policy.Conditions.Logic == "all" {
		satisfied = allMet
	}
	describe := func(result ConditionResult) string {
		comparison := "<"
		if result.Met {
			comparison = "≥"
		}
		return fmt.Sprintf("%s %s %s %s", result.Condition.Metric, formatMetric(result.Current, result.Condition.Metric), comparison, formatMetric(result.Condition.Value, result.Condition.Metric))
	}
	reason := ""
	if satisfied {
		parts := []string{}
		for _, result := range results {
			if result.Met {
				parts = append(parts, describe(result))
			}
		}
		joiner := " or "
		if policy.Conditions.Logic == "all" {
			joiner = " and "
		}
		reason = fmt.Sprintf(`Policy "%s" satisfied: %s`, policy.Name, strings.Join(parts, joiner))
	} else {
		parts := make([]string, 0, len(results))
		for _, result := range results {
			parts = append(parts, describe(result))
		}
		reason = fmt.Sprintf(`Policy "%s" not yet satisfied (%s): %s`, policy.Name, strings.ToUpper(policy.Conditions.Logic), strings.Join(parts, ", "))
	}
	return Evaluation{Policy: policy, Satisfied: satisfied, Reason: reason, Conditions: results}
}
