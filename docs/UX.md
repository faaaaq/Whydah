# Whydah — UI/UX Direction (deliverable 7)

## Feel

A serious, desktop-class management console rendered in the browser. Reference points are *Arr apps functionally, but the visual language is closer to a professional ops tool (Linear/Reeder density, not SaaS marketing). Dense where information matters, quiet where it doesn't.

## Visual principles

* **Dark-first, light fully supported.** Dark base is a desaturated slate (#0e1116 surface stack), light base is warm-neutral paper. Both use the same tokens.
* **One accent.** A restrained teal/cyan (`#2dd4bf`-family) for primary actions, focus rings, and selection. Semantic colors (amber = warning, red = error, green = healthy) are separate and never used decoratively.
* **Sharp-ish geometry.** 6 px radii on controls, 8 px on panels. No pill-shaped everything, no floating glass cards, no gradient washes. Borders + tonal surface steps create depth.
* **Typography.** Inter (bundled or system fallback) for UI; tabular numerals for all metrics; monospace for hashes, paths, and release names. A clear 7-step type scale (12–28 px) tuned for readability.
* **Information density.** Lists default to comfortable 40 px rows with a compact 32 px option. Poster grids at fixed 2:3 aspect with metadata revealed on hover/focus (keyboard accessible).
* **Motion.** 120–160 ms ease-out on hover/focus and panel transitions only. No entrance animations, no bouncing.
* **Status without noise.** Quality/resolution/HDR/audio shown as small monochrome badges with a single semantic dot, not rainbow chips.
* **Explainability surfaces.** Evaluation results always render as a reasons list (✓/✗ per rule with a one-line human explanation) rather than a bare score.

## Layout

```
┌───────────────────────────────────────────────────────────────────┐
│ topbar:  Whydah  |  ⌘K global search  |  VPN ● | Jobs 3 | ⚙ user │
├──────────────┬────────────────────────────────────────────────────┤
│ sidebar      │  content: page header (title, primary action,      │
│  Dashboard   │  filters) + body                                  │
│  Movies      │                                                    │
│  Series      │                                                    │
│  Anime       │                                                    │
│  Discover    │                                                    │
│  ──────────  │                                                    │
│  Activity    │                                                    │
│  Announce    │                                                    │
│  ──────────  │                                                    │
│  Indexers    │                                                    │
│  Torrents    │                                                    │
│  Usenet      │                                                    │
│  ──────────  │                                                    │
│  Settings    │                                                    │
└──────────────┴────────────────────────────────────────────────────┘
```

Sidebar is collapsible (icon-only) and sectioned; extra modules register into a nav manifest so new modules appear without touching shell code.

## Key screens

1. **Dashboard** — grid of configurable widgets (drag to reorder, hide, resize): active downloads with speed sparkline, VPN status (verified/degraded/unprotected), job activity, missing media, calendar strip, storage usage by library, recent activity feed. Widgets read from real endpoints.
2. **Library (Movies/Series/Anime)** — filter bar (monitored, missing, quality, tag, root folder), poster/list/compact toggle, bulk select with bulk actions (monitor, profile, search, delete-files confirm). Item detail: hero with artwork, version/edition panel (present vs missing per version), files with analysis summary and "analyze" action, history, releases.
3. **Releases & decision debugger** — sortable release table; selecting a release opens the reason breakdown (every rule, pass/fail, score delta, audio-policy evidence with confidence). "Simulate" runs a profile against historical releases without grabbing.
4. **Activity** — unified feed with filters (grabbed, imported, upgraded, failed, blocklisted) and a per-item trace: discovered at → indexer → matched why → client → completed → imported → path.
5. **Announcements** — sources list, filter builder (nested AND/OR groups, inline preview against the last N releases), live feed with match score and rejection reason, simulation toggle.
6. **Torrents** — table (name, size, progress, ↓/↑, ratio, ETA, state, category, applicable seeding policy), bulk actions, detail drawer with files/peers/trackers/logs, add-torrent dialog.
7. **Usenet** — queue + history tabs, server health, category rules, speed schedule.
8. **Settings** — one page with a left sub-nav: General, Media Management (naming presets with live preview), Quality, Indexers, Download Clients, VPN, Notifications, Metadata, Automation, Jobs, Users, System (health, logs, backups, audit).
9. **Discover** — trending/upcoming, search results with add-to-library, list imports.

## Accessibility & shortcuts

Full keyboard operation, visible focus rings, `⌘K`/`Ctrl+K` command palette (navigate, search, actions), `g m` / `g s` / `g a` jump shortcuts, `/` to focus filter, `?` for shortcuts. WCAG AA contrast in both themes; reduced-motion respected.

## Design tokens (implemented in `apps/web/src/styles/tokens.css`)

Spacing 4 px scale · radii 4/6/8 · type scale 12/13/14/15/17/22/28 (raised in 2026-12-09 for legibility) · shadows two levels · z-index scale · semantic color roles (`--surface-0..3`, `--border`, `--text-1..3`, `--accent`, `--ok`, `--warn`, `--danger`).
