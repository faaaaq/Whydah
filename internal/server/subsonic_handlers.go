package server

import (
	"bytes"
	"context"
	"crypto/sha1"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/subsonic"
)

const subsonicAPIVersion = "1.16.1"

var onePixelPNG, _ = base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII=")

type subsonicError struct {
	code    int
	message string
	headers map[string]string
}

func (e *subsonicError) Error() string { return e.message }

type attr struct {
	k string
	v any
}

type elem struct {
	tag      string
	attrs    []attr
	children []kv
}

type kv struct {
	k string
	v any
}

func a(key string, value any) attr { return attr{key, value} }
func el(tag string, attrs []attr, children ...kv) elem {
	return elem{tag: tag, attrs: attrs, children: children}
}

func xmlEscape(value string) string {
	replacer := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\"", "&quot;", "'", "&apos;")
	return replacer.Replace(value)
}

func primitiveString(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case bool:
		if v {
			return "true"
		}
		return "false"
	case string:
		return v
	case float64:
		if v == float64(int64(v)) {
			return strconv.FormatInt(int64(v), 10)
		}
		return strconv.FormatFloat(v, 'f', -1, 64)
	case int64:
		return strconv.FormatInt(v, 10)
	case int:
		return strconv.Itoa(v)
	default:
		return fmt.Sprintf("%v", v)
	}
}

func attrsXML(attrs []attr) string {
	var b strings.Builder
	for _, attr := range attrs {
		if attr.v == nil {
			continue
		}
		b.WriteString(" ")
		b.WriteString(attr.k)
		b.WriteString(`="`)
		b.WriteString(xmlEscape(primitiveString(attr.v)))
		b.WriteString(`"`)
	}
	return b.String()
}

func toXML(name string, value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case elem:
		tag := v.tag
		if tag == "" {
			tag = name
		}
		if len(v.children) == 0 {
			return "<" + tag + attrsXML(v.attrs) + "/>"
		}
		var children strings.Builder
		for _, child := range v.children {
			children.WriteString(toXML(child.k, child.v))
		}
		return "<" + tag + attrsXML(v.attrs) + ">" + children.String() + "</" + tag + ">"
	case []elem:
		var b strings.Builder
		for _, item := range v {
			b.WriteString(toXML(name, item))
		}
		return b.String()
	case []kv:
		var b strings.Builder
		b.WriteString("<" + name + ">")
		for _, child := range v {
			b.WriteString(toXML(child.k, child.v))
		}
		b.WriteString("</" + name + ">")
		return b.String()
	case []any:
		var b strings.Builder
		for _, item := range v {
			b.WriteString(toXML(name, item))
		}
		return b.String()
	default:
		return "<" + name + ">" + xmlEscape(primitiveString(v)) + "</" + name + ">"
	}
}

func toJSONValue(value any) any {
	switch v := value.(type) {
	case nil:
		return nil
	case elem:
		out := map[string]any{}
		for _, attr := range v.attrs {
			if attr.v != nil {
				out[attr.k] = attr.v
			}
		}
		for _, child := range v.children {
			out[child.k] = toJSONValue(child.v)
		}
		return out
	case []elem:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = toJSONValue(item)
		}
		return out
	case []kv:
		out := map[string]any{}
		for _, child := range v {
			out[child.k] = toJSONValue(child.v)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = toJSONValue(item)
		}
		return out
	default:
		return v
	}
}

func (s *Server) subsonicVersion() string {
	if value := os.Getenv("WHYDAH_VERSION"); value != "" {
		return value
	}
	return s.version
}

func (s *Server) sendSubsonicEnvelope(w http.ResponseWriter, format string, payload []kv, errCode int, errMsg string, isErr bool) {
	w.Header().Set("Cache-Control", "no-store")
	if format == "json" {
		base := map[string]any{
			"status": "ok", "version": subsonicAPIVersion, "type": "Whydah",
			"serverVersion": s.subsonicVersion(), "openSubsonic": true,
		}
		if isErr {
			base["status"] = "failed"
			base["error"] = map[string]any{"code": errCode, "message": errMsg}
		} else if payload != nil {
			for _, child := range payload {
				base[child.k] = toJSONValue(child.v)
			}
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		writeJSON(w, http.StatusOK, map[string]any{"subsonic-response": base})
		return
	}
	var b strings.Builder
	status := "ok"
	if isErr {
		status = "failed"
	}
	b.WriteString(`<subsonic-response xmlns="http://subsonic.org/restapi" status="` + status + `" version="` + subsonicAPIVersion + `" type="Whydah" serverVersion="` + xmlEscape(s.subsonicVersion()) + `" openSubsonic="true">`)
	if isErr {
		b.WriteString(`<error code="` + strconv.Itoa(errCode) + `" message="` + xmlEscape(errMsg) + `"/>`)
	} else if payload != nil {
		for _, child := range payload {
			b.WriteString(toXML(child.k, child.v))
		}
	}
	b.WriteString("</subsonic-response>")
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(b.String()))
}

// --- parameter helpers ---

func subsonicParams(r *http.Request) map[string]any {
	out := map[string]any{}
	for key, values := range r.URL.Query() {
		if len(values) == 1 {
			out[key] = values[0]
		} else {
			arr := make([]any, len(values))
			for i, value := range values {
				arr[i] = value
			}
			out[key] = arr
		}
	}
	if r.Method == http.MethodPost && r.Body != nil {
		body, _ := decodeObject(r)
		for key, value := range body {
			out[key] = value
		}
	}
	return out
}

func paramString(params map[string]any, name string) string {
	value, ok := params[name]
	if !ok {
		return ""
	}
	switch v := value.(type) {
	case []any:
		if len(v) == 0 {
			return ""
		}
		return fmt.Sprintf("%v", v[0])
	case json.Number:
		return v.String()
	case string:
		return v
	case nil:
		return ""
	default:
		return fmt.Sprintf("%v", v)
	}
}

func paramPresent(params map[string]any, name string) bool {
	_, ok := params[name]
	return ok
}

func listParam(params map[string]any, name string) []string {
	value, ok := params[name]
	if !ok || value == nil {
		return nil
	}
	var raw []any
	switch v := value.(type) {
	case []any:
		raw = v
	default:
		raw = []any{v}
	}
	var out []string
	for _, item := range raw {
		for _, part := range strings.Split(fmt.Sprintf("%v", item), ",") {
			trimmed := strings.TrimSpace(part)
			if trimmed != "" {
				out = append(out, trimmed)
			}
		}
	}
	return out
}

func boolParam(params map[string]any, name string, fallback bool) bool {
	if !paramPresent(params, name) || paramString(params, name) == "" {
		return fallback
	}
	switch strings.ToLower(paramString(params, name)) {
	case "true", "1", "yes":
		return true
	default:
		return false
	}
}

func intParam(params map[string]any, name string, fallback, minValue, maxValue int) int {
	value, err := strconv.ParseFloat(paramString(params, name), 64)
	if err != nil {
		return fallback
	}
	parsed := int(value)
	if parsed < minValue {
		return minValue
	}
	if parsed > maxValue {
		return maxValue
	}
	return parsed
}

var subsonicIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{4,80}$`)

func parseSubsonicID(raw, expected string) (string, bool) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", false
	}
	rest := value
	lower := strings.ToLower(value)
	if strings.HasPrefix(lower, "ar") || strings.HasPrefix(lower, "al") || strings.HasPrefix(lower, "tr") {
		prefix := lower[:2]
		if expected != "" && prefix != expected {
			return "", false
		}
		rest = value[2:]
	}
	if !subsonicIDPattern.MatchString(rest) {
		return "", false
	}
	return rest, true
}

func requireSubsonicRole(user *subsonic.AuthUser, role string) error {
	if !user.HasRole(role) {
		return &subsonicError{code: 50, message: "The user is not authorized for this operation."}
	}
	return nil
}

func requireNamedUser(user *subsonic.AuthUser) error {
	if user.Legacy {
		return &subsonicError{code: 50, message: "This action requires a named music server account."}
	}
	return nil
}

func mapStateError(err error) error {
	var apiErr *apierr.Error
	if errors.As(err, &apiErr) {
		switch apiErr.Status {
		case http.StatusNotFound:
			return &subsonicError{code: 70, message: apiErr.Message}
		case http.StatusBadRequest:
			return &subsonicError{code: 10, message: apiErr.Message}
		case http.StatusUnauthorized, http.StatusForbidden:
			return &subsonicError{code: 50, message: apiErr.Message}
		default:
			return &subsonicError{code: 0, message: apiErr.Message}
		}
	}
	return err
}

func isoTime(ms int64) string {
	return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z")
}

func optInt64(value *int64) any {
	if value == nil {
		return nil
	}
	return *value
}

func songElem(song subsonic.Song, snap subsonic.Snapshot) elem {
	mark := snap.Marks[subsonic.MarkKey("song", song.FileID)]
	attrs := []attr{
		a("id", "tr"+song.FileID), a("parent", "al"+song.AlbumID), a("isDir", false),
		a("title", song.Title), a("album", song.Album), a("artist", song.Artist),
		a("track", song.Track), a("year", optInt64(song.Year)),
		a("coverArt", "al"+song.AlbumID), a("size", song.SizeBytes), a("contentType", song.ContentType),
		a("suffix", song.Suffix), a("duration", song.DurationSec), a("bitRate", song.Bitrate), a("path", song.Path),
		a("playCount", snap.SongPlayCount[song.FileID]),
	}
	if played, ok := snap.SongPlayed[song.FileID]; ok && played > 0 {
		attrs = append(attrs, a("played", isoTime(played)))
	}
	attrs = append(attrs, a("discNumber", song.Disc))
	if mark.StarredAt > 0 {
		attrs = append(attrs, a("starred", isoTime(mark.StarredAt)))
	}
	if mark.Rating > 0 {
		attrs = append(attrs, a("userRating", mark.Rating))
	}
	attrs = append(attrs,
		a("albumId", "al"+song.AlbumID), a("artistId", "ar"+song.ArtistID),
		a("type", "music"), a("mediaType", "song"),
	)
	return el("song", attrs)
}

func albumElem(album subsonic.Album, snap subsonic.Snapshot) elem {
	mark := snap.Marks[subsonic.MarkKey("album", album.AlbumID)]
	attrs := []attr{
		a("id", "al"+album.AlbumID), a("name", album.Name), a("artist", album.ArtistName),
		a("artistId", "ar"+album.ArtistID), a("coverArt", album.CoverArt), a("songCount", album.SongCount),
		a("duration", album.DurationSec), a("created", isoTime(album.Created)), a("year", optInt64(album.Year)),
		a("playCount", snap.AlbumPlayCount[album.AlbumID]),
	}
	if played, ok := snap.AlbumPlayed[album.AlbumID]; ok && played > 0 {
		attrs = append(attrs, a("played", isoTime(played)))
	}
	if mark.StarredAt > 0 {
		attrs = append(attrs, a("starred", isoTime(mark.StarredAt)))
	}
	if mark.Rating > 0 {
		attrs = append(attrs, a("userRating", mark.Rating))
	}
	return el("album", attrs)
}

func artistElem(artist subsonic.Artist, snap subsonic.Snapshot) elem {
	mark := snap.Marks[subsonic.MarkKey("artist", artist.ArtistID)]
	attrs := []attr{
		a("id", "ar"+artist.ArtistID), a("name", artist.Name), a("albumCount", artist.AlbumCount),
	}
	if mark.StarredAt > 0 {
		attrs = append(attrs, a("starred", isoTime(mark.StarredAt)))
	}
	if mark.Rating > 0 {
		attrs = append(attrs, a("userRating", mark.Rating))
	}
	return el("artist", attrs)
}

func songAttrsOf(e elem) []attr { return e.attrs }

func groupArtists(artists []subsonic.Artist, snap subsonic.Snapshot) []kv {
	groups := map[string][]elem{}
	var letters []string
	for _, artist := range artists {
		first := strings.ToUpper(strings.TrimSpace(artist.Name))
		letter := "#"
		if first != "" && first[0] >= 'A' && first[0] <= 'Z' {
			letter = string(first[0])
		}
		if _, ok := groups[letter]; !ok {
			letters = append(letters, letter)
		}
		groups[letter] = append(groups[letter], artistElem(artist, snap))
	}
	// Sort letters with # last, matching Node.
	for i := 0; i < len(letters); i++ {
		for j := i + 1; j < len(letters); j++ {
			a, b := letters[i], letters[j]
			shouldSwap := false
			if a == "#" && b != "#" {
				shouldSwap = true
			} else if a != "#" && b != "#" && a > b {
				shouldSwap = true
			}
			if shouldSwap {
				letters[i], letters[j] = letters[j], letters[i]
			}
		}
	}
	var out []kv
	for _, letter := range letters {
		out = append(out, kv{"index", el("index", []attr{a("name", letter)}, kv{"artist", groups[letter]})})
	}
	return out
}

var errSubsonicHandled = errors.New("subsonic handled")

func (s *Server) handleSubsonic(w http.ResponseWriter, r *http.Request) {
	params := subsonicParams(r)
	formatValue := strings.ToLower(paramString(params, "f"))
	if formatValue == "" {
		formatValue = strings.ToLower(paramString(params, "format"))
	}
	format := "xml"
	if formatValue == "json" {
		format = "json"
	}
	wildcard := strings.TrimPrefix(r.URL.Path, "/rest/")
	action := strings.ToLower(strings.TrimSuffix(wildcard, ".view"))
	// Node strips a trailing .view case-insensitively from the whole wildcard;
	// our suffix trim handles the common form.
	if strings.HasSuffix(strings.ToLower(wildcard), ".view") {
		action = strings.ToLower(wildcard[:len(wildcard)-5])
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			s.logger.Error("subsonic panic", "error", recovered, "action", action)
			s.sendSubsonicEnvelope(w, format, nil, 0, "An internal error occurred.", true)
		}
	}()
	if s.subsonicSvc == nil || s.modules == nil || !s.modules.IsEnabled("music-server") || !s.modules.IsEnabled("music") {
		s.sendSubsonicEnvelope(w, format, nil, 0, "The music server is disabled.", true)
		return
	}
	if action == "" || strings.Contains(action, "/") {
		s.sendSubsonicEnvelope(w, format, nil, 0, "Unknown Subsonic action.", true)
		return
	}
	u := paramString(params, "u")
	p, hasP := params["p"]
	pStr := ""
	if hasP {
		pStr = fmt.Sprintf("%v", p)
		if arr, ok := p.([]any); ok && len(arr) > 0 {
			pStr = fmt.Sprintf("%v", arr[0])
		}
	}
	tStr, hasT := params["t"]
	sStr, hasS := params["s"]
	tValue := ""
	if hasT {
		tValue = fmt.Sprintf("%v", tStr)
	}
	sValue := ""
	if hasS {
		sValue = fmt.Sprintf("%v", sStr)
	}
	if u == "" || (!hasP && !(hasT && hasS)) {
		s.sendSubsonicEnvelope(w, format, nil, 40, "Wrong username or password.", true)
		return
	}
	ip := s.clientIP(r)
	now := time.Now()
	s.subFailMu.Lock()
	bucket := s.subFailures[ip]
	if bucket != nil && bucket.resetAt.After(now) && bucket.count >= 60 {
		s.subFailMu.Unlock()
		s.sendSubsonicEnvelope(w, format, nil, 50, "Too many failed sign-in attempts. Wait a minute and try again.", true)
		return
	}
	if bucket != nil && !bucket.resetAt.After(now) {
		delete(s.subFailures, ip)
	}
	s.subFailMu.Unlock()

	user, err := s.subsonicSvc.Authenticate(r.Context(), u, pStr, tValue, sValue, hasP, hasT, hasS)
	if err != nil {
		s.logger.Error("subsonic auth failed", "error", err, "action", action)
		s.sendSubsonicEnvelope(w, format, nil, 0, "An internal error occurred.", true)
		return
	}
	if user == nil {
		s.subFailMu.Lock()
		entry := s.subFailures[ip]
		if entry == nil || !entry.resetAt.After(now) {
			s.subFailures[ip] = &rateEntry{count: 1, resetAt: now.Add(time.Minute)}
		} else {
			entry.count++
		}
		s.subFailMu.Unlock()
		s.sendSubsonicEnvelope(w, format, nil, 40, "Wrong username or password.", true)
		return
	}
	client := paramString(params, "c")
	if len(client) > 200 {
		client = client[:200]
	}
	snap, err := s.subsonicSvc.State().Snapshot(r.Context(), user.ID)
	if err != nil {
		s.logger.Error("subsonic snapshot failed", "error", err, "action", action)
		s.sendSubsonicEnvelope(w, format, nil, 0, "An internal error occurred.", true)
		return
	}
	payload, err := s.subsonicDispatch(w, r, action, params, user, snap, client)
	if err != nil {
		if errors.Is(err, errSubsonicHandled) {
			return
		}
		var subErr *subsonicError
		if errors.As(err, &subErr) {
			for key, value := range subErr.headers {
				w.Header().Set(key, value)
			}
			s.sendSubsonicEnvelope(w, format, nil, subErr.code, subErr.message, true)
			return
		}
		var apiErr *apierr.Error
		if errors.As(err, &apiErr) {
			code := 0
			switch apiErr.Status {
			case http.StatusNotFound:
				code = 70
			case http.StatusBadRequest:
				code = 10
			case http.StatusForbidden:
				code = 50
			}
			s.sendSubsonicEnvelope(w, format, nil, code, apiErr.Message, true)
			return
		}
		s.logger.Error("subsonic action failed", "error", err, "action", action)
		s.sendSubsonicEnvelope(w, format, nil, 0, "An internal error occurred.", true)
		return
	}
	if payload == nil {
		payload = []kv{}
	}
	s.sendSubsonicEnvelope(w, format, payload, 0, "", false)
}

func (s *Server) subsonicDispatch(w http.ResponseWriter, r *http.Request, action string, params map[string]any, user *subsonic.AuthUser, snap subsonic.Snapshot, client string) ([]kv, error) {
	ctx := r.Context()
	data := s.subsonicSvc.Data()
	state := s.subsonicSvc.State()
	switch action {
	case "ping":
		return []kv{}, nil
	case "getlicense":
		return []kv{{"license", el("license", []attr{a("valid", true)})}}, nil
	case "getmusicfolders":
		folder := el("musicFolder", []attr{a("id", 1), a("name", "Music")})
		return []kv{{"musicFolders", []kv{{"musicFolder", []elem{folder}}}}}, nil
	case "getopensubsonicextensions":
		ext := func(name string) elem {
			return el("openSubsonicExtension", []attr{a("name", name)}, kv{"version", []any{1}})
		}
		_ = ext
		// Node serializes plain objects {name, versions:[1]}; reproduce via kv payloads.
		mk := func(name string) []kv { return []kv{{"name", name}, {"versions", []any{1}}} }
		return []kv{{"openSubsonicExtensions", []any{mk("transcodeOffset"), mk("topSongsByArtistId"), mk("indexBasedQueue")}}}, nil
	case "getscanstatus":
		count, err := data.PlayableSongCount(ctx)
		if err != nil {
			return nil, err
		}
		return []kv{{"scanStatus", el("scanStatus", []attr{a("scanning", false), a("count", count)})}}, nil
	case "startscan":
		if err := requireSubsonicRole(user, "settingsRole"); err != nil {
			return nil, err
		}
		count, err := data.PlayableSongCount(ctx)
		if err != nil {
			return nil, err
		}
		return []kv{{"scanStatus", el("scanStatus", []attr{a("scanning", false), a("count", count)})}}, nil
	case "getartists":
		artists, err := data.ListArtists(ctx, "", 5000, 0)
		if err != nil {
			return nil, err
		}
		groups := groupArtists(artists, snap)
		indexElems := make([]elem, 0, len(groups))
		for _, group := range groups {
			indexElems = append(indexElems, group.v.(elem))
		}
		return []kv{{"artists", []kv{{"ignoredArticles", "The"}, {"index", indexElems}}}}, nil
	case "getindexes":
		artists, err := data.ListArtists(ctx, "", 5000, 0)
		if err != nil {
			return nil, err
		}
		groups := groupArtists(artists, snap)
		indexElems := make([]elem, 0, len(groups))
		for _, group := range groups {
			indexElems = append(indexElems, group.v.(elem))
		}
		return []kv{{"indexes", []kv{{"lastModified", isoTime(time.Now().UnixMilli())}, {"ignoredArticles", "The"}, {"index", indexElems}}}}, nil
	case "getartist":
		artistID, ok := parseSubsonicID(paramString(params, "id"), "ar")
		if !ok {
			return nil, &subsonicError{code: 0, message: "A valid artist ID is required."}
		}
		artist, albums, err := data.GetArtist(ctx, artistID)
		if err != nil {
			return nil, err
		}
		if artist == nil {
			return nil, &subsonicError{code: 70, message: "Artist not found."}
		}
		albumElems := make([]elem, len(albums))
		for i, album := range albums {
			albumElems[i] = albumElem(album, snap)
		}
		base := artistElem(*artist, snap)
		return []kv{{"artist", el("artist", base.attrs, kv{"album", albumElems})}}, nil
	case "getmusicdirectory":
		rawID := paramString(params, "id")
		if rawID == "1" || strings.EqualFold(rawID, "root") {
			artists, err := data.ListArtists(ctx, "", 5000, 0)
			if err != nil {
				return nil, err
			}
			children := make([]elem, len(artists))
			for i, artist := range artists {
				mark := snap.Marks[subsonic.MarkKey("artist", artist.ArtistID)]
				attrs := []attr{a("id", "ar"+artist.ArtistID), a("parent", 1), a("isDir", true), a("title", artist.Name), a("albumCount", artist.AlbumCount)}
				if mark.StarredAt > 0 {
					attrs = append(attrs, a("starred", isoTime(mark.StarredAt)))
				}
				if mark.Rating > 0 {
					attrs = append(attrs, a("userRating", mark.Rating))
				}
				children[i] = el("child", attrs)
			}
			return []kv{{"directory", el("directory", []attr{a("id", 1), a("name", "Music"), a("childCount", len(artists))}, kv{"child", children})}}, nil
		}
		if artistID, ok := parseSubsonicID(rawID, "ar"); ok {
			artist, albums, err := data.GetArtist(ctx, artistID)
			if err != nil {
				return nil, err
			}
			if artist == nil {
				return nil, &subsonicError{code: 70, message: "Directory not found."}
			}
			children := make([]elem, len(albums))
			for i, album := range albums {
				attrs := albumElem(album, snap).attrs
				attrs = append([]attr{a("parent", "ar"+artist.ArtistID), a("isDir", true), a("title", album.Name)}, attrs...)
				// Remove duplicate name attr (keep album name via title); drop name key.
				filtered := attrs[:0]
				for _, at := range attrs {
					if at.k != "name" {
						filtered = append(filtered, at)
					}
				}
				children[i] = el("child", filtered, kv{"album", []elem{}})
				children[i].children = nil
			}
			return []kv{{"directory", el("directory", []attr{a("id", "ar"+artist.ArtistID), a("name", artist.Name), a("parent", 1)}, kv{"child", children})}}, nil
		}
		if albumID, ok := parseSubsonicID(rawID, "al"); ok {
			albums, err := data.GetAlbumsByIDs(ctx, []string{albumID})
			if err != nil {
				return nil, err
			}
			if len(albums) == 0 {
				return nil, &subsonicError{code: 70, message: "Directory not found."}
			}
			songs, err := data.ListAlbumSongs(ctx, albumID)
			if err != nil {
				return nil, err
			}
			children := make([]elem, len(songs))
			for i, song := range songs {
				children[i] = el("child", songAttrsOf(songElem(song, snap)))
			}
			return []kv{{"directory", el("directory", []attr{a("id", "al"+albumID), a("name", albums[0].Name), a("parent", "ar"+albums[0].ArtistID), a("playCount", snap.AlbumPlayCount[albumID])}, kv{"child", children})}}, nil
		}
		return nil, &subsonicError{code: 0, message: "A valid directory ID is required."}
	case "getalbum":
		albumID, ok := parseSubsonicID(paramString(params, "id"), "al")
		if !ok {
			return nil, &subsonicError{code: 0, message: "A valid album ID is required."}
		}
		albums, err := data.GetAlbumsByIDs(ctx, []string{albumID})
		if err != nil {
			return nil, err
		}
		if len(albums) == 0 {
			return nil, &subsonicError{code: 70, message: "Album not found."}
		}
		songs, err := data.ListAlbumSongs(ctx, albumID)
		if err != nil {
			return nil, err
		}
		var duration int64
		songElems := make([]elem, len(songs))
		for i, song := range songs {
			duration += song.DurationSec
			songElems[i] = songElem(song, snap)
		}
		attrs := albumElem(albums[0], snap).attrs
		// Replace songCount/duration values.
		for i := range attrs {
			if attrs[i].k == "songCount" {
				attrs[i].v = int64(len(songs))
			}
			if attrs[i].k == "duration" {
				attrs[i].v = duration
			}
		}
		return []kv{{"album", el("album", attrs, kv{"song", songElems})}}, nil
	case "getalbumlist", "getalbumlist2":
		typ := paramString(params, "type")
		if typ == "" {
			typ = "alphabeticalByName"
		}
		size := intParam(params, "size", 50, 1, 500)
		offset := intParam(params, "offset", 0, 0, 1000000)
		var albums []subsonic.Album
		if typ == "starred" || typ == "highest" || typ == "frequent" || typ == "recent" {
			ids, err := state.StatefulAlbumIDs(ctx, user.ID, typ, size, offset)
			if err != nil {
				return nil, err
			}
			if len(ids) > 0 {
				albums, err = data.GetAlbumsByIDs(ctx, ids)
				if err != nil {
					return nil, err
				}
			}
		} else {
			sort := typ
			switch sort {
			case "newest", "byYear", "alphabeticalByName", "alphabeticalByArtist", "random":
			default:
				sort = "alphabeticalByName"
			}
			items, _, err := data.ListAlbums(ctx, "", sort, size, offset)
			if err != nil {
				return nil, err
			}
			albums = items
		}
		elems := make([]elem, len(albums))
		for i, album := range albums {
			elems[i] = albumElem(album, snap)
		}
		key := "albumList"
		if action == "getalbumlist2" {
			key = "albumList2"
		}
		return []kv{{key, []kv{{"album", elems}}}}, nil
	case "getartistinfo", "getartistinfo2":
		artistID, ok := parseSubsonicID(paramString(params, "id"), "ar")
		if !ok {
			return nil, &subsonicError{code: 0, message: "A valid artist ID is required."}
		}
		var name, overview, mbid sql.NullString
		err := s.db.QueryRow(ctx, `SELECT name, overview, musicbrainz_id FROM music_artists WHERE id = ?`, artistID).Scan(&name, &overview, &mbid)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, &subsonicError{code: 70, message: "Artist not found."}
		}
		if err != nil {
			return nil, err
		}
		key := "artistInfo"
		if action == "getartistinfo2" {
			key = "artistInfo2"
		}
		var mbidValue any
		if mbid.Valid && mbid.String != "" && !strings.HasPrefix(mbid.String, "local-") {
			mbidValue = mbid.String
		}
		return []kv{{key, []kv{{"biography", overview.String}, {"musicBrainzId", mbidValue}, {"similarArtist", []any{}}}}}, nil
	case "getalbuminfo", "getalbuminfo2":
		albumID, ok := parseSubsonicID(paramString(params, "id"), "al")
		if !ok {
			return nil, &subsonicError{code: 0, message: "A valid album ID is required."}
		}
		var title, mbid, cover sql.NullString
		err := s.db.QueryRow(ctx, `SELECT title, musicbrainz_id, cover_url FROM music_albums WHERE id = ?`, albumID).Scan(&title, &mbid, &cover)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, &subsonicError{code: 70, message: "Album not found."}
		}
		if err != nil {
			return nil, err
		}
		key := "albumInfo"
		if action == "getalbuminfo2" {
			key = "albumInfo2"
		}
		var mbidValue, coverValue any
		if mbid.Valid && mbid.String != "" && !strings.HasPrefix(mbid.String, "local-") {
			mbidValue = mbid.String
		}
		if cover.Valid && cover.String != "" {
			coverValue = cover.String
		}
		return []kv{{key, []kv{{"notes", ""}, {"musicBrainzId", mbidValue}, {"imageUrl", coverValue}}}}, nil
	case "getgenres":
		return []kv{{"genres", []kv{{"genre", []any{}}}}}, nil
	case "getsong":
		fileID, ok := parseSubsonicID(paramString(params, "id"), "tr")
		if !ok {
			return nil, &subsonicError{code: 0, message: "A valid song ID is required."}
		}
		song, err := data.GetSongByFileID(ctx, fileID)
		if err != nil {
			return nil, err
		}
		if song == nil {
			return nil, &subsonicError{code: 70, message: "Song not found."}
		}
		return []kv{{"song", songElem(*song, snap)}}, nil
	case "search", "search2", "search3":
		query := strings.TrimSpace(paramString(params, "query"))
		if query == "" {
			return nil, &subsonicError{code: 0, message: "A search query is required."}
		}
		songCount := intParam(params, "songCount", 50, 0, 500)
		albumCount := intParam(params, "albumCount", 20, 0, 200)
		artistCount := intParam(params, "artistCount", 20, 0, 200)
		artists, albums, songs, err := data.Search(ctx, query, songCount, albumCount, artistCount)
		if err != nil {
			return nil, err
		}
		artistElems := make([]elem, len(artists))
		for i, artist := range artists {
			artistElems[i] = artistElem(artist, snap)
		}
		albumElems := make([]elem, len(albums))
		for i, album := range albums {
			albumElems[i] = albumElem(album, snap)
		}
		songElems := make([]elem, len(songs))
		for i, song := range songs {
			songElems[i] = songElem(song, snap)
		}
		key := "searchResult2"
		if action == "search3" {
			key = "searchResult3"
		}
		if action == "search" {
			key = "searchResult2"
		}
		return []kv{{key, []kv{{"artist", artistElems}, {"album", albumElems}, {"song", songElems}}}}, nil
	case "getrandomsongs":
		size := intParam(params, "size", 50, 1, 500)
		songs, _, err := data.ListSongs(ctx, "", "", "", size, 0, true)
		if err != nil {
			return nil, err
		}
		elems := make([]elem, len(songs))
		for i, song := range songs {
			elems[i] = songElem(song, snap)
		}
		return []kv{{"randomSongs", []kv{{"song", elems}}}}, nil
	case "gettopsongs":
		count := intParam(params, "count", 50, 1, 500)
		artistID, _ := parseSubsonicID(paramString(params, "id"), "ar")
		artistName := ""
		if paramPresent(params, "artist") {
			artistName = paramString(params, "artist")
		}
		if artistID == "" && artistName == "" {
			return []kv{{"topSongs", []kv{{"song", []elem{}}}}}, nil
		}
		songs, err := data.TopSongs(ctx, artistID, artistName, count)
		if err != nil {
			return nil, err
		}
		elems := make([]elem, len(songs))
		for i, song := range songs {
			elems[i] = songElem(song, snap)
		}
		return []kv{{"topSongs", []kv{{"song", elems}}}}, nil
	case "getsongs":
		size := intParam(params, "size", 500, 1, 500)
		offset := intParam(params, "offset", 0, 0, 1000000)
		songs, _, err := data.ListSongs(ctx, "", "", "", size, offset, false)
		if err != nil {
			return nil, err
		}
		elems := make([]elem, len(songs))
		for i, song := range songs {
			elems[i] = songElem(song, snap)
		}
		return []kv{{"songs", []kv{{"song", elems}}}}, nil
	case "getsongsbygenre":
		return []kv{{"songsByGenre", []kv{{"song", []any{}}}}}, nil
	case "getsimilarsongs":
		return []kv{{"similarSongs", []kv{{"song", []any{}}}}}, nil
	case "getsimilarsongs2":
		return []kv{{"similarSongs2", []kv{{"song", []any{}}}}}, nil
	case "getsonicsimilartracks":
		return []kv{{"sonicSimilarTracks", []any{}}}, nil
	case "getlyrics":
		return []kv{{"lyrics", []kv{}}}, nil
	case "getlyricsbysongid":
		return []kv{{"lyricsList", []kv{{"structuredLyrics", []any{}}}}}, nil
	case "stream":
		return nil, s.handleSubsonicStream(w, r, user, params, false)
	case "download":
		return nil, s.handleSubsonicStream(w, r, user, params, true)
	case "getcoverart":
		if err := requireSubsonicRole(user, "coverArtRole"); err != nil {
			return nil, err
		}
		albumID, ok := parseSubsonicID(paramString(params, "id"), "al")
		if !ok {
			return nil, &subsonicError{code: 0, message: "A valid cover ID is required."}
		}
		payload, err := s.getAlbumCover(ctx, albumID)
		if err != nil {
			return nil, err
		}
		if payload == nil {
			return nil, &subsonicError{code: 70, message: "Cover art not found."}
		}
		w.Header().Set("Content-Type", detectImage(payload))
		w.Header().Set("Cache-Control", "private, max-age=86400")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
		return nil, errSubsonicHandled
	case "getavatar":
		if err := requireSubsonicRole(user, "coverArtRole"); err != nil {
			return nil, err
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(onePixelPNG)
		return nil, errSubsonicHandled
	case "getshares":
		if err := requireSubsonicRole(user, "shareRole"); err != nil {
			return nil, err
		}
		return []kv{{"shares", []kv{}}}, nil
	case "getpodcasts", "getnewestpodcasts":
		return []kv{{"podcasts", []kv{{"channel", []any{}}}}}, nil
	case "getinternetradiostations":
		return []kv{{"internetRadioStations", []kv{{"internetRadioStation", []any{}}}}}, nil
	case "getchatmessages":
		return []kv{{"chatMessages", []kv{}}}, nil
	case "getvideos":
		return []kv{{"videos", []kv{}}}, nil
	case "getbookmarks":
		return []kv{{"bookmarks", []kv{}}}, nil
	case "getplaylists":
		if err := requireSubsonicRole(user, "playlistRole"); err != nil {
			return nil, err
		}
		playlists, err := state.ListPlaylists(ctx, user.ID)
		if err != nil {
			return nil, err
		}
		elems := make([]elem, len(playlists))
		for i, playlist := range playlists {
			elems[i] = el("playlist", []attr{
				a("id", playlist.ID), a("name", playlist.Name), a("comment", playlist.Comment),
				a("owner", playlist.Owner), a("public", playlist.Public), a("songCount", playlist.SongCount),
				a("duration", playlist.DurationSec), a("created", isoTime(playlist.Created)), a("changed", isoTime(playlist.Changed)),
			})
		}
		return []kv{{"playlists", []kv{{"playlist", elems}}}}, nil
	case "getplaylist":
		if err := requireSubsonicRole(user, "playlistRole"); err != nil {
			return nil, err
		}
		id := strings.TrimSpace(paramString(params, "id"))
		if id == "" {
			return nil, &subsonicError{code: 10, message: "A playlist ID is required."}
		}
		return s.playlistResponse(ctx, user, snap, id)
	case "createplaylist":
		if err := requireSubsonicRole(user, "playlistRole"); err != nil {
			return nil, err
		}
		if err := requireNamedUser(user); err != nil {
			return nil, err
		}
		playlistID := paramString(params, "playlistId")
		songIDs := parseSongIDs(listParam(params, "songId"))
		if playlistID != "" {
			var patch subsonic.PlaylistPatch
			if paramPresent(params, "name") {
				value := paramString(params, "name")
				patch.Name = &value
			}
			if paramPresent(params, "comment") {
				value := paramString(params, "comment")
				patch.Comment = &value
			}
			if paramPresent(params, "public") {
				value := boolParam(params, "public", false)
				patch.Public = &value
			}
			if paramPresent(params, "songId") {
				patch.ReplaceFileIDs = songIDs
				patch.ReplaceProvided = true
			}
			playlist, _, err := state.UpdatePlaylist(ctx, user.ID, playlistID, patch)
			if err != nil {
				return nil, mapStateError(err)
			}
			return s.playlistResponse(ctx, user, snap, playlist.ID)
		}
		if paramPresent(params, "songIdToAdd") || paramPresent(params, "songIdToRemove") || paramPresent(params, "songIndexToRemove") {
			return nil, &subsonicError{code: 10, message: "Creation does not accept add/remove parameters."}
		}
		name := strings.TrimSpace(paramString(params, "name"))
		if name == "" {
			return nil, &subsonicError{code: 10, message: "Playlist name is required."}
		}
		comment := ""
		if paramPresent(params, "comment") {
			comment = paramString(params, "comment")
		}
		created, _, err := state.CreatePlaylist(ctx, user.ID, name, comment, boolParam(params, "public", false), songIDs)
		if err != nil {
			return nil, mapStateError(err)
		}
		return s.playlistResponse(ctx, user, snap, created.ID)
	case "updateplaylist":
		if err := requireSubsonicRole(user, "playlistRole"); err != nil {
			return nil, err
		}
		if err := requireNamedUser(user); err != nil {
			return nil, err
		}
		id := strings.TrimSpace(paramString(params, "playlistId"))
		if id == "" {
			id = strings.TrimSpace(paramString(params, "id"))
		}
		if id == "" {
			return nil, &subsonicError{code: 10, message: "A playlist ID is required."}
		}
		var patch subsonic.PlaylistPatch
		if paramPresent(params, "name") {
			value := paramString(params, "name")
			patch.Name = &value
		}
		if paramPresent(params, "comment") {
			value := paramString(params, "comment")
			patch.Comment = &value
		}
		if paramPresent(params, "public") {
			value := boolParam(params, "public", false)
			patch.Public = &value
		}
		patch.AddFileIDs = parseSongIDs(listParam(params, "songIdToAdd"))
		patch.RemoveFileIDs = parseSongIDs(listParam(params, "songIdToRemove"))
		for _, raw := range listParam(params, "songIndexToRemove") {
			idx, err := strconv.Atoi(raw)
			if err != nil {
				idx = 0
			}
			patch.RemoveIndices = append(patch.RemoveIndices, idx)
		}
		if _, _, err := state.UpdatePlaylist(ctx, user.ID, id, patch); err != nil {
			return nil, mapStateError(err)
		}
		return []kv{}, nil
	case "deleteplaylist":
		if err := requireSubsonicRole(user, "playlistRole"); err != nil {
			return nil, err
		}
		if err := requireNamedUser(user); err != nil {
			return nil, err
		}
		id := strings.TrimSpace(paramString(params, "id"))
		if id == "" {
			return nil, &subsonicError{code: 10, message: "A playlist ID is required."}
		}
		if err := state.DeletePlaylist(ctx, user.ID, id); err != nil {
			return nil, mapStateError(err)
		}
		return []kv{}, nil
	case "getplayqueue", "getplayqueuebyindex":
		queue, err := state.GetQueue(ctx, user.ID)
		if err != nil {
			return nil, err
		}
		entries := []elem{}
		for _, fid := range queue.Entries {
			song, err := data.GetSongByFileID(ctx, fid)
			if err != nil {
				return nil, err
			}
			if song != nil {
				entries = append(entries, songElem(*song, snap))
			}
		}
		byIndex := action == "getplayqueuebyindex"
		attrs := []attr{a("changed", isoTime(queue.ChangedAt)), a("changedBy", queue.ChangedBy)}
		if len(queue.Entries) > 0 {
			attrs = append(attrs, a("position", queue.PositionMs), a("username", user.Username))
			if byIndex {
				attrs = append(attrs, a("currentIndex", queue.CurrentIndex))
			} else if queue.CurrentIndex >= 0 && int(queue.CurrentIndex) < len(queue.Entries) {
				attrs = append(attrs, a("current", "tr"+queue.Entries[queue.CurrentIndex]))
			}
		}
		key := "playQueue"
		tag := "playQueue"
		if byIndex {
			key = "playQueueByIndex"
			tag = "playQueueByIndex"
		}
		return []kv{{key, el(tag, attrs, kv{"entry", entries})}}, nil
	case "saveplayqueue", "saveplayqueuebyindex":
		if err := requireNamedUser(user); err != nil {
			return nil, err
		}
		ids := parseSongIDs(listParam(params, "id"))
		if len(ids) == 0 {
			return nil, &subsonicError{code: 10, message: "At least one song ID is required."}
		}
		positionValue, _ := strconv.ParseFloat(paramString(params, "position"), 64)
		if paramPresent(params, "position") && (positionValue < 0) {
			return nil, &subsonicError{code: 10, message: "Position must be non-negative."}
		}
		currentIndex := -1
		if action == "saveplayqueuebyindex" {
			rawIndex := paramString(params, "currentIndex")
			if rawIndex == "" {
				rawIndex = paramString(params, "index")
			}
			if rawIndex != "" {
				parsed, err := strconv.Atoi(rawIndex)
				if err != nil || parsed < 0 || parsed >= len(ids) {
					return nil, &subsonicError{code: 10, message: "currentIndex is out of range."}
				}
				currentIndex = parsed
			}
		} else if paramPresent(params, "current") {
			currentID, ok := parseSubsonicID(paramString(params, "current"), "tr")
			found := -1
			if ok {
				for i, fid := range ids {
					if fid == currentID {
						found = i
						break
					}
				}
			}
			if found < 0 {
				return nil, &subsonicError{code: 10, message: "The current song must be part of the queue."}
			}
			currentIndex = found
		}
		if err := state.SaveQueue(ctx, user.ID, ids, currentIndex, int64(positionValue), client); err != nil {
			return nil, mapStateError(err)
		}
		return []kv{}, nil
	case "getnowplaying":
		entries, err := state.ListNowPlaying(ctx)
		if err != nil {
			return nil, err
		}
		out := []elem{}
		for _, entry := range entries {
			song, err := data.GetSongByFileID(ctx, entry.FileID)
			if err != nil {
				return nil, err
			}
			if song == nil {
				continue
			}
			attrs := append([]attr{}, songElem(*song, snap).attrs...)
			minutes := int64((time.Now().UnixMilli() - entry.StartedAt) / 60000)
			if minutes < 0 {
				minutes = 0
			}
			attrs = append(attrs, a("username", entry.Username), a("minutesAgo", minutes))
			out = append(out, el("entry", attrs))
		}
		return []kv{{"nowPlaying", []kv{{"entry", out}}}}, nil
	case "getstarred", "getstarred2":
		var songIDs, albumIDs, artistIDs []string
		for _, mark := range snap.Marks {
			if mark.StarredAt == 0 {
				continue
			}
			switch mark.Kind {
			case "song":
				songIDs = append(songIDs, mark.ObjectID)
			case "album":
				albumIDs = append(albumIDs, mark.ObjectID)
			default:
				artistIDs = append(artistIDs, mark.ObjectID)
			}
		}
		songs := []elem{}
		for _, fid := range songIDs {
			song, err := data.GetSongByFileID(ctx, fid)
			if err != nil {
				return nil, err
			}
			if song != nil {
				songs = append(songs, songElem(*song, snap))
			}
		}
		albums, err := data.GetAlbumsByIDs(ctx, albumIDs)
		if err != nil {
			return nil, err
		}
		albumElems := make([]elem, len(albums))
		for i, album := range albums {
			albumElems[i] = albumElem(album, snap)
		}
		artists, err := data.GetArtistsByIDs(ctx, artistIDs)
		if err != nil {
			return nil, err
		}
		artistElems := make([]elem, len(artists))
		for i, artist := range artists {
			artistElems[i] = artistElem(artist, snap)
		}
		key := "starred"
		if action == "getstarred2" {
			key = "starred2"
		}
		return []kv{{key, []kv{{"artist", artistElems}, {"album", albumElems}, {"song", songs}}}}, nil
	case "star", "unstar":
		if err := requireNamedUser(user); err != nil {
			return nil, err
		}
		type target struct {
			kind string
			id   string
		}
		var targets []target
		seen := map[string]bool{}
		add := func(kind, rawID string) {
			if id, ok := parseSubsonicID(rawID, kindPrefix(kind)); ok {
				key := kind + ":" + id
				if !seen[key] {
					seen[key] = true
					targets = append(targets, target{kind, id})
				}
			}
		}
		for _, raw := range listParam(params, "id") {
			lower := strings.ToLower(raw)
			switch {
			case strings.HasPrefix(lower, "al"):
				add("album", raw)
			case strings.HasPrefix(lower, "ar"):
				add("artist", raw)
			default:
				add("song", raw)
			}
		}
		for _, raw := range listParam(params, "songId") {
			add("song", raw)
		}
		for _, raw := range listParam(params, "albumId") {
			add("album", raw)
		}
		for _, raw := range listParam(params, "artistId") {
			add("artist", raw)
		}
		if len(targets) == 0 || len(targets) > 500 {
			return nil, &subsonicError{code: 10, message: "Provide between 1 and 500 items."}
		}
		converted := make([]struct {
			Kind     string
			ObjectID string
		}, len(targets))
		for i, t := range targets {
			converted[i].Kind = t.kind
			converted[i].ObjectID = t.id
		}
		if err := state.SetStarredBatch(ctx, user.ID, converted, action == "star"); err != nil {
			return nil, mapStateError(err)
		}
		return []kv{}, nil
	case "setrating":
		if err := requireNamedUser(user); err != nil {
			return nil, err
		}
		rawID := paramString(params, "id")
		if rawID == "" || strings.Contains(rawID, ",") {
			return nil, &subsonicError{code: 10, message: "Provide exactly one item id."}
		}
		kind := "song"
		prefix := "tr"
		lower := strings.ToLower(rawID)
		if strings.HasPrefix(lower, "al") {
			kind, prefix = "album", "al"
		} else if strings.HasPrefix(lower, "ar") {
			kind, prefix = "artist", "ar"
		}
		objectID, ok := parseSubsonicID(rawID, prefix)
		if !ok {
			return nil, &subsonicError{code: 10, message: "A valid item id is required."}
		}
		if !paramPresent(params, "rating") {
			return nil, &subsonicError{code: 10, message: "A rating is required."}
		}
		ratingValue, err := strconv.ParseFloat(paramString(params, "rating"), 64)
		if err != nil {
			ratingValue = 0
		}
		if ratingValue != float64(int(ratingValue)) {
			return nil, mapStateError(apierr.New("subsonic_parameter", "Rating must be between 0 and 5.", http.StatusBadRequest, nil))
		}
		if err := state.SetRating(ctx, user.ID, kind, objectID, int(ratingValue)); err != nil {
			return nil, mapStateError(err)
		}
		return []kv{}, nil
	case "scrobble":
		if err := requireNamedUser(user); err != nil {
			return nil, err
		}
		if !user.ScrobblingEnabled {
			return nil, &subsonicError{code: 50, message: "Scrobbling is disabled for this account."}
		}
		ids := parseSongIDs(listParam(params, "id"))
		if len(ids) == 0 || len(ids) > 500 {
			return nil, &subsonicError{code: 10, message: "Provide between 1 and 500 song IDs."}
		}
		times := listParam(params, "time")
		if len(times) > 0 && len(times) != len(ids) {
			return nil, &subsonicError{code: 10, message: "Provide one time value per song ID."}
		}
		submission := boolParam(params, "submission", true)
		items := make([]subsonic.ScrobbleItem, len(ids))
		for i, fid := range ids {
			var ms int64
			if i < len(times) && times[i] != "" {
				value, err := strconv.ParseFloat(times[i], 64)
				if err != nil || value == 0 {
					ms = time.Now().UnixMilli()
				} else if value > 100_000_000_000 {
					ms = int64(value)
				} else {
					ms = int64(value * 1000)
				}
			} else {
				ms = time.Now().UnixMilli()
			}
			items[i] = subsonic.ScrobbleItem{FileID: fid, PlayedAtMs: ms}
		}
		if err := state.ScrobbleBatch(ctx, user.ID, items, submission, client); err != nil {
			return nil, mapStateError(err)
		}
		return []kv{}, nil
	case "getuser":
		return []kv{{"user", el("user", []attr{
			a("username", user.Username), a("scrobblingEnabled", user.ScrobblingEnabled),
			a("adminRole", user.AdminRole), a("settingsRole", user.SettingsRole),
			a("downloadRole", user.DownloadRole), a("uploadRole", user.UploadRole),
			a("playlistRole", user.PlaylistRole), a("coverArtRole", user.CoverArtRole),
			a("shareRole", user.ShareRole), a("folder", "1"),
		})}}, nil
	default:
		return nil, &subsonicError{code: 0, message: "This Subsonic action is not implemented."}
	}
}

func kindPrefix(kind string) string {
	switch kind {
	case "album":
		return "al"
	case "artist":
		return "ar"
	default:
		return "tr"
	}
}

func parseSongIDs(raw []string) []string {
	var out []string
	for _, value := range raw {
		if id, ok := parseSubsonicID(value, "tr"); ok {
			out = append(out, id)
		}
	}
	return out
}

func (s *Server) playlistResponse(ctx context.Context, user *subsonic.AuthUser, snap subsonic.Snapshot, playlistID string) ([]kv, error) {
	playlist, fileIDs, err := s.subsonicSvc.State().GetPlaylist(ctx, user.ID, playlistID)
	if err != nil {
		return nil, mapStateError(err)
	}
	if playlist == nil {
		return nil, &subsonicError{code: 70, message: "Playlist not found."}
	}
	data := s.subsonicSvc.Data()
	songs := []elem{}
	var duration int64
	for _, fid := range fileIDs {
		song, err := data.GetSongByFileID(ctx, fid)
		if err != nil {
			return nil, err
		}
		if song != nil {
			duration += song.DurationSec
			songs = append(songs, songElem(*song, snap))
		}
	}
	attrs := []attr{
		a("id", playlist.ID), a("name", playlist.Name), a("comment", playlist.Comment),
		a("owner", playlist.Owner), a("public", playlist.Public), a("songCount", int64(len(songs))),
		a("duration", duration), a("created", isoTime(playlist.Created)), a("changed", isoTime(playlist.Changed)),
	}
	return []kv{{"playlist", el("playlist", attrs, kv{"entry", songs})}}, nil
}

// --- streaming ---

func resolveInsideRoot(root, relativePath string) (string, error) {
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	full := filepath.Join(rootAbs, filepath.FromSlash(relativePath))
	if full != rootAbs && !strings.HasPrefix(full, rootAbs+string(os.PathSeparator)) {
		return "", fmt.Errorf("path escapes music root")
	}
	return full, nil
}

type streamPrefs struct {
	streamingQuality string
	cacheLimitMb     int64
}

func (s *Server) musicStreamingPrefs(ctx context.Context) streamPrefs {
	prefs := streamPrefs{streamingQuality: "balanced", cacheLimitMb: 512}
	var raw sql.NullString
	if err := s.db.QueryRow(ctx, `SELECT value FROM settings WHERE key = 'music'`).Scan(&raw); err == nil && raw.Valid && raw.String != "" {
		var music map[string]any
		if err := json.Unmarshal([]byte(raw.String), &music); err == nil {
			if value, ok := music["streamingQuality"].(string); ok && value != "" {
				prefs.streamingQuality = value
			}
			if value, ok := music["cacheLimitMb"].(float64); ok {
				prefs.cacheLimitMb = int64(value)
			}
		}
	}
	return prefs
}

func (s *Server) handleSubsonicStream(w http.ResponseWriter, r *http.Request, user *subsonic.AuthUser, params map[string]any, download bool) error {
	if err := requireSubsonicRole(user, "downloadRole"); err != nil {
		return err
	}
	fileID, ok := parseSubsonicID(paramString(params, "id"), "tr")
	if !ok {
		return &subsonicError{code: 0, message: "A valid song ID is required."}
	}
	song, err := s.subsonicSvc.Data().GetSongByFileID(r.Context(), fileID)
	if err != nil {
		return err
	}
	if song == nil {
		return &subsonicError{code: 70, message: "Song file not found."}
	}
	absolutePath, err := resolveInsideRoot(song.Root, song.RelativePath)
	if err != nil {
		return &subsonicError{code: 70, message: "Song file not found."}
	}
	info, err := os.Lstat(absolutePath)
	if err != nil || info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return &subsonicError{code: 70, message: "Song file not found."}
	}
	prefs := s.musicStreamingPrefs(r.Context())
	formatParam := ""
	if paramPresent(params, "format") {
		formatParam = strings.ToLower(paramString(params, "format"))
	}
	maxBitRate := int64(0)
	if value, err := strconv.ParseFloat(paramString(params, "maxBitRate"), 64); err == nil && value > 0 {
		maxBitRate = int64(value)
	}
	timeOffset := int64(0)
	if value, err := strconv.ParseFloat(paramString(params, "timeOffset"), 64); err == nil && value > 0 {
		timeOffset = int64(value)
	}
	effectiveFormat := formatParam
	effectiveBitrate := maxBitRate
	if effectiveFormat == "" && effectiveBitrate == 0 {
		quality := user.StreamQuality
		if quality == "" {
			quality = prefs.streamingQuality
		}
		type target struct {
			codec   string
			bitrate int64
		}
		qualityMap := map[string]target{
			"data-saver": {"opus", 64}, "balanced": {"opus", 96}, "auto": {"opus", 96},
			"high": {"opus", 128}, "premium": {"opus", 160}, "original": {"raw", 0},
		}
		chosen := qualityMap[quality]
		if chosen.codec == "" {
			chosen = target{"opus", 96}
		}
		effectiveFormat = chosen.codec
		effectiveBitrate = chosen.bitrate
	}
	// Decide passthrough vs transcode.
	needsTranscode := false
	if effectiveFormat != "" && effectiveFormat != "raw" {
		normalized := normalizeStreamFormat(effectiveFormat)
		if normalized != strings.ToLower(song.Suffix) {
			needsTranscode = true
		}
		if effectiveBitrate > 0 && song.Bitrate > effectiveBitrate {
			needsTranscode = true
		}
	}
	filename := fmt.Sprintf("%s - %s.%s", song.Artist, song.Title, streamExtension(effectiveFormat, song))
	filename = strings.NewReplacer("\"", "_", "\\", "_", "\r", "_", "\n", "_").Replace(filename)
	disposition := "inline"
	if download {
		disposition = "attachment"
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf(`%s; filename="%s"`, disposition, filename))
	if needsTranscode {
		if s.tryTranscodeStream(w, r, absolutePath, effectiveFormat, effectiveBitrate, timeOffset) {
			return errSubsonicHandled
		}
		// Fall through to original file on any transcode setup failure.
	}
	s.serveRangeFile(w, r, absolutePath, song.ContentType, info.Size())
	return errSubsonicHandled
}

func normalizeStreamFormat(format string) string {
	switch strings.ToLower(format) {
	case "aac", "m4a":
		return "aac"
	case "opus", "ogg":
		return "opus"
	default:
		return strings.ToLower(format)
	}
}

func streamExtension(format string, song *subsonic.Song) string {
	if format == "" || format == "raw" {
		return song.Suffix
	}
	switch normalizeStreamFormat(format) {
	case "aac":
		return "m4a"
	case "opus", "ogg":
		return "opus"
	default:
		return strings.ToLower(format)
	}
}

func streamContentType(format string) string {
	switch normalizeStreamFormat(format) {
	case "opus", "ogg":
		return "audio/ogg"
	case "aac":
		return "audio/mp4"
	case "mp3":
		return "audio/mpeg"
	case "flac":
		return "audio/flac"
	case "wav":
		return "audio/wav"
	default:
		return "application/octet-stream"
	}
}

func (s *Server) tryTranscodeStream(w http.ResponseWriter, r *http.Request, absolutePath, format string, bitrateKbps, timeOffsetSec int64) bool {
	binary := s.ffmpegPath
	if binary == "" {
		binary = "ffmpeg"
	}
	if _, err := exec.LookPath(binary); err != nil {
		return false
	}
	codec, container := transcodeCodec(format)
	if codec == "" {
		return false
	}
	args := []string{"-v", "error"}
	if timeOffsetSec > 0 {
		args = append(args, "-ss", strconv.FormatInt(timeOffsetSec, 10))
	}
	args = append(args, "-i", absolutePath, "-vn", "-codec:a", codec)
	if bitrateKbps > 0 {
		args = append(args, "-b:a", strconv.FormatInt(bitrateKbps, 10)+"k")
	}
	args = append(args, "-f", container, "pipe:1")
	cmd := exec.CommandContext(r.Context(), binary, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return false
	}
	if err := cmd.Start(); err != nil {
		return false
	}
	w.Header().Set("Content-Type", streamContentType(format))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Accept-Ranges", "none")
	w.Header().Set("Content-Encoding", "identity")
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, stdout)
	_ = cmd.Wait()
	return true
}

func transcodeCodec(format string) (codec, container string) {
	switch normalizeStreamFormat(format) {
	case "opus":
		return "libopus", "ogg"
	case "ogg":
		return "libvorbis", "ogg"
	case "aac":
		return "aac", "mp4"
	case "mp3":
		return "libmp3lame", "mp3"
	case "flac":
		return "flac", "flac"
	case "wav":
		return "pcm_s16le", "wav"
	default:
		return "", ""
	}
}

var byteRangePattern = regexp.MustCompile(`^bytes=(\d*)-(\d*)$`)

func (s *Server) serveRangeFile(w http.ResponseWriter, r *http.Request, absolutePath, contentType string, size int64) {
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Header().Set("Content-Encoding", "identity")
	rangeHeader := strings.TrimSpace(r.Header.Get("Range"))
	if rangeHeader != "" {
		match := byteRangePattern.FindStringSubmatch(rangeHeader)
		if match == nil {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", size))
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		var start, end int64
		if match[1] == "" {
			suffix, err := strconv.ParseInt(match[2], 10, 64)
			if err != nil || suffix <= 0 {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", size))
				w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
				return
			}
			start = size - suffix
			if start < 0 {
				start = 0
			}
			end = size - 1
		} else {
			start, _ = strconv.ParseInt(match[1], 10, 64)
			if match[2] == "" {
				end = size - 1
			} else {
				end, _ = strconv.ParseInt(match[2], 10, 64)
				if end > size-1 {
					end = size - 1
				}
			}
		}
		if start < 0 || end < start || start >= size {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", size))
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		length := end - start + 1
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, size))
		w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
		w.WriteHeader(http.StatusPartialContent)
		if r.Method == http.MethodHead {
			return
		}
		file, err := os.Open(absolutePath)
		if err != nil {
			return
		}
		defer file.Close()
		if _, err := file.Seek(start, io.SeekStart); err != nil {
			return
		}
		_, _ = io.CopyN(w, file, length)
		return
	}
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	file, err := os.Open(absolutePath)
	if err != nil {
		return
	}
	defer file.Close()
	_, _ = io.Copy(w, file)
}

// --- cover art ---

func detectImage(data []byte) string {
	if len(data) >= 8 && data[0] == 0x89 && data[1] == 0x50 {
		return "image/png"
	}
	if len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 {
		return "image/jpeg"
	}
	if len(data) >= 12 && string(data[8:12]) == "WEBP" {
		return "image/webp"
	}
	return "application/octet-stream"
}

var allowedImageHosts = map[string]bool{
	"coverartarchive.org": true, "i.scdn.co": true, "cdn-images.dzcdn.net": true,
	"e-cdns-images.dzcdn.net": true, "is1-ssl.mzstatic.com": true, "is2-ssl.mzstatic.com": true,
	"is3-ssl.mzstatic.com": true, "is4-ssl.mzstatic.com": true, "is5-ssl.mzstatic.com": true,
}

func (s *Server) getAlbumCover(ctx context.Context, albumID string) ([]byte, error) {
	var coverURL, mbid sql.NullString
	var title, artistName string
	err := s.db.QueryRow(ctx, `SELECT al.title, al.cover_url, al.musicbrainz_id, a.name FROM music_albums al JOIN music_artists a ON a.id = al.artist_id WHERE al.id = ?`, albumID).Scan(&title, &coverURL, &mbid, &artistName)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	cacheFile := s.albumCoverCachePath(albumID)
	if cached, ok := readCoverCache(cacheFile); ok {
		return cached, nil
	}
	if embedded := s.embeddedAlbumCover(ctx, albumID); embedded != nil {
		_ = writeCoverCache(cacheFile, embedded)
		return embedded, nil
	}
	urlValue := ""
	if coverURL.Valid {
		urlValue = strings.TrimSpace(coverURL.String)
	}
	if urlValue == "" && mbid.Valid && regexp.MustCompile(`^[0-9a-f-]{36}$`).MatchString(strings.ToLower(mbid.String)) {
		urlValue = "https://coverartarchive.org/release-group/" + mbid.String + "/front-500"
	}
	if urlValue == "" {
		return nil, nil
	}
	fetched := fetchAllowedImage(ctx, urlValue)
	if fetched == nil {
		return nil, nil
	}
	_ = writeCoverCache(cacheFile, fetched)
	return fetched, nil
}

func (s *Server) albumCoverCachePath(albumID string) string {
	sum := sha1.Sum([]byte(albumID))
	hash := fmt.Sprintf("%x", sum)
	return filepath.Join(s.cfg.ConfigDir, "artwork", "music", "album-"+hash+".img")
}

func readCoverCache(file string) ([]byte, bool) {
	metaBytes, err := os.ReadFile(file + ".json")
	if err != nil {
		return nil, false
	}
	var meta struct {
		ExpiresAt int64 `json:"expiresAt"`
	}
	if err := json.Unmarshal(metaBytes, &meta); err != nil || meta.ExpiresAt == 0 || meta.ExpiresAt < time.Now().UnixMilli() {
		return nil, false
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, false
	}
	return data, true
}

func writeCoverCache(file string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(file, data, 0o644); err != nil {
		return err
	}
	meta, _ := json.Marshal(map[string]any{"expiresAt": time.Now().UnixMilli() + 30*24*60*60*1000})
	return os.WriteFile(file+".json", meta, 0o644)
}

func (s *Server) embeddedAlbumCover(ctx context.Context, albumID string) []byte {
	var root, rel string
	err := s.db.QueryRow(ctx, `SELECT f.root, f.relative_path FROM music_files f WHERE f.album_id = ? AND f.variant_role = 'primary' ORDER BY f.id LIMIT 1`, albumID).Scan(&root, &rel)
	if err != nil {
		return nil
	}
	absolutePath, err := resolveInsideRoot(root, rel)
	if err != nil {
		return nil
	}
	return extractCover(absolutePath, s.ffmpegPath)
}

func extractCover(filePath, ffmpegPath string) []byte {
	if ffmpegPath == "" {
		ffmpegPath = "ffmpeg"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ffmpegPath, "-v", "error", "-i", filePath, "-map", "0:v:0", "-c", "copy", "-f", "image2pipe", "pipe:1")
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil || out.Len() == 0 || out.Len() > 12<<20 {
		return nil
	}
	if detectImage(out.Bytes()) == "application/octet-stream" {
		return nil
	}
	return out.Bytes()
}

func fetchAllowedImage(ctx context.Context, rawURL string) []byte {
	parsed, err := parseAllowedImageURL(rawURL)
	if err != nil {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", "Whydah/1.2")
	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Do(req)
	if err != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil
	}
	defer resp.Body.Close()
	contentType := strings.ToLower(strings.Split(resp.Header.Get("Content-Type"), ";")[0])
	if contentType != "image/jpeg" && contentType != "image/jpg" && contentType != "image/png" && contentType != "image/webp" {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil || len(data) == 0 {
		return nil
	}
	return data
}

func parseAllowedImageURL(rawURL string) (string, error) {
	// Lightweight validation without importing net/url twice in this file.
	parts := strings.SplitN(rawURL, "://", 2)
	if len(parts) != 2 || parts[0] != "https" {
		return "", fmt.Errorf("invalid url")
	}
	host := parts[1]
	if idx := strings.IndexAny(host, "/?#"); idx >= 0 {
		host = host[:idx]
	}
	if idx := strings.Index(host, "@"); idx >= 0 {
		host = host[idx+1:]
	}
	if idx := strings.Index(host, ":"); idx >= 0 {
		host = host[:idx]
	}
	if !allowedImageHosts[strings.ToLower(host)] {
		return "", fmt.Errorf("host not allowed")
	}
	return rawURL, nil
}
