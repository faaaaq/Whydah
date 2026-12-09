import { useState } from "react";
import { api, useApi, useMutate } from "../api.js";
import { Badge, ConfirmDialog, Empty, Loading, Modal, useToast } from "./ui.js";
import { IconPlus, IconTrash } from "./icons.js";

export interface SeedCondition {
  metric: "ratio" | "time" | "uploaded";
  value: number;
}

export interface SeedingPolicy {
  id: string;
  name: string;
  enabled: boolean;
  appliesTo: "any" | "public" | "private" | "category" | "tracker" | "torrent";
  match?: { categories?: string[]; trackers?: string[]; infoHashes?: string[] } | null;
  conditions: { logic: "all" | "any"; items: SeedCondition[] } | null;
  action: "pause" | "stop" | "remove" | "keep";
  priority: number;
}

const SCOPE_LABEL: Record<SeedingPolicy["appliesTo"], string> = {
  any: "All torrents",
  public: "Public trackers",
  private: "Private trackers",
  category: "Category",
  tracker: "Tracker",
  torrent: "Specific torrent",
};

function metricLabel(metric: SeedCondition["metric"]): string {
  return metric === "ratio" ? "ratio" : metric === "time" ? "hours seeded" : "uploaded";
}

function metricValue(value: number, metric: SeedCondition["metric"]): string {
  if (metric === "ratio") return value.toFixed(2);
  if (metric === "time") return `${value}h`;
  return `${(value / 1024 ** 3).toFixed(2)} GiB`;
}

export function conditionSummary(policy: SeedingPolicy): string {
  if (!policy.conditions || policy.conditions.items.length === 0) return "At completion";
  return policy.conditions.items
    .map((item) => `${metricLabel(item.metric)} ≥ ${metricValue(item.value, item.metric)}`)
    .join(policy.conditions.logic === "all" ? " AND " : " OR ");
}

function publicPolicyFrom(policies: SeedingPolicy[]): SeedingPolicy | undefined {
  return policies.find((p) => p.appliesTo === "public" && p.action === "pause");
}

/** Compact switch used in the Torrents sidebar and the rules dialog. */
export function PublicPauseToggle({ compact = false }: { compact?: boolean } = {}) {
  const toast = useToast();
  const policies = useApi<SeedingPolicy[]>(["seeding-policies"], "/config/seeding-policies");
  const save = useMutate(
    async (policy: SeedingPolicy) => api("/config/seeding-policies", { method: "POST", body: policy }),
    {
      invalidate: [["seeding-policies"]],
      onSuccess: () => toast("ok", "Public tracker rule updated"),
      onError: (e) => toast("error", e.message),
    },
  );
  const policy = publicPolicyFrom(policies.data ?? []);
  const enabled = policy?.enabled ?? false;
  const toggle = () => {
    if (policy) save.mutate({ ...policy, enabled: !enabled });
    else
      save.mutate({
        id: "",
        name: "Public trackers – pause on completion",
        enabled: true,
        appliesTo: "public",
        match: null,
        conditions: null,
        action: "pause",
        priority: 50,
      });
  };
  return (
    <div className="seed-quick-toggle">
      <span className="seed-quick-label" title="Pause torrents from public trackers when they finish downloading">
        {compact ? "Auto-pause public" : "Auto-pause public trackers"}
      </span>
      <label className="switch" title="Pause torrents from public trackers when they finish downloading">
        <input
          type="checkbox"
          checked={enabled}
          disabled={policies.isLoading || save.isPending}
          onChange={toggle}
          aria-label="Auto-pause public trackers when they finish downloading"
        />
        <span className="switch-track" aria-hidden="true" />
      </label>
    </div>
  );
}

export function SeedingRulesModal({ onClose }: { onClose: () => void }) {
  const toast = useToast();
  const policies = useApi<SeedingPolicy[]>(["seeding-policies"], "/config/seeding-policies");
  const [editing, setEditing] = useState<SeedingPolicy | null>(null);
  const [deleting, setDeleting] = useState<SeedingPolicy | null>(null);
  const save = useMutate(
    async (policy: SeedingPolicy) => api<{ id: string }>("/config/seeding-policies", { method: "POST", body: policy }),
    { invalidate: [["seeding-policies"]], onError: (e) => toast("error", e.message) },
  );
  const remove = useMutate(async (id: string) => api(`/config/seeding-policies/${id}`, { method: "DELETE" }), {
    invalidate: [["seeding-policies"]],
    onSuccess: () => { toast("ok", "Seeding rule deleted"); setDeleting(null); },
    onError: (e) => toast("error", e.message),
  });

  return (
    <Modal
      wide
      title={editing ? (editing.id ? "Edit seeding rule" : "New seeding rule") : "Seeding rules"}
      onClose={editing ? () => setEditing(null) : onClose}
      footer={editing ? undefined : <button className="btn primary" onClick={onClose}>Done</button>}
    >
      {editing ? (
        <PolicyEditor
          policy={editing}
          onCancel={() => setEditing(null)}
          onSaved={() => { setEditing(null); policies.refetch(); }}
        />
      ) : (
        <>
          <div className="rule-callout">
            <PublicPauseToggle />
          </div>
          <p className="hint" style={{ margin: "10px 0 14px" }}>
            Rules are evaluated in priority order; the first applicable rule governs a torrent. Ratio, seeding time and uploaded bytes
            combine with AND/OR. Public-only rules never apply to private torrents.
          </p>
          {policies.isLoading ? <Loading rows={3} /> : (policies.data ?? []).length === 0 ? (
            <Empty title="No seeding rules">Add a rule to pause or stop torrents after a ratio, seeding time or upload amount.</Empty>
          ) : (
            <table className="table compact rule-table">
              <thead>
                <tr><th>On</th><th>Rule</th><th>Scope</th><th>Condition</th><th>Action</th><th className="right">Priority</th><th></th></tr>
              </thead>
              <tbody>
                {(policies.data ?? []).map((policy) => (
                  <tr key={policy.id}>
                    <td>
                      <input
                        type="checkbox"
                        checked={policy.enabled}
                        onChange={() => save.mutate({ ...policy, enabled: !policy.enabled })}
                        aria-label={`Enable ${policy.name}`}
                      />
                    </td>
                    <td style={{ fontWeight: 500 }}>{policy.name}</td>
                    <td><Badge>{SCOPE_LABEL[policy.appliesTo]}</Badge></td>
                    <td className="small">{conditionSummary(policy)}</td>
                    <td><Badge tone={policy.action === "keep" ? undefined : policy.action === "remove" ? "danger" : "accent"}>{policy.action}</Badge></td>
                    <td className="right num">{policy.priority}</td>
                    <td className="right">
                      <div className="row" style={{ justifyContent: "flex-end" }}>
                        <button className="btn sm" onClick={() => setEditing(policy)}>Edit</button>
                        <button className="btn ghost icon sm" title="Delete" onClick={() => setDeleting(policy)}><IconTrash size={13} /></button>
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
          <div className="form-actions">
            <button className="btn" onClick={() => setEditing(blankPolicy())}><IconPlus size={13} /> New rule</button>
          </div>
          {deleting && (
            <ConfirmDialog
              title="Delete seeding rule?"
              danger
              confirmLabel="Delete"
              message={<>Delete <strong>{deleting.name}</strong>? Torrents it governed will fall back to the next applicable rule.</>}
              onCancel={() => setDeleting(null)}
              onConfirm={() => remove.mutate(deleting.id)}
            />
          )}
        </>
      )}
    </Modal>
  );
}

function blankPolicy(): SeedingPolicy {
  return {
    id: "",
    name: "",
    enabled: true,
    appliesTo: "private",
    match: null,
    conditions: { logic: "any", items: [{ metric: "ratio", value: 2 }] },
    action: "pause",
    priority: 10,
  };
}

function PolicyEditor({ policy, onCancel, onSaved }: { policy: SeedingPolicy; onCancel: () => void; onSaved: () => void }) {
  const toast = useToast();
  const [form, setForm] = useState<SeedingPolicy>({ ...policy });
  const [conditions, setConditions] = useState<SeedCondition[]>(policy.conditions?.items ?? []);
  const [conditionError, setConditionError] = useState<string | null>(null);
  const matchText = (kind: "categories" | "trackers" | "infoHashes") => (form.match?.[kind] ?? []).join(", ");
  const save = useMutate(
    async () =>
      api<{ id: string }>("/config/seeding-policies", {
        method: "POST",
        body: { ...form, conditions: conditions.length ? { logic: form.conditions?.logic ?? "any", items: conditions } : null },
      }),
    {
      invalidate: [["seeding-policies"]],
      onSuccess: () => { toast("ok", "Seeding rule saved"); onSaved(); },
      onError: (e) => toast("error", e.message),
    },
  );
  const setCondition = (index: number, patch: Partial<SeedCondition>) =>
    setConditions((items) => items.map((item, i) => (i === index ? { ...item, ...patch } : item)));
  const submit = () => {
    if (!form.name.trim()) return toast("error", "Give the rule a name");
    if (conditions.some((c) => !Number.isFinite(c.value) || c.value < 0)) {
      setConditionError("Every condition needs a non-negative value");
      return;
    }
    const hasMatch = (form.match?.categories?.length ?? 0) + (form.match?.trackers?.length ?? 0) + (form.match?.infoHashes?.length ?? 0) > 0;
    if (["category", "tracker", "torrent"].includes(form.appliesTo) && !hasMatch) {
      setConditionError("This scope needs at least one match value");
      return;
    }
    setConditionError(null);
    save.mutate(undefined);
  };

  return (
    <div className="col" style={{ gap: 12 }}>
      <div className="form-row">
        <div className="field">
          <label>Rule name</label>
          <input className="input" value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} placeholder="e.g. Private trackers – ratio 2 or 48h" />
        </div>
        <div className="field" style={{ maxWidth: 110 }}>
          <label>Enabled</label>
          <label className="checkbox"><input type="checkbox" checked={form.enabled} onChange={(e) => setForm({ ...form, enabled: e.target.checked })} /> On</label>
        </div>
        <div className="field" style={{ maxWidth: 110 }}>
          <label>Priority</label>
          <input className="input" type="number" value={form.priority} onChange={(e) => setForm({ ...form, priority: Number(e.target.value) })} />
        </div>
      </div>
      <div className="form-row">
        <div className="field">
          <label>Applies to</label>
          <select
            className="select"
            value={form.appliesTo}
            onChange={(e) => {
              const appliesTo = e.target.value as SeedingPolicy["appliesTo"];
              const match = appliesTo === "category" ? { categories: [] } : appliesTo === "tracker" ? { trackers: [] } : appliesTo === "torrent" ? { infoHashes: [] } : null;
              setForm({ ...form, appliesTo, match });
            }}
          >
            {Object.entries(SCOPE_LABEL).map(([value, label]) => <option key={value} value={value}>{label}</option>)}
          </select>
        </div>
        <div className="field" style={{ maxWidth: 140 }}>
          <label>Action</label>
          <select className="select" value={form.action} onChange={(e) => setForm({ ...form, action: e.target.value as SeedingPolicy["action"] })}>
            <option value="pause">Pause</option>
            <option value="stop">Stop</option>
            <option value="remove">Remove torrent</option>
            <option value="keep">Keep (no action)</option>
          </select>
          <span className="hint">Remove keeps files on disk.</span>
        </div>
      </div>
      {form.appliesTo === "category" && (
        <div className="field">
          <label>Categories (comma separated)</label>
          <input className="input" value={matchText("categories")} onChange={(e) => setForm({ ...form, match: { categories: splitList(e.target.value) } })} placeholder="tv, movies" />
        </div>
      )}
      {form.appliesTo === "tracker" && (
        <div className="field">
          <label>Tracker hosts (comma separated)</label>
          <input className="input" value={matchText("trackers")} onChange={(e) => setForm({ ...form, match: { trackers: splitList(e.target.value) } })} placeholder="tracker.example.com" />
        </div>
      )}
      {form.appliesTo === "torrent" && (
        <div className="field">
          <label>Info hashes (comma separated)</label>
          <input className="input" value={matchText("infoHashes")} onChange={(e) => setForm({ ...form, match: { infoHashes: splitList(e.target.value) } })} placeholder="abcdef…" />
        </div>
      )}
      <div className="field">
        <label>Conditions</label>
        <div className="row" style={{ gap: 8, marginBottom: 8 }}>
          <select className="select" style={{ width: 130 }} value={form.conditions?.logic ?? "any"} onChange={(e) => setForm({ ...form, conditions: { logic: e.target.value as "all" | "any", items: conditions } })}>
            <option value="any">ANY (OR)</option>
            <option value="all">ALL (AND)</option>
          </select>
          <span className="hint">No conditions means the rule applies immediately.</span>
        </div>
        <div className="col" style={{ gap: 8 }}>
          {conditions.map((condition, index) => (
            <div className="row" key={index} style={{ gap: 8 }}>
              <select className="select" style={{ width: 170 }} value={condition.metric} onChange={(e) => {
                const metric = e.target.value as SeedCondition["metric"];
                setCondition(index, { metric, value: metric === "ratio" ? 2 : metric === "time" ? 48 : 10 * 1024 ** 3 });
              }}>
                <option value="ratio">Ratio</option>
                <option value="time">Seeding time (hours)</option>
                <option value="uploaded">Uploaded (GiB)</option>
              </select>
              <span className="small dim">reaches at least</span>
              <input
                className="input"
                type="number"
                step="0.01"
                style={{ width: 120 }}
                value={condition.metric === "uploaded" ? Number((condition.value / 1024 ** 3).toFixed(2)) : condition.value}
                onChange={(e) => {
                  const raw = Number(e.target.value);
                  setCondition(index, { value: condition.metric === "uploaded" ? raw * 1024 ** 3 : raw });
                }}
              />
              <span className="small dim">{condition.metric === "ratio" ? "ratio" : condition.metric === "time" ? "hours" : "GiB"}</span>
              <button className="btn ghost icon sm" onClick={() => setConditions((items) => items.filter((_, i) => i !== index))} title="Remove condition"><IconTrash size={13} /></button>
            </div>
          ))}
          <div>
            <button className="btn sm" onClick={() => setConditions((items) => [...items, { metric: "ratio", value: 2 }])}><IconPlus size={12} /> Add condition</button>
          </div>
        </div>
        {conditionError && <span className="hint" style={{ color: "var(--danger)" }}>{conditionError}</span>}
      </div>
      <div className="form-actions">
        <button className="btn" onClick={onCancel}>Cancel</button>
        <button className="btn primary" onClick={submit} disabled={save.isPending}>{save.isPending ? "Saving…" : "Save rule"}</button>
      </div>
    </div>
  );
}

function splitList(value: string): string[] {
  return value.split(",").map((v) => v.trim()).filter(Boolean);
}
