/**
 * @whydah/core — domain layer. No HTTP concerns; the server composes these
 * services, the worker runs their jobs.
 */
export * from "./db/index.js";
export * as schema from "./db/schema.js";
export { migrate, loadMigrations } from "./db/migrate.js";

export * from "./lib/ids.js";
export * from "./lib/crypto.js";
export * from "./lib/errors.js";
export * from "./lib/fs-errors.js";
export * from "./lib/logger.js";
export * from "./lib/http.js";
export * from "./lib/events.js";
export * from "./lib/settings.js";
export * from "./lib/zoned-time.js";
export { hashPassword, verifyPassword, needsRehash } from "./lib/password.js";

export * from "./jobs/types.js";
export { JobEngine } from "./jobs/engine.js";
export { Scheduler, nextRun } from "./jobs/scheduler.js";

export * from "./providers/registry.js";

export * from "./modules/manifest.js";
export * from "./modules/kinds.js";
export * from "./modules/registry.js";

export * from "./release/types.js";
export { parseReleaseName, extractEpisodes, extractTitle, detectResolution, qualityLabel } from "./release/parser.js";

export * from "./quality/definitions.js";
export * from "./quality/customFormats.js";
export * from "./quality/profiles.js";
export * from "./transcode/service.js";
export * from "./transcode/scope.js";

export * from "./evaluation/matcher.js";
export * from "./evaluation/audioPolicy.js";
export * from "./evaluation/engine.js";

export * from "./metadata/types.js";
export { MetadataService } from "./metadata/service.js";
export { TmdbProvider } from "./metadata/tmdb.js";
export { TvdbProvider } from "./metadata/tvdb.js";
export { fetchSeriesAirTime, parseTvMazeAirTime } from "./metadata/airtimes.js";
export type { SeriesAirTime } from "./metadata/airtimes.js";

export * from "./auth/service.js";

export * from "./downloads/types.js";
export * from "./downloads/paths.js";
export { QbittorrentAdapter } from "./downloads/qbittorrent.js";
export { SabnzbdAdapter } from "./downloads/sabnzbd.js";
export { TransmissionAdapter } from "./downloads/transmission.js";
export { NzbgetAdapter } from "./downloads/nzbget.js";

export * from "./seeding/policy.js";
export { classifyTrackerPrivacy, isPublicTrackerUrl, trackerHost } from "./downloads/tracker-kind.js";

export * from "./vpn/types.js";
export { MullvadProvider } from "./vpn/mullvad.js";
export { EmbeddedWireGuardProvider } from "./vpn/embedded.js";
export { ConfigFileVpnProvider } from "./vpn/wireguard.js";
export { VpnService } from "./vpn/service.js";
export { VpnPortForwardService } from "./vpn/port-forward.js";

export * from "./scan/scanner.js";
export * from "./scan/analyzer.js";
export * from "./storage/archives.js";
export { MkvTitleCleaner, isMkvPath, parseMkvIdentification, parseMkvTagsXml, parseFfprobeIdentification, buildMkvPurgeArgs } from "./storage/mkv-titles.js";
export type { MkvCleanOutcome, MkvCleanOptions, MkvTitleInfo, MkvTrackName } from "./storage/mkv-titles.js";

export * from "./indexers/types.js";
export { TorznabAdapter, validateIndexerConfig } from "./indexers/torznab.js";
export { NyaaAdapter, parseNyaaSearch, parseNyaaRss, buildQuery } from "./indexers/nyaa.js";
export { IptorrentsAdapter, parseIptorrentsTable, parseIptorrentsRss, iptLogin as iptorrentsLogin } from "./indexers/iptorrents.js";
export { createIndexerAdapter } from "./indexers/factory.js";
export { toParsedRelease, bestTitleMatch } from "./indexers/release.js";
export { IndexerService } from "./indexers/service.js";

export * from "./catalog/items.js";
export { ConfigService, seedDefaults, NAMING_PRESETS } from "./catalog/config.js";
export { ImportListService } from "./catalog/import-lists.js";
export type { ImportList, ImportListKind } from "./catalog/import-lists.js";
export { CollectionService } from "./catalog/collections.js";
export { RequestService } from "./requests/service.js";
export type { MediaRequest, RequestStatus } from "./requests/service.js";
export { RequestListService, parseRequestListReference, parseImdbCsv } from "./requests/lists.js";
export type { RequestList, RequestListResult, RequestListProvider, RequestListKind } from "./requests/lists.js";
export type { Collection, CollectionRules } from "./catalog/collections.js";
export { SearchService } from "./search/service.js";
export { AcquisitionService, WhidahMissingClient } from "./orchestration/acquisition.js";

export * from "./import/naming.js";
export { ImportService, subtitleSuffix } from "./import/service.js";
export { animeAudioVerdict } from "./import/audio.js";
export { extractEpisodeTitle, matchEpisodeByTitle } from "./import/episode-title.js";
export { SUBTITLE_EXTENSIONS } from "./import/extensions.js";
export { LibrarySync, parseFolderHint } from "./import/library-sync.js";
export { isStillAiringStatus, shouldMonitorImport, type ImportMonitoringPolicy } from "./import/monitoring.js";
export { normalizeSortTitle, sortLetter, stripLeadingArticle } from "./lib/sort-title.js";

export { AnimeMappingService } from "./anime/mapping.js";
export { MovieService } from "./movies/service.js";
export { SeriesService } from "./series/service.js";

export * from "./announce/filter.js";
export { AnnouncementService, filterSourceIds, filterApplies } from "./announce/service.js";
export { IrcClient, parseAnnounceLine } from "./announce/irc.js";

export * from "./subtitles/index.js";

export * from "./music/index.js";

export * from "./subsonic/index.js";

export * from "./notifications/providers.js";
export { NotificationService } from "./notifications/service.js";

export * from "./automation/engine.js";

export { StorageService } from "./storage/service.js";
export { ArtworkService } from "./artwork/service.js";
export type { ArtworkKind, OverlayOptions } from "./artwork/service.js";
