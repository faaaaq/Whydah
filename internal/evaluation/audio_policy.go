package evaluation

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/faaaaq/whydah/internal/release"
)

// AudioPolicyResult mirrors AudioPolicyResult.
type AudioPolicyResult struct {
	Satisfied  bool                            `json:"satisfied"`
	Confidence string                          `json:"confidence"`
	Reason     string                          `json:"reason"`
	Evidence   []release.AudioLanguageEvidence `json:"evidence"`
}

// AudioPolicyOptions are the optional inputs to EvaluateAudioPolicy.
type AudioPolicyOptions struct {
	AllowUnverified bool
	TitleText       string
}

// CustomAudioPolicy is the custom audio policy payload.
type CustomAudioPolicy struct {
	RequiredLanguages []string `json:"requiredLanguages"`
	AllowAdditional   bool     `json:"allowAdditional"`
}

// AudioPolicy mirrors the AudioPolicy union: a named policy or a custom rule.
type AudioPolicy struct {
	Kind   string
	Custom *CustomAudioPolicy
}

// Named audio policies.
const (
	AudioAny              = "any"
	AudioEnglishDub       = "english-dub"
	AudioDualAudio        = "dual-audio"
	AudioEnglishDubOrDual = "english-dub-or-dual"
	AudioJapaneseSubs     = "japanese-subs"
	AudioCustom           = "custom"
)

// NamedAudioPolicy constructs a named AudioPolicy.
func NamedAudioPolicy(name string) AudioPolicy {
	return AudioPolicy{Kind: name}
}

// CustomAudioPolicyValue constructs a custom AudioPolicy.
func CustomAudioPolicyValue(custom CustomAudioPolicy) AudioPolicy {
	return AudioPolicy{Kind: AudioCustom, Custom: &custom}
}

// IsAny reports whether the policy accepts any audio.
func (p AudioPolicy) IsAny() bool {
	return p.Kind == "" || p.Kind == AudioAny
}

// UnmarshalJSON decodes either a named string or {"custom": {...}}.
func (p *AudioPolicy) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		p.Kind = AudioAny
		p.Custom = nil
		return nil
	}
	if trimmed[0] == '"' {
		var name string
		if err := json.Unmarshal(trimmed, &name); err != nil {
			return err
		}
		p.Kind = name
		p.Custom = nil
		return nil
	}
	var wrapper struct {
		Custom *CustomAudioPolicy `json:"custom"`
	}
	if err := json.Unmarshal(trimmed, &wrapper); err != nil {
		return err
	}
	p.Kind = AudioCustom
	p.Custom = wrapper.Custom
	return nil
}

// MarshalJSON encodes the policy back to the Node wire shape.
func (p AudioPolicy) MarshalJSON() ([]byte, error) {
	if p.Kind == AudioCustom || p.Custom != nil {
		custom := p.Custom
		if custom == nil {
			custom = &CustomAudioPolicy{}
		}
		return json.Marshal(map[string]any{"custom": custom})
	}
	name := p.Kind
	if name == "" {
		name = AudioAny
	}
	return json.Marshal(name)
}

// EvaluateAudioPolicy mirrors evaluateAudioPolicy in evaluation/audioPolicy.ts.
func EvaluateAudioPolicy(policy AudioPolicy, evidence []release.AudioLanguageEvidence, opts AudioPolicyOptions) AudioPolicyResult {
	if evidence == nil {
		evidence = []release.AudioLanguageEvidence{}
	}
	relevant := make([]release.AudioLanguageEvidence, 0, len(evidence))
	for _, entry := range evidence {
		if entry.Language != "unknown" {
			relevant = append(relevant, entry)
		}
	}
	confidenceOf := func(langs []string) string {
		found := []release.AudioLanguageEvidence{}
		for _, entry := range evidence {
			if containsString(langs, entry.Language) {
				found = append(found, entry)
			}
		}
		if len(found) == 0 {
			return "unknown"
		}
		for _, entry := range found {
			if entry.Confidence == "verified" {
				return "verified"
			}
		}
		for _, entry := range found {
			if entry.Confidence == "likely" {
				return "likely"
			}
		}
		return "unknown"
	}
	has := func(lang string) bool {
		for _, entry := range relevant {
			if entry.Language == lang {
				return true
			}
		}
		return false
	}
	relevantLangs := make([]string, 0, len(relevant))
	for _, entry := range relevant {
		relevantLangs = append(relevantLangs, entry.Language)
	}
	allMulti := len(relevant) > 0
	for _, entry := range relevant {
		if entry.Language != "multi" {
			allMulti = false
			break
		}
	}
	detailHasDual := false
	for _, entry := range evidence {
		if strings.Contains(strings.ToLower(entry.Detail), "dual") {
			detailHasDual = true
			break
		}
	}
	text := opts.TitleText
	pass := func(reason, confidence string) AudioPolicyResult {
		return AudioPolicyResult{Satisfied: true, Confidence: confidence, Reason: reason, Evidence: evidence}
	}
	fail := func(reason string, confidence ...string) AudioPolicyResult {
		conf := "unknown"
		if len(confidence) > 0 {
			conf = confidence[0]
		}
		return AudioPolicyResult{Satisfied: false, Confidence: conf, Reason: reason, Evidence: evidence}
	}
	kind := policy.Kind
	if kind == "" {
		kind = AudioCustom
	}
	switch kind {
	case AudioAny:
		return pass("Profile accepts any audio", "verified")
	case AudioEnglishDub:
		if has("en") {
			return pass("English audio detected", confidenceOf([]string{"en"}))
		}
		if has("ja") && (strings.Contains(text, "dual") || detailHasDual) {
			return pass("Dual audio implies an English track", "likely")
		}
		if len(relevant) == 0 {
			if opts.AllowUnverified {
				return pass("Audio language unknown; profile allows unverified releases", "unknown")
			}
			return fail("Audio language unknown — cannot confirm an English dub")
		}
		if allMulti {
			return fail("Release is multi-audio but not explicitly English; profile requires an English dub", "likely")
		}
		return fail(fmt.Sprintf("Release audio appears %s-only; profile requires an English dub", strings.Join(relevantLangs, "/")), confidenceOf(relevantLangs))
	case AudioDualAudio:
		dualFlag := strings.Contains(text, "dual") || detailHasDual
		if dualFlag && has("en") && has("ja") {
			return pass("Dual audio (English + Japanese)", "likely")
		}
		if has("en") && has("ja") {
			return pass("Both English and Japanese tracks indicated", confidenceOf([]string{"en", "ja"}))
		}
		if len(relevant) == 0 {
			if opts.AllowUnverified {
				return pass("Audio unknown; profile allows unverified releases", "unknown")
			}
			return fail("Audio language unknown — cannot confirm dual audio")
		}
		if allMulti {
			return fail("Release is multi-audio but not explicitly dual audio", "likely")
		}
		return fail("Release is not confirmed dual audio; profile requires dual audio", "likely")
	case AudioEnglishDubOrDual:
		if has("en") && has("ja") {
			return pass("Dual audio satisfies dub-or-dual", confidenceOf([]string{"en", "ja"}))
		}
		if has("en") {
			return pass("English dub satisfies dub-or-dual", confidenceOf([]string{"en"}))
		}
		if len(relevant) == 0 {
			if opts.AllowUnverified {
				return pass("Audio unknown; profile allows unverified releases", "unknown")
			}
			return fail("Audio language unknown — cannot confirm dub or dual audio")
		}
		if allMulti {
			return fail("Release is multi-audio but not explicitly English; profile requires English dub or dual audio", "likely")
		}
		unique := []string{}
		seen := map[string]bool{}
		for _, lang := range relevantLangs {
			if !seen[lang] {
				seen[lang] = true
				unique = append(unique, lang)
			}
		}
		langs := strings.Join(unique, "/")
		label := langs
		if langs == "ja" {
			label = "Japanese"
		}
		return fail(fmt.Sprintf("Release audio appears %s-only; profile requires English dub or dual audio", label), "likely")
	case AudioJapaneseSubs:
		if has("ja") {
			return pass("Japanese audio detected", confidenceOf([]string{"ja"}))
		}
		if len(relevant) == 0 {
			if opts.AllowUnverified {
				return pass("Audio unknown; profile allows unverified releases", "unknown")
			}
			return fail("Audio language unknown — cannot confirm Japanese audio")
		}
		return fail("Release does not indicate Japanese audio")
	default:
		custom := policy.Custom
		if custom == nil {
			custom = &CustomAudioPolicy{}
		}
		missing := []string{}
		for _, lang := range custom.RequiredLanguages {
			if !has(lang) {
				missing = append(missing, lang)
			}
		}
		if len(missing) == 0 {
			extraLangs := []string{}
			for _, entry := range relevant {
				if !containsString(custom.RequiredLanguages, entry.Language) {
					extraLangs = append(extraLangs, entry.Language)
				}
			}
			if !custom.AllowAdditional && len(extraLangs) > 0 {
				return fail(fmt.Sprintf("Release contains unrequested audio (%s)", strings.Join(extraLangs, ", ")), confidenceOf(relevantLangs))
			}
			return pass(fmt.Sprintf("Contains required audio (%s)", strings.Join(custom.RequiredLanguages, ", ")), confidenceOf(custom.RequiredLanguages))
		}
		if len(relevant) == 0 && opts.AllowUnverified {
			return pass("Audio unknown; profile allows unverified releases", "unknown")
		}
		return fail(fmt.Sprintf("Missing required audio language(s): %s", strings.Join(missing, ", ")))
	}
}

func containsString(list []string, wanted string) bool {
	for _, item := range list {
		if item == wanted {
			return true
		}
	}
	return false
}
