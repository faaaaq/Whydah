import { IptorrentsAdapter } from "./iptorrents.js";
import { NyaaAdapter } from "./nyaa.js";
import { TorznabAdapter } from "./torznab.js";
import type { IndexerAdapter, IndexerConfig } from "./types.js";

/**
 * Builds the adapter for a configured indexer. This is the single place that
 * knows which tracker implementation exists — everything else depends on the
 * adapter interface only.
 */
export function createIndexerAdapter(config: IndexerConfig): IndexerAdapter {
  switch (config.kind) {
    case "nyaa":
      return new NyaaAdapter(config);
    case "iptorrents":
      return new IptorrentsAdapter(config);
    case "torznab":
    case "newznab":
    case "custom":
      return new TorznabAdapter(config);
    default:
      return new TorznabAdapter(config);
  }
}
