package music

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

var unicodeEquivalents = []struct {
	re   *regexp.Regexp
	repl string
}{
	{regexp.MustCompile(`[\x{00a0}\x{1680}\x{2000}-\x{200a}\x{202f}\x{205f}\x{3000}]`), " "},
	{regexp.MustCompile(`[\x{2018}\x{2019}\x{201a}\x{201b}\x{2032}]`), "'"},
	{regexp.MustCompile(`[\x{201c}\x{201d}\x{201e}\x{201f}\x{2033}\x{00ab}\x{00bb}]`), "\""},
	{regexp.MustCompile(`[\x{2010}-\x{2015}\x{2212}]`), "-"},
	{regexp.MustCompile(`\x{2026}`), "..."},
	{regexp.MustCompile(`\x{2016}`), "|"},
}

var latinFolds = map[rune]string{
	'À': "a", 'Á': "a", 'Â': "a", 'Ã': "a", 'Ä': "a", 'Å': "a", 'Æ': "ae", 'Ç': "c", 'È': "e", 'É': "e", 'Ê': "e", 'Ë': "e", 'Ì': "i", 'Í': "i",
	'Î': "i", 'Ï': "i", 'Ð': "d", 'Ñ': "n", 'Ò': "o", 'Ó': "o", 'Ô': "o", 'Õ': "o", 'Ö': "o", 'Ø': "o", 'Ù': "u", 'Ú': "u", 'Û': "u", 'Ü': "u",
	'Ý': "y", 'Þ': "th", 'ß': "ss", 'à': "a", 'á': "a", 'â': "a", 'ã': "a", 'ä': "a", 'å': "a", 'æ': "ae", 'ç': "c", 'è': "e", 'é': "e", 'ê': "e", 'ë': "e", 'ì': "i", 'í': "i",
	'î': "i", 'ï': "i", 'ð': "d", 'ñ': "n", 'ò': "o", 'ó': "o", 'ô': "o", 'õ': "o", 'ö': "o", 'ø': "o", 'ù': "u", 'ú': "u", 'û': "u", 'ü': "u",
	'ý': "y", 'þ': "th", 'ÿ': "y", 'Ā': "a", 'ā': "a", 'Ă': "a", 'ă': "a", 'Ą': "a", 'ą': "a", 'Ć': "c", 'ć': "c", 'Ĉ': "c", 'ĉ': "c", 'Ċ': "c", 'ċ': "c", 'Č': "c", 'č': "c",
	'Ď': "d", 'ď': "d", 'Đ': "d", 'đ': "d", 'Ē': "e", 'ē': "e", 'Ĕ': "e", 'ĕ': "e", 'Ė': "e", 'ė': "e", 'Ę': "e", 'ę': "e", 'Ě': "e", 'ě': "e",
	'Ĝ': "g", 'ĝ': "g", 'Ğ': "g", 'ğ': "g", 'Ġ': "g", 'ġ': "g", 'Ģ': "g", 'ģ': "g", 'Ĥ': "h", 'ĥ': "h", 'Ħ': "h", 'ħ': "h", 'Ĩ': "i", 'ĩ': "i", 'Ī': "i", 'ī': "i", 'Ĭ': "i", 'ĭ': "i",
	'Į': "i", 'į': "i", 'İ': "i", 'ı': "i", 'Ĳ': "ij", 'ĳ': "ij", 'Ĵ': "j", 'ĵ': "j", 'Ķ': "k", 'ķ': "k", 'Ĺ': "l", 'ĺ': "l", 'Ļ': "l", 'ļ': "l", 'Ľ': "l", 'ľ': "l",
	'Ŀ': "l", 'ŀ': "l", 'Ł': "l", 'ł': "l", 'Ń': "n", 'ń': "n", 'Ņ': "n", 'ņ': "n", 'Ň': "n", 'ň': "n",
	'ŉ': "n", 'Ŋ': "n", 'ŋ': "n", 'Ō': "o", 'ō': "o", 'Ŏ': "o", 'ŏ': "o", 'Ő': "o", 'ő': "o", 'Œ': "oe", 'œ': "oe",
	'Ŕ': "r", 'ŕ': "r", 'Ŗ': "r", 'ŗ': "r", 'Ř': "r", 'ř': "r", 'Ś': "s", 'ś': "s", 'Ŝ': "s", 'ŝ': "s", 'Ş': "s", 'ş': "s", 'Š': "s", 'š': "s",
	'Ţ': "t", 'ţ': "t", 'Ť': "t", 'ť': "t", 'Ŧ': "t", 'ŧ': "t", 'Ũ': "u", 'ũ': "u", 'Ū': "u", 'ū': "u", 'Ŭ': "u", 'ŭ': "u",
	'Ů': "u", 'ů': "u", 'Ű': "u", 'ű': "u", 'Ų': "u", 'ų': "u", 'Ŵ': "w", 'ŵ': "w", 'Ŷ': "y", 'ŷ': "y", 'Ÿ': "y",
	'Ź': "z", 'ź': "z", 'Ż': "z", 'ż': "z", 'Ž': "z", 'ž': "z", 'Ș': "s", 'ș': "s", 'Ț': "t", 'ț': "t",
}

var titleWordSynonyms = map[string]string{"pt": "part", "vol": "volume"}
var editionMarkers = []string{"deluxe", "remaster", "expanded", "edition", "explicit", "anniversary", "bonus", "reissue", "special", "collector", "mono", "stereo"}

// NormalizeMatchName mirrors normalizeMatchName.
func NormalizeMatchName(value string) string {
	text := value
	for _, entry := range unicodeEquivalents {
		text = entry.re.ReplaceAllString(text, entry.repl)
	}
	var out strings.Builder
	for _, ch := range text {
		if fold, ok := latinFolds[ch]; ok {
			out.WriteString(fold)
			continue
		}
		if unicode.Is(unicode.Mn, ch) {
			continue
		}
		if ch == '&' {
			out.WriteString(" and ")
		} else if unicode.IsLetter(ch) || unicode.IsNumber(ch) {
			out.WriteRune(unicode.ToLower(ch))
		} else {
			out.WriteByte(' ')
		}
	}
	words := strings.Fields(out.String())
	for i, word := range words {
		if word == "and" || word == "n" {
			continue
		}
		if syn, ok := titleWordSynonyms[word]; ok {
			words[i] = syn
		}
	}
	return strings.Join(words, " ")
}

// CompactMatchName mirrors compactMatchName.
func CompactMatchName(value string) string {
	return strings.Join(strings.Fields(NormalizeMatchName(value)), "")
}

// MatchNameEqual mirrors matchNameEqual.
func MatchNameEqual(left, right string) bool {
	l := NormalizeMatchName(left)
	r := NormalizeMatchName(right)
	if l == "" || r == "" {
		return false
	}
	return l == r || CompactMatchName(l) == CompactMatchName(r)
}

var featuredCreditPattern = regexp.MustCompile(`(?i)\s*[\(\[](?:feat\.?|ft\.?|featuring)\s+[^\)\]]+[\)\]]\s*$`)

// StripFeaturedCredit mirrors stripFeaturedCredit.
func StripFeaturedCredit(title string) string {
	return strings.TrimSpace(featuredCreditPattern.ReplaceAllString(title, ""))
}

func hasEditionMarker(note string) bool {
	key := NormalizeMatchName(note)
	for _, marker := range editionMarkers {
		if strings.Contains(key, marker) {
			return true
		}
	}
	return false
}

// StripTrailingEditionNote mirrors stripTrailingEditionNote.
func StripTrailingEditionNote(value string) (string, bool) {
	trimmed := strings.TrimSpace(value)
	for _, pair := range [][2]string{{"(", ")"}, {"[", "]"}} {
		if strings.HasSuffix(trimmed, pair[1]) {
			idx := strings.LastIndex(trimmed, pair[0])
			if idx > 0 && hasEditionMarker(trimmed[idx:]) {
				return strings.TrimSpace(trimmed[:idx]), true
			}
		}
	}
	if idx := strings.LastIndex(trimmed, " - "); idx > 0 && hasEditionMarker(trimmed[idx+3:]) {
		return strings.TrimSpace(trimmed[:idx]), true
	}
	return trimmed, false
}

// EditionlessTitleKey mirrors editionlessTitleKey.
func EditionlessTitleKey(value string) string {
	current := value
	stripped := false
	for {
		next, ok := StripTrailingEditionNote(current)
		if !ok {
			break
		}
		current = next
		stripped = true
	}
	if !stripped {
		return ""
	}
	return NormalizeMatchName(current)
}

func isVariousArtistsKey(name string) bool {
	return name == "various artists" || name == "various" || name == "v a"
}

// ArtistAliasGroup mirrors ArtistAliasGroup.
type ArtistAliasGroup struct {
	Key         string   `json:"key"`
	DisplayName string   `json:"displayName"`
	Names       []string `json:"names"`
}

// DefaultArtistAliasGroups mirrors DEFAULT_ARTIST_ALIAS_GROUPS.
var DefaultArtistAliasGroups = []ArtistAliasGroup{
	{Key: "anybody killa", DisplayName: "Anybody Killa", Names: []string{"ABK", "Anybody Killa"}},
	{Key: "hed planet earth", DisplayName: "(hed) Planet Earth", Names: []string{"(hed) p.e.", "(hed)p.e.", "(hed) pe", "(hed) Planet Earth"}},
}

// ReviewedArtistAlias mirrors reviewedArtistAlias.
func ReviewedArtistAlias(value string, groups []ArtistAliasGroup) *ArtistAliasGroup {
	if groups == nil {
		groups = DefaultArtistAliasGroups
	}
	name := NormalizeMatchName(value)
	for i := range groups {
		for _, candidate := range groups[i].Names {
			if name == NormalizeMatchName(candidate) {
				return &groups[i]
			}
		}
	}
	return nil
}

// NormalizeArtistName mirrors normalizeArtistName.
func NormalizeArtistName(value string, groups []ArtistAliasGroup) string {
	name := NormalizeMatchName(value)
	if isVariousArtistsKey(name) {
		return "various artists"
	}
	if group := ReviewedArtistAlias(value, groups); group != nil {
		return group.Key
	}
	return name
}

// TrimArticle mirrors trimArticle.
func TrimArticle(name string) string {
	trimmed := name
	if strings.HasPrefix(name, "the ") {
		trimmed = name[4:]
	}
	if trimmed == "" || trimmed == "the" {
		return name
	}
	return trimmed
}

// ArtistNamesEqual mirrors artistNamesEqual.
func ArtistNamesEqual(left, right string, groups []ArtistAliasGroup) bool {
	l := NormalizeArtistName(left, groups)
	r := NormalizeArtistName(right, groups)
	if l == "" || r == "" {
		return false
	}
	if l == r {
		return true
	}
	if l == "various artists" || r == "various artists" {
		return false
	}
	return TrimArticle(l) == TrimArticle(r)
}

// ArtistGroupKey mirrors artistGroupKey.
func ArtistGroupKey(value string, groups []ArtistAliasGroup) string {
	name := NormalizeArtistName(value, groups)
	if name == "various artists" {
		return name
	}
	return TrimArticle(name)
}

var featureSeparator = regexp.MustCompile(`(?i)\s+(feat|ft|featuring)\s+`)

// PrimaryArtistName mirrors primaryArtistName.
func PrimaryArtistName(value string) *string {
	words := strings.Fields(value)
	for i := 1; i < len(words); i++ {
		word := strings.ToLower(strings.Trim(words[i], "."))
		if word == "feat" || word == "ft" || word == "featuring" {
			primary := strings.Join(words[:i], " ")
			if NormalizeMatchName(primary) != "" {
				return &primary
			}
		}
	}
	return nil
}

// StableHash mirrors stableHash (FNV-1a 64-bit hex).
func StableHash(value string) string {
	var hash uint64 = 0xcbf29ce484222325
	const prime uint64 = 0x100000001b3
	for i := 0; i < len(value); i++ {
		hash ^= uint64(value[i])
		hash *= prime
	}
	return fmt.Sprintf("%016x", hash)
}

// LocalArtistID mirrors localArtistId.
func LocalArtistID(artistName string, groups []ArtistAliasGroup) string {
	return "local-artist:" + StableHash(ArtistGroupKey(artistName, groups))
}

// LocalAlbumID mirrors localAlbumId.
func LocalAlbumID(artistName, albumTitle string, groups []ArtistAliasGroup) string {
	key := ArtistGroupKey(artistName, groups) + "|" + NormalizeMatchName(albumTitle)
	return "local-album:" + StableHash(key)
}

// LocalTrackID mirrors localTrackId.
func LocalTrackID(artistName, albumTitle string, disc, number int, title string) string {
	key := fmt.Sprintf("%s|%s|%d|%d|%s", ArtistGroupKey(artistName, nil), NormalizeMatchName(albumTitle), disc, number, NormalizeMatchName(title))
	return "local-track:" + StableHash(key)
}

var mbIDPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// IsGenuineMusicBrainzID mirrors isGenuineMusicBrainzId.
func IsGenuineMusicBrainzID(value string) bool {
	return mbIDPattern.MatchString(strings.TrimSpace(value))
}

// parseIntSafe parses an int string.
func parseIntSafe(value string) (int, bool) {
	parsed, err := strconv.Atoi(strings.TrimSpace(value))
	return parsed, err == nil
}
