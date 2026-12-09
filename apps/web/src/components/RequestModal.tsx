import { useState } from "react";
import { api, useMutate } from "../api.js";
import { Modal, useToast } from "./ui.js";

export interface RequestSearchResult {
  provider?: string;
  ids: { tmdb?: number; tvdb?: number; imdb?: string };
  title: string;
  year?: number;
  poster?: string;
  overview?: string;
  kind: string;
  inLibrary?: boolean;
  libraryItemId?: string | null;
}

const KIND_LABEL: Record<string, string> = { movie: "Movie", series: "TV Show", anime: "Anime" };

/**
 * Request form shared by the Requests page and metadata detail sheets, so a
 * non-admin can ask for a title from wherever they found it.
 */
export function RequestModal({
  result,
  kind,
  onClose,
  onRequested,
}: {
  result: RequestSearchResult;
  kind: "movie" | "series" | "anime";
  onClose: () => void;
  onRequested: () => void;
}) {
  const toast = useToast();
  const [note, setNote] = useState("");
  const [seasons, setSeasons] = useState("");
  const create = useMutate(async () => api("/requests", {
    method: "POST",
    body: {
      kind,
      tmdbId: result.ids.tmdb,
      tvdbId: result.ids.tvdb,
      imdbId: result.ids.imdb,
      title: result.title,
      year: result.year,
      seasons: seasons.split(",").map((value) => Number(value.trim())).filter((value) => Number.isFinite(value) && value > 0),
      note: note || undefined,
    },
  }), {
    invalidate: [["requests"]],
    onSuccess: () => { toast("ok", "Request submitted"); onRequested(); },
    onError: (e) => toast("error", e.message),
  });

  return (
    <Modal
      title={`Request ${result.title}`}
      onClose={onClose}
      footer={
        <>
          <button className="btn" onClick={onClose}>Cancel</button>
          <button className="btn primary" onClick={() => create.mutate(undefined)} disabled={create.isPending}>
            {create.isPending ? "Submitting…" : "Submit request"}
          </button>
        </>
      }
    >
      <div className="row" style={{ alignItems: "flex-start", gap: 14, marginBottom: 16 }}>
        {result.poster && <img src={result.poster} alt="" style={{ width: 76, borderRadius: 6 }} />}
        <div className="col" style={{ gap: 4 }}>
          <strong>{result.title}{result.year ? ` (${result.year})` : ""}</strong>
          <span className="small dim">{KIND_LABEL[kind] ?? kind}</span>
          {result.overview && <span className="small muted" style={{ maxWidth: 480 }}>{result.overview}</span>}
        </div>
      </div>
      {kind !== "movie" && (
        <div className="field">
          <label>Seasons (optional)</label>
          <input className="input" placeholder="1, 2, 3" value={seasons} onChange={(e) => setSeasons(e.target.value)} />
          <span className="hint">Leave blank to request the whole show.</span>
        </div>
      )}
      <div className="field"><label>Note (optional)</label><input className="input" placeholder="Anything the reviewer should know" value={note} onChange={(e) => setNote(e.target.value)} /></div>
    </Modal>
  );
}
