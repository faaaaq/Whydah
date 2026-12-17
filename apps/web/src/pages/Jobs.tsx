import { Fragment, useEffect, useRef, useState } from "react";
import { api, useApi, useMutate, type JobRow } from "../api.js";
import { Badge, Empty, Loading, PageHead, Panel, Progress, Stat, Tabs, TimeAgo, useToast } from "../components/ui.js";
import { actionSummary, failureHint, jobDescription, jobLabel, payloadRows, resultRows } from "../job-format.js";

interface JobsResponse {
  stats: { queued: number; running: number; failed: number; byType: { type: string; queued: number; running: number; failed: number }[]; resourceUsage: Record<string, { active: number; limit: number | null }> };
  jobs: JobRow[];
}

function jobPreview(value: unknown): string {
  if (value == null) return "";
  const text = typeof value === "string" ? value : JSON.stringify(value);
  return text.length > 160 ? `${text.slice(0, 160)}…` : text;
}

function pretty(value: unknown): string {
  if (value == null) return "—";
  if (typeof value === "string") return value;
  try {
    return JSON.stringify(value, null, 2);
  } catch {
    return String(value);
  }
}

function jobDuration(job: JobRow): string {
  if (!job.started_at) return "—";
  const end = job.finished_at ?? Date.now();
  const seconds = Math.max(0, Math.round((end - job.started_at) / 1000));
  if (seconds < 60) return `${seconds}s`;
  if (seconds < 3600) return `${Math.floor(seconds / 60)}m ${seconds % 60}s`;
  return `${Math.floor(seconds / 3600)}h ${Math.floor((seconds % 3600) / 60)}m`;
}

export function JobsPage() {
  const [status, setStatus] = useState<"" | "queued" | "running" | "failed" | "completed">("");
  const [expanded, setExpanded] = useState<Set<string>>(new Set());
  const toast = useToast();
  const jobs = useApi<JobsResponse>(["jobs", status], `/system/jobs${status ? `?status=${status}` : ""}`, { refetchInterval: 3000 });
  const ack = useMutate(async () => api("/system/jobs/acknowledge", { method: "POST", body: {} }), {
    invalidate: [["jobs"], ["activity-feed"], ["dashboard"]],
  });
  const lastAck = useRef("");
  const unacked = (jobs.data?.jobs ?? []).filter((job) => job.status === "failed" && !job.acknowledged_at).map((job) => job.id).join(",");
  useEffect(() => {
    if (!unacked || lastAck.current === unacked) return;
    lastAck.current = unacked;
    ack.mutate(undefined);
  }, [unacked]);
  const cancel = useMutate(async (id: string) => api(`/system/jobs/${id}`, { method: "DELETE" }), {
    invalidate: [["jobs"]],
    onSuccess: () => toast("ok", "Job cancelled"),
    onError: (e) => toast("error", e.message),
  });

  const stats = jobs.data?.stats;
  return (
    <>
      <PageHead eyebrow="Operations" title="Background jobs" sub="Priority queue, resource limits, retries and failures — nothing disappears silently" />
      <div className="grid cols-4 jobs-stats" style={{ marginBottom: 16 }}>
        <Stat label="Running" value={stats?.running ?? "—"} />
        <Stat label="Queued" value={stats?.queued ?? "—"} />
        <Stat label="Failed" value={stats?.failed ?? "—"} tone={stats && stats.failed > 0 ? "danger" : undefined} />
        <Stat
          label="Resources"
          value={<span className="row" style={{ fontSize: 14, gap: 8, flexWrap: "wrap" }}>{Object.entries(stats?.resourceUsage ?? {}).map(([r, u]) => <Badge key={r}>{r} {u.active}{u.limit ? `/${u.limit}` : ""}</Badge>)}</span>}
        />
      </div>
      <Tabs
        tabs={[
          { id: "", label: "Active" },
          { id: "running", label: "Running" },
          { id: "queued", label: "Queued" },
          { id: "failed", label: "Failed" },
          { id: "completed", label: "Completed" },
        ]}
        value={status}
        onChange={setStatus}
      />
      {jobs.isLoading ? <Loading /> : !jobs.data || jobs.data.jobs.length === 0 ? (
        <Empty title="No jobs">Scheduled maintenance and user actions appear here.</Empty>
      ) : (
        <Panel flush>
          <table className="table compact jobs-table">
            <thead><tr><th>Job</th><th>Status</th><th>Category</th><th className="right">Attempts</th><th>Started</th><th>Finished</th><th>Duration</th><th>What happened</th><th></th></tr></thead>
            <tbody>
              {jobs.data.jobs.map((j) => {
                const isOpen = expanded.has(j.id);
                const summary = actionSummary(j);
                return (
                  <Fragment key={j.id}>
                    <tr>
                      <td><div style={{ fontWeight: 550 }}>{jobLabel(j.type)}</div><div className="mono small dim">{j.type}</div></td>
                      <td><Badge tone={j.status === "failed" ? "danger" : j.status === "running" ? "accent" : j.status === "completed" ? "ok" : undefined}>{j.status}</Badge></td>
                      <td className="small dim">{j.category}</td>
                      <td className="right num">{j.attempts}/{j.max_attempts}</td>
                      <td className="small dim"><TimeAgo ts={j.started_at} /></td>
                      <td className="small dim"><TimeAgo ts={j.finished_at} /></td>
                      <td className="small dim">{jobDuration(j)}</td>
                      <td className="small" style={{ maxWidth: 320 }}>
                        {j.status === "running" ? <Progress value={(j.progress ?? 0) / 100} /> : <span className={j.status === "failed" ? "" : "dim"} style={{ color: j.status === "failed" ? "var(--danger)" : undefined }}>{summary || "—"}</span>}
                      </td>
                      <td className="right">
                        <div className="row" style={{ justifyContent: "flex-end", gap: 4 }}>
                          <button className="btn sm ghost" onClick={() => setExpanded((current) => { const next = new Set(current); if (next.has(j.id)) next.delete(j.id); else next.add(j.id); return next; })}>{isOpen ? "Hide" : "Details"}</button>
                          {(j.status === "queued" || j.status === "running") && <button className="btn sm ghost" onClick={() => cancel.mutate(j.id)}>Cancel</button>}
                        </div>
                      </td>
                    </tr>
                    {isOpen && (
                      <tr className="job-details-row">
                        <td colSpan={9}>
                          <div className="job-details">
                            <div className="job-description">
                              <strong>{jobLabel(j.type)}</strong>
                              <p>{jobDescription(j.type)}</p>
                            </div>
                            <div>
                              <span className="dim">Requested</span>
                              {payloadRows(j.payload).length ? (
                                <dl className="job-kv">{payloadRows(j.payload).map((row) => <Fragment key={row.label}><dt>{row.label}</dt><dd>{row.value}</dd></Fragment>)}</dl>
                              ) : <span>No extra input</span>}
                            </div>
                            <div>
                              <span className="dim">Outcome</span>
                              {j.error ? (
                                <div className="job-error">
                                  <div>{j.error}</div>
                                  {failureHint(j.error) && <p>{failureHint(j.error)}</p>}
                                </div>
                              ) : resultRows(j.result).length ? (
                                <dl className="job-kv">{resultRows(j.result).map((row) => <Fragment key={row.label}><dt>{row.label}</dt><dd>{row.value}</dd></Fragment>)}</dl>
                              ) : <span>No result recorded yet</span>}
                            </div>
                            <details className="job-technical">
                              <summary>Technical details</summary>
                              <div><span className="dim">Queued</span> {new Date(j.run_at).toLocaleString()}</div>
                              {j.heartbeat_at && <div><span className="dim">Heartbeat</span> {new Date(j.heartbeat_at).toLocaleString()}</div>}
                              {j.dedupe_key && <div><span className="dim">Dedupe key</span> <code>{j.dedupe_key}</code></div>}
                              <div><span className="dim">Raw payload</span><pre>{pretty(j.payload)}</pre></div>
                              <div><span className="dim">Raw result</span><pre>{pretty(j.result)}</pre></div>
                            </details>
                          </div>
                        </td>
                      </tr>
                    )}
                  </Fragment>
                );
              })}
            </tbody>
          </table>
        </Panel>
      )}
    </>
  );
}
