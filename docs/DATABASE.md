# Whydah — Data Model

PostgreSQL 16 in production, SQLite-compatible subset in dev/tests (Drizzle schema is written to stay portable: no PG-only types outside `jsonb`→`text` abstraction and `SKIP LOCKED` usage isolated in the job store).

Naming: `snake_case`, all ids `text` (ULID) generated in app code, all timestamps `timestamptz` (stored as integer ms in SQLite via Drizzle `integer({mode:'timestamp_ms'})`).

## Core catalog

| Table | Key columns | Notes |
|---|---|---|
| `library_items` | `id, kind(movie/series/anime), title, sort_title, year, status(announced/in_cinema/released/continuing/ended), monitored, root_folder_id, quality_profile_id, added_at, tmdb_id, tvdb_id, anidb_id, imdb_id, overview, images(json), tags(json), content_category` | Unified item. One row per movie/series; anime is a `kind` with extra profile fields. |
| `item_versions` | `id, item_id, name(edition/language/variant), quality_profile_id, monitored, cutoff_override, naming_override, preferred_languages, is_preferred, created_at` | Multiple editions/versions per movie. Each version independently monitored + upgradeable. |
| `seasons` | `id, item_id, season_number, monitored, overview, images` | |
| `episodes` | `id, item_id, season_id, season_number, episode_number, absolute_number, air_date, title, monitored, has_file, scene_season, scene_episode, tvdb_id, anidb_id, mapping_source(provider/user/auto), mapping_confidence` | Anime absolute numbering lives here. |
| `anime_mappings` | `id, item_id, anidb_id, mapping(jsonb)` | Provider↔absolute mapping sets. |
| `media_files` | `id, path, size, mtime, dev, inode, kind, item_id, episode_id, version_id, parsed_title, parsed_year, parsed_season, parsed_episode, parsed_absolute, parsed_group, quality_json, analysis_id, status(ok/missing/unmapped/duplicate), added_at, last_seen_at` | Stage 0/1/2 output. No stream data. |
| `media_analysis` | `id, path, size, mtime, dev, inode, analyzer_version, video(jsonb), audio(jsonb), subtitles(jsonb), container, duration_ms, bitrate, hdr(jsonb), audio_languages(jsonb), audio_language_confidence, analyzed_at, completeness` | Stage 3 cache. Unique on `(path,size,mtime,dev,inode,analyzer_version)`. |
| `file_history` | `id, media_file_id, action(imported/renamed/upgraded/deleted/moved), from_path, to_path, reason, at` | |

## Configuration

| Table | Notes |
|---|---|
| `root_folders` | `id, path, category(movies/series/anime), free_space_min_gb, quota_gb, naming_preset` |
| `quality_profiles` | `id, name, cutoff_quality_id, upgrade_allowed, items(json array of quality ids + order), min_size, max_size, language, custom_format_scores(json), description` |
| `quality_definitions` | `id, name, source, resolution, modifier, order, min_size, max_size` (per-resolution custom size limits) |
| `custom_formats` | `id, name, include_when(jsonb spec tree), exclude_when(jsonb), score_default, builtin_key` |
| `release_profiles` | `id, name, category(anime/…), required_terms, ignored_terms, preferred_groups, blocked_groups, audio_policy, subtitle_language, allow_unverified_audio, preferred_sources, preferred_codecs, batch_preference` |
| `naming_configs` | `id, name, preset(plex/jellyfin/emby/custom), movie_folder, movie_file, edition_suffix, series_folder, season_folder, episode_file, multi_episode_file, specials_folder` |
| `indexers` | `id, name, kind(torznab/newznab/custom), base_url, api_key_enc, categories(json), caps(json), priority, enabled, enable_movies/tv/anime, health_json, last_test_at, rate_limit_json` |
| `tracker_catalog` | `id, slug, name, type(public/private), website, description, categories(json), auth_kind(api_key/cookie/irc/rss), invitation, definition(json), updated_at` | Definitions are data, not code. |
| `download_clients` | `id, name, kind(torrent/usenet), engine(qbittorrent/sabnzbd/…), url, username, password_enc, api_key_enc, category, priority, enabled, download_dir, remote_path, local_path, health_json` |
| `seeding_policies` | `id, name, applies_to(public/private/any/tracker/category/torrent), match(jsonb), conditions(jsonb AND/OR tree), action(stop/pause/remove), priority` |
| `download_routing_rules` | `id, name, when(jsonb), prefer(kind), client_id, order` |
| `vpn_configs` | `id, provider(mullvad/wireguard/openvpn/custom), protocol, server, country, config_enc, scope(torrent/usenet/both), enabled, auto_reconnect` |
| `notification_providers` | `id, kind(discord/telegram/pushover/email/webhook), name, settings_enc(json), enabled` |
| `notification_rules` | `id, name, trigger_type, when(jsonb), provider_ids(json)` |
| `metadata_providers` | `id, kind(tmdb/tvdb/anidb/custom), name, api_key_enc, enabled, priority, rate_limit_json, capabilities(json)` |
| `subtitle_providers` | `id, kind(opensubtitles/custom), name, api_key_enc, settings_enc, quota_json, enabled` — API keys/account credentials are entered in Settings and encrypted with the app secret. |
| `subtitle_profiles` | `id, name, languages(json), is_default, created_at, updated_at` — language, forced and hearing-impaired requirements. |
| `subtitle_tracks` | `id, media_file_id, kind(embedded/external), path/stream_index, language, format, forced/default/hearing_impaired flags, origin, provider metadata, score, present, updated_at` |
| `subtitle_history` | `id, media_file_id, item_id, episode_id, action, status, provider_id, language, flags, release_name, path, job_id, detail, created_at` |
| `import_lists` | `id, kind(trakt/tmdb_list/imdb/letterboxd/custom), name, settings_enc, auto_monitor, sync_interval_min` |
| `automation_rules` | `id, name, trigger_type, conditions(jsonb), actions(jsonb), enabled, dry_run, last_run_at` |
| `users` | `id, username, password_hash(argon2), role(admin/user/readonly), api_key_hash, created_at, last_login_at, disabled` |
| `sessions` | `id, user_id, token_hash, csrf_token, created_at, expires_at, last_seen_at, ip, user_agent` |
| `settings` | `key, value(jsonb), updated_at` — global typed settings (media analysis concurrency, reconciliation interval, etc.) |
| `audit_log` | `id, at, user_id, action, target, detail(jsonb), ip` |

## Acquisition & evaluation

| Table | Notes |
|---|---|
| `release_decisions` | `id, item_id, episode_id, version_id, source(search/rss/announcement/manual/automation), indexer_id, release(jsonb), score, accepted, reasons(json array of {rule, result, detail, delta}), created_at` | Full explainability for every evaluation. |
| `grabs` | `id, decision_id, download_client_id, download_id, info_hash/nzo_id, added_at, status(queued/downloading/completed/imported/failed/removed), failure_reason` |
| `downloads` | `id, grab_id, client_id, external_id, title, kind, size, downloaded, speed, eta, status, category, files(json), trackers(json), seeding_policy_id, policy_state(json), last_update_at` | Mirrors client state; also history of completed. |
| `blocklist` | `id, item_id, release_title, indexer_id, reason, at` |
| `activity` | `id, at, level, category, title, message, item_id, grab_id, job_id` | The Activity feed (everything user-visible). |
| `announcement_filters` | `id, name, enabled, sources(json), filter(jsonb AND/OR tree), template, action(json: grab/notify/assign), client_id, cooldown_sec, priority, dry_run` |
| `announcements` | `id, at, source, release(jsonb), matched_filter_id, match_score, grabbed, rejected_reason, status` |

## Infrastructure

| Table | Notes |
|---|---|
| `jobs` | `id, type, category, priority, status, dedupe_key, payload, attempts, max_attempts, timeout_ms, resources(json), run_at, started_at, finished_at, heartbeat_at, progress, result, error` + index on `(status, priority, run_at)` |
| `job_history` | archived finished jobs (retention) |
| `schedules` | `id, job_type, cron, payload, enabled, last_run_at, next_run_at` |
| `metadata_cache` | `id, provider, cache_key, payload(json), fetched_at, expires_at, etag` |
| `metadata_request_stats` | `provider, window_start, count` — rate limiter persistence + health |
| `artwork_cache` | `id, url_hash, url, path, content_type, size, fetched_at` — maintenance prunes entries older than 180 days or beyond 512 MiB |
| `music_discovery_cache` | `key, payload(json), expires_at, created_at` — short-lived cache for external artist top tracks, song searches, discographies and charts |
| `events_outbox` | `id, at, type, payload, processed_at` — durable event bus for automation |
| `backups` | `id, at, path, size, kind(db/config), status` |
| `feature_flags` / settings for plugin registry | `plugins` table: `id, name, version, api_version, permissions, enabled, status, error` |

## Indexes (representative)

`media_files(path)` unique; `media_files(item_id)`, `media_files(status)`; `media_analysis(path,size,mtime,dev,inode,analyzer_version)` unique; `episodes(item_id,season_number,episode_number)` unique; `episodes(item_id,absolute_number)`; `jobs(status,priority,run_at)`; `jobs(dedupe_key) WHERE status IN ('queued','running')` unique partial; `release_decisions(item_id,created_at)`; `downloads(external_id,client_id)`; `activity(at DESC)`; `metadata_cache(cache_key)` unique; `metadata_cache(expires_at)`.

## Transactions & concurrency

* Grab flow: `release_decisions` + `grabs` + `downloads` + `activity` in one transaction.
* Job claim: `SELECT … FOR UPDATE SKIP LOCKED` (PG) / `BEGIN IMMEDIATE` serialized claim (SQLite dev).
* Episode/season monitoring updates: single transaction per item.
* Import: file row insert/update and `media_files` linkage in one transaction; filesystem move is staged then recorded with `file_history` for recovery.

## Retention

Configurable: `activity` 90 d, `job_history` 30 d, `release_decisions` 180 d, `metadata_cache` TTL-based, `announcements` 30 d. A maintenance job prunes.
