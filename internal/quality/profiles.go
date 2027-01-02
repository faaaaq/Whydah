package quality

// QualityProfile mirrors QualityProfile in quality/profiles.ts.
type QualityProfile struct {
	ID                   string         `json:"id"`
	Name                 string         `json:"name"`
	ParentID             *string        `json:"parentId,omitempty"`
	Items                []int          `json:"items"`
	CutoffQualityID      *int           `json:"cutoffQualityId"`
	UpgradeAllowed       bool           `json:"upgradeAllowed"`
	MinSizeMb            *float64       `json:"minSizeMb"`
	MaxSizeMb            *float64       `json:"maxSizeMb"`
	CustomFormatScores   map[string]int `json:"customFormatScores"`
	MinCustomFormatScore *int           `json:"minCustomFormatScore,omitempty"`
}

func intPtr(v int) *int { return &v }

// DefaultProfiles mirrors DEFAULT_PROFILES without IDs.
var DefaultProfiles = []QualityProfile{
	{Name: "HD-1080p", Items: []int{9, 10, 11, 12, 8}, CutoffQualityID: intPtr(11), UpgradeAllowed: true, CustomFormatScores: map[string]int{}},
	{Name: "Ultra-HD", Items: []int{17, 16, 15, 14, 13, 12, 11, 10, 9}, CutoffQualityID: intPtr(16), UpgradeAllowed: true, CustomFormatScores: map[string]int{}},
	{Name: "Anime – Dual Audio 1080p", Items: []int{11, 10, 9, 12}, CutoffQualityID: intPtr(11), UpgradeAllowed: true, CustomFormatScores: map[string]int{}, MinCustomFormatScore: intPtr(0)},
	{Name: "Any", Items: []int{}, CutoffQualityID: nil, UpgradeAllowed: false, CustomFormatScores: map[string]int{}},
}

// ResolveProfile resolves a profile's parent chain.
func ResolveProfile(profile QualityProfile, all map[string]QualityProfile) QualityProfile {
	return resolveProfile(profile, all, map[string]bool{})
}

func resolveProfile(profile QualityProfile, all map[string]QualityProfile, seen map[string]bool) QualityProfile {
	if profile.ParentID == nil || *profile.ParentID == "" || seen[profile.ID] {
		return cloneProfile(profile)
	}
	seen[profile.ID] = true
	parent, ok := all[*profile.ParentID]
	if !ok {
		return cloneProfile(profile)
	}
	merged := resolveProfile(parent, all, seen)
	result := cloneProfile(merged)
	result.ID = profile.ID
	result.Name = profile.Name
	result.ParentID = profile.ParentID
	result.CutoffQualityID = profile.CutoffQualityID
	result.UpgradeAllowed = profile.UpgradeAllowed
	result.MinSizeMb = profile.MinSizeMb
	result.MaxSizeMb = profile.MaxSizeMb
	result.MinCustomFormatScore = profile.MinCustomFormatScore
	if len(profile.Items) > 0 {
		result.Items = append([]int{}, profile.Items...)
	}
	scores := map[string]int{}
	for key, value := range merged.CustomFormatScores {
		scores[key] = value
	}
	for key, value := range profile.CustomFormatScores {
		scores[key] = value
	}
	result.CustomFormatScores = scores
	return result
}

func cloneProfile(profile QualityProfile) QualityProfile {
	out := profile
	out.Items = append([]int{}, profile.Items...)
	if out.Items == nil {
		out.Items = []int{}
	}
	if profile.ParentID != nil {
		v := *profile.ParentID
		out.ParentID = &v
	}
	if profile.CutoffQualityID != nil {
		v := *profile.CutoffQualityID
		out.CutoffQualityID = &v
	}
	if profile.MinSizeMb != nil {
		v := *profile.MinSizeMb
		out.MinSizeMb = &v
	}
	if profile.MaxSizeMb != nil {
		v := *profile.MaxSizeMb
		out.MaxSizeMb = &v
	}
	if profile.MinCustomFormatScore != nil {
		v := *profile.MinCustomFormatScore
		out.MinCustomFormatScore = &v
	}
	scores := map[string]int{}
	for key, value := range profile.CustomFormatScores {
		scores[key] = value
	}
	out.CustomFormatScores = scores
	return out
}

// IsUpgrade mirrors isUpgrade in quality/profiles.ts.
func IsUpgrade(profile QualityProfile, candidateRank, existingRank, candidateFormatScore, existingFormatScore int, qualities []QualityDefinition) bool {
	if !profile.UpgradeAllowed {
		return false
	}
	if profile.CutoffQualityID != nil {
		for _, def := range qualities {
			if def.ID == *profile.CutoffQualityID && existingRank >= def.Rank {
				return false
			}
		}
	}
	if candidateRank != existingRank {
		return candidateRank > existingRank
	}
	return candidateFormatScore > existingFormatScore
}
