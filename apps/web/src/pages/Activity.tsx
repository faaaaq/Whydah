import { useState } from "react";
import { api, useApi, type ActivityRow } from "../api.js";
import { navigate } from "../App.js";
import { Badge, Empty, Loading, Modal, PageHead, Panel, Reasons, StatusDot, Tabs, TimeAgo } from "../components/ui.js";

export function ActivityPage() {
  const [category, setCategory] = useState<string>("");
  const [trace, setTrace] = useState<string | null>(null);
  const feed = useApi<ActivityRow[]>(["activity", category], `/activity?limit=200${category ? `&category=${category}` : ""}`, { refetchInterval: 15_000 });
  const categories = ["", "search", "grab", "import", "scan", "seeding", "vpn", "automation", "library"];

  return (
    <>
      <PageHead title="Activity" sub="Everything Whydah did, why, and with what result" />
      <Tabs tabs={categories.map((c) => ({ id: c, label: c === "" ? "All" : c[0]!.toUpperCase() + c.slice(1) }))} value={category} onChange={setCategory} />
      {feed.isLoading ? <Loading rows={6} /> : !feed.data || feed.data.length === 0 ? (
        <Empty title="No activity">Searches, grabs, imports and automation runs are recorded here.</Empty>
      ) : (
        <Panel flush>
          <div className="list">
            {feed.data.map((a) => (
              <div key={a.id} className="list-row" style={{ alignItems: "flex-start" }}>
                <StatusDot tone={a.level === "error" ? "danger" : a.level === "warn" ? "warn" : a.level === "info" ? "accent" : "idle"} />
                <div className="col" style={{ flex: 1, minWidth: 0 }}>
                  <div className="row" style={{ gap: 8 }}>
                    <span style={{ fontSize: 14 }}>{a.title}</span>
                    <Badge>{a.category}</Badge>
                  </div>
                  {a.message && <div className="activity-entry-message">{a.message}</div>}
                  {a.category === "search" && /\d+ failed/.test(a.message ?? "") && !(a.message ?? "").includes("Failures:") && (
                    <div className="activity-legacy-note">
                      This older entry predates detailed failure capture. Run Search monitored again to record each
                      item’s error and suggested fix.
                    </div>
                  )}
                </div>
                {a.grab_id && <button className="btn sm ghost" onClick={() => setTrace(a.grab_id)}>Trace</button>}
                {a.item_id && (
                  <button
                    className="btn sm ghost"
                    onClick={() => navigate(`/${a.item_kind === "movie" ? "movies" : a.item_kind ?? "series"}/${a.item_id}`)}
                  >
                    Item
                  </button>
                )}
                <span className="small dim" style={{ width: 90, textAlign: "right" }}><TimeAgo ts={a.at} /></span>
              </div>
            ))}
          </div>
        </Panel>
      )}
      {trace && <TraceModal grabId={trace} onClose={() => setTrace(null)} />}
    </>
  );
}

interface TraceData {
  grab: Record<string, unknown> | undefined;
  decision: Record<string, unknown> | undefined;
  download: Record<string, unknown> | undefined;
  activity: ActivityRow[];
}

function TraceModal({ grabId, onClose }: { grabId: string; onClose: () => void }) {
  const trace = useApi<TraceData>(["trace", grabId], `/activity/trace/${grabId}`);
  return (
    <Modal title="Acquisition trace" onClose={onClose} wide>
      {trace.isLoading ? <Loading rows={3} /> : !trace.data ? <Empty title="Trace unavailable" /> : (
        <div className="col" style={{ gap: 16 }}>
          <dl className="kv">
            <dt>Release</dt><dd className="mono">{String((trace.data.decision?.release ? JSON.parse(String(trace.data.decision.release)).title : trace.data.download?.title) ?? "—")}</dd>
            <dt>Decision</dt><dd>{trace.data.decision ? `${trace.data.decision.accepted ? "accepted" : "rejected"} · score ${trace.data.decision.score}` : "—"}</dd>
            <dt>Source</dt><dd>{String(trace.data.decision?.source ?? "—")} · indexer {String(trace.data.decision?.indexer_id ?? "—")}</dd>
            <dt>Client</dt><dd>{String(trace.data.download?.client_id ?? "—")}</dd>
            <dt>Status</dt><dd><Badge>{String(trace.data.grab?.status ?? trace.data.download?.status ?? "—")}</Badge></dd>
          </dl>
          {!!trace.data.decision?.reasons && (
            <div>
              <div className="section-title" style={{ marginTop: 0 }}>Reasons</div>
              <Reasons reasons={JSON.parse(String(trace.data.decision.reasons))} />
            </div>
          )}
          <div>
            <div className="section-title" style={{ marginTop: 0 }}>Timeline</div>
            <div className="list">
              {trace.data.activity.map((a) => (
                <div key={a.id} className="list-row" style={{ paddingLeft: 0, paddingRight: 0 }}>
                  <span className="small dim" style={{ width: 90 }}><TimeAgo ts={a.at} /></span>
                  <span style={{ flex: 1 }}>{a.title}</span>
                  <span className="small dim">{a.message}</span>
                </div>
              ))}
            </div>
          </div>
        </div>
      )}
    </Modal>
  );
}

void api;
