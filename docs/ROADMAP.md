# Whydah — Implementation Roadmap (deliverable 5)

Each phase ends with a runnable state and tests for what was added. The feature matrix (`FEATURE_MATRIX.md`) is updated at the end of every phase.

## Phase 1 — Research & architecture ✅ (this milestone)
Parity checklists, stack decision, schema, module boundaries, job architecture, media-analysis design, metadata rate-limit design, Docker strategy, UX direction, blockers.

## Phase 2 — Foundation ✅
1. Monorepo (pnpm workspaces): `packages/core` (domain, no HTTP), `apps/server` (Fastify), `apps/web` (React/Vite).
2. `@whydah/core`: settings + secret encryption, DB (Drizzle) + migrations, event bus + outbox, job engine (priority/dedupe/retry/timeout/resource limits), scheduler, logging, error taxonomy.
3. Provider registries: metadata, indexer, download client, VPN, notification, import list, automation action, parser, analyzer.
4. Auth: users, sessions, API keys, CSRF, roles, audit log, first-run setup wizard.
5. Fastify API v1 with zod schemas, error envelope, rate limiting, OpenAPI-ish docs.
6. Docker Compose (app, worker, postgres, torrent, usenet, optional VPN sidecar), healthchecks, graceful shutdown, migrations on boot.
7. Web shell: design tokens, layout, nav manifest, dashboard skeleton, settings frame, command palette, theme switch.
8. Tests: DB migrations, job engine (dedupe/retry/limits), auth.

## Phase 3 — Core media management ✅
1. Release parser (default + anime chain) with fixture suite.
2. Quality definitions/profiles/custom formats + scoring engine.
3. Centralized evaluation engine: match → hard rejects → custom format scores → upgrade eligibility → explanation tree.
4. Metadata service (cache, dedupe, priority queue, rate limiter, circuit breaker) + TMDB/TVDB adapters.
5. Catalog: movies (versions/editions), series (seasons/episodes), anime (numbering maps, audio policy).
6. Scanning pipeline: discovery, cheap identification, matching, analysis queue, cache invalidation.
7. Import: naming presets (Plex/Jellyfin/Emby) + template engine + preview, hardlink/copy/move, unmapped inbox, Sonarr/Radarr migration.
8. UI: library views, item detail, add/search, settings for quality/naming.

## Phase 4 — Download infrastructure ◐ (adapters, UI, seeding, VPN implemented; live-engine validation pending)
Torrent adapter (qBittorrent) + full torrent UI; seeding policy engine (AND/OR, public/private, per tracker/category, policy display); usenet adapter (SABnzbd) + UI; download orchestration/routing; VPN adapters + status + fail-closed checks + leak tests.

## Phase 5 — Indexers & announcements ◐ (RSS/Torznab sources done; IRC pending)
Indexer registry, newznab/torznab adapters, tracker catalog data, health; announcement sources (IRC, RSS, Torznab/Newznab pollers); filter engine with nested groups + presets; grab actions with cooldown/dedupe; live feed + simulation.

## Phase 6 — Advanced ◐ (automation, notifications, storage, debugger, backups done; request lists done)
Automation builder (triggers/actions, dry-run, history); notifications; discovery + request lists; storage management & forecasting; release decision debugger UI; backups/restore; config export/import; global search; dashboard widgets config.

## Phase 7 — Testing & polish ◐ (64 tests + containerized run; live integration pass pending)
Full workflow tests, anime numbering fixtures, audio-language tests, rate-limit storm tests, media-analysis concurrency tests, restart recovery, Docker smoke tests, docs, UI consistency pass, feature matrix finalization.

## Current state (2026-12-06)

- 64 automated tests: release parser fixtures (scene/anime/multi-episode/daily), evaluation and audio
  policy, custom formats, quality resolution, naming templates, job engine (dedupe, retries, resource
  limits, priorities, cancellation), metadata service (dedupe, cache, rate limiting), seeding policy
  engine, announcement filters, automation conditions, crypto, password hashing, migrations (SQLite +
  PostgreSQL parity), catalog (versions, episodes, monitoring, calendar), and API integration tests via
  Fastify inject (auth, CSRF, validation, config, scan job execution, dashboard, endpoint sweep).
- Docker image built and run on `scareypit` against PostgreSQL 16: migrations applied, first-run setup,
  root-folder creation, a library scan executed by the worker, dashboard/health endpoints healthy, SPA
  served. Test containers were removed afterwards.
- Web UI verified in a browser: sign-in, dashboard, settings, libraries, light/dark themes, keyboard
  palette.

## Live deployment (2026-12-06)

Deployed on `scareypit` as the `whydah` compose project (own containers/volumes, port 8787):

- whydah-db (PostgreSQL 16), whydah (API + UI), whydah-worker (jobs), whydah-torrent (qBittorrent,
  web UI 8080, peer 58891), whydah-usenet (SABnzbd, web UI 8081). Existing `reelscarey`/`qbt`
  containers untouched.
- TMDB is configured from `WHYDAH_TMDB_KEY` (v4 read token supported; `Authorization: Bearer`).
- Existing library imported via the metadata-first sync: 1,430 movies, 340 series, 255 anime,
  19,676 files linked to 17,277 episodes, 45 files unresolved (bad folder ids / provider gaps).
- Both download clients pass their connection tests (qBittorrent v5.3.0, SABnzbd 5.1.3).

## Native trackers & announcement client (2026-12-06)

- **Indexers**: native Nyaa and IPTorrents adapters (search, RSS, session-aware
  `.torrent` fetch, title resolution for IRC), adapter factory, encrypted
  per-indexer secrets, Torznab/Newznab still supported, and a Torznab endpoint
  (`/api/v1/proxy/torznab`) so other *Arr apps can consume Whydah's indexers.
- **Announcements**: `announce_sources` (IRC/RSS) independent of filters,
  persistent IRC client with reconnect/backoff, per-source announce regex,
  persisted dedupe, cooldown, standalone grabs, live feed and line tester.
- **Verification**: live Nyaa search + RSS poll exercised (75 items processed,
  filter matching, feed rows, Torznab proxy), plus anime season-offset matching;
  IPTorrents parsing covered by fixtures and credential-guard tests — live IPT
  needs the user's account. 91 automated tests pass.

## Single-container deployment (2026-12-07)

The five-container stack (app, worker, PostgreSQL, qBittorrent, SABnzbd) was replaced by one
container: the API and job engine run in-process, the database is SQLite, and qBittorrent 4.6.3 and
SABnzbd 4.2.2 are supervised inside the same image (`deploy/embedded/supervisor.mjs`). Engines bind
to loopback; only 8787 and the torrent peer port are published. First boot seeds both download
clients, the Nyaa indexer and feed, IPTorrents IRC, and `/storage` root folders.

WireGuard is now embedded too: the root supervisor in the same container owns `wg0`, policy routes
for the scoped uids and an iptables killswitch (with an exception for the endpoint's encapsulated
UDP traffic). Settings → VPN accepts a pasted WireGuard config and offers Torrent or Both scopes;
no sidecar is required. Verified live: handshake, exit IP, app/Usenet routing in Both scope,
fail-closed disconnect and restart restoration.

The modular stack is retained as `docker-compose.modular.yml` for PostgreSQL, true per-engine
network namespaces and a gluetun-style sidecar. The live instance was migrated to the single
container; the library was re-imported from disk (watch history/filters were recreated from an
exported copy).

## Calendar & release types (2026-12-07)

- **Unified calendar** at `/calendar`: month grid across Movies, TV Shows and Anime, with per-library
  toggles, monitored-only filtering, missing vs on-disk state, and season/series finale badges.
- **Local air times**: TMDB episode air dates are date-only, so a background job enriches series
  with their network air time and IANA timezone from TVMaze. The calendar converts each episode to
  a real instant and renders it in the viewer's local time; shows without a broadcast timezone show
  no time label in the grid and "time not available" in the day agenda. Movie release-date events
  say "release date" rather than implying a broadcast time.
- **Movie release windows**: TMDB `/movie/{id}/release_dates` supplies theatrical, digital/streaming
  and physical/Blu-ray dates, stored separately and shown as distinct calendar events. Region is
  configurable via `WHYDAH_RELEASE_REGION` (default `US`); existing libraries can be backfilled from
  the API or the job runner.
- **Verification**: automated tests cover timezone conversion (EST/EDT/India/Tokyo), TVMaze payload
  parsing, release-window filters and air-time calendar events; the live library backfill was run
  after deploying migration `0005_movie_release_dates.sql`.
