package release

import (
	"reflect"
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

func TestParseSceneRelease(t *testing.T) {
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

func TestOrdinalSeasonsAndPacks(t *testing.T) {
	r := ParseReleaseName("[Erai-raws] Sousou no Frieren 2nd Season - 08 [1080p CR WEB-DL AVC AAC][MultiSub]", ParseContext{})
	if iv(r.Season) != 2 || !reflect.DeepEqual(r.Episodes, []int{8}) || r.IsSeasonPack {
		t.Fatalf("ordinal = %+v", r)
	}
	if got := ParseReleaseName("Show Season 2 Episode 8 1080p", ParseContext{}); !reflect.DeepEqual(got.Episodes, []int{8}) {
		t.Fatalf("season episode = %+v", got)
	}
	if got := ParseReleaseName("Show Season 2 1080p WEB-DL", ParseContext{}); !got.IsSeasonPack {
		t.Fatalf("season pack = %+v", got)
	}
}
