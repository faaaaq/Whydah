import { useEffect, useMemo, useRef, useState } from "react";
import { api, useApi } from "../api.js";
import { navigate } from "../App.js";
import { useLibraryKinds, useModuleEnabled, useModules } from "../modules.js";
import { scopeFor, visibleNavigation, type AccessUser } from "../navigation.js";
import { highlight, paletteDestinations, recentDestinations, searchPalette, type PaletteItem, type PaletteMatch } from "../palette.js";
import { SETTINGS_SECTIONS } from "../settings-sections.js";
import { useDebounced, useToast } from "./ui.js";

export type PaletteAction = "password" | "help";

/** Dispatch to open the palette from anywhere, e.g. the "Page not found" page. */
export const OPEN_SEARCH_EVENT = "whydah:open-search";

interface PaletteSection {
  label: string;
  matches: PaletteMatch[];
}

/**
 * Search-and-jump: every page the account can open (navigation entries and
 * all Settings sections) matched by label, alias and fuzzy letters, plus the
 * library by title and a few actions.
 */
export function CommandPalette({ onClose, user, onAction }: { onClose: () => void; user: AccessUser; onAction: (action: PaletteAction) => void }) {
  const toast = useToast();
  const [query, setQuery] = useState("");
  const debounced = useDebounced(query, 200);
  const [active, setActive] = useState(0);
  const listRef = useRef<HTMLDivElement>(null);
  const kinds = useLibraryKinds();
  const modulesState = useModules();
  const playbackEnabled = useModuleEnabled("playback");
  const canManage = user.role === "admin";
  const scope = scopeFor(user);
  const [syncing, setSyncing] = useState(false);

  const destinations = useMemo(() => {
    const nav = visibleNavigation(kinds, user, modulesState);
    const canOpenSettings = nav.entries.some((entry) => entry.path === "/settings");
    const sections = canOpenSettings
      ? SETTINGS_SECTIONS.filter((section) => !section.module || modulesState.modules.some((module) => module.id === section.module && module.enabled))
      : [];
    return paletteDestinations(nav.entries, sections);
  }, [kinds, user, modulesState]);

  const actions = useMemo<PaletteItem[]>(() => [
    ...(canManage && playbackEnabled
      ? [{
          id: "action:sync-watched",
          label: "Sync watched state now",
          group: "Action",
          keywords: ["sync", "watched", "share plays", "plex", "emby", "jellyfin", "scrobble"],
          run: () => {
            void (async () => {
              setSyncing(true);
              try {
                await api("/config/media-servers/watched-sync", { method: "POST" });
                toast("ok", "Watched-state sync queued — see Jobs");
              } catch (err) {
                toast("error", (err as Error).message);
              } finally {
                setSyncing(false);
              }
            })();
          },
        }]
      : []),
    { id: "action:password", label: "Change password", group: "Action", keywords: ["password", "account", "security", "sign in", "login"], run: () => onAction("password") },
    { id: "action:shortcuts", label: "Keyboard shortcuts", group: "Action", keywords: ["keyboard", "shortcuts", "help", "keys", "chords"], run: () => onAction("help") },
  ], [canManage, playbackEnabled, onAction, toast]);

  const library = useApi<{ items: { id: string; kind: string; title: string; year: number | null }[] }>(
    ["palette-search", debounced],
    scope !== "requests" && debounced.trim().length >= 2 ? `/library?search=${encodeURIComponent(debounced.trim())}&limit=8` : null,
  );

  const emptyQuery = debounced.trim().length === 0;
  const sections = useMemo<PaletteSection[]>(() => {
    const recent: PaletteMatch[] = emptyQuery
      ? recentDestinations().flatMap((entry) => {
          const item = destinations.find((candidate) => candidate.path === entry.path);
          return item ? [{ item, score: 0, indices: [] }] : [];
        })
      : [];
    const recentIds = new Set(recent.map((match) => match.item.id));
    const libraryMatches: PaletteMatch[] = (library.data?.items ?? []).slice(0, 6).flatMap((item) => {
      const kind = kinds.find((candidate) => candidate.id === item.kind);
      if (!kind) return [];
      const title = `${item.title}${item.year ? ` (${item.year})` : ""}`;
      return [{ item: { id: `library:${item.id}`, label: title, group: kind.singular, keywords: [], path: `/${kind.route}/${item.id}` }, score: 0, indices: [] }];
    });
    const pages = searchPalette(destinations.filter((item) => !recentIds.has(item.id)), debounced, Math.max(4, 14 - recent.length - libraryMatches.length));
    const acts = searchPalette(actions, debounced, 3);
    return [
      recent.length ? { label: "Recent", matches: recent } : null,
      libraryMatches.length ? { label: "Library", matches: libraryMatches } : null,
      pages.length ? { label: "Pages", matches: pages } : null,
      acts.length ? { label: "Actions", matches: acts } : null,
    ].filter((section): section is PaletteSection => section !== null);
  }, [destinations, actions, library.data, debounced, emptyQuery, kinds]);

  const rows = sections.flatMap((section) => section.matches.map((match) => ({ label: section.label, match })));
  const activeIndex = Math.min(active, Math.max(0, rows.length - 1));

  useEffect(() => {
    setActive(0);
  }, [debounced]);

  useEffect(() => {
    listRef.current?.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: "nearest" });
  }, [activeIndex]);

  const choose = (match: PaletteMatch) => {
    onClose();
    if (match.item.run) match.item.run();
    else if (match.item.path) navigate(match.item.path);
  };

  return (
    <div className="modal-backdrop" onMouseDown={(event) => event.target === event.currentTarget && onClose()}>
      <div className="palette" role="dialog" aria-modal="true" aria-label="Command palette">
        <input
          autoFocus
          aria-label="Search library, pages and actions"
          placeholder="Search library, pages and actions…"
          value={query}
          onChange={(event) => setQuery(event.target.value)}
          onKeyDown={(event) => {
            if (event.key === "Escape") onClose();
            if (event.key === "ArrowDown") {
              event.preventDefault();
              setActive((value) => Math.min(rows.length - 1, value + 1));
            }
            if (event.key === "ArrowUp") {
              event.preventDefault();
              setActive((value) => Math.max(0, value - 1));
            }
            if (event.key === "Enter" && rows[activeIndex]) {
              event.preventDefault();
              choose(rows[activeIndex].match);
            }
          }}
        />
        <div className="palette-list" role="listbox" aria-label="Results" ref={listRef}>
          {rows.length === 0 && (
            <div className="empty small">
              {emptyQuery ? "Nothing to show yet" : `No matches for “${debounced.trim()}”. Try fewer words or a different spelling.`}
            </div>
          )}
          {sections.map((section) => (
            <div key={section.label} className="palette-section">
              <div className="palette-section-title">{section.label}</div>
              {section.matches.map((match) => {
                const index = rows.findIndex((row) => row.match === match);
                const keyword = match.keyword && !match.item.label.toLowerCase().includes(match.keyword.toLowerCase()) ? match.keyword : undefined;
                return (
                  <div
                    key={match.item.id}
                    role="option"
                    aria-selected={index === activeIndex}
                    className={`palette-item ${index === activeIndex ? "active" : ""}`}
                    onMouseEnter={() => setActive(index)}
                    onClick={() => choose(match)}
                  >
                    <span className="palette-item-label">
                      {highlight(match.item.label, match.indices).map((run, runIndex) =>
                        run.hit ? <mark key={runIndex}>{run.text}</mark> : <span key={runIndex}>{run.text}</span>,
                      )}
                    </span>
                    <span className="kind">{match.item.group}{keyword ? ` · ${keyword}` : ""}</span>
                  </div>
                );
              })}
            </div>
          ))}
        </div>
        <div className="palette-footer small dim">
          <span><kbd>↑</kbd><kbd>↓</kbd> move · <kbd>↵</kbd> open · <kbd>esc</kbd> close</span>
          <button className="link-button" onClick={() => { onClose(); onAction("help"); }}>Shortcuts</button>
        </div>
      </div>
    </div>
  );
}
