package server

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// compressWriter defers headers until it knows whether a compressible
// response reaches the 1024-byte threshold used by @fastify/compress.
type compressWriter struct {
	w           http.ResponseWriter
	acceptGzip  bool
	status      int
	wroteHeader bool
	decided     bool
	gz          *gzip.Writer
	buf         bytes.Buffer
}

func newCompressWriter(w http.ResponseWriter, r *http.Request) *compressWriter {
	accept := false
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		token := strings.TrimSpace(strings.Split(part, ";")[0])
		if token == "gzip" || token == "*" {
			accept = true
		}
	}
	// Never buffer audio/image streams.
	return &compressWriter{w: w, acceptGzip: accept, status: http.StatusOK}
}

func (c *compressWriter) Header() http.Header { return c.w.Header() }

func (c *compressWriter) compressible() bool {
	if !c.acceptGzip {
		return false
	}
	if c.w.Header().Get("Content-Encoding") != "" {
		return false
	}
	ct := c.w.Header().Get("Content-Type")
	return strings.Contains(ct, "json") || strings.Contains(ct, "xml") ||
		strings.Contains(ct, "text/") || strings.Contains(ct, "javascript") || strings.Contains(ct, "css")
}

func (c *compressWriter) WriteHeader(status int) {
	if c.wroteHeader {
		return
	}
	c.status = status
	// Defer underlying header until decision/finish.
}

func (c *compressWriter) beginGzip() {
	c.decided = true
	c.wroteHeader = true
	h := c.w.Header()
	h.Set("Content-Encoding", "gzip")
	h.Del("Content-Length")
	h.Add("Vary", "Accept-Encoding")
	c.w.WriteHeader(c.status)
	c.gz = gzip.NewWriter(c.w)
	if c.buf.Len() > 0 {
		_, _ = c.gz.Write(c.buf.Bytes())
		c.buf.Reset()
	}
}

func (c *compressWriter) beginPlain() {
	c.decided = true
	c.wroteHeader = true
	c.w.WriteHeader(c.status)
	if c.buf.Len() > 0 {
		_, _ = c.w.Write(c.buf.Bytes())
		c.buf.Reset()
	}
}

func (c *compressWriter) Write(p []byte) (int, error) {
	if c.gz != nil {
		return c.gz.Write(p)
	}
	if c.decided {
		return c.w.Write(p)
	}
	c.buf.Write(p)
	if c.compressible() && c.buf.Len() >= 1024 {
		c.beginGzip()
		return len(p), nil
	}
	if c.buf.Len() > 4<<20 {
		c.beginPlain()
	}
	return len(p), nil
}

func (c *compressWriter) finish() {
	if c.gz != nil {
		_ = c.gz.Close()
		c.gz = nil
		return
	}
	if c.decided {
		return
	}
	if c.compressible() && c.buf.Len() >= 1024 {
		c.beginGzip()
		_ = c.gz.Close()
		c.gz = nil
		return
	}
	c.beginPlain()
}

// Flush implements http.Flusher by forcing a plain response.
func (c *compressWriter) Flush() {
	if c.gz != nil {
		_ = c.gz.Flush()
		return
	}
	if !c.decided {
		c.beginPlain()
	}
	if f, ok := c.w.(http.Flusher); ok {
		f.Flush()
	}
}

func findStaticDir() string {
	candidates := []string{
		filepath.Join("apps", "web", "dist"),
		"public",
		"/app/public",
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(filepath.Join(candidate, "index.html")); err == nil && !info.IsDir() {
			return candidate
		}
	}
	return ""
}

func (s *Server) serveStatic(w http.ResponseWriter, r *http.Request) bool {
	if s.staticDir == "" {
		return false
	}
	indexPath := filepath.Join(s.staticDir, "index.html")
	if _, err := os.Stat(indexPath); err != nil {
		return false
	}
	clean := filepath.Clean("/" + strings.TrimPrefix(r.URL.Path, "/"))
	full := filepath.Join(s.staticDir, clean)
	// Prevent escaping staticDir.
	root := filepath.Clean(s.staticDir)
	if full != root && !strings.HasPrefix(full, root+string(os.PathSeparator)) {
		http.NotFound(w, r)
		return true
	}
	info, err := os.Stat(full)
	if err == nil && !info.IsDir() {
		name := filepath.ToSlash(clean)
		switch {
		case strings.HasSuffix(name, "/index.html") || name == "/index.html":
			w.Header().Set("Cache-Control", "no-cache")
		case strings.Contains(name, "/assets/"):
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		default:
			w.Header().Set("Cache-Control", "public, max-age=86400")
		}
		http.ServeFile(w, r, full)
		return true
	}
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFile(w, r, indexPath)
	return true
}
