package subtitles

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/scan"
)

var safeSubtitleFormat = regexp.MustCompile(`(?i)^\.[a-z0-9]+$`)

// SubtitleSidecarPath builds the sidecar filename for a media file.
func SubtitleSidecarPath(mediaPath, language, format string, flags []string) string {
	normalizedLanguage := "und"
	if normalized := scan.NormalizeLanguage(&language); normalized != nil {
		normalizedLanguage = *normalized
	}
	normalizedFormat := format
	if !strings.HasPrefix(normalizedFormat, ".") {
		normalizedFormat = "." + normalizedFormat
	}
	safeFormat := ".srt"
	if safeSubtitleFormat.MatchString(normalizedFormat) {
		safeFormat = strings.ToLower(normalizedFormat)
	}
	selected := map[string]bool{}
	for _, flag := range flags {
		selected[flag] = true
	}
	ordered := []string{}
	for _, flag := range []string{FlagForced, FlagSDH, FlagCC, FlagDefault} {
		if selected[flag] {
			ordered = append(ordered, flag)
		}
	}
	extension := filepath.Ext(mediaPath)
	videoBase := strings.TrimSuffix(mediaPath, extension)
	suffix := ""
	if len(ordered) > 0 {
		suffix = "." + strings.Join(ordered, ".")
	}
	return videoBase + "." + normalizedLanguage + suffix + safeFormat
}

// WriteSubtitleAtomic writes bytes to path via a temporary file, backing up and
// optionally replacing an existing destination.
func WriteSubtitleAtomic(path string, data []byte, replace bool) error {
	temporary := path + ".whydah-" + ids.NewULID() + ".part"
	file, err := os.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		_ = os.Remove(temporary)
		return err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(temporary)
		return err
	}
	var backup string
	_, statErr := os.Stat(path)
	exists := statErr == nil
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		_ = os.Remove(temporary)
		return statErr
	}
	cleanup := func() {
		_ = os.Remove(temporary)
		if backup != "" {
			_ = os.Rename(backup, path)
		}
	}
	if exists {
		if !replace {
			_ = os.Remove(temporary)
			return apierr.New("conflict", "A subtitle already exists at the destination", http.StatusConflict, nil)
		}
		backup = path + ".whydah-old-" + ids.NewULID()
		if err := os.Rename(path, backup); err != nil {
			_ = os.Remove(temporary)
			return err
		}
	}
	if err := os.Rename(temporary, path); err != nil {
		cleanup()
		return err
	}
	if backup != "" {
		_ = os.Remove(backup)
	}
	return nil
}
