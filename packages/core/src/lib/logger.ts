export type LogLevel = "trace" | "debug" | "info" | "warn" | "error" | "fatal" | "silent";

const LEVELS: Record<LogLevel, number> = {
  trace: 10,
  debug: 20,
  info: 30,
  warn: 40,
  error: 50,
  fatal: 60,
  silent: 100,
};

const REDACT_KEYS = /pass(word)?|secret|token|api_?key|authorization|cookie|credential|private_?key/i;

export interface Logger {
  trace(obj: unknown, msg?: string): void;
  debug(obj: unknown, msg?: string): void;
  info(obj: unknown, msg?: string): void;
  warn(obj: unknown, msg?: string): void;
  error(obj: unknown, msg?: string): void;
  fatal(obj: unknown, msg?: string): void;
  child(bindings: Record<string, unknown>): Logger;
}

function redact(value: unknown, depth = 0): unknown {
  if (depth > 4 || value === null || typeof value !== "object") return value;
  if (Array.isArray(value)) return value.map((v) => redact(v, depth + 1));
  const out: Record<string, unknown> = {};
  for (const [k, v] of Object.entries(value as Record<string, unknown>)) {
    out[k] = REDACT_KEYS.test(k) ? "[redacted]" : redact(v, depth + 1);
  }
  return out;
}

export interface LoggerOptions {
  level?: LogLevel;
  pretty?: boolean;
  bindings?: Record<string, unknown>;
  sink?: (line: string) => void;
}

/**
 * Structured JSON logger with key redaction. Kept dependency-free and small;
 * the line format matches pino's field names (time, level, msg) so log
 * shippers don't need special handling.
 */
export function createLogger(opts: LoggerOptions = {}): Logger {
  const min = LEVELS[opts.level ?? (process.env.WHYDAH_LOG_LEVEL as LogLevel) ?? "info"];
  const sink = opts.sink ?? ((line: string) => process.stdout.write(line + "\n"));
  const base = opts.bindings ?? {};

  const write = (level: LogLevel, obj: unknown, msg?: string) => {
    if (LEVELS[level] < min) return;
    const rec: Record<string, unknown> = { time: new Date().toISOString(), level, ...base };
    if (obj instanceof Error) {
      const err: Record<string, unknown> = { message: obj.message, name: obj.name, stack: obj.stack };
      if (obj.cause) err.cause = String(obj.cause);
      rec.err = err;
    } else if (obj && typeof obj === "object") {
      Object.assign(rec, redact(obj) as Record<string, unknown>);
    } else if (obj !== undefined) {
      rec.detail = obj;
    }
    if (msg) rec.msg = msg;
    sink(opts.pretty ? prettyLine(rec) : JSON.stringify(rec));
  };

  const logger: Logger = {
    trace: (o, m) => write("trace", o, m),
    debug: (o, m) => write("debug", o, m),
    info: (o, m) => write("info", o, m),
    warn: (o, m) => write("warn", o, m),
    error: (o, m) => write("error", o, m),
    fatal: (o, m) => write("fatal", o, m),
    child: (bindings) => createLogger({ ...opts, bindings: { ...base, ...bindings } }),
  };
  return logger;
}

function prettyLine(rec: Record<string, unknown>): string {
  const { time, level, msg, ...rest } = rec;
  const extras = Object.keys(rest).length ? ` ${JSON.stringify(rest)}` : "";
  return `${String(time).slice(11, 23)} ${String(level).toUpperCase().padEnd(5)} ${msg ?? ""}${extras}`;
}

export const silentLogger: Logger = createLogger({ level: "silent" });
