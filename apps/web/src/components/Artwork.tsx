import { useMemo, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { api, apiUpload, useApi } from "../api.js";
import { Badge, Empty, Loading, Modal, useToast } from "./ui.js";

interface ArtworkOption {
  url: string;
  type: "poster" | "fanart" | string;
  language?: string;
  width?: number;
  height?: number;
}

interface ArtworkResponse {
  overrides: { kind: "poster" | "fanart"; url: string; updatedAt: number }[];
  options: ArtworkOption[];
}

export function ArtworkModal({ itemId, onClose }: { itemId: string; onClose: () => void }) {
  const toast = useToast();
  const queryClient = useQueryClient();
  const data = useApi<ArtworkResponse>(["artwork", itemId], `/library/${itemId}/artwork`);
  const [kind, setKind] = useState<"poster" | "fanart">("poster");
  const [url, setUrl] = useState("");
  const [busy, setBusy] = useState(false);
  const [overlay, setOverlay] = useState({ resolution: true, hdr: true, audio: true, codec: true, position: "top-right", size: "normal", rating: "none" });
  const fileRef = useRef<HTMLInputElement>(null);

  const options = useMemo(
    () => (data.data?.options ?? []).filter((option) => option.type === kind),
    [data.data?.options, kind],
  );
  const current = data.data?.overrides.find((override) => override.kind === kind);

  const refresh = () => {
    void queryClient.invalidateQueries({ queryKey: ["artwork", itemId] });
    void queryClient.invalidateQueries({ queryKey: ["item", itemId] });
    void queryClient.invalidateQueries({ queryKey: ["library"] });
  };

  const applyUrl = async (value: string) => {
    if (!value.trim()) return;
    setBusy(true);
    try {
      await api(`/library/${itemId}/artwork`, { method: "POST", body: { kind, url: value.trim() } });
      setUrl("");
      refresh();
      toast("ok", "Artwork updated");
    } catch (err) {
      toast("error", (err as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const upload = async (file: File) => {
    setBusy(true);
    try {
      await apiUpload(`/library/${itemId}/artwork/${kind}`, file);
      refresh();
      toast("ok", "Artwork uploaded");
    } catch (err) {
      toast("error", (err as Error).message);
    } finally {
      setBusy(false);
      if (fileRef.current) fileRef.current.value = "";
    }
  };

  const applyOverlay = async () => {
    setBusy(true);
    try {
      await api(`/library/${itemId}/artwork/overlay`, { method: "POST", body: overlay });
      refresh();
      toast("ok", "Poster overlays applied");
    } catch (err) {
      toast("error", (err as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const reset = async () => {
    setBusy(true);
    try {
      await api(`/library/${itemId}/artwork/${kind}`, { method: "DELETE" });
      refresh();
      toast("ok", "Artwork restored");
    } catch (err) {
      toast("error", (err as Error).message);
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal
      title="Artwork"
      onClose={onClose}
      wide
      footer={<><button className="btn" onClick={onClose}>Close</button>{current && <button className="btn danger" onClick={reset} disabled={busy}>Restore metadata artwork</button>}</>}
    >
      <div className="row" style={{ gap: 6, marginBottom: 12 }}>
        <button className={`btn sm ${kind === "poster" ? "primary" : ""}`} onClick={() => setKind("poster")}>Poster</button>
        <button className={`btn sm ${kind === "fanart" ? "primary" : ""}`} onClick={() => setKind("fanart")}>Background</button>
        <span className="small dim" style={{ marginLeft: 8 }}>
          {current ? "Custom artwork is active" : "Using metadata artwork"}
        </span>
      </div>
      {data.isLoading && <Loading rows={3} />}
      {data.isError && <Empty title="Artwork unavailable">{(data.error as Error).message}</Empty>}
      {data.data && (
        <>
          {options.length === 0 ? (
            <Empty title="No alternative artwork">Paste an image URL or upload a file below.</Empty>
          ) : (
            <div className="artwork-grid">
              {options.map((option) => (
                <button
                  key={option.url}
                  className={`artwork-option ${option.url === current?.url ? "active" : ""}`}
                  onClick={() => void applyUrl(option.url)}
                  disabled={busy}
                  title={option.url}
                >
                  <img src={option.url} alt="" loading="lazy" />
                  {option.language && <Badge>{option.language}</Badge>}
                </button>
              ))}
            </div>
          )}
          <div className="overlay-panel">
            <div className="row" style={{ justifyContent: "space-between", alignItems: "baseline" }}>
              <strong className="small">Poster overlays</strong>
              <button className="btn sm primary" onClick={applyOverlay} disabled={busy}>Apply overlays</button>
            </div>
            <div className="row" style={{ gap: 14, flexWrap: "wrap", marginTop: 6 }}>
              <label className="checkbox small"><input type="checkbox" checked={overlay.resolution} onChange={(e) => setOverlay({ ...overlay, resolution: e.target.checked })} />Resolution</label>
              <label className="checkbox small"><input type="checkbox" checked={overlay.hdr} onChange={(e) => setOverlay({ ...overlay, hdr: e.target.checked })} />HDR / DV</label>
              <label className="checkbox small"><input type="checkbox" checked={overlay.audio} onChange={(e) => setOverlay({ ...overlay, audio: e.target.checked })} />Audio</label>
              <label className="checkbox small"><input type="checkbox" checked={overlay.codec} onChange={(e) => setOverlay({ ...overlay, codec: e.target.checked })} />Video codec</label>
            </div>
            <div className="row" style={{ gap: 10, marginTop: 8 }}>
              <select className="select" style={{ width: 140 }} value={overlay.position} onChange={(e) => setOverlay({ ...overlay, position: e.target.value })}>
                <option value="top-right">Top right</option>
                <option value="top-left">Top left</option>
                <option value="bottom-right">Bottom right</option>
                <option value="bottom-left">Bottom left</option>
              </select>
              <select className="select" style={{ width: 110 }} value={overlay.size} onChange={(e) => setOverlay({ ...overlay, size: e.target.value })}>
                <option value="small">Small</option>
                <option value="normal">Normal</option>
                <option value="large">Large</option>
              </select>
              <select className="select" style={{ width: 160 }} value={overlay.rating} onChange={(e) => setOverlay({ ...overlay, rating: e.target.value })}>
                <option value="none">No rating badge</option>
                <option value="tmdb">TMDB rating</option>
                <option value="imdb">IMDb rating</option>
                <option value="rt">Rotten Tomatoes</option>
              </select>
            </div>
            <span className="hint">Badges are drawn on the current poster. Re-apply after changing artwork to avoid stacking.</span>
          </div>
          <div className="form-row" style={{ marginTop: 14 }}>
            <div className="field">
              <label>Image URL</label>
              <div className="row" style={{ gap: 6 }}>
                <input className="input" placeholder="https://…" value={url} onChange={(e) => setUrl(e.target.value)} />
                <button className="btn" disabled={!url.trim() || busy} onClick={() => void applyUrl(url)}>Apply</button>
              </div>
            </div>
            <div className="field">
              <label>Upload file</label>
              <input
                ref={fileRef}
                type="file"
                accept="image/jpeg,image/png,image/webp"
                className="input"
                onChange={(e) => {
                  const file = e.target.files?.[0];
                  if (file) void upload(file);
                }}
              />
              <span className="hint">JPEG, PNG or WebP. It is converted to JPEG and written beside the media as {kind === "poster" ? "poster.jpg" : "fanart.jpg"}.</span>
            </div>
          </div>
        </>
      )}
    </Modal>
  );
}
