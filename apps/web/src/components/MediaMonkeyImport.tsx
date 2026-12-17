import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { api, apiUpload } from "../api.js";
import { Modal, useToast } from "./ui.js";

interface ImportResult {
  songs: { total: number; matched: number; unmatched: number };
  ratings: { imported: number; unchanged: number; unmatched: number; ignored: number };
  playlists: {
    total: number;
    created: number;
    updated: number;
    unchanged: number;
    skipped: number;
    tracksAdded: number;
    tracksMatched: number;
    tracksUnmatched: number;
  };
  unmatchedSongs: Array<{ title: string; artist: string; album: string }>;
}

function uploadId(): string {
  const random = typeof crypto !== "undefined" && "randomUUID" in crypto
    ? crypto.randomUUID()
    : `${Date.now()}-${Math.random().toString(36).slice(2)}`;
  return random.replace(/[^a-zA-Z0-9_-]/g, "").slice(0, 40);
}

export function MediaMonkeyImport({ onClose }: { onClose: () => void }) {
  const queryClient = useQueryClient();
  const toast = useToast();
  const [file, setFile] = useState<File | null>(null);
  const [importRatings, setImportRatings] = useState(true);
  const [importPlaylists, setImportPlaylists] = useState(true);
  const [busy, setBusy] = useState(false);
  const [progress, setProgress] = useState<number | null>(null);
  const [result, setResult] = useState<ImportResult | null>(null);

  const submit = async () => {
    if (!file || busy) return;
    if (file.size > 512 * 1024 * 1024) {
      toast("error", "MediaMonkey database exceeds the 512 MB limit");
      return;
    }
    setBusy(true);
    setResult(null);
    setProgress(0);
    const token = uploadId();
    const chunkSize = 16 * 1024 * 1024;
    const total = Math.max(1, Math.ceil(file.size / chunkSize));
    try {
      for (let index = 0; index < total; index++) {
        const start = index * chunkSize;
        const blob = file.slice(start, Math.min(file.size, start + chunkSize));
        await apiUpload(`/music/import/media-monkey/chunks/${token}?index=${index}&total=${total}`, blob, (loaded) => {
          setProgress(file.size ? Math.min(1, (start + loaded) / file.size) : 0);
        });
      }
      const imported = await api<ImportResult>("/music/import/media-monkey", {
        method: "POST",
        body: { uploadId: token, importRatings, importPlaylists },
      });
      setResult(imported);
      void queryClient.invalidateQueries({ queryKey: ["music"] });
      toast("ok", "MediaMonkey data imported");
    } catch (error) {
      await api(`/music/import/media-monkey/chunks/${token}`, { method: "DELETE" }).catch(() => undefined);
      toast("error", error instanceof Error ? error.message : String(error));
    } finally {
      setBusy(false);
      setProgress(null);
    }
  };

  return (
    <Modal
      title="Import from MediaMonkey"
      onClose={busy ? () => undefined : onClose}
      footer={
        <>
          <button className="btn" disabled={busy} onClick={onClose}>{result ? "Done" : "Cancel"}</button>
          <button className="btn primary" disabled={!file || busy} onClick={() => void submit()}>
            {busy ? progress !== null ? `Importing… ${Math.round(progress * 100)}%` : "Importing…" : "Import MM.db"}
          </button>
        </>
      }
    >
      <div className="field">
        <label htmlFor="mmdb-file">MediaMonkey database (MM.db)</label>
        <input
          id="mmdb-file"
          className="input"
          type="file"
          accept=".db,.sqlite,.sqlite3"
          disabled={busy}
          onChange={(event) => {
            setFile(event.target.files?.[0] ?? null);
            setResult(null);
          }}
        />
        <span className="hint">
          SQLite MediaMonkey 5 database. Whydah matches tracks by file path and title/artist/album; unmatched tracks are skipped and reported.
        </span>
      </div>
      <div className="col" style={{ gap: 8, marginBottom: 14 }}>
        <label className="checkbox">
          <input type="checkbox" checked={importRatings} disabled={busy} onChange={(event) => setImportRatings(event.target.checked)} />
          Import track ratings (0–5 stars, half-star precision)
        </label>
        <label className="checkbox">
          <input type="checkbox" checked={importPlaylists} disabled={busy} onChange={(event) => setImportPlaylists(event.target.checked)} />
          Import playlists (merge into existing playlists by name)
        </label>
      </div>
      {busy && (
        <div className="mm-import-progress">
          {progress !== null ? `${Math.round(progress * 100)}% uploaded` : "Reading MediaMonkey database…"}
        </div>
      )}
      {result && (
        <div className="mm-import-result">
          <div className="eyebrow">Import complete</div>
          <dl className="kv">
            <dt>Songs matched</dt>
            <dd>{result.songs.matched} of {result.songs.total}{result.songs.unmatched ? ` (${result.songs.unmatched} unmatched)` : ""}</dd>
            <dt>Ratings</dt>
            <dd>{result.ratings.imported} updated{result.ratings.unchanged ? `, ${result.ratings.unchanged} unchanged` : ""}{result.ratings.unmatched ? `, ${result.ratings.unmatched} unmatched` : ""}</dd>
            <dt>Playlists</dt>
            <dd>
              {result.playlists.created} created, {result.playlists.updated} updated, {result.playlists.unchanged} unchanged
              {result.playlists.skipped ? `, ${result.playlists.skipped} skipped` : ""}
              {result.playlists.tracksAdded ? ` · ${result.playlists.tracksAdded} tracks added` : ""}
            </dd>
            {result.playlists.tracksUnmatched > 0 && (
              <>
                <dt>Playlist tracks</dt>
                <dd>{result.playlists.tracksMatched} matched, {result.playlists.tracksUnmatched} unmatched</dd>
              </>
            )}
          </dl>
          {result.unmatchedSongs.length > 0 && (
            <details className="mm-unmatched-songs">
              <summary>Unmatched songs sample ({result.songs.unmatched})</summary>
              <ul>
                {result.unmatchedSongs.map((song, index) => (
                  <li key={`${song.title}-${index}`}>{song.artist || "Unknown artist"} — {song.title}{song.album ? ` (${song.album})` : ""}</li>
                ))}
              </ul>
            </details>
          )}
        </div>
      )}
    </Modal>
  );
}
