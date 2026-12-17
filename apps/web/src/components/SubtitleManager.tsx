import { useEffect, useMemo, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { api, apiUpload, formatBytes, useApi, useMutate } from "../api.js";
import { navigate } from "../App.js";
import { Badge, ConfirmDialog, Empty, Loading, Modal, Panel, useToast } from "./ui.js";
import { IconX } from "./icons.js";

export interface SubtitleLanguageRequirement {
  language: string;
  forced: "any" | "only" | "never";
  hearingImpaired: "any" | "only" | "never";
}

export interface SubtitleProfile {
  id: string;
  name: string;
  languages: SubtitleLanguageRequirement[];
  isDefault: boolean;
}

export interface SubtitleTarget {
  mediaFileId: string;
  itemId: string;
  itemKind: "movie" | "series" | "anime";
  title: string;
  year: number | null;
  mediaPath: string | null;
  episodeId?: string;
  seasonNumber?: number;
  episodeNumber?: number;
  episodeTitle?: string;
}

export interface SubtitleTrack {
  id: string;
  kind: "embedded" | "external";
  path: string | null;
  streamIndex: number | null;
  language: string | null;
  format: string;
  title: string | null;
  forced: boolean;
  default: boolean;
  hearingImpaired: boolean;
  origin: string;
  providerId: string | null;
  releaseName: string | null;
  score: number | null;
}

export interface SubtitleFileInventory {
  target: SubtitleTarget;
  tracks: SubtitleTrack[];
  missing: SubtitleLanguageRequirement[];
  profile: SubtitleProfile;
  autoDownload: boolean;
  autoUpgrade: boolean;
  analysisPending: boolean;
}

export interface SubtitleSearchResult {
  id: string;
  searchId: string;
  providerId: string;
  language: string;
  format: string;
  flags: string[];
  release?: string;
  fileName?: string;
  movieName: string;
  movieYear?: number;
  seasonNumber?: number;
  episodeNumber?: number;
  downloadCount?: number;
  score?: number;
  hearingImpaired?: boolean;
  foreignPartsOnly?: boolean;
  aiTranslated?: boolean;
  machineTranslated?: boolean;
}

export function SubtitleFileTable({
  files,
  canManage,
  selectedItems,
  onSelectItem,
}: {
  files: SubtitleFileInventory[];
  canManage: boolean;
  selectedItems?: Set<string>;
  onSelectItem?: (itemId: string) => void;
}) {
  const [searchTarget, setSearchTarget] = useState<SubtitleTarget | null>(null);
  const [uploadTarget, setUploadTarget] = useState<SubtitleTarget | null>(null);
  const [deleteTrack, setDeleteTrack] = useState<SubtitleTrack | null>(null);
  const queryClient = useQueryClient();
  const toast = useToast();
  const refresh = () => {
    for (const key of ["subtitle-wanted", "item-subtitles", "subtitle-history", "item"]) {
      void queryClient.invalidateQueries({ queryKey: [key] });
    }
  };
  const automatic = useMutate(
    async (target: SubtitleTarget) => api<{ queued: boolean; reason?: string }>("/subtitles/auto", { method: "POST", body: { mediaFileId: target.mediaFileId } }),
    {
      invalidate: [["subtitle-wanted"], ["subtitle-history"]],
      onSuccess: (result) => {
        if (result.queued) toast("ok", "Best subtitle match queued");
        else toast("ok", result.reason ?? "No matching subtitles found");
        refresh();
      },
      onError: (error) => toast("error", error.message),
    },
  );
  const setAuto = useMutate(
    async (vars: { itemId: string; enabled: boolean; upgrade?: boolean }) => api(`/library/${vars.itemId}/subtitles`, {
      method: "PATCH",
      body: vars.upgrade === undefined ? { autoDownload: vars.enabled } : { autoUpgrade: vars.enabled },
    }),
    { invalidate: [["subtitle-wanted"], ["item-subtitles"], ["item"]], onError: (error) => toast("error", error.message) },
  );
  const remove = useMutate(async (trackId: string) => api(`/subtitles/tracks/${trackId}`, { method: "DELETE" }), {
    onSuccess: () => {
      toast("ok", "Subtitle sidecar deleted");
      setDeleteTrack(null);
      refresh();
    },
    onError: (error) => toast("error", error.message),
  });

  if (files.length === 0) return <Empty title="No mapped media files">Files must be linked to a movie or episode before subtitles can be managed.</Empty>;

  return (
    <>
      <div className="table-wrap">
        <table className="table">
          <thead>
            <tr>
              {onSelectItem && <th style={{ width: 24 }}></th>}
              <th>Title / file</th>
              <th>Subtitle coverage</th>
              <th>Automation</th>
              {canManage && <th className="right">Actions</th>}
            </tr>
          </thead>
          <tbody>
            {files.map((file) => (
              <tr key={file.target.mediaFileId}>
                {onSelectItem && (
                  <td>
                    <input type="checkbox" checked={selectedItems?.has(file.target.itemId) ?? false} onChange={() => onSelectItem(file.target.itemId)} aria-label={`Select ${file.target.title}`} />
                  </td>
                )}
                <td>
                  <button className="link-button" onClick={() => navigate(`/${file.target.itemKind === "movie" ? "movies" : file.target.itemKind}/${file.target.itemId}`)}>
                    <strong>{file.target.title}</strong>
                  </button>
                  {file.target.seasonNumber !== undefined && (
                    <div className="small">S{String(file.target.seasonNumber).padStart(2, "0")}E{String(file.target.episodeNumber ?? 0).padStart(2, "0")} · {file.target.episodeTitle ?? "Episode"}</div>
                  )}
                  <div className="small dim">{file.profile.name}{file.analysisPending ? " · embedded analysis pending" : ""}</div>
                </td>
                <td>
                  <div className="row" style={{ flexWrap: "wrap", gap: 5 }}>
                    {file.tracks.map((track) => (
                      <span key={track.id} title={track.releaseName ?? track.title ?? track.format}>
                        <Badge tone="ok">
                          {track.language?.toUpperCase() ?? "?"}{track.forced ? " · forced" : ""}{track.hearingImpaired ? " · SDH" : ""} · {track.kind === "embedded" ? "embedded" : track.format}
                          {canManage && track.kind === "external" && (
                            <button className="btn ghost icon sm" style={{ marginLeft: 4 }} title="Delete sidecar" aria-label="Delete sidecar" onClick={() => setDeleteTrack(track)}><IconX size={14} /></button>
                          )}
                        </Badge>
                      </span>
                    ))}
                    {file.missing.map((requirement) => (
                      <span key={requirement.language} title="Missing subtitle requirement">
                        <Badge tone="warn">
                          {requirement.language.toUpperCase()}{requirement.forced === "only" ? " · forced" : ""}{requirement.hearingImpaired === "only" ? " · SDH" : ""} · missing
                        </Badge>
                      </span>
                    ))}
                    {file.tracks.length === 0 && file.missing.length === 0 && <span className="small dim">No tracks</span>}
                  </div>
                </td>
                <td>
                  {canManage ? (
                    <div className="col" style={{ gap: 4 }}>
                      <label className="checkbox small" title="Automatic wanted searches are also controlled by the global setting">
                        <input type="checkbox" checked={file.autoDownload} disabled={setAuto.isPending} onChange={(event) => setAuto.mutate({ itemId: file.target.itemId, enabled: event.target.checked })} />
                        Auto subtitles
                      </label>
                      <label className="checkbox small">
                        <input type="checkbox" checked={file.autoUpgrade} disabled={setAuto.isPending} onChange={(event) => setAuto.mutate({ itemId: file.target.itemId, enabled: event.target.checked, upgrade: true })} />
                        Auto upgrade
                      </label>
                    </div>
                  ) : <span className="small dim">{file.autoDownload ? "Enabled" : "Off"}</span>}
                </td>
                {canManage && (
                  <td className="right">
                    <div className="row" style={{ justifyContent: "flex-end", flexWrap: "wrap", gap: 4 }}>
                      <button className="btn sm" disabled={automatic.isPending} onClick={() => automatic.mutate(file.target)}>Auto</button>
                      <button className="btn sm" onClick={() => setSearchTarget(file.target)}>Manual</button>
                      <button className="btn sm" onClick={() => setUploadTarget(file.target)}>Upload</button>
                    </div>
                  </td>
                )}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {searchTarget && <SubtitleSearchModal target={searchTarget} onClose={() => setSearchTarget(null)} onDownloaded={refresh} />}
      {uploadTarget && <SubtitleUploadModal target={uploadTarget} onClose={() => setUploadTarget(null)} onUploaded={refresh} />}
      {deleteTrack && (
        <ConfirmDialog
          title="Delete subtitle sidecar?"
          message={<>Delete the {deleteTrack.language?.toUpperCase() ?? "unknown-language"} {deleteTrack.format} sidecar? Embedded tracks and video files are not changed.</>}
          confirmLabel="Delete sidecar"
          danger
          onConfirm={() => remove.mutate(deleteTrack.id)}
          onCancel={() => setDeleteTrack(null)}
        />
      )}
    </>
  );
}

function SubtitleSearchModal({ target, onClose, onDownloaded }: { target: SubtitleTarget; onClose: () => void; onDownloaded: () => void }) {
  const [results, setResults] = useState<SubtitleSearchResult[]>([]);
  const [language, setLanguage] = useState("");
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [replace, setReplace] = useState(false);
  const toast = useToast();

  const runSearch = async (selectedLanguage?: string) => {
    setLoading(true);
    setError(null);
    try {
      const response = await api<{ results: SubtitleSearchResult[] }>("/subtitles/search", {
        method: "POST",
        body: { mediaFileId: target.mediaFileId, language: selectedLanguage || undefined },
      });
      setResults(response.results);
    } catch (err) {
      setError((err as Error).message);
    } finally {
      setLoading(false);
    }
  };
  useEffect(() => { void runSearch(); }, [target.mediaFileId]);

  const download = useMutate(
    async (searchId: string) => api("/subtitles/download", { method: "POST", body: { mediaFileId: target.mediaFileId, searchId, replace } }),
    {
      onSuccess: () => {
        toast("ok", "Selected subtitle queued for download");
        onDownloaded();
        onClose();
      },
      onError: (err) => toast("error", err.message),
    },
  );
  const languages = useMemo(() => [...new Set(results.map((result) => result.language))].sort(), [results]);
  const visible = language ? results.filter((result) => result.language === language) : results;

  return (
    <Modal title={`Subtitle search — ${target.title}`} onClose={onClose} wide footer={<button className="btn" onClick={onClose}>Close</button>}>
      <div className="row" style={{ marginBottom: 12, flexWrap: "wrap" }}>
        <select className="select" value={language} onChange={(event) => setLanguage(event.target.value)} aria-label="Filter result language">
          <option value="">All languages</option>
          {languages.map((entry) => <option key={entry} value={entry}>{entry.toUpperCase()}</option>)}
        </select>
        <button className="btn" disabled={loading} onClick={() => void runSearch(language)}>{loading ? "Searching…" : "Search again"}</button>
        <label className="checkbox small"><input type="checkbox" checked={replace} onChange={(event) => setReplace(event.target.checked)} /> Replace existing sidecar</label>
      </div>
      {loading ? <Loading rows={4} /> : error ? <Empty title="Subtitle search failed">{error}</Empty> : visible.length === 0 ? (
        <Empty title="No subtitle results">Try another language or check the item’s metadata IDs.</Empty>
      ) : (
        <div className="table-wrap">
          <table className="table compact">
            <thead><tr><th>Release</th><th>Language</th><th>Flags</th><th className="right">Downloads</th><th className="right">Score</th><th></th></tr></thead>
            <tbody>
              {visible.map((result) => (
                <tr key={result.searchId}>
                  <td>
                    <div style={{ maxWidth: 430 }} className="truncate" title={result.release ?? result.fileName ?? result.movieName}>{result.release ?? result.fileName ?? result.movieName}</div>
                    <div className="small dim">{result.providerId} · {result.format}{(result.aiTranslated || result.machineTranslated) ? " · machine translated" : ""}</div>
                  </td>
                  <td>{result.language.toUpperCase()}</td>
                  <td>{[result.foreignPartsOnly || result.flags.includes("forced") ? "forced" : null, result.hearingImpaired || result.flags.includes("sdh") ? "SDH" : null].filter(Boolean).join(", ") || "—"}</td>
                  <td className="right num">{result.downloadCount ?? "—"}</td>
                  <td className="right num">{result.score ?? "—"}</td>
                  <td className="right"><button className="btn sm primary" disabled={download.isPending} onClick={() => download.mutate(result.searchId)}>Download</button></td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </Modal>
  );
}

function SubtitleUploadModal({ target, onClose, onUploaded }: { target: SubtitleTarget; onClose: () => void; onUploaded: () => void }) {
  const [file, setFile] = useState<File | null>(null);
  const [language, setLanguage] = useState("en");
  const [format, setFormat] = useState("srt");
  const [forced, setForced] = useState(false);
  const [hearingImpaired, setHearingImpaired] = useState(false);
  const [replace, setReplace] = useState(false);
  const toast = useToast();
  const upload = useMutate(
    async () => {
      if (!file) throw new Error("Choose a subtitle file");
      const query = new URLSearchParams({ mediaFileId: target.mediaFileId, language, format, forced: String(forced), hearingImpaired: String(hearingImpaired), replace: String(replace) });
      return apiUpload(`/subtitles/upload?${query}`, file, () => undefined);
    },
    {
      onSuccess: () => {
        toast("ok", "Subtitle uploaded");
        onUploaded();
        onClose();
      },
      onError: (error) => toast("error", error.message),
    },
  );

  return (
    <Modal title={`Upload subtitle — ${target.title}`} onClose={onClose} footer={<><button className="btn" onClick={onClose}>Cancel</button><button className="btn primary" disabled={!file || upload.isPending} onClick={() => upload.mutate(undefined)}>{upload.isPending ? "Uploading…" : "Upload"}</button></>}>
      <div className="form-row">
        <div className="field"><label>Subtitle file</label><input className="input" type="file" accept=".srt,.ass,.ssa,.vtt,.sub,.idx,.sup" onChange={(event) => {
          const selected = event.target.files?.[0] ?? null;
          setFile(selected);
          if (selected) {
            const extension = selected.name.split(".").pop()?.toLowerCase();
            if (extension && ["srt", "ass", "ssa", "vtt", "sub", "idx", "sup"].includes(extension)) setFormat(extension);
          }
        }} />{file && <span className="hint">{formatBytes(file.size)}</span>}</div>
        <div className="field"><label>Language</label><input className="input" value={language} onChange={(event) => setLanguage(event.target.value)} placeholder="en" /></div>
        <div className="field"><label>Format</label><select className="select" value={format} onChange={(event) => setFormat(event.target.value)}>{["srt", "ass", "ssa", "vtt", "sub", "idx", "sup"].map((entry) => <option key={entry}>{entry}</option>)}</select></div>
      </div>
      <div className="row" style={{ flexWrap: "wrap" }}>
        <label className="checkbox"><input type="checkbox" checked={forced} onChange={(event) => setForced(event.target.checked)} /> Forced / foreign parts</label>
        <label className="checkbox"><input type="checkbox" checked={hearingImpaired} onChange={(event) => setHearingImpaired(event.target.checked)} /> SDH / hearing impaired</label>
        <label className="checkbox"><input type="checkbox" checked={replace} onChange={(event) => setReplace(event.target.checked)} /> Replace existing sidecar</label>
      </div>
      <p className="hint">The filename is derived from the video and language flags. Only this external sidecar is written; the video is not modified.</p>
    </Modal>
  );
}

export function ItemSubtitlesPanel({ itemId, canManage }: { itemId: string; canManage: boolean }) {
  const query = useApi<{ files: SubtitleFileInventory[] }>(["item-subtitles", itemId], `/library/${itemId}/subtitles`);
  if (query.isLoading) return <Panel title="Subtitles"><Loading rows={3} /></Panel>;
  if (query.error) return <Panel title="Subtitles"><Empty title="Could not load subtitles">{(query.error as Error).message}</Empty></Panel>;
  return <Panel title="Subtitles" flush><SubtitleFileTable files={query.data?.files ?? []} canManage={canManage} /></Panel>;
}
