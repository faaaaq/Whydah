package evaluation

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/faaaaq/whydah/internal/quality"
	"github.com/faaaaq/whydah/internal/release"
)

// ReasonStatus values.
const (
	ReasonPass = "pass"
	ReasonFail = "fail"
	ReasonInfo = "info"
	ReasonSkip = "skip"
)

// DecisionReason explains one evaluation rule outcome.
type DecisionReason struct {
	Rule       string `json:"rule"`
	Status     string `json:"status"`
	Detail     string `json:"detail"`
	ScoreDelta *int   `json:"scoreDelta,omitempty"`
}

// ReleaseCandidate is the candidate release plus indexer context.
type ReleaseCandidate struct {
	Release         release.ParsedRelease `json:"release"`
	IndexerID       *string               `json:"indexerId,omitempty"`
	IndexerPriority *int                  `json:"indexerPriority,omitempty"`
	AgeDays         *float64              `json:"ageDays,omitempty"`
	Blocked         bool                  `json:"blocked,omitempty"`
	BlockReason     *string               `json:"blockReason,omitempty"`
}

// ExistingFile describes the currently imported file for upgrade checks.
type ExistingFile struct {
	QualityRank int  `json:"qualityRank"`
	FormatScore int  `json:"formatScore"`
	QualityID   *int `json:"qualityId,omitempty"`
}

// ReleaseProfileInput mirrors the releaseProfile block in EvaluationInput.
type ReleaseProfileInput struct {
	RequiredTerms        []string     `json:"requiredTerms,omitempty"`
	IgnoredTerms         []string     `json:"ignoredTerms,omitempty"`
	PreferredGroups      []string     `json:"preferredGroups,omitempty"`
	BlockedGroups        []string     `json:"blockedGroups,omitempty"`
	AudioPolicy          *AudioPolicy `json:"audioPolicy,omitempty"`
	AllowUnverifiedAudio bool         `json:"allowUnverifiedAudio,omitempty"`
	PreferredSources     []string     `json:"preferredSources,omitempty"`
	PreferredCodecs      []string     `json:"preferredCodecs,omitempty"`
	MaxAgeDays           *float64     `json:"maxAgeDays,omitempty"`
	MinSizeMb            *float64     `json:"minSizeMb,omitempty"`
	MaxSizeMb            *float64     `json:"maxSizeMb,omitempty"`
}

// EvaluationOptions are optional flags.
type EvaluationOptions struct {
	AllowUnverifiedAudio *bool `json:"allowUnverifiedAudio,omitempty"`
	Simulate             bool  `json:"simulate,omitempty"`
}

// EvaluationInput is the input to EvaluateRelease.
type EvaluationInput struct {
	Candidate      ReleaseCandidate            `json:"candidate"`
	MediaType      string                      `json:"mediaType"`
	Title          TitleTarget                 `json:"title"`
	Episodes       *EpisodeTarget              `json:"episodes,omitempty"`
	Profile        quality.QualityProfile      `json:"profile"`
	CustomFormats  []quality.CustomFormat      `json:"customFormats"`
	Qualities      []quality.QualityDefinition `json:"qualities,omitempty"`
	ReleaseProfile *ReleaseProfileInput        `json:"releaseProfile,omitempty"`
	Existing       *ExistingFile               `json:"existing,omitempty"`
	Options        *EvaluationOptions          `json:"options,omitempty"`
}

// EvaluationResult is the output of EvaluateRelease.
type EvaluationResult struct {
	Accepted        bool               `json:"accepted"`
	Score           int                `json:"score"`
	QualityID       int                `json:"qualityId"`
	QualityName     string             `json:"qualityName"`
	QualityRank     int                `json:"qualityRank"`
	FormatScore     int                `json:"formatScore"`
	Reasons         []DecisionReason   `json:"reasons"`
	MatchedEpisodes *[]int             `json:"matchedEpisodes,omitempty"`
	IsUpgrade       bool               `json:"isUpgrade"`
	TitleMatch      TitleMatch         `json:"titleMatch"`
	Audio           *AudioPolicyResult `json:"audio,omitempty"`
	Summary         string             `json:"summary"`
}

// EvaluateRelease mirrors evaluateRelease in evaluation/engine.go.
func EvaluateRelease(input EvaluationInput) EvaluationResult {
	candidate := input.Candidate
	profile := input.Profile
	r := candidate.Release
	reasons := []DecisionReason{}
	accepted := true
	reject := func(rule, detail string) {
		accepted = false
		reasons = append(reasons, DecisionReason{Rule: rule, Status: ReasonFail, Detail: detail})
	}
	info := func(rule, detail string) {
		reasons = append(reasons, DecisionReason{Rule: rule, Status: ReasonInfo, Detail: detail})
	}
	titleMatch := MatchTitle(r.CleanTitle, input.Title, r.Year)
	titleStatus := ReasonFail
	if titleMatch.Matched {
		titleStatus = ReasonPass
	}
	reasons = append(reasons, DecisionReason{Rule: "Title match", Status: titleStatus, Detail: fmt.Sprintf("%s (score %d)", titleMatch.Reason, titleMatch.Score)})
	if !titleMatch.Matched {
		accepted = false
	}
	if input.MediaType == "movie" && r.MediaType != "movie" {
		reject("Media type", fmt.Sprintf("Release is classified as %s, not a movie", r.MediaType))
	} else if input.MediaType != "movie" && r.MediaType == "movie" {
		reject("Media type", "Release is classified as a movie, not an episode")
	}
	var matchedEpisodes *[]int
	if input.MediaType != "movie" && input.Episodes != nil {
		em := MatchEpisodes(r, *input.Episodes)
		status := ReasonFail
		if em.Matched {
			status = ReasonPass
		}
		reasons = append(reasons, DecisionReason{Rule: "Episode match", Status: status, Detail: em.Reason})
		if !em.Matched {
			accepted = false
		}
		episodes := em.Episodes
		matchedEpisodes = &episodes
	}
	if candidate.Blocked {
		detail := "Release is blocklisted"
		if candidate.BlockReason != nil {
			detail = *candidate.BlockReason
		}
		reject("Blocklist", detail)
	}
	rp := input.ReleaseProfile
	if rp != nil {
		if len(rp.BlockedGroups) > 0 && r.ReleaseGroup != nil {
			blocked := ""
			lower := strings.ToLower(*r.ReleaseGroup)
			for _, group := range rp.BlockedGroups {
				if strings.ToLower(group) == lower {
					blocked = group
					break
				}
			}
			if blocked != "" {
				reject("Blocked group", fmt.Sprintf("Release group %q is blocklisted", blocked))
			} else {
				reasons = append(reasons, DecisionReason{Rule: "Blocked group", Status: ReasonPass, Detail: fmt.Sprintf("%q is not blocklisted", *r.ReleaseGroup)})
			}
		}
		for _, term := range rp.RequiredTerms {
			hit := false
			if re, err := regexp.Compile("(?i)" + term); err == nil {
				hit = re.MatchString(r.Title)
			}
			status := ReasonFail
			detail := "not present"
			if hit {
				status = ReasonPass
				detail = "found"
			} else {
				accepted = false
			}
			reasons = append(reasons, DecisionReason{Rule: fmt.Sprintf("Required term /%s/", term), Status: status, Detail: detail})
		}
		for _, term := range rp.IgnoredTerms {
			hit := false
			if re, err := regexp.Compile("(?i)" + term); err == nil {
				hit = re.MatchString(r.Title)
			}
			if hit {
				reject(fmt.Sprintf("Ignored term /%s/", term), fmt.Sprintf("Release title contains ignored term %q", term))
			}
		}
		if rp.MaxAgeDays != nil && candidate.AgeDays != nil && *candidate.AgeDays > *rp.MaxAgeDays {
			reject("Max age", fmt.Sprintf("Release is %.0f days old (limit %s)", math.Round(*candidate.AgeDays), formatNumber(*rp.MaxAgeDays)))
		}
		if rp.MinSizeMb != nil && r.SizeBytes > 0 && float64(r.SizeBytes) < *rp.MinSizeMb*1024*1024 {
			reject("Min size", fmt.Sprintf("Release is smaller than %s MB", formatNumber(*rp.MinSizeMb)))
		}
		if rp.MaxSizeMb != nil && float64(r.SizeBytes) > *rp.MaxSizeMb*1024*1024 {
			reject("Max size", fmt.Sprintf("Release is larger than %s MB", formatNumber(*rp.MaxSizeMb)))
		}
	}
	effectiveQualities := input.Qualities
	if len(effectiveQualities) == 0 {
		effectiveQualities = quality.DefaultQualities
	}
	q := quality.ResolveQuality(r, effectiveQualities)
	reasons = append(reasons, DecisionReason{Rule: "Quality", Status: ReasonInfo, Detail: fmt.Sprintf("Resolved to %s (rank %d)", q.Name, q.Rank)})
	if len(profile.Items) > 0 {
		allowed := false
		for _, item := range profile.Items {
			if item == q.ID {
				allowed = true
				break
			}
		}
		if !allowed {
			reject("Quality allowed", fmt.Sprintf("%s is not in quality profile %q", q.Name, profile.Name))
		} else {
			reasons = append(reasons, DecisionReason{Rule: "Quality allowed", Status: ReasonPass, Detail: fmt.Sprintf("%s is allowed", q.Name)})
		}
	}
	sizeMb := float64(r.SizeBytes) / (1024 * 1024)
	if r.SizeBytes > 0 && profile.MinSizeMb != nil && sizeMb < *profile.MinSizeMb {
		reject("Profile size", fmt.Sprintf("%.0f MB below profile minimum %s MB", sizeMb, formatNumber(*profile.MinSizeMb)))
	}
	if r.SizeBytes > 0 && profile.MaxSizeMb != nil && sizeMb > *profile.MaxSizeMb {
		reject("Profile size", fmt.Sprintf("%.0f MB above profile maximum %s MB", sizeMb, formatNumber(*profile.MaxSizeMb)))
	}
	var audio *AudioPolicyResult
	policy := AudioPolicy{Kind: AudioAny}
	if rp != nil && rp.AudioPolicy != nil {
		policy = *rp.AudioPolicy
	}
	if !policy.IsAny() {
		allowUnverified := false
		if input.Options != nil && input.Options.AllowUnverifiedAudio != nil {
			allowUnverified = *input.Options.AllowUnverifiedAudio
		} else if rp != nil {
			allowUnverified = rp.AllowUnverifiedAudio
		}
		result := EvaluateAudioPolicy(policy, r.AudioLanguages, AudioPolicyOptions{AllowUnverified: allowUnverified, TitleText: r.Title})
		audio = &result
		status := ReasonFail
		if audio.Satisfied {
			status = ReasonPass
		}
		reasons = append(reasons, DecisionReason{Rule: "Audio policy", Status: status, Detail: fmt.Sprintf("%s (confidence: %s)", audio.Reason, audio.Confidence)})
		if !audio.Satisfied {
			accepted = false
		}
		if audio.Confidence == "unknown" {
			info("Audio evidence", "Audio could not be verified from the release name; an on-disk analysis will confirm after download")
		}
	}
	formatEvals := quality.EvaluateAllFormats(input.CustomFormats, r, profile.CustomFormatScores, input.Qualities)
	formatScore := 0
	for _, fe := range formatEvals {
		if fe.Score != 0 || fe.Matched {
			status := ReasonSkip
			detail := "not matched"
			if fe.Matched {
				status = ReasonPass
				detail = fmt.Sprintf("+%d", fe.Score)
			} else if fe.Exclude != nil {
				detail = "not matched (excluded)"
			}
			delta := 0
			if fe.Matched {
				delta = fe.Score
			}
			reasons = append(reasons, DecisionReason{Rule: fmt.Sprintf("Custom format: %s", fe.Name), Status: status, Detail: detail, ScoreDelta: &delta})
		}
		formatScore += fe.Score
	}
	if profile.MinCustomFormatScore != nil && formatScore < *profile.MinCustomFormatScore {
		reject("Minimum custom format score", fmt.Sprintf("Score %d is below profile minimum %d", formatScore, *profile.MinCustomFormatScore))
	}
	upgrade := false
	if input.Existing != nil {
		upgrade = quality.IsUpgrade(profile, q.Rank, input.Existing.QualityRank, formatScore, input.Existing.FormatScore, input.Qualities)
		if !upgrade {
			upgradeReason := "Release is not an improvement over the existing file"
			if !profile.UpgradeAllowed {
				upgradeReason = "Upgrades disabled on this profile"
			} else if profile.CutoffQualityID != nil {
				cutoffRank := math.Inf(1)
				for _, def := range input.Qualities {
					if def.ID == *profile.CutoffQualityID {
						cutoffRank = float64(def.Rank)
						break
					}
				}
				if float64(input.Existing.QualityRank) >= cutoffRank {
					upgradeReason = "Existing file is at or above the cutoff"
				}
			}
			reject("Upgrade", upgradeReason)
		} else {
			reasons = append(reasons, DecisionReason{Rule: "Upgrade", Status: ReasonPass, Detail: fmt.Sprintf("Upgrade from rank %d (format %d) to rank %d (format %d)", input.Existing.QualityRank, input.Existing.FormatScore, q.Rank, formatScore)})
		}
	}
	score := q.Rank*1000 + formatScore
	indexerPriority := 25
	if candidate.IndexerPriority != nil {
		indexerPriority = *candidate.IndexerPriority
	}
	if 30-indexerPriority > 0 {
		score += 30 - indexerPriority
	}
	if r.Freeleech {
		score += 5
		info("Freeleech", "+5")
	}
	if rp != nil && len(rp.PreferredGroups) > 0 && r.ReleaseGroup != nil {
		lower := strings.ToLower(*r.ReleaseGroup)
		pref := -1
		for i, group := range rp.PreferredGroups {
			if strings.ToLower(group) == lower {
				pref = i
				break
			}
		}
		if pref >= 0 {
			delta := 40 - pref*5
			if delta < 5 {
				delta = 5
			}
			score += delta
			reasons = append(reasons, DecisionReason{Rule: "Preferred group", Status: ReasonPass, Detail: fmt.Sprintf("%q +%d", *r.ReleaseGroup, delta), ScoreDelta: &delta})
		}
	}
	if rp != nil && len(rp.PreferredSources) > 0 && containsString(rp.PreferredSources, r.Source) {
		score += 15
		delta := 15
		reasons = append(reasons, DecisionReason{Rule: "Preferred source", Status: ReasonPass, Detail: fmt.Sprintf("%s +15", r.Source), ScoreDelta: &delta})
	}
	if rp != nil && len(rp.PreferredCodecs) > 0 && containsString(rp.PreferredCodecs, r.VideoCodec) {
		score += 10
		delta := 10
		reasons = append(reasons, DecisionReason{Rule: "Preferred codec", Status: ReasonPass, Detail: fmt.Sprintf("%s +10", r.VideoCodec), ScoreDelta: &delta})
	}
	if r.IsProper || r.IsRepack {
		score += 2
		delta := 2
		reasons = append(reasons, DecisionReason{Rule: "Proper/Repack", Status: ReasonPass, Detail: "+2", ScoreDelta: &delta})
	}
	summary := ""
	if accepted {
		summary = buildAcceptSummary(r, q.Name, formatScore, upgrade, audio)
	} else {
		failures := []string{}
		for _, reason := range reasons {
			if reason.Status == ReasonFail {
				failures = append(failures, fmt.Sprintf("%s: %s", reason.Rule, reason.Detail))
			}
		}
		summary = strings.Join(failures, " · ")
	}
	finalScore := 0
	if accepted {
		finalScore = score
	}
	return EvaluationResult{
		Accepted: accepted, Score: finalScore, QualityID: q.ID, QualityName: q.Name, QualityRank: q.Rank,
		FormatScore: formatScore, Reasons: reasons, MatchedEpisodes: matchedEpisodes, IsUpgrade: upgrade,
		TitleMatch: titleMatch, Audio: audio, Summary: summary,
	}
}

func buildAcceptSummary(r release.ParsedRelease, qualityName string, formatScore int, upgrade bool, audio *AudioPolicyResult) string {
	bits := []string{qualityName}
	if r.ReleaseGroup != nil {
		bits = append(bits, *r.ReleaseGroup)
	}
	if r.IsDualAudio {
		bits = append(bits, "dual audio")
	}
	if audio != nil && audio.Confidence != "unknown" {
		bits = append(bits, "audio "+audio.Confidence)
	}
	if formatScore != 0 {
		bits = append(bits, fmt.Sprintf("format +%d", formatScore))
	}
	if upgrade {
		bits = append(bits, "upgrade")
	}
	return "Accepted: " + strings.Join(bits, ", ")
}

func formatNumber(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, 64)
}
