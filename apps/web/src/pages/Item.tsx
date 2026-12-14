import { Fragment, useEffect, useMemo, useRef, useState } from "react";
import { api, apiUpload, formatBytes, formatDate, useApi, useMutate, type LibraryItem, type SearchHit } from "../api.js";
import { navigate } from "../App.js";
import { IconCheck, IconDownload, IconEraser, IconFolder, IconImage, IconPlus, IconRefresh, IconSearch, IconTrash, IconX, IconZap } from "../components/icons.js";
import { Badge, ConfirmDialog, Empty, Loading, Modal, Panel, Progress, Reasons, Tabs, TimeAgo, useToast } from "../components/ui.js";
import { PathInput } from "../components/FileBrowser.js";
import { CastSection, RecommendationsSection, TitleDetailsModal } from "../components/People.js";
import { useModuleEnabled } from "../modules.js";
import { ArtworkModal } from "../components/Artwork.js";
import { AddToCollectionModal } from "./Collections.js";
import { ItemSubtitlesPanel } from "../components/SubtitleManager.js";

interface MediaSummary {
  resolution: number | null;
  width: number | null;
  height: number | null;
  dynamicRange: string[];
  videoCodec: string | null;
  audio: { codec: string; channels: number; language: string | null }[];
  audioLanguages: string[];
  subtitles: { codec: string; language: string | null; forced: boolean }[];
  subtitleLanguages: string[];
  container: string | null;
  durationMs: number | null;
  bitrate: number | null;
  sizeBytes: number | null;
}

interface FranchisePart {
  tmdbId: number;
  title: string;
  year?: number;
  poster?: string;
  overview?: string;
  rating?: number;
  votes?: number;
  inLibrary: boolean;
  libraryItemId: string | null;
  isCurrent: boolean;
}

interface FranchiseResponse {
  collection: { id: number; name: string; overview?: string; poster?: string; backdrop?: string } | null;
  parts: FranchisePart[];
}

interface ItemDetail {
  item: LibraryItem;
  versions: { id: string; name: string; hasFile: boolean; filePath: string | null; size: number | null; quality: string | null; isPreferred: boolean; monitored: boolean }[];
  seasons: { seasonNumber: number; monitored: boolean; episodeCount: number; fileCount: number }[];
  files: { id: string; path: string | null; size: number; status: string; parsed_season: number | null; parsed_episode: number | null; parsed_absolute: number | null }[];
  mediaInfo: MediaSummary | null;
  analysisPending: boolean;
}

interface Episode {
  id: string;
  seasonNumber: number;
  episodeNumber: number;
  absoluteNumber: number | null;
  title: string | null;
  monitored: boolean;
  hasFile: boolean;
  airDate: number | null;
  mappingSource: string;
  mediaInfo: MediaSummary | null;
  fileSizeBytes: number | null;
  mediaPending?: boolean;
}

type ManualScope = "series" | "season" | "episode";
interface ManualSearchRequest {
  scope: ManualScope;
  season?: number;
  episode?: number;
}

export function ItemPage({ kind, id, canManage = true, canRequest = false }: { kind: "movie" | "series" | "anime"; id: string; canManage?: boolean; canRequest?: boolean }) {
  const [tab, setTab] = useState<"overview" | "files" | "subtitles" | "search" | "history">("overview");
  const [searchOpen, setSearchOpen] = useState<ManualSearchRequest | null>(null);
  const [manualTorrentOpen, setManualTorrentOpen] = useState(false);
  const [manualImportOpen, setManualImportOpen] = useState(false);
  const [artworkOpen, setArtworkOpen] = useState(false);
  const [collectionOpen, setCollectionOpen] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [confirmTranscode, setConfirmTranscode] = useState(false);
  const [analysisPending, setAnalysisPending] = useState(false);
  const detail = useApi<ItemDetail>(["item", id], `/library/${id}`, { refetchInterval: analysisPending ? 4000 : undefined });
  useEffect(() => {
    if (detail.data) setAnalysisPending(detail.data.analysisPending);
  }, [detail.data]);
  const profiles = useApi<{ id: string; name: string }[]>(["quality-profiles"], canManage ? "/config/quality-profiles" : null);
  const releaseProfiles = useApi<{ id: string; name: string }[]>(["release-profiles"], canManage ? "/config/release-profiles" : null);
  const transcodeProfiles = useApi<{ id: string; name: string }[]>(["transcode-profiles"], canManage ? "/config/transcode-profiles" : null);
  const folder = useApi<{ path: string; relativePath: string; exists: boolean }>(["item-folder", id], canManage ? `/library/${id}/folder` : null);
  const franchise = useApi<FranchiseResponse>(["franchise", id], kind === "movie" ? `/library/${id}/franchise` : null);
  const playbackEnabled = useModuleEnabled("playback");
  const subtitlesEnabled = useModuleEnabled("subtitles");
  const watchedBy = useApi<{ watchers: { user: string; plays: number; lastAt: number; episodes: number }[] }>(
    ["item-playback", id],
    canManage && playbackEnabled ? `/library/${id}/playback` : null,
  );
  const toast = useToast();

  const update = useMutate(
    async (patch: Record<string, unknown>) => api(`/library/${id}`, { method: "PATCH", body: patch }),
    { invalidate: [["item", id], ["library"]], onSuccess: () => toast("ok", "Saved"), onError: (e) => toast("error", e.message) },
  );
  const createFolder = useMutate(
    async () => api<{ path: string; created: boolean }>(`/library/${id}/folder`, { method: "POST", body: {} }),
    {
      invalidate: [["item-folder", id]],
      onSuccess: (result) => toast("ok", result.created ? `Destination folder created: ${result.path}` : `Destination folder already exists: ${result.path}`),
      onError: (e) => toast("error", e.message),
    },
  );
  const searchNow = useMutate(async () => api<{ jobId: string | null }>(`/library/${id}/search`, { method: "POST", body: {} }), {
    onSuccess: () => toast("ok", "Search queued — see Activity for the result"),
    onError: (e) => toast("error", e.message),
  });
  const transcodeExisting = useMutate(
    async () =>
      api<{ jobId: string | null; queued: boolean; files: number; profile: string; scope: string }>(`/library/${id}/transcode`, {
        method: "POST",
        body: { scope: "item" },
      }),
    {
      invalidate: [["item", id], ["activity"]],
      onSuccess: (result) => {
        if (result.files === 0) toast("info", "No video files to transcode");
        else if (!result.queued) toast("info", "A transcode for this item is already queued");
        else toast("ok", `Transcode queued for ${result.files} file${result.files === 1 ? "" : "s"} with ${result.profile} — see Activity`);
      },
      onError: (e) => toast("error", e.message),
    },
  );
  const purgeTitles = useMutate(
    async () => api<{ jobId: string | null; queued: boolean; files: number }>(`/library/${id}/purge-titles`, { method: "POST", body: {} }),
    {
      onSuccess: (result) => {
        if (result.files === 0) toast("info", "No MKV files to clean");
        else if (!result.queued) toast("ok", "Title cleanup is already queued");
        else toast("ok", `Title cleanup queued for ${result.files} file${result.files === 1 ? "" : "s"} — see Activity`);
      },
      onError: (e) => toast("error", e.message),
    },
  );
  const remove = useMutate(
    async (deleteFiles: boolean) =>
      api<{ deletedFiles: string[]; deletedFolders: string[] }>(`/library/${id}?deleteFiles=${deleteFiles}`, { method: "DELETE" }),
    {
      onSuccess: (result) => {
        if (result.deletedFolders.length > 0) {
          toast(
            "ok",
            `Removed — deleted ${result.deletedFiles.length} tracked file${result.deletedFiles.length === 1 ? "" : "s"} from ${result.deletedFolders.length} folder${result.deletedFolders.length === 1 ? "" : "s"}`,
          );
        } else {
          toast("ok", "Removed from library");
        }
        navigate(`/${kind === "movie" ? "movies" : kind}`);
      },
      onError: (e) => toast("error", e.message),
    },
  );

  if (detail.isLoading) return <Loading rows={5} />;
  if (detail.isError || !detail.data) return <Empty title="Item not found">{(detail.error as Error)?.message}</Empty>;
  const { item, versions, seasons, files } = detail.data;
  const poster = item.images.find((i) => i.type === "poster")?.url;
  const fanart = item.images.find((i) => i.type === "fanart")?.url;
  const transcodeProfileName = transcodeProfiles.data?.find((profile) => profile.id === item.transcodeProfileId)?.name;
  const transcodeFileCount = files.length;
  const activeFiles = files.filter((file) => file.status !== "missing");
  const totalSizeBytes = activeFiles.reduce((sum, file) => sum + (file.size ?? 0), 0);

  return (
    <>
      <div className="panel" style={{ overflow: "hidden", marginBottom: 16 }}>
        {fanart && (
          <div style={{ height: 140, backgroundImage: `url(${fanart})`, backgroundSize: "cover", backgroundPosition: "center 25%", opacity: 0.55, maskImage: "linear-gradient(#000, transparent)" }} />
        )}
        <div className="row" style={{ padding: 20, gap: 20, alignItems: "flex-start", marginTop: fanart ? -60 : 0, position: "relative" }}>
          {poster && <img src={poster} alt="" style={{ width: 120, borderRadius: 8, boxShadow: "var(--shadow-2)", border: "1px solid var(--border)" }} />}
          <div className="col" style={{ flex: 1, minWidth: 0, gap: 6 }}>
            <h1 style={{ fontSize: 22 }}>{item.title} {item.year ? <span className="dim" style={{ fontWeight: 400 }}>({item.year})</span> : null}</h1>
            <div className="row" style={{ gap: 6, flexWrap: "wrap" }}>
              {canManage && <Badge tone={item.monitored ? "accent" : undefined}>{item.monitored ? "Monitored" : "Unmonitored"}</Badge>}
              <Badge>{item.status}</Badge>
              {item.tags.map((t) => <Badge key={t}>{t}</Badge>)}
              {kind === "anime" && <Badge tone="info">Anime</Badge>}
            </div>
            <p className="small muted" style={{ maxWidth: 720, marginTop: 6 }}>{item.overview}</p>
            {canManage && (
              <>
                <div className="row" style={{ marginTop: 10, gap: 8, flexWrap: "wrap" }}>
                  <button className="btn primary" onClick={() => searchNow.mutate(undefined)} disabled={searchNow.isPending}><IconRefresh size={14} /> Search</button>
                  <button className="btn" onClick={() => setSearchOpen({ scope: "series" })}><IconSearch size={14} /> Manual search</button>
                  {kind === "movie" && (
                    <button
                      className="btn"
                      onClick={() => purgeTitles.mutate(undefined)}
                      disabled={purgeTitles.isPending}
                      title="Remove embedded MKV title metadata from every file of this movie"
                    >
                      <IconEraser size={14} /> Purge titles
                    </button>
                  )}
                  <button className="btn" onClick={() => setArtworkOpen(true)}><IconImage size={14} /> Artwork</button>
                  <button className="btn" onClick={() => setCollectionOpen(true)}><IconPlus size={14} /> Collection</button>
                  <button className="btn" onClick={() => setManualTorrentOpen(true)}><IconDownload size={14} /> Add torrent</button>
                  <button className="btn" onClick={() => setManualImportOpen(true)}><IconFolder size={14} /> Import files</button>
                  <button className="btn" onClick={() => update.mutate({ monitored: !item.monitored })}>{item.monitored ? "Unmonitor" : "Monitor"}</button>
                  <button className="btn danger" onClick={() => setConfirmDelete(true)}><IconTrash size={14} /> Remove</button>
                </div>
                <div className="form-row" style={{ marginTop: 10, alignItems: "flex-start" }}>
                  <div className="field">
                    <label>Quality profile</label>
                    <select
                      className="select"
                      value={item.qualityProfileId ?? ""}
                      disabled={profiles.isLoading || update.isPending}
                      onChange={(e) => update.mutate({ qualityProfileId: e.target.value })}
                    >
                      {(profiles.data ?? []).map((profile) => (
                        <option key={profile.id} value={profile.id}>{profile.name}</option>
                      ))}
                    </select>
                    <span className="hint">Applies to future searches and upgrades; existing files are untouched.</span>
                  </div>
                  <div className="field">
                    <label>Release preferences</label>
                    <select
                      className="select"
                      value={item.releaseProfileId ?? ""}
                      disabled={releaseProfiles.isLoading || update.isPending}
                      onChange={(e) => update.mutate({ releaseProfileId: e.target.value || null })}
                    >
                      <option value="">None (quality profile only)</option>
                      {(releaseProfiles.data ?? []).map((profile) => (
                        <option key={profile.id} value={profile.id}>{profile.name}</option>
                      ))}
                    </select>
                    <span className="hint">Preferred groups, codecs and sources add score; blocked/required terms still apply.</span>
                  </div>
                </div>
                <div className="form-row" style={{ marginTop: 10, alignItems: "flex-start" }}>
                  <div className="field">
                    <label>Transcode profile</label>
                    <select
                      className="select"
                      value={item.transcodeProfileId ?? ""}
                      disabled={transcodeProfiles.isLoading || update.isPending}
                      onChange={(e) => update.mutate({ transcodeProfileId: e.target.value || null })}
                    >
                      <option value="">Off (import original)</option>
                      {(transcodeProfiles.data ?? []).map((profile) => (
                        <option key={profile.id} value={profile.id}>{profile.name}</option>
                      ))}
                    </select>
                    <span className="hint">Applied to future downloads before import. Use the button to re-encode current files.</span>
                  </div>
                  <div className="field" style={{ flex: "none", maxWidth: 280 }}>
                    <label>&nbsp;</label>
                    <button
                      className="btn"
                      disabled={!item.transcodeProfileId || transcodeFileCount === 0 || transcodeExisting.isPending || update.isPending}
                      onClick={() => setConfirmTranscode(true)}
                      title="Re-encode this item's existing library files with the selected profile"
                    >
                      <IconZap size={14} /> Transcode all
                    </button>
                    <span className="hint">
                      {!item.transcodeProfileId
                        ? "Select a profile first."
                        : transcodeFileCount === 0
                          ? "No existing video files."
                          : `${transcodeFileCount} current file${transcodeFileCount === 1 ? "" : "s"} can be re-encoded.`}
                    </span>
                  </div>
                </div>
                <div className="row" style={{ marginTop: 6, gap: 8, alignItems: "center", flexWrap: "wrap" }}>
                  <span className="small dim">Destination folder</span>
                  <span className="mono small truncate" style={{ maxWidth: 520 }}>{folder.data?.path ?? (folder.isLoading ? "Loading…" : "—")}</span>
                  {folder.data?.exists && <Badge tone="ok">exists</Badge>}
                  {folder.data && !folder.data.exists && (
                    <button className="btn sm" onClick={() => createFolder.mutate(undefined)} disabled={createFolder.isPending}>Create folder</button>
                  )}
                  {folder.data && (
                    <button
                      className="btn sm ghost"
                      onClick={() => {
                        void navigator.clipboard?.writeText(folder.data!.path)
                          .then(() => toast("ok", "Folder path copied"))
                          .catch(() => toast("error", "Could not copy the path"));
                      }}
                    >
                      Copy path
                    </button>
                  )}
                  {folder.isError && <span className="hint" style={{ color: "var(--warn)", margin: 0 }}>{(folder.error as Error).message}</span>}
                </div>
              </>
            )}
            <CastSection itemId={id} canManage={canManage} canRequest={canRequest} />
            <RecommendationsSection itemId={id} canManage={canManage} canRequest={canRequest} />
            {kind === "movie" && <FranchiseSection data={franchise.data} canManage={canManage} canRequest={canRequest} />}
          </div>
          {canManage ? (
            <dl className="kv" style={{ width: 240, flex: "none" }}>
              <dt>Added</dt><dd>{formatDate(item.addedAt)}</dd>
              <dt>On disk</dt>
              <dd className="num">
                {activeFiles.length === 0
                  ? "—"
                  : <>{formatBytes(totalSizeBytes)} <span className="dim small">· {activeFiles.length} file{activeFiles.length === 1 ? "" : "s"}</span></>}
              </dd>
              {(item.expiresAt || item.cleanupDays) && (
                <>
                  <dt>Cleanup</dt>
                  <dd className="small">
                    {item.expiresAt ? `On ${formatDate(item.expiresAt)}` : ""}
                    {item.expiresAt && item.cleanupDays ? " · " : ""}
                    {item.cleanupDays ? `${item.cleanupDays} day${item.cleanupDays === 1 ? "" : "s"} after watch` : ""}
                  </dd>
                </>
              )}
              <dt>TMDB</dt><dd className="mono">{item.tmdbId ?? "—"}</dd>
              <dt>TVDB</dt><dd className="mono">{item.tvdbId ?? "—"}</dd>
              <dt>IMDb</dt><dd className="mono">{item.imdbId ?? "—"}</dd>
              {playbackEnabled && (
                <>
                  <dt>Watched by</dt><dd className="small">
                    {(watchedBy.data?.watchers ?? []).length === 0
                      ? <span className="dim">No completed plays</span>
                      : (watchedBy.data?.watchers ?? []).map((watcher) => (
                          <div key={watcher.user}>{watcher.user} · {watcher.plays} play{watcher.plays === 1 ? "" : "s"}</div>
                        ))}
                  </dd>
                </>
              )}
          </dl>
          ) : (
            kind === "movie"
              ? <MediaFacts media={detail.data.mediaInfo} pending={detail.data.analysisPending} />
              : <SeriesFacts seasons={seasons} sizeBytes={totalSizeBytes} fileCount={activeFiles.length} />
          )}
        </div>
      </div>

      {canManage && <CleanupPanel item={item} playbackEnabled={playbackEnabled} />}

      {canManage ? (
        <Tabs
          value={tab}
          onChange={setTab}
          tabs={[
            { id: "overview", label: kind === "movie" ? "Versions" : "Seasons" },
            { id: "files", label: `Files (${files.length})` },
            ...(subtitlesEnabled ? [{ id: "subtitles" as const, label: "Subtitles" }] : []),
            { id: "search", label: "Search results" },
            { id: "history", label: "History" },
          ]}
        />
      ) : (
        <Tabs
          value={tab}
          onChange={setTab}
          tabs={[{ id: "overview", label: kind === "movie" ? "Details" : "Episodes" }]}
        />
      )}

      {tab === "overview" && (kind === "movie" ? (
        canManage ? <VersionsPanel itemId={id} versions={versions} /> : <MovieDetailsPanel item={item} media={detail.data.mediaInfo} pending={detail.data.analysisPending} />
      ) : (
        <SeasonsPanel
          itemId={id}
          kind={kind}
          seasons={seasons}
          readOnly={!canManage}
          canTranscode={!!item.transcodeProfileId}
          transcodeProfileName={transcodeProfileName}
          onSearch={(scope, season, episode) => setSearchOpen({ scope, season, episode })}
        />
      ))}
      {canManage && tab === "files" && <FilesPanel files={files} />}
      {canManage && subtitlesEnabled && tab === "subtitles" && <ItemSubtitlesPanel itemId={id} canManage={canManage} />}
      {canManage && tab === "search" && <ManualSearch itemId={id} kind={kind} title={item.title} seasons={seasons} initial={{ scope: "series" }} />}
      {canManage && tab === "history" && <HistoryPanel itemId={id} />}

      {canManage && artworkOpen && <ArtworkModal itemId={id} onClose={() => setArtworkOpen(false)} />}
      {canManage && collectionOpen && <AddToCollectionModal itemId={id} onClose={() => setCollectionOpen(false)} />}
      {canManage && manualTorrentOpen && (
        <ManualTorrentModal
          itemId={id}
          kind={kind}
          title={item.title}
          seasons={seasons}
          onClose={() => setManualTorrentOpen(false)}
        />
      )}
      {canManage && manualImportOpen && (
        <ManualImportModal
          itemId={id}
          kind={kind}
          seasons={seasons}
          onClose={() => setManualImportOpen(false)}
        />
      )}
      {canManage && searchOpen && (
        <ManualSearchModal
          itemId={id}
          kind={kind}
          title={item.title}
          seasons={seasons}
          initial={searchOpen}
          onClose={() => setSearchOpen(null)}
        />
      )}
      {canManage && confirmTranscode && (
        <ConfirmDialog
          title="Transcode existing files"
          message={
            <>
              <p>
                Re-encode <strong>{transcodeFileCount}</strong> existing file{transcodeFileCount === 1 ? "" : "s"} for{" "}
                <strong>{item.title}</strong> with <strong>{transcodeProfileName ?? "the selected profile"}</strong>?
              </p>
              <p style={{ marginTop: 8 }}>
                Each file is replaced only after its transcode succeeds; failed files keep the original. Hardlinked
                seeding copies are not modified. This can take a long time and uses significant CPU/GPU time.
              </p>
            </>
          }
          confirmLabel={`Transcode ${transcodeFileCount} file${transcodeFileCount === 1 ? "" : "s"}`}
          onCancel={() => setConfirmTranscode(false)}
          onConfirm={() => { setConfirmTranscode(false); transcodeExisting.mutate(undefined); }}
        />
      )}
      {canManage && confirmDelete && (
        <ConfirmDialog
          title="Remove from library"
          message={
            <>
              <p>
                Remove <strong>{item.title}</strong> from the library?
              </p>
              <p style={{ marginTop: 8 }}>
                <strong>Remove (keep files)</strong> only removes Whydah’s library entry; everything on disk stays.
              </p>
              <p style={{ marginTop: 8, color: "var(--danger)" }}>
                <strong>Remove + delete files</strong> permanently deletes every file in the item’s associated
                folder{kind === "movie" ? "" : "(s)"} — including untracked extras, subtitles, artwork and samples.
                This cannot be undone.
              </p>
            </>
          }
          confirmLabel="Remove (keep files)"
          secondaryLabel="Remove + delete files"
          secondaryDanger
          onSecondary={() => { setConfirmDelete(false); remove.mutate(true); }}
          onCancel={() => setConfirmDelete(false)}
          onConfirm={() => { setConfirmDelete(false); remove.mutate(false); }}
        />
      )}
    </>
  );
}

const LANGUAGE_NAMES: Record<string, string> = {
  eng: "English", en: "English", jpn: "Japanese", ja: "Japanese", spa: "Spanish", es: "Spanish",
  fre: "French", fra: "French", fr: "French", ger: "German", deu: "German", de: "German",
  ita: "Italian", it: "Italian", por: "Portuguese", pt: "Portuguese", rus: "Russian", ru: "Russian",
  kor: "Korean", ko: "Korean", chi: "Chinese", zho: "Chinese", zh: "Chinese", hin: "Hindi", hi: "Hindi",
  ara: "Arabic", ar: "Arabic", swe: "Swedish", sv: "Swedish", nor: "Norwegian", nob: "Norwegian", nb: "Norwegian",
  dan: "Danish", da: "Danish", fin: "Finnish", fi: "Finnish", dut: "Dutch", nld: "Dutch", nl: "Dutch",
  pol: "Polish", pl: "Polish", tur: "Turkish", tr: "Turkish", heb: "Hebrew", he: "Hebrew",
  tha: "Thai", th: "Thai", vie: "Vietnamese", vi: "Vietnamese", ukr: "Ukrainian", uk: "Ukrainian",
  cze: "Czech", ces: "Czech", cs: "Czech", hun: "Hungarian", hu: "Hungarian", gre: "Greek", ell: "Greek",
  el: "Greek", rum: "Romanian", ron: "Romanian", ro: "Romanian", ind: "Indonesian", id: "Indonesian",
  may: "Malay", msa: "Malay", ms: "Malay", fil: "Filipino", tl: "Filipino",
};

function languageName(code: string | null): string {
  if (!code || code === "und") return "";
  return LANGUAGE_NAMES[code.toLowerCase()] ?? code.toUpperCase();
}

function resolutionLabel(resolution: number | null): string {
  if (!resolution) return "—";
  return resolution >= 2160 ? "4K" : `${resolution}p`;
}

function formatRuntime(durationMs: number | null): string {
  if (!durationMs) return "—";
  const minutes = Math.round(durationMs / 60_000);
  if (minutes < 60) return `${minutes} min`;
  return `${Math.floor(minutes / 60)}h ${minutes % 60}m`;
}

function containerLabel(container: string | null): string {
  if (!container) return "—";
  const names = container.toLowerCase().split(",");
  if (names.some((name) => name.includes("matroska") || name.includes("webm"))) return "MKV";
  if (names.some((name) => name.includes("mp4") || name.includes("mov"))) return "MP4";
  if (names.some((name) => name.includes("avi"))) return "AVI";
  if (names.some((name) => name.includes("mpegts"))) return "MPEG-TS";
  return container.toUpperCase();
}

function audioFormat(media: MediaSummary): string {
  return [...new Set(media.audio.map((stream) => {
    const codec = stream.codec.replace(/^e-?ac-?3$/i, "EAC3").replace(/^ac-?3$/i, "AC3").toUpperCase();
    return `${codec}${stream.channels ? ` ${stream.channels === 8 ? "7.1" : stream.channels === 6 ? "5.1" : `${stream.channels}ch`}` : ""}`;
  }))].join(", ");
}

function mediaLabel(media: MediaSummary | null): string {
  if (!media) return "—";
  const languages = media.audioLanguages.map(languageName).filter(Boolean).slice(0, 2).join("/");
  return `${resolutionLabel(media.resolution)}${languages ? ` · ${languages}` : ""}`;
}

function MediaFacts({ media, pending = false }: { media: MediaSummary | null; pending?: boolean }) {
  if (!media) {
    return (
      <dl className="kv" style={{ width: 240, flex: "none" }}>
        <dt>Media</dt><dd className="dim">{pending ? "Analyzing…" : "Not analyzed yet"}</dd>
      </dl>
    );
  }
  const languages = media.audioLanguages.map(languageName).filter(Boolean).join(", ") || "—";
  const subtitles = media.subtitleLanguages.map(languageName).filter(Boolean).join(", ") || "None";
  return (
    <dl className="kv" style={{ width: 240, flex: "none" }}>
      <dt>Resolution</dt><dd>{resolutionLabel(media.resolution)}{media.width && media.height ? <span className="dim small"> · {media.width}×{media.height}</span> : null}</dd>
      <dt>Dynamic range</dt><dd>{media.dynamicRange.length ? media.dynamicRange.join(" · ") : "SDR"}</dd>
      <dt>Video</dt><dd>{media.videoCodec?.toUpperCase() ?? "—"}</dd>
      <dt>Audio</dt><dd>{languages}</dd>
      <dt>Audio format</dt><dd>{audioFormat(media) || "—"}</dd>
      <dt>Subtitles</dt><dd>{subtitles}</dd>
      <dt>Size</dt><dd>{media.sizeBytes ? formatBytes(media.sizeBytes) : "—"}</dd>
      <dt>Runtime</dt><dd>{formatRuntime(media.durationMs)}</dd>
      <dt>Container</dt><dd>{containerLabel(media.container)}</dd>
    </dl>
  );
}

function FranchiseSection({ data, canManage, canRequest }: { data?: FranchiseResponse; canManage: boolean; canRequest: boolean }) {
  const [details, setDetails] = useState<FranchisePart | null>(null);
  if (!data?.collection || data.parts.length < 2) return null;
  const open = (part: FranchisePart) => {
    if (part.isCurrent) return;
    if (part.inLibrary && part.libraryItemId) {
      navigate(`/movies/${part.libraryItemId}`);
      return;
    }
    setDetails(part);
  };
  return (
    <div className="cast-section">
      <div className="cast-heading">
        <strong>Franchise · {data.collection.name}</strong>
        <span className="small dim">{data.parts.length} films</span>
      </div>
      <div className="cast-row">
        {data.parts.map((part) => (
          <button
            key={part.tmdbId}
            className="cast-card"
            style={{ flexBasis: 100, width: 100, opacity: part.isCurrent ? 0.65 : 1 }}
            onClick={() => open(part)}
            disabled={part.isCurrent}
            title={part.isCurrent ? "You are viewing this film" : part.inLibrary ? `Open ${part.title}` : `View ${part.title}`}
          >
            {part.poster ? (
              <img src={part.poster} alt="" loading="lazy" style={{ width: 84, aspectRatio: "2 / 3", objectFit: "cover", borderRadius: 6 }} />
            ) : (
              <span className="person-credit-placeholder">{part.title}</span>
            )}
            <span className="cast-name truncate">{part.title}</span>
            <span className="cast-role">
              {[part.year, part.isCurrent ? "viewing" : part.inLibrary ? "in library" : null].filter(Boolean).join(" · ")}
            </span>
          </button>
        ))}
      </div>
      {details && (
        <TitleDetailsModal
          result={{
            provider: "tmdb",
            ids: { tmdb: details.tmdbId },
            title: details.title,
            year: details.year,
            poster: details.poster,
            overview: details.overview,
            kind: "movie",
          }}
          canManage={canManage}
          canRequest={canRequest}
          onClose={() => setDetails(null)}
        />
      )}
    </div>
  );
}

function SeriesFacts({ seasons, sizeBytes, fileCount }: { seasons: ItemDetail["seasons"]; sizeBytes: number; fileCount: number }) {
  const regular = seasons.filter((season) => season.seasonNumber > 0);
  const total = regular.reduce((sum, season) => sum + season.episodeCount, 0);
  const onDisk = regular.reduce((sum, season) => sum + season.fileCount, 0);
  return (
    <dl className="kv" style={{ width: 240, flex: "none" }}>
      <dt>Seasons</dt><dd>{regular.length}</dd>
      <dt>Episodes</dt><dd>{onDisk} of {total} on disk</dd>
      <dt>On disk</dt><dd className="num">{fileCount === 0 ? "—" : <>{formatBytes(sizeBytes)} <span className="dim small">· {fileCount} file{fileCount === 1 ? "" : "s"}</span></>}</dd>
      {seasons.some((season) => season.seasonNumber === 0) && <><dt>Specials</dt><dd>{seasons.find((season) => season.seasonNumber === 0)?.fileCount ?? 0} on disk</dd></>}
    </dl>
  );
}

function MovieDetailsPanel({ item, media, pending = false }: { item: LibraryItem; media: MediaSummary | null; pending?: boolean }) {
  if (!media) {
    return (
      <Panel title="Media details">
        <Empty title={pending ? "Analyzing media…" : "No file details yet"}>
          {pending
            ? "Whydah is reading this file with ffprobe. Details will appear here automatically."
            : "Whydah will show resolution, audio and subtitle details once the movie file has been analyzed."}
        </Empty>
      </Panel>
    );
  }
  const facts: { label: string; value: string }[] = [
    { label: "Resolution", value: resolutionLabel(media.resolution) },
    { label: "Dynamic range", value: media.dynamicRange.length ? media.dynamicRange.join(" · ") : "SDR" },
    { label: "Video codec", value: media.videoCodec?.toUpperCase() ?? "—" },
    { label: "Audio languages", value: media.audioLanguages.map(languageName).filter(Boolean).join(", ") || "—" },
    { label: "Audio format", value: audioFormat(media) || "—" },
    { label: "Subtitles", value: media.subtitleLanguages.map(languageName).filter(Boolean).join(", ") || "None" },
    { label: "File size", value: media.sizeBytes ? formatBytes(media.sizeBytes) : "—" },
    { label: "Runtime", value: formatRuntime(media.durationMs) },
    { label: "Container", value: containerLabel(media.container) },
  ];
  return (
    <Panel title={`Media details — ${item.title}`}>
      <div className="grid" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(170px, 1fr))", gap: 12 }}>
        {facts.map((fact) => (
          <div key={fact.label} className="col" style={{ gap: 2 }}>
            <span className="small dim">{fact.label}</span>
            <span style={{ fontWeight: 500 }}>{fact.value}</span>
          </div>
        ))}
      </div>
    </Panel>
  );
}

function CleanupPanel({ item, playbackEnabled }: { item: LibraryItem; playbackEnabled: boolean }) {
  const toast = useToast();
  const [days, setDays] = useState(item.cleanupDays != null ? String(item.cleanupDays) : "");
  useEffect(() => {
    setDays(item.cleanupDays != null ? String(item.cleanupDays) : "");
  }, [item.cleanupDays]);
  const update = useMutate(
    async (patch: Record<string, unknown>) => api(`/library/${item.id}`, { method: "PATCH", body: patch }),
    {
      invalidate: [["item", item.id], ["library"]],
      onSuccess: () => toast("ok", "Cleanup settings saved"),
      onError: (e) => toast("error", e.message),
    },
  );
  const dateValue = item.expiresAt ? localDateValue(item.expiresAt) : "";
  const saveDays = () => {
    const text = days.trim();
    const parsed = text ? Number(text) : NaN;
    const next = text && Number.isFinite(parsed) && parsed >= 1 ? Math.min(3650, Math.round(parsed)) : null;
    setDays(next != null ? String(next) : "");
    if ((next ?? null) !== (item.cleanupDays ?? null)) update.mutate({ cleanupDays: next });
  };

  return (
    <div style={{ marginBottom: 16 }}>
      <Panel
        title="Cleanup & retention"
        actions={
          item.expiresAt || item.cleanupDays ? (
            <button
              className="btn sm ghost"
              onClick={() => {
                setDays("");
                update.mutate({ expiresAt: null, cleanupDays: null });
              }}
            >
              Clear all
            </button>
          ) : null
        }
      >
        <div className="form-row" style={{ alignItems: "flex-start" }}>
          <div className="field" style={{ maxWidth: 300 }}>
            <label>Self-destruct</label>
            <div className="row" style={{ gap: 8 }}>
              <input
                className="input"
                type="date"
                style={{ width: 170 }}
                value={dateValue}
                onChange={(e) => update.mutate({ expiresAt: e.target.value ? new Date(`${e.target.value}T23:59:59`).getTime() : null })}
              />
              {item.expiresAt && (
                <button className="btn sm ghost" onClick={() => update.mutate({ expiresAt: null })}>
                  Clear
                </button>
              )}
            </div>
            <span className="hint">Deletes this item and its files at the end of the selected day.</span>
          </div>
          {playbackEnabled && (
            <div className="field" style={{ maxWidth: 360 }}>
              <label>Delete after watch</label>
              <div className="row" style={{ gap: 8 }}>
                <input
                  className="input"
                  type="number"
                  min={1}
                  max={3650}
                  placeholder="Off"
                  style={{ width: 100 }}
                  value={days}
                  onChange={(e) => setDays(e.target.value)}
                  onBlur={saveDays}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") e.currentTarget.blur();
                  }}
                />
                <span className="small dim" style={{ alignSelf: "center" }}>days after watch</span>
              </div>
              <span className="hint">Counts from the latest completed play recorded for this item. Leave blank to disable.</span>
            </div>
          )}
        </div>
      </Panel>
    </div>
  );
}

function localDateValue(ts: number): string {
  const date = new Date(ts);
  return `${date.getFullYear()}-${String(date.getMonth() + 1).padStart(2, "0")}-${String(date.getDate()).padStart(2, "0")}`;
}

function VersionsPanel({ itemId, versions }: { itemId: string; versions: ItemDetail["versions"] }) {  const [name, setName] = useState("");
  const toast = useToast();
  const add = useMutate(async () => api(`/library/${itemId}/versions`, { method: "POST", body: { name } }), {
    invalidate: [["item", itemId]],
    onSuccess: () => { setName(""); toast("ok", "Version added"); },
    onError: (e) => toast("error", e.message),
  });
  const patch = useMutate(async (vars: { id: string; body: Record<string, unknown> }) => api(`/versions/${vars.id}`, { method: "PATCH", body: vars.body }), {
    invalidate: [["item", itemId]],
  });
  const del = useMutate(async (versionId: string) => api(`/versions/${versionId}`, { method: "DELETE" }), { invalidate: [["item", itemId]] });

  return (
    <Panel title="Versions & editions" flush>
      {versions.length === 0 ? (
        <Empty title="Single-version movie">Add editions (theatrical, director's cut, 4K HDR…) to track them independently.</Empty>
      ) : (
        <table className="table">
          <thead><tr><th>Version</th><th>Quality</th><th className="right">Size</th><th>Status</th><th>Preferred</th><th>Monitored</th><th></th></tr></thead>
          <tbody>
            {versions.map((v) => (
              <tr key={v.id}>
                <td style={{ fontWeight: 500 }}>{v.name}</td>
                <td>{v.quality ? <Badge>{v.quality}</Badge> : "—"}</td>
                <td className="right num">{v.size != null ? formatBytes(v.size) : "—"}</td>
                <td>{v.hasFile ? <Badge tone="ok"><IconCheck size={11} /> present</Badge> : <Badge tone="warn">missing</Badge>}</td>
                <td>{v.isPreferred ? <Badge tone="accent">preferred</Badge> : <button className="btn sm ghost" onClick={() => patch.mutate({ id: v.id, body: { isPreferred: true } })}>Make preferred</button>}</td>
                <td><input type="checkbox" checked={v.monitored} onChange={(e) => patch.mutate({ id: v.id, body: { monitored: e.target.checked } })} /></td>
                <td className="right"><button className="btn ghost icon sm" onClick={() => del.mutate(v.id)} title="Remove version"><IconTrash size={13} /></button></td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      <div className="row" style={{ padding: 12, borderTop: "1px solid var(--border)" }}>
        <input className="input" placeholder="New version name (e.g. IMAX, Extended)" value={name} onChange={(e) => setName(e.target.value)} />
        <button className="btn" disabled={!name.trim()} onClick={() => add.mutate(undefined)}><IconPlus size={13} /> Add</button>
      </div>
    </Panel>
  );
}

function SeasonsPanel({
  itemId,
  kind,
  seasons,
  onSearch,
  readOnly = false,
  canTranscode = false,
  transcodeProfileName,
}: {
  itemId: string;
  kind: string;
  seasons: ItemDetail["seasons"];
  onSearch: (scope: "season" | "episode", season: number, episode?: number) => void;
  readOnly?: boolean;
  canTranscode?: boolean;
  transcodeProfileName?: string;
}) {
  const orderedSeasons = useMemo(
    () => [...seasons].sort((a, b) => b.seasonNumber - a.seasonNumber),
    [seasons],
  );
  const [selected, setSelected] = useState<number | null>(orderedSeasons[0]?.seasonNumber ?? null);
  const [anyMediaPending, setAnyMediaPending] = useState(false);
  const [transcodeConfirm, setTranscodeConfirm] = useState<
    { scope: "season" | "episode"; season: number; episode?: number; label: string; count: number } | null
  >(null);
  const selectedSeason = orderedSeasons.find((season) => season.seasonNumber === selected) ?? null;
  const episodes = useApi<Episode[]>(
    ["episodes", itemId, selected],
    selected !== null ? `/library/${itemId}/episodes?season=${selected}` : null,
    { refetchInterval: anyMediaPending ? 5000 : undefined },
  );
  useEffect(() => {
    if (episodes.data) setAnyMediaPending(episodes.data.some((episode) => episode.mediaPending));
  }, [episodes.data]);
  const toast = useToast();
  const setSeason = useMutate(async (vars: { season: number; monitored: boolean }) => api(`/library/${itemId}/seasons/${vars.season}`, { method: "PUT", body: { monitored: vars.monitored } }), {
    invalidate: [["item", itemId], ["episodes", itemId]],
  });
  const setEpisode = useMutate(async (vars: { season: number; episode: number; monitored: boolean }) => api(`/library/${itemId}/episodes`, { method: "PATCH", body: { episodes: [{ season: vars.season, episode: vars.episode }], monitored: vars.monitored } }), {
    invalidate: [["episodes", itemId], ["item", itemId]],
  });
  const override = useMutate(async (vars: { episodeId: string; season: number; episode: number; absolute?: number }) =>
    api(`/library/${itemId}/episodes/${vars.episodeId}/mapping`, { method: "PATCH", body: { season: vars.season, episode: vars.episode, absolute: vars.absolute } }), {
    invalidate: [["episodes", itemId]],
    onSuccess: () => toast("ok", "Episode mapping corrected"),
    onError: (e) => toast("error", e.message),
  });
  const transcode = useMutate(
    async (vars: { scope: "season" | "episode"; season: number; episode?: number }) =>
      api<{ jobId: string | null; queued: boolean; files: number; profile: string; scope: string }>(`/library/${itemId}/transcode`, {
        method: "POST",
        body: vars,
      }),
    {
      onSuccess: (result) => {
        if (result.files === 0) toast("info", "No video files in that selection");
        else if (!result.queued) toast("info", "A transcode for this item is already queued");
        else toast("ok", `Transcode queued for ${result.files} file${result.files === 1 ? "" : "s"} — ${result.scope}`);
      },
      onError: (e) => toast("error", e.message),
    },
  );

  return (
    <div className="grid" style={{ gridTemplateColumns: "260px 1fr", alignItems: "start" }}>
      <Panel title="Seasons" flush>
        <div className="list">
          {orderedSeasons.map((s) => (
            <button
              key={s.seasonNumber}
              className="list-row"
              style={{ background: selected === s.seasonNumber ? "var(--accent-soft)" : "none", border: "none", borderBottom: "1px solid var(--border)", color: "inherit", cursor: "pointer", width: "100%", textAlign: "left" }}
              onClick={() => setSelected(s.seasonNumber)}
            >
              <span style={{ flex: 1 }}>{s.seasonNumber === 0 ? "Specials" : `Season ${s.seasonNumber}`}</span>
              <span className="small dim num">{s.fileCount}/{s.episodeCount}</span>
              {!readOnly && (
                <input
                  type="checkbox"
                  checked={s.monitored}
                  onClick={(e) => e.stopPropagation()}
                  onChange={(e) => setSeason.mutate({ season: s.seasonNumber, monitored: e.target.checked })}
                />
              )}
            </button>
          ))}
        </div>
      </Panel>
      <Panel
        title={selected === 0 ? "Specials" : `Season ${selected}`}
        actions={
          !readOnly && selected !== null ? (
            <div className="row" style={{ gap: 6 }}>
              <button className="btn sm" title="Search this season for packs and episodes" onClick={() => onSearch("season", selected)}>
                <IconSearch size={12} /> Search season
              </button>
              <button
                className="btn sm"
                title={canTranscode ? "Re-encode this season's files with the item's transcode profile" : "Set a transcode profile on this item first"}
                disabled={!canTranscode || !selectedSeason?.fileCount || transcode.isPending}
                onClick={() =>
                  setTranscodeConfirm({
                    scope: "season",
                    season: selected,
                    label: selected === 0 ? "Specials" : `Season ${selected}`,
                    count: selectedSeason?.fileCount ?? 0,
                  })
                }
              >
                <IconZap size={12} /> Transcode season
              </button>
            </div>
          ) : null
        }
        flush
      >
        {episodes.isLoading ? <Loading rows={3} /> : !episodes.data || episodes.data.length === 0 ? <Empty title="No episodes">Refresh metadata to populate episodes.</Empty> : (
          <table className="table compact">
            <thead>
              <tr>
                <th style={{ width: 70 }}>Ep</th>
                <th>Title</th>
                <th>Aired</th>
                {kind === "anime" && <th>Absolute</th>}
                {!readOnly && <th>Mapping</th>}
                <th>Media</th>
                <th className="right">Size</th>
                <th>File</th>
                {!readOnly && <th>Monitored</th>}
                {!readOnly && <th></th>}
              </tr>
            </thead>
            <tbody>
              {episodes.data.map((e) => (
                <tr key={e.id}>
                  <td className="mono">E{String(e.episodeNumber).padStart(2, "0")}</td>
                  <td className="truncate" style={{ maxWidth: 320 }}>{e.title ?? "—"}</td>
                  <td className="small dim">{formatDate(e.airDate)}</td>
                  {kind === "anime" && (
                    <td className="num">
                      {readOnly ? (
                        e.absoluteNumber ?? "—"
                      ) : (
                        <input
                          className="input"
                          style={{ height: 24, width: 64, fontSize: 13 }}
                          defaultValue={e.absoluteNumber ?? ""}
                          onBlur={(ev) => {
                            const n = Number(ev.target.value);
                            if (n && n !== e.absoluteNumber) override.mutate({ episodeId: e.id, season: e.seasonNumber, episode: e.episodeNumber, absolute: n });
                          }}
                        />
                      )}
                    </td>
                  )}
                  {!readOnly && <td><Badge tone={e.mappingSource === "user" ? "accent" : undefined}>{e.mappingSource}</Badge></td>}
                  <td className="small">{e.mediaPending ? <span className="dim">Analyzing…</span> : mediaLabel(e.mediaInfo)}</td>
                  <td className="right num">
                    {(e.mediaInfo?.sizeBytes ?? e.fileSizeBytes) != null ? formatBytes(e.mediaInfo?.sizeBytes ?? e.fileSizeBytes) : "—"}
                  </td>
                  <td>{e.hasFile ? <Badge tone="ok">present</Badge> : <span className="dim small">missing</span>}</td>
                  {!readOnly && <td><input type="checkbox" checked={e.monitored} onChange={(ev) => setEpisode.mutate({ season: e.seasonNumber, episode: e.episodeNumber, monitored: ev.target.checked })} /></td>}
                  {!readOnly && (
                    <td>
                      <div className="row" style={{ justifyContent: "flex-end", gap: 4 }}>
                        <button
                          className="btn ghost icon sm"
                          title={`Search releases for S${String(e.seasonNumber).padStart(2, "0")}E${String(e.episodeNumber).padStart(2, "0")}`}
                          onClick={() => onSearch("episode", e.seasonNumber, e.episodeNumber)}
                        >
                          <IconSearch size={13} />
                        </button>
                        {e.hasFile && (
                          <button
                            className="btn ghost icon sm"
                            title={canTranscode ? "Transcode this episode with the item's profile" : "Set a transcode profile on this item first"}
                            disabled={!canTranscode || transcode.isPending}
                            onClick={() =>
                              setTranscodeConfirm({
                                scope: "episode",
                                season: e.seasonNumber,
                                episode: e.episodeNumber,
                                label: `S${String(e.seasonNumber).padStart(2, "0")}E${String(e.episodeNumber).padStart(2, "0")}`,
                                count: 1,
                              })
                            }
                          >
                            <IconZap size={13} />
                          </button>
                        )}
                      </div>
                    </td>
                  )}
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </Panel>
      {!readOnly && transcodeConfirm && (
        <ConfirmDialog
          title="Transcode existing files"
          message={
            <>
              <p>
                Re-encode <strong>{transcodeConfirm.count}</strong> file{transcodeConfirm.count === 1 ? "" : "s"} for{" "}
                <strong>{transcodeConfirm.label}</strong> with <strong>{transcodeProfileName ?? "the selected profile"}</strong>?
              </p>
              <p style={{ marginTop: 8 }}>
                Each file is replaced only after its transcode succeeds; failures keep the original. Hardlinked
                seeding copies are not modified. This can take a long time.
              </p>
            </>
          }
          confirmLabel={`Transcode ${transcodeConfirm.count} file${transcodeConfirm.count === 1 ? "" : "s"}`}
          onCancel={() => setTranscodeConfirm(null)}
          onConfirm={() => {
            const request = transcodeConfirm;
            setTranscodeConfirm(null);
            transcode.mutate({ scope: request.scope, season: request.season, episode: request.episode });
          }}
        />
      )}
    </div>
  );
}

function FilesPanel({ files }: { files: ItemDetail["files"] }) {
  const toast = useToast();
  const purge = useMutate(
    async (mediaFileId: string) =>
      api<{ jobId: string | null; queued: boolean; files: number }>(`/system/purge-titles/${mediaFileId}`, { method: "POST" }),
    {
      onSuccess: (result) =>
        toast(result.queued ? "ok" : "info", result.queued ? "Title cleanup queued — see Activity" : "Title cleanup is already queued"),
      onError: (e) => toast("error", e.message),
    },
  );
  if (files.length === 0) return <Panel><Empty title="No files">Files appear here after an import or library scan.</Empty></Panel>;
  return (
    <Panel flush>
      <table className="table">
        <thead><tr><th>Path</th><th className="right">Size</th><th>Status</th><th></th></tr></thead>
        <tbody>
          {files.map((f) => (
            <tr key={f.id}>
              <td className="mono small truncate" style={{ maxWidth: 560 }}>{f.path}</td>
              <td className="right num">{formatBytes(f.size)}</td>
              <td><Badge tone={f.status === "ok" ? "ok" : "warn"}>{f.status}</Badge></td>
              <td>
                <div className="row" style={{ gap: 6, justifyContent: "flex-end" }}>
                  {f.path?.toLowerCase().endsWith(".mkv") && (
                    <button
                      className="btn sm"
                      disabled={purge.isPending}
                      title="Remove the embedded MKV segment title (and optional track names)"
                      onClick={() => purge.mutate(f.id)}
                    >
                      <IconEraser size={12} /> Purge titles
                    </button>
                  )}
                  <button className="btn sm" onClick={async () => {
                    await api(`/system/analyze/${f.id}`, { method: "POST" });
                    toast("ok", "Analysis queued");
                  }}>Analyze</button>
                </div>
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </Panel>
  );
}

interface SearchResponse {
  hits: SearchHit[];
  errors: { indexer: string; error: string }[];
  searchedAt: number;
}

/**
 * Manual release search with three scopes:
 *  - whole series: complete-series/batch packs
 *  - season: season packs plus every episode release in the season
 *  - episode: one specific episode, no packs
 */
function ManualSearch({
  itemId,
  kind,
  seasons,
  initial,
}: {
  itemId: string;
  kind: "movie" | "series" | "anime";
  title: string;
  seasons: ItemDetail["seasons"];
  initial: ManualSearchRequest;
}) {
  const isMovie = kind === "movie";
  const ordered = useMemo(() => [...seasons].sort((a, b) => b.seasonNumber - a.seasonNumber), [seasons]);
  const fallbackSeason = initial.season ?? ordered[0]?.seasonNumber ?? 1;
  const [scope, setScope] = useState<ManualScope>(initial.scope);
  const [season, setSeason] = useState(fallbackSeason);
  const [episode, setEpisode] = useState(initial.episode ?? 1);
  const [request, setRequest] = useState({ scope: initial.scope, season: fallbackSeason, episode: initial.episode ?? 1 });
  const episodeList = useApi<Episode[]>(
    ["episodes", itemId, season],
    scope === "episode" ? `/library/${itemId}/episodes?season=${season}` : null,
  );
  useEffect(() => {
    if (scope !== "episode" || !episodeList.data?.length) return;
    if (!episodeList.data.some((e) => e.episodeNumber === episode)) setEpisode(episodeList.data[0]!.episodeNumber);
  }, [episodeList.data, scope, episode]);

  const query = isMovie
    ? "?scope=auto"
    : `?scope=${request.scope}${request.scope !== "series" ? `&season=${request.season}` : ""}${
        request.scope === "episode" ? `&episode=${request.episode}` : ""
      }`;
  const search = useApi<SearchResponse>(
    isMovie ? ["manual-search", itemId, "movie"] : ["manual-search", itemId, request.scope, request.season, request.episode],
    `/library/${itemId}/search${query}`,
  );
  const accepted = search.data?.hits.filter((h) => h.evaluation.accepted).length ?? 0;

  const run = () => setRequest({ scope, season, episode });

  return (
    <>
      {isMovie ? (
        <Panel>
          <div className="row" style={{ gap: 12 }}>
            <div className="col" style={{ gap: 2 }}>
              <strong>Movie release search</strong>
              <span className="hint">Searches every enabled indexer for this movie.</span>
            </div>
            <div className="spacer" />
            <button className="btn" onClick={() => void search.refetch()} disabled={search.isFetching}>
              <IconSearch size={13} /> {search.isFetching ? "Searching…" : "Search again"}
            </button>
          </div>
        </Panel>
      ) : (
      <Panel title="Search scope">
        <div className="form-row" style={{ alignItems: "flex-end" }}>
          <div className="field" style={{ maxWidth: 300 }}>
            <label>What to search</label>
            <select className="select" value={scope} onChange={(e) => setScope(e.target.value as ManualScope)}>
              <option value="series">Whole series — complete / batch packs</option>
              <option value="season">Season — season packs + episodes</option>
              <option value="episode">Episode — single release</option>
            </select>
          </div>
          {scope !== "series" && (
            <div className="field" style={{ maxWidth: 160 }}>
              <label>Season</label>
              <select
                className="select"
                value={season}
                onChange={(e) => {
                  const next = Number(e.target.value);
                  setSeason(next);
                  setEpisode(1);
                }}
              >
                {ordered.map((s) => (
                  <option key={s.seasonNumber} value={s.seasonNumber}>
                    {s.seasonNumber === 0 ? "Specials" : `Season ${s.seasonNumber}`}
                  </option>
                ))}
              </select>
            </div>
          )}
          {scope === "episode" && (
            <div className="field" style={{ maxWidth: 240 }}>
              <label>Episode</label>
              <select className="select" value={episode} onChange={(e) => setEpisode(Number(e.target.value))}>
                {(episodeList.data ?? []).map((e) => (
                  <option key={e.id} value={e.episodeNumber}>
                    E{String(e.episodeNumber).padStart(2, "0")}
                    {e.title ? ` — ${e.title}` : ""}
                    {e.hasFile ? " (on disk)" : ""}
                  </option>
                ))}
              </select>
            </div>
          )}
          <div className="field" style={{ flex: "none", maxWidth: 160 }}>
            <label>&nbsp;</label>
            <button className="btn primary" onClick={run} disabled={search.isFetching}>
              <IconSearch size={13} /> {search.isFetching ? "Searching…" : "Search"}
            </button>
          </div>
        </div>
        <span className="hint">
          {scope === "series"
            ? "Searches for complete-series/batch packs only."
            : scope === "season"
              ? `Searches every release for season ${season}, including season packs.`
              : `Searches releases for S${String(season).padStart(2, "0")}E${String(episode).padStart(2, "0")} only.`}
        </span>
      </Panel>
      )}
      {search.isLoading ? (
        <Loading rows={4} />
      ) : !search.data ? (
        <Panel><Empty title="Search failed">{(search.error as Error)?.message ?? "No results"}</Empty></Panel>
      ) : search.data.hits.length === 0 ? (
        <Panel>
          <Empty title="No releases found">
            {search.data.errors.length
              ? `Indexer errors: ${search.data.errors.map((e) => e.indexer).join(", ")}`
              : "No indexer returned a matching release."}
          </Empty>
        </Panel>
      ) : (
        <>
          <div className="small dim" style={{ margin: "8px 2px" }}>
            {accepted} of {search.data.hits.length} releases accepted by the quality profile
          </div>
          <ReleaseTable hits={search.data.hits} itemId={itemId} />
        </>
      )}
      {search.data?.errors.length ? (
        <div className="small" style={{ color: "var(--warn)", marginTop: 8 }}>
          <IconX size={11} /> Indexer errors: {search.data.errors.map((e) => `${e.indexer} (${e.error})`).join("; ")}
        </div>
      ) : null}
    </>
  );
}

function ManualTorrentModal({
  itemId,
  kind,
  title,
  seasons,
  onClose,
}: {
  itemId: string;
  kind: "movie" | "series" | "anime";
  title: string;
  seasons: ItemDetail["seasons"];
  onClose: () => void;
}) {
  const toast = useToast();
  const ordered = useMemo(() => [...seasons].sort((a, b) => b.seasonNumber - a.seasonNumber), [seasons]);
  const [sourceType, setSourceType] = useState<"file" | "magnet" | "url">("file");
  const [file, setFile] = useState<{ name: string; base64: string } | null>(null);
  const [value, setValue] = useState("");
  const [releaseTitle, setReleaseTitle] = useState("");
  const [scope, setScope] = useState<ManualScope>("series");
  const [season, setSeason] = useState(ordered[0]?.seasonNumber ?? 1);
  const [episode, setEpisode] = useState(1);
  const episodeList = useApi<Episode[]>(
    ["episodes", itemId, season],
    kind !== "movie" && scope === "episode" ? `/library/${itemId}/episodes?season=${season}` : null,
  );
  useEffect(() => {
    if (scope !== "episode" || !episodeList.data?.length) return;
    if (!episodeList.data.some((e) => e.episodeNumber === episode)) setEpisode(episodeList.data[0]!.episodeNumber);
  }, [episodeList.data, scope, episode]);

  const add = useMutate(
    async () => {
      const body: Record<string, unknown> = {
        title: releaseTitle.trim() || file?.name.replace(/\.torrent$/i, "") || title,
      };
      if (kind !== "movie" && scope !== "series") body.season = season;
      if (kind !== "movie" && scope === "episode") body.episode = episode;
      if (sourceType === "file") {
        if (!file) throw new Error("Choose a .torrent file");
        body.torrentBase64 = file.base64;
      } else if (sourceType === "magnet") {
        if (!value.trim()) throw new Error("Paste a magnet link");
        body.magnet = value.trim();
      } else {
        if (!value.trim()) throw new Error("Paste a .torrent URL");
        body.url = value.trim();
      }
      return api(`/library/${itemId}/manual-torrent`, { method: "POST", body });
    },
    {
      invalidate: [["downloads"], ["activity"]],
      onSuccess: () => { toast("ok", "Torrent added — it will import automatically when complete"); onClose(); },
      onError: (e) => toast("error", e.message),
    },
  );
  const pick = async (selected: File | null) => {
    if (!selected) return setFile(null);
    const bytes = new Uint8Array(await selected.arrayBuffer());
    let binary = "";
    for (let i = 0; i < bytes.length; i += 8192) binary += String.fromCharCode(...bytes.subarray(i, i + 8192));
    setFile({ name: selected.name, base64: btoa(binary) });
    if (!releaseTitle) setReleaseTitle(selected.name.replace(/\.torrent$/i, ""));
  };
  const canAdd = sourceType === "file" ? !!file : value.trim().length > 0;

  return (
    <Modal
      title={`Add torrent — ${title}`}
      onClose={onClose}
      footer={
        <>
          <button className="btn" onClick={onClose}>Cancel</button>
          <button className="btn primary" disabled={!canAdd || add.isPending} onClick={() => add.mutate(undefined)}>
            <IconDownload size={13} /> Add to qBittorrent
          </button>
        </>
      }
    >
      <p className="hint" style={{ marginBottom: 12 }}>
        For releases no indexer has. Whydah sends it to qBittorrent, tracks it against this item and
        runs the normal import / organize / rename pipeline when it finishes.
      </p>
      <div className="field">
        <label>Source</label>
        <select
          className="select"
          value={sourceType}
          onChange={(e) => {
            setSourceType(e.target.value as "file" | "magnet" | "url");
            setValue("");
            setFile(null);
          }}
        >
          <option value="file">Upload a .torrent file</option>
          <option value="magnet">Magnet link</option>
          <option value="url">.torrent URL</option>
        </select>
      </div>
      {sourceType === "file" ? (
        <div className="field">
          <label>.torrent file</label>
          <input className="input" type="file" accept=".torrent,application/x-bittorrent" onChange={(e) => void pick(e.target.files?.[0] ?? null)} />
          {file && <span className="hint">{file.name}</span>}
        </div>
      ) : (
        <div className="field">
          <label>{sourceType === "magnet" ? "Magnet link" : ".torrent URL"}</label>
          <textarea
            className="textarea"
            rows={3}
            value={value}
            onChange={(e) => setValue(e.target.value)}
            placeholder={sourceType === "magnet" ? "magnet:?xt=urn:btih:…" : "https://…/release.torrent"}
          />
        </div>
      )}
      <div className="field">
        <label>Release title (used for tracking)</label>
        <input className="input" value={releaseTitle} onChange={(e) => setReleaseTitle(e.target.value)} placeholder={title} />
      </div>
      {kind !== "movie" && (
        <div className="form-row">
          <div className="field">
            <label>This torrent is for</label>
            <select
              className="select"
              value={scope}
              onChange={(e) => {
                setScope(e.target.value as ManualScope);
                if (e.target.value !== "series") setSeason(ordered[0]?.seasonNumber ?? 1);
              }}
            >
              <option value="series">The whole series</option>
              <option value="season">A season</option>
              <option value="episode">One episode</option>
            </select>
          </div>
          {scope !== "series" && (
            <div className="field">
              <label>Season</label>
              <select className="select" value={season} onChange={(e) => { setSeason(Number(e.target.value)); setEpisode(1); }}>
                {ordered.map((s) => (
                  <option key={s.seasonNumber} value={s.seasonNumber}>{s.seasonNumber === 0 ? "Specials" : `Season ${s.seasonNumber}`}</option>
                ))}
              </select>
            </div>
          )}
          {scope === "episode" && (
            <div className="field">
              <label>Episode</label>
              <select className="select" value={episode} onChange={(e) => setEpisode(Number(e.target.value))}>
                {(episodeList.data ?? []).map((e) => (
                  <option key={e.id} value={e.episodeNumber}>E{String(e.episodeNumber).padStart(2, "0")}{e.title ? ` — ${e.title}` : ""}</option>
                ))}
              </select>
            </div>
          )}
        </div>
      )}
    </Modal>
  );
}

function ManualImportModal({
  itemId,
  kind,
  seasons,
  onClose,
}: {
  itemId: string;
  kind: "movie" | "series" | "anime";
  seasons: ItemDetail["seasons"];
  onClose: () => void;
}) {
  const toast = useToast();
  const ordered = useMemo(() => [...seasons].sort((a, b) => b.seasonNumber - a.seasonNumber), [seasons]);
  const [source, setSource] = useState<"server" | "local">("server");
  const [path, setPath] = useState("");
  const [mode, setMode] = useState<"hardlink" | "copy" | "move">("hardlink");
  const [files, setFiles] = useState<{ file: File; rel: string }[]>([]);
  const [uploadState, setUploadState] = useState<{ index: number; total: number; percent: number } | null>(null);
  const [force, setForce] = useState(false);
  const [season, setSeason] = useState(ordered[0]?.seasonNumber ?? 1);
  const [seasonOverride, setSeasonOverride] = useState<number | null>(null);
  const [episode, setEpisode] = useState(1);
  const fileInput = useRef<HTMLInputElement | null>(null);
  const folderInput = useRef<HTMLInputElement | null>(null);
  useEffect(() => {
    folderInput.current?.setAttribute("webkitdirectory", "");
  }, []);
  const episodeList = useApi<Episode[]>(
    ["episodes", itemId, season],
    kind !== "movie" && force ? `/library/${itemId}/episodes?season=${season}` : null,
  );
  useEffect(() => {
    if (!force || !episodeList.data?.length) return;
    if (!episodeList.data.some((e) => e.episodeNumber === episode)) setEpisode(episodeList.data[0]!.episodeNumber);
  }, [episodeList.data, force, episode]);

  const totalBytes = files.reduce((sum, entry) => sum + entry.file.size, 0);
  const pickFiles = (list: FileList | null) => {
    setFiles(
      Array.from(list ?? []).map((file) => ({
        file,
        rel: (file as File & { webkitRelativePath?: string }).webkitRelativePath || file.name,
      })),
    );
  };
  const makeToken = () => {
    const uuid = (crypto as { randomUUID?: () => string }).randomUUID?.();
    if (uuid) return uuid;
    return Array.from(crypto.getRandomValues(new Uint8Array(16)))
      .map((b) => b.toString(16).padStart(2, "0"))
      .join("");
  };

  const submit = useMutate(
    async () => {
      const mapping =
        kind !== "movie"
          ? force
            ? { season, episode }
            : seasonOverride !== null
              ? { season: seasonOverride }
              : {}
          : {};
      if (source === "server") {
        return api<{ jobId: string }>(`/library/${itemId}/manual-import`, {
          method: "POST",
          body: { path: path.trim(), mode, ...mapping },
        });
      }
      if (files.length === 0) throw new Error("Choose files or a folder to upload");
      const token = makeToken();
      const chunkSize = 32 * 1024 * 1024;
      try {
        for (let i = 0; i < files.length; i++) {
          const entry = files[i]!;
          const chunks = Math.max(1, Math.ceil(entry.file.size / chunkSize));
          for (let index = 0; index < chunks; index++) {
            const start = index * chunkSize;
            const blob = entry.file.slice(start, Math.min(entry.file.size, start + chunkSize));
            setUploadState({ index: i + 1, total: files.length, percent: entry.file.size ? start / entry.file.size : 0 });
            await apiUpload(
              `/files/uploads/${token}/chunk?path=${encodeURIComponent(entry.rel)}&index=${index}&total=${chunks}`,
              blob,
              (loaded) => setUploadState({
                index: i + 1,
                total: files.length,
                percent: entry.file.size ? Math.min(1, (start + loaded) / entry.file.size) : 0,
              }),
            );
          }
        }
      } catch (err) {
        await api(`/files/uploads/${token}`, { method: "DELETE" }).catch(() => undefined);
        throw err;
      }
      setUploadState(null);
      return api<{ jobId: string }>(`/library/${itemId}/manual-import`, {
        method: "POST",
        // Uploaded files are staging copies; the import moves them into place.
        body: { uploadToken: token, mode: "move", ...mapping },
      });
    },
    {
      invalidate: [["activity"], ["item", itemId]],
      onSuccess: () => { toast("ok", "Import queued — see Activity for the result"); onClose(); },
      onError: (e) => { setUploadState(null); toast("error", e.message); },
    },
  );
  const canSubmit = source === "server" ? !!path.trim() : files.length > 0;

  return (
    <Modal
      title="Import files"
      onClose={onClose}
      footer={
        <>
          <button className="btn" onClick={onClose}>Cancel</button>
          <button className="btn primary" disabled={!canSubmit || submit.isPending} onClick={() => submit.mutate(undefined)}>
            {uploadState ? `Uploading ${uploadState.index}/${uploadState.total}…` : "Start import"}
          </button>
        </>
      }
    >
      <p className="hint" style={{ marginBottom: 12 }}>
        Import a file or folder from the server, or upload one from this computer. Whydah parses the
        filenames, links them to this item, and applies the normal Plex naming and folder layout.
        Folders should contain one video per episode with SxxEyy in the name; use “Force one episode”
        for a single file with an unhelpful name.
      </p>
      <div className="field">
        <label>Source</label>
        <select className="select" value={source} onChange={(e) => setSource(e.target.value as "server" | "local")}>
          <option value="server">A path on the server</option>
          <option value="local">Upload from this computer</option>
        </select>
      </div>
      {source === "server" ? (
        <div className="field">
          <label>Server path</label>
          <PathInput
            mode="any"
            value={path}
            onChange={setPath}
            placeholder="/storage/downloads/Some.Release.S02.1080p-GRP"
          />
          <span className="hint">Browse the container’s folders, or type an absolute path. Only mounted paths are visible.</span>
        </div>
      ) : (
        <div className="field">
          <label>Local files</label>
          <div className="row" style={{ gap: 8, flexWrap: "wrap" }}>
            <button className="btn" type="button" onClick={() => fileInput.current?.click()}>Choose files…</button>
            <button className="btn" type="button" onClick={() => folderInput.current?.click()}>Choose folder…</button>
            <input ref={fileInput} type="file" multiple hidden onChange={(e) => pickFiles(e.target.files)} />
            <input ref={folderInput} type="file" multiple hidden onChange={(e) => pickFiles(e.target.files)} />
          </div>
          {files.length > 0 ? (
            <span className="hint">
              {files.length} file{files.length === 1 ? "" : "s"} · {formatBytes(totalBytes)} selected
              {files.length <= 3 ? `: ${files.map((f) => f.rel).join(", ")}` : ""}
            </span>
          ) : (
            <span className="hint">Select one video, several episodes, or a whole release folder.</span>
          )}
          {uploadState && (
            <div style={{ marginTop: 6 }}>
              <Progress value={uploadState.percent} />
              <span className="hint">
                File {uploadState.index} of {uploadState.total} · {Math.round(uploadState.percent * 100)}%
              </span>
            </div>
          )}
          {!uploadState && files.length > 0 && <span className="hint">Uploads are staged and then moved into the library.</span>}
        </div>
      )}
      <div className="form-row">
        {source === "server" && (
          <div className="field">
            <label>File handling</label>
            <select className="select" value={mode} onChange={(e) => setMode(e.target.value as "hardlink" | "copy" | "move")}>
              <option value="hardlink">Hardlink (keeps seeding copy)</option>
              <option value="copy">Copy (keep source)</option>
              <option value="move">Move (delete source)</option>
            </select>
          </div>
        )}
        {kind !== "movie" && (
          <div className="field">
            <label>Episode mapping</label>
            <select className="select" value={force ? "force" : "auto"} onChange={(e) => setForce(e.target.value === "force")}>
              <option value="auto">Automatic from filenames</option>
              <option value="force">Force one episode</option>
            </select>
          </div>
        )}
      </div>
      {kind !== "movie" && !force && (
        <div className="field">
          <label>Season (optional)</label>
          <select
            className="select"
            value={seasonOverride ?? ""}
            onChange={(e) => setSeasonOverride(e.target.value === "" ? null : Number(e.target.value))}
          >
            <option value="">Automatic from filenames</option>
            {ordered.map((s) => (
              <option key={s.seasonNumber} value={s.seasonNumber}>{s.seasonNumber === 0 ? "Specials" : `Season ${s.seasonNumber}`}</option>
            ))}
          </select>
          <span className="hint">Use this when the files are named like “Show - 01” without an SxxEyy season marker.</span>
        </div>
      )}
      {kind !== "movie" && force && (
        <div className="form-row">
          <div className="field">
            <label>Season</label>
            <select className="select" value={season} onChange={(e) => { setSeason(Number(e.target.value)); setEpisode(1); }}>
              {ordered.map((s) => (
                <option key={s.seasonNumber} value={s.seasonNumber}>{s.seasonNumber === 0 ? "Specials" : `Season ${s.seasonNumber}`}</option>
              ))}
            </select>
          </div>
          <div className="field">
            <label>Episode</label>
            <select className="select" value={episode} onChange={(e) => setEpisode(Number(e.target.value))}>
              {(episodeList.data ?? []).map((e) => (
                <option key={e.id} value={e.episodeNumber}>E{String(e.episodeNumber).padStart(2, "0")}{e.title ? ` — ${e.title}` : ""}</option>
              ))}
            </select>
          </div>
        </div>
      )}
    </Modal>
  );
}

function ManualSearchModal({
  itemId,
  kind,
  title,
  seasons,
  initial,
  onClose,
}: {
  itemId: string;
  kind: "movie" | "series" | "anime";
  title: string;
  seasons: ItemDetail["seasons"];
  initial: ManualSearchRequest;
  onClose: () => void;
}) {
  return (
    <Modal title={`Manual search — ${title}`} onClose={onClose} wide footer={<button className="btn" onClick={onClose}>Close</button>}>
      <ManualSearch itemId={itemId} kind={kind} title={title} seasons={seasons} initial={initial} />
    </Modal>
  );
}

export function ReleaseTable({ hits, itemId }: { hits: SearchHit[]; itemId: string }) {
  const [open, setOpen] = useState<string | null>(null);
  const [acceptedOnly, setAcceptedOnly] = useState(false);
  const [confirmGrab, setConfirmGrab] = useState<SearchHit | null>(null);
  const [sort, setSort] = useState<{ key: "name" | "quality" | "seeds" | "size" | "date" | "score"; dir: "asc" | "desc" }>({
    key: "score",
    dir: "desc",
  });
  const toast = useToast();
  const grab = useMutate(
    async (hit: SearchHit) => api(`/library/${itemId}/grab`, { method: "POST", body: { release: hit.release } }),
    { invalidate: [["activity"], ["dashboard"]], onSuccess: () => toast("ok", "Release grabbed"), onError: (e) => toast("error", e.message) },
  );
  const visible = useMemo(() => {
    const value = (hit: SearchHit): string | number => {
      switch (sort.key) {
        case "name": return hit.release.title.toLowerCase();
        case "quality": return hit.evaluation.qualityName.toLowerCase();
        case "seeds": return hit.raw.seeders ?? -1;
        case "size": return hit.release.sizeBytes;
        case "date": return hit.raw.publishDate;
        case "score": return hit.evaluation.score;
      }
    };
    const list = acceptedOnly ? hits.filter((hit) => hit.evaluation.accepted) : hits;
    return [...list].sort((a, b) => {
      const av = value(a);
      const bv = value(b);
      const cmp = typeof av === "string" ? av.localeCompare(String(bv)) : Number(av) - Number(bv);
      return sort.dir === "asc" ? cmp : -cmp;
    });
  }, [hits, acceptedOnly, sort]);
  const changeSort = (key: typeof sort.key) =>
    setSort((prev) => ({ key, dir: prev.key === key ? (prev.dir === "asc" ? "desc" : "asc") : key === "name" ? "asc" : "desc" }));
  const header = (label: string, key: typeof sort.key, className?: string) => (
    <th className={className}>
      <button className="sort-th" onClick={() => changeSort(key)}>
        {label}{sort.key === key ? (sort.dir === "asc" ? " ↑" : " ↓") : ""}
      </button>
    </th>
  );
  const accepted = hits.filter((hit) => hit.evaluation.accepted).length;

  const requestGrab = (hit: SearchHit) => {
    if (hit.evaluation.accepted) grab.mutate(hit);
    else setConfirmGrab(hit);
  };

  return (
    <>
    <Panel flush>
      <div className="row" style={{ gap: 12, padding: "8px 12px", borderBottom: "1px solid var(--border)" }}>
        <span className="small dim">{visible.length} shown · {accepted} accepted</span>
        <div className="spacer" />
        <label className="checkbox small">
          <input type="checkbox" checked={acceptedOnly} onChange={(e) => setAcceptedOnly(e.target.checked)} />
          Hide rejected
        </label>
      </div>
      {visible.length === 0 ? (
        <Empty title="No releases">{acceptedOnly ? "No accepted releases at this quality profile." : "No indexer returned a matching release."}</Empty>
      ) : (
        <div className="table-wrap">
          <table className="table release-table">
            <thead>
              <tr>
                <th style={{ width: 22 }}></th>
                {header("Release", "name")}
                {header("Quality", "quality")}
                {header("Seeds", "seeds", "right")}
                {header("Size", "size", "right")}
                {header("Published", "date")}
                {header("Score", "score", "right")}
                <th></th>
              </tr>
            </thead>
            <tbody>
              {visible.map((h) => (
                <Fragment key={h.raw.guid}>
                  <tr style={{ cursor: "pointer" }} onClick={() => setOpen(open === h.raw.guid ? null : h.raw.guid)}>
                    <td>{h.evaluation.accepted ? <span className="dot ok" /> : <span className="dot" />}</td>
                    <td>
                      <div className="truncate mono small" style={{ maxWidth: 320 }}>{h.release.title}</div>
                      <div className="small dim truncate" style={{ maxWidth: 320 }}>
                        {[h.release.indexerName, h.release.releaseGroup, new Date(h.raw.publishDate).toLocaleDateString()].filter(Boolean).join(" · ")}
                      </div>
                    </td>
                    <td><Badge>{h.evaluation.qualityName}</Badge></td>
                    <td className="right num">{h.raw.seeders ?? "—"}</td>
                    <td className="right num">{formatBytes(h.release.sizeBytes)}</td>
                    <td className="small dim">{new Date(h.raw.publishDate).toLocaleDateString()}</td>
                    <td className="right num" style={{ fontWeight: 600 }}>{h.evaluation.score}</td>
                    <td className="right" onClick={(e) => e.stopPropagation()}>
                      <div className="row" style={{ justifyContent: "flex-end", gap: 4 }}>
                        {h.raw.infoUrl && (
                          <a
                            className="btn sm ghost"
                            href={h.raw.infoUrl}
                            target="_blank"
                            rel="noreferrer noopener"
                            title="Open this release on the tracker"
                          >
                            Details ↗
                          </a>
                        )}
                        <button
                          className={`btn sm ${h.evaluation.accepted ? "primary" : ""}`}
                          disabled={grab.isPending}
                          title={h.evaluation.accepted ? "Grab this release" : "Grab anyway (manual override)"}
                          onClick={() => requestGrab(h)}
                        >
                          <IconDownload size={12} /> Grab
                        </button>
                      </div>
                    </td>
                  </tr>
                  {open === h.raw.guid && (
                    <tr>
                      <td></td>
                      <td colSpan={7} style={{ background: "var(--surface-1)" }}>
                        <div className="row" style={{ alignItems: "flex-start", gap: 24 }}>
                          <div style={{ flex: 1 }}>
                            <div className="section-title" style={{ marginTop: 0 }}>Why this result</div>
                            <Reasons reasons={h.evaluation.reasons} />
                          </div>
                          <div style={{ width: 220 }}>
                            <div className="section-title" style={{ marginTop: 0 }}>Parsed</div>
                            <dl className="kv small">
                              <dt>Audio</dt><dd>{h.release.audioLanguages.map((l) => `${l.language} (${l.confidence})`).join(", ") || "—"}</dd>
                              <dt>Video</dt><dd>{h.release.videoCodec.toUpperCase()} · {h.release.hdr.toUpperCase()}</dd>
                              <dt>Dual audio</dt><dd>{h.release.isDualAudio ? "yes" : "no"}</dd>
                              <dt>Freeleech</dt><dd>{h.release.freeleech ? "yes" : "no"}</dd>
                              <dt>Tracker</dt><dd>{h.release.indexerName ?? "—"}</dd>
                            </dl>
                            {h.raw.infoUrl && (
                              <a className="btn sm" href={h.raw.infoUrl} target="_blank" rel="noreferrer noopener">Open on tracker ↗</a>
                            )}
                          </div>
                        </div>
                      </td>
                    </tr>
                  )}
                </Fragment>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </Panel>
    {confirmGrab && (
      <ConfirmDialog
        title="Grab rejected release?"
        message={
          <>
            <p>
              <strong>{confirmGrab.release.title}</strong> was rejected by the automatic rules:
            </p>
            <ul className="small" style={{ margin: "8px 0 0 18px" }}>
              {confirmGrab.evaluation.reasons
                .filter((reason) => reason.status === "fail")
                .slice(0, 6)
                .map((reason, index) => (
                  <li key={index}><strong>{reason.rule}:</strong> {reason.detail}</li>
                ))}
            </ul>
            <p style={{ marginTop: 8 }} className="small dim">
              A manual grab overrides these rules. Whydah will still route, track and import the release normally.
            </p>
          </>
        }
        confirmLabel="Grab anyway"
        onConfirm={() => { grab.mutate(confirmGrab); setConfirmGrab(null); }}
        onCancel={() => setConfirmGrab(null)}
      />
    )}
    </>
  );
}

function HistoryPanel({ itemId }: { itemId: string }) {
  const decisions = useApi<{ id: string; release: { title?: string; quality?: string }; score: number; accepted: number; reasons: { rule: string; status: string; detail: string }[]; created_at: number; source: string }[]>(
    ["decisions", itemId],
    `/decisions?itemId=${itemId}&limit=50`,
  );
  if (decisions.isLoading) return <Loading rows={3} />;
  if (!decisions.data || decisions.data.length === 0) return <Panel><Empty title="No release history">Searches and grabs will be recorded here with full reasons.</Empty></Panel>;
  return (
    <Panel flush>
      <div className="list">
        {decisions.data.map((d) => (
          <details key={d.id} className="list-row" style={{ display: "block", padding: 0 }}>
            <summary style={{ padding: "10px 16px", cursor: "pointer", display: "flex", gap: 12, alignItems: "center" }}>
              <Badge tone={d.accepted ? "ok" : undefined}>{d.accepted ? "accepted" : "rejected"}</Badge>
              <span className="truncate mono small" style={{ flex: 1 }}>{d.release?.title ?? "—"}</span>
              <span className="small dim">{d.release?.quality}</span>
              <span className="small num" style={{ fontWeight: 600 }}>{d.score}</span>
              <span className="small dim"><TimeAgo ts={d.created_at} /></span>
            </summary>
            <div style={{ padding: "0 16px 12px 40px" }}>
              <Reasons reasons={d.reasons as never} />
            </div>
          </details>
        ))}
      </div>
    </Panel>
  );
}

void Progress;
