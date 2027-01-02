# Whydah — Architecture

> Unified media management & acquisition platform. Replacement for Sonarr + Radarr + Prowlarr + Autobrr + qBittorrent + SABnzbd, Docker-only, web-accessed.

This document covers deliverables 1–4, 6, 8–13 of the specification. The UI/UX direction is in [UX.md](./UX.md), the feature parity matrix in [FEATURE_MATRIX.md](./FEATURE_MATRIX.md), the roadmap in [ROADMAP.md](./ROADMAP.md), and the data model in [DATABASE.md](./DATABASE.md).

---

## 1. Product architecture (deliverable 1)

### 1.1 Shape: one deployable, one container

The production deployment is **a single container**. Inside it:

```
whydah (one container, one image)
├── whydah API + web UI + job engine + scheduler + announcement engine (Node)
├── qBittorrent-nox  127.0.0.1:8080   torrent engine
├── SABnzbd          127.0.0.1:8081   Usenet engine
└── SQLite           /config/whydah.db
        ▲ internal: 8787 (UI/API, reached by the reverse proxy on the npm network)
        ▲ published: 6881 (torrent peers)
```

A small supervisor (`deploy/embedded/supervisor.mjs`) starts the engines,
restarts them with backoff, and shuts everything down on SIGTERM. Engines are
bound to loopback: the only public surface is the Whydah UI/API, which talks to
them through adapters. The database is SQLite in the config volume, so there is
no database container.

Trade-offs (deliberate, per the deployment requirement):

* Engine crashes are contained by the supervisor, but engines share the
  container's pid/network namespace and CPU. There is no per-engine memory cap;
  the compose file caps the whole container instead.
* VPN protection is built in rather than delegated to a sidecar. A root PID 1
  supervisor creates `wg0`, adds policy routes for selected uids, and installs
  an iptables killswitch; the app and both engines stay unprivileged on
  separate uids (app PUID, default 1000; qBittorrent 59991; SABnzbd 59992). Scopes select
  torrents, Usenet, both engines, or everything (which also routes the app's
  outbound metadata); inbound web access is unaffected. There is no per-engine
  network namespace. The modular deployment
  (`deploy/docker-compose.modular.yml`, `deploy/Dockerfile.modular`) remains
  available when separate namespaces or PostgreSQL are required.
* SQLite is sufficient for a single-process deployment (the job engine and API
  share one process); the modular stack keeps PostgreSQL for horizontal workers.

The internal architecture is still the modular monolith described below; only
the packaging changed.

### 1.1a Internal module shape (modular monolith)

```
                    ┌───────────────────────────────────────────────┐
   browser ──HTTP─▶ │  whydah container                             │
                    │  ┌─────────────┐  ┌────────────────────────┐  │
                    │  │ Fastify API  │  │ SPA (same image)      │  │
                    │  └──────┬──────┘  └────────────────────────┘  │
                    │         │ in-process module calls            │
                    │  ┌──────▼───────────────────────────────────┐ │
                    │  │ Domain modules + infrastructure (DB, job │ │
                    │  │ engine, metadata, provider registries)   │ │
                    │  └──────┬──────────┬──────────────┬─────────┘ │
                    │         │ HTTP     │ HTTP         │ SQL       │
                    │  ┌──────▼─────┐ ┌──▼────────┐ ┌──▼─────────┐  │
                    │  │ qBittorrent│ │ SABnzbd   │ │ SQLite     │  │
                    │  │ uid 59991  │ │ uid 59992 │ │ /config    │  │
                    │  └──────┬─────┘ └───────────┘ └────────────┘  │
                    │         │ policy route + killswitch           │
                    │  ┌──────▼───────────────────────────────────┐ │
                    │  │ root supervisor: wg0, iptables, engines  │ │
                    │  └──────┬───────────────────────────────────┘ │
                    └─────────│─────────────────────────────────────┘
                              ▼
                        WireGuard endpoint (no sidecar)
```

* **The web UI never depends on a download engine.** Engines are reached only through adapter interfaces; every engine call is wrapped with timeout + error isolation and surfaced in a health endpoint. If qBittorrent is down, the library, search, settings, and Usenet UI keep working (the supervisor also restarts it).
* **Jobs run in the API process** in single-container mode. The job engine remains a separate subsystem (priorities, resource limits, crash recovery) and the modular image can still run a dedicated worker process (`whydah worker`) when scaled out.
* **No desktop clients, no Electron.** Only the web app.

### 1.2 Module boundaries (deliverable 8/11 base)

| Module | Responsibility | Talks to |
|---|---|---|
| `catalog` | Unified library item model: movies, series, anime; seasons/episodes; multiple versions/editions; monitoring state machine | DB, events |
| `movies` / `series` / `anime` | Category-specific workflows (movie version management; season/episode; anime numbering maps, audio policy) | catalog, evaluation, acquisition, metadata |
| `evaluation` | **Single** release parser + matcher + scorer + custom-format engine + debugger. Used by movies, TV, anime, announcements, automation | catalog (read), indexer results |
| `metadata` | Centralized metadata service: provider registry, persistent cache, request dedupe, per-provider rate limiter, circuit breaker, priority queue | provider adapters |
| `indexers` | Indexer registry: newznab/torznab/custom definitions, capability model, search + RSS, health | provider adapters |
| `announcements` | Real-time sources (IRC, RSS, Torznab/Newznab feed poller), filter engine, simulation | evaluation, acquisition |
| `acquisition` | Grab decisions, download client routing, download tracking, completion handling, import hand-off, blocklist, history | download adapters, import |
| `import` | Library scan → file identification → naming → hardlink/copy/move; Sonarr/Radarr migration | media analyzer, catalog |
| `media-analysis` | The staged analyzer: discovery, cheap identity, ffprobe queue, persistent cache, invalidation | DB, worker queue |
| `storage` | Disk usage, quotas, forecasting, cleanup previews | DB, filesystem |
| `automation` | IF/THEN rules, triggers on the event bus, actions, dry-run, history | events, all modules via action registry |
| `notifications` | Provider registry (Discord/Telegram/Pushover/Email/Webhook), rules | adapters |
| `auth` | Users, roles, sessions, API keys, audit log | DB |
| `system` | Health, diagnostics, logs, backups, tasks | all |

Modules communicate via **direct typed service calls for synchronous flows** and via the **in-process event bus (persisted outbox) for side effects**. No module imports another module's internals; each exports a public `index.ts` facade. This is the practical answer to "well-defined APIs and internal event-driven messaging" without prematurely splitting services.

### 1.3 Extension points (deliverable 11)

Every integration is a registered adapter implementing a small, versioned TypeScript interface. The core never branches on provider name.

| Extension point | Interface | Built-in implementations |
|---|---|---|
| Metadata provider | `MetadataProvider { id, version, capabilities, search, getMovie, getSeries, getEpisodes, getSeason, trending, discover }` | TMDB, TVDB, AniDB (throttled), custom REST |
| Artwork | handled by metadata service + local cache | — |
| Indexer | `IndexerAdapter { search, test, rss, resolveByTitle, fetchTorrent }` | **Native Nyaa**, **native IPTorrents**, generic Torznab/Newznab |
| Announcement source | `announce_sources` rows + `IrcClient` / feed poller | IRC announce channels, indexer RSS feeds |
| Torznab proxy | `/api/v1/proxy/torznab` | exposes every configured indexer to other \*Arr apps |
| Download engine | `DownloadClientAdapter { kind: 'torrent'\|'usenet', add, list, pause, resume, remove, files, trackers, peers, stats, limits }` | qBittorrent (torrent), SABnzbd (usenet), Transmission/Deluge/NZBGet-ready interface |
| VPN provider | `VpnProvider { connect, status, publicIp, servers }` | **built-in WireGuard** (single-container supervisor), Mullvad, custom WireGuard/OpenVPN via sidecar |
| Notification | `NotificationProvider { send }` | Discord, Telegram, Pushover, Email, generic webhook |
| Import list | `ImportListProvider { fetch }` | Trakt, TMDB list, IMDb list, Letterboxd, custom |
| Media server preset | data-only naming presets | Plex, Jellyfin, Emby |
| Automation action / trigger | `AutomationAction`, `TriggerType` | registry entries |
| Release parser | `ReleaseParser` (ordered chain) | default parser, anime parser |
| File analyzer | `MediaAnalyzer` | ffprobe |

**First-party modules, not third-party plugins:** Whydah ships trusted feature packs declared in `packages/core/src/modules/manifest.ts` (`core`, `embedded-engines`, `vpn`, `anime`, `playback`). Each module declares its kind (`core`, `feature`, `deployment`), dependencies, and default state. `ModuleRegistry` resolves the enabled set from `WHYDAH_MODULES` plus **Settings → Modules**; `/api/v1/modules` advertises modules and library-kind capabilities to the SPA. Feature modules are compiled in and gated at runtime (routes, jobs, schedules, UI); deployment modules additionally require the base/full image and container permissions. Library kinds are descriptors (`modules/kinds.ts`) with capabilities (`episodic`, `movieVersions`, `absoluteNumbering`, `animeAudioPolicy`) rather than scattered `kind === "anime"` checks. Provider adapters remain the integration extension point; there is no loader for untrusted code.

---

## 2. Technology stack (deliverable 2) and trade-offs

| Concern | Choice | Why / alternatives rejected |
|---|---|---|
| Language | **TypeScript end-to-end** (Node 22 LTS) | Shared types between API and SPA; the spec asks for a modern TS frontend and a strongly structured backend. Go/Rust backends were rejected for velocity and for shared release-parser/evaluation code reuse. |
| API framework | **Fastify 5** | Fast schema validation (zod), excellent throughput, first-class plugins. Express rejected (slower, weaker typing); NestJS rejected (heavy DI layer for a modular monolith we already structure ourselves). |
| Database | **PostgreSQL 16** (Docker) | Relational integrity, `JSONB` for custom fields and rules, `FOR UPDATE SKIP LOCKED` job queue, mature migrations. SQLite rejected for the production container because of concurrent worker writes and the requirement for real backup/restore + migrations. (SQLite is supported for local dev via a driver switch.) |
| DB access | **Drizzle ORM** + drizzle-kit migrations | SQL-first, typed, no runtime magic, trivial migration generation; Prisma rejected (engine binary, weaker raw-SQL story). |
| Jobs | **Custom PostgreSQL-backed job engine** in `packages/core/jobs` | Needs priorities, categories, concurrency limits, dedupe keys, retries/backoff, timeouts, cancellation, resource awareness. BullMQ requires Redis (an extra container the spec says not to add without justification). Our engine uses `SKIP LOCKED` + advisory locks, is auditable, and persists state. |
| Frontend | **React 19 + Vite + TanStack Query + TanStack Router** | Fast, typed routing/query caching, small runtime. Next.js rejected: no SSR need for a self-hosted authenticated SPA, and it complicates the single-image deployment. |
| Styling | **Hand-built CSS design system** (tokens, layers) | Full control over the "desktop-class, not generic SaaS" look; Tailwind rejected for the same reason (utility soup trends toward template aesthetics). |
| Validation | **zod** | Shared request/response schemas. |
| Auth | Argon2id password hashes, opaque server-side sessions in httpOnly cookies, API keys (hashed), CSRF double-submit for cookie auth | |
| Logging | **pino** structured JSON with redaction | |
| Media inspection | **ffprobe** (subprocess, controlled queue), MediaInfo optional | |
| Torrent engine | **qBittorrent-nox** behind adapter | Mature protocol handling; we own UI + policy. libtorrent bindings rejected (fragile native deps). |
| Usenet engine | **SABnzbd** behind adapter | PAR2 repair + unpack are hard to beat; we own UI + orchestration. |
| VPN | Network namespace isolation via gluetun-compatible sidecar or WireGuard config mounted into the torrent container | Killswitch must be network-level, not app-level. |
| Tests | **Vitest** (unit/integration), API tests via Fastify inject, Docker smoke tests | |

### 2.1 Native vs. engine (deliverable 13 summary)

* **Native (we own):** catalog, monitoring, search aggregation, release parsing/matching/scoring, custom formats, quality profiles, decisions + debugger, download orchestration/routing, seeding policies, import/naming/organization, media-analysis cache, metadata service + caching/rate limits, indexer management, announcement filters, automation, notifications, storage, users/auth/audit, backups.
* **Engines behind adapters:** bit-level torrent transfer (qBittorrent), bit-level Usenet download/repair/unpack (SABnzbd), VPN tunnel (WireGuard/OpenVPN), ffprobe (analysis primitive).

---

## 3. Media analysis & filesystem scanning (deliverable 9)

This is the anti-FFprobe-storm design. It is a **staged pipeline**, and each stage is independently scheduled, rate-limited and observable.

```
 Stage 0  DISCOVERY          fs walk (bounded concurrency, streaming), or inotify/chokidar where available
          └─ writes `media_files` rows with path, size, mtime, dev+inode identity. NO ffprobe.

 Stage 1  IDENTIFY (cheap)   extension allow-list + filename release parse + directory context
          └─ sets probable kind (movie/episode/anime), confidence, parsed fields. NO ffprobe.

 Stage 2  MATCH (cheap)      match to library entry via title/year/season/episode/absolute numbers,
          └─ ties to `library_items`; unmatched → "unmapped files" inbox.

 Stage 3  ANALYZE (costly)   ONLY when triggered. Single global analysis queue with concurrency cap
          └─ ffprobe (json) → `media_analysis` cache row. Versioned by analyzer version.
```

**When stage 3 runs** (nothing else triggers it):

1. Import needs verification (audio-language policy, dual-audio requirement, codec/HDR confirmation).
2. A user explicitly requests "analyze".
3. Quality-upgrade decision needs info not in the filename/cache.
4. A file changed (size/mtime/inode differ from cache).
5. The analyzer version advanced (background, lowest priority, throttled).

**Cache identity & invalidation (deliverable 9 core):**

* Cache key: `(path, size, mtime_ns, dev, inode, analyzer_version)`.
* A row is valid iff all identity fields match the current file and `analyzer_version` equals the current one. **One file changing invalidates one row.** Never a library-wide invalidate.
* Full-file hashing is *not* done by default. A staged fingerprint ladder: `(size,mtime,inode)` → optional `head+tail sample hash` → optional full hash, only on explicit request or for de-duplication of large identical files.
* Reanalysis policy is a setting (`never | on_change | on_version | always`) with `on_change` as the default.

**Resource control:** global semaphore (default 1 concurrent ffprobe, CPU-aware bump to 2 on ≥8 cores), per-job timeout (default 60 s), process nice-level, queue priorities (interactive > import > upgrade > maintenance), pause/resume, cancellation. A library scan is a *discovery* job and can never launch ffprobe directly.

**Network storage:** chokidar/inotify is best-effort; scheduled reconciliation (default every 6 h, configurable) walks directories but uses `(size,mtime)` to skip unchanged entries and only writes deltas. Reconciliation and discovery run as maintenance-priority jobs with bounded batch sizes so a 100k-file library never blocks interactive work.

**Audio/language detection (deliverable 9 + §6.7):** ordered evidence ladder — release name conventions (fansub group tables, "Dual Audio", "Eng", "Multi") → cached analysis → embedded stream language tags → on-demand ffprobe. The result is a *confidence*: `verified | likely | unknown`. Unknown ≠ Japanese; a release with unknown audio is not silently grabbed when the profile requires English dub/dual audio — it is rejected with a reason (unless the user opts into "allow unverified").

---

## 4. Metadata provider architecture (deliverable 10)

`MetadataService` is the **only** path to external metadata. It provides:

* **Persistent cache** (`metadata_cache` table, key = provider+endpoint+params hash) with per-endpoint TTLs (search 1 h, item 7 d, trending 6 h, artwork refs 30 d). Stale-but-valid is served while a refresh runs.
* **Request dedupe:** in-flight map keyed by cache key → all callers await the same promise. Survives across modules; a job and a UI request share one HTTP call.
* **Priority queue per provider:** user search (0) > active import (1) > release matching (2) > new add (3) > scheduled refresh (4) > artwork (5) > maintenance (6). A background artwork refresh can never jump ahead of a user search.
* **Rate limiter:** token bucket per provider (TMDB default ~40 req/10 s configurable), max concurrency per provider, `Retry-After` honored, **429 → exponential backoff with jitter + circuit breaker** (open after N consecutive failures, half-open probe). No retry storms: retries only for queued non-user requests; user-facing requests fail fast with a clear error and serve cached data if available.
* **Failover:** provider chain per capability; if the primary is circuit-open or lacks data, try the next provider; never overwrite existing fields with empty values from a partial response (merge = fill-missing + explicit override).
* **Supplementary release/schedule data:** TMDB movie payloads include regional `release_dates`, stored as separate theatrical/digital/physical timestamps. Episode air dates are date-only, so a background job looks up each series' network air time and IANA timezone on TVMaze and stores it on the item; the calendar applies that wall time to the date. TVMaze is a schedule supplement, not a metadata-provider failover source.
* **Health metrics** persisted per provider: requests, cache hit rate, 429s, failures, latency p50/p95, last success. Exposed at `/api/v1/system/metadata/health` and on the dashboard.
- **Artwork** is fetched on a separate low-priority queue, cached on disk (`artwork_cache` table + files), and content-addressed to avoid duplicate downloads. UI cover images go through `GET /api/v1/images?url=…`, which serves the disk cache with immutable browser caching so revisits do not refetch TMDB/TVDB. Maintenance cleanup prunes cached covers older than 180 days or beyond the 512 MiB byte budget.
- **Discovery caches:** external music discovery responses (artist top tracks, song search, discography and charts) are cached in `music_discovery_cache` with short TTLs and leave local library/catalog state computed fresh on every request; explicit refresh actions bypass the cache. Media server account listings are cached in memory for 5 minutes so opening People or the import modal does not re-query Plex/Jellyfin/Emby every time.

---

## 5. Background job architecture (deliverable 12)

`jobs` table = the queue. Columns: `id, type, category, priority, status, dedupe_key, payload, attempts, max_attempts, backoff, timeout_ms, resource, run_at, started_at, finished_at, error, progress, result`.

* **Categories & priorities:** critical (10) > user (8) > high (6) > normal (5) > low (3) > maintenance (1). Claim query orders by priority then `run_at`.
* **Concurrency limits** per `type` and per `resource` (e.g. `ffprobe: 1`, `metadata: 4`, `disk_io: 2`) enforced with Postgres advisory locks; a job declares the resources it needs.
* **Dedupe:** optional `dedupe_key` with a unique partial index on active rows → enqueueing the same refresh twice is a no-op.
* **Retries:** exponential backoff with jitter, per-type max attempts; permanent vs transient error classification.
* **Timeouts & cancellation:** cooperative `AbortSignal` in job context + hard kill for subprocesses.
* **Crash recovery:** rows stuck in `running` past timeout are requeued by the worker heartbeat; nothing disappears silently.
* **Scheduling:** cron-ish schedules table for tasks (library reconciliation, metadata refresh, backups, seeding checks, health checks) implemented as a `scheduler` job.

The dashboard exposes queue depth, running jobs with elapsed time, failures with errors and retry state, and per-resource utilization.

---

## 6. Docker container architecture & deployment (deliverable 8)

| Container | Image | Why separate |
|---|---|---|
| `whydah` | our single image (Ubuntu 24.04 + Node 24 + qBittorrent 4.6 + SABnzbd 4.2 + WireGuard) | API, UI, jobs, announcements, both download engines, embedded VPN/killswitch, SQLite. |
| *(optional)* modular stack | `docker-compose.modular.yml` | PostgreSQL, separate worker, separate engine containers, VPN sidecar — for advanced isolation requirements. |

Deployment properties: bind mounts for config, media and downloads (one media mount so hardlinks work), env vars (`TZ`, `WHYDAH_DB_URL`, `WHYDAH_SECRET_KEY`, `WHYDAH_PORT`, paths), health checks, `restart: unless-stopped`, `deploy.resources` limits, `stop_grace_period`, graceful SIGTERM drain in both app processes, SQLite backup helpers, forward-only migrations run by the app on boot with a lock. `cap_add: [NET_ADMIN]` and `/dev/net/tun` are required for the embedded VPN. See `deploy/docker-compose.yml` and `deploy/.env.example`.

**Killswitch correctness:** the supervisor owns the container's network namespace. It pins scoped uids with `ip rule` to a dedicated route table whose default is `wg0`. qBittorrent and SABnzbd use a strict chain accepting only loopback, `wg0`, and the configured endpoint's UDP tuple; because encrypted outer packets inherit the originating uid, that endpoint exemption is required. In **Everything** mode the app uses a second chain that also allows TCP replies from the web port 8787, with a matching `ip rule` sending those replies via the main table; without it, routing the app would send the UI's responses into the tunnel. Everything else from a scoped uid, including IPv6, is dropped. The app exposes the supervisor's state through the embedded provider; the UI claims `protected (verified)` only when the tunnel is up, the exit IP is observed, and the deployment reports isolation. The control API is loopback-only and token-authenticated.

---

## 7. Security architecture (deliverable 13)

* Secrets (indexer API keys, client passwords, VPN keys, notification tokens, metadata keys) stored **encrypted at rest** (AES-256-GCM, key from `WHYDAH_SECRET_KEY` or a generated key file in the config volume) — never returned by the API in plaintext (write-only fields, masked reads).
* Sessions: opaque 256-bit tokens, hashed in DB, httpOnly + SameSite=Lax cookies, idle + absolute expiry, revocation; CSRF token for cookie-authenticated mutations; API keys for programmatic access with scopes.
* Input validation everywhere (zod), path-traversal prevention (all file ops resolve and assert inside configured roots), no shell interpolation (subprocess args as arrays), SSRF guards for user-supplied URLs (block loopback/link-local unless explicitly allowed for local indexers).
* Rate limiting on auth and webhooks; webhook signature verification (HMAC) option.
* Audit log for auth, config changes, destructive actions (delete, remove files), VPN toggles.
* The single container starts as root only so the PID 1 supervisor can create `wg0`, policy routes and iptables rules; it spawns the app as `PUID:PGID` (default `1000:1000`) and qBittorrent/SABnzbd as separate uids (59991/59992) with `PGID` as their group. The app-only images use a small entrypoint that drops root to `PUID:PGID`; neither runs the app as root. Capabilities are limited to `NET_ADMIN` plus `/dev/net/tun`; the container is not `privileged`. The VPN control API binds `127.0.0.1:8099` and requires a per-container token.
* Background job failures are always visible (jobs table + activity feed + notifications).

---

## 8. Technical blockers & integration challenges (deliverable 6)

1. **No Docker/Postgres on this dev machine.** Building and testing run on the local Node toolchain (SQLite driver for dev/tests, Postgres for production); the Docker Compose stack is written and validated by CI/ops on a Docker host.
2. **Tracker definitions cannot ship with credentials and must not circumvent ToS.** The catalog stores definitions/metadata only; users supply their own keys/credentials. Indexers that require bespoke anti-bot handling are supported via generic Torznab/Newznab where the tracker offers it; otherwise marked "unsupported — no public API".
3. **AniDB requires a registered client name and enforces strict rate limits** (approx. 1 request / 2 s, plus ban windows). It is a secondary provider behind the same rate-limited metadata service, never called in tight loops.
4. **TMDB rate limiting** is handled by the centralized service (§4); there is no scenario where UI refresh loops hit TMDB directly.
5. **VPN verification** requires network-level checks (route table, killswitch, exit IP). In the single container the root supervisor owns these; the app reports "unprotected" if it cannot observe the tunnel and exit IP rather than guessing. A true per-engine network namespace still requires the modular sidecar.
6. **SABnzbd/qBittorrent API coverage** is large; the adapters implement the full documented surface incrementally, and every UI control maps to a real API call (no decorative buttons).
7. **Anime episode mapping** is inherently ambiguous across providers; we keep explicit mapping tables + user overrides + confidence rather than a single heuristic.
8. **Filesystem notifications on network mounts** are unreliable by nature; hence the reconciliation fallback (§3).


---

## 9. Native tracker layer (Prowlarr/Jackett role)

Whydah does not require Prowlarr or Jackett. `IndexerService` owns a registry of
adapters (`createIndexerAdapter`) with two native implementations and a generic
Torznab/Newznab client:

| Kind | Transport | Credentials | Used for |
|---|---|---|---|
| `nyaa` | HTML search + RSS (no API) | none | anime search, sizes/seeders inline, RSS announcements |
| `iptorrents` | session cookie (form login) | username + password or pasted cookie, optional personal RSS | general search, `.torrent` fetch with session, RSS announcements |
| `torznab`/`newznab` | Torznab API | API key | any tracker that exposes the standard API (optionally via a proxy) |

Key behaviours:

* **Session-aware downloads.** Private trackers reject anonymous `.torrent`
  requests. `AcquisitionService` asks the adapter for bytes (`fetchTorrent`) and
  hands qBittorrent a file; public results keep using URLs/magnets.
* **Resolution for IRC.** Announce lines have no download link. `resolveByTitle`
  searches the tracker's own adapter and returns the real result (magnet or
  session download) before the grab is queued.
* **Torznab endpoint.** `/api/v1/proxy/torznab?apikey=…` exposes `caps` and
  search across all enabled indexers in the standard XML format, so an existing
  Sonarr/Radarr can point at Whydah instead of Prowlarr.
* **Isolation.** One failing tracker never fails a search (`Promise.allSettled`
  semantics with per-indexer health), and credentials are encrypted with the
  same `SecretBox` as every other secret.

## 10. Announcement engine (Autobrr role)

Sources are first-class rows (`announce_sources`), independent of filters:

* **IRC**: persistent TLS connections per source, NickServ/server passwords,
  channel joins, auto-rejoin and exponential reconnect (15 s → 5 min). Each line
  is parsed with the source's optional regex (named groups `title`, `category`,
  `size`, `url`), then evaluated.
* **Tracker presets remove the guesswork.** Connection details (server, TLS
  port fallback, channel, announce regex, and how to turn a details link into a
  download URL) ship as data in `announce/presets.ts`. Choosing IPTorrents fills
  everything; a "Detect connection" action probes the candidate endpoints and
  reports the working one. IPTorrents' announce channel is read-only and needs
  no account, so no credentials are requested at all.
* **Announce lines carry the torrent.** The IPTorrents bot sends
  `[Category] Title - https://…/details.php?id=N - 116.61 MB` with mIRC colour
  codes. The parser strips formatting, extracts the size and the details link,
  and the preset turns it into the exact `.torrent` download URL — no post-hoc
  search and no chance of grabbing a different release. Adding the IPTorrents
  indexer also creates its IRC source automatically (one setup step).
* **RSS**: any indexer's feed, polled on a schedule (`announcements.poll` every
  2 min) with the indexer's own session.
* **Deduplication** is persisted in `announce_seen(source, guid)` so a restart
  never re-grabs the same release.
* **Filters** are nested AND/OR trees bound to zero or more sources (zero =
  every source), with actions `notify`, `grab` (standalone, Autobrr-style) or
  `assign` (into a library item), cooldowns, dry-run simulation, and a live feed
  recording matched/rejected/grabbed rows with reasons.
* **Standalone grabs** create a decision + download without a library link; the
  import job later matches the file by release name or leaves it for manual
  import.

The IRC client is tested against an in-process fake IRC server (registration,
JOIN, PING/PONG, PRIVMSG delivery, reconnect backoff) so the protocol behaviour
is covered without external credentials.

### Anime numbering in release matching

`searchForItem` builds three things for anime: the requested episodes, an
absolute→position map, and per-season offsets (episodes preceding each season).
`matchEpisodes` accepts a release either in absolute form (`- 12`), in the
provider's own season form, or in a fan season form that is converted through
the offsets (`2nd Season - 08` → absolute 20 when season 2 starts at 13), so a
single engine serves both numbering conventions. When a provider collapses all
fan seasons into one season, the conversion is impossible by construction; the
release is still surfaced with a rejection reason, and the mapping is documented
as a known limitation rather than guessed.
