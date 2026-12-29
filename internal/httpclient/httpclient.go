// Package httpclient ports packages/core/src/lib/http.ts: a fetch-like helper
// with retries, timeouts, query encoding and the Whydah HttpError semantics.
package httpclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// AssertURLAllowed validates a URL and rejects private destinations unless
// allowPrivate is set, mirroring assertUrlAllowed (http.ts).
func AssertURLAllowed(raw string, allowPrivate bool) (*url.URL, error) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, &Error{Code: "invalid_url", Message: "Invalid URL: " + raw, Status: 400}
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, &Error{Code: "invalid_url", Message: "Unsupported protocol: " + parsed.Scheme + ":", Status: 400}
	}
	if allowPrivate {
		return parsed, nil
	}
	host := strings.ToLower(parsed.Hostname())
	blocked := host == "localhost" || host == "0.0.0.0" || host == "::1" || strings.HasSuffix(host, ".local") ||
		strings.HasPrefix(host, "127.") || strings.HasPrefix(host, "10.") || strings.HasPrefix(host, "192.168.") ||
		strings.HasPrefix(host, "169.254.") || isPrivate172(host)
	if blocked {
		return nil, &Error{Code: "blocked_url", Message: "Refusing to connect to private address: " + host, Status: 400}
	}
	return parsed, nil
}

func isPrivate172(host string) bool {
	if !strings.HasPrefix(host, "172.") {
		return false
	}
	rest := host[4:]
	dot := strings.IndexByte(rest, '.')
	if dot <= 0 {
		return false
	}
	second, err := strconv.Atoi(rest[:dot])
	if err != nil {
		return false
	}
	return second >= 16 && second <= 31
}

// BuildQuery mirrors buildQuery (http.ts): returns "?a=b%20c" or "".
func BuildQuery(query url.Values) string {
	if len(query) == 0 {
		return ""
	}
	return "?" + encodeQuery(query)
}

// Error mirrors HttpError / WhydahError from the Node implementation.
type Error struct {
	Code         string
	Message      string
	Status       int
	StatusCode   int
	RetryAfterMs *int64
	Transient    bool
	BodyText     string
	URL          string
}

func (e *Error) Error() string { return e.Message }

// Options configures a request, mirroring HttpOptions.
type Options struct {
	Method   string
	Headers  map[string]string
	Query    url.Values
	Body     any
	BodyType string // "json" (default), "form", "raw", "binary"
	Timeout  time.Duration
	Retries  *int
	Expect   string // "json" (default), "text", "buffer", "none"
	Client   *http.Client
}

// Response mirrors HttpResponse.
type Response struct {
	Status  int
	OK      bool
	Headers http.Header
	Data    any
	Text    string
	Buffer  []byte
}

// Request performs an HTTP request with the same retry and error semantics as
// the Node httpRequest helper.
func Request(ctx context.Context, rawURL string, opts Options) (*Response, error) {
	method := opts.Method
	if method == "" {
		method = http.MethodGet
	}
	idempotent := method == http.MethodGet || method == http.MethodHead
	retries := 2
	if !idempotent {
		retries = 0
	}
	if opts.Retries != nil {
		retries = *opts.Retries
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil, &Error{Code: "invalid_url", Message: "Invalid URL: " + rawURL, Status: 400}
	}
	host := parsed.Hostname()
	target := rawURL
	if len(opts.Query) > 0 {
		target += "?" + encodeQuery(opts.Query)
	}
	client := opts.Client
	if client == nil {
		client = http.DefaultClient
	}

	var lastErr error
	attempt := 0
	for attempt <= retries {
		res, retryable, timedOut, reqErr := doOnce(ctx, client, method, target, opts, timeout)
		if reqErr == nil {
			return res, nil
		}
		lastErr = reqErr
		if !retryable || attempt == retries {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if timedOut {
				return nil, &Error{
					Code:      "http_timeout",
					Message:   fmt.Sprintf("Request to %s timed out", host),
					Status:    503,
					Transient: true,
					URL:       rawURL,
				}
			}
			return nil, reqErr
		}
		backoffMs := 250 * (1 << attempt)
		if backoffMs > 8000 {
			backoffMs = 8000
		}
		backoff := time.Duration(backoffMs) * time.Millisecond
		var httpErr *Error
		if errors.As(reqErr, &httpErr) && httpErr.RetryAfterMs != nil {
			backoff = time.Duration(*httpErr.RetryAfterMs) * time.Millisecond
		} else {
			backoff += time.Duration(rand.Int63n(250)) * time.Millisecond
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(backoff):
		}
		attempt++
	}
	if lastErr == nil {
		lastErr = errors.New("request failed")
	}
	var httpErr *Error
	if errors.As(lastErr, &httpErr) {
		return nil, httpErr
	}
	return nil, lastErr
}

func doOnce(ctx context.Context, client *http.Client, method, target string, opts Options, timeout time.Duration) (*Response, bool, bool, error) {
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var body io.Reader
	headers := map[string]string{"user-agent": "Whydah/0.1"}
	if opts.Body != nil {
		switch opts.BodyType {
		case "form":
			values, ok := opts.Body.(url.Values)
			if !ok {
				values = url.Values{}
				if m, ok := opts.Body.(map[string]any); ok {
					for key, value := range m {
						if value != nil {
							values.Set(key, fmt.Sprint(value))
						}
					}
				}
			}
			body = strings.NewReader(values.Encode())
			headers["content-type"] = "application/x-www-form-urlencoded"
		case "raw":
			body = strings.NewReader(fmt.Sprint(opts.Body))
		case "binary":
			if b, ok := opts.Body.([]byte); ok {
				body = bytes.NewReader(b)
			} else {
				body = strings.NewReader(fmt.Sprint(opts.Body))
			}
		default:
			encoded, err := json.Marshal(opts.Body)
			if err != nil {
				return nil, false, false, err
			}
			body = bytes.NewReader(encoded)
			headers["content-type"] = "application/json"
		}
	}
	for key, value := range opts.Headers {
		headers[key] = value
	}
	req, err := http.NewRequestWithContext(reqCtx, method, target, body)
	if err != nil {
		return nil, false, false, err
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	res, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, false, false, ctx.Err()
		}
		timedOut := errors.Is(err, context.DeadlineExceeded)
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			timedOut = true
		}
		return nil, true, timedOut, err
	}
	defer res.Body.Close()

	rawBytes, readErr := io.ReadAll(res.Body)
	if readErr != nil {
		return nil, true, false, readErr
	}
	text := string(rawBytes)

	if res.StatusCode == http.StatusTooManyRequests {
		var retryAfter *int64
		if value := strings.TrimSpace(res.Header.Get("retry-after")); value != "" {
			if seconds, parseErr := strconv.ParseFloat(value, 64); parseErr == nil && seconds > 0 {
				ms := int64(seconds * 1000)
				retryAfter = &ms
			}
		}
		bodyText := text
		if len(bodyText) > 500 {
			bodyText = bodyText[:500]
		}
		return nil, true, false, &Error{
			Code:         "http_rate_limited",
			Message:      "Rate limited by " + hostOf(target),
			Status:       502,
			StatusCode:   429,
			RetryAfterMs: retryAfter,
			Transient:    true,
			BodyText:     bodyText,
		}
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		bodyText := text
		if len(bodyText) > 500 {
			bodyText = bodyText[:500]
		}
		httpErr := &Error{
			Code:       "http_error",
			Message:    fmt.Sprintf("HTTP %d from %s", res.StatusCode, hostOf(target)),
			Status:     502,
			StatusCode: res.StatusCode,
			Transient:  res.StatusCode >= 500,
			BodyText:   bodyText,
		}
		return nil, httpErr.Transient, false, httpErr
	}

	response := &Response{Status: res.StatusCode, OK: true, Headers: res.Header}
	expect := opts.Expect
	if expect == "" {
		expect = "json"
	}
	switch expect {
	case "buffer":
		response.Buffer = rawBytes
		response.Data = rawBytes
	case "text":
		response.Text = text
		response.Data = text
	case "none":
	default:
		response.Text = text
		if text != "" {
			var parsed any
			if json.Unmarshal(rawBytes, &parsed) == nil {
				response.Data = parsed
			} else {
				response.Data = text
			}
		}
	}
	return response, false, false, nil
}

func hostOf(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	return parsed.Hostname()
}

func encodeQuery(values url.Values) string {
	// Match URLSearchParams + replace(+/g, "%20"): spaces become %20.
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var parts []string
	for _, key := range keys {
		for _, value := range values[key] {
			parts = append(parts, url.QueryEscape(key)+"="+strings.ReplaceAll(url.QueryEscape(value), "+", "%20"))
		}
	}
	return strings.Join(parts, "&")
}
