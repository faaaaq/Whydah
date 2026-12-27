export * from "./types.js"; export * from "./candidates.js";
export { PriorityAudioSource } from "./chain.js";
export { YouTubeAudioSource, buildYtDlpSearchArgs, buildYtDlpDownloadArgs } from "./youtube.js";
export { TidalClient, TidalAudioSource, TidalError, DEFAULT_TIDAL_QUALITY, tidalTrackId, tidalAlbumId } from "./tidal.js";
export type { TidalStatus, TidalToken, TidalLoginState, TidalIntegrationData, TidalStore, TidalArtistSummary, TidalAlbumSummary, TidalTrackSummary, TidalAlbumDetail, TidalTrackSearchItem } from "./tidal.js";
export { ExternalTidalProvider } from "./tidal-provider.js";
export { previewLink, detectLink, fetchDeezerChart, inspectWithSource } from "./links.js";
export type { LinkPreview, PreviewTrack, ChartTrack, LinkDeps } from "./links.js";
export { MusicAcquisitionService } from "./service.js"; export type { AcquisitionDeps, AcquisitionJobView } from "./service.js";
