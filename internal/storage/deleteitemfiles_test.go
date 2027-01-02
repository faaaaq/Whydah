package storage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeleteItemFilesRemovesItemFolder(t *testing.T) {
	root := t.TempDir()
	folder := filepath.Join(root, "Movie (2024)")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(folder, "Movie.mkv")
	if err := os.WriteFile(file, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	result, err := DeleteItemFiles([]string{file}, []string{root}, nil)
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	if len(result.DeletedFolders) != 1 || result.DeletedFolders[0] != folder {
		t.Fatalf("deleted folders = %v", result.DeletedFolders)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("file still exists: %v", err)
	}
}

func TestDeleteItemFilesRefusesSharedAndOutsideFolders(t *testing.T) {
	root := t.TempDir()
	shared := filepath.Join(root, "Show")
	season := filepath.Join(shared, "Season 01")
	if err := os.MkdirAll(season, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(season, "ep1.mkv")
	if err := os.WriteFile(file, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(shared, "Season 02", "ep1.mkv")
	if err := os.MkdirAll(filepath.Dir(other), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Shared top-level folder: falls back to the season folder, which is safe.
	result, err := DeleteItemFiles([]string{file}, []string{root}, []string{other})
	if err != nil {
		t.Fatalf("delete season: %v", err)
	}
	if len(result.DeletedFolders) != 1 || result.DeletedFolders[0] != season {
		t.Fatalf("deleted folders = %v", result.DeletedFolders)
	}
	if _, err := os.Stat(shared); err != nil {
		t.Fatalf("shared folder should remain: %v", err)
	}
	outside := filepath.Join(t.TempDir(), "elsewhere.mkv")
	if err := os.WriteFile(outside, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = DeleteItemFiles([]string{outside}, []string{root}, nil)
	if err == nil || !strings.Contains(err.Error(), "outside configured root folders") || !strings.Contains(err.Error(), "• ") {
		t.Fatalf("outside err = %v", err)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("outside file should remain: %v", err)
	}
}
