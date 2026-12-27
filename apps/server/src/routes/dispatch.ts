/**
 * Invokes a named method on a service or adaptor when it exists.
 *
 * Routes call several optional client methods (ensureCategory, remove, ...);
 * looking them up dynamically keeps those calls uniform and avoids mistaking
 * an arbitrary same-named service method for a download-client call.
 */
export function dispatchMethod<T = unknown>(
  target: object,
  name: string,
  ...args: unknown[]
): Promise<T> | undefined {
  const fn = (target as unknown as Record<string, unknown>)[name];
  if (typeof fn !== "function") return undefined;
  try {
    return Promise.resolve((fn as (...values: unknown[]) => T | Promise<T>).apply(target, args));
  } catch (err) {
    return Promise.reject(err);
  }
}
