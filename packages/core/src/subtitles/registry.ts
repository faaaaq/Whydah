/**
 * Subtitle provider registry.
 */

import type { SubtitleProviderAdapter } from "./providers.js";
import { notFound, WhydahError } from "../lib/errors.js";

export class SubtitleProviderRegistry {
  private readonly adapters = new Map<string, SubtitleProviderAdapter>();

  register(adapter: SubtitleProviderAdapter): void {
    if (this.adapters.has(adapter.id)) {
      throw new WhydahError("duplicate_adapter", `Subtitle adapter ${adapter.id} already registered`, { status: 400 });
    }
    this.adapters.set(adapter.id, adapter);
  }

  get(id: string): SubtitleProviderAdapter {
    const adapter = this.adapters.get(id);
    if (!adapter) throw notFound(`Subtitle adapter "${id}"`);
    return adapter;
  }

  tryGet(id: string): SubtitleProviderAdapter | undefined {
    return this.adapters.get(id);
  }

  list(): SubtitleProviderAdapter[] {
    return [...this.adapters.values()];
  }

  ids(): string[] {
    return [...this.adapters.keys()];
  }

  has(id: string): boolean {
    return this.adapters.has(id);
  }
}