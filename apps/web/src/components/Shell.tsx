import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useApi, type ActivityFeed, type VpnStatus } from "../api.js";
import { navigate } from "../App.js";
import { useLibraryKinds, useModuleEnabled, useModules } from "../modules.js";
import {
  CHORDS,
  SECTION_LABEL,
  activeSection,
  contextGroups,
  entryActive,
  mobileSections,
  routeTitle,
  scopeFor,
  visibleNavigation,
  type AccessUser,
  type NavEntry,
  type NavSection,
  type Route,
} from "../navigation.js";
import { useRouteTitle } from "../page-title.js";
import { recordRecentDestination } from "../palette.js";
import {
  IconActivity,
  IconBell,
  IconCalendar,
  IconCheckSquare,
  IconChevron,
  IconCloudDownload,
  IconCompass,
  IconDashboard,
  IconDisc,
  IconDiscoverMusic,
  IconDownload,
  IconEye,
  IconGlobe,
  IconGrid,
  IconImport,
  IconInbox,
  IconKey,
  IconLink,
  IconList,
  IconLogout,
  IconMegaphone,
  IconMoon,
  IconMovie,
  IconMusic,
  IconSearch,
  IconServer,
  IconSettings,
  IconSliders,
  IconSparkles,
  IconStack,
  IconSubtitles,
  IconSun,
  IconTv,
  IconUsers,
  IconZap,
} from "./icons.js";
import { ActivityCenter } from "./ActivityCenter.js";
import { Modal } from "./ui.js";
import { CommandPalette, OPEN_SEARCH_EVENT } from "./CommandPalette.js";
import { ShortcutHelp, type Chord } from "./ShortcutHelp.js";
import { ChangePasswordDialog } from "./ChangePasswordDialog.js";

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

/** One distinct icon per destination, so the mobile bar and sheet can be scanned by shape. */
function navIcon(entry: NavEntry): ReactNode {
  if (entry.section === "today") return <IconDashboard />;
  if (entry.section === "calendar") return <IconCalendar />;
  if (entry.section === "discover") return <IconCompass />;
  if (entry.section === "requests") return <IconInbox />;
  if (entry.section === "people") {
    if (entry.path === "/people/accounts") return <IconLink />;
    if (entry.path === "/people/rules") return <IconCheckSquare />;
    return <IconUsers />;
  }
  if (entry.section === "music") {
    if (entry.path === "/music/player") return <IconDisc />;
    if (entry.path === "/music/discover") return <IconDiscoverMusic />;
    if (entry.path === "/music/import") return <IconImport />;
    if (entry.path === "/music/wanted") return <IconList />;
    if (entry.path === "/music/organize") return <IconSliders />;
    if (entry.path === "/music/server") return <IconServer />;
    return <IconMusic />;
  }
  if (entry.kind === "movie") return <IconMovie />;
  if (entry.kind === "anime") return <IconSparkles />;
  if (entry.kind === "series") return <IconTv />;
  if (entry.path === "/collections") return <IconStack />;
  if (entry.path === "/settings") return <IconSettings />;
  if (entry.path === "/jobs") return <IconZap />;
  if (entry.path === "/watching" || entry.path.startsWith("/watching/")) return <IconEye />;
  if (entry.path === "/activity") return <IconActivity />;
  if (entry.path === "/announcements") return <IconMegaphone />;
  if (entry.path === "/indexers") return <IconGlobe />;
  if (entry.path === "/subtitles") return <IconSubtitles />;
  if (entry.path === "/torrents") return <IconDownload />;
  if (entry.path === "/usenet") return <IconCloudDownload />;
  return <IconCompass />;
}

const MOBILE_GROUPS: { label: string; sections: NavSection[] }[] = [
  { label: "Browse", sections: ["today", "calendar", "discover", "requests"] },
  { label: "Library", sections: ["library"] },
  { label: "Music", sections: ["music"] },
  { label: "People", sections: ["people"] },
  { label: "Operations", sections: ["manage"] },
];

const isMac = typeof navigator !== "undefined" && /Mac|iPhone|iPad/.test(navigator.platform);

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
  const [helpOpen, setHelpOpen] = useState(false);
  const [passwordOpen, setPasswordOpen] = useState(false);
  const accountRef = useRef<HTMLDivElement>(null);
  const kinds = useLibraryKinds();
  const modulesState = useModules();
  const canManage = user.role === "admin";
  const scope = scopeFor(user);
  const NAV = useMemo(() => visibleNavigation(kinds, user, modulesState), [kinds, user, modulesState]);
  const section = activeSection(route);
  const groups = useMemo(() => (section ? contextGroups(NAV.entries, section) : []), [NAV.entries, section]);
  const sectionLabel = section ? SECTION_LABEL[section] : undefined;
  const showContext = section !== null && groups.length > 0;
  const vpnEnabled = useModuleEnabled("vpn");
  const activity = useApi<ActivityFeed>(["activity-feed"], canManage ? "/system/activity-feed" : null, { refetchInterval: 4000 });
  const vpn = useApi<VpnStatus>(["vpn-status"], canManage ? "/vpn/status" : null, { refetchInterval: 30_000, enabled: vpnEnabled });
  const health = useApi<{ alerts?: { severity: "fatal" | "warning"; message: string }[] }>(["system-health"], canManage ? "/system/health" : null, { refetchInterval: 60_000 });
  const requestsEntry = NAV.entries.find((entry) => entry.section === "requests");
  const pending = useApi<{ pending: number }>(["requests-pending"], canManage && requestsEntry ? "/requests" : null, { refetchInterval: 60_000 });
  const peopleEntry = NAV.entries.find((entry) => entry.section === "people");
  const settingsEntry = NAV.entries.find((entry) => entry.path === "/settings");

  useEffect(() => {
    document.documentElement.dataset.theme = theme;
    localStorage.setItem("whydah-theme", theme);
  }, [theme]);

  useEffect(() => {
    setAccountOpen(false);
    setMoreOpen(false);
  }, [route]);

  // Name the browser tab after the page, and remember it for the palette's Recent list.
  const title = routeTitle(route);
  useRouteTitle(title);
  const location = `${window.location.pathname}${window.location.search}`;
  useEffect(() => {
    if (title && route.name !== "not-found") recordRecentDestination(location, title);
  }, [location, title, route.name]);

  useEffect(() => {
    const open = () => setPaletteOpen(true);
    window.addEventListener(OPEN_SEARCH_EVENT, open);
    return () => window.removeEventListener(OPEN_SEARCH_EVENT, open);
  }, []);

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

  const availableChords = useMemo<Chord[]>(() => {
    const available = new Set(NAV.entries.map((entry) => entry.path));
    return CHORDS.filter((chord) => available.has(chord.path));
  }, [NAV.entries]);

  const openPath = (path: string) => {
    navigate(path);
    setAccountOpen(false);
    setMoreOpen(false);
  };

  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      const target = event.target as HTMLElement;
      const typing = /INPUT|TEXTAREA|SELECT/.test(target.tagName) || target.isContentEditable;
      if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "k") {
        event.preventDefault();
        setPaletteOpen((value) => !value);
        return;
      }
      if (typing || event.metaKey || event.ctrlKey || event.altKey) return;
      if (event.key === "/") {
        event.preventDefault();
        setPaletteOpen(true);
      }
      if (event.key === "?") {
        event.preventDefault();
        setHelpOpen(true);
      }
      if (event.key === "g") {
        // `g` then a key: wait briefly for the second keypress.
        const handler = (next: KeyboardEvent) => {
          window.removeEventListener("keydown", handler);
          if (next.metaKey || next.ctrlKey || next.altKey) return;
          const chord = availableChords.find((candidate) => candidate.key === next.key);
          if (chord) {
            next.preventDefault();
            openPath(chord.path);
          }
        };
        window.addEventListener("keydown", handler);
        setTimeout(() => window.removeEventListener("keydown", handler), 1500);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [availableChords]);

  const jobs = activity.data?.stats;
  const badgeFor = (entry: NavEntry): number => {
    if (entry.badge === "jobs" && jobs) return jobs.queued + jobs.running || jobs.failed;
    if (entry.badge === "requests" && canManage) return pending.data?.pending ?? 0;
    return 0;
  };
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
  const roleLabel = user.role === "admin" ? "Administrator" : scope === "requests" ? "Requests access" : "Library access";

  const homePath = NAV.primary[0]?.path ?? "/discover";
  // The three pinned destinations follow what this account actually does:
  // administrators get Manage, people who only request get Discover and Requests.
  const pinned = mobileSections(user)
    .map((id) => NAV.primary.find((entry) => entry.section === id))
    .filter((entry): entry is NavEntry => Boolean(entry));
  const mobileMoreActive = section !== null && !pinned.some((entry) => entry.section === section);
  const mobileGroups = MOBILE_GROUPS.map((group) => ({
    label: group.label,
    entries: NAV.entries.filter((entry) => !entry.paletteOnly && group.sections.includes(entry.section)),
  })).filter((group) => group.entries.length > 0);

  return (
    <div className="shell">
      <header className="masthead">
        <div className="masthead-main">
          <button className="brand" onClick={() => openPath(homePath)} aria-label="Whydah home">
            <BrandMark />
            <span className="brand-name">Whydah</span>
          </button>
          <nav className="primary-nav" aria-label="Primary">
            {NAV.primary.map((entry) => {
              const badge = badgeFor(entry);
              return (
                <button
                  key={entry.section}
                  className={`nav-link ${section === entry.section ? "active" : ""}`}
                  onClick={() => openPath(entry.path)}
                  aria-current={section === entry.section ? "page" : undefined}
                >
                  {navIcon(entry)}
                  <span>{entry.label}</span>
                  {badge > 0 && (
                    <span className="nav-badge" aria-label={`${badge} awaiting review`} title={entry.badge === "requests" ? `${badge} awaiting review` : undefined}>
                      {badge}
                    </span>
                  )}
                </button>
              );
            })}
          </nav>
          <div className="masthead-actions">
            <button className="search-trigger" onClick={() => setPaletteOpen(true)} aria-label="Search or jump to">
              <IconSearch size={17} />
              <span className="search-trigger-label">Search</span>
              <kbd>{isMac ? "⌘" : "Ctrl"} K</kbd>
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
              <button
                className="account-trigger"
                onClick={() => setAccountOpen((value) => !value)}
                aria-expanded={accountOpen}
                aria-haspopup="menu"
                aria-label="Account menu"
              >
                <span className="account-avatar" aria-hidden="true">{user.username.slice(0, 1).toUpperCase()}</span>
                <span className="account-name">{user.username}</span>
                <IconChevron size={13} />
              </button>
              {accountOpen && (
                <div className="account-menu" role="menu" aria-label="Account">
                  <div className="account-menu-head">
                    <div>{user.username}</div>
                    <div className="small muted">{roleLabel}</div>
                  </div>
                  {requestsEntry && (
                    <button className="btn ghost" role="menuitem" onClick={() => openPath(canManage ? "/requests" : "/requests?view=mine")}>
                      <IconInbox size={16} />My requests
                    </button>
                  )}
                  {requestsEntry && (
                    <button className="btn ghost" role="menuitem" onClick={() => openPath("/requests?view=notifications")}>
                      <IconBell size={16} />My notifications
                    </button>
                  )}
                  <button className="btn ghost" role="menuitem" onClick={() => { setAccountOpen(false); setPasswordOpen(true); }}>
                    <IconKey size={16} />Change password
                  </button>
                  {peopleEntry && (
                    <button className="btn ghost" role="menuitem" onClick={() => openPath("/people")}>
                      <IconUsers size={16} />People
                    </button>
                  )}
                  {settingsEntry && (
                    <button className="btn ghost" role="menuitem" onClick={() => openPath("/settings")}>
                      <IconSettings size={16} />Settings
                    </button>
                  )}
                  <div className="account-menu-sep" />
                  <button className="btn ghost" role="menuitem" onClick={onLogout}>
                    <IconLogout size={16} />Sign out
                  </button>
                </div>
              )}
            </div>
          </div>
        </div>
      </header>

      {showContext && (
        <div className="context-bar">
          <div className="context-inner">
            {sectionLabel && <span className="context-label">{sectionLabel}</span>}
            <nav className="context-nav" aria-label={`${sectionLabel ?? "Operations"} navigation`}>
              {groups.map((group, groupIndex) => (
                <div className="context-group" key={group.label ?? `group-${groupIndex}`}>
                  {group.label && <span className="context-group-label">{group.label}</span>}
                  {group.entries.map((entry) => {
                    const active = entryActive(entry, route);
                    const badge = badgeFor(entry);
                    return (
                      <button
                        key={entry.path}
                        className={`context-link ${active ? "active" : ""}`}
                        onClick={() => openPath(entry.path)}
                        aria-current={active ? "page" : undefined}
                      >
                        {entry.label}
                        {badge > 0 && <span className="context-badge">{badge}</span>}
                      </button>
                    );
                  })}
                </div>
              ))}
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

      <nav className="mobile-nav" aria-label="Mobile" style={{ gridTemplateColumns: `repeat(${pinned.length + 1}, minmax(0, 1fr))` }}>
        {pinned.map((entry) => (
          <button
            key={entry.section}
            className={`mobile-nav-link ${section === entry.section ? "active" : ""}`}
            onClick={() => openPath(entry.path)}
            aria-current={section === entry.section ? "page" : undefined}
          >
            {navIcon(entry)}
            <span className="truncate">{entry.label}</span>
            {badgeFor(entry) > 0 && <span className="mobile-nav-badge">{badgeFor(entry)}</span>}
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
                  <button
                    key={entry.path}
                    className={`mobile-more-link ${entryActive(entry, route) ? "active" : ""}`}
                    onClick={() => openPath(entry.path)}
                  >
                    {navIcon(entry)}
                    <span>{entry.label}</span>
                    {badgeFor(entry) > 0 && <span className="context-badge">{badgeFor(entry)}</span>}
                  </button>
                ))}
              </div>
            </div>
          ))}
          <div className="mobile-account">
            <span className="account-avatar" aria-hidden="true">{user.username.slice(0, 1).toUpperCase()}</span>
            <div>
              <div>{user.username}</div>
              <div className="small muted">{roleLabel}</div>
            </div>
            <button className="btn ghost icon" onClick={() => setTheme(theme === "dark" ? "light" : "dark")} aria-label="Toggle theme">
              {theme === "dark" ? <IconSun /> : <IconMoon />}
            </button>
            <button className="btn ghost icon" onClick={() => { setMoreOpen(false); setPasswordOpen(true); }} aria-label="Change password" title="Change password">
              <IconKey />
            </button>
            <button className="btn" onClick={onLogout}>Sign out</button>
          </div>
        </Modal>
      )}

      {paletteOpen && (
        <CommandPalette
          onClose={() => setPaletteOpen(false)}
          user={user}
          onAction={(action) => {
            setPaletteOpen(false);
            if (action === "password") setPasswordOpen(true);
            else setHelpOpen(true);
          }}
        />
      )}
      {helpOpen && <ShortcutHelp onClose={() => setHelpOpen(false)} chords={availableChords} />}
      {passwordOpen && <ChangePasswordDialog username={user.username} onClose={() => setPasswordOpen(false)} />}
    </div>
  );
}
