package metadata

import (
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Package-level indirections keep tests able to control environment lookups.
var getenv = os.Getenv

var leadingArticle = regexp.MustCompile(`(?i)^(the|a|an)\s+`)

// StripLeadingArticle mirrors stripLeadingArticle (sort-title.ts).
func StripLeadingArticle(title string) string {
	return strings.TrimSpace(leadingArticle.ReplaceAllString(title, ""))
}

// NormalizeSortTitle mirrors normalizeSortTitle (sort-title.ts).
func NormalizeSortTitle(title string) string {
	return strings.ToLower(StripLeadingArticle(title))
}

func normalizeSortTitle(title string) string { return NormalizeSortTitle(title) }

// SortLetter mirrors sortLetter (sort-title.ts).
func SortLetter(title string) string {
	normalized := NormalizeSortTitle(title)
	if normalized == "" {
		return "#"
	}
	first := normalized[0]
	if first >= 'a' && first <= 'z' {
		return strings.ToUpper(string(first))
	}
	return "#"
}

func yearOf(date string) *int {
	if len(date) < 4 {
		return nil
	}
	year, err := strconv.Atoi(date[:4])
	if err != nil || year <= 1800 {
		return nil
	}
	return &year
}

func pickMovieReleaseDates(payload *tmdbReleaseDatesPayload, region string) *MovieReleaseDates {
	if payload == nil {
		return nil
	}
	results := payload.Results
	var regional *struct {
		Iso3166      string `json:"iso_3166_1"`
		ReleaseDates []struct {
			ReleaseDate string `json:"release_date"`
			Type        int    `json:"type"`
		} `json:"release_dates"`
	}
	for i := range results {
		if results[i].Iso3166 == region {
			regional = &results[i]
			break
		}
	}
	pick := func(types []int) string {
		containsType := func(t int) bool {
			for _, candidate := range types {
				if candidate == t {
					return true
				}
			}
			return false
		}
		var dates []string
		if regional != nil {
			for _, d := range regional.ReleaseDates {
				if containsType(d.Type) && d.ReleaseDate != "" {
					dates = append(dates, d.ReleaseDate)
				}
			}
		}
		sort.Strings(dates)
		if len(dates) > 0 {
			return dates[0]
		}
		dates = dates[:0]
		for _, r := range results {
			for _, d := range r.ReleaseDates {
				if containsType(d.Type) && d.ReleaseDate != "" {
					dates = append(dates, d.ReleaseDate)
				}
			}
		}
		sort.Strings(dates)
		if len(dates) > 0 {
			return dates[0]
		}
		return ""
	}
	theatrical := pick([]int{2, 3})
	digital := pick([]int{4})
	physical := pick([]int{5})
	if theatrical == "" && digital == "" && physical == "" {
		return nil
	}
	return &MovieReleaseDates{Theatrical: theatrical, Digital: digital, Physical: physical}
}

func sortCollectionParts(parts []MetadataCollectionPart) {
	sort.SliceStable(parts, func(i, j int) bool {
		yi, yj := 0, 0
		if parts[i].Year != nil {
			yi = *parts[i].Year
		}
		if parts[j].Year != nil {
			yj = *parts[j].Year
		}
		if yi != yj {
			return yi < yj
		}
		return strings.ToLower(parts[i].Title) < strings.ToLower(parts[j].Title)
	})
}

func stringPtr(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func firstString(values ...*string) string {
	for _, value := range values {
		if value != nil {
			return *value
		}
	}
	return ""
}

func externalImdb(external *struct {
	ImdbID *string `json:"imdb_id"`
	TvdbID *int    `json:"tvdb_id"`
}) *string {
	if external == nil {
		return nil
	}
	return external.ImdbID
}

func externalImdbString(external *struct {
	TvdbID *int    `json:"tvdb_id"`
	ImdbID *string `json:"imdb_id"`
}) string {
	if external == nil || external.ImdbID == nil {
		return ""
	}
	return *external.ImdbID
}
