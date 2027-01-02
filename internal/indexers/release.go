package indexers

import (
	"math"
	"strings"

	"github.com/faaaaq/whydah/internal/downloads"
)

// BestTitleMatch mirrors bestTitleMatch in indexers/release.ts.
func BestTitleMatch(results []Result, title string) *Result {
	wanted := downloads.NormalizeTitle(title)
	if wanted == "" {
		if len(results) > 0 {
			match := results[0]
			return &match
		}
		return nil
	}
	var best *Result
	bestScore := 0
	wantedWords := strings.Fields(wanted)
	for i := range results {
		candidate := downloads.NormalizeTitle(results[i].Title)
		score := 0
		if candidate == wanted {
			score = 100
		} else if strings.Contains(candidate, wanted) || strings.Contains(wanted, candidate) {
			score = 80
		} else {
			tokens := map[string]bool{}
			for _, token := range strings.Split(candidate, " ") {
				tokens[token] = true
			}
			overlap := 0
			for _, word := range wantedWords {
				if tokens[word] {
					overlap++
				}
			}
			denominator := len(wantedWords)
			if denominator < 1 {
				denominator = 1
			}
			ratio := float64(overlap) / float64(denominator)
			if ratio >= 0.7 {
				score = int(math.Round(ratio * 60))
			}
		}
		if score > 0 && (best == nil || score > bestScore) {
			match := results[i]
			best = &match
			bestScore = score
		}
	}
	return best
}
