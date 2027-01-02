package server

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"
)

type mediaHTTPResponse struct {
	StatusCode int
	Body       []byte
	OK         bool
}

// mediaGet mirrors apps/server/src/media-http.ts: a GET with a 30 second
// timeout and optional DNS override via resolveIP.
func mediaGet(ctx context.Context, rawURL string, resolveIP *string, headers map[string]string) (*mediaHTTPResponse, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	requestCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	client := &http.Client{Timeout: 30 * time.Second}
	if resolveIP != nil && *resolveIP != "" {
		port := parsed.Port()
		if port == "" {
			if parsed.Scheme == "https" {
				port = "443"
			} else {
				port = "80"
			}
		}
		host := parsed.Hostname()
		dialer := &net.Dialer{}
		transport := &http.Transport{
			DialContext: func(dialCtx context.Context, network, _ string) (net.Conn, error) {
				return dialer.DialContext(dialCtx, network, net.JoinHostPort(*resolveIP, port))
			},
		}
		if parsed.Scheme == "https" {
			transport.TLSClientConfig = &tls.Config{ServerName: host}
		}
		client.Transport = transport
		client.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
	}
	req, err := http.NewRequestWithContext(requestCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	if resolveIP != nil && *resolveIP != "" {
		req.Host = parsed.Hostname()
	}
	res, err := client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || requestCtx.Err() == context.DeadlineExceeded {
			return nil, errors.New("media server request timed out")
		}
		return nil, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}
	ok := res.StatusCode >= 200 && res.StatusCode < 300
	if resolveIP != nil && *resolveIP != "" {
		ok = res.StatusCode < 400
	}
	return &mediaHTTPResponse{StatusCode: res.StatusCode, Body: body, OK: ok}, nil
}
