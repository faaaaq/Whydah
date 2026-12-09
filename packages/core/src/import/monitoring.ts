import type { ItemKind } from "../catalog/items.js";
import type { MetadataItem } from "../metadata/types.js";

/**
 * How newly discovered library items are monitored.
 *
 * `airing` is the import default: titles that already exist on disk should not
 * be hunted for upgrades, but a series that is still producing episodes should
 * keep watching for new ones. Movies always start unmonitored in this mode.
 */
export type ImportMonitoringPolicy = "unmonitored" | "airing" | "monitored";

const AIRING_STATUSES = [
  "returning series",
  "continuing",
  "in production",
  "running",
  "ongoing",
  "airing",
];

export function isStillAiringStatus(status: string | null | undefined): boolean {
  const value = (status ?? "").trim().toLowerCase();
  if (!value) return false;
  return AIRING_STATUSES.some((candidate) => value.includes(candidate));
}

export function shouldMonitorImport(
  item: Pick<MetadataItem, "status">,
  kind: ItemKind,
  policy: ImportMonitoringPolicy,
): boolean {
  if (policy === "monitored") return true;
  if (policy === "unmonitored") return false;
  return kind !== "movie" && isStillAiringStatus(item.status);
}
