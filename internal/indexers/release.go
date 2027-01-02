package indexers

import (
	"math"
	"strconv"
	"strings"

	"github.com/faaaaq/whydah/internal/downloads"
	"github.com/faaaaq/whydah/internal/release"
)

// ToParsedRelease converts an indexer result into a ParsedRelease.
func ToParsedRelease(result Result, knownTitles []string) release.ParsedRelease {
	anime := false
	for _, category := range result.Categories {
		if category == 5070 || (category >= 5000 && category < 6000) {
			anime = true
			break
		}
	}
	parsed := release.ParseReleaseName(result.Title, release.ParseContext{KnownTitles: knownTitles, Anime: anime})
	parsed.SizeBytes = result.Size
	publishDate := result.PublishDate
	parsed.PublishDate = &publishDate
	if result.DownloadURL != "" {
		downloadURL := result.DownloadURL
		parsed.DownloadURL = &downloadURL
	}
	if result.MagnetURL != "" {
		magnetURL := result.MagnetURL
		parsed.MagnetURL = &magnetURL
	}
	if result.InfoHash != "" {
		infoHash := result.InfoHash
		parsed.InfoHash = &infoHash
	}
	if result.IndexerID != "" {
		indexerID := result.IndexerID
		parsed.IndexerID = &indexerID
	}
	if result.IndexerName != "" {
		indexerName := result.IndexerName
		parsed.IndexerName = &indexerName
	}
	parsed.IndexerFlags = result.Flags
	parsed.Categories = result.Categories
	parsed.Freeleech = result.Freeleech
	attributes := map[string]string{}
	for key, value := range parsed.Attributes {
		attributes[key] = value
	}
	for key, value := range result.Attributes {
		attributes[key] = value
	}
	if result.Seeders != nil {
		attributes["seeders"] = strconv.Itoa(*result.Seeders)
	}
	if result.Leechers != nil {
		attributes["peers"] = strconv.Itoa(*result.Leechers)
	}
	parsed.Attributes = attributes
	return parsed
}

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
