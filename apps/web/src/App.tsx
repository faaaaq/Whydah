import { Suspense, lazy, useCallback, useEffect, useState } from "react";
import { api, setCsrf, useApi, type AuthStatus } from "./api.js";
import { Shell } from "./components/Shell.js";
import { SetupPage, LoginPage } from "./pages/Auth.js";
import { ModulesProvider, FALLBACK_MODULES, type ModulesResponse } from "./modules.js";

const DashboardPage = lazy(() => import("./pages/Dashboard.js").then((m) => ({ default: m.DashboardPage })));
const LibraryPage = lazy(() => import("./pages/Library.js").then((m) => ({ default: m.LibraryPage })));
const ItemPage = lazy(() => import("./pages/Item.js").then((m) => ({ default: m.ItemPage })));
const DiscoverPage = lazy(() => import("./pages/Discover.js").then((m) => ({ default: m.DiscoverPage })));
const ActivityPage = lazy(() => import("./pages/Activity.js").then((m) => ({ default: m.ActivityPage })));
const PlaybackPage = lazy(() => import("./pages/Playback.js").then((m) => ({ default: m.PlaybackPage })));
const AnnouncementsPage = lazy(() => import("./pages/Announcements.js").then((m) => ({ default: m.AnnouncementsPage })));
const IndexersPage = lazy(() => import("./pages/Indexers.js").then((m) => ({ default: m.IndexersPage })));
const TorrentsPage = lazy(() => import("./pages/Torrents.js").then((m) => ({ default: m.TorrentsPage })));
const UsenetPage = lazy(() => import("./pages/Usenet.js").then((m) => ({ default: m.UsenetPage })));
const SettingsPage = lazy(() => import("./pages/Settings.js").then((m) => ({ default: m.SettingsPage })));
const JobsPage = lazy(() => import("./pages/Jobs.js").then((m) => ({ default: m.JobsPage })));
const CalendarPage = lazy(() => import("./pages/Calendar.js").then((m) => ({ default: m.CalendarPage })));
const CollectionsPage = lazy(() => import("./pages/Collections.js").then((m) => ({ default: m.CollectionsPage })));
const RequestsPage = lazy(() => import("./pages/Requests.js").then((m) => ({ default: m.RequestsPage })));
const SubtitlesPage = lazy(() => import("./pages/Subtitles.js").then((m) => ({ default: m.SubtitlesPage })));
const InvitePage = lazy(() => import("./pages/Invite.js").then((m) => ({ default: m.InvitePage })));

export type Route =
  | { name: "dashboard" }
  | { name: "calendar" }
  | { name: "collections" }
  | { name: "requests" }
  | { name: "library"; kind: "movie" | "series" | "anime" }
  | { name: "item"; kind: "movie" | "series" | "anime"; id: string }
  | { name: "discover" }
  | { name: "activity" }
  | { name: "playback" }
  | { name: "announcements" }
  | { name: "indexers" }
  | { name: "torrents" }
  | { name: "usenet" }
  | { name: "jobs" }
  | { name: "subtitles" }
  | { name: "settings"; section?: string };

const ROUTES: Record<string, Route> = {
  "": { name: "dashboard" },
  "/": { name: "dashboard" },
  "/calendar": { name: "calendar" },
  "/collections": { name: "collections" },
  "/requests": { name: "requests" },
  "/movies": { name: "library", kind: "movie" },
  "/series": { name: "library", kind: "series" },
  "/anime": { name: "library", kind: "anime" },
  "/discover": { name: "discover" },
  "/activity": { name: "activity" },
  "/playback": { name: "playback" },
  "/announcements": { name: "announcements" },
  "/indexers": { name: "indexers" },
  "/torrents": { name: "torrents" },
  "/usenet": { name: "usenet" },
  "/jobs": { name: "jobs" },
  "/subtitles": { name: "subtitles" },
  "/settings": { name: "settings" },
};

function parseRoute(path: string): Route {
  const clean = path.replace(/\/+$/, "") || "/";
  if (ROUTES[clean]) return ROUTES[clean]!;
  const item = /^\/(movies|series|anime)\/([^/]+)$/.exec(clean);
  if (item) {
    const kind = item[1] === "movies" ? "movie" : item[1] === "series" ? "series" : "anime";
    return { name: "item", kind, id: item[2]! };
  }
  if (clean.startsWith("/settings/")) return { name: "settings", section: clean.slice("/settings/".length) };
  return { name: "dashboard" };
}

export function navigate(path: string): void {
  if (window.location.pathname === path) return;
  window.history.pushState({}, "", path);
  window.dispatchEvent(new PopStateEvent("popstate"));
}

function PageFallback() {
  return <div style={{ display: "grid", placeItems: "center", height: "100%" }}><span className="spinner" /></div>;
}

export function App() {
  const [path, setPath] = useState(window.location.pathname);
  const [authVersion, setAuthVersion] = useState(0);
  const auth = useApi<AuthStatus>(["auth"], "/auth/status", { refetchInterval: 0 });
  const modules = useApi<ModulesResponse>(["modules"], "/modules", { enabled: auth.data?.authenticated === true });

  useEffect(() => {
    const onPop = () => setPath(window.location.pathname);
    window.addEventListener("popstate", onPop);
    return () => window.removeEventListener("popstate", onPop);
  }, []);

  useEffect(() => {
    if (auth.data?.csrfToken) setCsrf(auth.data.csrfToken);
  }, [auth.data?.csrfToken]);

  useEffect(() => {
    const onUnauthorized = () => setAuthVersion((v) => v + 1);
    window.addEventListener("whydah:unauthorized", onUnauthorized);
    return () => window.removeEventListener("whydah:unauthorized", onUnauthorized);
  }, []);

  const afterAuth = useCallback(() => {
    void auth.refetch();
    setAuthVersion((v) => v + 1);
  }, [auth]);

  const logout = useCallback(async () => {
    await api("/auth/logout", { method: "POST" });
    setCsrf(null);
    localStorage.removeItem("whydah-session-fallback");
    window.location.assign("/");
  }, []);

  // Setup links are public: render before the auth gate so an invitee who is
  // not signed in can activate their pre-provisioned account.
  const inviteToken = /^\/invite\/([^/]+)$/.exec(path)?.[1];
  if (inviteToken) {
    return (
      <Suspense fallback={<PageFallback />}>
        <InvitePage token={decodeURIComponent(inviteToken)} onSuccess={afterAuth} />
      </Suspense>
    );
  }

  if (auth.isLoading) {
    return <div style={{ display: "grid", placeItems: "center", height: "100%" }}><span className="spinner" /></div>;
  }
  if (auth.isError || !auth.data) {
    return <LoginPage onSuccess={afterAuth} oidcEnabled={auth.data?.oidcEnabled} oidcLabel={auth.data?.oidcLabel} />;
  }
  if (auth.data.firstRun) {
    return <SetupPage onSuccess={afterAuth} />;
  }
  if (!auth.data.authenticated) {
    return <LoginPage onSuccess={afterAuth} oidcEnabled={auth.data?.oidcEnabled} oidcLabel={auth.data?.oidcLabel} />;
  }
  if (modules.isLoading) return <PageFallback />;

  const moduleData = modules.data ?? FALLBACK_MODULES;
  const enabledKinds = new Set(moduleData.capabilities.libraryKinds.map((kind) => kind.id));
  const playbackEnabled = moduleData.modules.some((module) => module.id === "playback" && module.enabled);
  const requestsEnabled = moduleData.modules.some((module) => module.id === "requests" && module.enabled);
  const subtitlesEnabled = moduleData.modules.some((module) => module.id === "subtitles" && module.enabled);
  const parsed = parseRoute(path);
  const user = auth.data.user!;
  const canRequest = user.role !== "readonly" && requestsEnabled;
  const scope = user.accessScope ?? (user.role === "admin" ? "full" : "limited");
  // The requests page is the historical default landing spot; when the module is
  // disabled fall back to the nearest always-available page for the scope.
  const fallbackRoute: Route = requestsEnabled
    ? { name: "requests" }
    : scope === "full"
      ? { name: "dashboard" }
      : { name: "discover" };
  const allowedForScope =
    scope === "full"
      ? true
      : scope === "requests"
        ? ["discover", "requests"].includes(parsed.name)
        : ["calendar", "collections", "library", "item", "discover", "requests"].includes(parsed.name);
  const route: Route =
    ((parsed.name === "library" || parsed.name === "item") && !enabledKinds.has(parsed.kind)) ||
    (parsed.name === "playback" && (user.role !== "admin" || !playbackEnabled)) ||
    (parsed.name === "requests" && !requestsEnabled) ||
    (parsed.name === "subtitles" && !subtitlesEnabled) ||
    !allowedForScope
      ? fallbackRoute
      : parsed;
  const content = (() => {
    switch (route.name) {
      case "dashboard":
        return <DashboardPage />;
      case "calendar":
        return <CalendarPage canManage={user.role === "admin"} />;
      case "collections":
        return <CollectionsPage canManage={user.role === "admin"} />;
      case "requests":
        return <RequestsPage isAdmin={user.role === "admin"} canRequest={canRequest} />;
      case "subtitles":
        return <SubtitlesPage />;
      case "library":
        return <LibraryPage key={route.kind} kind={route.kind} canManage={user.role === "admin"} />;
      case "item":
        return <ItemPage key={route.id} kind={route.kind} id={route.id} canManage={user.role === "admin"} canRequest={canRequest} />;
      case "discover":
        return <DiscoverPage canManage={user.role === "admin"} canRequest={canRequest} />;
      case "activity":
        return <ActivityPage />;
      case "playback":
        return <PlaybackPage />;
      case "announcements":
        return <AnnouncementsPage />;
      case "indexers":
        return <IndexersPage />;
      case "torrents":
        return <TorrentsPage />;
      case "usenet":
        return <UsenetPage />;
      case "jobs":
        return <JobsPage />;
      case "settings":
        return <SettingsPage key={route.section ?? "general"} section={route.section ?? "general"} user={user} />;
    }
  })();

  return (
    <ModulesProvider value={moduleData}>
      <Shell key={authVersion} route={route} user={user} onLogout={logout}>
        <Suspense fallback={<PageFallback />}>{content}</Suspense>
      </Shell>
    </ModulesProvider>
  );
}
