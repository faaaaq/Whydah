import { useEffect, useState, type Dispatch, type SetStateAction } from "react";
export function usePersistedState<T>(key: string, fallback: T | (() => T), validate: (value: unknown) => value is T): [T, Dispatch<SetStateAction<T>>] {
  const [value, setValue] = useState<T>(() => {
    try {
      const raw = localStorage.getItem(key);
      if (raw !== null) { const parsed: unknown = JSON.parse(raw); if (validate(parsed)) return parsed; }
    } catch {}
    return typeof fallback === "function" ? (fallback as () => T)() : fallback;
  });
  useEffect(() => { try { localStorage.setItem(key, JSON.stringify(value)); } catch {} }, [key, value]);
  return [value, setValue];
}
export function isOneOf<T extends string>(choices: readonly T[]) {
  return (value: unknown): value is T => typeof value === "string" && (choices as readonly string[]).includes(value);
}
