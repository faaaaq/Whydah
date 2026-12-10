# Whydah — Living Feature Implementation Matrix

Status: **NI** = not implemented · **IBT** = implemented, not fully tested · **IV** = implemented and verified.
Verified means automated tests exist (unit/integration/API) or an end-to-end run on the Docker stack;
engine-backed rows are verified at the adapter/API level and require a live client for full end-to-end validation.

## A. Movies (Radarr parity)

| Requirement | Impl | Backend | Frontend | Integration | Tests | Docs | Notes |
|---|---|---|---|---|---|---|---|
| Movie discovery & search | IBT | IV | IV | TMDB | IV | IV | Needs live TMDB key |
| Metadata retrieval | IBT | IV | IV | TMDB, TVDB | IV | IV | Rate limits/cache/dedupe central |
| Library management | IBT | IV | IV | — | IV | IV | Remove: keep files or recursively delete the item folder(s) |
| Automatic & manual release search | IBT | IV | IV | Indexers | IBT | IV | Auto monitored search every 30m; newest aired missing first |
| Quality profiles + custom quality definitions | IV | IV | IV | — | IV | IV |  |
| Custom formats + scoring | IV | IV | IV | — | IV | IV | Built-in + editable |
| Release profiles / restrictions | IBT | IV | IV | — | IBT | IV |  |
| Upgrades + cutoff | IV | IV | IV | — | IV | IV |  |
| Min/max size, age restrictions | IV | IV | IV | — | IV | IV |  |
| Missing detection, calendar | IV | IV | IV | TMDB | IV | IV | Release windows: theatrical / digital-streaming / physical |
| Import existing files / rename | IBT | IV | IV | — | IV | IV | Hardlink/copy/move + preview |
| Duplicate detection | IBT | IV | IV | — | IBT | IV | Storage page |
| Multiple versions/editions | IV | IV | IV | — | IV | IV |  |
| Bulk edit (monitor, quality profile, root folder) | IV | IV | IV | — | IV | IV | Single-page lists, A–Z index, Monitor all/Unmonitor all, Select mode + shift range |
| Release-state filter | IV | IV | IV | — | IV | IV | Movies: Released / Not yet released |
| Import monitoring defaults | IV | IV | IV | — | IV | IV | Unmonitored unless a series is still airing |
| Collections & import lists | NI |  |  |  |  |  | Planned |

## B. TV (Sonarr parity)

| Requirement | Impl | Backend | Frontend | Integration | Tests | Docs | Notes |
|---|---|---|---|---|---|---|---|
| Series discovery & metadata | IBT | IV | IV | TMDB/TVDB | IV | IV |  |
| Season/episode monitoring | IV | IV | IV | — | IV | IV |  |
| Bulk edit + import monitoring defaults | IV | IV | IV | — | IV | IV | Multi-select; episode scopes (future / current season + future); airing-series policy for scans |
| Airing-state filter | IV | IV | IV | — | IV | IV | Airing & upcoming vs completed |
| Season packs, episode search | IBT | IV | IV | Indexers | IBT | IV |  |
| Upgrades/cutoff, custom formats | IV | IV | IV | — | IV | IV |  |
| Calendar / upcoming | IV | IV | IV | TMDB + TVMaze | IV | IV | Month grid; local air times from network schedule |
| Multi-episode files, specials, daily | IV | IV | IV | — | IV | IV | Parser + naming |
| Sonarr migration import | IBT | IV | IV | Sonarr API | NI | IV | Preview+commit, preserves season monitoring |

## C. Anime

| Requirement | Impl | Backend | Frontend | Integration | Tests | Docs | Notes |
|---|---|---|---|---|---|---|---|
| Absolute / AniDB / TVDB / TMDB numbering maps | IBT | IV | IV | — | IV | IV | User overrides |
| Fansub release parsing & groups | IV | IV | — | — | IV | IV |  |
| Audio policy (dub / dual / jap+subs / custom) | IV | IV | IV | — | IV | IV | Global anime policy in Settings → Quality; enforced for automatic grabs |
| Audio evidence ladder w/ confidence | IBT | IV | IV | ffprobe on demand | IV | IV |  |
| Anime release profiles | IBT | IV | IV | — | IV | IV |  |
| Correct misidentified episodes | IV | IV | IV | — | IV | IV |  |

## D. Indexers (Prowlarr parity)

| Requirement | Impl | Backend | Frontend | Integration | Tests | Docs | Notes |
|---|---|---|---|---|---|---|---|
| Tracker catalog (data-driven) | IV | IV | IV | — | IV | IV | Nyaa + IPTorrents native; catalog in code |
| Newznab / Torznab indexers | IV | IV | IV | Indexers + proxy | IV | IV | Torznab endpoint exposed for other apps |
| Custom definitions | IBT | IV | IV | — | NI | IV | Native adapters are code; custom URLs work via Torznab |
| Per-indexer category mapping, priority, scope | IV | IV | IV | — | IV | IV | Nyaa category selector; movie/TV/anime scopes |
| Connectivity tests & health | IV | IV | IV | — | IV | IV |  |

## E. Announcements (Autobrr parity)

| Requirement | Impl | Backend | Frontend | Integration | Tests | Docs | Notes |
|---|---|---|---|---|---|---|---|
| IRC sources | IV | IV | IV | IRC | IV | IV | Tracker presets auto-fill server/TLS/channel; IPT verified live |
| RSS / Torznab / Newznab feed pollers | IV | IV | IV | Indexers | IV | IV | Sources configured independently of filters |
| Nested AND/OR filter engine + presets | IV | IV | IV | — | IV | IV |  |
| Actions: grab/notify/assign/acquire, cooldown, dedupe | IV | IV | IV | — | IV | IV | Acquire matches monitored missing items and evaluates quality/release profiles before grabbing; standalone grabs resolve via tracker session |
| Live feed + simulation mode | IV | IV | IV | — | IV | IV | Line tester parses sample announces |

## F. Torrent client (qBittorrent parity)

| Requirement | Impl | Backend | Frontend | Integration | Tests | Docs | Notes |
|---|---|---|---|---|---|---|---|
| Add magnet/file, from search/announce | IBT | IV | IV | qBittorrent | NI | IV | Adapter-level |
| Pause/resume/remove/recheck/reannounce | IBT | IV | IV | qBittorrent | NI | IV | Remove keeps or deletes the payload |
| Priorities, limits, queue position | IBT | IV | IV | qBittorrent | NI | IV |  |
| Categories/tags, locations, sequential | IBT | IV | IV | qBittorrent | NI | IV |  |
| Trackers, peers, swarm, files, logs | IBT | IV | IV | qBittorrent | NI | IV |  |
| Seeding policies (ratio/time/uploaded, AND/OR) | IV | IV | IV | — | IV | IV | Rule editor in Torrents → Seeding rules |
| Public-tracker immediate pause | IV | IV | IV | — | IV | IV | Sidebar toggle; public/private classified by tracker host |
| Per-torrent applicable policy display | IBT | IV | IV | — | NI | IV |  |

## G. Usenet client (SABnzbd parity)

| Requirement | Impl | Backend | Frontend | Integration | Tests | Docs | Notes |
|---|---|---|---|---|---|---|---|
| Multiple servers, SSL, priorities | IBT | IV | IV | SABnzbd | NI | IV |  |
| Queue mgmt, pause/resume, priorities | IBT | IV | IV | SABnzbd | NI | IV |  |
| Categories, unpack, PAR2, extraction | IBT | — | IV | SABnzbd engine | NI | IV | SAB unpack + Whydah auto-unpack before import |
| Failure handling, retries, history | IBT | IV | IV | SABnzbd | NI | IV |  |
| NZB upload, speed limits, scheduling | IBT | IV | IV | SABnzbd | NI | IV | Scheduling via automation |

## H. VPN & killswitch

| Requirement | Impl | Backend | Frontend | Integration | Tests | Docs | Notes |
|---|---|---|---|---|---|---|---|
| Provider abstraction (built-in WG/Mullvad/WG/OVPN/custom) | IV | IV | IV | — | NI | IV |  |
| Network-level isolation (policy routing + iptables killswitch) | IBT | IV | IV | built-in single container | IV | IV | Scoped uid, endpoint exemption, IPv6 blocked |
| Status / public IP / logs / switch server | IBT | IV | IV | Loopback control API | NI | IV |  |
| Fail-closed behavior + verification | IV | IV | IV | — | IV | IV |  |

## I. Platform

| Requirement | Impl | Backend | Frontend | Integration | Tests | Docs | Notes |
|---|---|---|---|---|---|---|---|
| Auth, users, roles, API keys, sessions | IV | IV | IV | — | IV | IV | Argon2id + scrypt; media-server import + single-use setup links |
| Background jobs (priority, dedupe, retries, limits) | IV | IV | IV | — | IV | IV |  |
| Media analysis staged pipeline + cache | IBT | IV | IV | ffprobe | IV | IV |  |
| Metadata service (cache, dedupe, rate limit, breaker) | IV | IV | IV | TMDB/TVDB | IV | IV |  |
| Release evaluation engine + debugger | IV | IV | IV | — | IV | IV | Reasons UI |
| Download orchestration + routing | IBT | IV | IV | Clients | NI | IV |  |
| Import & organization (hardlink/copy/move) | IV | IV | IV | — | IV | IV | Hardlink-first; archive auto-unpack; per-file episode mapping |
| Storage management & forecasting | IV | IV | IV | — | IV | IV |  |
| Automation builder + dry-run | IBT | IV | IV | — | IV | IV |  |
| Notifications | IBT | IV | IV | Providers | NI | IV |  |
| Discovery & import lists | IBT | IV | IV | TMDB | NI | IV | User request lists: TMDB + Trakt live, IMDb via CSV export |
| Backup/restore, audit log | IBT | IV | IV | — | NI | IV | SQLite VACUUM INTO / PG dump |
| Dashboard widgets | IV | IV | IV | — | IV | IV | Aggregate endpoint |
| Global search & keyboard shortcuts | IV | IV | IV | — | IV | IV | Ctrl+K palette |
| Top-bar activity center (progress, recent jobs/activity) | IV | IV | IV | — | IV | IV | Aggregate progress + expandable feed |
| Unified calendar (libraries, monitored-only, missing, finales) | IV | IV | IV | TMDB + TVMaze | IV | IV | Movie release types; local episode air times |
| Playback tracking & watch statistics | IV | IV | IV | Emby/Jellyfin/Plex | IV | IV | Live sessions, per-user stats, optional watched-state sync |
| Docker deployment, healthchecks, migrations | IV | IV | — | Single container | IV | IV | One container: app + qBittorrent + SABnzbd + SQLite |

## Intentional deviations / limitations

- **Tracker IRC server details** stay user-supplied: channel names/hosts differ per tracker and cannot be verified without an account. The IRC client, parser and per-source regex are tested against a local IRC server; IPTorrents live verification needs the user's credentials.
- **Tracker catalog** ships definitions/metadata only. Nyaa and IPTorrents have first-class native adapters; other trackers use Torznab/Newznab (no anti-bot circumvention).
- **AniDB** is not yet a metadata adapter (TVDB supplies anime IDs and absolute numbers). The mapping layer and user overrides are in place.
- **User request lists** cover TMDB lists, Trakt lists/watchlists (needs a client id) and IMDb lists via the CSV export, because IMDb blocks server-side fetching behind an AWS WAF challenge. Admin import lists still cover TMDB trending/popular.
- qBittorrent/SABnzbd adapters cover the documented API surface; every UI action is backed by a real call, but full end-to-end validation needs a live engine.
- **Single-season anime providers**: when TMDB collapses multiple fan seasons into one season (Frieren: 38 episodes in S1 while fansubs label them '2nd Season - 08'), releases cannot be mapped to the provider episode automatically. Multi-season providers use computed season offsets; the single-season case needs a per-item offset mapping (planned) or a manual episode override.
- **Calendar air times** come from TVMaze's network schedule applied to TMDB's date-only episodes. Shows TVMaze has no broadcast timezone for (some streaming-only titles) show no time label in the grid and "time not available" in the day agenda; movie release-date events say "release date".
- The PostgreSQL migration set is a dialect-translated copy of the SQLite schema (`packages/core/drizzle/pg`); a native drizzle-pg migration chain is a follow-up for schema evolution.
