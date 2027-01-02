package evaluation

import (
	"strings"
	"testing"

	"github.com/faaaaq/whydah/internal/quality"
	"github.com/faaaaq/whydah/internal/release"
)

func builtinFormats() []quality.CustomFormat {
	out := make([]quality.CustomFormat, 0, len(quality.BuiltinCustomFormats))
	for i, format := range quality.BuiltinCustomFormats {
		format.ID = "cf" + string(rune('0'+i))
		out = append(out, format)
	}
	return out
}

func testProfile() quality.QualityProfile {
	cutoff := 11
	return quality.QualityProfile{
		ID: "p1", Name: "Anime 1080p", Items: []int{11, 10, 9}, CutoffQualityID: &cutoff,
		UpgradeAllowed: true, CustomFormatScores: map[string]int{},
	}
}

func TestMatchTitlePrefersPrefixOverEmbedded(t *testing.T) {
	prefixed := MatchTitle("Dexter Resurrection Rule Number One", TitleTarget{Titles: []string{"Dexter: Resurrection"}, Year: intPtr(2025)}, nil)
	if prefixed.Score != 85 || !strings.Contains(prefixed.Reason, "starts with known title") {
		t.Fatalf("prefixed = %+v", prefixed)
	}
	embedded := MatchTitle("Pat Irwin-Dexter Resurrection Volume 2", TitleTarget{Titles: []string{"Dexter: Resurrection"}, Year: intPtr(2025)}, nil)
	if embedded.Score != 70 || !strings.Contains(embedded.Reason, "contains known title") {
		t.Fatalf("embedded = %+v", embedded)
	}
}

func TestEvaluateReleaseAudioPolicy(t *testing.T) {
	profile := testProfile()
	formats := builtinFormats()
	japaneseOnly := release.ParseReleaseName("[SubsPlease] Frieren - 12 (1080p).mkv", release.ParseContext{Anime: true})
	japaneseOnly.SizeBytes = 1_400_000_000
	policy := NamedAudioPolicy(AudioEnglishDubOrDual)
	res := EvaluateRelease(EvaluationInput{
		Candidate: ReleaseCandidate{Release: japaneseOnly},
		MediaType: "anime", Title: TitleTarget{Titles: []string{"Sousou no Frieren", "Frieren: Beyond Journey's End"}},
		Episodes: &EpisodeTarget{Season: 1, Episodes: []int{12}, AbsoluteNumbers: map[int]EpisodePoint{12: {Season: 1, Episode: 12}}},
		Profile:  profile, CustomFormats: formats,
		ReleaseProfile: &ReleaseProfileInput{AudioPolicy: &policy},
	})
	if res.Accepted {
		t.Fatalf("japanese only accepted: %+v", res)
	}
	found := false
	for _, reason := range res.Reasons {
		if reason.Rule == "Audio policy" && strings.Contains(reason.Detail, "Japanese-only") {
			found = true
		}
	}
	if !found {
		t.Fatalf("audio policy reason missing: %+v", res.Reasons)
	}

	dual := release.ParseReleaseName("[EMBER] Frieren - 12 [1080p] [Dual-Audio].mkv", release.ParseContext{Anime: true})
	dual.SizeBytes = 1_400_000_000
	res = EvaluateRelease(EvaluationInput{
		Candidate: ReleaseCandidate{Release: dual},
		MediaType: "anime", Title: TitleTarget{Titles: []string{"Sousou no Frieren"}},
		Episodes: &EpisodeTarget{Season: 1, Episodes: []int{12}},
		Profile:  profile, CustomFormats: formats,
		ReleaseProfile: &ReleaseProfileInput{AudioPolicy: &policy},
	})
	if !res.Accepted || res.FormatScore <= 0 || !strings.Contains(res.Summary, "Accepted") {
		t.Fatalf("dual result = %+v", res)
	}
}

func TestMatchEpisodesPacks(t *testing.T) {
	seasonPack := release.ParseReleaseName("Show S02 1080p WEB-DL-GRP", release.ParseContext{})
	partial := MatchEpisodes(seasonPack, EpisodeTarget{Season: 2, Episodes: []int{10, 11, 12}, SeasonPackAllowed: false})
	if partial.Matched || !strings.Contains(partial.Reason, "only part of the season") {
		t.Fatalf("partial = %+v", partial)
	}
	whole := MatchEpisodes(seasonPack, EpisodeTarget{Season: 2, Episodes: []int{10, 11, 12}, SeasonPackAllowed: true})
	if !whole.Matched {
		t.Fatalf("whole = %+v", whole)
	}
	batch := release.ParseReleaseName("[Erai-raws] Meng Qi Shi Shen - Huanxi Zhui Hun - 01 ~ 12 [1080p][BATCH]", release.ParseContext{})
	if !batch.IsBatch {
		t.Fatalf("batch not detected: %+v", batch)
	}
	if MatchEpisodes(batch, EpisodeTarget{Season: 24, Episodes: []int{1}, SeasonPackAllowed: true, CompleteSeriesAllowed: false}).Matched {
		t.Fatal("batch should be rejected")
	}
}

func TestMatchEpisodesWholeSeriesAndSeason(t *testing.T) {
	wholeTarget := EpisodeTarget{Season: 1, Episodes: []int{}, SeasonPackAllowed: false, CompleteSeriesAllowed: true}
	complete := release.ParseReleaseName("Show Complete Series S01-S05 1080p WEB-DL-GRP", release.ParseContext{})
	if !complete.IsCompleteSeries {
		t.Fatalf("complete not detected: %+v", complete)
	}
	if !MatchEpisodes(complete, wholeTarget).Matched {
		t.Fatal("complete series rejected")
	}
	single := release.ParseReleaseName("Show S03E04 1080p WEB-DL-GRP", release.ParseContext{})
	if MatchEpisodes(single, wholeTarget).Matched {
		t.Fatal("single episode accepted for whole series")
	}
	seasonTarget := EpisodeTarget{Season: 2, Episodes: []int{1, 2, 3}, SeasonPackAllowed: true, CompleteSeriesAllowed: false}
	if !MatchEpisodes(release.ParseReleaseName("Show S02 1080p WEB-DL-GRP", release.ParseContext{}), seasonTarget).Matched {
		t.Fatal("season pack rejected")
	}
	if !MatchEpisodes(release.ParseReleaseName("Show S02E02 1080p WEB-DL-GRP", release.ParseContext{}), seasonTarget).Matched {
		t.Fatal("season episode rejected")
	}
	if MatchEpisodes(release.ParseReleaseName("Show S03E01 1080p WEB-DL-GRP", release.ParseContext{}), seasonTarget).Matched {
		t.Fatal("other season accepted")
	}
}

func TestEvaluateReleaseRejectsWrongMediaAndNonUpgrade(t *testing.T) {
	profile := testProfile()
	formats := builtinFormats()
	tv := release.ParseReleaseName("The Batman S01E13 The Clayface of Tragedy 1080p WEB-DL-GRP", release.ParseContext{})
	tv.SizeBytes = 2_000_000_000
	res := EvaluateRelease(EvaluationInput{
		Candidate: ReleaseCandidate{Release: tv}, MediaType: "movie",
		Title:   TitleTarget{Titles: []string{"Clayface"}, Year: intPtr(2026)},
		Profile: profile, CustomFormats: formats,
	})
	if res.Accepted {
		t.Fatal("tv release accepted as movie")
	}
	failedMedia := false
	for _, reason := range res.Reasons {
		if reason.Rule == "Media type" && reason.Status == ReasonFail {
			failedMedia = true
		}
	}
	if !failedMedia {
		t.Fatalf("media reason missing: %+v", res.Reasons)
	}

	movie := release.ParseReleaseName("Movie.2020.1080p.WEB-DL.x264-GRP", release.ParseContext{})
	movie.SizeBytes = 2_000_000_000
	res = EvaluateRelease(EvaluationInput{
		Candidate: ReleaseCandidate{Release: movie}, MediaType: "movie",
		Title:   TitleTarget{Titles: []string{"Movie"}, Year: intPtr(2020)},
		Profile: profile, CustomFormats: formats,
		Existing: &ExistingFile{QualityRank: 11, FormatScore: 0},
	})
	if res.Accepted {
		t.Fatal("non-upgrade accepted")
	}
	failedUpgrade := false
	for _, reason := range res.Reasons {
		if reason.Rule == "Upgrade" && reason.Status == ReasonFail {
			failedUpgrade = true
		}
	}
	if !failedUpgrade {
		t.Fatalf("upgrade reason missing: %+v", res.Reasons)
	}
}

func TestMatchEpisodesSeasonOffsets(t *testing.T) {
	season := 2
	rel := release.ParseReleaseName("[Erai-raws] Sousou no Frieren 2nd Season - 08 [1080p]", release.ParseContext{})
	if rel.Season == nil || *rel.Season != season {
		t.Fatalf("release = %+v", rel)
	}
	target := EpisodeTarget{
		Season: 1, Episodes: []int{20},
		AbsoluteNumbers: map[int]EpisodePoint{20: {Season: 1, Episode: 20}},
		SeasonOffsets:   map[int]int{1: 0, 2: 12},
	}
	match := MatchEpisodes(rel, target)
	if !match.Matched || len(match.Episodes) != 1 || match.Episodes[0] != 20 || !strings.Contains(match.Reason, "abs 20") {
		t.Fatalf("match = %+v", match)
	}
}

func TestAudioPolicyFromParserCases(t *testing.T) {
	for _, title := range []string{
		"Show - 01 [Dual Audio] [Jap/Spa]",
		"Show - 01 [Dual Audio] [Jap/Fin]",
		"Show - 01 [Dual Audio] Japanese/Spanish",
		"Show - 01 [Dual Audio] [JAP PT-BR]",
		"Show - 01 [Dual Audio] German",
	} {
		rel := release.ParseReleaseName(title, release.ParseContext{Anime: true})
		result := EvaluateAudioPolicy(NamedAudioPolicy(AudioEnglishDubOrDual), rel.AudioLanguages, AudioPolicyOptions{TitleText: title})
		if result.Satisfied {
			t.Fatalf("%q satisfied: %+v", title, result)
		}
	}
	other := release.ParseReleaseName("Show - 01 [German Dub] [1080p]", release.ParseContext{Anime: true})
	result := EvaluateAudioPolicy(NamedAudioPolicy(AudioEnglishDub), other.AudioLanguages, AudioPolicyOptions{TitleText: other.Title})
	if result.Satisfied {
		t.Fatalf("german dub satisfied english-dub: %+v", result)
	}
	unknown := EvaluateAudioPolicy(NamedAudioPolicy(AudioEnglishDub), []release.AudioLanguageEvidence{{Language: "unknown", Source: "title", Confidence: "unknown"}}, AudioPolicyOptions{})
	if unknown.Satisfied || unknown.Confidence != "unknown" {
		t.Fatalf("unknown = %+v", unknown)
	}
	unverified := EvaluateAudioPolicy(NamedAudioPolicy(AudioEnglishDub), []release.AudioLanguageEvidence{{Language: "unknown", Source: "title", Confidence: "unknown"}}, AudioPolicyOptions{AllowUnverified: true})
	if !unverified.Satisfied || unverified.Confidence != "unknown" {
		t.Fatalf("unverified = %+v", unverified)
	}
	custom := EvaluateAudioPolicy(CustomAudioPolicyValue(CustomAudioPolicy{RequiredLanguages: []string{"en", "ja"}, AllowAdditional: false}), []release.AudioLanguageEvidence{{Language: "en", Confidence: "likely"}, {Language: "ja", Confidence: "likely"}, {Language: "fr", Confidence: "likely"}}, AudioPolicyOptions{})
	if custom.Satisfied || !strings.Contains(custom.Reason, "unrequested audio (fr)") {
		t.Fatalf("custom = %+v", custom)
	}
}

func intPtr(v int) *int { return &v }
