// Package evaluation ports packages/core/src/evaluation.
package evaluation

import (
	"fmt"
	"math"
	"strings"

	"github.com/faaaaq/whydah/internal/release"
	"golang.org/x/text/unicode/norm"
)

// NormalizeTitle mirrors normalizeTitle in evaluation/matcher.ts.
func NormalizeTitle(title string) string {
	lower := norm.NFKD.String(strings.ToLower(title))
	var stripped strings.Builder
	for _, r := range lower {
		if r >= 0x0300 && r <= 0x036f {
			continue
		}
		stripped.WriteRune(r)
	}
	withAnd := strings.ReplaceAll(stripped.String(), "&", " and ")
	var out strings.Builder
	pendingSpace := false
	for _, r := range withAnd {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			if pendingSpace && out.Len() > 0 {
				out.WriteByte(' ')
			}
			pendingSpace = false
			out.WriteRune(r)
		} else {
			pendingSpace = true
		}
	}
	return out.String()
}

var romajiPairs = [][2]string{
	{"ou", "o"}, {"oo", "o"}, {"uu", "u"}, {"aa", "a"}, {"ee", "e"},
	{"shi", "si"}, {"chi", "ti"}, {"tsu", "tu"}, {"fu", "hu"}, {"ji", "zi"},
}

// RomanizedKey mirrors romanizedKey.
func RomanizedKey(title string) string {
	t := strings.Join(strings.Fields(NormalizeTitle(title)), "")
	for _, pair := range romajiPairs {
		t = strings.ReplaceAll(t, pair[0], pair[1])
	}
	return t
}

// TitleTarget describes the expected title(s) of a release.
type TitleTarget struct {
	Titles  []string `json:"titles"`
	Year    *int     `json:"year,omitempty"`
	Aliases []string `json:"aliases,omitempty"`
}

// TitleMatch mirrors TitleMatch.
type TitleMatch struct {
	Matched      bool    `json:"matched"`
	Score        int     `json:"score"`
	MatchedTitle *string `json:"matchedTitle,omitempty"`
	YearMatched  *bool   `json:"yearMatched,omitempty"`
	Reason       string  `json:"reason"`
}

// MatchTitle evaluates release title similarity against a target.
func MatchTitle(releaseTitle string, target TitleTarget, releaseYear *int) TitleMatch {
	seen := map[string]bool{}
	candidates := []string{}
	for _, title := range append(append([]string{}, target.Titles...), target.Aliases...) {
		if title == "" || seen[title] {
			continue
		}
		seen[title] = true
		candidates = append(candidates, title)
	}
	rel := NormalizeTitle(releaseTitle)
	relKey := RomanizedKey(releaseTitle)
	relWords := map[string]bool{}
	for _, word := range strings.Fields(rel) {
		relWords[word] = true
	}
	best := TitleMatch{Matched: false, Score: 0, Reason: "no title candidates"}
	for _, candidate := range candidates {
		normTitle := NormalizeTitle(candidate)
		if normTitle == "" {
			continue
		}
		score := 0
		reason := ""
		if rel == normTitle {
			score = 100
			reason = "exact title match"
		} else if relKey == RomanizedKey(candidate) {
			score = 85
			reason = "title match ignoring romanization"
		} else if strings.Contains(rel, normTitle) && len(normTitle) >= 4 {
			prefix := strings.HasPrefix(rel, normTitle+" ")
			if prefix {
				score = 85
				reason = "release title starts with known title"
			} else {
				score = 70
				reason = "release title contains known title"
			}
		} else {
			allWords := strings.Fields(normTitle)
			words := make([]string, 0, len(allWords))
			for _, word := range allWords {
				if len(word) >= 3 {
					words = append(words, word)
				}
			}
			matches := 0
			for _, word := range words {
				if relWords[word] {
					matches++
				}
			}
			denominator := len(words)
			if denominator < 1 {
				denominator = 1
			}
			overlap := float64(matches) / float64(denominator)
			fanShort := len(relWords) == 1 && len(words) <= 4
			if fanShort {
				foundDistinctive := false
				for _, word := range words {
					if relWords[word] && len(word) >= 5 {
						foundDistinctive = true
						break
					}
				}
				fanShort = foundDistinctive
			}
			if fanShort {
				score = 75
				reason = fmt.Sprintf("release title is a distinctive word of %q", candidate)
			} else if len(words) > 0 && overlap >= 0.8 {
				if len(words) == 1 {
					score = 75
				} else {
					score = 65
				}
				reason = fmt.Sprintf("%d%% of title words present", int(math.Round(overlap*100)))
			} else if overlap >= 0.5 {
				score = 45
				reason = fmt.Sprintf("%d%% of title words present", int(math.Round(overlap*100)))
			}
		}
		if score == 0 {
			continue
		}
		var yearMatched *bool
		if target.Year != nil && releaseYear != nil {
			matched := math.Abs(float64(*target.Year-*releaseYear)) <= 1
			yearMatched = &matched
			if matched {
				score = min(100, score+5)
			} else {
				score = max(0, score-30)
				reason += fmt.Sprintf(", year mismatch (%d vs %d)", *releaseYear, *target.Year)
			}
			if matched {
				reason += ", year matches"
			}
		}
		if score > best.Score {
			title := candidate
			best = TitleMatch{Matched: score >= 55, Score: score, MatchedTitle: &title, YearMatched: yearMatched, Reason: reason}
		}
	}
	return best
}

// EpisodePoint maps an absolute episode to a season/episode pair.
type EpisodePoint struct {
	Season  int `json:"season"`
	Episode int `json:"episode"`
}

// EpisodeTarget describes the wanted episodes for a release.
type EpisodeTarget struct {
	Season                int                  `json:"season"`
	Episodes              []int                `json:"episodes"`
	AbsoluteNumbers       map[int]EpisodePoint `json:"absoluteNumbers,omitempty"`
	SeasonOffsets         map[int]int          `json:"seasonOffsets,omitempty"`
	SeasonPackAllowed     bool                 `json:"seasonPackAllowed,omitempty"`
	CompleteSeriesAllowed bool                 `json:"completeSeriesAllowed,omitempty"`
}

// EpisodeMatch mirrors EpisodeMatch.
type EpisodeMatch struct {
	Matched      bool   `json:"matched"`
	Season       *int   `json:"season,omitempty"`
	Episodes     []int  `json:"episodes"`
	IsSeasonPack bool   `json:"isSeasonPack"`
	Reason       string `json:"reason"`
}

// MatchEpisodes matches a parsed release against wanted episodes.
func MatchEpisodes(rel release.ParsedRelease, target EpisodeTarget) EpisodeMatch {
	wanted := map[string]bool{}
	for _, ep := range target.Episodes {
		wanted[fmt.Sprintf("%d:%d", target.Season, ep)] = true
	}
	targetSeason := target.Season
	if rel.IsCompleteSeries {
		if !target.CompleteSeriesAllowed {
			return EpisodeMatch{Matched: false, Episodes: []int{}, IsSeasonPack: true, Reason: "complete-series pack rejected: only part of the item is missing"}
		}
		return EpisodeMatch{Matched: true, Season: &targetSeason, Episodes: append([]int{}, target.Episodes...), IsSeasonPack: true, Reason: "complete-series pack (whole item missing)"}
	}
	if rel.IsBatch {
		if rel.Season != nil && *rel.Season == target.Season && target.SeasonPackAllowed {
			return EpisodeMatch{Matched: true, Season: &targetSeason, Episodes: append([]int{}, target.Episodes...), IsSeasonPack: true, Reason: "batch pack (whole season missing)"}
		}
		if target.CompleteSeriesAllowed {
			return EpisodeMatch{Matched: true, Season: &targetSeason, Episodes: append([]int{}, target.Episodes...), IsSeasonPack: true, Reason: "batch pack (whole item missing)"}
		}
		return EpisodeMatch{Matched: false, Episodes: []int{}, IsSeasonPack: true, Reason: "batch/pack rejected: it covers more than the missing episodes"}
	}
	if rel.IsSeasonPack {
		if rel.Season != nil && *rel.Season == target.Season {
			if !target.SeasonPackAllowed {
				return EpisodeMatch{Matched: false, Episodes: []int{}, IsSeasonPack: true, Reason: "season pack rejected: only part of the season is missing"}
			}
			return EpisodeMatch{Matched: true, Season: &targetSeason, Episodes: append([]int{}, target.Episodes...), IsSeasonPack: true, Reason: "season pack (whole season missing)"}
		}
		seasonLabel := "?"
		if rel.Season != nil {
			seasonLabel = fmt.Sprintf("%d", *rel.Season)
		}
		return EpisodeMatch{Matched: false, Episodes: []int{}, IsSeasonPack: true, Reason: fmt.Sprintf("season pack S%s ≠ S%d", seasonLabel, target.Season)}
	}
	found := []int{}
	via := []string{}
	for _, ep := range rel.Episodes {
		if rel.Season != nil && wanted[fmt.Sprintf("%d:%d", *rel.Season, ep)] {
			found = append(found, ep)
			via = append(via, fmt.Sprintf("S%dE%d", *rel.Season, ep))
			continue
		}
		if rel.Season == nil && containsInt(target.Episodes, ep) {
			found = append(found, ep)
			via = append(via, fmt.Sprintf("E%d (unmarked season)", ep))
			continue
		}
		if rel.Season != nil && target.SeasonOffsets != nil && target.AbsoluteNumbers != nil {
			if offset, ok := target.SeasonOffsets[*rel.Season]; ok {
				absolute := offset + ep
				if mapped, ok := target.AbsoluteNumbers[absolute]; ok && wanted[fmt.Sprintf("%d:%d", mapped.Season, mapped.Episode)] {
					found = append(found, mapped.Episode)
					via = append(via, fmt.Sprintf("S%dE%d=abs %d", *rel.Season, ep, absolute))
					continue
				}
			}
		}
		if target.AbsoluteNumbers != nil {
			if mapped, ok := target.AbsoluteNumbers[ep]; ok && wanted[fmt.Sprintf("%d:%d", mapped.Season, mapped.Episode)] {
				found = append(found, mapped.Episode)
				via = append(via, fmt.Sprintf("abs %d→S%dE%d", ep, mapped.Season, mapped.Episode))
			}
		}
	}
	if len(found) == 0 {
		return EpisodeMatch{Matched: false, Episodes: []int{}, IsSeasonPack: false, Reason: "release episodes do not match any requested episode"}
	}
	deduped := []int{}
	seen := map[int]bool{}
	for _, ep := range found {
		if !seen[ep] {
			seen[ep] = true
			deduped = append(deduped, ep)
		}
	}
	return EpisodeMatch{Matched: true, Season: &targetSeason, Episodes: deduped, IsSeasonPack: false, Reason: "matched " + strings.Join(via, ", ")}
}

func containsInt(list []int, wanted int) bool {
	for _, item := range list {
		if item == wanted {
			return true
		}
	}
	return false
}
