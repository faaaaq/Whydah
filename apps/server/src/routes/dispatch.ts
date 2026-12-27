export function dispatchMethod<T = unknown>(target: object, name: string, ...args: unknown[]): Promise<T> | undefined {
  const fn = (target as unknown as Record<string, unknown>)[name];
  if (typeof fn !== "function") return undefined;
  try {
    return Promise.resolve((fn as (...values: unknown[]) => T | Promise<T>).apply(target, args));
  } catch (err) { return Promise.reject(err); }
}
