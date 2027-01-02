package server

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/auth"
)

const (
	maxUploadBytes = int64(60 * 1024 * 1024 * 1024)
	maxChunkBytes  = int64(64 * 1024 * 1024)
)

var uploadTokenPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)
var subtitleExtensions = map[string]bool{".srt": true, ".ass": true, ".ssa": true, ".vtt": true, ".sub": true, ".idx": true, ".sup": true}
var blockedPaths = []string{"/config", "/proc", "/sys", "/dev", "/etc", "/root", "/var/lib"}

func isBlockedPath(path string) bool {
	separator := string(filepath.Separator)
	for _, prefix := range blockedPaths {
		if path == prefix || strings.HasPrefix(path, prefix+separator) {
			return true
		}
	}
	return false
}

func (s *Server) storageDir() string {
	if s.cfg.StorageDir != "" {
		return s.cfg.StorageDir
	}
	return "/storage"
}

func uploadRoot(storageDir string) string {
	return filepath.Join(storageDir, "downloads", ".whydah-uploads")
}

func uploadPath(storageDir, token string) string {
	return filepath.Join(uploadRoot(storageDir), token)
}

func uploadSegments(relative string) ([]string, error) {
	parts := []string{}
	for _, part := range strings.Split(relative, "/") {
		if part == "" {
			continue
		}
		if part == "." || part == ".." || strings.Contains(part, `\`) || strings.ContainsRune(part, 0) {
			return nil, errors.New("Invalid file path")
		}
		parts = append(parts, part)
	}
	if len(parts) == 0 {
		return nil, errors.New("File path is required")
	}
	return parts, nil
}

func queryRequiredString(r *http.Request, field string) (string, error) {
	values, present := r.URL.Query()[field]
	if !present {
		return "", validationError(field, "Invalid input: expected string, received undefined")
	}
	value := ""
	if len(values) > 0 {
		value = values[0]
	}
	if value == "" {
		return "", validationError(field, "Too small: expected string to have >=1 characters")
	}
	return value, nil
}

func queryCoerceInt(r *http.Request, field string, min, max int) (int, error) {
	values, present := r.URL.Query()[field]
	if !present {
		return 0, validationError(field, "Invalid input: expected number, received undefined")
	}
	raw := ""
	if len(values) > 0 {
		raw = values[0]
	}
	if raw == "" {
		return 0, validationError(field, "Invalid input: expected number, received NaN")
	}
	parsed, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, validationError(field, "Invalid input: expected number, received NaN")
	}
	if parsed != float64(int64(parsed)) {
		return 0, validationError(field, "Invalid input: expected int, received number")
	}
	if parsed < float64(min) {
		return 0, validationError(field, "Too small: expected number to be >="+strconv.Itoa(min))
	}
	if max > 0 && parsed > float64(max) {
		return 0, validationError(field, "Too big: expected number to be <="+strconv.Itoa(max))
	}
	return int(parsed), nil
}

func (s *Server) validateUploadDestination(r *http.Request, token, rawPath string) (string, string, error) {
	if !uploadTokenPattern.MatchString(token) {
		return "", "", apierr.BadRequest("Invalid upload token", nil)
	}
	parts, err := uploadSegments(rawPath)
	if err != nil {
		return "", "", err
	}
	storageDir := s.storageDir()
	root := uploadPath(storageDir, token)
	if !filepath.IsAbs(root) {
		if abs, err := filepath.Abs(root); err == nil {
			root = abs
		}
	}
	dest := filepath.Clean(filepath.Join(root, filepath.Join(parts...)))
	rootPrefix := root + string(filepath.Separator)
	if !strings.HasPrefix(dest, rootPrefix) {
		return "", "", apierr.BadRequest("Invalid file path", nil)
	}
	settings, err := s.settings.Load(r.Context(), false)
	if err != nil {
		return "", "", err
	}
	lower := strings.ToLower(dest)
	videoMatch := false
	for _, ext := range settings.Scanning.VideoExtensions {
		if strings.HasSuffix(lower, strings.ToLower(ext)) {
			videoMatch = true
			break
		}
	}
	extension := strings.ToLower(filepath.Ext(lower))
	if !videoMatch && !subtitleExtensions[extension] {
		return "", "", apierr.BadRequest("Only video and subtitle files can be uploaded", nil)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return "", "", err
	}
	return root, dest, nil
}

type uploadTooLargeError struct{ message string }

func (e *uploadTooLargeError) Error() string { return e.message }

func copyLimited(dst io.Writer, src io.Reader, limit int64, message string) (int64, error) {
	buf := make([]byte, 64*1024)
	var total int64
	for {
		read, readErr := src.Read(buf)
		if read > 0 {
			total += int64(read)
			if total > limit {
				return total, &uploadTooLargeError{message: message}
			}
			if _, err := dst.Write(buf[:read]); err != nil {
				return total, err
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return total, nil
			}
			return total, readErr
		}
	}
}

func bodyMissing(r *http.Request) bool {
	return r.Body == nil || r.Body == http.NoBody || r.ContentLength == 0
}

func (s *Server) handleBrowseFiles(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	target := ""
	if values, present := r.URL.Query()["path"]; present && len(values) > 0 {
		target = values[0]
	}
	if target == "" {
		target = s.storageDir()
	}
	if !filepath.IsAbs(target) {
		absolute, err := filepath.Abs(target)
		if err == nil {
			target = absolute
		}
	}
	target = filepath.Clean(target)
	if isBlockedPath(target) {
		return errors.New("Path is restricted: " + target)
	}
	info, err := os.Stat(target)
	if err != nil || !info.IsDir() {
		return apierr.BadRequest("Not a directory", nil)
	}
	dirents, err := os.ReadDir(target)
	if err != nil {
		return err
	}
	if len(dirents) > 5000 {
		dirents = dirents[:5000]
	}
	entries := []map[string]any{}
	for _, entry := range dirents {
		if entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		full := filepath.Join(target, entry.Name())
		if isBlockedPath(full) {
			continue
		}
		entryType := ""
		if entry.IsDir() {
			entryType = "dir"
		} else if fileInfo, err := entry.Info(); err == nil && fileInfo.Mode().IsRegular() {
			entryType = "file"
		}
		if entryType == "" {
			continue
		}
		entries = append(entries, map[string]any{"name": entry.Name(), "path": full, "type": entryType})
	}
	sort.SliceStable(entries, func(i, j int) bool {
		typeI := entries[i]["type"].(string)
		typeJ := entries[j]["type"].(string)
		if typeI != typeJ {
			return typeI == "dir"
		}
		nameI := entries[i]["name"].(string)
		nameJ := entries[j]["name"].(string)
		lowerI, lowerJ := strings.ToLower(nameI), strings.ToLower(nameJ)
		if lowerI != lowerJ {
			return lowerI < lowerJ
		}
		return nameI < nameJ
	})
	var parent any
	parentCandidate := filepath.Dir(target)
	if parentCandidate != target && !isBlockedPath(parentCandidate) {
		parent = parentCandidate
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": target, "parent": parent, "entries": entries})
	return nil
}

func (s *Server) handleUploadFile(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	token := r.PathValue("token")
	if !uploadTokenPattern.MatchString(token) {
		return apierr.BadRequest("Invalid upload token", nil)
	}
	rawPath, err := queryRequiredString(r, "path")
	if err != nil {
		return err
	}
	_, dest, err := s.validateUploadDestination(r, token, rawPath)
	if err != nil {
		return err
	}
	if bodyMissing(r) {
		return apierr.BadRequest("Upload body is missing", nil)
	}
	partial := dest + ".part"
	file, err := os.Create(partial)
	if err != nil {
		return err
	}
	written, copyErr := copyLimited(file, r.Body, maxUploadBytes, "Upload exceeds the 60 GB limit")
	closeErr := file.Close()
	if copyErr != nil {
		_ = os.Remove(partial)
		var tooLarge *uploadTooLargeError
		if errors.As(copyErr, &tooLarge) {
			return apierr.BadRequest(tooLarge.message, nil)
		}
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(partial)
		return closeErr
	}
	if err := os.Rename(partial, dest); err != nil {
		_ = os.Remove(partial)
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "path": dest, "size": written})
	return nil
}

func (s *Server) handleUploadChunk(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	token := r.PathValue("token")
	if !uploadTokenPattern.MatchString(token) {
		return apierr.BadRequest("Invalid upload token", nil)
	}
	rawPath, err := queryRequiredString(r, "path")
	if err != nil {
		return err
	}
	index, err := queryCoerceInt(r, "index", 0, 0)
	if err != nil {
		return err
	}
	total, err := queryCoerceInt(r, "total", 1, 100_000)
	if err != nil {
		return err
	}
	if index >= total {
		return apierr.BadRequest("Invalid chunk index", nil)
	}
	_, dest, err := s.validateUploadDestination(r, token, rawPath)
	if err != nil {
		return err
	}
	partial := dest + ".part"
	if index == 0 {
		_ = os.Remove(partial)
	} else {
		info, statErr := os.Stat(partial)
		if statErr != nil || !info.Mode().IsRegular() {
			return apierr.BadRequest("Upload chunk is out of order; restart the upload", nil)
		}
	}
	if bodyMissing(r) {
		return apierr.BadRequest("Upload body is missing", nil)
	}
	flags := os.O_WRONLY | os.O_CREATE | os.O_APPEND
	if index == 0 {
		flags = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	}
	file, err := os.OpenFile(partial, flags, 0o644)
	if err != nil {
		return err
	}
	_, copyErr := copyLimited(file, r.Body, maxChunkBytes, "Upload chunk is too large")
	closeErr := file.Close()
	if copyErr != nil {
		_ = os.Remove(partial)
		var tooLarge *uploadTooLargeError
		if errors.As(copyErr, &tooLarge) {
			return apierr.BadRequest(tooLarge.message, nil)
		}
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(partial)
		return closeErr
	}
	info, err := os.Stat(partial)
	if err != nil {
		_ = os.Remove(partial)
		return err
	}
	if info.Size() > maxUploadBytes {
		_ = os.Remove(partial)
		return apierr.BadRequest("Upload exceeds the 60 GB limit", nil)
	}
	if index == total-1 {
		if err := os.Rename(partial, dest); err != nil {
			_ = os.Remove(partial)
			return err
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "path": dest, "size": info.Size(), "complete": true})
		return nil
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "size": info.Size(), "complete": false})
	return nil
}

func (s *Server) handleDeleteUpload(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	token := r.PathValue("token")
	if !uploadTokenPattern.MatchString(token) {
		return apierr.BadRequest("Invalid upload token", nil)
	}
	if err := os.RemoveAll(uploadPath(s.storageDir(), token)); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}
