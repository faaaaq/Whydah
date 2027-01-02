// Package transcode ports packages/core/src/transcode (scope and service).
package transcode

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Scope values accepted by the transcode scope matcher.
const (
	ScopeItem    = "item"
	ScopeSeason  = "season"
	ScopeEpisode = "episode"
)

// ScopeRecord mirrors TranscodeScopeRecord from scope.ts.
type ScopeRecord struct {
	ID            string  `json:"id"`
	Path          string  `json:"path"`
	ParsedRelease *string `json:"parsed_release"`
	ParsedSeason  *int    `json:"parsed_season"`
	ParsedEpisode *int    `json:"parsed_episode"`
	EpSeason      *int    `json:"ep_season"`
	EpEpisode     *int    `json:"ep_episode"`
}

type parsedScopeRelease struct {
	Season   *int  `json:"season"`
	Episodes []int `json:"episodes"`
}

func intValue(value *int) (int, bool) {
	if value == nil {
		return 0, false
	}
	return *value, true
}

func firstInt(values ...*int) (int, bool) {
	for _, value := range values {
		if value != nil {
			return *value, true
		}
	}
	return 0, false
}

// FileMatchesTranscodeScope mirrors fileMatchesTranscodeScope in scope.ts.
func FileMatchesTranscodeScope(row ScopeRecord, scope string, season, episode *int) bool {
	if scope == ScopeItem {
		return true
	}
	var release *parsedScopeRelease
	if row.ParsedRelease != nil && *row.ParsedRelease != "" {
		var parsed parsedScopeRelease
		if err := json.Unmarshal([]byte(*row.ParsedRelease), &parsed); err == nil {
			release = &parsed
		}
	}
	var releaseSeason *int
	if release != nil {
		releaseSeason = release.Season
	}
	fileSeason, hasFileSeason := firstInt(row.EpSeason, row.ParsedSeason, releaseSeason)
	if scope == ScopeSeason {
		if season == nil {
			return false
		}
		if hasFileSeason && fileSeason == *season {
			return true
		}
		return releaseSeason != nil && *releaseSeason == *season
	}
	if episode == nil || season == nil {
		return false
	}
	if row.EpSeason != nil && row.EpEpisode != nil && *row.EpSeason == *season && *row.EpEpisode == *episode {
		return true
	}
	if !hasFileSeason || fileSeason != *season {
		return false
	}
	if row.ParsedEpisode != nil && *row.ParsedEpisode == *episode {
		return true
	}
	if release != nil {
		for _, candidate := range release.Episodes {
			if candidate == *episode {
				return true
			}
		}
	}
	return false
}

// TranscodeScopeLabel mirrors transcodeScopeLabel in scope.ts.
func TranscodeScopeLabel(scope string, season, episode *int) string {
	switch scope {
	case ScopeItem:
		return "all files"
	case ScopeSeason:
		value := 0
		if season != nil {
			value = *season
		}
		if value == 0 {
			return "Specials"
		}
		return fmt.Sprintf("Season %d", value)
	default:
		seasonValue := 0
		if season != nil {
			seasonValue = *season
		}
		episodeValue := 0
		if episode != nil {
			episodeValue = *episode
		}
		return fmt.Sprintf("S%02dE%02d", seasonValue, episodeValue)
	}
}

func pad2(value int) string {
	text := fmt.Sprintf("%d", value)
	if len(text) >= 2 {
		return text
	}
	return strings.Repeat("0", 2-len(text)) + text
}
