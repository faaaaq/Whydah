package seeding

import (
	"strings"
	"testing"
)

func TestSeedingPolicySelectionAndEvaluation(t *testing.T) {
	ratio := 2.0
	time48 := 48.0
	policies := []Policy{
		{ID: "public", Name: "Public trackers", Enabled: true, AppliesTo: "public", Action: "pause", Priority: 50},
		{ID: "private", Name: "Private ratio", Enabled: true, AppliesTo: "private", Action: "pause", Priority: 20,
			Conditions: &Conditions{Logic: "any", Items: []SeedCondition{{Metric: "ratio", Value: ratio}, {Metric: "time", Value: time48}}}},
		{ID: "private7", Name: "Private 7 days", Enabled: false, AppliesTo: "private", Action: "pause", Priority: 30,
			Conditions: &Conditions{Logic: "all", Items: []SeedCondition{{Metric: "time", Value: 168}}}},
	}
	public := State{InfoHash: "a", Ratio: 0.1, IsPrivate: false}
	policy := SelectPolicy(policies, public)
	if policy == nil || policy.ID != "public" {
		t.Fatalf("public policy = %+v", policy)
	}
	eval := EvaluatePolicy(policy, public)
	if !eval.Satisfied || !strings.Contains(eval.Reason, "no conditions") {
		t.Fatalf("public eval = %+v", eval)
	}
	private := State{InfoHash: "b", Ratio: 1.5, SeedingTimeHours: 49, IsPrivate: true}
	policy = SelectPolicy(policies, private)
	if policy == nil || policy.ID != "private" {
		t.Fatalf("private policy = %+v", policy)
	}
	eval = EvaluatePolicy(policy, private)
	if !eval.Satisfied || len(eval.Conditions) != 2 || !strings.Contains(eval.Reason, "satisfied") {
		t.Fatalf("private eval = %+v", eval)
	}
	private.Ratio = 0.5
	private.SeedingTimeHours = 10
	eval = EvaluatePolicy(policy, private)
	if eval.Satisfied || !strings.Contains(eval.Reason, "not yet satisfied") {
		t.Fatalf("unsatisfied eval = %+v", eval)
	}
	if EvaluatePolicy(nil, private).Satisfied {
		t.Fatal("nil policy satisfied")
	}
	categoryPolicy := Policy{ID: "cat", Name: "Cat", Enabled: true, AppliesTo: "category", Match: &PolicyMatch{Categories: []string{"tv"}}, Action: "pause"}
	category := "tv"
	if applies, _ := Applies(categoryPolicy, State{Category: &category}); !applies {
		t.Fatal("category policy did not apply")
	}
	other := "movies"
	if applies, _ := Applies(categoryPolicy, State{Category: &other}); applies {
		t.Fatal("category policy applied to other category")
	}
}
