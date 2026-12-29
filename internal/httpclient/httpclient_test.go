package httpclient

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"
)

func intPtr(v int) *int { return &v }

func TestRetriesTransientGetThenSucceeds(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if r.Header.Get("user-agent") != "Whydah/0.1" {
			t.Errorf("user-agent = %q", r.Header.Get("user-agent"))
		}
		if r.URL.RawQuery != "a=hello%20world&b=2" {
			t.Errorf("query = %q", r.URL.RawQuery)
		}
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()
	res, err := Request(context.Background(), server.URL, Options{
		Retries: intPtr(1),
		Query:   url.Values{"b": {"2"}, "a": {"hello world"}},
	})
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d", calls.Load())
	}
	data, ok := res.Data.(map[string]any)
	if !ok || data["ok"] != true {
		t.Fatalf("data = %#v", res.Data)
	}
}

func TestPostDoesNotRetryByDefault(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("boom"))
	}))
	defer server.Close()
	_, err := Request(context.Background(), server.URL, Options{Method: http.MethodPost, Body: map[string]any{"x": 1}})
	var httpErr *Error
	if !errors.As(err, &httpErr) {
		t.Fatalf("err = %v", err)
	}
	if httpErr.Code != "http_error" || httpErr.StatusCode != 500 || httpErr.Status != 502 || !httpErr.Transient {
		t.Fatalf("httpErr = %+v", httpErr)
	}
	if httpErr.BodyText != "boom" {
		t.Fatalf("body = %q", httpErr.BodyText)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d", calls.Load())
	}
}

func TestRateLimitedRetryAfter(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("retry-after", "0.05")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte(`"done"`))
	}))
	defer server.Close()
	res, err := Request(context.Background(), server.URL, Options{Expect: "json", Retries: intPtr(1)})
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	if res.Data != "done" || calls.Load() != 2 {
		t.Fatalf("data=%v calls=%d", res.Data, calls.Load())
	}
}

func TestRateLimitedWithoutRetryExposesRetryAfter(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("retry-after", "2")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte("slow down"))
	}))
	defer server.Close()
	_, err := Request(context.Background(), server.URL, Options{Retries: intPtr(0)})
	var httpErr *Error
	if !errors.As(err, &httpErr) {
		t.Fatalf("err = %v", err)
	}
	if httpErr.Code != "http_rate_limited" || httpErr.StatusCode != 429 || httpErr.Status != 502 {
		t.Fatalf("httpErr = %+v", httpErr)
	}
	if httpErr.RetryAfterMs == nil || *httpErr.RetryAfterMs != 2000 {
		t.Fatalf("retryAfter = %v", httpErr.RetryAfterMs)
	}
}

func TestTimeoutProducesHttpTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(300 * time.Millisecond):
			_, _ = w.Write([]byte(`{}`))
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	_, err := Request(context.Background(), server.URL, Options{Timeout: 40 * time.Millisecond, Retries: intPtr(0)})
	var httpErr *Error
	if !errors.As(err, &httpErr) {
		t.Fatalf("err = %v", err)
	}
	if httpErr.Code != "http_timeout" || httpErr.Status != 503 || !httpErr.Transient {
		t.Fatalf("httpErr = %+v", httpErr)
	}
}

func TestTextAndNonJSONResponses(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("not json"))
	}))
	defer server.Close()
	res, err := Request(context.Background(), server.URL, Options{})
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	if res.Data != "not json" || res.Text != "not json" {
		t.Fatalf("res = %+v", res)
	}
	textRes, err := Request(context.Background(), server.URL, Options{Expect: "text"})
	if err != nil || textRes.Data != "not json" {
		t.Fatalf("text res=%+v err=%v", textRes, err)
	}
}

func TestAssertURLAllowed(t *testing.T) {
	if _, err := AssertURLAllowed("https://example.com/a", false); err != nil {
		t.Fatalf("public url rejected: %v", err)
	}
	for _, raw := range []string{"http://localhost/x", "http://127.0.0.1/x", "http://192.168.1.2/x", "http://172.20.0.1/x", "http://foo.local/x"} {
		var httpErr *Error
		_, err := AssertURLAllowed(raw, false)
		if !errors.As(err, &httpErr) || httpErr.Code != "blocked_url" {
			t.Fatalf("%s: err = %v", raw, err)
		}
		if _, err := AssertURLAllowed(raw, true); err != nil {
			t.Fatalf("%s allowPrivate: %v", raw, err)
		}
	}
	if _, err := AssertURLAllowed("ftp://example.com", false); err == nil {
		t.Fatal("expected unsupported protocol error")
	}
	if _, err := AssertURLAllowed("http://172.15.0.1", false); err != nil {
		t.Fatalf("172.15 should be allowed: %v", err)
	}
}

func TestFormBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		if r.Header.Get("content-type") != "application/x-www-form-urlencoded" {
			t.Errorf("content-type = %q", r.Header.Get("content-type"))
		}
		if r.PostForm.Get("a") != "1" || r.PostForm.Get("b") != "two words" {
			t.Errorf("form = %v", r.PostForm)
		}
		_, _ = w.Write([]byte(`ok`))
	}))
	defer server.Close()
	_, err := Request(context.Background(), server.URL, Options{
		Method:   http.MethodPost,
		Body:     url.Values{"a": {"1"}, "b": {"two words"}},
		BodyType: "form",
		Expect:   "none",
	})
	if err != nil {
		t.Fatalf("request: %v", err)
	}
}
