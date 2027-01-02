// Package quality ports packages/core/src/quality.
package quality

import "github.com/faaaaq/whydah/internal/release"

// QualityDefinition mirrors QualityDefinition in quality/definitions.ts.
type QualityDefinition struct {
	ID        int                              `json:"id"`
	Name      string                           `json:"name"`
	Rank      int                              `json:"rank"`
	MinSizeMb int                              `json:"minSizeMb"`
	MaxSizeMb int                              `json:"maxSizeMb"`
	Match     func(release.ParsedRelease) bool `json:"-"`
}

var sourceOrder = []string{"hdtv", "sdtv", "dvd", "webrip", "webdl", "bluray"}

func sourceIndex(source string) int {
	for i, entry := range sourceOrder {
		if entry == source {
			return i
		}
	}
	return -1
}

func matchBy(r release.ParsedRelease, resolution int, sources []string, maxResolution bool, remux *bool) bool {
	resOk := r.Resolution == resolution
	if maxResolution {
		resOk = r.Resolution <= resolution
	}
	if !resOk {
		return false
	}
	if remux != nil && r.IsRemux != *remux {
		return false
	}
	for _, source := range sources {
		if r.Source == source {
			return true
		}
	}
	if r.Source == "unknown" {
		if len(sources) == 0 {
			return false
		}
		tier := sources[0]
		return sourceIndex(tier) <= sourceIndex("webdl") && resolution >= 720
	}
	return false
}

func boolPtr(v bool) *bool { return &v }

// DefaultQualities mirrors DEFAULT_QUALITIES.
var DefaultQualities = []QualityDefinition{
	{ID: 0, Name: "Unknown", Rank: 0, MinSizeMb: 0, MaxSizeMb: 0, Match: func(release.ParsedRelease) bool { return true }},
	{ID: 1, Name: "SDTV", Rank: 1, MinSizeMb: 30, MaxSizeMb: 1500, Match: func(r release.ParsedRelease) bool { return matchBy(r, 480, []string{"hdtv", "sdtv"}, true, nil) }},
	{ID: 2, Name: "DVD", Rank: 2, MinSizeMb: 100, MaxSizeMb: 3000, Match: func(r release.ParsedRelease) bool { return matchBy(r, 480, []string{"dvd"}, true, nil) }},
	{ID: 3, Name: "WEBRip-480p", Rank: 3, MinSizeMb: 100, MaxSizeMb: 2500, Match: func(r release.ParsedRelease) bool { return matchBy(r, 480, []string{"webrip"}, true, nil) }},
	{ID: 4, Name: "HDTV-720p", Rank: 4, MinSizeMb: 300, MaxSizeMb: 6000, Match: func(r release.ParsedRelease) bool { return matchBy(r, 720, []string{"hdtv", "sdtv"}, false, nil) }},
	{ID: 5, Name: "WEBRip-720p", Rank: 5, MinSizeMb: 300, MaxSizeMb: 8000, Match: func(r release.ParsedRelease) bool { return matchBy(r, 720, []string{"webrip"}, false, nil) }},
	{ID: 6, Name: "WEB-DL-720p", Rank: 6, MinSizeMb: 300, MaxSizeMb: 10000, Match: func(r release.ParsedRelease) bool { return matchBy(r, 720, []string{"webdl"}, false, nil) }},
	{ID: 7, Name: "Bluray-720p", Rank: 7, MinSizeMb: 1000, MaxSizeMb: 15000, Match: func(r release.ParsedRelease) bool { return matchBy(r, 720, []string{"bluray"}, false, boolPtr(false)) }},
	{ID: 8, Name: "HDTV-1080p", Rank: 8, MinSizeMb: 500, MaxSizeMb: 12000, Match: func(r release.ParsedRelease) bool { return matchBy(r, 1080, []string{"hdtv", "sdtv"}, false, nil) }},
	{ID: 9, Name: "WEBRip-1080p", Rank: 9, MinSizeMb: 500, MaxSizeMb: 20000, Match: func(r release.ParsedRelease) bool { return matchBy(r, 1080, []string{"webrip"}, false, nil) }},
	{ID: 10, Name: "WEB-DL-1080p", Rank: 10, MinSizeMb: 500, MaxSizeMb: 25000, Match: func(r release.ParsedRelease) bool { return matchBy(r, 1080, []string{"webdl"}, false, nil) }},
	{ID: 11, Name: "Bluray-1080p", Rank: 11, MinSizeMb: 2000, MaxSizeMb: 40000, Match: func(r release.ParsedRelease) bool { return matchBy(r, 1080, []string{"bluray"}, false, boolPtr(false)) }},
	{ID: 12, Name: "Remux-1080p", Rank: 12, MinSizeMb: 8000, MaxSizeMb: 120000, Match: func(r release.ParsedRelease) bool {
		return matchBy(r, 1080, []string{"bluray", "remux"}, false, boolPtr(true))
	}},
	{ID: 13, Name: "HDTV-2160p", Rank: 13, MinSizeMb: 2000, MaxSizeMb: 40000, Match: func(r release.ParsedRelease) bool { return matchBy(r, 2160, []string{"hdtv", "sdtv"}, false, nil) }},
	{ID: 14, Name: "WEBRip-2160p", Rank: 14, MinSizeMb: 2000, MaxSizeMb: 60000, Match: func(r release.ParsedRelease) bool { return matchBy(r, 2160, []string{"webrip"}, false, nil) }},
	{ID: 15, Name: "WEB-DL-2160p", Rank: 15, MinSizeMb: 2000, MaxSizeMb: 80000, Match: func(r release.ParsedRelease) bool { return matchBy(r, 2160, []string{"webdl"}, false, nil) }},
	{ID: 16, Name: "Bluray-2160p", Rank: 16, MinSizeMb: 4000, MaxSizeMb: 120000, Match: func(r release.ParsedRelease) bool { return matchBy(r, 2160, []string{"bluray"}, false, boolPtr(false)) }},
	{ID: 17, Name: "Remux-2160p", Rank: 17, MinSizeMb: 15000, MaxSizeMb: 300000, Match: func(r release.ParsedRelease) bool {
		return matchBy(r, 2160, []string{"bluray", "remux"}, false, boolPtr(true))
	}},
}

// ResolveQuality returns the highest-ranked matching definition.
func ResolveQuality(r release.ParsedRelease, defs []QualityDefinition) QualityDefinition {
	if len(defs) == 0 {
		defs = DefaultQualities
	}
	best := defs[0]
	found := false
	for _, def := range defs {
		if def.ID <= 0 || def.Match == nil {
			continue
		}
		if def.Match(r) && (!found || def.Rank > best.Rank) {
			best = def
			found = true
		}
	}
	return best
}
