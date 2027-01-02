# Music module

The optional `music` feature module adds a music catalog, library import, acquisition (Tidal primary, YouTube fallback), tagging/organizing, quality profiles, streaming and playback. Enable it under **Settings → Modules** (or with `WHYDAH_MODULES=music`) and restart; the Subsonic-compatible server is a separate `music-server` module that requires `music`.

## What it does

- **Catalog** — MusicBrainz artists, release groups and tracks (`GET /api/v1/music/metadata/artists`). Saved artists can load any release group from their discography. Local, tag-derived rows use deterministic `local-artist:`, `local-album:` and `local-track:` identifiers and never write pseudo-IDs into tags. `POST /music/artists/:id/refresh` matches a local artist to MusicBrainz by exact name (disambiguating with album titles when needed) and links its catalog albums by release-group title; `POST /music/artists/match` queues the same pass for every local artist (`music.match_artists`).
- **Discography backup** — `GET /music/artists/:id/discography` merges MusicBrainz release groups with TIDAL's own artist discography while TIDAL is connected (for every artist, including local ones). Matching albums are combined; TIDAL-only albums are listed separately and can be added to the catalog with `POST /music/artists/:id/albums {tidalId}` or added and downloaded in one step with `{ ..., acquire: true }`. Added TIDAL albums and tracks keep their `tidal_id` and use exact TIDAL track URLs when downloading missing tracks. `POST /music/albums/:id/acquire` queues every missing track on a catalog album (the album page shows **Download album** / **Download N missing**), and artist catalog cards expose a download action when files are missing.
- **Artist song search** — `GET /music/artists/:id/songs?query=` searches TIDAL tracks scoped to the artist's exact credit (Deezer fallback when TIDAL is unavailable or has no match), dedupes editions and marks songs already in the library. The artist page **Search songs** panel queues a specific song directly for download with its exact TIDAL track URL.
- **Scan and import** — Add music roots in Settings → Media Management (stored in `root_folders` with `category = 'music'`). `POST /api/v1/music/scans` starts a bounded walk (100,000 files, 24 levels, no symlinks), probes tags with `ffprobe`, hashes files and matches tag-first against the saved catalog. Unmatched files stay unresolved with a reason.
- **Match All / discovery / corrections** — `POST /music/scans/:id/match-all {reviewed:true}` runs saved-catalog and complete-tag matching, AcoustID fingerprinting when an application key and `fpcalc` are configured, then MusicBrainz discovery with exact normalized artist and album evidence. `corrections` apply a reviewed MusicBrainz release group or local metadata. `discover` and `fingerprint` act on selected files.
- **Finalize / organize** — `POST /music/scans/:id/finalize {reviewed:true}` registers matched files in place (verifying size and SHA-256) and then applies reviewed `move`/`retag`/`move_retag` plans into `Artist/Album/NN Title.ext`, keeping a `.whydah-backup` before any retag. Preview returns a `plan_hash`; stale plans return 409. Rollback restores files and previous tags from the backup.
- **Acquisition** — `POST /music/links/preview` resolves public Spotify, Deezer, YouTube and YouTube Music links (or free-text search). Queued downloads run through `music.acquire`: Tidal first, YouTube fallback only when Tidal search errors or returns nothing. Candidate scoring uses the ReelScarey contract (base 100, title compact token match, version qualifiers ±40, channel +20, duration +20−diff within 10 s; ties are never broken by search order). Downloaded files are tagged, published without overwrite and registered.
- **Monitors & schedules** — Deezer global chart, playlist/artist monitors, and a wanted-album schedule (`music.wanted`, `music.monitor`). Albums with no files appear on the Wanted page and can be queued for download.
- **Profiles, transcoding and streaming** — 12 builtin quality profiles plus custom profiles; a durable conversion queue publishes library variants; a stream cache lives in `<storage>/.whydah-stream-cache`; `GET /music/files/:id/stream` supports direct range playback and live Opus/MP3/AAC/FLAC conversions with `format`, `maxBitRate`, `timeOffset` and `compat=mp3`; `GET /music/files/:id/export?profile=` serves a converted download. `GET /music/stream-token` issues a short-lived encrypted session token accepted only on music stream/export/cover/artist-image GETs, allowing `<audio>` and `<img>` playback in browsers that do not persist the session cookie.
- **Player, ratings and playlists** — MediaMonkey-style Player workspace with Explorer tree, track table, Playing list (virtualised, full-library queue), transport bar, and half-star 0–100 ratings per track (`PATCH /music/tracks/:id/rating`). Library playlists use revision-checked mutations; the player queue with shuffle/repeat persists in `localStorage`.
- **MediaMonkey import** — admins can upload an `MM.db` SQLite database from the Player page. Whydah matches tracks by path and title/artist/album, imports non-zero ratings, and creates or merges named playlists in order without duplicating existing tracks. Chunked upload endpoints also allow databases above the normal JSON body limit.

## Configuration

Settings → Music stores preferences in `settings.music`:

| Key | Default | Meaning |
| --- | --- | --- |
| `streamingQuality` | `balanced` | `data-saver` 64, `balanced`/`auto` 96, `high` 128, `premium` 160 kbps Opus; `original` serves the file |
| `downloadProfile` | `original` | Quality profile key applied to downloads/imports |
| `transcodingEnabled` | `true` | Gates download/import conversion |
| `originalRetention` | `keep` | `keep`, `delete`, or `ask` after a library conversion |
| `fallbackPolicy` | `best` | Lossless-only profile against a lossy source: `best`, `skip`, `approve` |
| `downloadSource` | `automatic` | `automatic` = Tidal then YouTube; or force `tidal`/`youtube` |
| `tidalQuality` | `HI_RES_LOSSLESS` | `LOW`, `HIGH`, `LOSSLESS`, `HI_RES_LOSSLESS` |
| `cacheLimitMb` | `512` | Stream cache limit (64–4096) |
| `maxConversions` | `2` | Background conversion concurrency (1–4) |
| `defaultRoot` | `Music` | Default folder below storage |
| `scheduleEnabled` / `scheduleIntervalHours` / `scheduleMode` | `false` / `24` / `search` | Wanted-album schedule |
| `monitorEnabled` / `monitorIntervalHours` | `false` / `24` | Playlist/artist monitor |

Encrypted integrations are stored in `music_integrations` via `SecretBox`:
- `acoustid` — application key (`PUT /music/acoustid`), never returned by the API.
- `musicbrainz` — optional custom mirror URL (`PUT /music/musicbrainz`); HTTPS required, plain HTTP only for localhost/RFC1918/ULA, `/ws/2` appended once, redirects refused, responses cached (30d metadata, 7d search, 1d negative) and 429/503 cooldowns persisted.
- `tidal` — native Tidal session (device authorization) and quality.

Environment variables:

- `WHYDAH_FPCALC_PATH` — `fpcalc` executable (default `fpcalc`; the image installs `libchromaprint-tools`).
- `WHYDAH_YTDLP_PATH` — `yt-dlp` executable (default `yt-dlp`; the image installs Ubuntu's `yt-dlp`).
- `WHYDAH_TIDAL_CLIENT_ID` / `WHYDAH_TIDAL_CLIENT_SECRET` — optional Tidal OAuth client credentials (also `TIDDL_AUTH=id;secret`).
- `WHYDAH_TIDAL_PROVIDER` (+ optional `WHYDAH_TIDAL_PYTHON`, `WHYDAH_TIDAL_CONFIG_DIR`) — optional external provider script using the ReelScarey subcommands (`status|verify|login-begin|login-status|search|download|inspect`); when set it replaces the native Tidal client.
- `WHYDAH_MUSICBRAINZ_USER_AGENT` — override the MusicBrainz user agent.

Tidal connection: **Music → Discover → TIDAL source → Connect TIDAL** shows the verification link and code from Tidal's device flow, then verifies the session. The token is stored with the configuration backup and never returned to the browser. The native client refuses encrypted (`OLD_AES`) streams honestly and suggests the external provider instead.

## Data model

Migrations 0033–0035 (`packages/core/drizzle/` and `pg/`):
- `0033_music.sql` — `music_artists`, `music_albums`, `music_tracks`, `music_scans`, `music_scan_files`, `music_files`, `music_fingerprints`, `musicbrainz_cache`, `musicbrainz_provider_state`, `music_artist_aliases`, `music_integrations`, `music_edit_jobs`, `music_edit_files`.
- `0034_music_acquisition.sql` — `music_acquisition_jobs`, `music_acquisition_tracks`, `music_acquisition_attempts`, `music_import_jobs`, `music_import_files`, `music_monitor_settings`, `music_monitor_sources`, `music_monitor_seen`.
- `0035_music_delivery.sql` — `music_quality_profiles`, `music_conversion_jobs`, `music_stream_cache`, `music_library_playlists`, `music_library_playlist_entries`.
- `0036_music_server.sql` — see [MUSIC_SERVER.md](MUSIC_SERVER.md).
- `0037_music_ratings.sql` — half-star track ratings and playlist/track import metadata.
- `0038_hot_path_indexes.sql` — hot-path indexes across library, episodes, downloads and activity.
- `0039_music_tidal_discography.sql` — `tidal_id` on `music_albums` and `music_tracks` plus an album lookup index.
- `0040_music_discovery_cache.sql` — `music_discovery_cache` TTL cache for external artist top tracks, song searches, discographies and charts.

Files record `root` plus `relative_path` (unique together) and a `variant_role` (`primary`, `variant`, `archive`). Scan file observations live only on `music_scan_files`; review state is never added to `music_files`.

## API summary

All routes are under `/api/v1` and disappear with 404 when the module is disabled. Reads require a session; mutations require an admin session or API key; non-admin scoped users can read/stream music.

- Catalog — `GET /music/artists|albums|tracks`, `POST /music/artists`, `POST /music/artists/match`, `GET/DELETE /music/artists/:id`, `POST /music/artists/:id/albums` (`musicbrainzId` or `tidalId`, optional `acquire: true`), `POST /music/artists/:id/refresh`, `GET /music/artists/:id/image|tracks|discography|top-tracks|songs` (discovery reads accept `refresh=true` to bypass the short-lived provider cache), `GET/DELETE /music/albums/:id`, `POST /music/albums/:id/refresh|acquire`, `GET /music/albums/:id/cover`, `GET /music/metadata/artists|albums`, `GET/POST/DELETE /music/aliases`.
- Import — `GET/POST /music/scans`, `GET /music/scans/:id`, `POST /music/scans/:id/match-all|finalize|discover|fingerprint|register|skip|cancel|corrections`, `GET /music/scans/:id/corrections`.
- Organize — `GET/POST /music/edits/preview|apply`, `GET /music/edits`, `GET /music/edits/:id`, `POST /music/edits/:id/rollback`.
- Preferences & providers — `GET/PUT /music/preferences`, `GET/PUT/DELETE /music/acoustid`, `GET/PUT/DELETE /music/musicbrainz`, `GET/POST /music/tidal/status|verify|login|disconnect|quality`.
- Acquisition — `GET/POST /music/acquisitions`, `GET /music/acquisitions/:id`, retries and acknowledge, `POST /music/albums/:id/acquire`, `POST /music/links/preview|links`, `GET /music/charts` (`refresh=true` bypasses the provider cache), monitor endpoints, `POST /music/schedule/run`.
- Delivery — `GET/POST/PUT/DELETE /music/profiles`, conversions (`/music/conversions`), optimize preview/apply, cache stats/clear, stream/export, library playlists.
- Roots — `GET /music/roots`; `POST /music/roots` adds an absolute music folder.

## Differences and limits

- Tag-derived local identities are comparison keys, not canonical MusicBrainz identity.
- Fingerprinting requires an AcoustID application key and `fpcalc`; when missing, the action is disabled in the UI and Match All records an explicit warning.
- Imported/downloaded files are never overwritten: a different file at a destination gets a ` (2)`…` (99)` suffix.
- Artwork is downloaded server-side from Cover Art Archive, Deezer and fixed image hosts only, cached under `/config/artwork/music` for 30 days.
- Not yet implemented from ReelScarey parity: torrent/usenet audio-indexer album downloads and the scheduled source-upgrade queue (`high|lossless|hires`). Upgrade suggestions can be derived later using the same conversion/probe pipeline.
