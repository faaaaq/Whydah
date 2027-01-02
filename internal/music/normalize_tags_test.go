package music

import (
	"strings"
	"testing"
)

func TestNormalizeMatchNameAndComparisons(t *testing.T) {
	cases := map[string]string{
		"  Beyoncé  ":       "beyonce",
		"AC/DC":             "ac dc",
		"Jay\u2010Z":        "jay z",
		"Rock & Roll":       "rock and roll",
		"Vol. 2 Pt. 1":      "volume 2 part 1",
		"Café\u00a0München": "cafe munchen",
	}
	for input, want := range cases {
		if got := NormalizeMatchName(input); got != want {
			t.Fatalf("NormalizeMatchName(%q) = %q, want %q", input, got, want)
		}
	}
	if got := CompactMatchName("AC/DC"); got != "acdc" {
		t.Fatalf("CompactMatchName = %q", got)
	}
	if !MatchNameEqual("AC/DC", "ACDC") {
		t.Fatal("AC/DC should equal ACDC")
	}
	if MatchNameEqual("The Cure", "Cure") {
		t.Fatal("The Cure should not equal Cure in matchNameEqual")
	}
	if MatchNameEqual("", "") {
		t.Fatal("empty names should not match")
	}
	value, stripped := StripTrailingEditionNote("Album (Deluxe Edition)")
	if value != "Album" || !stripped {
		t.Fatalf("strip deluxe = %q %v", value, stripped)
	}
	value, stripped = StripTrailingEditionNote("Album [Remastered]")
	if value != "Album" || !stripped {
		t.Fatalf("strip remastered = %q %v", value, stripped)
	}
	value, stripped = StripTrailingEditionNote("Album - Special Edition")
	if value != "Album" || !stripped {
		t.Fatalf("strip special = %q %v", value, stripped)
	}
	value, stripped = StripTrailingEditionNote("Album (Live)")
	if value != "Album (Live)" || stripped {
		t.Fatalf("strip live = %q %v", value, stripped)
	}
	if got := EditionlessTitleKey("Album (Deluxe)"); got != "album" {
		t.Fatalf("editionless deluxe = %q", got)
	}
	if got := EditionlessTitleKey("Album (Live)"); got != "" {
		t.Fatalf("editionless live = %q", got)
	}
	if got := NormalizeArtistName("(hed) p.e.", nil); got != "hed planet earth" {
		t.Fatalf("alias hed = %q", got)
	}
	if got := NormalizeArtistName("ABK", nil); got != "anybody killa" {
		t.Fatalf("alias abk = %q", got)
	}
	if !ArtistNamesEqual("The Beatles", "Beatles", nil) || !ArtistNamesEqual("Various", "Various Artists", nil) || !ArtistNamesEqual("The Cure", "Cure", nil) {
		t.Fatal("expected artist names to be equal")
	}
	if got := TrimArticle("the"); got != "the" {
		t.Fatalf("trimArticle(the) = %q", got)
	}
	if got := PrimaryArtistName("Artist feat. Guest"); got == nil || *got != "Artist" {
		t.Fatalf("primaryArtistName = %v", got)
	}
	if got := PrimaryArtistName("Artist & Guest"); got != nil {
		t.Fatalf("primaryArtistName & = %v", got)
	}
	if LocalArtistID("Beyoncé", nil) != LocalArtistID("BEYONCE", nil) {
		t.Fatal("local artist id should fold case")
	}
	if !strings.HasPrefix(LocalArtistID("Beyoncé", nil), "local-artist:") || len(LocalArtistID("Beyoncé", nil)) != len("local-artist:")+16 {
		t.Fatalf("local artist id shape = %q", LocalArtistID("Beyoncé", nil))
	}
	if LocalAlbumID("Artist", "Album (Deluxe)", nil) != LocalAlbumID("artist", "Album (Deluxe)", nil) {
		t.Fatal("local album id should fold artist case")
	}
	if LocalAlbumID("Artist", "Album", nil) != LocalAlbumID("Artist", "album!", nil) {
		t.Fatal("local album id should normalize punctuation")
	}
	if LocalAlbumID("Artist", "Album", nil) == LocalAlbumID("Artist", "Other", nil) {
		t.Fatal("local album id should differ")
	}
	if !IsGenuineMusicBrainzID("11111111-2222-3333-4444-555555555555") || IsGenuineMusicBrainzID("local-track:abc") {
		t.Fatal("MusicBrainz id detection failed")
	}
}

func TestParseProbeJSONAndWriteTags(t *testing.T) {
	probe := `{"format":{"format_name":"flac","duration":"183.5","bit_rate":"900000","tags":{"ARTIST":"Artist","ALBUMARTIST":"Album Artist","album":"Album","title":"Title","Track":"3/12","disc":"1/2","DATE":"1999-05-01","MUSICBRAINZ_ALBUMID":"11111111-2222-3333-4444-555555555555","musicbrainz_releasegroupid":"22222222-2222-3333-4444-555555555555","musicbrainz_albumartistid":"33333333-2222-3333-4444-555555555555"}},"streams":[{"codec_type":"audio","sample_rate":"44100","channels":2,"tags":{"TITLE":"Stream title"}}]}`
	doc, err := ParseProbeJSON(probe)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Format != "flac" || doc.DurationMs != 183500 || doc.Bitrate != 900 || doc.SampleRate != 44100 || doc.Channels != 2 {
		t.Fatalf("doc basics = %+v", doc)
	}
	if doc.Artist != "Artist" || doc.AlbumArtist != "Album Artist" || doc.Track == nil || *doc.Track != 3 || doc.TrackTotal == nil || *doc.TrackTotal != 12 {
		t.Fatalf("doc tags = %+v", doc)
	}
	if doc.Disc == nil || *doc.Disc != 1 || doc.DiscTotal == nil || *doc.DiscTotal != 2 || doc.Year == nil || *doc.Year != 1999 {
		t.Fatalf("doc disc/year = %+v", doc)
	}
	if doc.MusicbrainzReleaseGroupID != "22222222-2222-3333-4444-555555555555" || doc.MusicbrainzAlbumArtistID != "33333333-2222-3333-4444-555555555555" {
		t.Fatalf("mb tags = %+v", doc)
	}
	if doc.Raw["title"] != "Title" {
		t.Fatalf("format tags should win, raw title = %q", doc.Raw["title"])
	}
	fallback, err := ParseProbeJSON(`{"format":{"format_name":"mp3","tags":{"artist":"Just Artist","album":"A","title":"T"}}}`)
	if err != nil {
		t.Fatal(err)
	}
	if fallback.AlbumArtist != "Just Artist" || fallback.Format != "mp3" {
		t.Fatalf("fallback doc = %+v", fallback)
	}
	fields := TagWriteFields{
		Artist: strPtr("A"), AlbumArtist: strPtr("AA"), Album: strPtr("Album"), Title: strPtr("T"),
		Track: intPtr(2), TrackTotal: intPtr(10), Disc: intPtr(1), DiscTotal: intPtr(2), Year: intPtr(2001),
		MusicbrainzArtistID: strPtr("44444444-2222-3333-4444-555555555555"), MusicbrainzReleaseGroupID: strPtr("local-album:deadbeef"),
	}
	args := BuildWriteTagsArgs("in.flac", "out.flac", fields)
	joined := strings.Join(args, " ")
	for _, want := range []string{"-c", "-map_metadata", "track=2/10", "disc=1/2", "date=2001", "musicbrainz_artistid=44444444-2222-3333-4444-555555555555"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args missing %q: %v", want, args)
		}
	}
	if strings.Contains(joined, "local-album") {
		t.Fatalf("args should not include local mbid: %v", args)
	}
	if args[len(args)-1] != "out.flac" {
		t.Fatalf("last arg = %q", args[len(args)-1])
	}
	if !strings.Contains(strings.Join(BuildWriteTagsArgs("in.mp3", "out.mp3", TagWriteFields{Title: strPtr("T")}), " "), "-id3v2_version") {
		t.Fatal("mp3 missing id3v2")
	}
	if !strings.Contains(strings.Join(BuildWriteTagsArgs("in.m4a", "out.m4a", TagWriteFields{Title: strPtr("T")}), " "), "use_metadata_tags") {
		t.Fatal("m4a missing movflags")
	}
	check := TagWriteFields{Artist: strPtr("Artist"), Album: strPtr("Album"), Title: strPtr("Title"), Track: intPtr(3), Disc: intPtr(1), Year: intPtr(1999)}
	if mismatch := VerifyTagDocument(doc, check); mismatch != nil {
		t.Fatalf("verify failed: %s", *mismatch)
	}
	if mismatch := VerifyTagDocument(doc, TagWriteFields{Title: strPtr("Wrong")}); mismatch == nil || !strings.Contains(*mismatch, "title") {
		t.Fatalf("verify wrong title = %v", mismatch)
	}
	if mismatch := VerifyTagDocument(doc, TagWriteFields{Track: intPtr(4)}); mismatch == nil || !strings.Contains(*mismatch, "track") {
		t.Fatalf("verify wrong track = %v", mismatch)
	}
}
