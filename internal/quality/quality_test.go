package quality

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/faaaaq/whydah/internal/release"
)

func TestResolveQuality(t *testing.T) {
	rel := release.ParseReleaseName("Severance.S02E03.1080p.WEB-DL.DDP5.1.H.264-NTb", release.ParseContext{})
	q := ResolveQuality(rel, nil)
	if q.ID != 10 || q.Name != "WEB-DL-1080p" {
		t.Fatalf("quality = %+v", q)
	}
	remux := release.ParseReleaseName("Blade.Runner.2049.2017.2160p.UHD.BluRay.REMUX.DV.HDR.HEVC.TrueHD.7.1.Atmos-FraMeSToR", release.ParseContext{})
	q = ResolveQuality(remux, nil)
	if q.ID != 17 {
		t.Fatalf("remux quality = %+v", q)
	}
}

func TestResolveProfileInheritance(t *testing.T) {
	parent := QualityProfile{
		ID: "parent", Name: "Parent", Items: []int{10}, CutoffQualityID: intPtr(10), UpgradeAllowed: true,
		CustomFormatScores: map[string]int{"a": 10, "b": 20},
	}
	child := QualityProfile{
		ID: "child", Name: "Child", ParentID: strPtr("parent"), Items: []int{}, CutoffQualityID: intPtr(11), UpgradeAllowed: false,
		CustomFormatScores: map[string]int{"b": 30},
	}
	merged := ResolveProfile(child, map[string]QualityProfile{"parent": parent, "child": child})
	if len(merged.Items) != 1 || merged.Items[0] != 10 || merged.CutoffQualityID == nil || *merged.CutoffQualityID != 11 {
		t.Fatalf("merged = %+v", merged)
	}
	if merged.UpgradeAllowed || merged.CustomFormatScores["a"] != 10 || merged.CustomFormatScores["b"] != 30 {
		t.Fatalf("merged overrides = %+v", merged)
	}
	if parent.CustomFormatScores["b"] != 20 {
		t.Fatal("parent mutated")
	}
}

func TestIsUpgrade(t *testing.T) {
	cutoff := 11
	profile := QualityProfile{ID: "p", Name: "P", Items: []int{9, 10, 11}, CutoffQualityID: &cutoff, UpgradeAllowed: true}
	if IsUpgrade(profile, 10, 11, 100, 0, DefaultQualities) {
		t.Fatal("lower rank accepted")
	}
	if !IsUpgrade(profile, 12, 10, 0, 0, DefaultQualities) {
		t.Fatal("higher rank rejected")
	}
	if IsUpgrade(profile, 10, 10, 5, 10, DefaultQualities) {
		t.Fatal("lower score accepted")
	}
	if !IsUpgrade(profile, 10, 10, 15, 10, DefaultQualities) {
		t.Fatal("higher score rejected")
	}
	disabled := profile
	disabled.UpgradeAllowed = false
	if IsUpgrade(disabled, 15, 5, 100, 0, DefaultQualities) {
		t.Fatal("disabled profile upgraded")
	}
}

func TestEvaluateBuiltinFormats(t *testing.T) {
	dual := release.ParseReleaseName("[EMBER] Frieren - 12 [1080p] [Dual-Audio].mkv", release.ParseContext{Anime: true})
	formats := make([]CustomFormat, 0, len(BuiltinCustomFormats))
	for i, format := range BuiltinCustomFormats {
		format.ID = "cf" + string(rune('0'+i))
		formats = append(formats, format)
	}
	evals := EvaluateAllFormats(formats, dual, map[string]int{"cf0": 60}, nil)
	byName := map[string]FormatEvaluation{}
	for _, evaluation := range evals {
		byName[evaluation.Name] = evaluation
	}
	if !byName["Dual Audio"].Matched || byName["Dual Audio"].Score != 60 {
		t.Fatalf("dual = %+v", byName["Dual Audio"])
	}
	if byName["English Dub"].Matched || byName["English Dub"].Exclude == nil || !byName["English Dub"].Exclude.OK {
		t.Fatalf("english dub = %+v", byName["English Dub"])
	}
	if !byName["Japanese Audio"].Matched || byName["HEVC / x265"].Matched {
		t.Fatalf("formats = %+v", byName)
	}
}

func TestEvaluateSpecKinds(t *testing.T) {
	rel := release.ParseReleaseName("Severance.S02E03.1080p.WEB-DL.DDP5.1.H.264-NTb", release.ParseContext{})
	rel.SizeBytes = 2 * 1024 * 1024 * 1024
	rel.IndexerFlags = []string{"freeleech"}
	rel.Edition = strPtr("Directors Cut")
	if !EvaluateSpec(FormatSpec{Kind: "releaseTitle", Pattern: `severance`}, rel, nil).OK {
		t.Fatal("title spec failed")
	}
	if EvaluateSpec(FormatSpec{Kind: "releaseTitle", Pattern: `severance`, Negate: true}, rel, nil).OK {
		t.Fatal("negated title spec matched")
	}
	if !EvaluateSpec(FormatSpec{Kind: "releaseGroup", Groups: []string{"ntb"}}, rel, nil).OK {
		t.Fatal("group spec failed")
	}
	if !EvaluateSpec(FormatSpec{Kind: "resolution", Values: []any{float64(1080)}}, rel, nil).OK {
		t.Fatal("resolution spec failed")
	}
	if !EvaluateSpec(FormatSpec{Kind: "source", Values: []any{"webdl"}}, rel, nil).OK {
		t.Fatal("source spec failed")
	}
	if !EvaluateSpec(FormatSpec{Kind: "edition", Values: []any{"directors cut"}}, rel, nil).OK {
		t.Fatal("edition spec failed")
	}
	if !EvaluateSpec(FormatSpec{Kind: "indexerFlag", Flag: "freeleech"}, rel, nil).OK {
		t.Fatal("flag spec failed")
	}
	if !EvaluateSpec(FormatSpec{Kind: "size", MinBytes: int64Ptr(1024), MaxBytes: int64Ptr(3 * 1024 * 1024 * 1024)}, rel, nil).OK {
		t.Fatal("size spec failed")
	}
	if !EvaluateSpec(FormatSpec{Kind: "quality", QualityIDs: []int{10}}, rel, nil).OK {
		t.Fatal("quality spec failed")
	}
	all := EvaluateSpec(FormatSpec{Kind: "all", Specs: []FormatSpec{
		{Kind: "resolution", Values: []any{1080}},
		{Kind: "dualAudio", Expected: false},
	}}, rel, nil)
	if !all.OK || !strings.HasPrefix(all.Label, "ALL(") {
		t.Fatalf("all = %+v", all)
	}
	none := EvaluateSpec(FormatSpec{Kind: "none", Specs: []FormatSpec{{Kind: "videoCodec", Values: []any{"av1"}}}}, rel, nil)
	if !none.OK {
		t.Fatalf("none = %+v", none)
	}
}

func TestFormatSpecJSONDecodes(t *testing.T) {
	var spec FormatSpec
	if err := json.Unmarshal([]byte(`{"kind":"resolution","values":[1080,720],"negate":false}`), &spec); err != nil {
		t.Fatal(err)
	}
	rel := release.ParseReleaseName("Severance.S02E03.1080p.WEB-DL.DDP5.1.H.264-NTb", release.ParseContext{})
	if !EvaluateSpec(spec, rel, nil).OK {
		t.Fatalf("decoded spec = %+v", spec)
	}
}

func strPtr(v string) *string { return &v }
func int64Ptr(v int64) *int64 { return &v }
