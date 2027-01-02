package release

import (
	"reflect"
	"sort"
	"strings"
	"testing"
)

func iv(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

func sv(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func langList(r ParsedRelease) []string {
	out := []string{}
	for _, e := range r.AudioLanguages {
		out = append(out, e.Language)
	}
	return out
}

func hasLang(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

func hasAll(list []string, want ...string) bool {
	for _, w := range want {
		if !hasLang(list, w) {
			return false
		}
	}
	return true
}

func sortedCopy(in []string) []string {
	out := append([]string{}, in...)
	sort.Strings(out)
	return out
}

func TestParseSceneReleases(t *testing.T) {
	r := ParseReleaseName("Severance.S02E03.1080p.WEB-DL.DDP5.1.H.264-NTb", ParseContext{})
	if r.CleanTitle != "Severance" || iv(r.Season) != 2 || !reflect.DeepEqual(r.Episodes, []int{3}) ||
		r.Resolution != 1080 || r.Source != "webdl" || r.VideoCodec != "x264" || r.AudioCodec != "eac3" ||
		sv(r.ReleaseGroup) != "NTb" || r.MediaType != "series" {
		t.Fatalf("scene = %+v", r)
	}
	movie := ParseReleaseName("Blade.Runner.2049.2017.Directors.Cut.2160p.UHD.BluRay.REMUX.DV.HDR.HEVC.TrueHD.7.1.Atmos-FraMeSToR", ParseContext{})
	if movie.CleanTitle != "Blade Runner 2049" || iv(movie.Year) != 2017 || sv(movie.Edition) != "Directors Cut" ||
		movie.Resolution != 2160 || movie.Hdr != "dolby_vision" || !movie.IsRemux || movie.MediaType != "movie" ||
		sv(movie.ReleaseGroup) != "FraMeSToR" {
		t.Fatalf("movie = %+v", movie)
	}
	rng := ParseReleaseName("The.Bear.S03E01-E03.1080p.WEB-DL.DDP5.1.H.264-NTb", ParseContext{})
	if iv(rng.Season) != 3 || !reflect.DeepEqual(rng.Episodes, []int{1, 2, 3}) {
		t.Fatalf("range = %+v", rng)
	}
	nxn := ParseReleaseName("Doctor Who 1x05 720p HDTV x264", ParseContext{})
	if iv(nxn.Season) != 1 || !reflect.DeepEqual(nxn.Episodes, []int{5}) {
		t.Fatalf("nxn = %+v", nxn)
	}
	pack := ParseReleaseName("The.Wire.S01.1080p.BluRay.x265", ParseContext{})
	if iv(pack.Season) != 1 || !pack.IsSeasonPack {
		t.Fatalf("pack = %+v", pack)
	}
	daily := ParseReleaseName("The.Daily.Show.2024.05.12.720p.WEB.h264", ParseContext{})
	if iv(daily.Season) != 2024 || len(daily.Episodes) != 1 {
		t.Fatalf("daily = %+v", daily)
	}
}

func TestParseAnimeReleases(t *testing.T) {
	frieren := ParseReleaseName("[SubsPlease] Sousou no Frieren - 12 (1080p) [ABCD1234].mkv", ParseContext{Anime: true})
	if frieren.CleanTitle != "Sousou no Frieren" || sv(frieren.ReleaseGroup) != "SubsPlease" ||
		!reflect.DeepEqual(frieren.AbsoluteEpisodes, []int{12}) || frieren.MediaType != "anime" || frieren.Resolution != 1080 {
		t.Fatalf("frieren = %+v", frieren)
	}
	ember := ParseReleaseName("[EMBER] One Piece - 1071 [1080p] [Dual-Audio]", ParseContext{Anime: true})
	if !ember.IsDualAudio || !hasAll(langList(ember), "en", "ja") {
		t.Fatalf("ember = %+v", ember)
	}
	for _, title := range []string{
		"Show - 01 [Dual Audio] [Jap/Spa]",
		"Show - 01 [Dual Audio] [Jap/Fin]",
		"Show - 01 [Dual Audio] Japanese/Spanish",
		"Show - 01 [Dual Audio] [JAP PT-BR]",
		"Show - 01 [Dual Audio] German",
	} {
		r := ParseReleaseName(title, ParseContext{Anime: true})
		if hasLang(langList(r), "en") {
			t.Fatalf("%q audio = %v", title, langList(r))
		}
	}
	for _, title := range []string{
		"[Trix] Paripi Koumei (Ya Boy Kongming!) [Dual Audio] [Multi Subs] (BD 1080p AV1) - VOSTFR/Spanish/English Subs",
		"Eureka Seven - [BD 1064p Dual Audio sub español spanish x265 10bit] 06",
	} {
		r := ParseReleaseName(title, ParseContext{Anime: true})
		if !hasAll(langList(r), "en", "ja") {
			t.Fatalf("%q audio = %v", title, langList(r))
		}
	}
	extraDub := ParseReleaseName("[Obscurerips] Burn Up Excess (480p DVDrip) (Dual Audio) (also includes the Spanish dub)", ParseContext{Anime: true})
	if hasLang(langList(extraDub), "en") {
		t.Fatalf("extraDub audio = %v", langList(extraDub))
	}
	german := ParseReleaseName("[PBMC] Astro Boy - 52 (BD 1080p) Dual Audio (Japanese/German)", ParseContext{Anime: true})
	if hasLang(langList(german), "en") {
		t.Fatalf("german audio = %v", langList(german))
	}
	for _, title := range []string{
		"Show - 01 [Dual Audio] [Eng/Jap]",
		"Show - 01 [Dual Audio] [English/Spanish]",
		"Show - 01 [Dual Audio]",
	} {
		r := ParseReleaseName(title, ParseContext{Anime: true})
		if !hasLang(langList(r), "en") {
			t.Fatalf("%q audio = %v", title, langList(r))
		}
	}
	deDub := ParseReleaseName("Show - 01 [German Dub] [1080p]", ParseContext{Anime: true})
	if hasLang(langList(deDub), "en") || !hasLang(langList(deDub), "de") {
		t.Fatalf("german dub audio = %v", langList(deDub))
	}
	dualSub := ParseReleaseName("[Group] Show - 01 [1080p] [Dual Sub]", ParseContext{Anime: true})
	if dualSub.IsDualAudio || hasLang(langList(dualSub), "en") {
		t.Fatalf("dualSub = %+v", dualSub)
	}
}

func TestParseKnownTitlesAndOrdinals(t *testing.T) {
	unchanged := langList(ParsedRelease{})
	if unchanged == nil {
		t.Fatal("nil helper slice")
	}
	unrelated := ParseReleaseName("[Erai-raws] Meng Qi Shi Shen - Huanxi Zhui Hun - 01 ~ 12 [1080p][HEVC][BATCH][Multiple Subtitle]", ParseContext{KnownTitles: []string{"QI"}})
	if strings.EqualFold(unrelated.CleanTitle, "qi") || !strings.Contains(unrelated.CleanTitle, "Meng Qi Shi Shen") || !unrelated.IsBatch {
		t.Fatalf("unrelated = %+v", unrelated)
	}
	actual := ParseReleaseName("[Panel] QI S24E01 1080p WEB-DL", ParseContext{KnownTitles: []string{"QI"}})
	if actual.CleanTitle != "QI" {
		t.Fatalf("actual = %+v", actual)
	}
	ordinal := ParseReleaseName("[Erai-raws] Sousou no Frieren 2nd Season - 08 [1080p CR WEB-DL AVC AAC][MultiSub]", ParseContext{})
	if iv(ordinal.Season) != 2 || !reflect.DeepEqual(ordinal.Episodes, []int{8}) || ordinal.IsSeasonPack {
		t.Fatalf("ordinal = %+v", ordinal)
	}
	seasonDash := ParseReleaseName("Show Season 2 - 08 1080p", ParseContext{})
	if !reflect.DeepEqual(seasonDash.Episodes, []int{8}) {
		t.Fatalf("seasonDash = %+v", seasonDash)
	}
	seasonEp := ParseReleaseName("Show Season 2 Episode 8 1080p", ParseContext{})
	if !reflect.DeepEqual(seasonEp.Episodes, []int{8}) {
		t.Fatalf("seasonEp = %+v", seasonEp)
	}
	if !ParseReleaseName("Show Season 2 1080p WEB-DL", ParseContext{}).IsSeasonPack {
		t.Fatal("season pack not detected")
	}
	if !ParseReleaseName("Show S02 1080p", ParseContext{}).IsSeasonPack {
		t.Fatal("S02 pack not detected")
	}
}

func TestParseDubAndSubtitleCases(t *testing.T) {
	funi := ParseReleaseName("[Golumpa] Wise Man's Grandchild (Kenja no Mago) [FuniDub 1080p] Unofficial Batch", ParseContext{Anime: true})
	if !hasLang(langList(funi), "en") {
		t.Fatalf("funi audio = %v", langList(funi))
	}
	dubs := ParseReleaseName("(English Dubs) Show - 01 [1080p]", ParseContext{Anime: true})
	if !hasLang(langList(dubs), "en") {
		t.Fatalf("dubs audio = %v", langList(dubs))
	}
	for _, name := range []string{"Show - 01 [Dual/Audio]", "Show - 01 [Dual+Audio]"} {
		r := ParseReleaseName(name, ParseContext{Anime: true})
		if !r.IsDualAudio || !hasAll(langList(r), "en", "ja") {
			t.Fatalf("%q = %+v", name, r)
		}
	}
	dub := ParseReleaseName("Jujutsu Kaisen S02E01 1080p BluRay x264 Dual Audio [Eng Dub]", ParseContext{})
	if !hasLang(langList(dub), "en") {
		t.Fatalf("dub = %+v", dub)
	}
	horrible := ParseReleaseName("[HorribleSubs] Attack on Titan - 01 [1080p].mkv", ParseContext{Anime: true})
	if !hasLang(langList(horrible), "ja") || hasLang(langList(horrible), "en") ||
		!hasLang(horrible.SubtitleLanguages, "en") {
		t.Fatalf("horrible = %+v", horrible)
	}
	if !ParseReleaseName("[Group] Title - 05 [Uncensored] [720p]", ParseContext{Anime: true}).IsUncensored {
		t.Fatal("uncensored not detected")
	}
}

func TestParseAudioLanguageEdgeCases(t *testing.T) {
	redline := ParseReleaseName("[Trix] Redline (2009) [Dual Audio][Eng subs/dub - VOSTFR/VF] (BD 1080p AV1)", ParseContext{Anime: true})
	if !redline.IsDualAudio || !hasAll(langList(redline), "en", "ja") {
		t.Fatalf("redline = %+v", redline)
	}
	pair := ParseReleaseName("Frieren Beyond Journeys End S02 1080p BD Remux FLAC [JAP/ENG/SPA]-AF", ParseContext{Anime: true})
	if !hasAll(langList(pair), "en", "ja") {
		t.Fatalf("pair = %v", langList(pair))
	}
	tekken := ParseReleaseName("[TekkenQ8] Your Name. (2016) [BD 1080p] [Dub - Japanese , English , Arabic] [Sub - English , Japanese , Arabic]", ParseContext{Anime: true})
	if !hasLang(langList(tekken), "en") {
		t.Fatalf("tekken = %v", langList(tekken))
	}
	subs := ParseReleaseName("[Zhushen] The Cat Returns 2002 [BD x264 1080p DTS-HD(5.1ch,Man,Can,Jap,Eng,Fre,Ger,Kor) Sub(Cht,Jap,Eng,Fre,Ger,Kor)].mkv", ParseContext{Anime: true})
	if !hasAll(langList(subs), "en", "ja") {
		t.Fatalf("subs = %v", langList(subs))
	}
	onlySubs := ParseReleaseName("[Judas] Mushishi (Mushi-Shi) (Seasons 1-3 + Movie + Special) [BD 1080p][HEVC x265 10bit][Eng-Subs] (Batch)", ParseContext{Anime: true})
	if hasLang(langList(onlySubs), "en") {
		t.Fatalf("onlySubs = %v", langList(onlySubs))
	}
}

func TestQualityLabel(t *testing.T) {
	cases := []struct {
		r    ParsedRelease
		want string
	}{
		{ParseReleaseName("Severance.S02E03.1080p.WEB-DL.DDP5.1.H.264-NTb", ParseContext{}), "1080p WEBDL X264"},
		{ParseReleaseName("Blade.Runner.2049.2017.2160p.BluRay.REMUX.DV.HEVC", ParseContext{}), "2160p REMUX DOLBY VISION X265"},
		{ParsedRelease{Hdr: "sdr", Source: "unknown", VideoCodec: "unknown"}, "Unknown"},
	}
	for _, tc := range cases {
		got := QualityLabel(tc.r.Resolution, tc.r.Source, tc.r.Hdr, tc.r.IsRemux, tc.r.VideoCodec)
		if got != tc.want {
			t.Fatalf("got %q want %q", got, tc.want)
		}
	}
}

func TestSortedHelperStable(t *testing.T) {
	got := sortedCopy([]string{"b", "a"})
	if !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatal(got)
	}
}
