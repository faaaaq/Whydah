# Transcode profiles

Transcode profiles convert a completed download before Whydah imports it into the library. Profiles
are assigned per movie, series or anime, so a long-running show can be normalized without touching
the rest of the library.

## Setup

1. Open **Settings → Transcoding** and create a profile.
2. Choose the output codec (H.264, HEVC or AV1), maximum resolution, and either a target bitrate or a
   constant-quality value.
3. Pick a speed preset, audio handling and hardware mode.
4. Open a movie, series or anime and select the profile under **Transcode profile**. “Off” imports the
   original file.

Output is always MKV, preserving all audio tracks, subtitles, attachments (including ASS fonts),
chapters and metadata. Audio is copied unless the profile selects AAC or Opus. The profile never
upscales; a smaller source keeps its resolution.

## When it runs

`download.import` transcodes each video file in the completed download into a temporary mirror under
`<downloads>/.whydah-transcode/<job-id>/`, then imports from that mirror. The original download is
left untouched so qBittorrent/SABnzbd can keep seeding.

- Season packs are handled per file.
- Subtitle sidecars are copied into the mirror and imported alongside the video.
- Files that already meet a bitrate-based target (same codec, resolution and bitrate) are hardlinked
  through unchanged; quality-based profiles always re-encode.
- If one file fails, that file is imported from the original while the rest continue. If transcoding
  cannot run at all, Whydah imports the originals and records a warning in Jobs/Activity.
- Progress appears on the import job. Cancelling the job kills FFmpeg and removes the staging mirror.
- Manual imports are not transcoded in this version.

## Hardware acceleration

`Auto` chooses NVIDIA NVENC, Intel Quick Sync, or VAAPI when the device and encoder are present, then
falls back to CPU. A forced hardware profile also falls back to CPU if initialization fails. The
current image includes FFmpeg with VAAPI/QSV/NVENC and Intel/QSV drivers; see
[HW_TRANSCODING.md](HW_TRANSCODING.md) for `/dev/dri` and NVIDIA Container Toolkit setup.

The **maximum concurrent transcodes** setting defaults to 1 and applies after a restart. Keep it at 1
on CPU-only systems; hardware encoders can support more.

## Notes and limits

- HDR is preserved where the output codec/encoder supports it; there is no tone mapping to SDR.
- Existing library files are never modified by assigning a profile. Only future downloads are
  transcoded.
- Profile deletion is blocked while any item still uses it.
