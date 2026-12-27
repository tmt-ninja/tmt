/** Loads a late chunk once the app is idle, so its first use finds it, also after the connection
 * went. A failure is silent: the use that needs the chunk asks again and says so. Returns the stop. */
export function whenIdle(load: () => Promise<unknown>): () => void {
  const quiet = () => void load().catch(() => {});
  if (typeof requestIdleCallback !== 'function') {
    const timer = setTimeout(quiet, 1000);
    return () => clearTimeout(timer);
  }
  const idle = requestIdleCallback(quiet, { timeout: 3000 });
  return () => cancelIdleCallback(idle);
}
