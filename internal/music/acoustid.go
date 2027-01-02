package music

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
)

const acoustidURL = "https://api.acoustid.org/v2/lookup"

// FingerprintResult mirrors FingerprintResult.
type FingerprintResult struct {
	Duration    int    `json:"duration"`
	Fingerprint string `json:"fingerprint"`
}

// AcoustIDMatch mirrors AcoustIdMatch.
type AcoustIDMatch struct {
	Score           float64  `json:"score"`
	RecordingID     string   `json:"recordingId"`
	Title           string   `json:"title"`
	Artist          string   `json:"artist"`
	DurationMs      int64    `json:"durationMs"`
	ReleaseGroupIDs []string `json:"releaseGroupIds"`
}

// AcoustIDResult mirrors AcoustIdResult.
type AcoustIDResult struct {
	Matches                []AcoustIDMatch `json:"matches"`
	ConfidentReleaseGroups []string        `json:"confidentReleaseGroups"`
}

// AcoustidScoresConfident mirrors acoustidScoresConfident.
func AcoustidScoresConfident(match AcoustIDMatch) bool { return match.Score >= 0.85 }

// ComputeFingerprint mirrors computeFingerprint.
func ComputeFingerprint(ctx context.Context, filePath, fpcalcPath string) (FingerprintResult, error) {
	bin := resolveToolPath(fpcalcPath, "WHYDAH_FPCALC_PATH", "", "fpcalc")
	runCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, bin, "-json", "-length", "120", filePath)
	output, err := cmd.Output()
	if err != nil {
		var execErr *exec.Error
		if errors.As(err, &execErr) && errors.Is(execErr.Err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			return FingerprintResult{}, apierr.New("music_fpcalc_unavailable", "fpcalc (Chromaprint) is not installed on this server.", http.StatusServiceUnavailable, nil)
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			message := strings.TrimSpace(string(ee.Stderr))
			if message == "" {
				message = err.Error()
			}
			return FingerprintResult{}, apierr.New("music_fpcalc_failed", "fpcalc could not fingerprint this file: "+message, http.StatusBadGateway, nil)
		}
		return FingerprintResult{}, apierr.New("music_fpcalc_failed", "fpcalc could not fingerprint this file: "+err.Error(), http.StatusBadGateway, nil)
	}
	var parsed struct {
		Duration    float64 `json:"duration"`
		Fingerprint string  `json:"fingerprint"`
	}
	if err := json.Unmarshal(output, &parsed); err != nil || parsed.Fingerprint == "" || parsed.Duration == 0 {
		return FingerprintResult{}, apierr.New("music_fpcalc_failed", "fpcalc returned no usable fingerprint.", http.StatusBadGateway, nil)
	}
	return FingerprintResult{Duration: int(math.Round(parsed.Duration)), Fingerprint: parsed.Fingerprint}, nil
}

// AcoustIDLookupOpts mirrors lookupAcoustId opts.
type AcoustIDLookupOpts struct {
	Fetch  func(ctx context.Context, req *http.Request) (*http.Response, error)
	Signal context.Context
}

// LookupAcoustID mirrors lookupAcoustId.
func LookupAcoustID(ctx context.Context, apiKey, fingerprint string, durationSeconds float64, opts AcoustIDLookupOpts) (AcoustIDResult, error) {
	if apiKey == "" {
		return AcoustIDResult{}, apierr.New("music_acoustid_unconfigured", "No AcoustID application key is saved.", http.StatusBadRequest, nil)
	}
	params := url.Values{}
	params.Set("client", apiKey)
	params.Set("duration", strconv.Itoa(maxInt(1, int(math.Round(durationSeconds)))))
	params.Set("fingerprint", fingerprint)
	params.Set("meta", "recordings+releasegroups")
	reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, acoustidURL+"?"+params.Encode(), nil)
	if err != nil {
		return AcoustIDResult{}, apierr.New("music_acoustid_unavailable", "AcoustID could not be reached: "+err.Error(), http.StatusBadGateway, nil)
	}
	req.Header.Set("accept", "application/json")
	req.Header.Set("user-agent", "Whydah/1.2")
	fetch := opts.Fetch
	if fetch == nil {
		client := &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		fetch = func(ctx context.Context, req *http.Request) (*http.Response, error) { return client.Do(req) }
	}
	response, err := fetch(reqCtx, req)
	if err != nil {
		return AcoustIDResult{}, apierr.New("music_acoustid_unavailable", "AcoustID could not be reached: "+err.Error(), http.StatusBadGateway, nil)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusTooManyRequests {
		retry := 15
		if parsed, err := strconv.Atoi(response.Header.Get("retry-after")); err == nil && parsed > 0 {
			retry = parsed
		}
		return AcoustIDResult{}, apierr.New("music_acoustid_rate_limited", "AcoustID is rate limiting requests; try again shortly.", http.StatusTooManyRequests, map[string]any{"retryAfter": retry})
	}
	if response.StatusCode == http.StatusBadRequest || response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
		return AcoustIDResult{}, apierr.New("music_acoustid_invalid_key", "AcoustID rejected the saved application key.", http.StatusBadRequest, nil)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return AcoustIDResult{}, apierr.New("music_acoustid_unavailable", fmt.Sprintf("AcoustID returned HTTP %d.", response.StatusCode), http.StatusBadGateway, nil)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 2*1024*1024+1))
	if err != nil || len(body) > 2*1024*1024 {
		return AcoustIDResult{}, apierr.New("music_acoustid_unavailable", "AcoustID response exceeded the size limit.", http.StatusBadGateway, nil)
	}
	var parsed struct {
		Status string `json:"status"`
		Error  struct {
			Message string `json:"message"`
		} `json:"error"`
		Results []struct {
			Score      float64 `json:"score"`
			Recordings []struct {
				ID       string  `json:"id"`
				Title    string  `json:"title"`
				Duration float64 `json:"duration"`
				Artists  []struct {
					Name string `json:"name"`
				} `json:"artists"`
				Releasegroups []struct {
					ID string `json:"id"`
				} `json:"releasegroups"`
			} `json:"recordings"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return AcoustIDResult{}, apierr.New("music_acoustid_unavailable", "AcoustID returned an unreadable response.", http.StatusBadGateway, nil)
	}
	if parsed.Status != "ok" {
		message := parsed.Error.Message
		if message == "" {
			message = "AcoustID returned an error"
		}
		return AcoustIDResult{}, apierr.New("music_acoustid_unavailable", message, http.StatusBadGateway, nil)
	}
	matches := []AcoustIDMatch{}
	results := parsed.Results
	if len(results) > 100 {
		results = results[:100]
	}
	for _, result := range results {
		recordings := result.Recordings
		if len(recordings) > 100 {
			recordings = recordings[:100]
		}
		for _, recording := range recordings {
			if recording.ID == "" {
				continue
			}
			groupIDs := []string{}
			seen := map[string]bool{}
			for _, group := range recording.Releasegroups {
				if group.ID != "" && !seen[group.ID] && len(groupIDs) < 100 {
					seen[group.ID] = true
					groupIDs = append(groupIDs, group.ID)
				}
			}
			names := []string{}
			for _, artist := range recording.Artists {
				if artist.Name != "" {
					names = append(names, artist.Name)
				}
			}
			matches = append(matches, AcoustIDMatch{
				Score: result.Score, RecordingID: recording.ID, Title: recording.Title,
				Artist: strings.Join(names, ", "), DurationMs: int64(math.Round(recording.Duration * 1000)),
				ReleaseGroupIDs: groupIDs,
			})
		}
	}
	confidentSet := map[string]bool{}
	confidentGroups := []string{}
	for _, match := range matches {
		if AcoustidScoresConfident(match) {
			for _, groupID := range match.ReleaseGroupIDs {
				if !confidentSet[groupID] {
					confidentSet[groupID] = true
					confidentGroups = append(confidentGroups, groupID)
				}
			}
		}
	}
	return AcoustIDResult{Matches: matches, ConfidentReleaseGroups: confidentGroups}, nil
}
