import { useEffect, useMemo, useState, type ReactNode } from "react";
import { api, useApi, type ActivityFeed, type VpnStatus } from "../api.js";
import { navigate, type Route } from "../App.js";
import { useLibraryKinds, useModuleEnabled, useModules, type LibraryKindDescriptor, type ModuleId } from "../modules.js";
import {
  IconActivity,
  IconBroadcast,
  IconCalendar,
  IconCloudDownload,
  IconCompass,
  IconDashboard,
  IconDownload,
  IconFolder,
  IconMoon,
  IconMovie,
  IconSearch,
  IconServer,
  IconSettings,
  IconSparkles,
  IconSubtitles,
  IconSun,
  IconTv,
  IconZap,
} from "./icons.js";
import { ActivityCenter } from "./ActivityCenter.js";
import { Modal, useDebounced } from "./ui.js";

interface NavEntry {
  label: string;
  path: string;
  icon: ReactNode;
  match: (r: Route) => boolean;
  badge?: "jobs" | "vpn";
  module?: ModuleId;
  kind?: string;
  adminOnly?: boolean;
}

function kindIcon(kind: LibraryKindDescriptor): ReactNode {
  if (kind.id === "movie") return <IconMovie />;
  if (kind.id === "anime") return <IconSparkles />;
  return <IconTv />;
}

function filterNav(groups: { group: string | null; entries: NavEntry[] }[], scope: "full" | "limited" | "requests", canManage: boolean, enabledModules: Set<string>) {
  return groups.map((group) => ({
    ...group,
    entries: group.entries.filter((entry) => {
      if (entry.adminOnly && !canManage) return false;
      if (entry.module && !enabledModules.has(entry.module)) return false;
      if (scope === "full") return true;
      if (scope === "requests") return entry.path === "/discover" || entry.path === "/requests";
      return entry.path === "/calendar" || entry.path === "/collections" || entry.path === "/discover" || entry.path === "/requests" || entry.kind !== undefined;
    }),
  })).filter((group) => group.entries.length > 0);
}

function navGroups(kinds: LibraryKindDescriptor[]): { group: string | null; entries: NavEntry[] }[] {
  return [
    {
      group: null,
      entries: [
        { label: "Dashboard", path: "/", icon: <IconDashboard />, match: (r) => r.name === "dashboard" },
        { label: "Calendar", path: "/calendar", icon: <IconCalendar />, match: (r) => r.name === "calendar" },
        { label: "Collections", path: "/collections", icon: <IconFolder />, match: (r) => r.name === "collections" },
        ...kinds.map((kind) => ({
          label: kind.label,
          path: `/${kind.route}`,
          icon: kindIcon(kind),
          module: kind.module,
          kind: kind.id,
          match: (r: Route) =>
            (r.name === "library" || r.name === "item") && r.kind === kind.id,
        })),
        { label: "Discover", path: "/discover", icon: <IconCompass />, match: (r) => r.name === "discover" },
        { label: "Requests", path: "/requests", icon: <IconBroadcast />, match: (r) => r.name === "requests", module: "requests" },
      ],
    },
    {
      group: "Acquisition",
      entries: [
        { label: "Activity", path: "/activity", icon: <IconActivity />, match: (r) => r.name === "activity" },
        { label: "Playback", path: "/playback", icon: <IconActivity />, match: (r) => r.name === "playback", adminOnly: true, module: "playback" },
        { label: "Announcements", path: "/announcements", icon: <IconBroadcast />, match: (r) => r.name === "announcements" },
        { label: "Indexers", path: "/indexers", icon: <IconServer />, match: (r) => r.name === "indexers" },
        { label: "Subtitles", path: "/subtitles", icon: <IconSubtitles />, match: (r) => r.name === "subtitles", module: "subtitles" },
      ],
    },
    {
      group: "Clients",
      entries: [
        { label: "Torrents", path: "/torrents", icon: <IconDownload />, match: (r) => r.name === "torrents" },
        { label: "Usenet", path: "/usenet", icon: <IconCloudDownload />, match: (r) => r.name === "usenet" },
      ],
    },
    {
      group: "System",
      entries: [
        { label: "Jobs", path: "/jobs", icon: <IconZap />, match: (r) => r.name === "jobs", badge: "jobs" },
        { label: "Settings", path: "/settings", icon: <IconSettings />, match: (r) => r.name === "settings" },
      ],
    },
  ];
}

export function Shell({
  route,
  user,
  onLogout,
  children,
}: {
  route: Route;
  user: { id: string; username: string; role: string; accessScope?: "full" | "limited" | "requests" };
  onLogout: () => void;
  children: ReactNode;
}) {
  const [collapsed, setCollapsed] = useState(() => localStorage.getItem("whydah-nav-collapsed") === "1");
  const [theme, setTheme] = useState(() => localStorage.getItem("whydah-theme") ?? "dark");
  const [paletteOpen, setPaletteOpen] = useState(false);
  const kinds = useLibraryKinds();
  const modulesState = useModules();
  const enabledModules = useMemo(
    () => new Set(modulesState.modules.filter((module) => module.enabled).map((module) => module.id)),
    [modulesState],
  );
  const vpnEnabled = useModuleEnabled("vpn");
  const canManage = user.role === "admin";
  const scope = user.accessScope ?? (user.role === "admin" ? "full" : "limited");
  const NAV = useMemo(() => filterNav(navGroups(kinds), scope, canManage, enabledModules), [kinds, scope, canManage, enabledModules]);
  const activity = useApi<ActivityFeed>(["activity-feed"], canManage ? "/system/activity-feed" : null, { refetchInterval: 4000 });
  const vpn = useApi<VpnStatus>(["vpn-status"], canManage ? "/vpn/status" : null, { refetchInterval: 30_000, enabled: vpnEnabled });
  const health = useApi<{ alerts?: { severity: "fatal" | "warning"; message: string }[] }>(["system-health"], canManage ? "/system/health" : null, { refetchInterval: 60_000 });

  useEffect(() => {
    document.documentElement.dataset.theme = theme;
    localStorage.setItem("whydah-theme", theme);
  }, [theme]);

  useEffect(() => {
    localStorage.setItem("whydah-nav-collapsed", collapsed ? "1" : "0");
  }, [collapsed]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const target = e.target as HTMLElement;
      const typing = /INPUT|TEXTAREA|SELECT/.test(target.tagName) || target.isContentEditable;
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
        e.preventDefault();
        setPaletteOpen((v) => !v);
        return;
      }
      if (typing) return;
      if (e.key === "/") {
        e.preventDefault();
        setPaletteOpen(true);
      }
      if (e.key === "?" ) {
        e.preventDefault();
        setPaletteOpen(true);
      }
      // g-prefixed jumps
      if (e.key === "g") {
        const available = new Set(NAV.flatMap((group) => group.entries.map((entry) => entry.path)));
        const handler = (ev: KeyboardEvent) => {
          const map: Record<string, string> = { d: "/", m: "/movies", s: "/series", a: "/anime", t: "/torrents", u: "/usenet", i: "/indexers", c: "/activity" };
          const path = map[ev.key];
          if (path && available.has(path)) navigate(path);
          window.removeEventListener("keydown", handler);
        };
        window.addEventListener("keydown", handler, { once: true });
        setTimeout(() => window.removeEventListener("keydown", handler), 1200);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [NAV]);

  const jobs = activity.data?.stats;
  const vpnTone = !vpn.data ? "idle" : vpn.data.state === "connected" ? (vpn.data.isolationVerified ? "ok" : "warn") : "danger";
  const vpnLabel = !vpn.data
    ? vpn.isError
      ? "VPN status unavailable"
      : "Checking VPN…"
    : vpn.data.state === "connected"
      ? vpn.data.isolationVerified
        ? "VPN protected"
        : "VPN unverified"
      : vpn.data.provider
        ? "VPN down"
        : "No VPN";

  return (
    <div className={`shell ${collapsed ? "collapsed" : ""}`}>
      <header className="topbar">
        <div className="brand">
          <svg className="brand-mark" viewBox="0 0 32 32" aria-hidden="true">
            <rect width="32" height="32" rx="7" fill="var(--surface-2)" />
            <path d="M16 5.2v15" stroke="var(--accent)" strokeWidth="1.8" strokeLinecap="round" />
            <path d="M17 8.2l6.8 10.1H17z" fill="var(--accent)" />
            <path d="M15 10.6L9.2 18.3H15z" fill="var(--accent)" opacity=".78" />
            <path d="M16 4.4l4.2 1.6L16 7.6z" fill="var(--accent)" />
            <path d="M5 20.2h22l-3.2 5.6H8.2z" fill="var(--accent-strong)" />
          </svg>
          {!collapsed && <span className="brand-name">Whydah</span>}
        </div>
        <button className="searchbox" style={{ border: "1px solid var(--border)" }} onClick={() => setPaletteOpen(true)}>
          <IconSearch size={14} />
          <span>Search or jump to…</span>
          <kbd>Ctrl K</kbd>
        </button>
        <div className="spacer" />
        {canManage && vpnEnabled && (
          <button className="btn ghost sm" onClick={() => navigate("/settings/vpn")} title={vpn.data?.publicIp ? `Exit IP ${vpn.data.publicIp}` : undefined}>
            <span className={`dot ${vpnTone}`} />
            {vpnLabel}
          </button>
        )}
        {canManage && <ActivityCenter feed={activity.data} />}
        <button className="btn ghost icon" onClick={() => setTheme(theme === "dark" ? "light" : "dark")} aria-label="Toggle theme" title="Toggle theme">
          {theme === "dark" ? <IconSun size={15} /> : <IconMoon size={15} />}
        </button>
        <button className="btn ghost icon" onClick={() => setCollapsed((v) => !v)} aria-label="Toggle navigation" title="Toggle navigation">
          <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round"><path d="M4 6h16M4 12h10M4 18h16" /></svg>
        </button>
        <div className="row" style={{ gap: 6 }}>
          <span className="small muted">{user.username}</span>
          <button className="btn sm" onClick={onLogout}>Sign out</button>
        </div>
      </header>
      <nav className="sidebar" aria-label="Main">
        {NAV.map((group, gi) => (
          <div key={gi} className={gi > 0 ? "nav-group" : undefined}>
            {group.group && !collapsed && <div className="nav-group-label">{group.group}</div>}
            {group.entries.map((entry) => {
              const active = entry.match(route);
              return (
                <button
                  key={entry.path}
                  className={`nav-item ${active ? "active" : ""}`}
                  onClick={() => navigate(entry.path)}
                  title={collapsed ? entry.label : undefined}
                  aria-current={active ? "page" : undefined}
                >
                  {entry.icon}
                  {!collapsed && <span>{entry.label}</span>}
                  {!collapsed && entry.badge === "jobs" && jobs && (jobs.queued + jobs.running > 0 || jobs.failed > 0) && (
                    <span className={`nav-badge ${jobs.failed ? "danger" : ""}`}>{jobs.queued + jobs.running || jobs.failed}</span>
                  )}
                </button>
              );
            })}
          </div>
        ))}
      </nav>
      <main className="main">
        {canManage && (health.data?.alerts ?? []).map((alert, index) => (
          <div key={`${alert.severity}-${index}`} className={`health-alert ${alert.severity}`} role="alert">
            <span className="health-alert-dot" />
            <span>{alert.message}</span>
          </div>
        ))}
        {children}
      </main>
      {paletteOpen && <CommandPalette onClose={() => setPaletteOpen(false)} scope={scope} canManage={canManage} />}
    </div>
  );
}

function CommandPalette({ onClose, scope, canManage }: { onClose: () => void; scope: "full" | "limited" | "requests"; canManage: boolean }) {
  const [query, setQuery] = useState("");
  const debounced = useDebounced(query, 200);
  const [active, setActive] = useState(0);
  const kinds = useLibraryKinds();
  const modulesState = useModules();
  const enabledModules = useMemo(
    () => new Set(modulesState.modules.filter((module) => module.enabled).map((module) => module.id)),
    [modulesState],
  );
  const vpnEnabled = useModuleEnabled("vpn");
  const NAV = useMemo(() => filterNav(navGroups(kinds), scope, canManage, enabledModules), [kinds, scope, canManage, enabledModules]);
  const library = useApi<{ items: { id: string; kind: string; title: string; year: number | null }[] }>(
    ["palette-search", debounced],
    scope !== "requests" && debounced.length >= 2 ? `/library?search=${encodeURIComponent(debounced)}&limit=8` : null,
  );
  const pages = useMemo(
    () => [
      ...NAV.flatMap((g) => g.entries.map((e) => ({ label: e.label, kind: "Page", run: () => navigate(e.path) }))),
      ...(canManage
        ? [
            { label: "Settings → Media Analysis", kind: "Page", run: () => navigate("/settings/media-analysis") },
            { label: "Settings → Quality Profiles", kind: "Page", run: () => navigate("/settings/quality") },
            { label: "Settings → Download Clients", kind: "Page", run: () => navigate("/settings/clients") },
            ...(vpnEnabled ? [{ label: "Settings → VPN", kind: "Page", run: () => navigate("/settings/vpn") }] : []),
            { label: "Settings → Modules", kind: "Page", run: () => navigate("/settings/modules") },
            { label: "Settings → Automation", kind: "Page", run: () => navigate("/settings/automation") },
            { label: "Settings → Notifications", kind: "Page", run: () => navigate("/settings/notifications") },
          ]
        : []),
    ],
    [NAV, canManage, vpnEnabled],
  );
  const enabledKinds = new Set<string>(kinds.map((kind) => kind.id));
  const kindById = new Map<string, LibraryKindDescriptor>(kinds.map((kind) => [kind.id, kind]));
  const results = [
    ...(library.data?.items ?? [])
      .filter((item) => enabledKinds.has(item.kind))
      .map((i) => {
        const kind = kindById.get(i.kind);
        return {
          label: `${i.title}${i.year ? ` (${i.year})` : ""}`,
          kind: kind?.singular ?? i.kind,
          run: () => navigate(`/${kind?.route ?? i.kind}/${i.id}`),
        };
      }),
    ...pages.filter((p) => !debounced || p.label.toLowerCase().includes(debounced.toLowerCase())),
  ];
  const shown = results.slice(0, 12);
  return (
    <div className="modal-backdrop" onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
      <div className="palette" role="dialog" aria-label="Command palette">
        <input
          autoFocus
          placeholder="Search library, pages and actions…"
          value={query}
          onChange={(e) => {
            setQuery(e.target.value);
            setActive(0);
          }}
          onKeyDown={(e) => {
            if (e.key === "Escape") onClose();
            if (e.key === "ArrowDown") setActive((a) => Math.min(shown.length - 1, a + 1));
            if (e.key === "ArrowUp") setActive((a) => Math.max(0, a - 1));
            if (e.key === "Enter" && shown[active]) {
              shown[active].run();
              onClose();
            }
          }}
        />
        <div className="palette-list">
          {shown.length === 0 && <div className="empty small">No matches</div>}
          {shown.map((r, i) => (
            <div
              key={`${r.kind}-${r.label}-${i}`}
              className={`palette-item ${i === active ? "active" : ""}`}
              onMouseEnter={() => setActive(i)}
              onClick={() => {
                r.run();
                onClose();
              }}
            >
              {r.label}
              <span className="kind">{r.kind}</span>
            </div>
          ))}
        </div>
        <div style={{ padding: "8px 16px", borderTop: "1px solid var(--border)" }} className="small dim">
          ↑↓ navigate · ↵ open · esc close
        </div>
      </div>
    </div>
  );
}

void Modal;
void api;
