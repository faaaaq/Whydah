import type { Db } from "../db/index.js";
import type { Logger } from "../lib/logger.js";
import type { EventBus, EventEnvelope } from "../lib/events.js";
import { ulid } from "../lib/ids.js";
import type { FilterCondition, FilterNode } from "../announce/filter.js";

/**
 * Automation engine (spec §22). Rules bind an event trigger to a condition
 * tree and an ordered list of actions. Dry-run mode records what *would* have
 * happened without side effects; every run is recorded in `activity`.
 */

export type TriggerType =
  | "movie.added"
  | "series.added"
  | "episode.aired"
  | "release.discovered"
  | "release.grabbed"
  | "download.started"
  | "download.completed"
  | "download.failed"
  | "media.imported"
  | "upgrade.available"
  | "vpn.disconnected"
  | "indexer.unavailable"
  | "disk.low"
  | "storage.threshold"
  | "seeding.limit.reached";

export type ActionType =
  | "monitor"
  | "unmonitor"
  | "search"
  | "grab"
  | "setDownloadPriority"
  | "applyTag"
  | "selectDownloadClient"
  | "applySeedingPolicy"
  | "notify"
  | "webhook"
  | "triggerRule";

export interface AutomationAction {
  type: ActionType;
  params: Record<string, unknown>;
}

export interface AutomationRule {
  id: string;
  name: string;
  triggerType: TriggerType;
  conditions: FilterNode | null;
  actions: AutomationAction[];
  enabled: boolean;
  dryRun: boolean;
  lastRunAt: number | null;
}

export interface ActionHandlers {
  monitor?(itemId: string, monitored: boolean): Promise<void>;
  search?(itemId: string): Promise<void>;
  grab?(itemId: string, params: Record<string, unknown>): Promise<void>;
  setDownloadPriority?(downloadId: string, priority: string): Promise<void>;
  applyTag?(itemId: string, tag: string): Promise<void>;
  selectDownloadClient?(itemId: string, clientId: string): Promise<void>;
  applySeedingPolicy?(downloadId: string, policyId: string): Promise<void>;
  notify?(title: string, message: string): Promise<void>;
  webhook?(url: string, payload: unknown): Promise<void>;
  triggerRule?(ruleId: string): Promise<void>;
}

export class AutomationEngine {
  private readonly unsubscribe: () => void;

  constructor(
    private readonly deps: {
      db: Db;
      logger: Logger;
      events: EventBus;
      handlers: ActionHandlers;
    },
  ) {
    this.unsubscribe = this.deps.events.onAny((event) => void this.handleEvent(event));
  }

  stop(): void {
    this.unsubscribe();
  }

  async list(): Promise<AutomationRule[]> {
    const rows = await this.deps.db.raw.all<Record<string, unknown>>(`SELECT * FROM automation_rules ORDER BY name`);
    return rows.map((r) => ({
      id: String(r.id),
      name: String(r.name),
      triggerType: String(r.trigger_type) as TriggerType,
      conditions: r.conditions ? JSON.parse(String(r.conditions)) : null,
      actions: r.actions ? JSON.parse(String(r.actions)) : [],
      enabled: !!r.enabled,
      dryRun: !!r.dry_run,
      lastRunAt: r.last_run_at ? Number(r.last_run_at) : null,
    }));
  }

  async save(input: Partial<AutomationRule> & { name: string; triggerType: TriggerType }): Promise<{ id: string }> {
    const id = input.id ?? ulid();
    await this.deps.db.raw.run(
      `INSERT INTO automation_rules (id, name, trigger_type, conditions, actions, enabled, dry_run) VALUES (?, ?, ?, ?, ?, ?, ?)
       ON CONFLICT(id) DO UPDATE SET name = excluded.name, trigger_type = excluded.trigger_type, conditions = excluded.conditions,
         actions = excluded.actions, enabled = excluded.enabled, dry_run = excluded.dry_run`,
      [id, input.name, input.triggerType, input.conditions ? JSON.stringify(input.conditions) : null, JSON.stringify(input.actions ?? []), input.enabled === false ? 0 : 1, input.dryRun ? 1 : 0],
    );
    return { id };
  }

  async delete(id: string): Promise<void> {
    await this.deps.db.raw.run(`DELETE FROM automation_rules WHERE id = ?`, [id]);
  }

  private async handleEvent(event: EventEnvelope): Promise<void> {
    const rules = (await this.list()).filter((r) => r.enabled && r.triggerType === event.type);
    if (rules.length === 0) return;
    for (const rule of rules) {
      const context = { ...(event.payload as Record<string, unknown>), eventType: event.type };
      if (rule.conditions && !conditionsMatch(rule.conditions, context)) continue;
      await this.runRule(rule, context);
    }
  }

  /** Executes a rule against a context (also used by dry-run and tests). */
  async runRule(rule: AutomationRule, context: Record<string, unknown>): Promise<{ executed: string[]; skipped: string[] }> {
    const executed: string[] = [];
    const skipped: string[] = [];
    for (const action of rule.actions) {
      const label = `${action.type} ${JSON.stringify(action.params)}`;
      if (rule.dryRun) {
        skipped.push(label);
        continue;
      }
      try {
        await this.execute(action, context);
        executed.push(label);
      } catch (err) {
        skipped.push(`${label} (failed: ${(err as Error).message})`);
        this.deps.logger.warn({ rule: rule.name, action: action.type, err }, "automation action failed");
      }
    }
    await this.deps.db.raw.run(`UPDATE automation_rules SET last_run_at = ? WHERE id = ?`, [Date.now(), rule.id]);
    await this.deps.db.raw.run(
      `INSERT INTO activity (id, at, level, category, title, message, item_id) VALUES (?, ?, ?, 'automation', ?, ?, ?)`,
      [ulid(), Date.now(), skipped.length && !executed.length ? "warn" : "info", `${rule.dryRun ? "[dry run] " : ""}${rule.name}`, `triggered by ${String(context.eventType ?? "manual")}; executed: ${executed.join(", ") || "none"}`, (context.itemId as string) ?? null],
    );
    return { executed, skipped };
  }

  private async execute(action: AutomationAction, context: Record<string, unknown>): Promise<void> {
    const h = this.deps.handlers;
    const itemId = (context.itemId as string) ?? (action.params.itemId as string);
    switch (action.type) {
      case "monitor":
        if (!itemId || !h.monitor) throw new Error("monitor requires an item");
        await h.monitor(itemId, action.params.monitored !== false);
        return;
      case "unmonitor":
        if (!itemId || !h.monitor) throw new Error("unmonitor requires an item");
        await h.monitor(itemId, false);
        return;
      case "search":
        if (!itemId || !h.search) throw new Error("search requires an item");
        await h.search(itemId);
        return;
      case "grab":
        if (!itemId || !h.grab) throw new Error("grab requires an item");
        await h.grab(itemId, action.params);
        return;
      case "setDownloadPriority":
        if (!h.setDownloadPriority) throw new Error("priority handler missing");
        await h.setDownloadPriority(String(context.downloadId ?? action.params.downloadId), String(action.params.priority ?? "normal"));
        return;
      case "applyTag":
        if (!itemId || !h.applyTag) throw new Error("tag handler missing");
        await h.applyTag(itemId, String(action.params.tag ?? "automated"));
        return;
      case "selectDownloadClient":
        if (!itemId || !h.selectDownloadClient) throw new Error("client selection handler missing");
        await h.selectDownloadClient(itemId, String(action.params.clientId));
        return;
      case "applySeedingPolicy":
        if (!h.applySeedingPolicy) throw new Error("seeding handler missing");
        await h.applySeedingPolicy(String(context.downloadId ?? action.params.downloadId), String(action.params.policyId));
        return;
      case "notify":
        if (!h.notify) throw new Error("notify handler missing");
        await h.notify(String(action.params.title ?? "Whydah automation"), String(action.params.message ?? JSON.stringify(context)));
        return;
      case "webhook":
        if (!h.webhook) throw new Error("webhook handler missing");
        await h.webhook(String(action.params.url), context);
        return;
      case "triggerRule":
        if (!h.triggerRule) throw new Error("rule chaining handler missing");
        await h.triggerRule(String(action.params.ruleId));
        return;
      default:
        throw new Error(`Unknown action ${(action as { type: string }).type}`);
    }
  }
}

/** Automation conditions may reference any flat context field, not just release fields. */
export interface AutomationConditionNode {
  type: "condition";
  field: string;
  operator: FilterCondition["operator"];
  value: FilterCondition["value"];
}
/** Condition tree for automation rules. */
export type AutomationCondition = AutomationConditionNode | AutomationGroup;
export interface AutomationGroup {
  type: "group";
  logic: "and" | "or";
  children: AutomationCondition[];
  negate?: boolean;
}

/** Evaluates a condition tree against a flat context object. */
export function conditionsMatch(node: AutomationCondition, context: Record<string, unknown>): boolean {
  if (node.type === "condition") return conditionMatches(node, context);
  const results = node.children.map((child) => conditionsMatch(child, context));
  const value = node.logic === "and" ? results.every(Boolean) : results.some(Boolean);
  return node.negate ? !value : value;
}

function conditionMatches(cond: AutomationConditionNode, context: Record<string, unknown>): boolean {
  const actual = context[cond.field];
  const expected = cond.value;
  const actualStr = Array.isArray(actual) ? actual.join(",") : String(actual ?? "").toLowerCase();
  const expectedArr = Array.isArray(expected) ? expected.map(String) : [String(expected)];
  switch (cond.operator) {
    case "is":
      return Array.isArray(actual) ? expectedArr.some((e) => actual.map(String).includes(e)) : actualStr === expectedArr[0]!.toLowerCase();
    case "isNot":
      return actualStr !== expectedArr[0]!.toLowerCase();
    case "contains":
      return actualStr.includes(expectedArr[0]!.toLowerCase());
    case "notContains":
      return !actualStr.includes(expectedArr[0]!.toLowerCase());
    case "matches":
      try {
        return new RegExp(String(expected), "i").test(actualStr);
      } catch {
        return false;
      }
    case "greaterThan":
      return Number(actual) > Number(expected);
    case "lessThan":
      return Number(actual) < Number(expected);
    case "in":
      return expectedArr.map((e) => e.toLowerCase()).includes(actualStr);
    case "notIn":
      return !expectedArr.map((e) => e.toLowerCase()).includes(actualStr);
  }
}

export const TRIGGER_CATALOG: { type: TriggerType; label: string; description: string }[] = [
  { type: "movie.added", label: "Movie added", description: "A movie was added to the library" },
  { type: "series.added", label: "Series added", description: "A series was added to the library" },
  { type: "episode.aired", label: "Episode aired", description: "An episode's air date passed" },
  { type: "release.discovered", label: "Release discovered", description: "A release appeared in a feed" },
  { type: "release.grabbed", label: "Release grabbed", description: "A release was sent to a download client" },
  { type: "download.started", label: "Download started", description: "A download began" },
  { type: "download.completed", label: "Download completed", description: "A download finished" },
  { type: "download.failed", label: "Download failed", description: "A download failed" },
  { type: "media.imported", label: "Media imported", description: "A file was imported into the library" },
  { type: "upgrade.available", label: "Upgrade available", description: "A better release exists" },
  { type: "vpn.disconnected", label: "VPN disconnected", description: "The VPN tunnel dropped" },
  { type: "indexer.unavailable", label: "Indexer unavailable", description: "An indexer failed a health check" },
  { type: "disk.low", label: "Disk space low", description: "Free space fell below the threshold" },
  { type: "storage.threshold", label: "Storage threshold", description: "A root folder crossed its quota" },
  { type: "seeding.limit.reached", label: "Seeding limit reached", description: "A seeding policy was satisfied" },
];

export const ACTION_CATALOG: { type: ActionType; label: string; params: string[] }[] = [
  { type: "monitor", label: "Start monitoring", params: [] },
  { type: "unmonitor", label: "Stop monitoring", params: [] },
  { type: "search", label: "Search for releases", params: [] },
  { type: "grab", label: "Grab release", params: ["releaseTitle"] },
  { type: "setDownloadPriority", label: "Set download priority", params: ["priority"] },
  { type: "applyTag", label: "Apply tag", params: ["tag"] },
  { type: "selectDownloadClient", label: "Select download client", params: ["clientId"] },
  { type: "applySeedingPolicy", label: "Apply seeding policy", params: ["policyId"] },
  { type: "notify", label: "Send notification", params: ["title", "message"] },
  { type: "webhook", label: "Call webhook", params: ["url"] },
  { type: "triggerRule", label: "Trigger another rule", params: ["ruleId"] },
];
