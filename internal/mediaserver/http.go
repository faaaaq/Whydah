// Package mediaserver ports app media-server HTTP/sync helpers.
package mediaserver

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// MediaResponse is a media-server HTTP response.
type MediaResponse struct {
	OK     bool
	Status int
	Body   []byte
}

// JSON decodes the response body into target.
func (r MediaResponse) JSON(target any) error {
	return jsonUnmarshal(r.Body, target)
}

// Request mirrors mediaRequest in apps/server/src/media-http.ts.
func Request(ctx context.Context, method, rawURL, resolveIP string, headers map[string]string) (MediaResponse, error) {
	timeoutCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	client := &http.Client{}
	if resolveIP != "" {
		parsed, err := url.Parse(rawURL)
		if err != nil {
			return MediaResponse{}, err
		}
		port := parsed.Port()
		if port == "" {
			if parsed.Scheme == "https" {
				port = "443"
			} else {
				port = "80"
			}
		}
		address := net.JoinHostPort(resolveIP, port)
		transport := &http.Transport{
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				dialer := &net.Dialer{}
				return dialer.DialContext(ctx, network, address)
			},
			TLSClientConfig: &tls.Config{ServerName: parsed.Hostname(), MinVersion: tls.VersionTLS12},
		}
		client.Transport = transport
		client.Timeout = 30 * time.Second
	}
	request, err := http.NewRequestWithContext(timeoutCtx, method, rawURL, nil)
	if err != nil {
		return MediaResponse{}, err
	}
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	if resolveIP != "" {
		parsed, _ := url.Parse(rawURL)
		if parsed != nil {
			request.Host = parsed.Hostname()
		}
	}
	response, err := client.Do(request)
	if err != nil {
		return MediaResponse{}, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return MediaResponse{}, err
	}
	return MediaResponse{OK: response.StatusCode < 400, Status: response.StatusCode, Body: body}, nil
}

// Get performs a GET request.
func Get(ctx context.Context, rawURL, resolveIP string, headers map[string]string) (MediaResponse, error) {
	return Request(ctx, http.MethodGet, rawURL, resolveIP, headers)
}

func trimBase(raw string) string {
	return strings.TrimRight(raw, "/")
}
