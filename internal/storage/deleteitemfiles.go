// Package storage holds filesystem helpers shared by the Go services.
package storage

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// DeleteItemFilesResult lists what was removed.
type DeleteItemFilesResult struct {
	DeletedFolders []string
	DeletedFiles   []string
}

func normalizePath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	abs = filepath.Clean(abs)
	volume := filepath.VolumeName(abs)
	rest := strings.TrimPrefix(abs, volume)
	rest = strings.TrimRight(rest, `\/`)
	if rest == "" {
		rest = string(filepath.Separator)
	}
	return volume + rest
}

func canonicalPath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return normalizePath(resolved)
	}
	return normalizePath(path)
}

func isInside(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	if rel == "" || rel == "." {
		return false
	}
	if strings.HasPrefix(rel, "..") {
		return false
	}
	return !filepath.IsAbs(rel)
}

// DeleteItemFiles mirrors packages/core/src/storage/delete-item-files.ts:
// it removes each item's top-level folder under a configured root, refusing
// to touch folders shared with other items or symlinked folders.
func DeleteItemFiles(files, roots, otherItemFiles []string) (DeleteItemFilesResult, error) {
	if len(files) == 0 {
		return DeleteItemFilesResult{DeletedFolders: []string{}, DeletedFiles: []string{}}, nil
	}
	rootSet := map[string]bool{}
	canonicalRoots := []string{}
	for _, root := range roots {
		canonical := canonicalPath(root)
		if canonical == "" || rootSet[canonical] {
			continue
		}
		rootSet[canonical] = true
		canonicalRoots = append(canonicalRoots, canonical)
	}
	if len(canonicalRoots) == 0 {
		return DeleteItemFilesResult{}, errors.New("Cannot delete files: no configured root folders")
	}
	others := make([]string, 0, len(otherItemFiles))
	for _, other := range otherItemFiles {
		others = append(others, normalizePath(other))
	}
	folders := map[string]bool{}
	directFiles := map[string]bool{}
	var skipped []string
	for _, raw := range files {
		file := canonicalPath(raw)
		root := ""
		for _, candidate := range canonicalRoots {
			if isInside(candidate, file) {
				root = candidate
				break
			}
		}
		if root == "" {
			skipped = append(skipped, raw+" (outside configured root folders)")
			continue
		}
		rel, err := filepath.Rel(root, file)
		if err != nil {
			skipped = append(skipped, raw+" (outside configured root folders)")
			continue
		}
		var segments []string
		for _, segment := range strings.Split(rel, string(filepath.Separator)) {
			if segment != "" && segment != "." {
				segments = append(segments, segment)
			}
		}
		if len(segments) <= 1 {
			directFiles[file] = true
			continue
		}
		target := filepath.Join(root, segments[0])
		if target == root || !isInside(root, target) {
			directFiles[file] = true
			continue
		}
		shared := false
		for _, other := range others {
			if isInside(target, other) {
				shared = true
				break
			}
		}
		if shared {
			parent := filepath.Dir(file)
			parentShared := false
			for _, other := range others {
				if isInside(parent, other) {
					parentShared = true
					break
				}
			}
			if parent != root && isInside(root, parent) && !parentShared {
				target = parent
			} else {
				skipped = append(skipped, raw+" (folder is shared with another library item)")
				continue
			}
		}
		info, err := os.Lstat(target)
		if err != nil {
			directFiles[file] = true
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 {
			skipped = append(skipped, raw+" (refusing to follow a symlinked folder: "+target+")")
			continue
		}
		if !info.IsDir() {
			directFiles[file] = true
			continue
		}
		folders[target] = true
	}
	if len(skipped) > 0 {
		if len(skipped) > 20 {
			skipped = skipped[:20]
		}
		lines := make([]string, 0, len(skipped))
		for _, line := range skipped {
			lines = append(lines, "• "+line)
		}
		return DeleteItemFilesResult{}, fmt.Errorf("Cannot safely delete every file:\n%s", strings.Join(lines, "\n"))
	}
	sorted := make([]string, 0, len(folders))
	for folder := range folders {
		sorted = append(sorted, folder)
	}
	sort.SliceStable(sorted, func(i, j int) bool { return len(sorted[i]) < len(sorted[j]) })
	targets := []string{}
	for _, folder := range sorted {
		nested := false
		for _, parent := range targets {
			if isInside(parent, folder) {
				nested = true
				break
			}
		}
		if !nested {
			targets = append(targets, folder)
		}
	}
	deletedFolders := []string{}
	for _, folder := range targets {
		if err := os.RemoveAll(folder); err != nil {
			return DeleteItemFilesResult{}, err
		}
		deletedFolders = append(deletedFolders, folder)
	}
	for file := range directFiles {
		covered := false
		for _, folder := range targets {
			if isInside(folder, file) {
				covered = true
				break
			}
		}
		if covered {
			continue
		}
		if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
			return DeleteItemFilesResult{}, err
		}
	}
	return DeleteItemFilesResult{DeletedFolders: deletedFolders, DeletedFiles: append([]string{}, files...)}, nil
}
