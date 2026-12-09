import { useMemo, useState } from "react";
import { api, useApi, useMutate } from "../api.js";
import { navigate } from "../App.js";
import { IconCalendar, IconChevron, IconRefresh } from "../components/icons.js";
import { Badge, ConfirmDialog, Empty, Loading, PageHead, Panel, useToast } from "../components/ui.js";
import { usePersistedState } from "../usePersistedState.js";
import { useLibraryKinds } from "../modules.js";

type Kind = "movie" | "series" | "anime";
type ReleaseType = "theatrical" | "digital" | "physical";

function isKindList(value: unknown): value is Kind[] {
  return (
    Array.isArray(value) &&
    value.length > 0 &&
    value.every((kind) => kind === "movie" || kind === "series" || kind === "anime")
  );
}

function isBoolean(value: unknown): value is boolean {
  return typeof value === "boolean";
}

interface CalendarEvent {
  kind: Kind;
  itemId: string;
  title: string;
  date: number;
  monitored: boolean;
  hasFile: boolean;
  poster?: string;
  season?: number;
  episode?: number;
  episodeTitle?: string;
  seasonFinale?: boolean;
  seriesFinale?: boolean;
  releaseType?: ReleaseType;
  timeKnown: boolean;
  status: string;
}

const RELEASE_LABEL: Record<ReleaseType, string> = {  theatrical: "Theatrical",
  digital: "Digital / streaming",
  physical: "Blu-ray / physical",
};
const RELEASE_SHORT: Record<ReleaseType, string> = {
  theatrical: "Theatrical",
  digital: "Streaming",
  physical: "Blu-ray",
};
const WEEKDAYS = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"];

function pad(value: number): string {
  return String(value).padStart(2, "0");
}

function localKey(date: Date): string {
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}`;
}

function utcKey(date: Date): string {
  return `${date.getUTCFullYear()}-${pad(date.getUTCMonth() + 1)}-${pad(date.getUTCDate())}`;
}

function eventKey(event: CalendarEvent): string {
  const date = new Date(event.date);
  return event.timeKnown ? localKey(date) : utcKey(date);
}

function eventTime(event: CalendarEvent): string | null {
  if (!event.timeKnown) return null;
  return new Date(event.date).toLocaleTimeString([], { hour: "numeric", minute: "2-digit" });
}

function eventTimeLabel(event: CalendarEvent): string {
  return eventTime(event) ?? (event.releaseType ? RELEASE_LABEL[event.releaseType] : "Air time not available");
}

function episodeCode(event: CalendarEvent): string | null {
  if (event.season === undefined || event.episode === undefined) return null;
  return `S${pad(event.season)}E${pad(event.episode)}`;
}

export function CalendarPage({ canManage = true }: { canManage?: boolean }) {
  const today = new Date();
  const availableKinds = useLibraryKinds();
  const availableIds = useMemo(() => availableKinds.map((kind) => kind.id) as Kind[], [availableKinds]);
  const labelFor = (kind: Kind) => availableKinds.find((entry) => entry.id === kind)?.label ?? kind;
  const pathFor = (kind: Kind) => availableKinds.find((entry) => entry.id === kind)?.route ?? kind;
  const [cursor, setCursor] = useState(() => new Date(today.getFullYear(), today.getMonth(), 1));
  const [selectedDate, setSelectedDate] = useState(() => new Date(today.getFullYear(), today.getMonth(), today.getDate()));
  const [savedKinds, setSavedKinds] = usePersistedState<Kind[]>("whydah-calendar-kinds", availableIds, isKindList);
  const kinds = useMemo(() => new Set(savedKinds.filter((kind) => availableIds.includes(kind))), [savedKinds, availableIds]);
  const [monitoredOnly, setMonitoredOnly] = usePersistedState<boolean>("whydah-calendar-monitored-only", false, isBoolean);
  const [searchOpen, setSearchOpen] = useState(false);
  const toast = useToast();

  const gridStart = useMemo(() => {
    const first = new Date(cursor.getFullYear(), cursor.getMonth(), 1);
    return new Date(first.getFullYear(), first.getMonth(), 1 - first.getDay());
  }, [cursor]);
  const days = useMemo(
    () => Array.from({ length: 42 }, (_, i) => new Date(gridStart.getFullYear(), gridStart.getMonth(), gridStart.getDate() + i)),
    [gridStart],
  );
  const gridEnd = days[41]!;
  const query = useApi<CalendarEvent[]>(
    ["calendar", cursor.getFullYear(), cursor.getMonth(), [...kinds].sort().join(","), monitoredOnly],
    `/calendar?from=${Date.UTC(gridStart.getFullYear(), gridStart.getMonth(), gridStart.getDate() - 1)}&to=${Date.UTC(gridEnd.getFullYear(), gridEnd.getMonth(), gridEnd.getDate() + 2)}&kinds=${[...kinds].join(",")}${monitoredOnly ? "&monitored=true" : ""}`,
  );

  const searchMonitored = useMutate(
    async () => api<{ jobId: string | null; count: number }>("/library/search-monitored", { method: "POST", body: { kinds: [...kinds] } }),
    {
      invalidate: [["activity-feed"], ["jobs"], ["activity"]],
      onSuccess: (r) => {
        if (r.count === 0) toast("info", "No monitored items are eligible for search in these libraries");
        else toast("ok", `Search queued for ${r.count} monitored item${r.count === 1 ? "" : "s"} — progress appears in Activity`);
        setSearchOpen(false);
      },
      onError: (e) => toast("error", e.message),
    },
  );

  const byDay = useMemo(() => {
    const map = new Map<string, CalendarEvent[]>();
    for (const event of query.data ?? []) {
      const key = eventKey(event);
      map.set(key, [...(map.get(key) ?? []), event]);
    }
    for (const list of map.values()) list.sort((a, b) => a.date - b.date || a.title.localeCompare(b.title));
    return map;
  }, [query.data]);

  const selectedKey = localKey(selectedDate);
  const selectedEvents = byDay.get(selectedKey) ?? [];

  const changeMonth = (delta: number) => {
    const next = new Date(cursor.getFullYear(), cursor.getMonth() + delta, 1);
    setCursor(next);
    setSelectedDate(next);
  };
  const goToday = () => {
    const now = new Date();
    setCursor(new Date(now.getFullYear(), now.getMonth(), 1));
    setSelectedDate(new Date(now.getFullYear(), now.getMonth(), now.getDate()));
  };
  const toggleKind = (kind: Kind) => {
    setSavedKinds((prev) => {
      if (prev.length === 1 && prev[0] === kind) return prev;
      return prev.includes(kind) ? prev.filter((k) => k !== kind) : [...prev, kind];
    });
  };
  const openItem = (event: CalendarEvent) => navigate(`/${pathFor(event.kind)}/${event.itemId}`);

  return (
    <>
      <PageHead
        title={<span className="row" style={{ gap: 8 }}><IconCalendar size={20} /> Calendar</span>}
        sub={cursor.toLocaleDateString([], { month: "long", year: "numeric" })}
        actions={
          <>
            {canManage && <button className="btn" onClick={() => setSearchOpen(true)}><IconRefresh size={14} /> Search monitored</button>}
            <button className="btn ghost icon" onClick={() => changeMonth(-1)} aria-label="Previous month"><IconChevron size={15} style={{ transform: "rotate(180deg)" }} /></button>
            <button className="btn" onClick={goToday}>Today</button>
            <button className="btn ghost icon" onClick={() => changeMonth(1)} aria-label="Next month"><IconChevron size={15} /></button>
          </>
        }
      />

      <div className="calendar-filters">
        <span className="small dim">Libraries</span>
        {availableKinds.map((kind) => (
          <label key={kind.id} className="checkbox small">
            <input type="checkbox" checked={kinds.has(kind.id as Kind)} onChange={() => toggleKind(kind.id as Kind)} />
            {kind.label}
          </label>
        ))}
        <label className="checkbox small" style={{ marginLeft: 8 }}>
          <input type="checkbox" checked={monitoredOnly} onChange={(e) => setMonitoredOnly(e.target.checked)} />
          Monitored only
        </label>
        <div className="spacer" />
        <span className="small dim">{query.data?.length ?? 0} events this view</span>
      </div>

      <div className="calendar-legend" role="group" aria-label="Calendar legend">
        <span className="calendar-legend-label">Type</span>
        {availableKinds.map((kind) => (
          <span key={kind.id} className="calendar-legend-item" title={`${kind.label} left border`}>
            <span className={`calendar-legend-swatch ${kind.id}`} aria-hidden="true" />
            {kind.label}
          </span>
        ))}
        <span className="calendar-legend-sep" aria-hidden="true" />
        <span className="calendar-legend-label">Status</span>
        <span className="calendar-legend-item" title="Warm background and warning dot: no file on disk">
          <span className="calendar-legend-status missing" aria-hidden="true" />
          Missing
        </span>
        <span className="calendar-legend-item" title="Normal background and gray dot: file is on disk">
          <span className="calendar-legend-status on-disk" aria-hidden="true" />
          On disk
        </span>
        <span className="calendar-legend-sep" aria-hidden="true" />
        <span className="calendar-legend-label">Finale</span>
        <span className="calendar-legend-item"><span className="calendar-event-mark">F</span>Season</span>
        <span className="calendar-legend-item"><span className="calendar-event-mark">SF</span>Series</span>
      </div>

      <Panel flush>
        <div className="calendar-weekdays">
          {WEEKDAYS.map((day) => <div key={day} className="calendar-weekday">{day}</div>)}
        </div>
        <div className="calendar-grid">
          {days.map((day) => {
            const key = localKey(day);
            const events = byDay.get(key) ?? [];
            const inMonth = day.getMonth() === cursor.getMonth();
            const isToday = localKey(day) === localKey(today);
            const isSelected = key === selectedKey;
            return (
              <button
                key={key}
                className={`calendar-day ${inMonth ? "" : "outside"} ${isToday ? "today" : ""} ${isSelected ? "selected" : ""}`}
                onClick={() => setSelectedDate(new Date(day.getFullYear(), day.getMonth(), day.getDate()))}
              >
                <div className="calendar-day-head">
                  <span className="calendar-day-number">{day.getDate()}</span>
                  {events.length > 0 && <span className="calendar-day-count">{events.length}</span>}
                </div>
                <div className="calendar-day-events">
                  {events.map((event, index) => {
                    const finale = event.seriesFinale ? "Series finale" : event.seasonFinale ? "Season finale" : null;
                    return (
                      <span
                        key={`${event.itemId}-${event.releaseType ?? "episode"}-${index}`}
                        className={`calendar-event ${event.kind} ${event.hasFile ? "has-file" : "missing"}`}
                        onClick={(e) => { e.stopPropagation(); openItem(event); }}
                        title={`${event.releaseType ? RELEASE_LABEL[event.releaseType] : eventTimeLabel(event)} · ${event.title}${finale ? ` · ${finale}` : ""}`}
                      >
                        {event.releaseType ? (
                          <span className="calendar-event-time">{RELEASE_SHORT[event.releaseType]}</span>
                        ) : event.timeKnown ? (
                          <span className="calendar-event-time">{eventTime(event)}</span>
                        ) : null}
                        <span className="calendar-event-title truncate">{event.title}</span>
                        <span
                          className={`calendar-event-status ${event.hasFile ? "on-disk" : "missing"}`}
                          title={event.hasFile ? "On disk" : "Missing"}
                          aria-label={event.hasFile ? "On disk" : "Missing"}
                        />
                        {event.seriesFinale ? <span className="calendar-event-mark">SF</span> : event.seasonFinale ? <span className="calendar-event-mark">F</span> : null}
                      </span>
                    );
                  })}
                </div>
              </button>
            );
          })}
        </div>
      </Panel>

      <div style={{ height: 16 }} />
      <Panel
        title={selectedDate.toLocaleDateString([], { weekday: "long", month: "long", day: "numeric", year: "numeric" })}
        actions={<Badge>{selectedEvents.length} event{selectedEvents.length === 1 ? "" : "s"}</Badge>}
      >
        {query.isLoading ? <Loading rows={2} /> : selectedEvents.length === 0 ? (
          <Empty title="Nothing scheduled">No episodes or movie releases for this day with the current filters.</Empty>
        ) : (
          <div className="calendar-agenda">
            {selectedEvents.map((event, index) => (
              <button
                key={`${event.itemId}-${event.releaseType ?? "episode"}-${index}`}
                className="calendar-agenda-item"
                onClick={() => openItem(event)}
              >
                <div className="calendar-agenda-poster">
                  {event.poster ? <img src={event.poster} alt="" loading="lazy" /> : <span>{event.title.slice(0, 1)}</span>}
                </div>
                <div className="calendar-agenda-time">
                  {event.timeKnown ? (
                    <>
                      <strong>{eventTime(event)}</strong>
                      <span className="small dim">local time</span>
                    </>
                  ) : (
                    <>
                      <strong>—</strong>
                      <span className="small dim">{event.kind === "movie" ? "release date" : "time not available"}</span>
                    </>
                  )}
                </div>
                <div className="col" style={{ minWidth: 0, flex: 1, gap: 3 }}>
                  <div className="row" style={{ gap: 8 }}>
                    <span className="calendar-agenda-title truncate">{event.title}</span>
                    <Badge>{labelFor(event.kind)}</Badge>
                  </div>
                  <div className="small dim truncate">
                    {episodeCode(event) ? `${episodeCode(event)} · ${event.episodeTitle ?? "Episode"}` : RELEASE_LABEL[event.releaseType ?? "digital"]}
                  </div>
                  <div className="row" style={{ gap: 6, flexWrap: "wrap" }}>
                    {event.hasFile ? <Badge tone="ok">on disk</Badge> : <Badge tone="warn">missing</Badge>}
                    {!event.monitored && canManage && <Badge>unmonitored</Badge>}
                    {event.seriesFinale ? <Badge tone="accent">series finale</Badge> : event.seasonFinale ? <Badge tone="accent">season finale</Badge> : null}
                    {event.releaseType && <Badge>{RELEASE_LABEL[event.releaseType]}</Badge>}
                  </div>
                </div>
              </button>
            ))}
          </div>
        )}
      </Panel>

      {searchOpen && (
        <ConfirmDialog
          title="Search all monitored items?"
          confirmLabel="Search monitored"
          message={
            <>
              <p>
                Queues a background search for every monitored item in{" "}
                <strong>{[...kinds].map((kind) => labelFor(kind)).join(", ")}</strong>.
              </p>
              <p style={{ marginTop: 8 }}>
                TV shows and anime need missing aired episodes; monitored movies already on disk may also
                search for upgrades. Future unaired episodes are skipped. Progress appears in the Activity
                widget at the top of the page.
              </p>
            </>
          }
          onConfirm={() => searchMonitored.mutate(undefined)}
          onCancel={() => setSearchOpen(false)}
        />
      )}
    </>
  );
}
