// The cache's policies, apart from React so node:test can cover them.

type Key = readonly unknown[];

// status is the HTTP status an error carries, as ApiError does; a
// failure without one, such as a network error, has none.
function status(error: unknown): number | undefined {
  const s = (error as { status?: unknown } | null)?.status;
  return typeof s === "number" ? s : undefined;
}

// shouldRetry retries a failed query once when the network or the server
// failed, never when the request itself was refused (4xx).
export function shouldRetry(failureCount: number, error: unknown): boolean {
  const s = status(error);
  if (s !== undefined && s >= 400 && s < 500) return false;
  return failureCount < 1;
}

// unauthorized reports whether an error means the session is no longer
// accepted.
export function unauthorized(error: unknown): boolean {
  return status(error) === 401;
}

// The queries that signing out keeps: the console's configuration and the
// end of a sign-in at ward.
const lasting = new Set(["config", "ward-callback"]);

export function outlivesSession(key: Key): boolean {
  return lasting.has(String(key[0]));
}

function same(a: unknown, b: unknown): boolean {
  if (a === b) return true;
  if (typeof a !== "object" || typeof b !== "object" || a === null || b === null) return false;
  return JSON.stringify(a, Object.keys(a).sort()) === JSON.stringify(b, Object.keys(b).sort());
}

// startsWith reports whether key begins with prefix, element by element.
export function startsWith(key: Key, prefix: Key): boolean {
  return prefix.length <= key.length && prefix.every((p, i) => same(p, key[i]));
}

// invalidates decides whether a successful change refreshes the query
// under key: false refreshes nothing, a list of keys refreshes the
// queries under those prefixes, and no meta refreshes every query but
// those that outlive the session and the signed-in member.
export function invalidates(meta: false | readonly Key[] | undefined, key: Key): boolean {
  if (meta === false) return false;
  if (meta === undefined) return key[0] !== "me" && !outlivesSession(key);
  return meta.some((prefix) => startsWith(key, prefix));
}
