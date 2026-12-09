import { useEffect, useRef, useState } from "react";
import type { ActivityFeed, JobRow } from "../api.js";
import { navigate } from "../App.js";
import { IconActivity, IconChevron } from "./icons.js";
import { Progress, TimeAgo } from "./ui.js";

const JOB_LABELS: Record<string, string> = {
  "library.sync": "Library scan",
  "scan.library": "Library scan",
  "scan.reconcile": "Reconcile library",
  "download.import": "Import download",
  "downloads.refresh": "Refresh downloads",
  "search.item": "Search",
  "search.monitored": "Search monitored",
  "media.analyze": "Media analysis",
  "metadata.movie_release_dates": "Movie release dates",
  "metadata.series_air_times": "Series air times",
  "seeding.check": "Seeding check",
  "announcements.poll": "Announcement poll",
  "vpn.health": "VPN health",
  "system.backup": "Backup",
  "maintenance.cleanup": "Maintenance",
};

function jobLabel(type: string): string {
  if (JOB_LABELS[type]) return JOB_LABELS[type]!;
  return type
    .split(".")
    .map((part) => part.replace(/_/g, " ").replace(/\b\w/g, (c) => c.toUpperCase()))
    .join(" · ");
}

function activityTone(level: string): string {
  if (level === "error") return "danger";
  if (level === "warn") return "warn";
  if (level === "info") return "accent";
  return "idle";
}

export function ActivityCenter({ feed }: { feed: ActivityFeed | undefined }) {
  const [open, setOpen] = useState(false);
  const rootRef = useRef<HTMLDivElement>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);

  useEffect(() => {
    if (!open) return;
    const onPointerDown = (event: PointerEvent) => {
      if (rootRef.current && !rootRef.current.contains(event.target as Node)) setOpen(false);
    };
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== "Escape") return;
      setOpen(false);
      triggerRef.current?.focus();
    };
    document.addEventListener("pointerdown", onPointerDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("pointerdown", onPointerDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [open]);

  const stats = feed?.stats;
  const active = feed?.active ?? [];
  const recentJobs = feed?.recentJobs ?? [];
  const activity = feed?.activity ?? [];
  const running = active.filter((job) => job.status === "running");
  const activeCount = stats ? stats.running + stats.queued : active.length;
  const queuedOnly = running.length === 0 && active.length > 0;
  const progress = running.length
    ? Math.round(running.reduce((sum, job) => sum + (job.progress ?? 0), 0) / running.length)
    : 0;
  const label = activeCount > 0 ? `${activeCount} active` : "Activity";

  const openJobs = () => {
    setOpen(false);
    navigate("/jobs");
  };
  const openActivity = () => {
    setOpen(false);
    navigate("/activity");
  };

  return (
    <div className="activity-center" ref={rootRef}>
      <button
        ref={triggerRef}
        className={`btn ghost sm activity-trigger ${open ? "open" : ""}`}
        onClick={() => setOpen((value) => !value)}
        aria-expanded={open}
        aria-haspopup="dialog"
        title={stats ? `${stats.running} running · ${stats.queued} queued · ${stats.failed} failed` : "Recent jobs and activity"}
      >
        <IconActivity size={14} />
        <span>{label}</span>
        {stats && stats.failed > 0 && <span className="badge danger">{stats.failed}</span>}
        {activeCount > 0 && (
          <span className={`activity-meter ${queuedOnly ? "queued" : ""}`} aria-hidden="true">
            <span style={queuedOnly ? undefined : { width: `${Math.max(3, progress)}%` }} />
          </span>
        )}
        <IconChevron size={11} style={{ transform: open ? "rotate(-90deg)" : "rotate(90deg)" }} />
      </button>

      {open && (
        <div className="activity-popover" role="dialog" aria-label="Recent jobs and activity">
          <div className="activity-popover-head">
            <div className="col" style={{ gap: 2 }}>
              <strong>Activity</strong>
              <span className="small dim">
                {stats ? `${stats.running} running · ${stats.queued} queued${stats.failed ? ` · ${stats.failed} failed` : ""}` : "Loading…"}
              </span>
            </div>
            <button className="btn sm ghost" onClick={openActivity}>All activity</button>
          </div>

          <div className="activity-scroll">
            <section className="activity-section">
              <div className="activity-section-title">Active jobs</div>
              {active.length === 0 ? (
                <div className="activity-empty">Nothing running right now.</div>
              ) : (
                active.map((job) => (
                  <div className="activity-job" key={job.id}>
                    <span className={`activity-status ${job.status}`} aria-hidden="true" />
                    <div className="col" style={{ minWidth: 0, flex: 1, gap: 5 }}>
                      <div className="activity-row">
                        <span className="truncate">{jobLabel(job.type)}</span>
                        <span className="small dim">{job.status === "queued" ? "Queued" : `${Math.round(job.progress ?? 0)}%`}</span>
                      </div>
                      {job.status === "running" ? (
                        <Progress value={(job.progress ?? 0) / 100} />
                      ) : (
                        <span className="activity-wait">Waiting for a worker</span>
                      )}
                    </div>
                  </div>
                ))
              )}
            </section>

            <section className="activity-section">
              <div className="activity-section-title">Recent activity</div>
              {activity.length === 0 ? (
                <div className="activity-empty">No recent activity.</div>
              ) : (
                activity.slice(0, 5).map((entry) => (
                  <div className="activity-recent" key={entry.id}>
                    <span className={`activity-status ${activityTone(entry.level)}`} aria-hidden="true" />
                    <div className="activity-recent-main">
                      <div className="truncate">{entry.title}</div>
                      {entry.message && <div className="small dim truncate">{entry.message}</div>}
                    </div>
                    <span className="activity-category">{entry.category}</span>
                    <span className="small dim" title={new Date(entry.at).toLocaleString()}>
                      <TimeAgo ts={entry.at} />
                    </span>
                  </div>
                ))
              )}
            </section>

            <section className="activity-section">
              <div className="activity-section-title">Recent jobs</div>
              {recentJobs.length === 0 ? (
                <div className="activity-empty">No recent jobs.</div>
              ) : (
                recentJobs.slice(0, 5).map((job: JobRow) => (
                  <div className="activity-recent" key={job.id}>
                    <span className={`activity-status ${job.status}`} aria-hidden="true" />
                    <div className="activity-recent-main">
                      <div className="truncate">{jobLabel(job.type)}</div>
                      {job.error && <div className="small dim truncate" style={{ color: "var(--danger)" }}>{job.error}</div>}
                    </div>
                    <span className="small dim" title={job.finished_at ? new Date(job.finished_at).toLocaleString() : undefined}>
                      <TimeAgo ts={job.finished_at ?? job.started_at ?? job.run_at} />
                    </span>
                  </div>
                ))
              )}
            </section>
          </div>

          <div className="activity-popover-foot">
            <button className="btn sm ghost" onClick={openActivity}>View activity</button>
            <button className="btn sm ghost" onClick={openJobs}>View jobs</button>
          </div>
        </div>
      )}
    </div>
  );
}
