import { Suspense, lazy, useCallback, useEffect, useState } from "react";
import { api, setCsrf, useApi, type AuthStatus } from "./api.js";
import { Shell } from "./components/Shell.js";
import { SetupPage, LoginPage } from "./pages/Auth.js";
import { ModulesProvider, FALLBACK_MODULES, type ModulesResponse } from "./modules.js";
import { MusicPlayerProvider } from "./components/MusicPlayer.js";
import { accessDenial, parseRoute, routeAllowed, type Route } from "./navigation.js";
import { AccessDeniedPage, PageNotFound } from "./pages/StatusPages.js";
export type { Route } from "./navigation.js";

const DashboardPage = lazy(() => import("./pages/Dashboard.js").then((m) => ({ default: m.DashboardPage })));
const LibraryPage = lazy(() => import("./pages/Library.js").then((m) => ({ default: m.LibraryPage })));
const ItemPage = lazy(() => import("./pages/Item.js").then((m) => ({ default: m.ItemPage })));
const DiscoverPage = lazy(() => import("./pages/Discover.js").then((m) => ({ default: m.DiscoverPage })));
const ActivityPage = lazy(() => import("./pages/Activity.js").then((m) => ({ default: m.ActivityPage })));
const WatchingPage = lazy(() => import("./pages/Watching.js").then((m) => ({ default: m.WatchingPage })));
const PeoplePage = lazy(() => import("./pages/People.js").then((m) => ({ default: m.PeoplePage })));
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
const MusicLibraryPage = lazy(() => import("./pages/MusicLibrary.js").then((m) => ({ default: m.MusicLibraryPage })));
const MusicArtistPage = lazy(() => import("./pages/MusicDetail.js").then((m) => ({ default: m.MusicArtistPage })));
const MusicAlbumPage = lazy(() => import("./pages/MusicDetail.js").then((m) => ({ default: m.MusicAlbumPage })));
const MusicImportPage = lazy(() => import("./pages/MusicImport.js").then((m) => ({ default: m.MusicImportPage })));
const MusicOrganizePage = lazy(() => import("./pages/MusicOrganize.js").then((m) => ({ default: m.MusicOrganizePage })));
const MusicWantedPage = lazy(() => import("./pages/MusicWanted.js").then((m) => ({ default: m.MusicWantedPage })));
const MusicPlayerPage = lazy(() => import("./pages/MusicPlayerPage.js").then((m) => ({ default: m.MusicPlayerPage })));
const MusicDiscoverPage = lazy(() => import("./pages/MusicDiscover.js").then((m) => ({ default: m.MusicDiscoverPage })));
const MusicServerPage = lazy(() => import("./pages/MusicServer.js").then((m) => ({ default: m.MusicServerPage })));
const InvitePage = lazy(() => import("./pages/Invite.js").then((m) => ({ default: m.InvitePage })));

export function navigate(path: string): void {
  // Compare the query too, so "?view=…" links on the same page still register.
  if (`${window.location.pathname}${window.location.search}` === path) return;
  window.history.pushState({}, "", path);
  window.dispatchEvent(new PopStateEvent("popstate"));
}

function PageFallback() {
  return <div style={{ display: "grid", placeItems: "center", height: "100%" }}><span className="spinner" /></div>;
}

const INVITE_PATH = /^\/invite\/([^/]+)$/;

/** Where "Back" leads when someone lands on a page they can't open. */
const HOME_CANDIDATES: { route: Route; path: string; label: string }[] = [
  { route: { name: "dashboard" }, path: "/", label: "Today" },
  { route: { name: "discover" }, path: "/discover", label: "Discover" },
  { route: { name: "requests" }, path: "/requests", label: "Requests" },
];

export function App() {
  // Path and query together: a "?view=…" link on the current page must re-render it.
  const [location, setRouteLocation] = useState(() => `${window.location.pathname}${window.location.search}`);
  const [authVersion, setAuthVersion] = useState(0);
  const auth = useApi<AuthStatus>(["auth"], "/auth/status", { refetchInterval: 0 });
  const modules = useApi<ModulesResponse>(["modules"], "/modules", { enabled: auth.data?.authenticated === true });

  useEffect(() => {
    const onPop = () => setRouteLocation(`${window.location.pathname}${window.location.search}`);
    window.addEventListener("popstate", onPop);
    return () => window.removeEventListener("popstate", onPop);
  }, []);

  // Old addresses (/playback, /settings/users) are replaced in place, then re-read.
  useEffect(() => {
    const parsed = parseRoute(location);
    if (parsed.name !== "redirect") return;
    window.history.replaceState({}, "", parsed.to);
    window.dispatchEvent(new PopStateEvent("popstate"));
  }, [location]);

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
  const path = location.split("?", 1)[0] ?? "";
  const inviteToken = path.match(INVITE_PATH)?.[1];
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
  const requestsEnabled = moduleData.modules.some((module) => module.id === "requests" && module.enabled);
  const parsed = parseRoute(location);
  const user = auth.data.user!;
  const canRequest = user.role !== "readonly" && requestsEnabled;
  const home = HOME_CANDIDATES.find((candidate) => routeAllowed(candidate.route, user, moduleData)) ?? HOME_CANDIDATES[1]!;
  const route: Route = parsed;
  // A page the account can't open, or an address that matches nothing, says so
  // instead of quietly showing a different page.
  const statusPage =
    parsed.name === "redirect" ? <PageFallback />
    : parsed.name === "not-found" ? <PageNotFound path={parsed.path} homePath={home.path} homeLabel={home.label} />
    : !routeAllowed(parsed, user, moduleData) ? <AccessDeniedPage denial={accessDenial(parsed, user, moduleData)} homePath={home.path} homeLabel={home.label} />
    : null;
  const content = statusPage ?? (() => {
    switch (route.name) {
      case "dashboard":
        return <DashboardPage />;
      case "calendar":
        return <CalendarPage canManage={user.role === "admin"} />;
      case "collections":
        return <CollectionsPage canManage={user.role === "admin"} />;
      case "requests":
        return <RequestsPage isAdmin={user.role === "admin"} canRequest={canRequest} view={route.view} />;
      case "subtitles":
        return <SubtitlesPage />;
      case "music":
        return <MusicLibraryPage canManage={user.role === "admin"} />;
      case "music-artist":
        return <MusicArtistPage key={route.id} id={route.id} canManage={user.role === "admin"} />;
      case "music-album":
        return <MusicAlbumPage key={route.id} id={route.id} canManage={user.role === "admin"} />;
      case "music-import":
        return <MusicImportPage canManage={user.role === "admin"} />;
      case "music-organize":
        return <MusicOrganizePage canManage={user.role === "admin"} />;
      case "music-wanted":
        return <MusicWantedPage canManage={user.role === "admin"} />;
      case "music-player":
        return <MusicPlayerPage canManage={user.role === "admin"} />;
      case "music-discover":
        return <MusicDiscoverPage canManage={user.role === "admin"} />;
      case "music-server":
        return <MusicServerPage />;
      case "library":
        return <LibraryPage key={route.kind} kind={route.kind} canManage={user.role === "admin"} />;
      case "item":
        return <ItemPage key={route.id} kind={route.kind} id={route.id} canManage={user.role === "admin"} canRequest={canRequest} />;
      case "discover":
        return <DiscoverPage canManage={user.role === "admin"} canRequest={canRequest} />;
      case "activity":
        return <ActivityPage />;
      case "watching":
        return <WatchingPage view={route.view} />;
      case "people":
        return <PeoplePage view={route.view} user={user} />;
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
        return <SettingsPage key={route.section ?? "general"} section={route.section ?? "general"} />;
    }
  })();

  return (
    <ModulesProvider value={moduleData}>
      <MusicPlayerProvider>
        <Shell key={authVersion} route={route} user={user} onLogout={logout}>
          <Suspense fallback={<PageFallback />}>{content}</Suspense>
        </Shell>
      </MusicPlayerProvider>
    </ModulesProvider>
  );
}
