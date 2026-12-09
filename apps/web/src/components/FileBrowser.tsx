import { useMemo, useState } from "react";
import { useApi } from "../api.js";
import { IconFolder } from "./icons.js";
import { Empty, Loading, Modal } from "./ui.js";

interface BrowseEntry {
  name: string;
  path: string;
  type: "dir" | "file";
}
interface BrowseResponse {
  path: string;
  parent: string | null;
  entries: BrowseEntry[];
}

export function FileBrowserModal({
  startPath,
  mode,
  onSelect,
  onClose,
}: {
  startPath?: string;
  mode: "file" | "folder" | "any";
  onSelect: (path: string) => void;
  onClose: () => void;
}) {
  const [path, setPath] = useState(startPath && startPath.startsWith("/") ? startPath : "/storage");
  const browse = useApi<BrowseResponse>(["files-browse", path], `/files/browse?path=${encodeURIComponent(path)}`);
  const crumbs = useMemo(() => {
    const parts = path.split("/").filter(Boolean);
    const all = [{ label: "/", path: "/" }];
    let current = "";
    for (const part of parts) {
      current += `/${part}`;
      all.push({ label: part, path: current });
    }
    return all;
  }, [path]);

  return (
    <Modal
      title="Browse server files"
      wide
      onClose={onClose}
      footer={
        <>
          <button className="btn" onClick={onClose}>Cancel</button>
          {mode !== "file" && (
            <button className="btn primary" onClick={() => onSelect(path)}>Select this folder</button>
          )}
        </>
      }
    >
      <div className="row" style={{ gap: 6, flexWrap: "wrap", marginBottom: 10, alignItems: "center" }}>
        {browse.data?.parent && (
          <button className="btn sm" onClick={() => setPath(browse.data!.parent!)}>↑ Up</button>
        )}
        <div className="small dim truncate" style={{ flex: 1, minWidth: 200 }} title={path}>
          {crumbs.map((crumb, index) => (
            <span key={crumb.path}>
              {index > 0 && <span className="dim"> / </span>}
              <button
                className="btn ghost sm"
                style={{ padding: "0 4px", height: 22 }}
                onClick={() => setPath(crumb.path)}
              >
                {crumb.label}
              </button>
            </span>
          ))}
        </div>
      </div>
      {browse.isLoading ? (
        <Loading rows={5} />
      ) : !browse.data ? (
        <Empty title="Cannot open folder">{(browse.error as Error)?.message ?? "Unreadable path"}</Empty>
      ) : browse.data.entries.length === 0 ? (
        <Empty title="Folder is empty">There are no files or subfolders here.</Empty>
      ) : (
        <div className="file-browser-list">
          {browse.data.entries.map((entry) => (
            <button
              key={entry.path}
              className="file-browser-row"
              onClick={() => {
                if (entry.type === "dir") setPath(entry.path);
                else if (mode !== "folder") onSelect(entry.path);
              }}
            >
              {entry.type === "dir" ? <IconFolder size={14} /> : <span className="file-browser-file-dot" />}
              <span className="truncate" style={{ flex: 1 }}>{entry.name}</span>
              <span className="small dim">{entry.type === "dir" ? "folder" : "file"}</span>
            </button>
          ))}
        </div>
      )}
    </Modal>
  );
}

/** Text input with a server-side folder/file picker. */
export function PathInput({
  value,
  onChange,
  placeholder,
  mode = "any",
}: {
  value: string;
  onChange: (value: string) => void;
  placeholder?: string;
  mode?: "file" | "folder" | "any";
}) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <div className="row" style={{ gap: 8 }}>
        <input className="input" style={{ flex: 1 }} value={value} placeholder={placeholder} onChange={(e) => onChange(e.target.value)} />
        <button className="btn" type="button" onClick={() => setOpen(true)}><IconFolder size={14} /> Browse…</button>
      </div>
      {open && (
        <FileBrowserModal
          startPath={value}
          mode={mode}
          onSelect={(path) => { onChange(path); setOpen(false); }}
          onClose={() => setOpen(false)}
        />
      )}
    </>
  );
}
