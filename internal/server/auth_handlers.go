package server

import (
	"context"
	"database/sql"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/auth"
	"github.com/faaaaq/whydah/internal/modules"
)

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("GET /api/v1/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"uptimeMs": time.Since(s.startedAt).Milliseconds(),
		})
	})
	s.mux.HandleFunc("GET /api/v1/system/version", func(w http.ResponseWriter, r *http.Request) {
		version := os.Getenv("WHYDAH_VERSION")
		if version == "" {
			version = s.version
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"version": version,
			"node":    "go",
			"driver":  s.cfg.DB.Driver,
		})
	})

	s.mux.HandleFunc("GET /api/v1/auth/status", s.handle(s.handleAuthStatus))
	s.mux.HandleFunc("GET /api/v1/auth/setup/modules", s.handle(s.handleSetupModules))
	s.mux.HandleFunc("POST /api/v1/auth/setup", s.handle(s.handleSetup))
	s.mux.HandleFunc("POST /api/v1/auth/login", s.handle(s.handleLogin))
	s.mux.HandleFunc("POST /api/v1/auth/logout", s.handle(s.handleLogout))
	s.mux.HandleFunc("GET /api/v1/auth/me", s.handle(s.handleMe))
	s.mux.HandleFunc("POST /api/v1/auth/password", s.handle(s.handlePassword))
	s.mux.HandleFunc("POST /api/v1/auth/apikey", s.handle(s.handleCreateAPIKey))
	s.mux.HandleFunc("DELETE /api/v1/auth/apikey", s.handle(s.handleRevokeAPIKey))
	s.mux.HandleFunc("GET /api/v1/auth/invite/{token}", s.handle(s.handleInviteInfo))
	s.mux.HandleFunc("POST /api/v1/auth/invite/{token}", s.handle(s.handleAcceptInvite))
	s.mux.HandleFunc("GET /api/v1/auth/oidc/login", s.handle(s.handleOIDCLogin))
	s.mux.HandleFunc("GET /api/v1/auth/oidc/callback", s.handle(s.handleOIDCCallback))

	s.mux.HandleFunc("GET /api/v1/users", s.handle(s.handleListUsers))
	s.mux.HandleFunc("POST /api/v1/users", s.handle(s.handleCreateUser))
	s.mux.HandleFunc("POST /api/v1/users/{id}/invite", s.handle(s.handleCreateInvite))
	s.mux.HandleFunc("PATCH /api/v1/users/{id}", s.handle(s.handlePatchUser))
	s.mux.HandleFunc("DELETE /api/v1/users/{id}", s.handle(s.handleDeleteUser))
	s.mux.HandleFunc("GET /api/v1/audit", s.handle(s.handleAudit))

	s.mux.HandleFunc("GET /api/v1/modules", s.handle(s.handleModules))
	s.mux.HandleFunc("GET /api/v1/settings", s.handle(s.handleGetSettings))
	s.mux.HandleFunc("PATCH /api/v1/settings", s.handle(s.handlePatchSettings))
	s.mux.HandleFunc("GET /api/v1/library", s.handle(s.handleListLibrary))
	s.mux.HandleFunc("GET /api/v1/library/{id}", s.handle(s.handleGetLibraryItem))
	s.mux.HandleFunc("GET /api/v1/collections", s.handle(s.handleListCollections))
	s.mux.HandleFunc("POST /api/v1/collections", s.handle(s.handleSaveCollection))
	s.mux.HandleFunc("DELETE /api/v1/collections/{id}", s.handle(s.handleDeleteCollection))
	s.mux.HandleFunc("GET /api/v1/collections/{id}", s.handle(s.handleGetCollection))
	s.mux.HandleFunc("POST /api/v1/collections/{id}/items", s.handle(s.handleAddCollectionItems))
	s.mux.HandleFunc("DELETE /api/v1/collections/{id}/items/{itemId}", s.handle(s.handleRemoveCollectionItem))
	s.mux.HandleFunc("GET /api/v1/calendar", s.handle(s.handleCalendar))
	s.mux.HandleFunc("GET /api/v1/system/health", s.handle(s.handleSystemHealth))
	s.mux.HandleFunc("GET /api/v1/dashboard", s.handle(s.handleDashboard))
	s.mux.HandleFunc("GET /api/v1/system/jobs", s.handle(s.handleListJobs))
	s.mux.HandleFunc("POST /api/v1/system/jobs", s.handle(s.handleEnqueueJob))
	s.mux.HandleFunc("POST /api/v1/system/jobs/acknowledge", s.handle(s.handleAcknowledgeJobs))
	s.mux.HandleFunc("DELETE /api/v1/system/jobs/{id}", s.handle(s.handleCancelJob))
	s.mux.HandleFunc("GET /api/v1/system/activity-feed", s.handle(s.handleActivityFeed))
	s.mux.HandleFunc("GET /api/v1/system/metadata/health", s.handle(s.handleMetadataHealth))
	s.mux.HandleFunc("POST /api/v1/system/metadata/refresh", s.handle(s.handleMetadataRefresh))
	s.mux.HandleFunc("POST /api/v1/seeding/evaluate", s.handle(s.handleSeedingEvaluate))
	s.mux.HandleFunc("GET /api/v1/discover/search", s.handle(s.handleDiscoverSearch))
	s.mux.HandleFunc("GET /api/v1/discover/details", s.handle(s.handleDiscoverDetails))
	s.mux.HandleFunc("GET /api/v1/discover/trending", s.handle(s.handleDiscoverTrending))
	s.mux.HandleFunc("GET /api/v1/discover/people", s.handle(s.handleDiscoverPeople))
	s.mux.HandleFunc("GET /api/v1/discover/ignored", s.handle(s.handleListIgnoredDiscover))
	s.mux.HandleFunc("POST /api/v1/discover/ignored", s.handle(s.handleIgnoreDiscoverTitle))
	s.mux.HandleFunc("DELETE /api/v1/discover/ignored/{tmdbId}", s.handle(s.handleUnignoreDiscoverTitle))
	s.mux.HandleFunc("GET /api/v1/people/{id}", s.handle(s.handlePersonDetails))

	s.mux.HandleFunc("GET /api/v1/requests", s.handle(s.handleListRequests))
	s.mux.HandleFunc("POST /api/v1/requests", s.handle(s.handleCreateRequest))
	s.mux.HandleFunc("POST /api/v1/requests/{id}/approve", s.handle(s.handleApproveRequest))
	s.mux.HandleFunc("DELETE /api/v1/requests/{id}", s.handle(s.handleDeleteRequest))
	s.mux.HandleFunc("POST /api/v1/requests/{id}/reject", s.handle(s.handleRejectRequest))
	s.mux.HandleFunc("GET /api/v1/requests/lists", s.handle(s.handleListRequestLists))
	s.mux.HandleFunc("GET /api/v1/requests/lists/providers", s.handle(s.handleRequestListProviders))
	s.mux.HandleFunc("POST /api/v1/library", s.handle(s.handleAddLibraryItem))
	s.mux.HandleFunc("POST /api/v1/library/monitoring", s.handle(s.handleSetLibraryKindMonitoring))
	s.mux.HandleFunc("PATCH /api/v1/library/bulk", s.handle(s.handleBulkUpdateLibrary))
	s.mux.HandleFunc("POST /api/v1/library/search-monitored", s.handle(s.handleSearchMonitored))
	s.mux.HandleFunc("POST /api/v1/library/apply-monitoring-policy", s.handle(s.handleApplyMonitoringPolicy))
	s.mux.HandleFunc("POST /api/v1/library/rename/preview", s.handle(s.handleRenamePreview))
	s.mux.HandleFunc("POST /api/v1/library/rename/apply", s.handle(s.handleRenameApply))
	s.mux.HandleFunc("POST /api/v1/library/transcode", s.handle(s.handleBulkTranscode))
	s.mux.HandleFunc("POST /api/v1/library/backfill-release-dates", s.handle(func(w http.ResponseWriter, r *http.Request) error {
		return s.handleBackfillJob(w, r, "metadata.movie_release_dates")
	}))
	s.mux.HandleFunc("POST /api/v1/library/backfill-details", s.handle(func(w http.ResponseWriter, r *http.Request) error {
		return s.handleBackfillJob(w, r, "metadata.backfill_details")
	}))
	s.mux.HandleFunc("POST /api/v1/library/backfill-ratings", s.handle(func(w http.ResponseWriter, r *http.Request) error {
		return s.handleBackfillJob(w, r, "metadata.external_ratings")
	}))
	s.mux.HandleFunc("POST /api/v1/library/backfill-air-times", s.handle(func(w http.ResponseWriter, r *http.Request) error {
		return s.handleBackfillJob(w, r, "metadata.series_air_times")
	}))
	s.mux.HandleFunc("GET /api/v1/library/{id}/folder", s.handle(s.handleGetLibraryFolder))
	s.mux.HandleFunc("POST /api/v1/library/{id}/folder", s.handle(s.handleCreateLibraryFolder))
	s.mux.HandleFunc("PATCH /api/v1/library/{id}", s.handle(s.handleUpdateLibraryItem))
	s.mux.HandleFunc("DELETE /api/v1/library/{id}", s.handle(s.handleDeleteLibraryItem))
	s.mux.HandleFunc("GET /api/v1/library/{id}/versions", s.handle(s.handleListLibraryVersions))
	s.mux.HandleFunc("POST /api/v1/library/{id}/versions", s.handle(s.handleAddLibraryVersion))
	s.mux.HandleFunc("PATCH /api/v1/versions/{id}", s.handle(s.handleUpdateVersion))
	s.mux.HandleFunc("DELETE /api/v1/versions/{id}", s.handle(s.handleDeleteVersion))
	s.mux.HandleFunc("GET /api/v1/library/{id}/seasons", s.handle(s.handleListLibrarySeasons))
	s.mux.HandleFunc("PUT /api/v1/library/{id}/seasons/{season}", s.handle(s.handleSetLibrarySeasonMonitoring))
	s.mux.HandleFunc("GET /api/v1/library/{id}/episodes", s.handle(s.handleListLibraryEpisodes))
	s.mux.HandleFunc("PATCH /api/v1/library/{id}/episodes", s.handle(s.handleSetLibraryEpisodeMonitoring))
	s.mux.HandleFunc("PATCH /api/v1/library/{id}/episodes/{episodeId}/mapping", s.handle(s.handleOverrideEpisodeMapping))
	s.mux.HandleFunc("GET /api/v1/wanted/missing", s.handle(s.handleWantedMissing))
	s.mux.HandleFunc("GET /api/v1/library/{id}/search", s.handle(s.handleGetLibrarySearch))
	s.mux.HandleFunc("POST /api/v1/library/{id}/search", s.handle(s.handleSearchLibraryItem))
	s.mux.HandleFunc("POST /api/v1/library/{id}/manual-torrent", s.handle(s.handleManualTorrent))
	s.mux.HandleFunc("POST /api/v1/library/{id}/grab", s.handle(s.handleGrabRelease))
	s.mux.HandleFunc("POST /api/v1/library/{id}/manual-import", s.handle(s.handleManualImport))
	s.mux.HandleFunc("POST /api/v1/library/{id}/transcode", s.handle(s.handleItemTranscode))

	s.mux.HandleFunc("POST /api/v1/import/file", s.handle(s.handleImportFile))
	s.mux.HandleFunc("POST /api/v1/import/directory", s.handle(s.handleImportDirectory))
	s.mux.HandleFunc("POST /api/v1/import/preview", s.handle(s.handleImportPreview))
	s.mux.HandleFunc("GET /api/v1/import/naming/preview", s.handle(s.handleImportNamingPreview))
	s.mux.HandleFunc("POST /api/v1/import/sonarr/preview", s.handle(s.handleImportSonarrPreview))
	s.mux.HandleFunc("POST /api/v1/import/sonarr/commit", s.handle(s.handleImportSonarrCommit))
	s.mux.HandleFunc("POST /api/v1/import/radarr/preview", s.handle(s.handleImportRadarrPreview))
	s.mux.HandleFunc("POST /api/v1/import/radarr/commit", s.handle(s.handleImportRadarrCommit))
	s.mux.HandleFunc("GET /api/v1/import/history", s.handle(s.handleImportHistory))

	s.mux.HandleFunc("GET /api/v1/announcements/tracker-presets", s.handle(s.handleAnnouncementTrackerPresets))
	s.mux.HandleFunc("POST /api/v1/announcements/irc/detect", s.handle(s.handleAnnouncementDetectIrc))
	s.mux.HandleFunc("GET /api/v1/announcements/sources", s.handle(s.handleAnnouncementSourcesList))
	s.mux.HandleFunc("POST /api/v1/announcements/sources", s.handle(s.handleAnnouncementSourceSave))
	s.mux.HandleFunc("DELETE /api/v1/announcements/sources/{id}", s.handle(s.handleAnnouncementSourceDelete))
	s.mux.HandleFunc("POST /api/v1/announcements/sources/{id}/test", s.handle(s.handleAnnouncementSourceTest))
	s.mux.HandleFunc("GET /api/v1/announcements/presets", s.handle(s.handleAnnouncementPresets))
	s.mux.HandleFunc("GET /api/v1/announcements/filters", s.handle(s.handleAnnouncementFiltersList))
	s.mux.HandleFunc("POST /api/v1/announcements/filters", s.handle(s.handleAnnouncementFilterSave))
	s.mux.HandleFunc("DELETE /api/v1/announcements/filters/{id}", s.handle(s.handleAnnouncementFilterDelete))
	s.mux.HandleFunc("GET /api/v1/announcements/feed", s.handle(s.handleAnnouncementFeed))
	s.mux.HandleFunc("POST /api/v1/announcements/poll", s.handle(s.handleAnnouncementPoll))
	s.mux.HandleFunc("POST /api/v1/announcements/simulate", s.handle(s.handleAnnouncementSimulate))
	s.mux.HandleFunc("POST /api/v1/announcements/parse-line", s.handle(s.handleAnnouncementParseLine))
	s.mux.HandleFunc("GET /api/v1/announcements/status", s.handle(s.handleAnnouncementStatus))
	s.mux.HandleFunc("POST /api/v1/library/{id}/purge-titles", s.handle(s.handlePurgeLibraryTitles))
	s.mux.HandleFunc("GET /api/v1/subtitles/providers", s.handle(s.handleListSubtitleProviders))
	s.mux.HandleFunc("PATCH /api/v1/subtitles/providers/{id}", s.handle(s.handlePatchSubtitleProvider))
	s.mux.HandleFunc("POST /api/v1/subtitles/providers/{id}/test", s.handle(s.handleTestSubtitleProvider))
	s.mux.HandleFunc("GET /api/v1/subtitles/profiles", s.handle(s.handleListSubtitleProfiles))
	s.mux.HandleFunc("POST /api/v1/subtitles/profiles", s.handle(s.handleCreateSubtitleProfile))
	s.mux.HandleFunc("PATCH /api/v1/subtitles/profiles/{id}", s.handle(s.handlePatchSubtitleProfile))
	s.mux.HandleFunc("DELETE /api/v1/subtitles/profiles/{id}", s.handle(s.handleDeleteSubtitleProfile))
	s.mux.HandleFunc("GET /api/v1/subtitles/wanted", s.handle(s.handleListSubtitleWanted))
	s.mux.HandleFunc("POST /api/v1/subtitles/wanted", s.handle(s.handleSubtitleWantedJob))
	s.mux.HandleFunc("POST /api/v1/subtitles/search", s.handle(s.handleSearchSubtitles))
	s.mux.HandleFunc("POST /api/v1/subtitles/download", s.handle(s.handleDownloadSubtitle))
	s.mux.HandleFunc("POST /api/v1/subtitles/auto", s.handle(s.handleAutoSubtitle))
	s.mux.HandleFunc("POST /api/v1/subtitles/inventory", s.handle(s.handleSubtitleInventoryJob))
	s.mux.HandleFunc("PUT /api/v1/subtitles/upload", s.handle(s.handleUploadSubtitle))
	s.mux.HandleFunc("POST /api/v1/subtitles/upload", s.handle(s.handleUploadSubtitle))
	s.mux.HandleFunc("GET /api/v1/subtitles/history", s.handle(s.handleListSubtitleHistory))
	s.mux.HandleFunc("PATCH /api/v1/subtitles/bulk", s.handle(s.handleBulkSubtitlePatch))
	s.mux.HandleFunc("DELETE /api/v1/subtitles/tracks/{id}", s.handle(s.handleDeleteSubtitleTrack))
	s.mux.HandleFunc("GET /api/v1/library/{id}/subtitles", s.handle(s.handleListLibrarySubtitles))
	s.mux.HandleFunc("PATCH /api/v1/library/{id}/subtitles", s.handle(s.handlePatchLibrarySubtitles))

	s.mux.HandleFunc("POST /api/v1/requests/lists", s.handle(s.handleCreateRequestList))
	s.mux.HandleFunc("PATCH /api/v1/requests/lists/{id}", s.handle(s.handlePatchRequestList))
	s.mux.HandleFunc("DELETE /api/v1/requests/lists/{id}", s.handle(s.handleDeleteRequestList))
	s.mux.HandleFunc("POST /api/v1/requests/lists/{id}/sync", s.handle(s.handleSyncRequestList))
	s.mux.HandleFunc("POST /api/v1/requests/lists/{id}/import", s.handle(s.handleImportRequestList))

	s.mux.HandleFunc("GET /api/v1/config/root-folders", s.handle(s.handleListRootFolders))
	s.mux.HandleFunc("POST /api/v1/config/root-folders", s.handle(s.handleSaveRootFolder))
	s.mux.HandleFunc("DELETE /api/v1/config/root-folders/{id}", s.handle(s.handleDeleteRootFolder))
	s.mux.HandleFunc("GET /api/v1/config/qualities", s.handle(s.handleListQualities))
	s.mux.HandleFunc("PATCH /api/v1/config/qualities/{id}", s.handle(s.handlePatchQuality))
	s.mux.HandleFunc("GET /api/v1/config/quality-profiles", s.handle(s.handleListQualityProfiles))
	s.mux.HandleFunc("POST /api/v1/config/quality-profiles", s.handle(s.handleSaveQualityProfile))
	s.mux.HandleFunc("DELETE /api/v1/config/quality-profiles/{id}", s.handle(s.handleDeleteQualityProfile))
	s.mux.HandleFunc("GET /api/v1/config/custom-formats", s.handle(s.handleListCustomFormats))
	s.mux.HandleFunc("POST /api/v1/config/custom-formats", s.handle(s.handleSaveCustomFormat))
	s.mux.HandleFunc("DELETE /api/v1/config/custom-formats/{id}", s.handle(s.handleDeleteCustomFormat))
	s.mux.HandleFunc("GET /api/v1/config/release-profiles", s.handle(s.handleListReleaseProfiles))
	s.mux.HandleFunc("POST /api/v1/config/release-profiles", s.handle(s.handleSaveReleaseProfile))
	s.mux.HandleFunc("DELETE /api/v1/config/release-profiles/{id}", s.handle(s.handleDeleteReleaseProfile))
	s.mux.HandleFunc("GET /api/v1/config/seeding-policies", s.handle(s.handleListSeedingPolicies))
	s.mux.HandleFunc("POST /api/v1/config/seeding-policies", s.handle(s.handleSaveSeedingPolicy))
	s.mux.HandleFunc("DELETE /api/v1/config/seeding-policies/{id}", s.handle(s.handleDeleteSeedingPolicy))
	s.mux.HandleFunc("GET /api/v1/config/naming", s.handle(s.handleListNamingConfigs))
	s.mux.HandleFunc("POST /api/v1/config/naming", s.handle(s.handleSaveNamingConfig))
	s.mux.HandleFunc("GET /api/v1/config/transcode-profiles", s.handle(s.handleListTranscodeProfiles))
	s.mux.HandleFunc("POST /api/v1/config/transcode-profiles", s.handle(s.handleSaveTranscodeProfile))
	s.mux.HandleFunc("DELETE /api/v1/config/transcode-profiles/{id}", s.handle(s.handleDeleteTranscodeProfile))
	s.mux.HandleFunc("GET /api/v1/config/metadata-providers", s.handle(s.handleListMetadataProviders))
	s.mux.HandleFunc("PATCH /api/v1/config/metadata-providers/{kind}", s.handle(s.handlePatchMetadataProvider))

	s.mux.HandleFunc("GET /api/v1/vpn/status", s.handle(s.handleVPNStatus))
	s.mux.HandleFunc("GET /api/v1/vpn/providers", s.handle(s.handleVPNProviders))
	s.mux.HandleFunc("GET /api/v1/vpn/servers", s.handle(s.handleVPNServers))
	s.mux.HandleFunc("POST /api/v1/vpn/connect", s.handle(s.handleVPNConnect))
	s.mux.HandleFunc("POST /api/v1/vpn/disconnect", s.handle(s.handleVPNDisconnect))
	s.mux.HandleFunc("POST /api/v1/vpn/test-leak", s.handle(s.handleVPNTestLeak))
	s.mux.HandleFunc("GET /api/v1/files/browse", s.handle(s.handleBrowseFiles))
	s.mux.HandleFunc("PUT /api/v1/files/uploads/{token}", s.handle(s.handleUploadFile))
	s.mux.HandleFunc("PUT /api/v1/files/uploads/{token}/chunk", s.handle(s.handleUploadChunk))
	s.mux.HandleFunc("DELETE /api/v1/files/uploads/{token}", s.handle(s.handleDeleteUpload))
	s.mux.HandleFunc("GET /api/v1/media-files/unmatched", s.handle(s.handleUnmatchedMediaFiles))
	s.mux.HandleFunc("POST /api/v1/media-files/match-all", s.handle(s.handleMatchAllMediaFiles))
	s.mux.HandleFunc("POST /api/v1/media-files/{id}/match", s.handle(s.handleMatchMediaFile))
	s.mux.HandleFunc("POST /api/v1/media-files/{id}/ignore", s.handle(s.handleIgnoreMediaFile))
	s.mux.HandleFunc("POST /api/v1/media-files/{id}/restore", s.handle(s.handleRestoreMediaFile))
	s.mux.HandleFunc("POST /api/v1/library-sync/{rootFolderId}", s.handle(s.handleLibrarySync))
	s.mux.HandleFunc("GET /api/v1/library-sync/status", s.handle(s.handleLibrarySyncStatus))
	s.mux.HandleFunc("GET /api/v1/library-sync/unresolved", s.handle(s.handleLibrarySyncUnresolved))
	s.mux.HandleFunc("GET /api/v1/proxy/torznab", s.handle(s.handleTorznabProxy))
	s.mux.HandleFunc("GET /api/v1/proxy/torznab/api", s.handle(s.handleTorznabProxy))
	s.mux.HandleFunc("GET /api/v1/proxy/torznab/{id}", s.handle(s.handleTorznabProxy))
	s.mux.HandleFunc("GET /api/v1/proxy/torznab/{id}/api", s.handle(s.handleTorznabProxy))

	s.mux.HandleFunc("GET /api/v1/playback", s.handle(s.handleListPlayback))
	s.mux.HandleFunc("GET /api/v1/playback/stats", s.handle(s.handlePlaybackStats))
	s.mux.HandleFunc("GET /api/v1/library/{id}/playback", s.handle(s.handleLibraryPlayback))

	s.mux.HandleFunc("GET /api/v1/automation/catalog", s.handle(s.handleAutomationCatalog))
	s.mux.HandleFunc("GET /api/v1/automation/rules", s.handle(s.handleListAutomationRules))
	s.mux.HandleFunc("POST /api/v1/automation/rules", s.handle(s.handleSaveAutomationRule))
	s.mux.HandleFunc("DELETE /api/v1/automation/rules/{id}", s.handle(s.handleDeleteAutomationRule))
	s.mux.HandleFunc("POST /api/v1/automation/rules/{id}/test", s.handle(s.handleTestAutomationRule))
	s.mux.HandleFunc("GET /api/v1/notifications", s.handle(s.handleListNotifications))
	s.mux.HandleFunc("POST /api/v1/notifications", s.handle(s.handleSaveNotification))
	s.mux.HandleFunc("DELETE /api/v1/notifications/{id}", s.handle(s.handleDeleteNotification))
	s.mux.HandleFunc("POST /api/v1/notifications/{id}/test", s.handle(s.handleTestNotification))
	s.mux.HandleFunc("GET /api/v1/notifications/rules", s.handle(s.handleListNotificationRules))
	s.mux.HandleFunc("POST /api/v1/notifications/rules", s.handle(s.handleSaveNotificationRule))
	s.mux.HandleFunc("DELETE /api/v1/notifications/rules/{id}", s.handle(s.handleDeleteNotificationRule))
	s.mux.HandleFunc("GET /api/v1/me/notifications", s.handle(s.handleListMyNotifications))
	s.mux.HandleFunc("POST /api/v1/me/notifications", s.handle(s.handleSaveMyNotification))
	s.mux.HandleFunc("DELETE /api/v1/me/notifications/{id}", s.handle(s.handleDeleteMyNotification))
	s.mux.HandleFunc("POST /api/v1/me/notifications/{id}/test", s.handle(s.handleTestMyNotification))
	s.mux.HandleFunc("GET /api/v1/storage", s.handle(s.handleStorageOverview))
	s.mux.HandleFunc("GET /api/v1/storage/permissions", s.handle(s.handleStoragePermissions))
	s.mux.HandleFunc("GET /api/v1/storage/forecast", s.handle(s.handleStorageForecast))
	s.mux.HandleFunc("GET /api/v1/storage/duplicates", s.handle(s.handleStorageDuplicates))
	s.mux.HandleFunc("GET /api/v1/storage/cleanup-preview", s.handle(s.handleStorageCleanupPreview))

	s.mux.HandleFunc("GET /api/v1/indexers", s.handle(s.handleListIndexers))
	s.mux.HandleFunc("POST /api/v1/indexers", s.handle(s.handleSaveIndexer))
	s.mux.HandleFunc("DELETE /api/v1/indexers/{id}", s.handle(s.handleDeleteIndexer))
	s.mux.HandleFunc("POST /api/v1/indexers/{id}/test", s.handle(s.handleTestIndexer))
	s.mux.HandleFunc("GET /api/v1/indexers/{id}/search", s.handle(s.handleSearchIndexer))
	s.mux.HandleFunc("GET /api/v1/trackers", s.handle(s.handleListTrackers))
	s.mux.HandleFunc("GET /api/v1/trackers/{slug}", s.handle(s.handleGetTracker))
	s.mux.HandleFunc("POST /api/v1/trackers/{slug}/add", s.handle(s.handleAddTracker))

	s.mux.HandleFunc("GET /api/v1/config/media-servers", s.handle(s.handleListMediaServers))
	s.mux.HandleFunc("POST /api/v1/config/media-servers", s.handle(s.handleSaveMediaServer))
	s.mux.HandleFunc("POST /api/v1/config/media-servers/watched-sync", s.handle(s.handleMediaServersWatchedSync))
	s.mux.HandleFunc("PATCH /api/v1/config/media-servers/{id}", s.handle(s.handlePatchMediaServer))
	s.mux.HandleFunc("DELETE /api/v1/config/media-servers/{id}", s.handle(s.handleDeleteMediaServer))
	s.mux.HandleFunc("POST /api/v1/config/media-servers/{id}/sync", s.handle(s.handleMediaServerSync))
	s.mux.HandleFunc("GET /api/v1/config/media-servers/{id}/users", s.handle(s.handleMediaServerUsers))
	s.mux.HandleFunc("GET /api/v1/config/media-servers/{id}/accounts", s.handle(s.handleMediaServerAccounts))
	s.mux.HandleFunc("POST /api/v1/config/media-servers/{id}/import-users", s.handle(s.handleImportMediaServerUsers))
	s.mux.HandleFunc("PATCH /api/v1/config/media-servers/{id}/user-map", s.handle(s.handlePatchMediaServerUserMap))
	s.mux.HandleFunc("GET /api/v1/config/media-identities", s.handle(s.handleListMediaIdentities))
	s.mux.HandleFunc("POST /api/v1/users/{id}/media-identities", s.handle(s.handleLinkMediaIdentity))
	s.mux.HandleFunc("DELETE /api/v1/users/{id}/media-identities/{identityId}", s.handle(s.handleUnlinkMediaIdentity))
	s.mux.HandleFunc("GET /api/v1/config/import-lists", s.handle(s.handleListImportLists))
	s.mux.HandleFunc("POST /api/v1/config/import-lists", s.handle(s.handleSaveImportList))
	s.mux.HandleFunc("DELETE /api/v1/config/import-lists/{id}", s.handle(s.handleDeleteImportList))
	s.mux.HandleFunc("POST /api/v1/config/import-lists/{id}/sync", s.handle(s.handleSyncImportList))
	s.mux.HandleFunc("GET /api/v1/activity", s.handle(s.handleActivityList))
	s.mux.HandleFunc("GET /api/v1/activity/trace/{grabId}", s.handle(s.handleActivityTrace))
	s.mux.HandleFunc("GET /api/v1/decisions", s.handle(s.handleDecisions))
	s.mux.HandleFunc("GET /api/v1/system/storage", s.handle(s.handleSystemStorage))
	s.mux.HandleFunc("GET /api/v1/system/scan", s.handle(s.handleSystemScanList))
	s.mux.HandleFunc("POST /api/v1/system/scan", s.handle(s.handleSystemScanStart))
	s.mux.HandleFunc("POST /api/v1/system/analyze/{mediaFileId}", s.handle(s.handleSystemAnalyze))
	s.mux.HandleFunc("POST /api/v1/system/purge-titles/{mediaFileId}", s.handle(s.handleSystemPurgeTitles))
	s.mux.HandleFunc("GET /api/v1/media-files/{id}/analysis", s.handle(s.handleMediaFileAnalysis))
	s.mux.HandleFunc("GET /api/v1/system/backups", s.handle(s.handleSystemBackups))
	s.mux.HandleFunc("POST /api/v1/system/backup", s.handle(s.handleSystemBackupStart))
	s.mux.HandleFunc("GET /api/v1/system/logs", s.handle(s.handleSystemLogs))

	s.mux.HandleFunc("GET /api/v1/config/download-clients", s.handle(s.handleListDownloadClients))
	s.mux.HandleFunc("POST /api/v1/config/download-clients", s.handle(s.handleSaveDownloadClient))
	s.mux.HandleFunc("POST /api/v1/config/download-clients/detect", s.handle(s.handleDetectDownloadClient))
	s.mux.HandleFunc("DELETE /api/v1/config/download-clients/{id}", s.handle(s.handleDeleteDownloadClient))
	s.mux.HandleFunc("POST /api/v1/config/download-clients/{id}/test", s.handle(s.handleTestDownloadClient))

	s.mux.HandleFunc("GET /api/v1/downloads", s.handle(s.handleListDownloads))
	s.mux.HandleFunc("POST /api/v1/downloads", s.handle(s.handleAddDownload))
	s.mux.HandleFunc("POST /api/v1/downloads/refresh", s.handle(s.handleDownloadRefresh))
	s.mux.HandleFunc("GET /api/v1/downloads/stats/{clientId}", s.handle(s.handleDownloadStats))
	s.mux.HandleFunc("PATCH /api/v1/downloads/limits/{clientId}", s.handle(s.handleDownloadLimits))
	s.mux.HandleFunc("POST /api/v1/downloads/pause-all/{clientId}", s.handle(s.handleDownloadPauseAll))
	s.mux.HandleFunc("POST /api/v1/downloads/resume-all/{clientId}", s.handle(s.handleDownloadResumeAll))
	s.mux.HandleFunc("GET /api/v1/downloads/servers/{clientId}", s.handle(s.handleDownloadServersList))
	s.mux.HandleFunc("PUT /api/v1/downloads/servers/{clientId}", s.handle(s.handleDownloadServersSave))
	s.mux.HandleFunc("POST /api/v1/downloads/bulk/{clientId}/{action}", s.handle(s.handleBulkDownloadAction))
	s.mux.HandleFunc("POST /api/v1/downloads/{clientId}/{id}/{action}", s.handle(s.handleDownloadAction))
	s.mux.HandleFunc("GET /api/v1/downloads/{clientId}/{id}", s.handle(s.handleGetDownload))
	s.mux.HandleFunc("GET /api/v1/seeding/policies", s.handle(s.handleSeedingPoliciesPublic))

	s.mux.HandleFunc("GET /api/v1/config/vpn", s.handle(s.handleListVPNConfigs))
	s.mux.HandleFunc("POST /api/v1/config/vpn", s.handle(s.handleSaveVPNConfig))
	s.mux.HandleFunc("GET /api/v1/config/vpn/port-forwarding", s.handle(s.handleVPNPortForwardStatus))
	s.mux.HandleFunc("POST /api/v1/config/vpn/port-forwarding", s.handle(s.handleVPNPortForwardRequest))
	s.mux.HandleFunc("DELETE /api/v1/config/vpn/port-forwarding", s.handle(s.handleVPNPortForwardClear))
	s.mux.HandleFunc("DELETE /api/v1/config/vpn/{id}", s.handle(s.handleDeleteVPNConfig))

	s.mux.HandleFunc("GET /api/v1/library/{id}/credits", s.handle(s.handleLibraryCredits))
	s.mux.HandleFunc("GET /api/v1/library/{id}/recommendations", s.handle(s.handleLibraryRecommendations))
	s.mux.HandleFunc("GET /api/v1/library/{id}/franchise", s.handle(s.handleLibraryFranchise))
	s.mux.HandleFunc("GET /api/v1/images", s.handle(s.handleCachedImage))
	s.mux.HandleFunc("GET /api/v1/library/{id}/artwork", s.handle(s.handleArtworkList))
	s.mux.HandleFunc("GET /api/v1/library/{id}/artwork/{kind}", s.handle(s.handleArtworkFile))
	s.mux.HandleFunc("POST /api/v1/library/{id}/artwork", s.handle(s.handleArtworkSaveURL))
	s.mux.HandleFunc("POST /api/v1/library/{id}/artwork/overlay", s.handle(s.handleArtworkOverlay))
	s.mux.HandleFunc("POST /api/v1/library/overlays", s.handle(s.handleArtworkOverlays))
	s.mux.HandleFunc("PUT /api/v1/library/{id}/artwork/{kind}", s.handle(s.handleArtworkUpload))
	s.mux.HandleFunc("DELETE /api/v1/library/{id}/artwork/{kind}", s.handle(s.handleArtworkDelete))

	s.registerMusicRoutes()

	s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			s.writeAPIError(w, apierr.New("not_found", "No route for "+r.URL.RequestURI(), http.StatusNotFound, nil))
			return
		}
		if s.serveStatic(w, r) {
			return
		}
		http.NotFound(w, r)
	})
}

func (s *Server) requestMeta(r *http.Request) auth.Meta {
	return auth.Meta{IP: s.clientIP(r), UserAgent: r.Header.Get("User-Agent")}
}

func (s *Server) sessionIdleSeconds(ctx context.Context) (int, error) {
	current, err := s.settings.Load(ctx, false)
	if err != nil {
		return 0, err
	}
	return current.Auth.SessionIdleMinutes * 60, nil
}

func (s *Server) setSessionCookie(w http.ResponseWriter, token string, maxAgeSeconds int) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookie,
		Value:    token,
		Path:     "/",
		Domain:   s.cfg.CookieDomain,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   s.cfg.SecureCookies,
		MaxAge:   maxAgeSeconds,
	})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookie,
		Value:    "",
		Path:     "/",
		Domain:   s.cfg.CookieDomain,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   s.cfg.SecureCookies,
		MaxAge:   -1,
		Expires:  time.Unix(0, 0),
	})
}

type statusUser struct {
	ID          string           `json:"id"`
	Username    string           `json:"username"`
	Role        auth.Role        `json:"role"`
	AccessScope auth.AccessScope `json:"accessScope"`
}

type statusResponse struct {
	FirstRun      bool        `json:"firstRun"`
	Authenticated bool        `json:"authenticated"`
	CSRFToken     *string     `json:"csrfToken,omitempty"`
	OIDCEnabled   bool        `json:"oidcEnabled"`
	OIDCLabel     *string     `json:"oidcLabel,omitempty"`
	User          *statusUser `json:"user"`
}

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	hasUsers, err := s.auth.HasUsers(ctx)
	if err != nil {
		return err
	}
	current, err := s.settings.Load(ctx, false)
	if err != nil {
		return err
	}
	sessionToken := sessionTokenFrom(r)
	ctxAuth := authFrom(r)
	var csrfToken *string
	if ctxAuth != nil && sessionToken != "" {
		token, err := s.auth.SessionCSRF(ctx, sessionToken)
		if err != nil {
			return err
		}
		if token != "" {
			csrfToken = &token
		}
	}
	oidc := oidcConfigFromEnv()
	resp := statusResponse{
		FirstRun:      !hasUsers || !current.FirstRunComplete,
		Authenticated: ctxAuth != nil,
		CSRFToken:     csrfToken,
		OIDCEnabled:   oidc.Enabled,
		OIDCLabel:     oidc.Label,
	}
	if ctxAuth != nil {
		resp.User = &statusUser{ID: ctxAuth.UserID, Username: ctxAuth.Username, Role: ctxAuth.Role, AccessScope: ctxAuth.AccessScope}
	}
	writeJSON(w, http.StatusOK, resp)
	return nil
}

type setupModule struct {
	ID          modules.ID   `json:"id"`
	Name        string       `json:"name"`
	Description string       `json:"description"`
	Kind        modules.Kind `json:"kind"`
	DependsOn   []modules.ID `json:"dependsOn"`
	Available   bool         `json:"available"`
	Enabled     bool         `json:"enabled"`
	Selectable  bool         `json:"selectable"`
	LockReason  *string      `json:"lockReason"`
}

func (s *Server) handleSetupModules(w http.ResponseWriter, r *http.Request) error {
	hasUsers, err := s.auth.HasUsers(r.Context())
	if err != nil {
		return err
	}
	if hasUsers {
		return apierr.Forbidden("Setup has already been completed")
	}
	states := s.modules.All()
	out := make([]setupModule, 0, len(states))
	for _, state := range states {
		selectable := state.Kind == modules.KindFeature && state.Available && s.modules.IsRequested(string(state.ID))
		var lockReason *string
		reason := func(value string) { lockReason = &value }
		switch {
		case state.Kind == modules.KindCore:
			reason("Always on")
		case !state.Available:
			reason("Not included in this deployment")
		case state.Kind == modules.KindDeployment:
			reason("Provisioned by this image")
		case !s.modules.IsRequested(string(state.ID)):
			reason("Excluded by WHYDAH_MODULES")
		}
		out = append(out, setupModule{
			ID: state.ID, Name: state.Name, Description: state.Description, Kind: state.Kind,
			DependsOn: state.DependsOn, Available: state.Available, Enabled: state.Enabled,
			Selectable: selectable, LockReason: lockReason,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"modules": out})
	return nil
}

type setupUserResponse struct {
	ID       string    `json:"id"`
	Username string    `json:"username"`
	Role     auth.Role `json:"role"`
}

type setupResponse struct {
	User         setupUserResponse `json:"user"`
	CSRFToken    string            `json:"csrfToken"`
	SessionToken string            `json:"sessionToken"`
}

func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	hasUsers, err := s.auth.HasUsers(ctx)
	if err != nil {
		return err
	}
	if hasUsers {
		return apierr.Forbidden("Setup has already been completed")
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	username, err := requireString(body, "username", 3, 0)
	if err != nil {
		return err
	}
	pass, err := requireString(body, "password", 8, 0)
	if err != nil {
		return err
	}
	var overrides map[string]bool
	modulesProvided := false
	if rawModules, ok := body["modules"]; ok {
		modulesProvided = true
		moduleMap, ok := rawModules.(map[string]any)
		if !ok {
			return validationError("modules", "Invalid input: expected record, received "+jsonTypeName(rawModules))
		}
		keys := make([]string, 0, len(moduleMap))
		for key := range moduleMap {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, id := range keys {
			if _, ok := moduleMap[id].(bool); !ok {
				return validationError("modules."+id, "Invalid input: expected boolean, received "+jsonTypeName(moduleMap[id]))
			}
		}
		overrides = map[string]bool{}
		for _, id := range keys {
			enabled := moduleMap[id].(bool)
			state, exists := s.modules.State(id)
			if !exists || state.Kind == modules.KindCore {
				return apierr.BadRequest("Unknown module: "+id, nil)
			}
			if !enabled {
				if state.Available && s.modules.IsRequested(id) {
					overrides[id] = false
				}
				continue
			}
			if !state.Available {
				return apierr.BadRequest(state.Name+" is not included in this deployment", nil)
			}
			if state.Kind == modules.KindDeployment {
				return apierr.BadRequest(state.Name+" is provisioned by the deployment, not selected during setup", nil)
			}
			if !s.modules.IsRequested(id) {
				return apierr.BadRequest(state.Name+" is excluded by WHYDAH_MODULES", nil)
			}
			overrides[id] = true
		}
		effective := func(id string) bool {
			if value, ok := overrides[id]; ok {
				return value
			}
			state, ok := s.modules.State(id)
			return ok && state.Enabled
		}
		for _, state := range s.modules.All() {
			if !effective(string(state.ID)) {
				continue
			}
			for _, dependency := range state.DependsOn {
				if dependency == modules.Core {
					continue
				}
				if effective(string(dependency)) {
					continue
				}
				dependencyName := string(dependency)
				if depState, ok := s.modules.State(string(dependency)); ok {
					dependencyName = depState.Name
				}
				return apierr.BadRequest(state.Name+" requires "+dependencyName, nil)
			}
		}
	}
	user, err := s.auth.CreateUser(ctx, auth.CreateUserInput{Username: username, Password: pass, Role: auth.RoleAdmin})
	if err != nil {
		return err
	}
	session, err := s.auth.Login(ctx, username, pass, s.requestMeta(r))
	if err != nil {
		return err
	}
	patch := map[string]any{"firstRunComplete": true}
	if modulesProvided {
		patch["modules"] = overrides
	}
	updated, err := s.settings.Update(ctx, patch)
	if err != nil {
		return err
	}
	s.setSessionCookie(w, session.Token, updated.Auth.SessionIdleMinutes*60)
	writeJSON(w, http.StatusOK, setupResponse{
		User:         setupUserResponse{ID: user.ID, Username: user.Username, Role: user.Role},
		CSRFToken:    session.CSRFToken,
		SessionToken: session.Token,
	})
	return nil
}

type sessionResponse struct {
	User         auth.User `json:"user"`
	CSRFToken    string    `json:"csrfToken"`
	SessionToken string    `json:"sessionToken"`
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	username, err := requireString(body, "username", 1, 0)
	if err != nil {
		return err
	}
	pass, err := requireString(body, "password", 1, 0)
	if err != nil {
		return err
	}
	session, err := s.auth.Login(r.Context(), username, pass, s.requestMeta(r))
	if err != nil {
		return err
	}
	maxAge, err := s.sessionIdleSeconds(r.Context())
	if err != nil {
		return err
	}
	s.setSessionCookie(w, session.Token, maxAge)
	writeJSON(w, http.StatusOK, sessionResponse{User: session.User, CSRFToken: session.CSRFToken, SessionToken: session.Token})
	return nil
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) error {
	token := sessionTokenFrom(r)
	if token != "" {
		if err := s.auth.Logout(r.Context(), token); err != nil {
			return err
		}
	}
	s.clearSessionCookie(w)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

type meResponse struct {
	ID          string           `json:"id"`
	Username    string           `json:"username"`
	Role        auth.Role        `json:"role"`
	AccessScope auth.AccessScope `json:"accessScope"`
	Via         string           `json:"via"`
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) error {
	ctxAuth := authFrom(r)
	if ctxAuth == nil {
		return apierr.Unauthorized("")
	}
	writeJSON(w, http.StatusOK, meResponse{ID: ctxAuth.UserID, Username: ctxAuth.Username, Role: ctxAuth.Role, AccessScope: ctxAuth.AccessScope, Via: ctxAuth.Via})
	return nil
}

func (s *Server) handlePassword(w http.ResponseWriter, r *http.Request) error {
	ctxAuth, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly)
	if err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	current, err := requireString(body, "current", 0, 0)
	if err != nil {
		return err
	}
	next, err := requireString(body, "next", 8, 0)
	if err != nil {
		return err
	}
	if err := s.auth.ChangePassword(r.Context(), ctxAuth.UserID, current, next); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleCreateAPIKey(w http.ResponseWriter, r *http.Request) error {
	ctxAuth, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin)
	if err != nil {
		return err
	}
	key, err := s.auth.CreateAPIKey(r.Context(), ctxAuth.UserID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"key": key})
	return nil
}

func (s *Server) handleRevokeAPIKey(w http.ResponseWriter, r *http.Request) error {
	ctxAuth, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin)
	if err != nil {
		return err
	}
	if err := s.auth.RevokeAPIKey(r.Context(), ctxAuth.UserID); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleInviteInfo(w http.ResponseWriter, r *http.Request) error {
	info, err := s.auth.InviteInfo(r.Context(), r.PathValue("token"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, info)
	return nil
}

func (s *Server) handleAcceptInvite(w http.ResponseWriter, r *http.Request) error {
	token := r.PathValue("token")
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	username, err := requireString(body, "username", 3, 64)
	if err != nil {
		return err
	}
	pass, err := requireString(body, "password", 8, 0)
	if err != nil {
		return err
	}
	session, err := s.auth.AcceptInvite(r.Context(), token, username, pass, s.requestMeta(r))
	if err != nil {
		return err
	}
	maxAge, err := s.sessionIdleSeconds(r.Context())
	if err != nil {
		return err
	}
	s.setSessionCookie(w, session.Token, maxAge)
	writeJSON(w, http.StatusOK, sessionResponse{User: session.User, CSRFToken: session.CSRFToken, SessionToken: session.Token})
	return nil
}

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	users, err := s.auth.ListUsers(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, users)
	return nil
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	username, err := requireString(body, "username", 0, 0)
	if err != nil {
		return err
	}
	pass, err := requireString(body, "password", 8, 0)
	if err != nil {
		return err
	}
	roleValue, err := optionalEnum(body, "role", []string{"admin", "user", "readonly"})
	if err != nil {
		return err
	}
	role := auth.RoleUser
	if roleValue != nil {
		role = auth.Role(*roleValue)
	}
	scopeValue, err := optionalEnum(body, "accessScope", []string{"full", "limited", "requests"})
	if err != nil {
		return err
	}
	var scope auth.AccessScope
	if scopeValue != nil {
		scope = auth.AccessScope(*scopeValue)
	}
	user, err := s.auth.CreateUser(r.Context(), auth.CreateUserInput{Username: username, Password: pass, Role: role, AccessScope: scope})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, user)
	return nil
}

type inviteResponse struct {
	Token     string `json:"token"`
	ExpiresAt int64  `json:"expiresAt"`
	Path      string `json:"path"`
}

func (s *Server) handleCreateInvite(w http.ResponseWriter, r *http.Request) error {
	ctxAuth, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin)
	if err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	ttlDays, err := optionalInt(body, "ttlDays", 1, 30)
	if err != nil {
		return err
	}
	ttl := 0
	if ttlDays != nil {
		ttl = *ttlDays
	}
	invite, err := s.auth.CreateInvite(r.Context(), r.PathValue("id"), ctxAuth.UserID, ttl)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, inviteResponse{Token: invite.Token, ExpiresAt: invite.ExpiresAt, Path: "/invite/" + invite.Token})
	return nil
}

func (s *Server) handlePatchUser(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	var patch auth.UpdateUserInput
	if roleValue, err := optionalEnum(body, "role", []string{"admin", "user", "readonly"}); err != nil {
		return err
	} else if roleValue != nil {
		value := auth.Role(*roleValue)
		patch.Role = &value
	}
	if scopeValue, err := optionalEnum(body, "accessScope", []string{"full", "limited", "requests"}); err != nil {
		return err
	} else if scopeValue != nil {
		value := auth.AccessScope(*scopeValue)
		patch.AccessScope = &value
	}
	if patch.Disabled, err = optionalBool(body, "disabled"); err != nil {
		return err
	}
	if patch.RequestAutoApprove, err = optionalBool(body, "requestAutoApprove"); err != nil {
		return err
	}
	if patch.RequestAutoMonitor, err = optionalBool(body, "requestAutoMonitor"); err != nil {
		return err
	}
	if patch.RequestAutoSearch, err = optionalBool(body, "requestAutoSearch"); err != nil {
		return err
	}
	user, err := s.auth.UpdateUser(r.Context(), r.PathValue("id"), patch)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, user)
	return nil
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request) error {
	ctxAuth, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin)
	if err != nil {
		return err
	}
	if err := s.auth.DeleteUser(r.Context(), ctxAuth.UserID, r.PathValue("id")); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

type auditRow struct {
	ID     string  `json:"id"`
	At     int64   `json:"at"`
	UserID *string `json:"user_id"`
	Action string  `json:"action"`
	Target *string `json:"target"`
	Detail *string `json:"detail"`
	IP     *string `json:"ip"`
}

func (s *Server) handleAudit(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	limit := 100
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if parsed, ok := parseIntParam(raw); ok {
			limit = parsed
		}
	}
	rows, err := s.db.Query(r.Context(), `SELECT id, at, user_id, action, target, detail, ip FROM audit_log ORDER BY at DESC LIMIT ?`, limit)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []auditRow{}
	for rows.Next() {
		var row auditRow
		var userID, target, detail, ip sql.NullString
		if err := rows.Scan(&row.ID, &row.At, &userID, &row.Action, &target, &detail, &ip); err != nil {
			return err
		}
		if userID.Valid {
			value := userID.String
			row.UserID = &value
		}
		if target.Valid {
			value := target.String
			row.Target = &value
		}
		if detail.Valid {
			value := detail.String
			row.Detail = &value
		}
		if ip.Valid {
			value := ip.String
			row.IP = &value
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}
