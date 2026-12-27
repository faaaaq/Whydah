import type { Db } from "../db/index.js";
import type { Logger } from "../lib/logger.js";
import type { EventBus } from "../lib/events.js";
import type { SecretBox } from "../lib/crypto.js";
import type { IndexerService } from "../indexers/service.js";
import type { IndexerResult } from "../indexers/types.js";
import { toParsedRelease } from "../indexers/release.js";
import type { AcquisitionService } from "../orchestration/acquisition.js";
import type { AnnouncedReleaseEvaluation, SearchService } from "../search/service.js";
import { matchTitle } from "../evaluation/matcher.js";
import { parseReleaseName } from "../release/parser.js";
import type { ParsedRelease } from "../release/types.js";
import { ulid } from "../lib/ids.js";
import { badRequest, notFound } from "../lib/errors.js";
import { IrcClient, parseAnnounceLine, type ParsedAnnounce } from "./irc.js";
import { ircPreset, presetNick, TRACKER_IRC_PRESETS, type TrackerIrcPreset } from "./presets.js";
import { evaluateFilter, FILTER_PRESETS, type FilterNode, type FilterResult } from "./filter.js";

/**
 * Announcement engine (the Autobrr role):
 *  - **IRC sources**: persistent connections to tracker announce channels;
 *    every line is parsed and evaluated, and matched releases are resolved to a
 *    real download through the tracker's own adapter (session-aware).
 *  - **RSS sources**: any configured indexer feed, polled on a schedule.
 *
 * Filters are nested AND/OR trees bound to sources, with actions (grab into an
 * item, grab standalone, notify), cooldowns, dedupe and a live feed.
 */

export type AnnounceSourceKind = "irc" | "rss";

export interface IrcSourceSettings {
  host: string;
  port?: number;
  tls?: boolean;
  nick?: string;
  channels: string[];
  /** Optional capture-group regex: (?<title>…), (?<category>…), (?<size>…). */
  regex?: string;
  indexerId?: string;
  /** Preset tracker id when the source was created from a tracker preset. */
  tracker?: string;
}

export interface RssSourceSettings {
  indexerId: string;
  /** Optional query for trackers whose feeds accept one (Nyaa). */
  query?: string;
}

export interface AnnounceSourceRecord {
  id: string;
  kind: AnnounceSourceKind;
  name: string;
  indexerId: string | null;
  settings: Record<string, unknown>;
  enabled: boolean;
  status: string;
  lastEventAt: number | null;
  lastError: string | null;
}

export interface AnnouncementAction {
  type: "grab" | "notify" | "assign" | "acquire";
  clientId?: string;
  itemId?: string;
}

interface FilterRow {
  id: string;
  name: string;
  enabled: boolean;
  sourceIds: string[];
  filter: FilterNode;
  action: AnnouncementAction;
  clientId: string | null;
  cooldownSec: number;
  dryRun: boolean;
}

export class AnnouncementService {
  private readonly clients = new Map<string, IrcClient>();
  private readonly reconnectTimers = new Map<string, NodeJS.Timeout>();
  private readonly reconnectAttempts = new Map<string, number>();
  private readonly lastAction = new Map<string, number>();
  private readonly seen = new Map<string, number>();
  private readonly searchFallback = new Map<string, number>();
  private stopping = false;
  private started = false;

  constructor(
    private readonly deps: {
      db: Db;
      logger: Logger;
      secrets: SecretBox;
      events?: EventBus;
      indexers: IndexerService;
      acquisition: AcquisitionService;
      /** The normal search evaluator, reused so announcements honor profiles. */
      search?: SearchService;
      /** Enqueues a scoped search when an announcement cannot be grabbed directly. */
      requestSearch?: (
        itemId: string,
        opts: { season?: number; episode?: number; scope?: "auto" | "series" | "season" | "episode" },
      ) => Promise<void>;
      notify?: (title: string, message: string) => Promise<void>;
    },
  ) {}

  // ── Sources ────────────────────────────────────────────────────────────

  /** Tracker IRC presets (server/port/channel knowledge shipped as data). */
  trackerPresets(): TrackerIrcPreset[] {
    return TRACKER_IRC_PRESETS;
  }

  /**
   * Probes a preset's candidate endpoints and returns the first that accepts a
   * connection, so users never have to guess TLS/port combinations.
   */
  async detectIrc(
    trackerId: string,
    options: { nick?: string } = {},
  ): Promise<{
    ok: boolean;
    host?: string;
    port?: number;
    tls?: boolean;
    channels?: string[];
    latencyMs: number;
    attempts: { port: number; tls: boolean; ok: boolean; error?: string; latencyMs: number }[];
  }> {
    const preset = ircPreset(trackerId);
    if (!preset) throw badRequest(`No IRC preset for tracker "${trackerId}"`);
    const attempts: { port: number; tls: boolean; ok: boolean; error?: string; latencyMs: number }[] = [];
    for (const candidate of preset.candidates) {
      const started = Date.now();
      const client = new IrcClient({
        host: preset.host,
        port: candidate.port,
        tls: candidate.tls,
        nick: options.nick ?? presetNick(preset, `${Date.now()}`),
        channels: preset.channels,
        onMessage: () => undefined,
        connectTimeoutMs: 10_000,
      });
      try {
        await client.connect();
        const latencyMs = Date.now() - started;
        attempts.push({ ...candidate, ok: true, latencyMs });
        client.close();
        return { ok: true, host: preset.host, ...candidate, channels: preset.channels, latencyMs, attempts };
      } catch (err) {
        attempts.push({ ...candidate, ok: false, error: (err as Error).message, latencyMs: Date.now() - started });
      } finally {
        client.close();
      }
    }
    return { ok: false, host: preset.host, channels: preset.channels, latencyMs: attempts.reduce((a, b) => a + b.latencyMs, 0), attempts };
  }

  /**
   * Ensures an IRC source exists for a tracker preset (called when an indexer
   * is added, so announcements work without a second setup step).
   */
  async ensureTrackerSource(trackerId: string): Promise<{ id: string; created: boolean }> {
    const preset = ircPreset(trackerId);
    if (!preset) throw badRequest(`No IRC preset for tracker "${trackerId}"`);
    const rows = await this.deps.db.raw.all<{ id: string }>(
      `SELECT id FROM announce_sources WHERE settings LIKE ?`,
      [`%"tracker":"${preset.id}"%`],
    );
    if (rows[0]) return { id: rows[0].id, created: false };
    const indexer = await this.deps.db.raw.get<{ id: string }>(`SELECT id FROM indexers WHERE kind = ? ORDER BY priority LIMIT 1`, [preset.id]);
    const primary = preset.candidates[0]!;
    const source = await this.saveSource({
      name: `${preset.name} IRC`,
      kind: "irc",
      tracker: preset.id,
      indexerId: indexer?.id ?? null,
      settings: {
        host: preset.host,
        port: primary.port,
        tls: primary.tls,
        nick: presetNick(preset, indexer?.id ?? preset.id),
        channels: preset.channels,
        indexerId: indexer?.id ?? undefined,
        regex: preset.regex,
      },
      enabled: true,
    });
    return { id: source.id, created: true };
  }

  async listSources(): Promise<(AnnounceSourceRecord & { hasSecrets: boolean })[]> {
    const rows = await this.deps.db.raw.all<Record<string, unknown>>(`SELECT * FROM announce_sources ORDER BY kind, name`);
    return rows.map((row) => ({
      id: String(row.id),
      kind: String(row.kind) as AnnounceSourceKind,
      name: String(row.name),
      indexerId: (row.indexer_id as string) ?? null,
      settings: row.settings ? JSON.parse(String(row.settings)) : {},
      enabled: !!row.enabled,
      status: String(row.status ?? "idle"),
      lastEventAt: row.last_event_at ? Number(row.last_event_at) : null,
      lastError: (row.last_error as string) ?? null,
      hasSecrets: !!row.settings_enc,
    }));
  }

  async saveSource(input: {
    id?: string;
    name: string;
    kind: AnnounceSourceKind;
    /** Preset tracker id (iptorrents); connection details are filled in. */
    tracker?: string;
    indexerId?: string | null;
    settings: Record<string, unknown>;
    secrets?: { serverPassword?: string; nickservPassword?: string };
    enabled?: boolean;
  }): Promise<AnnounceSourceRecord> {
    const preset = ircPreset(input.tracker);
    if (preset) {
      const primary = preset.candidates[0]!;
      const boundIndexer =
        input.indexerId ??
        (input.settings.indexerId as string | undefined) ??
        (await this.deps.db.raw.get<{ id: string }>(`SELECT id FROM indexers WHERE kind = ? ORDER BY priority LIMIT 1`, [preset.id]))?.id;
      input = {
        ...input,
        name: input.name?.trim() ? input.name : `${preset.name} IRC`,
        indexerId: boundIndexer ?? null,
        settings: {
          host: preset.host,
          port: primary.port,
          tls: primary.tls,
          nick: presetNick(preset, boundIndexer ?? preset.id),
          channels: preset.channels,
          regex: preset.regex,
          ...input.settings,
          tracker: preset.id,
          ...(boundIndexer ? { indexerId: boundIndexer } : {}),
        },
      };
    }
    if (!input.name?.trim()) throw badRequest("Source name is required");
    if (input.kind === "irc" && !(input.settings as unknown as IrcSourceSettings).host) {
      throw badRequest("IRC sources need a server host");
    }
    if (input.kind === "irc" && ((input.settings as unknown as IrcSourceSettings).channels ?? []).length === 0) {
      throw badRequest("IRC sources need at least one channel");
    }
    if (input.kind === "rss" && !(input.settings as unknown as RssSourceSettings).indexerId && !input.indexerId) {
      throw badRequest("RSS sources need an indexer");
    }
    const id = input.id ?? ulid();
    const secretsEnc = input.secrets ? this.deps.secrets.encryptJson(input.secrets) : null;
    const existing = await this.deps.db.raw.get<{ id: string }>(`SELECT id FROM announce_sources WHERE id = ?`, [id]);
    if (existing) {
      await this.deps.db.raw.run(
        `UPDATE announce_sources SET kind = ?, name = ?, indexer_id = ?, settings = ?, settings_enc = COALESCE(?, settings_enc), enabled = ? WHERE id = ?`,
        [input.kind, input.name, input.indexerId ?? null, JSON.stringify(input.settings), secretsEnc, input.enabled === false ? 0 : 1, id],
      );
    } else {
      await this.deps.db.raw.run(
        `INSERT INTO announce_sources (id, kind, name, indexer_id, settings, settings_enc, enabled, status, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, 'idle', ?)`,
        [id, input.kind, input.name, input.indexerId ?? null, JSON.stringify(input.settings), secretsEnc, input.enabled === false ? 0 : 1, Date.now()],
      );
    }
    await this.syncIrc();
    const sources = await this.listSources();
    return sources.find((s) => s.id === id)!;
  }

  async deleteSource(id: string): Promise<void> {
    this.dropIrc(id);
    await this.deps.db.raw.run(`DELETE FROM announce_sources WHERE id = ?`, [id]);
  }

  /** Connects, reports the welcome + joined channels, disconnects. */
  async testSource(id: string): Promise<{ ok: boolean; detail: string; latencyMs: number }> {
    const source = await this.getSource(id);
    const started = Date.now();
    if (source.kind === "irc") {
      const settings = source.settings as unknown as IrcSourceSettings;
      const secrets = this.deps.secrets.decryptJson<{ serverPassword?: string; nickservPassword?: string }>(
        await this.sourceSecrets(id),
      ) ?? {};
      const client = new IrcClient({
        host: settings.host,
        port: settings.port ?? (settings.tls ? 6697 : 6667),
        tls: !!settings.tls,
        nick: settings.nick ?? "whydah",
        serverPassword: secrets.serverPassword,
        nickservPassword: secrets.nickservPassword,
        channels: settings.channels,
        onMessage: () => undefined,
        connectTimeoutMs: 15_000,
      });
      try {
        await client.connect();
        return { ok: true, detail: `Connected to ${settings.host} and joined ${settings.channels.join(", ")}`, latencyMs: Date.now() - started };
      } catch (err) {
        return { ok: false, detail: (err as Error).message, latencyMs: Date.now() - started };
      } finally {
        client.close();
      }
    }
    const indexerId = (source.settings as unknown as RssSourceSettings).indexerId ?? source.indexerId;
    if (!indexerId) return { ok: false, detail: "No indexer configured for this source", latencyMs: 0 };
    try {
      const items = await (await this.deps.indexers.adapterFor(indexerId)).rss();
      return { ok: true, detail: `Feed returned ${items.length} items`, latencyMs: Date.now() - started };
    } catch (err) {
      return { ok: false, detail: (err as Error).message, latencyMs: Date.now() - started };
    }
  }

  // ── Lifecycle ──────────────────────────────────────────────────────────

  /** Opens IRC connections. Safe to call twice. */
  async start(): Promise<void> {
    if (this.started) return;
    this.started = true;
    this.stopping = false;
    await this.syncIrc();
  }

  stop(): void {
    this.stopping = true;
    for (const timer of this.reconnectTimers.values()) clearTimeout(timer);
    this.reconnectTimers.clear();
    for (const id of [...this.clients.keys()]) this.dropIrc(id);
  }

  /** Reconciles open IRC connections with the configured, enabled sources. */
  async syncIrc(): Promise<void> {
    if (!this.started) return;
    const sources = (await this.listSources()).filter((s) => s.kind === "irc");
    const wanted = new Map(sources.filter((s) => s.enabled).map((s) => [s.id, s]));
    for (const id of [...this.clients.keys()]) {
      if (!wanted.has(id)) this.dropIrc(id);
    }
    for (const source of wanted.values()) {
      if (!this.clients.has(source.id)) void this.connectIrc(source);
    }
  }

  private async connectIrc(source: AnnounceSourceRecord): Promise<void> {
    if (this.stopping || this.clients.has(source.id)) return;
    const settings = source.settings as unknown as IrcSourceSettings;
    const secrets = this.deps.secrets.decryptJson<{ serverPassword?: string; nickservPassword?: string }>(
      await this.sourceSecrets(source.id),
    ) ?? {};
    const client = new IrcClient({
      host: settings.host,
      port: settings.port ?? (settings.tls ? 6697 : 6667),
      tls: !!settings.tls,
      nick: settings.nick ?? "whydah",
      serverPassword: secrets.serverPassword,
      nickservPassword: secrets.nickservPassword,
      channels: settings.channels,
      logger: this.deps.logger,
      onMessage: (message) => void this.handleIrcLine(source, message.text),
      onState: (state, detail) => {
        void this.setStatus(source.id, state, detail);
        if (state === "disconnected" && !this.stopping) {
          this.clients.delete(source.id);
          this.scheduleReconnect(source);
        }
      },
    });
    try {
      await client.connect();
      this.clients.set(source.id, client);
      this.reconnectAttempts.delete(source.id);
      this.deps.logger.info({ source: source.name, host: settings.host, channels: settings.channels }, "IRC announce source connected");
    } catch (err) {
      this.deps.logger.warn({ source: source.name, err }, "IRC announce source failed to connect");
      this.scheduleReconnect(source);
    }
  }

  private scheduleReconnect(source: AnnounceSourceRecord): void {
    if (this.stopping || this.reconnectTimers.has(source.id)) return;
    const attempt = this.reconnectAttempts.get(source.id) ?? 0;
    this.reconnectAttempts.set(source.id, attempt + 1);
    const delay = Math.min(300_000, 15_000 * 2 ** Math.min(attempt, 4));
    const timer = setTimeout(() => {
      this.reconnectTimers.delete(source.id);
      void this.connectIrc(source);
    }, delay);
    timer.unref?.();
    this.reconnectTimers.set(source.id, timer);
  }

  private dropIrc(id: string): void {
    const client = this.clients.get(id);
    if (client) {
      client.close();
      this.clients.delete(id);
    }
    const timer = this.reconnectTimers.get(id);
    if (timer) {
      clearTimeout(timer);
      this.reconnectTimers.delete(id);
    }
  }

  private async setStatus(id: string, status: string, error?: string): Promise<void> {
    await this.deps.db.raw
      .run(`UPDATE announce_sources SET status = ?, last_error = ? WHERE id = ?`, [status, error ?? null, id])
      .catch(() => undefined);
  }

  private async getSource(id: string): Promise<AnnounceSourceRecord> {
    const sources = await this.listSources();
    const source = sources.find((s) => s.id === id);
    if (!source) throw notFound("Announcement source");
    return source;
  }

  private async sourceSecrets(id: string): Promise<string | null> {
    const row = await this.deps.db.raw.get<{ settings_enc: string | null }>(`SELECT settings_enc FROM announce_sources WHERE id = ?`, [id]);
    return row?.settings_enc ?? null;
  }

  // ── Filters ────────────────────────────────────────────────────────────

  presets() {
    return FILTER_PRESETS.map((p) => ({ key: p.key, name: p.name, description: p.description, filter: p.filter }));
  }

  async listFilters(): Promise<(Omit<FilterRow, "filter"> & { sources: unknown; filter: FilterNode })[]> {
    const rows = await this.deps.db.raw.all<Record<string, unknown>>(`SELECT * FROM announcement_filters ORDER BY priority DESC, name`);
    return rows.map((r) => {
      const rawSources = r.sources ? JSON.parse(String(r.sources)) : [];
      return {
        id: String(r.id),
        name: String(r.name),
        enabled: !!r.enabled,
        sourceIds: filterSourceIds(rawSources),
        sources: rawSources,
        filter: (r.filter ? JSON.parse(String(r.filter)) : { type: "group", logic: "and", children: [] }) as FilterNode,
        action: (r.action ? JSON.parse(String(r.action)) : { type: "notify" }) as AnnouncementAction,
        clientId: (r.client_id as string) ?? null,
        cooldownSec: Number(r.cooldown_sec ?? 600),
        dryRun: !!r.dry_run,
      };
    });
  }

  async saveFilter(input: {
    id?: string;
    name: string;
    enabled?: boolean;
    sourceIds?: string[];
    filter: FilterNode;
    action: AnnouncementAction;
    clientId?: string | null;
    cooldownSec?: number;
    priority?: number;
    dryRun?: boolean;
  }): Promise<{ id: string }> {
    const id = input.id ?? ulid();
    await this.deps.db.raw.run(
      `INSERT INTO announcement_filters (id, name, enabled, sources, filter, action, client_id, cooldown_sec, priority, dry_run)
       VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
       ON CONFLICT(id) DO UPDATE SET name = excluded.name, enabled = excluded.enabled, sources = excluded.sources, filter = excluded.filter,
         action = excluded.action, client_id = excluded.client_id, cooldown_sec = excluded.cooldown_sec, priority = excluded.priority, dry_run = excluded.dry_run`,
      [
        id, input.name, input.enabled === false ? 0 : 1, JSON.stringify(input.sourceIds ?? []), JSON.stringify(input.filter),
        JSON.stringify(input.action), input.clientId ?? null, input.cooldownSec ?? 600, input.priority ?? 10, input.dryRun ? 1 : 0,
      ],
    );
    return { id };
  }

  async deleteFilter(id: string): Promise<void> {
    await this.deps.db.raw.run(`DELETE FROM announcement_filters WHERE id = ?`, [id]);
  }

  // ── Evaluation ─────────────────────────────────────────────────────────

  /** Polls every enabled RSS source (scheduled job). */
  async poll(): Promise<{ processed: number; matched: number; grabbed: number; entries: unknown[] }> {
    const sources = (await this.listSources()).filter((s) => s.enabled && s.kind === "rss");
    const entries: unknown[] = [];
    let processed = 0;
    let matched = 0;
    let grabbed = 0;
    for (const source of sources) {
      const indexerId = (source.settings as unknown as RssSourceSettings).indexerId ?? source.indexerId;
      if (!indexerId) continue;
      let results: IndexerResult[] = [];
      try {
        results = await (await this.deps.indexers.adapterFor(indexerId)).rss();
        await this.setStatus(source.id, "connected");
      } catch (err) {
        await this.setStatus(source.id, "error", (err as Error).message);
        this.deps.logger.warn({ source: source.name, err }, "announcement RSS poll failed");
        continue;
      }
      await this.deps.db.raw.run(`UPDATE announce_sources SET last_event_at = ? WHERE id = ?`, [Date.now(), source.id]);
      for (const raw of results) {
        processed++;
        const outcome = await this.handleRelease(source, toParsedRelease(raw), raw.guid);
        matched += outcome.matched;
        grabbed += outcome.grabbed;
        entries.push(...outcome.entries);
      }
    }
    if (matched > 0) {
      await this.deps.events?.emit("announcement.matched", { announcementId: ulid(), filterId: "batch", releaseTitle: `${matched} matches` });
    }
    return { processed, matched, grabbed, entries };
  }

  /** Handles a raw IRC line: parse, evaluate filters, resolve, act. */
  async handleIrcLine(source: AnnounceSourceRecord, text: string): Promise<{ matched: number; grabbed: number; parsed: ParsedAnnounce }> {
    const settings = source.settings as unknown as IrcSourceSettings;
    const parsed = parseAnnounceLine(text, settings.regex);
    if (!parsed.title || parsed.title.length < 3) return { matched: 0, grabbed: 0, parsed };
    await this.deps.db.raw.run(`UPDATE announce_sources SET last_event_at = ? WHERE id = ?`, [Date.now(), source.id]).catch(() => undefined);
    // Presets that include a details link can build the exact download URL;
    // no search is needed, which also avoids picking the wrong release.
    let downloadUrl: string | undefined;
    const preset = ircPreset(settings.tracker);
    if (preset?.details && parsed.detailsUrl) {
      const match = parsed.detailsUrl.match(new RegExp(preset.details.pattern, "i"));
      if (match?.[1]) downloadUrl = preset.details.downloadTemplate.replace("{id}", match[1]);
    }
    const release: ParsedRelease = {
      ...parseReleaseName(parsed.title),
      sizeBytes: parsed.sizeBytes ?? 0,
      indexerId: settings.indexerId ?? source.indexerId ?? undefined,
      indexerName: source.name,
      freeleech: parsed.freeleech,
      downloadUrl,
    };
    const guid = `irc:${parsed.title}`;
    const outcome = await this.handleRelease(source, release, guid, parsed);
    return { matched: outcome.matched, grabbed: outcome.grabbed, parsed };
  }

  /**
   * Shared path for RSS results and IRC lines. Resolves filters bound to the
   * source, applies cooldowns, and performs actions.
   */
  private async handleRelease(
    source: AnnounceSourceRecord,
    release: ParsedRelease,
    guid: string,
    parsed?: ParsedAnnounce,
  ): Promise<{ matched: number; grabbed: number; entries: unknown[] }> {
    const dbGuid = `${source.id}:${guid}`.slice(0, 500);
    if (await this.isSeen(source.id, dbGuid)) return { matched: 0, grabbed: 0, entries: [] };
    await this.markSeen(source.id, dbGuid);

    const filters = (await this.listFilters()).filter((f) => f.enabled && filterApplies(f, source));
    const entries: unknown[] = [];
    let matched = 0;
    let grabbed = 0;
    for (const filter of filters) {
      const evaluation = evaluateFilter(filter.filter, {
        release,
        tracker: source.name,
        ageDays: release.publishDate ? (Date.now() - release.publishDate) / 86_400_000 : 0,
      });
      const partial = evaluation.conditions.some((c) => c.passed);
      if (!evaluation.matched) {
        if (partial) await this.record(source, release, guid, filter, evaluation, false, evaluation.reason, "rejected");
        continue;
      }
      matched++;
      if (filter.dryRun) {
        await this.record(source, release, guid, filter, evaluation, false, "Simulation only (dry run)", "simulated");
        entries.push({ filter: filter.name, release: release.title, evaluation, dryRun: true });
        continue;
      }
      if (filter.action.type !== "acquire" && this.inCooldown(filter)) {
        await this.record(source, release, guid, filter, evaluation, false, `Cooldown active (${filter.cooldownSec}s)`, "cooldown");
        continue;
      }
      if (filter.action.type === "notify") {
        await this.deps.notify?.(`Announcement matched: ${filter.name}`, release.title);
        await this.record(source, release, guid, filter, evaluation, false, "Notification sent", "notified");
        continue;
      }
      if (filter.action.type === "acquire") {
        const outcome = await this.acquireForLibrary(source, release, guid, filter, evaluation);
        if (outcome.grabbed) grabbed++;
        entries.push({ filter: filter.name, release: release.title, evaluation, ...outcome });
        continue;
      }
      try {
        const resolved = await this.resolveRelease(release, filter);
        if (!resolved) {
          await this.record(source, release, guid, filter, evaluation, false, "Could not resolve a download link from the tracker", "failed");
          continue;
        }
        if (filter.action.itemId) {
          await this.deps.acquisition.grabParsed(filter.action.itemId, resolved, "announcement", {
            score: evaluation.score,
            evaluationReasons: evaluation.conditions,
          });
        } else {
          await this.deps.acquisition.grabStandalone(resolved, "announcement", {
            clientId: filter.clientId ?? filter.action.clientId ?? undefined,
            score: evaluation.score,
            reasons: evaluation.conditions,
          });
        }
        grabbed++;
        this.lastAction.set(filter.id, Date.now());
        await this.record(source, release, guid, filter, evaluation, true, filter.action.itemId ? "Grabbed for item" : "Grabbed standalone", "grabbed");
        entries.push({ filter: filter.name, release: release.title, evaluation, grabbed: true });
      } catch (err) {
        await this.record(source, release, guid, filter, evaluation, false, `Grab failed: ${(err as Error).message}`, "failed");
      }
    }
    void parsed;
    return { matched, grabbed, entries };
  }

  /**
   * Library-aware announcement action. Matches the announced release to a
   * monitored missing item, evaluates it with that item's quality and release
   * profiles, then either grabs the exact release or queues a scoped search as
   * a fallback. This is what turns an IRC announce into an immediate grab
   * instead of waiting for the next scheduled library search.
   */
  private async acquireForLibrary(
    source: AnnounceSourceRecord,
    release: ParsedRelease,
    guid: string,
    filter: FilterRow,
    evaluation: FilterResult,
  ): Promise<{ grabbed: boolean; status: string; reason: string }> {
    const record = async (grabbed: boolean, reason: string, status: string) => {
      await this.record(source, release, guid, filter, evaluation, grabbed, reason, status);
      return { grabbed, status, reason };
    };
    if (!this.deps.search) {
      return record(false, "Library-aware acquisition is not configured", "failed");
    }

    const items = await this.deps.db.raw.all<{ id: string; title: string; year: number | null }>(
      `SELECT id, title, year FROM library_items WHERE monitored = 1`,
    );
    // Announcement titles are matched conservatively: exact/normalized titles
    // and romanization variants qualify, loose word overlap does not.
    const matched = items
      .map((item) => ({
        item,
        match: matchTitle(release.cleanTitle, { titles: [item.title], year: item.year }, release.year),
      }))
      .filter((entry) => entry.match.matched && entry.match.score >= 85)
      .sort((a, b) => b.match.score - a.match.score);
    if (matched.length === 0) {
      return record(false, "No monitored library item matches this release", "unmatched");
    }

    const evaluations: AnnouncedReleaseEvaluation[] = [];
    for (const { item } of matched) {
      try {
        const result = await this.deps.search.evaluateAnnouncedRelease(item.id, release);
        if (result) evaluations.push(result);
      } catch (err) {
        this.deps.logger.warn({ err, itemId: item.id, release: release.title }, "announcement evaluation failed");
      }
    }
    if (evaluations.length === 0) {
      return record(
        false,
        `Matched "${matched[0]!.item.title}" but it has no monitored missing episode for this release`,
        "unmatched",
      );
    }

    const accepted = evaluations
      .filter((entry) => entry.evaluation.accepted)
      .sort((a, b) => b.evaluation.score - a.evaluation.score)[0];
    if (accepted) {
      const label = `${accepted.item.title} ${accepted.label}`.trim();
      try {
        if (
          accepted.episodeIds.length > 0 &&
          (await this.deps.acquisition.hasActiveEpisode(accepted.item.id, accepted.episodeIds))
        ) {
          return record(false, `${label} is already downloading`, "skipped");
        }
        if (accepted.episodeIds.length === 0) {
          const active = await this.deps.acquisition.activeReleaseTitles(accepted.item.id);
          if (active.size > 0) return record(false, `${label} is already downloading`, "skipped");
        }
        const resolved = await this.resolveRelease(release, filter);
        if (!resolved) {
          const queued = await this.requestFallbackSearch(accepted);
          return record(
            false,
            queued
              ? `Accepted for "${accepted.item.title}" but no download link could be resolved; queued a targeted search`
              : `Accepted for "${accepted.item.title}" but no download link could be resolved`,
            queued ? "searched" : "failed",
          );
        }
        await this.deps.acquisition.grabParsed(accepted.item.id, resolved, "announcement", {
          episodeIds: accepted.episodeIds,
          season: accepted.season,
          score: accepted.evaluation.score,
          evaluationReasons: accepted.evaluation.reasons,
        });
        this.lastAction.set(filter.id, Date.now());
        return record(true, `Grabbed for "${accepted.item.title}" (${accepted.label})`, "grabbed");
      } catch (err) {
        const queued = await this.requestFallbackSearch(accepted);
        return record(
          false,
          `Grab failed for "${accepted.item.title}": ${(err as Error).message}${queued ? "; queued a targeted search" : ""}`,
          queued ? "searched" : "failed",
        );
      }
    }

    const best = evaluations.sort((a, b) => b.evaluation.score - a.evaluation.score)[0]!;
    const queued = await this.requestFallbackSearch(best);
    const summary = best.evaluation.summary || best.evaluation.reasons.find((r) => r.status === "fail")?.detail || "rejected";
    return record(
      false,
      `Rejected for "${best.item.title}" (${best.label}): ${summary}${queued ? "; queued a targeted search" : ""}`,
      queued ? "searched" : "rejected",
    );
  }

  /**
   * Queues a normal scoped search when an announcement matched a missing item
   * but could not be grabbed (wrong quality, unresolved link, etc.). Deduped
   * per item/episode so a burst of announces does not spam the queue.
   */
  private async requestFallbackSearch(entry: {
    item: { id: string };
    season?: number;
    target: { episodes: number[]; seasonPackAllowed?: boolean; completeSeriesAllowed?: boolean } | null;
  }): Promise<boolean> {
    if (!this.deps.requestSearch) return false;
    const complete = !!entry.target?.completeSeriesAllowed;
    const pack = !!entry.target && (entry.target.seasonPackAllowed || complete);
    const episode = pack ? undefined : entry.target?.episodes[0];
    const scope: "auto" | "series" | "season" | "episode" =
      complete ? "series" : episode !== undefined ? "episode" : entry.season !== undefined ? "season" : "auto";
    const key = `${entry.item.id}:${scope}:${entry.season ?? "all"}:${episode ?? "all"}`;
    const now = Date.now();
    const last = this.searchFallback.get(key);
    if (last && now - last < 10 * 60_000) return false;
    try {
      await this.deps.requestSearch(entry.item.id, { season: entry.season, episode, scope });
      this.searchFallback.set(key, now);
      if (this.searchFallback.size > 1000) {
        const cutoff = now - 6 * 3600_000;
        for (const [fallbackKey, at] of this.searchFallback) if (at < cutoff) this.searchFallback.delete(fallbackKey);
      }
      return true;
    } catch (err) {
      this.deps.logger.warn({ err, itemId: entry.item.id }, "could not queue announcement fallback search");
      return false;
    }
  }

  /**
   * Gets a download URL/magnet for a release discovered without one (IRC).
   * Uses the bound indexer's own search so private sessions are respected.
   */
  private async resolveRelease(release: ParsedRelease, filter: FilterRow): Promise<ParsedRelease | null> {
    if (release.downloadUrl || release.magnetUrl || release.infoHash) return release;
    const indexerId = release.indexerId ?? extractIndexerId(filter);
    if (!indexerId) return null;
    const adapter = await this.deps.indexers.adapterFor(indexerId);
    const found = adapter.resolveByTitle
      ? await adapter.resolveByTitle(release.title)
      : (await adapter.search({ query: release.title, limit: 10 }))[0];
    if (!found) return null;
    return { ...toParsedRelease(found), indexerId, indexerName: found.indexerName };
  }

  /** Simulates a filter against sources without grabbing. */
  async simulate(
    filter: FilterNode,
    sourceIds: string[],
    opts: { lines?: string[] } = {},
  ): Promise<{ title: string; evaluation: FilterResult }[]> {
    const out: { title: string; evaluation: FilterResult }[] = [];
    const sources = (await this.listSources()).filter((s) => s.enabled && (sourceIds.length === 0 || sourceIds.includes(s.id)));
    for (const source of sources) {
      if (source.kind === "rss") {
        const indexerId = (source.settings as unknown as RssSourceSettings).indexerId ?? source.indexerId;
        if (!indexerId) continue;
        try {
          const results = await (await this.deps.indexers.adapterFor(indexerId)).rss();
          for (const raw of results.slice(0, 100)) {
            const release = toParsedRelease(raw);
            out.push({ title: raw.title, evaluation: evaluateFilter(filter, { release, tracker: source.name }) });
          }
        } catch (err) {
          this.deps.logger.warn({ source: source.name, err }, "simulation fetch failed");
        }
      } else if (opts.lines?.length) {
        const settings = source.settings as unknown as IrcSourceSettings;
        for (const line of opts.lines) {
          const parsed = parseAnnounceLine(line, settings.regex);
          const release: ParsedRelease = {
            ...parseReleaseName(parsed.title),
            sizeBytes: parsed.sizeBytes ?? 0,
            indexerId: settings.indexerId ?? source.indexerId ?? undefined,
            indexerName: source.name,
            freeleech: parsed.freeleech,
          };
          out.push({ title: parsed.title, evaluation: evaluateFilter(filter, { release, tracker: source.name }) });
        }
      }
    }
    return out;
  }

  async feed(limit = 100): Promise<Record<string, unknown>[]> {
    const rows = await this.deps.db.raw.all<Record<string, unknown>>(`SELECT * FROM announcements ORDER BY at DESC LIMIT ?`, [limit]);
    return rows.map((r) => ({ ...r, release: r.release ? JSON.parse(String(r.release)) : null }));
  }

  // ── Internals ──────────────────────────────────────────────────────────

  private inCooldown(filter: FilterRow): boolean {
    const last = this.lastAction.get(filter.id);
    return !!last && Date.now() - last < filter.cooldownSec * 1000;
  }

  private async isSeen(sourceId: string, guid: string): Promise<boolean> {
    const memory = this.seen.get(`${sourceId}|${guid}`);
    if (memory && Date.now() - memory < 6 * 3600_000) return true;
    const row = await this.deps.db.raw.get<{ guid: string }>(`SELECT guid FROM announce_seen WHERE source = ? AND guid = ?`, [sourceId, guid]);
    return !!row;
  }

  private async markSeen(sourceId: string, guid: string): Promise<void> {
    this.seen.set(`${sourceId}|${guid}`, Date.now());
    if (this.seen.size > 10_000) {
      const cutoff = Date.now() - 6 * 3600_000;
      for (const [key, at] of this.seen) if (at < cutoff) this.seen.delete(key);
    }
    try {
      await this.deps.db.raw.run(`INSERT INTO announce_seen (source, guid, at) VALUES (?, ?, ?)`, [sourceId, guid, Date.now()]);
    } catch {
      /* duplicate insert raced; fine */
    }
  }

  private async record(
    source: AnnounceSourceRecord,
    release: ParsedRelease,
    guid: string,
    filter: FilterRow,
    evaluation: FilterResult,
    grabbed: boolean,
    reason: string,
    status: string,
  ): Promise<void> {
    await this.deps.db.raw.run(
      `INSERT INTO announcements (id, at, source, guid, release, matched_filter_id, match_score, grabbed, rejected_reason, status)
       VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
      [
        ulid(), Date.now(), source.name, guid, JSON.stringify({ title: release.title, size: release.sizeBytes, indexer: release.indexerName }),
        filter.id, evaluation.score, grabbed ? 1 : 0, reason, status,
      ],
    );
    await this.deps.db.raw.run(`UPDATE announce_sources SET last_event_at = ? WHERE id = ?`, [Date.now(), source.id]);
  }
}

/** Normalizes stored filter bindings (new ids and legacy indexer objects). */
export function filterSourceIds(raw: unknown): string[] {
  if (!Array.isArray(raw)) return [];
  const ids: string[] = [];
  for (const entry of raw) {
    if (typeof entry === "string") ids.push(entry);
    else if (entry && typeof entry === "object") {
      const object = entry as Record<string, unknown>;
      if (typeof object.sourceId === "string") ids.push(object.sourceId);
      else if (typeof object.indexerId === "string") ids.push(`indexer:${object.indexerId}`);
    }
  }
  return ids;
}

/** A filter with no bindings applies to every source. */
export function filterApplies(filter: { sourceIds: string[] }, source: AnnounceSourceRecord): boolean {
  if (filter.sourceIds.length === 0) return true;
  if (filter.sourceIds.includes(source.id)) return true;
  if (source.indexerId && filter.sourceIds.includes(`indexer:${source.indexerId}`)) return true;
  const settings = source.settings as Record<string, unknown>;
  return typeof settings.indexerId === "string" && filter.sourceIds.includes(`indexer:${settings.indexerId}`);
}

function extractIndexerId(filter: FilterRow): string | undefined {
  const prefixed = filter.sourceIds.find((id) => id.startsWith("indexer:"));
  return prefixed?.slice("indexer:".length);
}
