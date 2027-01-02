package naming

import "testing"

func int64Ptr(v int64) *int64 { return &v }
func intPtr(v int) *int       { return &v }

func plexConfig() Config {
	return Config{
		MovieFolder:      "{Movie Title} ({Release Year}) {TmdbTag}",
		MovieFile:        "{Movie Title} ({Release Year})[ - {Edition}] - {Video Format}[ {Video Codec}][ {Audio Codec}]",
		EditionSuffix:    " - {Edition}",
		SeriesFolder:     "{Series Title} ({Release Year}) {TvdbTag}",
		SeasonFolder:     "Season {season}",
		EpisodeFile:      "{Series Title} - S{season:00}E{episode:00}[ - {Episode Title}] - {Video Format}",
		MultiEpisodeFile: "{Series Title} - S{season:00}E{episode:00}-E{episodeEnd:00}[ - {Episode Title}] - {Video Format}",
		SpecialsFolder:   "Specials",
	}
}

func TestNamingTemplates(t *testing.T) {
	if got := RenderTemplate("{Movie Title} ({Release Year})", Context{Title: "Heat", Year: int64Ptr(1995)}); got != "Heat (1995)" {
		t.Fatalf("rendered = %q", got)
	}
	if got := RenderTemplate("{Movie Title} ({Release Year})", Context{Title: "Heat"}); got != "Heat" {
		t.Fatalf("rendered without year = %q", got)
	}
	if got := RenderTemplate("{Title} - {Edition} [{Quality Full}]", Context{Title: "X"}); got != "X" {
		t.Fatalf("rendered optional = %q", got)
	}
	if got := RenderTemplate("{Title} - {Episode Title}", Context{Title: "Show", EpisodeTitle: strPtr("Pilot")}); got != "Show - Pilot" {
		t.Fatalf("rendered episode = %q", got)
	}
	if got := RenderTemplate("{Title} - {Episode Title}", Context{Title: "Show"}); got != "Show" {
		t.Fatalf("rendered missing episode = %q", got)
	}
	release := &Release{Resolution: 1080, HDR: "sdr", VideoCodec: "unknown", AudioCodec: "unknown", QualityName: "WEB-DL-1080p"}
	rendered := RenderTemplate("{Movie Title} ({Release Year}) - {Edition} {Quality Full}{[MediaInfo VideoCodec]}{[MediaInfo AudioCodec]}", Context{Title: "Movie", Year: int64Ptr(2024), Release: release})
	if rendered != "Movie (2024) - WEB-DL-1080p" {
		t.Fatalf("rendered release = %q", rendered)
	}
}

func TestNamingPlans(t *testing.T) {
	naming := plexConfig()
	plan := PlanMoviePath(Context{Title: "Movie", Year: int64Ptr(2024), Edition: strPtr("Extended"), Release: &Release{Resolution: 2160, HDR: "hdr10", VideoCodec: "x265", AudioCodec: "dts", QualityName: "BluRay-2160p"}}, naming)
	if plan.Folder != "Movie (2024)" {
		t.Fatalf("movie folder = %q", plan.Folder)
	}
	if !contains(plan.FileName, "Extended") || !contains(plan.FileName, "2160p") {
		t.Fatalf("movie file = %q", plan.FileName)
	}
	sdr := &Release{Resolution: 1080, HDR: "sdr"}
	hdr := &Release{Resolution: 2160, HDR: "hdr10"}
	dv := &Release{Resolution: 2160, HDR: "dolby_vision"}
	for _, tc := range []struct {
		template string
		ctx      Context
		want     string
	}{
		{"{Video Format}", Context{Title: "Movie", Release: sdr}, "1080p SDR"},
		{"{Video Format}", Context{Title: "Movie", Release: hdr}, "2160p HDR10"},
		{"{Video Format}", Context{Title: "Movie", Release: dv}, "2160p DV"},
		{"{Resolution} {Dynamic Range}", Context{Title: "Movie", Release: hdr}, "2160p HDR10"},
		{"{Video Format} {Video Codec} {Audio Codec}", Context{Title: "Movie", Release: sdr, Resolution: intPtr(2160), VideoDynamicRange: strPtr("HDR10"), VideoCodec: strPtr("hevc"), AudioCodec: strPtr("eac3")}, "2160p HDR10 hevc eac3"},
	} {
		if got := RenderTemplate(tc.template, tc.ctx); got != tc.want {
			t.Fatalf("render %q = %q, want %q", tc.template, got, tc.want)
		}
	}
	withIDs := PlanMoviePath(Context{Title: "Movie", Year: int64Ptr(2024), TmdbID: int64Ptr(12345), Release: hdr}, naming)
	if withIDs.Folder != "Movie (2024) [tmdbid-12345]" {
		t.Fatalf("movie folder with ids = %q", withIDs.Folder)
	}
	if !contains(withIDs.FileName, "2160p HDR10") {
		t.Fatalf("movie file with ids = %q", withIDs.FileName)
	}
	noIDs := PlanMoviePath(Context{Title: "Movie", Year: int64Ptr(2024), Release: hdr}, naming)
	if noIDs.Folder != "Movie (2024)" {
		t.Fatalf("movie folder without ids = %q", noIDs.Folder)
	}
	episode := PlanEpisodePath(Context{
		Title: "Show: The Series", Year: int64Ptr(2020), TvdbID: int64Ptr(98765),
		Season: intPtr(2), Episode: intPtr(7), EpisodeTitle: strPtr("Chapter/One"),
		Release: &Release{Resolution: 1080, HDR: "sdr"},
	}, naming)
	if episode.Folder != "Show The Series (2020) [tvdbid-98765]/Season 02" {
		t.Fatalf("episode folder = %q", episode.Folder)
	}
	if episode.FileName != "Show The Series - S02E07 - ChapterOne - 1080p SDR" {
		t.Fatalf("episode file = %q", episode.FileName)
	}
	if got := PlanSeriesFolder(Context{Title: "Show: The Series", Year: int64Ptr(2020), TvdbID: int64Ptr(98765)}, naming); got != "Show The Series (2020) [tvdbid-98765]" {
		t.Fatalf("series folder = %q", got)
	}
	specials := PlanEpisodePath(Context{Title: "Show", Season: intPtr(0), Episode: intPtr(3)}, naming)
	if !contains(specials.Folder, "Specials") {
		t.Fatalf("specials folder = %q", specials.Folder)
	}
	if got := SanitizeSegment("a<b>c:d\"e/f\\g|h?i*j"); got != "abcdefghij" {
		t.Fatalf("sanitized = %q", got)
	}
}

func contains(value, sub string) bool {
	for i := 0; i+len(sub) <= len(value); i++ {
		if value[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
