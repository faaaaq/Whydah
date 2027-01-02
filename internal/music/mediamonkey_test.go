package music

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func osReadDir(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		out = append(out, entry.Name())
	}
	return out, nil
}

func TestMediaMonkeyImport(t *testing.T) {
	ctx := context.Background()
	raw := testMusicDB(t)
	catalog := NewMusicCatalog(raw, nil)
	now := nowMs()
	if _, err := raw.Exec(ctx, `INSERT INTO music_artists (id, musicbrainz_id, name, created_at, updated_at) VALUES ('artist1', 'local-artist:x', 'Test Artist', ?, ?)`, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(ctx, `INSERT INTO music_albums (id, artist_id, musicbrainz_id, title, created_at, updated_at) VALUES ('album1', 'artist1', 'local-album:x', 'Test Album', ?, ?)`, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(ctx, `INSERT INTO music_tracks (id, album_id, number, title, duration_ms, created_at, updated_at) VALUES ('track1', 'album1', 1, 'One', 180000, ?, ?), ('track2', 'album1', 2, 'Two', 200000, ?, ?)`, now, now, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(ctx, `INSERT INTO music_files (id, artist_id, album_id, track_id, root, relative_path, size_bytes, format, imported_at) VALUES ('file1', 'artist1', 'album1', 'track1', '/music', 'Test Artist/Test Album/01 One.flac', 10, 'flac', ?), ('file2', 'artist1', 'album1', 'track2', '/music', 'Test Artist/Test Album/02 Two.flac', 10, 'flac', ?)`, now, now); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	sourcePath := filepath.Join(dir, "MM.db")
	source, err := sql.Open("sqlite", sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`CREATE TABLE Songs (ID INTEGER PRIMARY KEY, SongTitle TEXT, Artist TEXT, Album TEXT, Path TEXT, Rating INTEGER, SongLength INTEGER)`,
		`CREATE TABLE Playlists (ID INTEGER PRIMARY KEY, PlaylistName TEXT, IsAutoPlaylist INTEGER, QueryData TEXT)`,
		`CREATE TABLE PlaylistSongs (IDPlaylist INTEGER, IDSong INTEGER, SongOrder INTEGER)`,
	} {
		if _, err := source.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := source.Exec(`INSERT INTO Songs (ID, SongTitle, Artist, Album, Path, Rating, SongLength) VALUES (1, 'One', 'Test Artist', 'Test Album', '/music/Test Artist/Test Album/01 One.flac', 80, 180000), (2, 'Two', 'Test Artist', 'Test Album', '/music/Test Artist/Test Album/02 Two.flac', 40, 200000)`); err != nil {
		t.Fatal(err)
	}
	if _, err := source.Exec(`INSERT INTO Playlists (ID, PlaylistName, IsAutoPlaylist, QueryData) VALUES (1, 'Favorites', 0, '')`); err != nil {
		t.Fatal(err)
	}
	if _, err := source.Exec(`INSERT INTO PlaylistSongs (IDPlaylist, IDSong, SongOrder) VALUES (1, 1, 2), (1, 2, 1)`); err != nil {
		t.Fatal(err)
	}
	if err := source.Close(); err != nil {
		t.Fatal(err)
	}
	importer := &MediaMonkeyImporter{DB: raw}
	result, err := importer.ImportDatabase(ctx, sourcePath, MediaMonkeyImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	songs := result["songs"].(map[string]any)
	if songs["total"] != 2 || songs["matched"] != 2 || songs["unmatched"] != 0 {
		t.Fatalf("songs = %v", songs)
	}
	ratings := result["ratings"].(map[string]any)
	if ratings["imported"] != 2 {
		t.Fatalf("ratings = %v", ratings)
	}
	playlists := result["playlists"].(map[string]any)
	if playlists["total"] != 1 || playlists["created"] != 1 || playlists["tracksAdded"] != 2 {
		t.Fatalf("playlists = %v", playlists)
	}
	track1, _ := queryMapOne(ctx, raw, `SELECT rating FROM music_tracks WHERE id = 'track1'`)
	track2, _ := queryMapOne(ctx, raw, `SELECT rating FROM music_tracks WHERE id = 'track2'`)
	if rowInt(track1, "rating") != 80 || rowInt(track2, "rating") != 40 {
		t.Fatalf("ratings rows = %v %v", track1, track2)
	}
	entries, _ := queryMaps(ctx, raw, `SELECT track_id FROM music_library_playlist_entries ORDER BY position`)
	if len(entries) != 2 || valString(entries[0], "track_id") != "track2" || valString(entries[1], "track_id") != "track1" {
		t.Fatalf("playlist entries = %v", entries)
	}
	second, err := importer.ImportDatabase(ctx, sourcePath, MediaMonkeyImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	secondPlaylists := second["playlists"].(map[string]any)
	if secondPlaylists["unchanged"] != 1 {
		t.Fatalf("second playlists = %v", secondPlaylists)
	}
	// Autoplaylists are skipped.
	source2, err := sql.Open("sqlite", sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := source2.Exec(`UPDATE Playlists SET IsAutoPlaylist = 1 WHERE ID = 1`); err != nil {
		t.Fatal(err)
	}
	_ = source2.Close()
	third, err := importer.ImportDatabase(ctx, sourcePath, MediaMonkeyImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	thirdPlaylists := third["playlists"].(map[string]any)
	if thirdPlaylists["skipped"] != 1 {
		t.Fatalf("third playlists = %v", thirdPlaylists)
	}
	var _ = catalog
}
