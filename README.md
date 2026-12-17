# Whydah

A unified, Docker-only media management & acquisition platform — one application replacing the
Sonarr / Radarr / Prowlarr / Autobrr / qBittorrent / SABnzbd stack with a single interface,
one configuration model and an explainable automation engine.

```
Movies · Series · Anime · Discover · Activity · Announcements · Indexers · Torrents · Usenet · Jobs · Settings
```

## Highlights

- **One library model** for movies, series and anime — with multiple movie versions/editions
  tracked independently (never treated as duplicates or "upgrades").
- **First-class anime**: absolute/season/cour numbering maps, fansub parsing, and a global audio
  policy (English dub or dual audio / dub only / dual only / JP+subs) enforced for searches, RSS,
  announcements and automation, with evidence confidence — English subtitles never count as a dub.
- **Library UX built for large collections**: Movies/TV Shows/Anime load as one page with an A–Z
  index (articles like "The" are ignored for sorting), release/airing filters, one-click Monitor
  all / Unmonitor all for the whole library, a Select mode where clicking anywhere picks an item,
  Shift-click range selection, and bulk monitor/quality/release-preference/root-folder edits. TV Shows and Anime also
  have bulk episode scopes: all episodes, future episodes only, or current season + future. Each
  library page remembers its own view mode, filters and sort order. Removing a title offers
  **keep files** or **remove + delete files**, which recursively removes the item’s folder(s),
  including untracked extras.
- **Calendar built for a real library**: a month grid for Movies/TV Shows/Anime with per-library
  filters, monitored-only mode, local episode air times from the network schedule, season/series
  finale badges, missing vs on-disk state, and separate theatrical / digital-streaming / physical
  release events for movies. Day cells expand to show every event, a legend explains type colors, status
  dots and finale markers, and the calendar remembers its library and Monitored-only filters.
- **Bulk monitored search**: every library page and the calendar have a **Search monitored**
  action. It queues one background pass over monitored items — series/anime with aired missing
  episodes, plus movies (including on-disk upgrades) — and refuses to run when nothing qualifies.
  The same pass runs automatically every 30 minutes, prioritising the most recently aired missing
  episode so long-running shows don’t get stuck on season-one backlogs.
- **Explainable release decisions**: every release shows each rule that passed or failed, its
  score contribution and the audio-language evidence. Search history is replayable in the UI.
- **Metadata that behaves**: TMDB/TVDB go through one service with persistent cache, in-flight
  deduplication, per-provider token buckets, 429/Retry-After backoff, circuit breakers and priority
  queues. Discover has Movies, TV Shows and People; person popups show best-known credits first,
  media pages show the billed cast row, and unlinked cast falls back to a People search.
- **Artwork overrides**: choose an alternative TMDB poster/background, paste a URL, or upload an
  image. Whydah normalises it to JPEG, serves it in the UI, and writes `poster.jpg`/`fanart.jpg`
  beside the media so external media servers pick it up; restoring metadata artwork removes it.
- **No ffprobe storms**: discovery, filename identification and matching are separate, cheap stages.
  ffprobe runs only when it adds value (import verification, audio policy, user request, changed
  file), through a bounded queue with a persistent, identity-keyed cache.
- **Built-in indexers (Prowlarr replacement)**: native Nyaa and IPTorrents adapters (HTML/RSS
  search, session-aware `.torrent` downloads, title resolution for IRC), Torznab/Newznab support,
  and a Torznab endpoint other apps can consume — no Jackett or Prowlarr needed.
- **Built-in announce client (Autobrr replacement)**: tracker IRC sources configured by picking a
  tracker preset (server, TLS, channel and announce format are pre-filled - IPTorrents needs no
  account), plus RSS polling, nested filters, cooldowns, standalone grabs and a live feed. The
  **acquire** action matches an announce to a monitored missing movie/episode, evaluates it with that
  item's quality and release profiles, and grabs immediately (or queues a scoped search as fallback)
  instead of waiting for the next scheduled library search.
- **Integrated clients**: qBittorrent, Transmission, SABnzbd and NZBGet behind adapters. Torrents has a qBittorrent-style
  workspace (status/category filters, sortable swarm/speed/ratio table, queue controls, bulk actions,
  file/tracker/peer details) and an editable seeding-rule engine for ratio/time/uploaded limits,
  including one-click auto-pause for public trackers. Removing a torrent or Usenet download offers
  **keep files** or **remove + delete data**.
- **Clean imports**: completed downloads are auto-unpacked (RAR/multi-part RAR, 7z, ZIP, TAR),
  renamed with the configured templates, and hardlinked into the library. Cross-filesystem imports
  fall back to copying; the download is kept for seeding.
- **Real automation**: announcements filters, IF/THEN automation rules with dry-run, notifications
  (Discord/Telegram/Pushover/Email/Webhook), storage forecasting.
- **Live activity center**: the top-right progress meter shows running work and expands into active
  jobs with per-job progress, recent meaningful jobs, failures, and recent activity/actions.
- **Safe by design**: encrypted credentials, Argon2id passwords (scrypt fallback), CSRF-protected
  sessions, API keys, role-based access, audit log, path-traversal guards, and a network-level VPN
  killswitch that only claims "protected" when isolation is verified.
- **Optional first-party modules**: the base install is the Sonarr/Radarr/Autobrr role — libraries,
  metadata, indexers, search, announcements, imports, and connections to your existing download
  clients. Embedded engines, VPN, anime, playback tracking, and the requests system (user request
  intake, request lists, request approval/notifications and watched-request cleanup) are opt-in
  feature/deployment modules.

## Install

### Docker Hub (recommended)

Two public images are published under `faaaaq` for `linux/amd64`:

- `faaaaq/whydah:1.2.11` — full image with qBittorrent, SABnzbd, WireGuard, ffmpeg/ffprobe and mkvtoolnix.
- `faaaaq/whydah-base:1.2.11` — app only; connect your existing download clients. No TUN or `NET_ADMIN` needed.

Full image:

```bash
docker pull faaaaq/whydah:1.2.11
mkdir -p ./whydah/config
docker run -d --name whydah --restart unless-stopped \
  -p 8787:8787 -p 58891:6881 -p 58891:6881/udp \
  -e WHYDAH_SECRET_KEY="$(openssl rand -base64 32)" \
  -e TZ=America/New_York \
  -e PUID=1000 \
  -e PGID=1000 \
  -v ./whydah/config:/config \
  -v /path/to/media:/storage \
  faaaaq/whydah:1.2.11
```

Base image:

```bash
docker pull faaaaq/whydah-base:1.2.11
docker run -d --name whydah --restart unless-stopped \
  -p 8787:8787 \
  -e WHYDAH_SECRET_KEY="$(openssl rand -base64 32)" \
  -e WHYDAH_MODULES=all \
  -e PUID=1000 \
  -e PGID=1000 \
  -v ./whydah/config:/config \
  -v /path/to/media:/storage \
  faaaaq/whydah-base:1.2.11
```

Open `http://host:8787`, create the admin account, and choose the feature modules for this instance
(Anime and Playback tracking are offered during setup). Mount one media path that also contains downloads
so imports can hardlink; the defaults use `Movies/`, `TV/`, `Anime/` and `downloads/`.

### Permissions (PUID/PGID)

Whydah runs as **`PUID:PGID`** (default `1000:1000`). In the full image qBittorrent (uid **59991**)
and SABnzbd (uid **59992**) keep internal uids so the VPN scopes stay independent, but both use
`PGID` as their group. Common PUID values (`99`, `100`, `1000`, `1001`, `1002`, `1026`, …) are
fine; only `59991`/`59992` are reserved. Files written by the engines stay owned by those internal
uids with group `PGID` — that is intentional, since the shared group is what makes imports and
hardlinks work.

**Managed automatically:**
- `/config` (database, backups, secret, cache, artwork) is chowned to `PUID:PGID`; engine configs
  are chowned to their internal uids.
- `/storage/downloads` is created and left writable by both engines.
- `/storage/Movies`, `/storage/TV` and `/storage/Anime` are created with `PUID:PGID` **only if
  missing**. Existing folders are never re-chowned or chmodded.

**What you must provide:**

| Path | Requirement |
|---|---|
| Library folders (standard or custom roots) | `PUID` needs read + traverse; imports/renames/deletes need **write + traverse** on the folder; in-place metadata edits need **write** on the file |
| Existing media files | readable by `PUID`; writable if you edit metadata in place |
| Custom root folders | must exist before you add them; the container only creates the three standard roots |

New files are created `664` and directories `775` (umask `002`), so set `PGID` to a group your host
user and any other media apps share. A typical setup where media is owned by `1000:1000` and the app
runs as `1001`:

```env
PUID=1001
PGID=1000
```

If the library is not already writable by that uid/group, fix it once (this changes permissions,
not ownership):

```bash
find /path/to/media -type d -exec chmod g+rwx {} +
find /path/to/media -type f -exec chmod g+rw {} +
```

`600` files are not readable by a different `PUID`; include them. Alternatively run as the media
owner (`PUID=$(id -u)`, `PGID=$(id -g)`) or `chown -R PUID:PGID /path/to/media` (metadata-only, but
can be slow on large libraries).

**Verify:** Settings → Storage → **Permissions (PUID/PGID)** shows the running uid/gid and
read/write/traverse for every root folder and flags problems. Or test directly (swap in your ids):

```bash
docker exec -u 1001:1000 whydah sh -c \
  'touch /storage/Movies/.perm-test && rm /storage/Movies/.perm-test && echo OK'
```

For a reverse proxy, attach the container to the proxy network instead of publishing `8787`, forward to
`whydah:8787`, and set `WHYDAH_SECURE_COOKIES=1`. Only the torrent peer port should be public.

### Docker Compose from source

These build the images locally and are what the project is developed against.

**Full image — embedded qBittorrent, SABnzbd and WireGuard:**

```bash
cd deploy
cp .env.example .env     # set WHYDAH_SECRET_KEY, WHYDAH_TMDB_KEY and STORAGE_PATH
docker compose up -d --build
```

**Base image — use your existing download clients (no engines, TUN or NET_ADMIN):**

```bash
cd deploy
cp .env.example .env
docker compose -f docker-compose.base.yml up -d --build
```


Both run the web app, job engine and SQLite in **one container**. The full image seeds qBittorrent/
SABnzbd clients and `/storage/{Movies,TV,Anime}` roots; the base image seeds `/storage/{Movies,TV}`
and no embedded clients. The Nyaa indexer and IPTorrents IRC source are seeded in both.

Modules are chosen during first-run setup and can be changed later under **Settings → Modules** (some
changes require a container restart).
`WHYDAH_MODULES` can pin the set at deployment time: `base` keeps non-core modules opt-in, `all`
enables every available module, and a comma list such as `core,anime` is an explicit allowlist.
Deployment modules (embedded engines, VPN) must also exist in the image. Full instructions:
[deploy/DEPLOY.md](deploy/DEPLOY.md); image publishing and release checklist:
[deploy/DOCKERHUB.md](deploy/DOCKERHUB.md).

### Music modules

Two optional feature modules add music support (both off by default):

- **Music** (`music`) — MusicBrainz catalog, folder scanning and reviewed import, tagging/organizing with rollback, Tidal-first acquisition with YouTube fallback, playlist/artist monitors, quality profiles, transcoding, stream cache and the browser player. See [docs/MUSIC.md](docs/MUSIC.md).
- **Music server** (`music-server`) — a Subsonic-compatible API at `/rest/*` on the same host and port, with per-user credentials and an optional shared legacy token. It requires the Music module. See [docs/MUSIC_SERVER.md](docs/MUSIC_SERVER.md).

The `base` and `full` images include `fpcalc` (Chromaprint) and `yt-dlp`; the native Tidal client needs no Python. Set `WHYDAH_TIDAL_PROVIDER` to use an external provider script instead.

## Repository layout

```
packages/core        domain: catalog, release parser, evaluation, quality, metadata, indexers,
                     scanning/analysis, import/naming, acquisition, seeding, VPN, automation,
                     storage, jobs, events, auth, DB schema + migrations
apps/server          Fastify API, route modules, background job definitions, CLI
apps/web             React SPA (design system in src/styles, pages in src/pages)
deploy               Dockerfile (single container), embedded supervisor, compose, deployment guide
docs                 architecture, database, UX, roadmap, feature matrix
```

## Development

```bash
pnpm install
pnpm test                       # unit + API integration tests (SQLite)
pnpm --filter @whydah/web build # SPA → apps/web/dist (served by the API)
pnpm --filter @whydah/server dev # API on :8787 with SQLite in ~/.whydah
```

SQLite (`node:sqlite`) is the default for development and the single container. Set
`WHYDAH_DB_URL=postgres://…` and `WHYDAH_DB_DRIVER=postgres` to run against PostgreSQL; the modular
compose file uses it.

## Documentation

| Doc | Contents |
|---|---|
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) | Modules, stack rationale, media-analysis design, metadata service, jobs, Docker, security, blockers |
| [docs/DATABASE.md](docs/DATABASE.md) | Schema, indexes, transactions, retention |
| [docs/UX.md](docs/UX.md) | Design direction, navigation, screens, tokens |
| [docs/ROADMAP.md](docs/ROADMAP.md) | Phases and current status |
| [docs/FEATURE_MATRIX.md](docs/FEATURE_MATRIX.md) | Living parity matrix vs. Sonarr/Radarr/Prowlarr/Autobrr/qBittorrent/SABnzbd |
| [deploy/DEPLOY.md](deploy/DEPLOY.md) | Deployment, VPN killswitch, operations |
| [deploy/HW_TRANSCODING.md](deploy/HW_TRANSCODING.md) | VAAPI/QSV/NVENC device passthrough and verification |
| [docs/TRANSCODING.md](docs/TRANSCODING.md) | Per-item transcode profiles and automatic pre-import transcoding |
| [docs/NETWORK_STORAGE.md](docs/NETWORK_STORAGE.md) | NFS/SMB/mergerfs, hardlinks, permissions, symlinks and offline mounts |

## Reference deployment

The reference deployment runs the full image as a single container with SQLite, embedded qBittorrent,
SABnzbd and WireGuard, with the library mounted at `/storage/{Movies,TV,Anime}`. See
[deploy/DEPLOY.md](deploy/DEPLOY.md).

## Status

This is an actively developed platform. The foundation (auth, database, jobs, API, UI, Docker) and
the core media pipeline (catalog, search, evaluation, scanning, analysis, import, metadata,
indexers, announcements, downloads, seeding, VPN, automation, notifications, storage) are
implemented and covered by tests; see the feature matrix for item-by-item status. Docker deployment
has been validated end-to-end against PostgreSQL on a test host (migrations, first-run setup,
worker jobs).
