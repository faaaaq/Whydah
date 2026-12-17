import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useApi, type ActivityFeed, type VpnStatus } from "../api.js";
import { navigate } from "../App.js";
import { useLibraryKinds, useModuleEnabled, useModules, type LibraryKindDescriptor } from "../modules.js";
import {
  activeSection,
  entryActive,
  scopeFor,
  visibleNavigation,
  type AccessUser,
  type NavEntry,
  type NavSection,
  type Route,
} from "../navigation.js";
import {
  IconActivity,
  IconBroadcast,
  IconCalendar,
  IconChevron,
  IconCloudDownload,
  IconCompass,
  IconDashboard,
  IconDisc,
  IconDownload,
  IconFolder,
  IconGrid,
  IconMoon,
  IconMovie,
  IconMusic,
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

function BrandMark() {
  return (
    <svg className="brand-mark" viewBox="0 0 32 32" aria-hidden="true">
      <rect width="32" height="32" rx="7" fill="var(--surface-2)" />
      <path d="M16 5.2v15" stroke="var(--accent)" strokeWidth="1.8" strokeLinecap="round" />
      <path d="M17 8.2l6.8 10.1H17z" fill="var(--accent)" />
      <path d="M15 10.6L9.2 18.3H15z" fill="var(--accent)" opacity=".78" />
      <path d="M16 4.4l4.2 1.6L16 7.6z" fill="var(--accent)" />
      <path d="M5 20.2h22l-3.2 5.6H8.2z" fill="var(--accent-strong)" />
    </svg>
  );
}

function navIcon(entry: NavEntry): ReactNode {
  if (entry.section === "today") return <IconDashboard />;
  if (entry.section === "calendar") return <IconCalendar />;
  if (entry.section === "discover") return <IconCompass />;
  if (entry.section === "requests") return <IconBroadcast />;
  if (entry.section === "music") {
    if (entry.path === "/music/player") return <IconDisc />;
    if (entry.path === "/music/discover") return <IconCompass />;
    if (entry.path === "/music/import") return <IconFolder />;
    if (entry.path === "/music/wanted") return <IconSparkles />;
    if (entry.path === "/music/organize") return <IconSettings />;
    if (entry.path === "/music/server") return <IconServer />;
    return <IconMusic />;
  }
  if (entry.kind === "movie") return <IconMovie />;
  if (entry.kind === "anime") return <IconSparkles />;
  if (entry.kind === "series") return <IconTv />;
  if (entry.path === "/collections") return <IconFolder />;
  if (entry.path === "/settings") return <IconSettings />;
  if (entry.path === "/jobs") return <IconZap />;
  if (entry.path === "/playback" || entry.path === "/activity") return <IconActivity />;
  if (entry.path === "/announcements") return <IconBroadcast />;
  if (entry.path === "/indexers" || entry.path === "/music/server") return <IconServer />;
  if (entry.path === "/subtitles") return <IconSubtitles />;
  if (entry.path === "/torrents") return <IconDownload />;
  if (entry.path === "/usenet") return <IconCloudDownload />;
  return <IconCompass />;
}

const SECTION_LABEL: Partial<Record<NavSection, string>> = {
  library: "Browse library",
  music: "Music catalog",
  manage: "Operations",
};

export function Shell({
  route,
  user,
  onLogout,
  children,
}: {
  route: Route;
  user: AccessUser & { id: string; username: string };
  onLogout: () => void;
  children: ReactNode;
}) {
  const [theme, setTheme] = useState(() => localStorage.getItem("whydah-theme") ?? "dark");
  const [paletteOpen, setPaletteOpen] = useState(false);
  const [accountOpen, setAccountOpen] = useState(false);
  const [moreOpen, setMoreOpen] = useState(false);
  const accountRef = useRef<HTMLDivElement>(null);
  const kinds = useLibraryKinds();
  const modulesState = useModules();
  const canManage = user.role === "admin";
  const scope = scopeFor(user);
  const NAV = useMemo(() => visibleNavigation(kinds, user, modulesState), [kinds, user, modulesState]);
  const section = activeSection(route);
  const contextEntries = NAV.entries.filter((entry) => entry.section === section);
  const showContext = Boolean(SECTION_LABEL[section]) && contextEntries.length > 0;
  const vpnEnabled = useModuleEnabled("vpn");
  const activity = useApi<ActivityFeed>(["activity-feed"], canManage ? "/system/activity-feed" : null, { refetchInterval: 4000 });
  const vpn = useApi<VpnStatus>(["vpn-status"], canManage ? "/vpn/status" : null, { refetchInterval: 30_000, enabled: vpnEnabled });
  const health = useApi<{ alerts?: { severity: "fatal" | "warning"; message: string }[] }>(["system-health"], canManage ? "/system/health" : null, { refetchInterval: 60_000 });

  useEffect(() => {
    document.documentElement.dataset.theme = theme;
    localStorage.setItem("whydah-theme", theme);
  }, [theme]);

  useEffect(() => {
    setAccountOpen(false);
    setMoreOpen(false);
  }, [route]);

  useEffect(() => {
    if (!accountOpen) return;
    const onPointer = (event: PointerEvent) => {
      if (!accountRef.current?.contains(event.target as Node)) setAccountOpen(false);
    };
    const onKey = (event: KeyboardEvent) => {
      if (event.key === "Escape") setAccountOpen(false);
    };
    document.addEventListener("pointerdown", onPointer);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("pointerdown", onPointer);
      document.removeEventListener("keydown", onKey);
    };
  }, [accountOpen]);

  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      const target = event.target as HTMLElement;
      const typing = /INPUT|TEXTAREA|SELECT/.test(target.tagName) || target.isContentEditable;
      if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "k") {
        event.preventDefault();
        setPaletteOpen((value) => !value);
        return;
      }
      if (typing) return;
      if (event.key === "/" || event.key === "?") {
        event.preventDefault();
        setPaletteOpen(true);
      }
      if (event.key === "g") {
        const available = new Set(NAV.entries.map((entry) => entry.path));
        const handler = (next: KeyboardEvent) => {
          const map: Record<string, string> = { d: "/", m: "/movies", s: "/series", a: "/anime", t: "/torrents", u: "/usenet", i: "/indexers", c: "/activity" };
          const path = map[next.key];
          if (path && available.has(path)) navigate(path);
          window.removeEventListener("keydown", handler);
        };
        window.addEventListener("keydown", handler, { once: true });
        setTimeout(() => window.removeEventListener("keydown", handler), 1200);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [NAV.entries]);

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

  const openPath = (path: string) => {
    navigate(path);
    setAccountOpen(false);
    setMoreOpen(false);
  };
  const homePath = NAV.primary[0]?.path ?? "/discover";
  const mobilePreferred: NavSection[] = ["today", "library", "discover", "requests", "music", "calendar", "manage"];
  const mobileEntries = mobilePreferred
    .map((id) => NAV.primary.find((entry) => entry.section === id))
    .filter((entry): entry is NavEntry => Boolean(entry))
    .slice(0, 3);
  const mobileMoreActive = !mobileEntries.some((entry) => entry.section === section);
  const mobileGroups = [
    { label: "Browse", entries: NAV.entries.filter((entry) => ["today", "calendar", "discover", "requests"].includes(entry.section)) },
    { label: "Library", entries: NAV.entries.filter((entry) => entry.section === "library") },
    { label: "Music", entries: NAV.entries.filter((entry) => entry.section === "music") },
    { label: "Operations", entries: NAV.entries.filter((entry) => entry.section === "manage") },
  ].filter((group) => group.entries.length > 0);

  return (
    <div className="shell">
      <header className="masthead">
        <div className="masthead-main">
          <button className="brand" onClick={() => openPath(homePath)} aria-label="Whydah home">
            <BrandMark />
            <span className="brand-name">Whydah</span>
          </button>
          <nav className="primary-nav" aria-label="Primary">
            {NAV.primary.map((entry) => (
              <button
                key={entry.section}
                className={`nav-link ${section === entry.section ? "active" : ""}`}
                onClick={() => openPath(entry.path)}
                aria-current={section === entry.section ? "page" : undefined}
              >
                {navIcon(entry)}
                <span>{entry.label}</span>
              </button>
            ))}
          </nav>
          <div className="masthead-actions">
            <button className="search-trigger" onClick={() => setPaletteOpen(true)} aria-label="Search or jump to">
              <IconSearch size={17} />
              <span className="search-trigger-label">Search</span>
              <kbd>Ctrl K</kbd>
            </button>
            {canManage && vpnEnabled && (
              <button className="btn ghost sm vpn-status" onClick={() => openPath("/settings/vpn")} title={vpn.data?.publicIp ? `Exit IP ${vpn.data.publicIp}` : undefined}>
                <span className={`dot ${vpnTone}`} />
                {vpnLabel}
              </button>
            )}
            {canManage && <ActivityCenter feed={activity.data} />}
            <button className="btn ghost icon theme-toggle" onClick={() => setTheme(theme === "dark" ? "light" : "dark")} aria-label="Toggle theme" title="Toggle theme">
              {theme === "dark" ? <IconSun size={17} /> : <IconMoon size={17} />}
            </button>
            <div className="account-wrap" ref={accountRef}>
              <button className="account-trigger" onClick={() => setAccountOpen((value) => !value)} aria-expanded={accountOpen} aria-haspopup="menu">
                <span className="account-avatar" aria-hidden="true">{user.username.slice(0, 1).toUpperCase()}</span>
                <span className="account-name">{user.username}</span>
                <IconChevron size={13} />
              </button>
              {accountOpen && (
                <div className="account-menu" role="menu">
                  <div className="account-menu-head">
                    <div>{user.username}</div>
                    <div className="small muted">{user.role === "admin" ? "Administrator" : scope === "requests" ? "Requests access" : "Library access"}</div>
                  </div>
                  {NAV.entries.some((entry) => entry.path === "/settings") && (
                    <button className="btn ghost" role="menuitem" onClick={() => openPath("/settings")}>Settings</button>
                  )}
                  <button className="btn ghost" role="menuitem" onClick={onLogout}>Sign out</button>
                </div>
              )}
            </div>
          </div>
        </div>
      </header>

      {showContext && (
        <div className="context-bar">
          <div className="context-inner">
            <span className="context-label">{SECTION_LABEL[section]}</span>
            <nav className="context-nav" aria-label={`${SECTION_LABEL[section]} navigation`}>
              {contextEntries.map((entry) => {
                const active = entryActive(entry, route);
                return (
                  <button key={entry.path} className={`context-link ${active ? "active" : ""}`} onClick={() => openPath(entry.path)} aria-current={active ? "page" : undefined}>
                    {entry.label}
                    {entry.badge === "jobs" && jobs && (jobs.queued + jobs.running > 0 || jobs.failed > 0) && (
                      <span className="context-badge">{jobs.queued + jobs.running || jobs.failed}</span>
                    )}
                  </button>
                );
              })}
            </nav>
          </div>
        </div>
      )}

      <main className="main">
        <div className="main-inner">
          {canManage && (health.data?.alerts ?? []).map((alert, index) => (
            <div key={`${alert.severity}-${index}`} className={`health-alert ${alert.severity}`} role="alert">
              <span className="health-alert-dot" />
              <span>{alert.message}</span>
            </div>
          ))}
          {children}
        </div>
      </main>

      <nav className="mobile-nav" aria-label="Mobile" style={{ gridTemplateColumns: `repeat(${mobileEntries.length + 1}, minmax(0, 1fr))` }}>
        {mobileEntries.map((entry) => (
          <button key={entry.section} className={`mobile-nav-link ${section === entry.section ? "active" : ""}`} onClick={() => openPath(entry.path)} aria-current={section === entry.section ? "page" : undefined}>
            {navIcon(entry)}
            <span className="truncate">{entry.label}</span>
          </button>
        ))}
        <button className={`mobile-nav-link ${mobileMoreActive ? "active" : ""}`} onClick={() => setMoreOpen(true)} aria-label="More navigation">
          <IconGrid />
          <span>More</span>
        </button>
      </nav>

      {moreOpen && (
        <Modal title="Navigate" onClose={() => setMoreOpen(false)} className="mobile-navigation-modal">
          {mobileGroups.map((group) => (
            <div key={group.label}>
              <div className="mobile-more-section">{group.label}</div>
              <div className="mobile-more-grid">
                {group.entries.map((entry) => (
                  <button key={entry.path} className={`mobile-more-link ${entryActive(entry, route) ? "active" : ""}`} onClick={() => openPath(entry.path)}>
                    {navIcon(entry)}
                    <span>{entry.label}</span>
                  </button>
                ))}
              </div>
            </div>
          ))}
          <div className="mobile-account">
            <span className="account-avatar" aria-hidden="true">{user.username.slice(0, 1).toUpperCase()}</span>
            <div>
              <div>{user.username}</div>
              <div className="small muted">{user.role === "admin" ? "Administrator" : "Library member"}</div>
            </div>
            <button className="btn ghost icon" onClick={() => setTheme(theme === "dark" ? "light" : "dark")} aria-label="Toggle theme">
              {theme === "dark" ? <IconSun /> : <IconMoon />}
            </button>
            <button className="btn" onClick={onLogout}>Sign out</button>
          </div>
        </Modal>
      )}

      {paletteOpen && <CommandPalette onClose={() => setPaletteOpen(false)} user={user} />}
    </div>
  );
}

function CommandPalette({ onClose, user }: { onClose: () => void; user: AccessUser }) {
  const [query, setQuery] = useState("");
  const debounced = useDebounced(query, 200);
  const [active, setActive] = useState(0);
  const kinds = useLibraryKinds();
  const modulesState = useModules();
  const canManage = user.role === "admin";
  const scope = scopeFor(user);
  const NAV = useMemo(() => visibleNavigation(kinds, user, modulesState).entries, [kinds, user, modulesState]);
  const vpnEnabled = useModuleEnabled("vpn");
  const library = useApi<{ items: { id: string; kind: string; title: string; year: number | null }[] }>(
    ["palette-search", debounced],
    scope !== "requests" && debounced.length >= 2 ? `/library?search=${encodeURIComponent(debounced)}&limit=8` : null,
  );
  const pages = useMemo(
    () => [
      ...NAV.map((entry) => ({ label: entry.label, kind: "Page", run: () => navigate(entry.path) })),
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
      .map((item) => {
        const kind = kindById.get(item.kind);
        return {
          label: `${item.title}${item.year ? ` (${item.year})` : ""}`,
          kind: kind?.singular ?? item.kind,
          run: () => navigate(`/${kind?.route ?? item.kind}/${item.id}`),
        };
      }),
    ...pages.filter((page) => !debounced || page.label.toLowerCase().includes(debounced.toLowerCase())),
  ];
  const shown = results.slice(0, 12);
  return (
    <div className="modal-backdrop" onMouseDown={(event) => event.target === event.currentTarget && onClose()}>
      <div className="palette" role="dialog" aria-modal="true" aria-label="Command palette">
        <input
          autoFocus
          aria-label="Search library, pages and actions"
          placeholder="Search library, pages and actions…"
          value={query}
          onChange={(event) => {
            setQuery(event.target.value);
            setActive(0);
          }}
          onKeyDown={(event) => {
            if (event.key === "Escape") onClose();
            if (event.key === "ArrowDown") setActive((value) => Math.min(shown.length - 1, value + 1));
            if (event.key === "ArrowUp") setActive((value) => Math.max(0, value - 1));
            if (event.key === "Enter" && shown[active]) {
              shown[active].run();
              onClose();
            }
          }}
        />
        <div className="palette-list">
          {shown.length === 0 && <div className="empty small">No matches</div>}
          {shown.map((result, index) => (
            <div
              key={`${result.kind}-${result.label}-${index}`}
              className={`palette-item ${index === active ? "active" : ""}`}
              onMouseEnter={() => setActive(index)}
              onClick={() => {
                result.run();
                onClose();
              }}
            >
              {result.label}
              <span className="kind">{result.kind}</span>
            </div>
          ))}
        </div>
        <div className="palette-footer small dim">↑↓ navigate · ↵ open · esc close</div>
      </div>
    </div>
  );
}
