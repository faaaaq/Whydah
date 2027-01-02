// Package htmlutil ports the HTML/XML helpers from packages/core/src/lib/html.ts.
package htmlutil

import (
	"encoding/base32"
	"encoding/hex"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

var namedEntities = map[string]string{
	"amp": "&", "lt": "<", "gt": ">", "quot": "\"", "apos": "'", "nbsp": " ",
	"#39": "'", "#x27": "'", "#34": "\"", "#x2f": "/",
}

var entityPattern = regexp.MustCompile(`(?i)&(#x?[0-9a-f]+|[a-z]+);`)

// DecodeEntities decodes the named/numeric entities used by tracker feeds.
func DecodeEntities(value string) string {
	return entityPattern.ReplaceAllStringFunc(value, func(match string) string {
		sub := entityPattern.FindStringSubmatch(match)
		if len(sub) < 2 {
			return match
		}
		key := strings.ToLower(sub[1])
		if strings.HasPrefix(key, "#x") {
			code, err := strconv.ParseInt(key[2:], 16, 32)
			if err != nil {
				return match
			}
			return string(rune(code))
		}
		if strings.HasPrefix(key, "#") {
			code, err := strconv.ParseInt(key[1:], 10, 32)
			if err != nil {
				return match
			}
			return string(rune(code))
		}
		if decoded, ok := namedEntities[key]; ok {
			return decoded
		}
		return match
	})
}

var tagPattern = regexp.MustCompile(`<[^>]*>`)
var whitespacePattern = regexp.MustCompile(`\s+`)

// StripTags removes tags, decodes entities and collapses whitespace.
func StripTags(value string) string {
	stripped := tagPattern.ReplaceAllString(value, " ")
	decoded := DecodeEntities(stripped)
	return strings.TrimSpace(whitespacePattern.ReplaceAllString(decoded, " "))
}

var cdataPattern = regexp.MustCompile(`<!\[CDATA\[|\]\]>`)

// XMLText extracts and decodes the first occurrence of a tag.
func XMLText(xml, tag string) string {
	pattern := regexp.MustCompile(`(?is)<` + regexp.QuoteMeta(tag) + `[^>]*>([\s\S]*?)</` + regexp.QuoteMeta(tag) + `>`)
	match := pattern.FindStringSubmatch(xml)
	raw := ""
	if len(match) >= 2 {
		raw = match[1]
	}
	raw = strings.TrimSpace(cdataPattern.ReplaceAllString(raw, ""))
	return DecodeEntities(raw)
}

var sizePattern = regexp.MustCompile(`(?i)([\d.,]+)\s*([KMGT]?i?B)\b`)

// ParseSizeToBytes parses human-readable sizes such as "1.4 GiB".
func ParseSizeToBytes(text string) int64 {
	if text == "" {
		return 0
	}
	normalized := strings.ReplaceAll(text, "\u00a0", " ")
	match := sizePattern.FindStringSubmatch(normalized)
	if len(match) < 3 {
		return 0
	}
	value, err := strconv.ParseFloat(strings.ReplaceAll(match[1], ",", "."), 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return 0
	}
	unit := strings.ReplaceAll(strings.ToUpper(match[2]), "I", "")
	exponents := map[string]int{"B": 0, "KB": 1, "MB": 2, "GB": 3, "TB": 4}
	exponent := exponents[unit]
	return int64(math.Round(value * math.Pow(1024, float64(exponent))))
}

// AbsoluteURL resolves href against base like new URL(href, base + "/").
func AbsoluteURL(base, href string) string {
	if !strings.HasSuffix(base, "/") {
		base += "/"
	}
	baseURL, err := url.Parse(base)
	if err != nil {
		return href
	}
	ref, err := url.Parse(href)
	if err != nil {
		return href
	}
	return baseURL.ResolveReference(ref).String()
}

var magnetHexPattern = regexp.MustCompile(`(?i)xt=urn:btih:([a-f0-9]{40})`)
var magnetBase32Pattern = regexp.MustCompile(`(?i)xt=urn:btih:([a-z2-7]{32})`)

// MagnetInfoHash extracts a lowercase hex info hash from a magnet URI.
func MagnetInfoHash(magnet string) string {
	if magnet == "" {
		return ""
	}
	if match := magnetHexPattern.FindStringSubmatch(magnet); len(match) > 1 {
		return strings.ToLower(match[1])
	}
	match := magnetBase32Pattern.FindStringSubmatch(magnet)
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

// DecodeMagnet decodes HTML entities in a magnet link.
func DecodeMagnet(href string) string {
	return DecodeEntities(href)
}

// XMLEscape escapes text for XML output.
func XMLEscape(value string) string {
	replacer := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;")
	return replacer.Replace(value)
}
