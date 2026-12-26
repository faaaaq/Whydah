import { useEffect, useMemo, useState } from "react";
import { api, useApi, useMutate } from "../api.js";
import { navigate } from "../App.js";
import { useModuleEnabled } from "../modules.js";
import type { RequestsView } from "../navigation.js";
import { Badge, Empty, Loading, Modal, PageHead, Panel, Spinner, Tabs, TimeAgo, useDebounced, useToast } from "../components/ui.js";
import { IconSearch } from "../components/icons.js";
import { RequestModal, type RequestSearchResult } from "../components/RequestModal.js";

interface MediaRequest {
  id: string;
  userId: string;
  username?: string;
  kind: "movie" | "series" | "anime";
  tmdbId: number | null;
  tvdbId: number | null;
  title: string;
  year: number | null;
  seasons: number[];
  note: string | null;
  status: "pending" | "approved" | "rejected" | "available";
  itemId: string | null;
  cleanupDays: number | null;
  createdAt: number;
}

export type { RequestSearchResult } from "../components/RequestModal.js";

type RequestTab = "pending" | "approved" | "available" | "rejected";
const KIND_LABEL: Record<string, string> = { movie: "Movie", series: "TV Show", anime: "Anime" };
const STATUS_TONE: Record<MediaRequest["status"], "warn" | "danger" | "ok" | undefined> = {
  pending: "warn",
  rejected: "danger",
  approved: "ok",
  available: "ok",
};

/** The panel each account-menu link lands on. */
const FOCUS_ID: Record<RequestsView, string> = { mine: "requests-mine", notifications: "requests-notifications" };

export function RequestsPage({ isAdmin, canRequest = true, view }: { isAdmin: boolean; canRequest?: boolean; view?: RequestsView }) {
  const data = useApi<{ requests: MediaRequest[]; pending: number }>(["requests"], "/requests", { refetchInterval: 15_000 });
  // "My requests" and "My notifications" open this page; bring that panel into view.
  useEffect(() => {
    if (!view) return;
    const target = FOCUS_ID[view];
    const frame = requestAnimationFrame(() => document.getElementById(target)?.scrollIntoView({ block: "start", behavior: "smooth" }));
    return () => cancelAnimationFrame(frame);
  }, [view, isAdmin]);
  return isAdmin ? <AdminRequests data={data} /> : <UserRequests data={data} canRequest={canRequest} />;
}

function AdminRequests({ data }: { data: ReturnType<typeof useApi<{ requests: MediaRequest[]; pending: number }>> }) {
  const toast = useToast();
  const playbackEnabled = useModuleEnabled("playback");
  const [tab, setTab] = useState<RequestTab>("pending");
  const [approving, setApproving] = useState<MediaRequest | null>(null);
  const [cleanupDays, setCleanupDays] = useState("");
  const decide = useMutate(
    async ({ id, action, cleanupDays: days }: { id: string; action: "approve" | "reject"; cleanupDays?: number }) =>
      api(`/requests/${id}/${action}`, {
        method: "POST",
        body: days ? { cleanupDays: days } : {},
      }),
    {
      invalidate: [["requests"], ["library"], ["activity-feed"]],
      onSuccess: () => {
        setApproving(null);
        setCleanupDays("");
        toast("ok", "Request updated");
      },
      onError: (e) => toast("error", e.message),
    },
  );
  const all = data.data?.requests ?? [];
  const requests = all.filter((request) => request.status === tab);
  const count = (status: RequestTab) => all.filter((request) => request.status === status).length;

  return (
    <>
      <PageHead
        title="Requests"
        sub="Review what people want added to the library"
        actions={
          <div className="row" style={{ gap: 8 }}>
            {data.data ? <Badge tone={data.data.pending ? "warn" : undefined}>{data.data.pending} awaiting review</Badge> : undefined}
            <button className="btn sm" onClick={() => navigate("/people/rules")} title="Choose whether each member's requests are approved by you or added automatically">
              Request rules
            </button>
          </div>
        }
      />
      <div className="col" style={{ gap: 16 }}>
      <RequestListsPanel canRequest />
      <Panel flush>
        <div style={{ padding: 10, borderBottom: "1px solid var(--border)" }}>
          <Tabs
            tabs={[
              { id: "pending", label: `Pending (${count("pending")})` },
              { id: "approved", label: `Approved (${count("approved")})` },
              { id: "available", label: `Available (${count("available")})` },
              { id: "rejected", label: `Rejected (${count("rejected")})` },
            ]}
            value={tab}
            onChange={(value) => setTab(value as RequestTab)}
          />
        </div>
        {data.isLoading ? <Loading rows={3} /> : requests.length === 0 ? (
          <Empty title={tab === "pending" ? "No requests waiting" : "Nothing here"}>
            {tab === "pending" ? "New requests will appear here for review." : "No requests in this state."}
          </Empty>
        ) : (
          <div className="table-wrap">
            <table className="table">
              <thead>
                <tr>
                  <th>Title</th>
                  <th>Type</th>
                  <th>Requested by</th>
                  <th>When</th>
                  {tab === "pending" && <th className="right">Decision</th>}
                </tr>
              </thead>
              <tbody>
                {requests.map((request) => (
                  <tr key={request.id}>
                    <td>
                      <div style={{ fontWeight: 500 }}>{request.title}{request.year ? ` (${request.year})` : ""}</div>
                      {request.note && <div className="small dim truncate" style={{ maxWidth: 460 }}>{request.note}</div>}
                      {request.seasons.length > 0 && <div className="small dim">Seasons {request.seasons.join(", ")}</div>}
                      {request.cleanupDays && <div className="small dim">Delete {request.cleanupDays} days after watching</div>}
                    </td>
                    <td><Badge>{KIND_LABEL[request.kind] ?? request.kind}</Badge></td>
                    <td className="small">{request.username ?? "—"}</td>
                    <td className="small dim"><TimeAgo ts={request.createdAt} /></td>
                    {tab === "pending" && (
                      <td className="right">
                        <div className="row" style={{ justifyContent: "flex-end", gap: 6 }}>
                          <button className="btn sm primary" onClick={() => setApproving(request)} disabled={decide.isPending}>Approve</button>
                          <button className="btn sm ghost" onClick={() => decide.mutate({ id: request.id, action: "reject" })} disabled={decide.isPending}>Reject</button>
                        </div>
                      </td>
                    )}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </Panel>
      {approving && (
        <Modal
          title={`Approve ${approving.title}`}
          onClose={() => { setApproving(null); setCleanupDays(""); }}
          footer={
            <>
              <button className="btn" onClick={() => { setApproving(null); setCleanupDays(""); }}>Cancel</button>
              <button
                className="btn primary"
                onClick={() => decide.mutate({ id: approving.id, action: "approve", cleanupDays: cleanupDays ? Number(cleanupDays) : undefined })}
                disabled={decide.isPending}
              >
                {decide.isPending ? "Approving…" : "Approve"}
              </button>
            </>
          }
        >
          <p className="small muted" style={{ marginTop: -4 }}>
            Adds {approving.title}{approving.year ? ` (${approving.year})` : ""} to the library using the usual root folder, quality profile and monitoring policy.
          </p>
          {playbackEnabled && (
            <div className="field">
              <label>Delete after watching (days, optional)</label>
              <input className="input" type="number" min={1} max={3650} placeholder="e.g. 30" value={cleanupDays} onChange={(e) => setCleanupDays(e.target.value)} />
              <span className="hint">Only starts once the title is completely watched and a media server is connected.</span>
            </div>
          )}
        </Modal>
      )}
      <div id="requests-notifications" className="scroll-target">
        <DiscordNotificationsPanel />
      </div>
      </div>
    </>
  );
}

function UserRequests({ data, canRequest }: { data: ReturnType<typeof useApi<{ requests: MediaRequest[]; pending: number }>>; canRequest: boolean }) {
  const toast = useToast();
  const [kind, setKind] = useState<"movie" | "series" | "anime">("movie");
  const [query, setQuery] = useState("");
  const debounced = useDebounced(query, 300);
  const [selected, setSelected] = useState<RequestSearchResult | null>(null);
  const [tab, setTab] = useState<RequestTab>("pending");
  const search = useApi<RequestSearchResult[]>(
    ["request-search", kind, debounced],
    debounced.length >= 2 ? `/discover/search?kind=${kind}&query=${encodeURIComponent(debounced)}` : null,
  );
  const results = useMemo(() => search.data ?? [], [search.data]);
  const all = data.data?.requests ?? [];
  const requests = all.filter((request) => request.status === tab);
  const count = (status: RequestTab) => all.filter((request) => request.status === status).length;

  const cancel = useMutate(async (id: string) => api(`/requests/${id}`, { method: "DELETE" }), {
    invalidate: [["requests"]],
    onSuccess: () => toast("ok", "Request cancelled"),
    onError: (e) => toast("error", e.message),
  });

  return (
    <>
      <PageHead
        title="Requests"
        sub="Find a movie or show and ask for it to be added"
        actions={data.data ? <Badge tone={data.data.pending ? "warn" : undefined}>{data.data.pending} pending</Badge> : undefined}
      />
      <div className="col" style={{ gap: 16 }}>

      {canRequest ? (
        <Panel title="Find something to request">
          <div className="row" style={{ gap: 8, flexWrap: "wrap" }}>
          <div className="row" style={{ gap: 2, border: "1px solid var(--border)", borderRadius: 7, padding: 2 }}>
            {(["movie", "series", "anime"] as const).map((option) => (
              <button
                key={option}
                className={`btn sm ${kind === option ? "primary" : "ghost"}`}
                onClick={() => setKind(option)}
              >
                {option === "movie" ? "Movies" : option === "series" ? "TV Shows" : "Anime"}
              </button>
            ))}
          </div>
          <div className="searchbox" style={{ flex: 1, minWidth: 240 }}>
            <IconSearch size={14} />
            <input
              className="input"
              style={{ border: 0, background: "transparent", padding: 0 }}
              placeholder={`Search ${kind === "movie" ? "movies" : kind === "series" ? "TV shows" : "anime"}…`}
              value={query}
              onChange={(e) => setQuery(e.target.value)}
            />
            {search.isFetching && <Spinner />}
          </div>
        </div>

        {debounced.length < 2 ? (
          <p className="hint" style={{ marginTop: 12 }}>Type at least two characters to search the catalog.</p>
        ) : search.isLoading ? (
          <Loading rows={2} />
        ) : results.length === 0 ? (
          <Empty title="No matches">Try a different title, or switch between Movies, TV Shows and Anime.</Empty>
        ) : (
          <div className="poster-grid" style={{ marginTop: 16 }}>
            {results.slice(0, 24).map((result) => {
              const open = () => {
                if (result.inLibrary && result.libraryItemId) {
                  navigate(`/${result.kind === "movie" ? "movies" : result.kind === "anime" ? "anime" : "series"}/${result.libraryItemId}`);
                } else if (!result.inLibrary) {
                  setSelected(result);
                }
              };
              return (
                <div key={`${result.ids.tmdb ?? result.ids.tvdb ?? result.title}-${result.title}`} className="col" style={{ gap: 6 }}>
                  <div className="poster" onClick={open} style={{ cursor: "pointer" }} title={result.inLibrary ? `${result.title} is already in the library` : `Request ${result.title}`}>
                    {result.poster ? <img src={result.poster} alt="" loading="lazy" /> : <div className="placeholder">{result.title}</div>}
                    {result.inLibrary && <div className="poster-badges"><Badge tone="ok">In library</Badge></div>}
                    <div className="poster-meta">
                      <div className="poster-title truncate">{result.title}</div>
                      <div className="poster-sub">{result.year ?? ""}</div>
                    </div>
                  </div>
                  {result.inLibrary ? (
                    <button className="btn sm" onClick={open} disabled={!result.libraryItemId}>In library</button>
                  ) : (
                    <button className="btn sm primary" onClick={() => setSelected(result)}>Request</button>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </Panel>
      ) : (
        <Panel title="Requesting is disabled">
          <p className="small muted">Your account can view requests but cannot submit new ones. Ask an administrator for access.</p>
        </Panel>
      )}

      <div id="requests-mine" className="scroll-target">
      <Panel
        title="Your requests"
        actions={data.data ? <span className="small dim">{all.length} total</span> : undefined}
        flush
      >
        <div style={{ padding: 10, borderBottom: "1px solid var(--border)" }}>
          <Tabs
            tabs={[
              { id: "pending", label: `Pending (${count("pending")})` },
              { id: "approved", label: `Approved (${count("approved")})` },
              { id: "available", label: `Available (${count("available")})` },
              { id: "rejected", label: `Rejected (${count("rejected")})` },
            ]}
            value={tab}
            onChange={(value) => setTab(value as RequestTab)}
          />
        </div>
        {data.isLoading ? <Loading rows={2} /> : requests.length === 0 ? (
          <Empty title={tab === "pending" ? "No pending requests" : "Nothing here"}>
            {tab === "pending" ? "Search above and send your first request." : "No requests in this state."}
          </Empty>
        ) : (
          <div className="table-wrap">
            <table className="table">
              <thead>
                <tr>
                  <th>Title</th>
                  <th>Type</th>
                  <th>Status</th>
                  <th>Requested</th>
                  {tab === "pending" && canRequest && <th className="right"></th>}
                </tr>
              </thead>
              <tbody>
                {requests.map((request) => (
                  <tr key={request.id}>
                    <td>
                      <div style={{ fontWeight: 500 }}>{request.title}{request.year ? ` (${request.year})` : ""}</div>
                      {request.note && <div className="small dim truncate" style={{ maxWidth: 460 }}>{request.note}</div>}
                      {request.seasons.length > 0 && <div className="small dim">Seasons {request.seasons.join(", ")}</div>}
                    </td>
                    <td><Badge>{KIND_LABEL[request.kind] ?? request.kind}</Badge></td>
                    <td><Badge tone={STATUS_TONE[request.status]}>{request.status}</Badge></td>
                    <td className="small dim"><TimeAgo ts={request.createdAt} /></td>
                    {tab === "pending" && canRequest && (
                      <td className="right">
                        <button className="btn sm ghost" onClick={() => cancel.mutate(request.id)} disabled={cancel.isPending}>Cancel</button>
                      </td>
                    )}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </Panel>
      </div>

      {selected && (
        <RequestModal
          result={selected}
          kind={kind}
          onClose={() => setSelected(null)}
          onRequested={() => { setSelected(null); void data.refetch(); setTab("pending"); }}
        />
      )}

      <RequestListsPanel canRequest={canRequest} />
      <div id="requests-notifications" className="scroll-target">
        <DiscordNotificationsPanel />
      </div>
      </div>
    </>
  );
}

interface RequestListRow {
  id: string;
  userId: string;
  username?: string;
  provider: "tmdb" | "imdb" | "trakt";
  reference: string;
  name: string;
  kind: "movie" | "series" | "mixed";
  enabled: boolean;
  autoRequest: boolean;
  pendingItems: number;
  lastSyncAt: number | null;
  lastError: string | null;
  lastResult: { found: number; requested: number; alreadyOwned: number; alreadyRequested: number; unresolved: number; skippedKind: number } | null;
}

const LIST_PROVIDER_LABEL: Record<RequestListRow["provider"], string> = { tmdb: "TMDB", trakt: "Trakt", imdb: "IMDb" };

/**
 * Owner-managed request lists. TMDB and Trakt are read directly; IMDb lists
 * use the CSV export because IMDb blocks server-side fetching.
 */
function RequestListsPanel({ canRequest }: { canRequest: boolean }) {
  const toast = useToast();
  const lists = useApi<{ lists: RequestListRow[] }>(["request-lists"], "/requests/lists");
  const providers = useApi<{ tmdb: boolean; trakt: boolean; imdb: "csv" }>(["request-list-providers"], "/requests/lists/providers");
  const [provider, setProvider] = useState<RequestListRow["provider"]>("tmdb");
  const [url, setUrl] = useState("");
  const [name, setName] = useState("");
  const [autoRequest, setAutoRequest] = useState(true);
  const create = useMutate(
    async () => api<RequestListRow>("/requests/lists", { method: "POST", body: { url, name: name || undefined, provider, autoRequest } }),
    {
      invalidate: [["request-lists"]],
      onSuccess: (list) => {
        setUrl("");
        setName("");
        toast("ok", list.provider === "imdb" ? "List added — upload its CSV export next" : "List added");
      },
      onError: (e) => toast("error", e.message),
    },
  );
  const run = useMutate(async (id: string) => api(`/requests/lists/${id}/sync`, { method: "POST" }), {
    invalidate: [["request-lists"]],
    onSuccess: () => toast("ok", "List sync queued"),
    onError: (e) => toast("error", e.message),
  });
  const toggle = useMutate(async (list: RequestListRow) => api(`/requests/lists/${list.id}`, { method: "PATCH", body: { enabled: !list.enabled } }), {
    invalidate: [["request-lists"]],
    onError: (e) => toast("error", e.message),
  });
  const remove = useMutate(async (id: string) => api(`/requests/lists/${id}`, { method: "DELETE" }), {
    invalidate: [["request-lists"]],
    onSuccess: () => toast("ok", "List removed"),
    onError: (e) => toast("error", e.message),
  });
  const upload = useMutate(
    async ({ id, csv }: { id: string; csv: string }) => api<{ items: number }>(`/requests/lists/${id}/import`, { method: "POST", body: { csv } }),
    {
      invalidate: [["request-lists"]],
      onSuccess: (result) => toast("ok", `${result.items} titles loaded — sync the list to create requests`),
      onError: (e) => toast("error", e.message),
    },
  );

  const available = providers.data;
  const rows = lists.data?.lists ?? [];
  const providerHint =
    provider === "tmdb"
      ? "A public TMDB list URL, e.g. https://www.themoviedb.org/list/12345"
      : provider === "trakt"
        ? available?.trakt
          ? "A public Trakt list URL, e.g. https://trakt.tv/users/name/lists/favorites"
          : "Trakt needs an API client id from an admin (Settings → Import Lists)."
        : "Add the list, then upload IMDb's CSV export of it. IMDb blocks server-side fetching.";

  return (
    <Panel title="My request lists">
      <p className="hint" style={{ marginTop: -4 }}>
        Follow a list and Whydah turns new titles into requests automatically. Titles already in the library or already requested are skipped.
      </p>
      {canRequest && (
        <div className="row" style={{ gap: 8, flexWrap: "wrap", alignItems: "flex-end", marginBottom: 14 }}>
          <label className="field" style={{ minWidth: 130 }}>
            <span className="small dim">Provider</span>
            <select className="input" value={provider} onChange={(e) => setProvider(e.target.value as RequestListRow["provider"])}>
              <option value="tmdb">TMDB</option>
              <option value="trakt">Trakt</option>
              <option value="imdb">IMDb</option>
            </select>
          </label>
          <label className="field" style={{ flex: 1, minWidth: 260 }}>
            <span className="small dim">List URL or id</span>
            <input className="input" value={url} onChange={(e) => setUrl(e.target.value)} placeholder={providerHint} />
          </label>
          <label className="field" style={{ minWidth: 140 }}>
            <span className="small dim">Name (optional)</span>
            <input className="input" value={name} onChange={(e) => setName(e.target.value)} />
          </label>
          <label className="row" style={{ gap: 6, paddingBottom: 8 }}>
            <input type="checkbox" checked={autoRequest} onChange={(e) => setAutoRequest(e.target.checked)} />
            <span className="small">Create requests</span>
          </label>
          <button className="btn primary" style={{ marginBottom: 1 }} disabled={!url.trim() || create.isPending || (provider === "trakt" && !available?.trakt)} onClick={() => create.mutate(undefined as never)}>
            {create.isPending ? "Adding…" : "Add list"}
          </button>
        </div>
      )}
      {provider === "imdb" && canRequest && <p className="hint" style={{ marginTop: -6 }}>{providerHint}</p>}
      {lists.isLoading ? <Loading rows={2} /> : rows.length === 0 ? (
        <Empty title="No request lists">Add a TMDB, Trakt or IMDb list to request titles automatically.</Empty>
      ) : (
        <div className="table-wrap">
          <table className="table">
            <thead>
              <tr>
                <th>List</th>
                <th>Provider</th>
                <th>Last sync</th>
                <th>Result</th>
                {canRequest && <th className="right">Actions</th>}
              </tr>
            </thead>
            <tbody>
              {rows.map((list) => (
                <tr key={list.id}>
                  <td>
                    <div style={{ fontWeight: 500 }}>{list.name}</div>
                    <div className="small dim truncate" style={{ maxWidth: 320 }}>
                      {list.username ? `${list.username} · ` : ""}{list.kind === "mixed" ? "Movies and shows" : list.kind === "movie" ? "Movies" : "TV shows"}
                      {list.provider === "imdb" && list.pendingItems > 0 ? ` · ${list.pendingItems} rows loaded` : ""}
                      {!list.autoRequest ? " · preview only" : ""}
                    </div>
                  </td>
                  <td><Badge>{LIST_PROVIDER_LABEL[list.provider]}</Badge></td>
                  <td className="small dim">{list.lastSyncAt ? <TimeAgo ts={list.lastSyncAt} /> : "Never"}</td>
                  <td className="small">
                    {list.lastError ? (
                      <span style={{ color: "var(--danger)" }}>{list.lastError}</span>
                    ) : list.lastResult ? (
                      <span className="dim">
                        {list.lastResult.requested} requested · {list.lastResult.alreadyOwned} owned · {list.lastResult.alreadyRequested} existing
                      </span>
                    ) : (
                      <span className="dim">—</span>
                    )}
                    {!list.enabled && <div><Badge tone="warn">Paused</Badge></div>}
                  </td>
                  {canRequest && (
                    <td className="right">
                      <div className="row" style={{ justifyContent: "flex-end", gap: 6, flexWrap: "wrap" }}>
                        {list.provider === "imdb" && (
                          <label className="btn sm ghost" style={{ cursor: "pointer" }}>
                            Upload CSV
                            <input
                              type="file"
                              accept=".csv,text/csv"
                              style={{ display: "none" }}
                              onChange={(e) => {
                                const file = e.target.files?.[0];
                                e.target.value = "";
                                if (!file) return;
                                file.text()
                                  .then((csv) => upload.mutate({ id: list.id, csv }))
                                  .catch(() => toast("error", "Could not read that file"));
                              }}
                            />
                          </label>
                        )}
                        <button className="btn sm ghost" onClick={() => run.mutate(list.id)} disabled={run.isPending || (list.provider === "imdb" && list.pendingItems === 0)}>
                          Sync now
                        </button>
                        <button className="btn sm ghost" onClick={() => toggle.mutate(list)} disabled={toggle.isPending}>
                          {list.enabled ? "Pause" : "Resume"}
                        </button>
                        <button className="btn sm ghost" onClick={() => remove.mutate(list.id)} disabled={remove.isPending}>Delete</button>
                      </div>
                    </td>
                  )}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </Panel>
  );
}

interface UserNotificationChannel {
  id: string;
  kind: string;
  name: string;
  enabled: boolean;
  hasSettings: boolean;
}

function DiscordNotificationsPanel() {
  const toast = useToast();
  const channels = useApi<UserNotificationChannel[]>(["my-notifications"], "/me/notifications");
  const channel = channels.data?.[0];
  const [editing, setEditing] = useState(false);
  const [webhook, setWebhook] = useState("");
  const [discordUserId, setDiscordUserId] = useState("");
  const save = useMutate(
    async () =>
      api("/me/notifications", {
        method: "POST",
        body: {
          kind: "discord",
          name: "Discord",
          settings: { webhookUrl: webhook.trim(), discordUserId: discordUserId.trim() || undefined },
          enabled: true,
        },
      }),
    {
      invalidate: [["my-notifications"]],
      onSuccess: () => { setEditing(false); setWebhook(""); toast("ok", "Discord notifications saved"); },
      onError: (e) => toast("error", e.message),
    },
  );
  const test = useMutate(async (id: string) => api<{ ok: boolean; error?: string }>(`/me/notifications/${id}/test`, { method: "POST", body: {} }), {
    onSuccess: (result) => toast(result.ok ? "ok" : "error", result.ok ? "Test notification sent" : result.error ?? "Discord rejected the test"),
  });
  const remove = useMutate(async (id: string) => api(`/me/notifications/${id}`, { method: "DELETE" }), {
    invalidate: [["my-notifications"]],
    onSuccess: () => { setEditing(false); toast("ok", "Discord notifications removed"); },
    onError: (e) => toast("error", e.message),
  });
  const showForm = !channel || editing;

  return (
    <Panel
      title="Discord notifications"
      actions={channel && !editing ? (
        <div className="row" style={{ gap: 6 }}>
          <button className="btn sm" onClick={() => test.mutate(channel.id)} disabled={test.isPending}>Test</button>
          <button className="btn sm" onClick={() => setEditing(true)}>Replace</button>
          <button className="btn sm ghost" onClick={() => remove.mutate(channel.id)} disabled={remove.isPending}>Remove</button>
        </div>
      ) : undefined}
    >
      {channels.isLoading ? <Loading rows={1} /> : showForm ? (
        <div className="col" style={{ gap: 10 }}>
          <p className="small muted" style={{ margin: 0 }}>
            Get a Discord message when your request is approved, rejected, or becomes available in the library.
          </p>
          <div className="form-row">
            <div className="field">
              <label>Discord webhook URL</label>
              <input className="input" placeholder="https://discord.com/api/webhooks/…" value={webhook} onChange={(e) => setWebhook(e.target.value)} />
            </div>
            <div className="field">
              <label>Discord user ID (optional)</label>
              <input className="input" placeholder="123456789012345678" value={discordUserId} onChange={(e) => setDiscordUserId(e.target.value)} />
            </div>
          </div>
          <span className="hint">Create a webhook in Discord under Server Settings → Integrations → Webhooks. The user ID adds an @mention.</span>
          <div className="row" style={{ justifyContent: "flex-end" }}>
            {editing && <button className="btn" onClick={() => setEditing(false)}>Cancel</button>}
            <button className="btn primary" disabled={!webhook.trim() || save.isPending} onClick={() => save.mutate(undefined)}>
              {save.isPending ? "Saving…" : editing ? "Replace webhook" : "Save webhook"}
            </button>
          </div>
        </div>
      ) : (
        <div className="row" style={{ justifyContent: "space-between", alignItems: "center" }}>
          <div className="col" style={{ gap: 2 }}>
            <span className="row" style={{ gap: 6 }}><Badge tone="ok">configured</Badge><strong>Discord</strong></span>
            <span className="small dim">You’ll get a message when a request is approved, rejected, or available.</span>
          </div>
        </div>
      )}
    </Panel>
  );
}

