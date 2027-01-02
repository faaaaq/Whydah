package release

import "testing"

func TestParseAnimeRelease(t *testing.T) {
	r := ParseReleaseName("[SubsPlease] Sousou no Frieren - 12 (1080p) [ABCD1234].mkv", ParseContext{Anime: true})
	if r.CleanTitle != "Sousou no Frieren" || sv(r.ReleaseGroup) != "SubsPlease" ||
		len(r.AbsoluteEpisodes) != 1 || r.AbsoluteEpisodes[0] != 12 || r.MediaType != "anime" || r.Resolution != 1080 {
		t.Fatalf("fansub = %+v", r)
	}
	dual := ParseReleaseName("[EMBER] One Piece - 1071 [1080p] [Dual-Audio]", ParseContext{Anime: true})
	if !dual.IsDualAudio {
		t.Fatalf("dual audio not detected: %+v", dual)
	}
	langs := map[string]bool{}
	for _, entry := range dual.AudioLanguages {
		langs[entry.Language] = true
	}
	if !langs["en"] || !langs["ja"] {
		t.Fatalf("dual langs = %+v", dual.AudioLanguages)
	}
	horrible := ParseReleaseName("[HorribleSubs] Attack on Titan - 01 [1080p].mkv", ParseContext{Anime: true})
	if horrible.AudioLanguages[0].Language != "ja" {
		t.Fatalf("horriblesubs audio = %+v", horrible.AudioLanguages)
	}
	hasEn := false
	for _, entry := range horrible.AudioLanguages {
		if entry.Language == "en" {
			hasEn = true
		}
	}
	if hasEn {
		t.Fatalf("horriblesubs inferred en: %+v", horrible.AudioLanguages)
	}
	if len(horrible.SubtitleLanguages) == 0 || horrible.SubtitleLanguages[0] != "en" {
		t.Fatalf("horriblesubs subs = %+v", horrible.SubtitleLanguages)
	}
	german := ParseReleaseName("Show - 01 [German Dub] [1080p]", ParseContext{Anime: true})
	germanLangs := map[string]bool{}
	for _, entry := range german.AudioLanguages {
		germanLangs[entry.Language] = true
	}
	if germanLangs["en"] || !germanLangs["de"] {
		t.Fatalf("german dub = %+v", german.AudioLanguages)
	}
	dualSub := ParseReleaseName("[Group] Show - 01 [1080p] [Dual Sub]", ParseContext{Anime: true})
	if dualSub.IsDualAudio {
		t.Fatalf("dual sub treated as audio: %+v", dualSub)
	}
	uncensored := ParseReleaseName("[Group] Title - 05 [Uncensored] [720p]", ParseContext{Anime: true})
	if !uncensored.IsUncensored {
		t.Fatalf("uncensored = %+v", uncensored)
	}
	dub := ParseReleaseName("Jujutsu Kaisen S02E01 1080p BluRay x264 Dual Audio [Eng Dub]", ParseContext{})
	if !dub.IsDualAudio || !containsAudio(dub, "en") {
		t.Fatalf("eng dub = %+v", dub.AudioLanguages)
	}
}

func containsAudio(r ParsedRelease, want string) bool {
	for _, entry := range r.AudioLanguages {
		if entry.Language == want {
			return true
		}
	}
	return false
}

func TestKnownTitlesAndQualityLabel(t *testing.T) {
	actual := ParseReleaseName("[Panel] QI S24E01 1080p WEB-DL", ParseContext{KnownTitles: []string{"QI"}})
	if actual.CleanTitle != "QI" {
		t.Fatalf("known title = %q", actual.CleanTitle)
	}
	label := QualityLabel(2160, "webdl", "hdr10", false, "x265")
	if label != "2160p WEBDL HDR10 X265" {
		t.Fatalf("quality label = %q", label)
	}
	if QualityLabel(0, "unknown", "sdr", false, "unknown") != "Unknown" {
		t.Fatal("unknown label")
	}
}
