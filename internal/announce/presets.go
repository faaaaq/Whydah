// Package announce ports packages/core/src/announce.
package announce

import (
	"strconv"
	"strings"

	"github.com/faaaaq/whydah/internal/filters"
)

// IrcCandidate is one host port/TLS option.
type IrcCandidate struct {
	Port int  `json:"port"`
	TLS  bool `json:"tls"`
}

// TrackerDetails describes how to derive torrent download URLs from details pages.
type TrackerDetails struct {
	Pattern          string `json:"pattern"`
	DownloadTemplate string `json:"downloadTemplate"`
}

// TrackerIrcPreset describes a tracker's IRC announce channel.
type TrackerIrcPreset struct {
	ID              string          `json:"id"`
	Name            string          `json:"name"`
	Host            string          `json:"host"`
	Candidates      []IrcCandidate  `json:"candidates"`
	Channels        []string        `json:"channels"`
	RequiresAccount bool            `json:"requiresAccount"`
	NickPrefix      string          `json:"nickPrefix"`
	Regex           string          `json:"regex,omitempty"`
	Details         *TrackerDetails `json:"details,omitempty"`
	Notes           []string        `json:"notes"`
}

// FilterPreset is a named announcement filter template.
type FilterPreset struct {
	Key         string       `json:"key"`
	Name        string       `json:"name"`
	Description string       `json:"description"`
	Filter      filters.Node `json:"filter"`
}

// TrackerIrcPresets mirrors TRACKER_IRC_PRESETS.
var TrackerIrcPresets = []TrackerIrcPreset{
	{
		ID: "iptorrents", Name: "IPTorrents", Host: "irc.iptorrents.com",
		Candidates:      []IrcCandidate{{Port: 6697, TLS: true}, {Port: 6667, TLS: false}},
		Channels:        []string{"#ipt.announce"},
		RequiresAccount: false,
		NickPrefix:      "whydah",
		Regex:           `^\s*\[(?<category>[^\]]+)\]\s*(?<title>.+?)\s*-\s*(?<url>https?://\S+?)\s*-\s*(?<size>[\d.,]+\s*[KMGT]i?B)\s*$`,
		Details:         &TrackerDetails{Pattern: `details\.php\?id=(\d+)`, DownloadTemplate: "https://iptorrents.com/download.php?torrent={id}"},
		Notes: []string{
			"The announce channel is read-only and needs no account.",
			"Whydah uses a unique nickname and answers keepalives automatically.",
		},
	},
}

// IrcPreset looks up a tracker IRC preset by id.
func IrcPreset(id *string) *TrackerIrcPreset {
	if id == nil || *id == "" {
		return nil
	}
	for i := range TrackerIrcPresets {
		if TrackerIrcPresets[i].ID == *id {
			return &TrackerIrcPresets[i]
		}
	}
	return nil
}

// PresetNick mirrors presetNick.
func PresetNick(preset TrackerIrcPreset, seed string) string {
	var hash uint32
	for _, char := range seed {
		hash = hash*31 + uint32(char)
	}
	suffix := strconv.FormatUint(uint64(hash%1_679_616), 36)
	for len(suffix) < 4 {
		suffix = "0" + suffix
	}
	return preset.NickPrefix + "_" + suffix
}

// FilterPresets mirrors FILTER_PRESETS.
var FilterPresets = []FilterPreset{
	{
		Key: "anime-dual-1080", Name: "Anime - dual audio, 1080p+", Description: "Dual-audio anime at 1080p or better, uncensored preferred.",
		Filter: filters.Node{Type: "group", Logic: "and", Children: []filters.Node{
			{Type: "condition", Field: "category", Operator: "in", Value: []any{"5070"}},
			{Type: "condition", Field: "dualAudio", Operator: "is", Value: true},
			{Type: "condition", Field: "resolution", Operator: "greaterThan", Value: 719},
		}},
	},
	{
		Key: "movies-2160-hdr", Name: "Movies - 4K HDR", Description: "2160p HDR/DV movie releases.",
		Filter: filters.Node{Type: "group", Logic: "and", Children: []filters.Node{
			{Type: "condition", Field: "category", Operator: "in", Value: []any{"2040", "2045"}},
			{Type: "condition", Field: "resolution", Operator: "is", Value: 2160},
			{Type: "condition", Field: "hdr", Operator: "in", Value: []any{"hdr10", "dolby_vision", "hdr10_plus"}},
		}},
	},
	{
		Key: "tv-weekly-1080", Name: "TV - weekly 1080p WEB", Description: "New 1080p WEB episodes.",
		Filter: filters.Node{Type: "group", Logic: "and", Children: []filters.Node{
			{Type: "condition", Field: "category", Operator: "in", Value: []any{"5030", "5040"}},
			{Type: "condition", Field: "resolution", Operator: "is", Value: 1080},
			{Type: "condition", Field: "age", Operator: "lessThan", Value: 7},
		}},
	},
	{
		Key: "freeleech-only", Name: "Freeleech only", Description: "Only grab freeleech releases.",
		Filter: filters.Node{Type: "condition", Field: "freeleech", Operator: "is", Value: true},
	},
}

func hasPresetKey(key, substring string) bool {
	return strings.Contains(key, substring)
}
