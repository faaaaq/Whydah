const formatterCache = new Map<string, Intl.DateTimeFormat | null>();

function zoneFormatter(timeZone: string): Intl.DateTimeFormat | null {
  if (formatterCache.has(timeZone)) return formatterCache.get(timeZone) ?? null;
  let formatter: Intl.DateTimeFormat | null = null;
  try {
    formatter = new Intl.DateTimeFormat("en-US", {
      timeZone,
      year: "numeric",
      month: "2-digit",
      day: "2-digit",
      hour: "2-digit",
      minute: "2-digit",
      second: "2-digit",
      hourCycle: "h23",
    });
  } catch {
    formatter = null;
  }
  formatterCache.set(timeZone, formatter);
  return formatter;
}

export function isValidTimeZone(timeZone: string): boolean {
  return zoneFormatter(timeZone) !== null;
}

/** Offset of `timeZone` from UTC at a given instant, in milliseconds. */
function zoneOffsetMs(instant: number, timeZone: string): number | null {
  const formatter = zoneFormatter(timeZone);
  if (!formatter) return null;
  const values: Record<string, number> = {};
  for (const part of formatter.formatToParts(new Date(instant))) {
    if (part.type !== "literal") values[part.type] = Number(part.value);
  }
  const { year, month, day, hour, minute, second } = values;
  if (year === undefined || month === undefined || day === undefined || hour === undefined || minute === undefined) return null;
  const localAsUtc = Date.UTC(year, month - 1, day, hour, minute, second ?? 0);
  return localAsUtc - instant;
}

/**
 * Convert a wall-clock time in an IANA zone (for example a US network's
 * "22:00" America/New_York) to a UTC epoch timestamp. Episode air dates from
 * metadata providers are date-only, so this is what turns them into a real
 * instant that the browser can render in the viewer's local time.
 *
 * The offset is resolved twice so DST transitions on the target date are
 * handled; a nonexistent wall time (the spring-forward hour) resolves to the
 * closest representable instant.
 */
export function zonedWallTimeToUtc(dateMs: number, time: string, timeZone: string): number | null {
  const match = /^(\d{1,2}):(\d{2})$/.exec(time.trim());
  if (!match) return null;
  const hours = Number(match[1]);
  const minutes = Number(match[2]);
  if (hours > 23 || minutes > 59 || !isValidTimeZone(timeZone)) return null;

  const date = new Date(dateMs);
  if (!Number.isFinite(date.getTime())) return null;
  const wallAsUtc = Date.UTC(date.getUTCFullYear(), date.getUTCMonth(), date.getUTCDate(), hours, minutes, 0, 0);

  let instant = wallAsUtc;
  for (let i = 0; i < 3; i++) {
    const offset = zoneOffsetMs(instant, timeZone);
    if (offset === null) return null;
    const next = wallAsUtc - offset;
    if (next === instant) return instant;
    instant = next;
  }
  return instant;
}
