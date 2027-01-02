package server

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/auth"
	"github.com/faaaaq/whydah/internal/music"
)

func (s *Server) musicRoute(minRole auth.Role, handler apiHandler) http.HandlerFunc {
	return s.handle(func(w http.ResponseWriter, r *http.Request) error {
		if s.modules != nil && !s.modules.IsEnabled("music") {
			return apierr.NotFound("Music module is disabled")
		}
		if s.musicSvc == nil {
			return apierr.New("internal_error", "Music service is not available", http.StatusInternalServerError, nil)
		}
		if minRole != "" {
			if _, err := s.auth.RequireRole(authFrom(r), minRole); err != nil {
				return err
			}
		}
		return handler(w, r)
	})
}

func (s *Server) requireMusicServerModule() error {
	if s.modules != nil && !s.modules.IsEnabled("music-server") {
		return apierr.NotFound("Music server module is disabled")
	}
	return nil
}

func musicQueryInt(r *http.Request, field string, minValue, maxValue int, defaultValue int) (int, error) {
	values, ok := r.URL.Query()[field]
	if !ok || len(values) == 0 {
		return defaultValue, nil
	}
	number := coerceQueryNumber(values[0])
	if math.IsNaN(number) || math.IsInf(number, 0) {
		return 0, validationError(field, "Invalid input: expected number, received NaN")
	}
	if number != math.Trunc(number) {
		return 0, validationError(field, "Invalid input: expected int, received number")
	}
	parsed := int(number)
	if parsed < minValue {
		return 0, validationError(field, fmt.Sprintf("Too small: expected number to be >=%d", minValue))
	}
	if maxValue > 0 && parsed > maxValue {
		return 0, validationError(field, fmt.Sprintf("Too big: expected number to be <=%d", maxValue))
	}
	return parsed, nil
}

func musicQueryOptionalInt(r *http.Request, field string, minValue, maxValue int) (*int, error) {
	if _, ok := r.URL.Query()[field]; !ok {
		return nil, nil
	}
	value, err := musicQueryInt(r, field, minValue, maxValue, 0)
	if err != nil {
		return nil, err
	}
	return &value, nil
}

func musicQueryOptionalFloat(r *http.Request, field string, minValue, maxValue float64) (*float64, error) {
	values, ok := r.URL.Query()[field]
	if !ok || len(values) == 0 {
		return nil, nil
	}
	number := coerceQueryNumber(values[0])
	if math.IsNaN(number) || math.IsInf(number, 0) {
		return nil, validationError(field, "Invalid input: expected number, received NaN")
	}
	if number < minValue {
		return nil, validationError(field, fmt.Sprintf("Too small: expected number to be >=%s", formatFloat(minValue)))
	}
	if number > maxValue {
		return nil, validationError(field, fmt.Sprintf("Too big: expected number to be <=%s", formatFloat(maxValue)))
	}
	return &number, nil
}

func formatFloat(value float64) string {
	if value == math.Trunc(value) {
		return strconv.FormatInt(int64(value), 10)
	}
	return strconv.FormatFloat(value, 'f', -1, 64)
}

func musicQueryOptionalString(r *http.Request, field string, maxLen int) (*string, error) {
	values, ok := r.URL.Query()[field]
	if !ok || len(values) == 0 {
		return nil, nil
	}
	value := values[0]
	if maxLen > 0 && len([]rune(value)) > maxLen {
		return nil, validationError(field, fmt.Sprintf("Too big: expected string to have <=%d characters", maxLen))
	}
	return &value, nil
}

func musicQueryEnum(r *http.Request, field string, allowed []string) (*string, error) {
	values, ok := r.URL.Query()[field]
	if !ok || len(values) == 0 {
		return nil, nil
	}
	value := values[0]
	for _, candidate := range allowed {
		if value == candidate {
			return &value, nil
		}
	}
	return nil, validationError(field, fmt.Sprintf("Invalid option: expected one of %q", allowed))
}

func musicQueryBool(r *http.Request, field string) *bool {
	values, ok := r.URL.Query()[field]
	if !ok || len(values) == 0 {
		return nil
	}
	value := values[0] != ""
	return &value
}

func musicStringArray(body map[string]any, field string, minItems, maxItems int) ([]string, bool, error) {
	raw, ok := body[field]
	if !ok {
		return nil, false, nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, true, validationError(field, fmt.Sprintf("Invalid input: expected array, received %s", jsonTypeName(raw)))
	}
	if minItems > 0 && len(list) < minItems {
		return nil, true, validationError(field, fmt.Sprintf("Too small: expected array to have >=%d items", minItems))
	}
	if maxItems > 0 && len(list) > maxItems {
		return nil, true, validationError(field, fmt.Sprintf("Too big: expected array to have <=%d items", maxItems))
	}
	out := make([]string, 0, len(list))
	for i, item := range list {
		text, ok := item.(string)
		if !ok {
			return nil, true, validationError(fmt.Sprintf("%s.%d", field, i), fmt.Sprintf("Invalid input: expected string, received %s", jsonTypeName(item)))
		}
		out = append(out, text)
	}
	return out, true, nil
}

func musicIntArray(body map[string]any, field string, minValue, maxValue, maxItems int) ([]int, error) {
	raw, ok := body[field]
	if !ok {
		return nil, nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, validationError(field, fmt.Sprintf("Invalid input: expected array, received %s", jsonTypeName(raw)))
	}
	if maxItems > 0 && len(list) > maxItems {
		return nil, validationError(field, fmt.Sprintf("Too big: expected array to have <=%d items", maxItems))
	}
	out := make([]int, 0, len(list))
	for i, item := range list {
		var number float64
		switch v := item.(type) {
		case json.Number:
			parsed, err := v.Float64()
			if err != nil {
				return nil, validationError(fmt.Sprintf("%s.%d", field, i), "Invalid input: expected number")
			}
			number = parsed
		case float64:
			number = v
		case int:
			number = float64(v)
		default:
			return nil, validationError(fmt.Sprintf("%s.%d", field, i), fmt.Sprintf("Invalid input: expected number, received %s", jsonTypeName(item)))
		}
		if number != math.Trunc(number) {
			return nil, validationError(fmt.Sprintf("%s.%d", field, i), "Invalid input: expected int, received number")
		}
		parsed := int(number)
		if parsed < minValue {
			return nil, validationError(fmt.Sprintf("%s.%d", field, i), fmt.Sprintf("Too small: expected number to be >=%d", minValue))
		}
		if maxValue > 0 && parsed > maxValue {
			return nil, validationError(fmt.Sprintf("%s.%d", field, i), fmt.Sprintf("Too big: expected number to be <=%d", maxValue))
		}
		out = append(out, parsed)
	}
	return out, nil
}

func musicOptionalInt(body map[string]any, field string, minValue, maxValue int) (*int, error) {
	if _, ok := body[field]; !ok {
		return nil, nil
	}
	raw, ok := body[field]
	if !ok || raw == nil {
		return nil, nil
	}
	if value, err := optionalInt(body, field, minValue, maxValue); err != nil {
		return nil, err
	} else {
		return value, nil
	}
}

func musicRequiredInt(body map[string]any, field string, minValue, maxValue int) (int, error) {
	raw, present := body[field]
	if !present {
		return 0, validationError(field, "Invalid input: expected number, received undefined")
	}
	if _, ok := raw.(json.Number); !ok {
		if _, ok := raw.(float64); !ok {
			return 0, validationError(field, fmt.Sprintf("Invalid input: expected number, received %s", jsonTypeName(raw)))
		}
	}
	value, err := optionalInt(body, field, minValue, maxValue)
	if err != nil {
		return 0, err
	}
	return *value, nil
}

func musicOptionalYear(body map[string]any, field string) (*int, error) {
	raw, ok := body[field]
	if !ok || raw == nil {
		return nil, nil
	}
	number, err := numberValue(raw)
	if err != nil {
		return nil, validationError(field, fmt.Sprintf("Invalid input: expected number, received %s", jsonTypeName(raw)))
	}
	if number != math.Trunc(number) {
		return nil, validationError(field, "Invalid input: expected int, received number")
	}
	value := int(number)
	return &value, nil
}

func parseTagOverrides(body map[string]any) (*music.TagWriteFields, error) {
	raw, present := body["overrides"]
	if !present || raw == nil {
		return nil, nil
	}
	object, ok := raw.(map[string]any)
	if !ok {
		return nil, validationError("overrides", fmt.Sprintf("Invalid input: expected object, received %s", jsonTypeName(raw)))
	}
	fields := music.TagWriteFields{}
	setString := func(field string, target **string) error {
		value, err := optionalStringBounds(object, field, 0, 0)
		if err != nil {
			return err
		}
		if value != nil {
			*target = value
		}
		return nil
	}
	if err := setString("artist", &fields.Artist); err != nil {
		return nil, prefixValidation(err, "overrides")
	}
	if err := setString("albumArtist", &fields.AlbumArtist); err != nil {
		return nil, prefixValidation(err, "overrides")
	}
	if err := setString("album", &fields.Album); err != nil {
		return nil, prefixValidation(err, "overrides")
	}
	if err := setString("title", &fields.Title); err != nil {
		return nil, prefixValidation(err, "overrides")
	}
	setInt := func(field string, target **int) error {
		value, err := musicOptionalInt(object, field, 1, math.MaxInt32)
		if err != nil {
			return err
		}
		if value != nil {
			*target = value
		}
		return nil
	}
	if err := setInt("track", &fields.Track); err != nil {
		return nil, prefixValidation(err, "overrides")
	}
	if err := setInt("trackTotal", &fields.TrackTotal); err != nil {
		return nil, prefixValidation(err, "overrides")
	}
	if err := setInt("disc", &fields.Disc); err != nil {
		return nil, prefixValidation(err, "overrides")
	}
	if err := setInt("discTotal", &fields.DiscTotal); err != nil {
		return nil, prefixValidation(err, "overrides")
	}
	year, err := musicOptionalYear(object, "year")
	if err != nil {
		return nil, prefixValidation(err, "overrides")
	}
	if year != nil {
		fields.Year = year
	}
	return &fields, nil
}

func prefixValidation(err error, prefix string) error {
	apiErr, ok := err.(*apierr.Error)
	if !ok {
		return err
	}
	if details, ok := apiErr.Details.([]map[string]string); ok {
		out := make([]map[string]string, 0, len(details))
		for _, item := range details {
			path := item["path"]
			if path == "" {
				path = prefix
			} else {
				path = prefix + "." + path
			}
			out = append(out, map[string]string{"path": path, "message": item["message"]})
		}
		return apierr.Validation(out)
	}
	return err
}

var audioRangePattern = regexp.MustCompile(`^bytes=(\d*)-(\d*)$`)

func sendAudioFile(w http.ResponseWriter, r *http.Request, absolutePath, contentType string, sizeBytes int64) error {
	file, err := os.Open(absolutePath)
	if err != nil {
		return err
	}
	defer file.Close()
	header := w.Header()
	header.Set("accept-ranges", "bytes")
	header.Set("content-type", contentType)
	header.Set("cache-control", "private, max-age=3600")
	header.Set("content-encoding", "identity")
	rangeHeader := strings.TrimSpace(r.Header.Get("Range"))
	if rangeHeader != "" {
		match := audioRangePattern.FindStringSubmatch(rangeHeader)
		invalid := match == nil
		var start, end int64
		if !invalid {
			if match[1] == "" {
				suffix, err := strconv.ParseInt(match[2], 10, 64)
				if err != nil || suffix <= 0 {
					invalid = true
				} else {
					start = sizeBytes - suffix
					if start < 0 {
						start = 0
					}
					end = sizeBytes - 1
				}
			} else {
				start, err = strconv.ParseInt(match[1], 10, 64)
				if err != nil {
					invalid = true
				}
				if match[2] == "" {
					end = sizeBytes - 1
				} else {
					end, err = strconv.ParseInt(match[2], 10, 64)
					if err != nil {
						invalid = true
					}
					if end > sizeBytes-1 {
						end = sizeBytes - 1
					}
				}
			}
			if start > end || start >= sizeBytes {
				invalid = true
			}
		}
		if invalid {
			header.Set("content-range", fmt.Sprintf("bytes */%d", sizeBytes))
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return nil
		}
		header.Set("content-range", fmt.Sprintf("bytes %d-%d/%d", start, end, sizeBytes))
		header.Set("content-length", strconv.FormatInt(end-start+1, 10))
		w.WriteHeader(http.StatusPartialContent)
		if _, err := file.Seek(start, io.SeekStart); err != nil {
			return err
		}
		_, err = io.CopyN(w, file, end-start+1)
		return err
	}
	header.Set("content-length", strconv.FormatInt(sizeBytes, 10))
	w.WriteHeader(http.StatusOK)
	_, err = io.Copy(w, file)
	return err
}

func sendAudioPlan(w http.ResponseWriter, r *http.Request, plan music.PlaybackPlan) error {
	header := w.Header()
	header.Set("content-type", plan.ContentType)
	header.Set("cache-control", "no-store")
	header.Set("accept-ranges", "none")
	header.Set("content-encoding", "identity")
	w.WriteHeader(http.StatusOK)
	if plan.Stream != nil {
		defer plan.Stream.Close()
	}
	if plan.Release != nil {
		defer plan.Release()
	}
	_, err := io.Copy(w, plan.Stream)
	return err
}

var _ = filepath.Base
