import { authorizeURL, type Callback, challenge, checkDiscovery, checkIDToken, type Discovery, discoveryURL, endSessionURL, needsRefresh, parseCallback, randomToken, redirectURI, tokenRequest, tokensFrom, type Tokens } from "./oidc";

// Signing in at ward in the browser: the console sends the browser to
// ward's authorization endpoint and, back at the redirect URI with a code,
// trades it at the token endpoint for tokens. They stay in sessionStorage
// for the tab's life, and are refreshed as requests need them.

export interface WardProvider {
  issuer: string;
  client_id: string;
}

type WardTokens = Tokens & WardProvider;

// SessionOver says that ward no longer renews the session: sign in again.
// Any other failure, such as ward being out of reach, may pass.
export class SessionOver extends Error {}

const pendingKey = "till.oidc";
const sessionKey = "till.session";

// Pending is what the console remembers across the trip to ward.
interface Pending extends WardProvider {
  state: string;
  nonce: string;
  verifier: string;
  redirect_uri: string;
  // back is the page, the URL's hash, to return to.
  back: string;
}

const discoveries = new Map<string, Promise<Discovery>>();

function discover(issuer: string): Promise<Discovery> {
  let d = discoveries.get(issuer);
  if (!d) {
    d = fetch(discoveryURL(issuer), { credentials: "omit" })
      .then((res) => {
        if (!res.ok) throw new Error(`ward's discovery document: ${res.status} ${res.statusText}`);
        return res.json();
      })
      .then((doc) => checkDiscovery(doc, issuer));
    d.catch(() => discoveries.delete(issuer));
    discoveries.set(issuer, d);
  }
  return d;
}

// signIn sends the browser to ward, in place of the console's page: Back
// leads to where the visitor came from, not to a page that sends them off
// again.
export async function signIn(p: WardProvider): Promise<void> {
  const d = await discover(p.issuer);
  const pending: Pending = { issuer: p.issuer, client_id: p.client_id, state: randomToken(), nonce: randomToken(), verifier: randomToken(), redirect_uri: redirectURI(window.location), back: window.location.hash };
  sessionStorage.setItem(pendingKey, JSON.stringify(pending));
  window.location.replace(authorizeURL(d, { clientID: p.client_id, redirectURI: pending.redirect_uri, state: pending.state, nonce: pending.nonce, challenge: await challenge(pending.verifier) }));
}

// callback is the query ward sent the browser back with, if this page
// load is one.
export function callback(): Callback | null {
  return parseCallback(window.location.search);
}

// finish trades the code of a callback for tokens, after checking that it
// answers the sign-in this tab started, keeps them for the tab, and takes
// the code out of the address bar.
export async function finish(cb: Callback): Promise<void> {
  const saved = sessionStorage.getItem(pendingKey);
  sessionStorage.removeItem(pendingKey);
  const pending: Pending | null = saved ? JSON.parse(saved) : null;
  window.history.replaceState(null, "", (pending?.redirect_uri ?? redirectURI(window.location)) + (pending?.back ?? ""));
  if (!pending || cb.state !== pending.state) throw new Error("This sign-in was not started in this tab, or has been used already. Sign in again.");
  if ("error" in cb) throw new Error(cb.description ? `${cb.error}: ${cb.description}` : cb.error);
  const d = await discover(pending.issuer);
  const tokens = await token(d, tokenRequest({ clientID: pending.client_id, code: cb.code, redirectURI: pending.redirect_uri, verifier: pending.verifier }));
  if (!tokens.id_token) throw new Error("ward sent no ID token");
  checkIDToken(tokens.id_token, { issuer: pending.issuer, clientID: pending.client_id, nonce: pending.nonce, now: Date.now() });
  save({ ...tokens, issuer: pending.issuer, client_id: pending.client_id });
}

async function token(d: Discovery, body: URLSearchParams, earlier?: Tokens): Promise<Tokens> {
  const res = await fetch(d.token_endpoint, { method: "POST", credentials: "omit", headers: { "Content-Type": "application/x-www-form-urlencoded" }, body });
  const json = await res.json().catch(() => ({}));
  if (!res.ok) {
    const message = json.error_description || json.error || `ward's token endpoint: ${res.status}`;
    throw json.error === "invalid_grant" ? new SessionOver(message) : new Error(message);
  }
  return tokensFrom(json, Date.now(), earlier);
}

function save(t: WardTokens) {
  sessionStorage.setItem(sessionKey, JSON.stringify(t));
}

function load(): WardTokens | null {
  try {
    return JSON.parse(sessionStorage.getItem(sessionKey) ?? "null");
  } catch {
    return null;
  }
}

// signedIn says whether the tab holds a session.
export const signedIn = () => load() !== null;

// forgetWard drops the tab's ward tokens.
export function forgetWard() {
  sessionStorage.removeItem(sessionKey);
}

// Ward rotates the refresh token, so only one refresh runs at a time,
// however many requests wait for it.
let refreshing: Promise<WardTokens> | null = null;

async function renew(): Promise<WardTokens> {
  const t = load();
  if (!t?.refresh_token) throw new SessionOver("the session has no refresh token; sign in again");
  const d = await discover(t.issuer);
  const next = { ...(await token(d, tokenRequest({ clientID: t.client_id, refreshToken: t.refresh_token }), t)), issuer: t.issuer, client_id: t.client_id };
  // Signed out meanwhile: keep nothing.
  if (load()) save(next);
  return next;
}

function refresh(): Promise<WardTokens> {
  refreshing ??= renew().finally(() => {
    refreshing = null;
  });
  return refreshing;
}

// bearer is the access token to send, refreshed a minute before it
// expires. While ward is out of reach, a token still good is used on.
export async function bearer(): Promise<string> {
  const t = load();
  if (!t) throw new SessionOver("not signed in at ward");
  if (!needsRefresh(t, Date.now())) return t.access_token;
  try {
    return (await refresh()).access_token;
  } catch (e) {
    if (!(e instanceof SessionOver) && !needsRefresh(t, Date.now(), 0)) return t.access_token;
    throw e;
  }
}

// signOutURL is where to send the browser to sign out of ward, if ward
// says.
export async function signOutURL(): Promise<string | null> {
  const t = load();
  if (!t) return null;
  try {
    return endSessionURL(await discover(t.issuer), { clientID: t.client_id, idToken: t.id_token, redirectURI: redirectURI(window.location) });
  } catch {
    return null;
  }
}
