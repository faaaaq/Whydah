import type { Logger } from "../lib/logger.js";
import { notFound, WhydahError } from "../lib/errors.js";

/**
 * Generic typed provider registry. Every extension point (metadata, indexers,
 * download clients, VPN, notifications, import lists, automation actions,
 * release parsers, analyzers) is a registry of adapters that implement a
 * versioned interface. The core never imports a concrete adapter directly.
 */
export interface AdapterBase {
  /** Stable identifier, e.g. "tmdb", "qbittorrent". */
  id: string;
  /** Adapter API version; the registry refuses incompatible adapters. */
  version: string;
  label: string;
}

export class ProviderRegistry<T extends AdapterBase> {
  private readonly adapters = new Map<string, T>();
  readonly apiVersion: string;

  constructor(
    readonly kind: string,
    apiVersion = "1",
    private readonly logger?: Logger,
  ) {
    this.apiVersion = apiVersion;
  }

  register(adapter: T): void {
    if (adapter.version.split(".")[0] !== this.apiVersion.split(".")[0]) {
      const msg = `Adapter ${adapter.id} has API version ${adapter.version}, registry ${this.kind} requires ${this.apiVersion}`;
      this.logger?.error({ adapter: adapter.id }, msg);
      throw new WhydahError("adapter_incompatible", msg, { status: 500 });
    }
    if (this.adapters.has(adapter.id)) {
      this.logger?.warn({ adapter: adapter.id }, `replacing registered ${this.kind} adapter`);
    }
    this.adapters.set(adapter.id, adapter);
  }

  registerAll(adapters: T[]): void {
    for (const a of adapters) this.register(a);
  }

  get(id: string): T {
    const adapter = this.adapters.get(id);
    if (!adapter) throw notFound(`${this.kind} adapter "${id}"`);
    return adapter;
  }

  tryGet(id: string): T | undefined {
    return this.adapters.get(id);
  }

  list(): T[] {
    return [...this.adapters.values()];
  }

  ids(): string[] {
    return [...this.adapters.keys()];
  }

  has(id: string): boolean {
    return this.adapters.has(id);
  }

  unregister(id: string): boolean {
    return this.adapters.delete(id);
  }
}
