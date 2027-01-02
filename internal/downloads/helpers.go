package downloads

import (
	"crypto/sha1"
	"encoding/base32"
	"encoding/hex"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/text/unicode/norm"
)

// --- Download path mapping (downloads/paths.ts) ---

func slashPath(path string) string { return strings.ReplaceAll(path, `\`, "/") }

func stripTrailing(path string) string {
	normalized := slashPath(strings.TrimSpace(path))
	if normalized == "" || normalized == "/" {
		return normalized
	}
	if winDriveRoot.MatchString(normalized) {
		return normalized[:2] + "/"
	}
	return strings.TrimRight(normalized, "/")
}

var winDriveRoot = regexp.MustCompile(`^[A-Za-z]:/?$`)

func isWindowsLikePath(path string) bool {
	return drivePath.MatchString(path) || strings.HasPrefix(path, "//")
}

var drivePath = regexp.MustCompile(`^[A-Za-z]:/`)

func joinLocal(local, suffix string) string {
	base := stripTrailing(local)
	tail := strings.TrimLeft(slashPath(suffix), "/")
	if tail == "" {
		if base == "" {
			return "/"
		}
		return base
	}
	return strings.TrimRight(base, "/") + "/" + tail
}

// TranslateDownloadPath maps a path reported by a download client into the
// local container path using a configured remote->local mapping.
func TranslateDownloadPath(path string, remotePath, localPath *string) string {
	remote := ""
	if remotePath != nil {
		remote = stripTrailing(*remotePath)
	}
	local := ""
	if localPath != nil {
		local = strings.TrimSpace(*localPath)
	}
	if path == "" || remote == "" || local == "" {
		return path
	}
	normalized := slashPath(strings.TrimSpace(path))
	fold := isWindowsLikePath(remote)
	candidate := normalized
	prefix := remote
	if fold {
		candidate = strings.ToLower(candidate)
		prefix = strings.ToLower(prefix)
	}
	if candidate == prefix {
		if stripped := stripTrailing(local); stripped != "" {
			return stripped
		}
		return local
	}
	withSep := prefix
	if !strings.HasSuffix(withSep, "/") {
		withSep += "/"
	}
	if !strings.HasPrefix(candidate, withSep) {
		return path
	}
	return joinLocal(local, normalized[len(withSep):])
}

// IsValidPathMapping requires both or neither path.
func IsValidPathMapping(remotePath, localPath *string) bool {
	remote := ""
	if remotePath != nil {
		remote = strings.TrimSpace(*remotePath)
	}
	local := ""
	if localPath != nil {
		local = strings.TrimSpace(*localPath)
	}
	return (remote != "" && local != "") || (remote == "" && local == "")
}

// IsValidRemotePath reports whether path is absolute.
func IsValidRemotePath(path string) bool {
	value := strings.TrimSpace(path)
	return strings.HasPrefix(value, "/") || driveAbsolute.MatchString(value) || strings.HasPrefix(value, `\\`)
}

var driveAbsolute = regexp.MustCompile(`^[A-Za-z]:[\\/]`)

// IsValidLocalPath reports whether path is inside the container.
func IsValidLocalPath(path string) bool { return strings.HasPrefix(strings.TrimSpace(path), "/") }

// --- Tracker privacy classification (downloads/tracker-kind.ts) ---

var publicTrackerHosts = []string{
	"nyaa.tracker.wf", "tracker.opentrackr.org", "tracker.opentrackr.com", "open.demonii.com",
	"tracker.openbittorrent.com", "tracker.publicbt.com", "exodus.desync.com", "tracker.torrent.eu.org",
	"tracker.internetwarriors.net", "tracker.leechers-paradise.org", "9.rarbg.to", "p4p.arenabg.com",
	"tracker.coppersurfer.tk", "tracker.zer0day.to", "tracker.bt4g.com", "open.stealth.si",
	"tracker.dler.org", "tracker.tiny-vps.com", "tracker.qu.ax", "tracker.files.fm", "tracker.army",
	"explodie.org", "tracker.lelux.fi", "tracker.gtorrent.org", "tracker.holotorrent.net",
	"tracker.bittor.pw", "tracker6.open-internet.nl", "tracker2.itzmx.com", "t1.leech.ie",
	"tracker.torrenty.org", "tr.bangumi.moe", "open.acgnxtracker.com", "tracker.acgnxtracker.com",
	"tracker.kawaiiyuri.com", "tracker.squid.wtf", "tracker.ducks.party", "tracker.31337.ovh",
	"tracker.moecat.best", "tracker.moebox.moe", "tracker.myanimelist.net", "tracker.nekobt.to",
}

func trackerHost(raw string) string {
	if raw == "" {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Hostname() == "" {
		return ""
	}
	return strings.TrimPrefix(strings.ToLower(parsed.Hostname()), "www.")
}

// IsPublicTrackerURL reports whether the tracker URL is on the public list.
func IsPublicTrackerURL(raw string) bool {
	host := trackerHost(raw)
	if host == "" {
		return false
	}
	for _, candidate := range publicTrackerHosts {
		if host == candidate || strings.HasSuffix(host, "."+candidate) {
			return true
		}
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}
	for _, segment := range strings.Split(parsed.Path, "/") {
		if segment != "" && strings.ToLower(segment) == "public" {
			return true
		}
	}
	return false
}

var privateTokenSegment = regexp.MustCompile(`^[a-fA-F0-9]{32,64}$`)

// HasPrivateTrackerToken reports whether the URL carries a passkey or hash
// path token.
func HasPrivateTrackerToken(raw string) bool {
	if raw == "" {
		return false
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}
	query := parsed.Query()
	if query.Get("passkey") != "" || query.Get("authkey") != "" {
		return true
	}
	path := strings.Split(strings.Split(raw, "?")[0], "#")[0]
	for _, segment := range strings.Split(path, "/") {
		if privateTokenSegment.MatchString(segment) {
			return true
		}
	}
	return false
}

// ClassifyTrackerPrivacy mirrors classifyTrackerPrivacy.
func ClassifyTrackerPrivacy(raw string) string {
	if raw == "" || trackerHost(raw) == "" {
		return "unknown"
	}
	if HasPrivateTrackerToken(raw) {
		return "private"
	}
	if IsPublicTrackerURL(raw) {
		return "public"
	}
	return "private"
}

// --- Torrent/magnet hashes (downloads/torrent.ts, lib/html.ts) ---

var magnetHex = regexp.MustCompile(`(?i)xt=urn:btih:([a-f0-9]{40})`)
var magnetBase32 = regexp.MustCompile(`(?i)xt=urn:btih:([a-z2-7]{32})`)

// MagnetInfoHash extracts a lowercase hex info hash from a magnet URI.
func MagnetInfoHash(magnet string) string {
	if magnet == "" {
		return ""
	}
	if match := magnetHex.FindStringSubmatch(magnet); len(match) > 1 {
		return strings.ToLower(match[1])
	}
	match := magnetBase32.FindStringSubmatch(magnet)
	if len(match) <= 1 {
		return ""
	}
	encoding := base32.NewEncoding("ABCDEFGHIJKLMNOPQRSTUVWXYZ234567").WithPadding(base32.NoPadding)
	decoded, err := encoding.DecodeString(strings.ToUpper(match[1]))
	if err != nil || len(decoded) != 20 {
		return ""
	}
	return hex.EncodeToString(decoded)
}

func decodeLatin1(bytes []byte, start, end int) string {
	return string(bytes[start:end])
}

func readBencodeString(bytes []byte, pos int) (start, end int, ok bool) {
	cursor := pos
	for cursor < len(bytes) && bytes[cursor] >= '0' && bytes[cursor] <= '9' {
		cursor++
	}
	if cursor >= len(bytes) || bytes[cursor] != ':' {
		return 0, 0, false
	}
	length, err := strconv.Atoi(decodeLatin1(bytes, pos, cursor))
	if err != nil || length < 0 {
		return 0, 0, false
	}
	start = cursor + 1
	end = start + length
	if end > len(bytes) {
		return 0, 0, false
	}
	return start, end, true
}

func skipBencodeValue(bytes []byte, pos int) int {
	if pos >= len(bytes) {
		return -1
	}
	b := bytes[pos]
	if b == 'i' {
		for cursor := pos + 1; cursor < len(bytes); cursor++ {
			if bytes[cursor] == 'e' {
				return cursor + 1
			}
		}
		return -1
	}
	if b == 'l' || b == 'd' {
		cursor := pos + 1
		for cursor < len(bytes) && bytes[cursor] != 'e' {
			if b == 'd' {
				_, end, ok := readBencodeString(bytes, cursor)
				if !ok {
					return -1
				}
				cursor = end
			}
			cursor = skipBencodeValue(bytes, cursor)
			if cursor < 0 {
				return -1
			}
		}
		if cursor < len(bytes) {
			return cursor + 1
		}
		return -1
	}
	if b >= '0' && b <= '9' {
		_, end, ok := readBencodeString(bytes, pos)
		if !ok {
			return -1
		}
		return end
	}
	return -1
}

// InfoHashFromTorrent computes the SHA-1 info hash of a bencoded torrent.
func InfoHashFromTorrent(bytes []byte) string {
	if len(bytes) == 0 || bytes[0] != 'd' {
		return ""
	}
	pos := 1
	for pos < len(bytes) && bytes[pos] != 'e' {
		keyStart, keyEnd, ok := readBencodeString(bytes, pos)
		if !ok {
			return ""
		}
		pos = keyEnd
		valueStart := pos
		valueEnd := skipBencodeValue(bytes, pos)
		if valueEnd < 0 {
			return ""
		}
		if decodeLatin1(bytes, keyStart, keyEnd) == "info" {
			sum := sha1.Sum(bytes[valueStart:valueEnd])
			return hex.EncodeToString(sum[:])
		}
		pos = valueEnd
	}
	return ""
}

// NormalizeTitle mirrors evaluation/matcher.ts normalizeTitle.
func NormalizeTitle(title string) string {
	lowered := strings.ToLower(title)
	decomposed := norm.NFKD.String(lowered)
	var stripped strings.Builder
	stripped.Grow(len(decomposed))
	for _, r := range decomposed {
		if r >= 0x0300 && r <= 0x036f {
			continue
		}
		stripped.WriteRune(r)
	}
	value := strings.ReplaceAll(stripped.String(), "&", " and ")
	value = nonAlphaNumeric.ReplaceAllString(value, " ")
	return strings.TrimSpace(value)
}

var nonAlphaNumeric = regexp.MustCompile(`[^a-z0-9]+`)

// --- small value helpers ---

func numberFromAny(value any, fallback float64) float64 {
	switch v := value.(type) {
	case nil:
		return fallback
	case float64:
		return v
	case float32:
		return float64(v)
	case int:
		return float64(v)
	case int64:
		return float64(v)
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil || math.IsNaN(parsed) {
			return fallback
		}
		return parsed
	default:
		parsed, err := strconv.ParseFloat(fmt.Sprint(v), 64)
		if err != nil || math.IsNaN(parsed) {
			return fallback
		}
		return parsed
	}
}

func stringFromAny(value any) string {
	if value == nil {
		return ""
	}
	if str, ok := value.(string); ok {
		return str
	}
	return fmt.Sprint(value)
}

func int64Ptr(v int64) *int64       { return &v }
func intPtr(v int) *int             { return &v }
func float64Ptr(v float64) *float64 { return &v }
func boolPtr(v bool) *bool          { return &v }
func stringPtr(v string) *string    { return &v }

func roundInt64(v float64) int64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return int64(math.Round(v))
}

// isAllWhitespace mirrors JS .trim() emptiness checks.
func trimmedEmpty(value *string) bool {
	return value == nil || strings.TrimSpace(*value) == ""
}

// isTruthyString mirrors JS string truthiness.
func isTruthyString(value *string) bool { return value != nil && *value != "" }
