package music

import (
	"math"
	"sort"
	"strings"
)

type versionEntry struct {
	key      string
	patterns []string
}

var versionTable = []versionEntry{
	{key: "radio edit", patterns: []string{"radio edit", "radio-edit"}},
	{key: "sped up", patterns: []string{"sped up", "speed up", "sped-up", "nightcore"}},
	{key: "instrumental", patterns: []string{"instrumental"}},
	{key: "acoustic", patterns: []string{"acoustic"}},
	{key: "remastered", patterns: []string{"remaster", "remastered"}},
	{key: "deluxe", patterns: []string{"deluxe"}},
	{key: "extended", patterns: []string{"extended"}},
	{key: "remix", patterns: []string{"remix"}},
	{key: "cover", patterns: []string{"cover"}},
	{key: "live", patterns: []string{"live"}},
	{key: "demo", patterns: []string{"demo"}},
}

var releaseQualifiers = map[string]bool{"remastered": true, "deluxe": true}

func normalizeQualifierInput(value string) string {
	text := strings.ToLower(value)
	replacer := strings.NewReplacer("_", " ", "-", " ", "\u2010", " ", "\u2011", " ", "\u2012", " ", "\u2013", " ", "\u2014", " ", "\u2015", " ", "(", " ", ")", " ", "[", " ", "]", " ", "{", " ", "}", " ", ",", " ")
	text = replacer.Replace(text)
	return strings.Join(strings.Fields(text), " ")
}

func containsWholeWords(haystack, needle string) bool {
	if needle == "" {
		return false
	}
	index := 0
	for {
		found := strings.Index(haystack[index:], needle)
		if found < 0 {
			return false
		}
		found += index
		before := ""
		if found > 0 {
			before = haystack[found-1 : found]
		}
		after := ""
		if found+len(needle) < len(haystack) {
			after = haystack[found+len(needle) : found+len(needle)+1]
		}
		boundary := func(ch string) bool { return ch == "" || ch == " " }
		if boundary(before) && boundary(after) {
			return true
		}
		index = found + 1
	}
}

// AudioVersionQualifiers mirrors audioVersionQualifiers.
func AudioVersionQualifiers(value string) []string {
	text := normalizeQualifierInput(value)
	if text == "" {
		return []string{}
	}
	found := map[string]bool{}
	for _, entry := range versionTable {
		for _, pattern := range entry.patterns {
			if containsWholeWords(text, normalizeQualifierInput(pattern)) {
				found[entry.key] = true
				break
			}
		}
	}
	out := []string{}
	for _, entry := range versionTable {
		if found[entry.key] {
			out = append(out, entry.key)
		}
	}
	return out
}

func recordingQualifiers(list []string) []string {
	out := []string{}
	for _, item := range list {
		if !releaseQualifiers[item] {
			out = append(out, item)
		}
	}
	return out
}

func stripDecorations(value string) string {
	var out strings.Builder
	depthRound, depthSquare := 0, 0
	for _, r := range value {
		switch r {
		case '(':
			depthRound++
		case ')':
			if depthRound > 0 {
				depthRound--
			}
		case '[':
			depthSquare++
		case ']':
			if depthSquare > 0 {
				depthSquare--
			}
		default:
			if depthRound == 0 && depthSquare == 0 {
				out.WriteRune(r)
			}
		}
	}
	return strings.TrimSpace(out.String())
}

// AudioCandidateMatchesTitle mirrors audioCandidateMatchesTitle.
func AudioCandidateMatchesTitle(candidateTitle, requestedTitle string) bool {
	requested := NormalizeMatchName(stripDecorations(requestedTitle))
	if requested == "" {
		return true
	}
	compactRequested := strings.Join(strings.Fields(requested), "")
	candidate := NormalizeMatchName(stripDecorations(candidateTitle))
	tokens := strings.Fields(candidate)
	if len(tokens) == 0 {
		return false
	}
	for start := 0; start < len(tokens); start++ {
		acc := ""
		for end := start; end < len(tokens); end++ {
			acc += tokens[end]
			if acc == compactRequested {
				return true
			}
			if len(acc) > len(compactRequested) {
				break
			}
		}
	}
	return false
}

func normalizeChannel(value string) string {
	text := strings.TrimSpace(strings.ToLower(value))
	for _, suffix := range []string{" - topic", " vevo", " official"} {
		if strings.HasSuffix(text, suffix) {
			text = strings.TrimSpace(text[:len(text)-len(suffix)])
		}
	}
	return strings.Join(strings.Fields(NormalizeMatchName(text)), "")
}

// AudioChannelMatchesArtist mirrors audioChannelMatchesArtist.
func AudioChannelMatchesArtist(channel, artist string) bool {
	ch := normalizeChannel(channel)
	artistKey := strings.Join(strings.Fields(NormalizeMatchName(artist)), "")
	if ch == "" || artistKey == "" {
		return false
	}
	if ch == artistKey {
		return true
	}
	return len(artistKey) >= 4 && strings.Contains(ch, artistKey)
}

func isCollaboration(title string) bool {
	normalized := " " + NormalizeMatchName(title) + " "
	return strings.Contains(normalized, " feat ") || strings.Contains(normalized, " ft ") || strings.Contains(normalized, " featuring ") || strings.Contains(normalized, " with ")
}

// EvaluateAudioCandidates mirrors evaluateAudioCandidates.
func EvaluateAudioCandidates(candidates []AudioCandidate, request AudioMatchRequest) CandidateSelection {
	requestedVersionSource := request.Title
	if strings.TrimSpace(request.Version) != "" {
		requestedVersionSource = request.Version
	}
	requestedVersion := AudioVersionQualifiers(requestedVersionSource)
	requestedRecording := recordingQualifiers(requestedVersion)
	expectedSeconds := int(request.DurationMs / 1000)
	decisions := make([]CandidateDecision, 0, len(candidates))
	for _, candidate := range candidates {
		reasons := []string{}
		score := 100
		eligible := true
		if !AudioCandidateMatchesTitle(candidate.Title, request.Title) {
			reasons = append(reasons, "Title is not a compatible match.")
			decisions = append(decisions, CandidateDecision{Candidate: candidate, Score: 0, Reasons: reasons, Eligible: false})
			continue
		}
		candidateVersion := AudioVersionQualifiers(candidate.Title)
		candidateRecording := recordingQualifiers(candidateVersion)
		if strings.Join(candidateRecording, ",") != strings.Join(requestedRecording, ",") {
			reasons = append(reasons, "Recording version qualifiers conflict.")
			decisions = append(decisions, CandidateDecision{Candidate: candidate, Score: 0, Reasons: reasons, Eligible: false})
			continue
		}
		if strings.Join(candidateVersion, ",") == strings.Join(requestedVersion, ",") {
			score += 40
			reasons = append(reasons, "Version qualifiers agree (+40).")
		} else {
			reasons = append(reasons, "Release-variant qualifiers only; recording matches.")
		}
		if strings.TrimSpace(candidate.Channel) != "" && strings.TrimSpace(request.Artist) != "" {
			if AudioChannelMatchesArtist(candidate.Channel, request.Artist) {
				score += 20
				reasons = append(reasons, "Channel matches artist (+20).")
			} else if isCollaboration(request.Title) {
				reasons = append(reasons, "Collaboration title; channel is neutral.")
			} else {
				reasons = append(reasons, "Channel conflicts with artist.")
				decisions = append(decisions, CandidateDecision{Candidate: candidate, Score: 0, Reasons: reasons, Eligible: false})
				continue
			}
		} else {
			reasons = append(reasons, "Channel or artist missing; neutral.")
		}
		var durationDifference *int
		if expectedSeconds > 0 && candidate.DurationSeconds > 0 {
			diff := candidate.DurationSeconds - expectedSeconds
			if diff < 0 {
				diff = -diff
			}
			durationDifference = &diff
			if diff > 10 {
				reasons = append(reasons, "Duration differs by "+itoa(diff)+"s, beyond the 10-second tolerance.")
				decisions = append(decisions, CandidateDecision{Candidate: candidate, Score: 0, Reasons: reasons, Eligible: false, DurationDifferenceSeconds: durationDifference})
				continue
			}
			score += 20 - diff
			reasons = append(reasons, "Duration within tolerance (+"+itoa(20-diff)+").")
		} else {
			reasons = append(reasons, "Duration missing; neutral.")
		}
		decisions = append(decisions, CandidateDecision{Candidate: candidate, Score: score, Reasons: reasons, Eligible: eligible, DurationDifferenceSeconds: durationDifference})
	}
	sort.SliceStable(decisions, func(i, j int) bool {
		if decisions[i].Eligible != decisions[j].Eligible {
			return decisions[i].Eligible
		}
		if decisions[i].Score != decisions[j].Score {
			return decisions[i].Score > decisions[j].Score
		}
		return decisions[i].Candidate.ID < decisions[j].Candidate.ID
	})
	eligible := []CandidateDecision{}
	for _, decision := range decisions {
		if decision.Eligible {
			eligible = append(eligible, decision)
		}
	}
	if len(eligible) == 0 {
		return CandidateSelection{Chosen: nil, Reason: "No candidate has compatible title, artist, version and duration evidence. Review the returned candidates.", Decisions: decisions}
	}
	if len(eligible) > 1 && eligible[0].Score == eligible[1].Score {
		return CandidateSelection{Chosen: nil, Reason: "Multiple candidates have equally strong evidence. Choose a source explicitly; search order is not used to decide.", Decisions: decisions}
	}
	chosen := eligible[0].Candidate
	return CandidateSelection{Chosen: &chosen, Reason: "One candidate has the strongest compatible evidence.", Decisions: decisions}
}

var _ = math.Floor
