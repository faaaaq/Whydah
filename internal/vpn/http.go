package vpn

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
)

func hostOf(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	return parsed.Host
}

// httpJSON is a small port of packages/core/src/lib/http.ts for JSON requests.
// It maps HTTP failures onto the same WhydahError codes the Node helper uses.
func httpJSON(ctx context.Context, method, target string, headers map[string]string, body any, timeout time.Duration) ([]byte, error) {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(encoded)
	}
	reqCtx := ctx
	var cancel context.CancelFunc
	if timeout > 0 {
		reqCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(reqCtx, method, target, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("user-agent", "Whydah/0.1")
	if body != nil {
		req.Header.Set("content-type", "application/json")
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	client := &http.Client{Timeout: timeout}
	res, err := client.Do(req)
	if err != nil {
		var netErr interface{ Timeout() bool }
		if errors.As(err, &netErr) && netErr.Timeout() {
			return nil, apierr.New("http_timeout", fmt.Sprintf("Request to %s timed out", hostOf(target)), http.StatusServiceUnavailable, map[string]any{"url": target})
		}
		var urlErr *url.Error
		if errors.As(err, &urlErr) && urlErr.Timeout() {
			return nil, apierr.New("http_timeout", fmt.Sprintf("Request to %s timed out", hostOf(target)), http.StatusServiceUnavailable, map[string]any{"url": target})
		}
		return nil, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if res.StatusCode == http.StatusTooManyRequests {
		return nil, apierr.New("http_rate_limited", fmt.Sprintf("Rate limited by %s", hostOf(target)), http.StatusBadGateway, nil)
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, apierr.New("http_error", fmt.Sprintf("HTTP %d from %s", res.StatusCode, hostOf(target)), http.StatusBadGateway, nil)
	}
	return data, nil
}

// sidecarRequest talks to the optional VPN sidecar. Unlike httpJSON it does
// not turn non-2xx responses into errors, because the sidecar providers
// inspect the status code themselves.
func sidecarRequest(ctx context.Context, baseURL, key, method, path string, body any) ([]byte, int, error) {
	if strings.TrimSpace(baseURL) == "" {
		return nil, 0, apierr.New("vpn_not_configured", "VPN sidecar is not configured", http.StatusBadRequest, nil)
	}
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		reader = bytes.NewReader(encoded)
	}
	target := strings.TrimRight(baseURL, "/") + path
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("content-type", "application/json")
	if key != "" {
		req.Header.Set("x-api-key", key)
	}
	client := &http.Client{Timeout: 30 * time.Second}
	res, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return nil, res.StatusCode, err
	}
	return data, res.StatusCode, nil
}

func parseStateFromSidecar(value string) State {
	switch value {
	case "running":
		return StateConnected
	case "starting":
		return StateConnecting
	default:
		return StateDisconnected
	}
}
