package librarysync

import "testing"

func TestParseFolderHint(t *testing.T) {
	hint := ParseFolderHint("Show Name (2020) [tvdbid-123] [imdbid-tt999]")
	if hint.Title != "Show Name" || hint.Year == nil || *hint.Year != 2020 || hint.IDs.Tvdb != 123 || hint.IDs.Imdb != "tt999" {
		t.Fatalf("hint = %+v", hint)
	}
	empty := ParseFolderHint("Movie [tmdbid-]")
	if !empty.NeedsLookup || empty.Title != "Movie" || empty.Year != nil {
		t.Fatalf("empty = %+v", empty)
	}
	withTMDB := ParseFolderHint("Movie (2024) [tmdb-555]")
	if withTMDB.IDs.Tmdb != 555 || withTMDB.Title != "Movie" || withTMDB.Year == nil || *withTMDB.Year != 2024 {
		t.Fatalf("tmdb = %+v", withTMDB)
	}
}
