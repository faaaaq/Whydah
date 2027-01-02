package music

import (
	"fmt"
	"math"
	"strings"
)

// TranscodeDecision mirrors transcode.ts.
type TranscodeDecision struct {
	Needed  bool   `json:"needed"`
	Reason  string `json:"reason"`
	Skipped string `json:"skipped,omitempty"`
}

var codecFormat = map[string]string{
	"flac": "flac", "mp3": "mp3", "aac": "m4a", "opus": "ogg", "ogg": "ogg",
	"vorbis": "ogg", "wav": "wav", "aiff": "aiff", "alac": "m4a",
}

// DecideConversion mirrors decideConversion.
func DecideConversion(format string, bitrateKbps int, profile MusicQualityProfile) TranscodeDecision {
	if profile.Codec == CodecOriginal {
		return TranscodeDecision{Needed: false, Reason: "The original profile keeps the source unchanged."}
	}
	sourceFormat := strings.ToLower(format)
	sourceLossless := IsLosslessFormat(sourceFormat)
	if profile.RequireLossless != nil && *profile.RequireLossless && !sourceLossless {
		return TranscodeDecision{Needed: false, Reason: "The source is lossy and this profile requires a lossless source.", Skipped: "lossless_required"}
	}
	if profile.Codec == CodecFLAC {
		if sourceFormat == "flac" {
			return TranscodeDecision{Needed: false, Reason: "The source is already FLAC."}
		}
		return TranscodeDecision{Needed: true, Reason: "Convert to FLAC."}
	}
	sameFamily := codecFormat[sourceFormat] == string(profile.Codec) || sourceFormat == string(profile.Codec)
	if sameFamily {
		if sourceLossless {
			return TranscodeDecision{Needed: false, Reason: "The source is already lossless; keep it."}
		}
		if bitrateKbps > 0 && profile.BitrateKbps > 0 && bitrateKbps <= profile.BitrateKbps {
			return TranscodeDecision{Needed: false, Reason: fmt.Sprintf("The source bitrate (%d kbps) already satisfies the %d kbps target.", bitrateKbps, profile.BitrateKbps)}
		}
		return TranscodeDecision{Needed: true, Reason: fmt.Sprintf("Re-encode %s to %s %d kbps.", sourceFormat, profile.Codec, profile.BitrateKbps)}
	}
	return TranscodeDecision{Needed: true, Reason: fmt.Sprintf("Convert %s to %s %d kbps.", sourceFormat, profile.Codec, profile.BitrateKbps)}
}

// MusicFfmpegOptions mirrors MusicFfmpegOptions.
type MusicFfmpegOptions struct {
	PreserveMetadata bool
}

// BuildMusicFfmpegArgs mirrors buildMusicFfmpegArgs.
func BuildMusicFfmpegArgs(source, destination string, profile MusicQualityProfile, opts MusicFfmpegOptions) []string {
	args := []string{"-hide_banner", "-loglevel", "error", "-nostdin", "-y", "-i", source}
	if !opts.PreserveMetadata {
		args = append(args, "-vn", "-sn", "-dn", "-map_metadata", "-1")
	} else if profile.Codec == CodecMP3 || profile.Codec == CodecFLAC {
		args = append(args, "-map_metadata", "0")
	}
	switch profile.Codec {
	case CodecFLAC:
		if opts.PreserveMetadata {
			args = append(args, "-map", "0:a", "-map", "0:v?", "-c:v", "copy", "-disposition:v", "attached_pic")
		} else {
			args = append(args, "-map", "0:a")
		}
		level := 8
		if profile.CompressionLevel != nil {
			level = *profile.CompressionLevel
		}
		args = append(args, "-c:a", "flac", "-compression_level", fmt.Sprint(level), "-f", "flac", destination)
	case CodecMP3:
		if opts.PreserveMetadata {
			args = append(args, "-map", "0:a", "-map", "0:v?", "-c:v", "copy", "-disposition:v", "attached_pic")
		} else {
			args = append(args, "-map", "0:a")
		}
		args = append(args, "-c:a", "libmp3lame")
		if profile.VBR != nil && *profile.VBR {
			q := 9 - int(math.Round(float64(profile.BitrateKbps)/320*9))
			if q < 0 {
				q = 0
			}
			if q > 9 {
				q = 9
			}
			args = append(args, "-q:a", fmt.Sprint(q))
		} else {
			args = append(args, "-b:a", fmt.Sprintf("%dk", profile.BitrateKbps))
		}
		args = append(args, "-f", "mp3", destination)
	case CodecAAC:
		args = append(args, "-vn", "-c:a", "aac", "-b:a", fmt.Sprintf("%dk", profile.BitrateKbps), "-f", "ipod", "-movflags", "+faststart", destination)
	case CodecOpus:
		args = append(args, "-vn", "-c:a", "libopus", "-b:a", fmt.Sprintf("%dk", profile.BitrateKbps), "-f", "ogg", destination)
	default:
		args = append(args, destination)
	}
	return args
}

// BuildStreamFfmpegArgs mirrors buildStreamFfmpegArgs.
func BuildStreamFfmpegArgs(codec string, bitrateKbps int, timeOffsetSeconds float64) []string {
	args := []string{"-hide_banner", "-loglevel", "error", "-nostdin", "-i", "pipe:0"}
	if timeOffsetSeconds > 0 {
		args = append(args, "-ss", formatNumber(timeOffsetSeconds))
	}
	args = append(args, "-vn", "-sn", "-dn", "-map_metadata", "-1")
	rate := 192
	if bitrateKbps > 0 {
		rate = int(math.Round(float64(bitrateKbps)))
		if rate < 1 {
			rate = 1
		}
		if rate > 320 {
			rate = 320
		}
	}
	rateText := fmt.Sprintf("%dk", rate)
	switch codec {
	case "mp3":
		args = append(args, "-c:a", "libmp3lame", "-b:a", rateText, "-f", "mp3", "pipe:1")
	case "flac":
		args = append(args, "-c:a", "flac", "-f", "flac", "pipe:1")
	case "aac":
		args = append(args, "-c:a", "aac", "-b:a", rateText, "-f", "adts", "pipe:1")
	case "ogg":
		args = append(args, "-c:a", "libvorbis", "-b:a", rateText, "-f", "ogg", "pipe:1")
	case "wav":
		args = append(args, "-c:a", "pcm_s16le", "-f", "wav", "pipe:1")
	default:
		args = append(args, "-c:a", "libopus", "-b:a", rateText, "-f", "ogg", "pipe:1")
	}
	return args
}

func formatNumber(value float64) string {
	if value == math.Trunc(value) {
		return fmt.Sprintf("%.0f", value)
	}
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.3f", value), "0"), ".")
}

// OutputCodec mirrors outputCodec.
func OutputCodec(value string) string {
	normalized := strings.TrimSpace(strings.ToLower(value))
	switch normalized {
	case "m4a", "mp4", "alac":
		return "aac"
	case "oga":
		return "opus"
	case "aif", "aiff":
		return "wav"
	case "mp3", "flac", "aac", "opus", "ogg", "wav":
		return normalized
	default:
		return "opus"
	}
}

// ClientPlayableSuffixes mirrors CLIENT_PLAYABLE_SUFFIXES.
var ClientPlayableSuffixes = map[string]bool{
	".mp3": true, ".flac": true, ".m4a": true, ".mp4": true, ".aac": true,
	".opus": true, ".ogg": true, ".oga": true, ".wav": true, ".aif": true, ".aiff": true,
}

// StreamContentType mirrors streamContentType.
func StreamContentType(codec string) string {
	switch codec {
	case "mp3":
		return "audio/mpeg"
	case "flac":
		return "audio/flac"
	case "aac":
		return "audio/aac"
	case "ogg":
		return "audio/ogg"
	case "wav":
		return "audio/wav"
	default:
		return "audio/ogg"
	}
}
