// OpenID Connect sign-in at ward, as a public client: the authorization
// code flow with PKCE (S256), the only flow ward takes. These are the pure
// parts, which `pnpm test` covers; src/lib/ward.ts runs them in the
// browser.

// Discovery is what <issuer>/.well-known/openid-configuration says.
export interface Discovery {
  issuer: string;
  authorization_endpoint: string;
  token_endpoint: string;
  end_session_endpoint?: string;
}

// Tokens are what the token endpoint gave, with the moment the access
// token expires in milliseconds since the epoch.
export interface Tokens {
  access_token: string;
  refresh_token?: string;
  id_token?: string;
  expires_at: number;
}

// The scopes asked for: openid for the ID token, profile and email so
// that the token says who signed in.
export const scope = "openid profile email";

export function base64url(bytes: Uint8Array): string {
  let s = "";
  for (const b of bytes) s += String.fromCharCode(b);
  return btoa(s).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

// randomToken returns n random bytes in base64url: 32 bytes make a
// 43-character code verifier, as RFC 7636 asks, and serve as state and
// nonce too.
export function randomToken(n = 32): string {
  return base64url(crypto.getRandomValues(new Uint8Array(n)));
}

// challenge is the S256 code challenge of a verifier:
// BASE64URL(SHA256(ASCII(verifier))).
export async function challenge(verifier: string): Promise<string> {
  const digest = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(verifier));
  return base64url(new Uint8Array(digest));
}

export function discoveryURL(issuer: string): string {
  return `${issuer.replace(/\/+$/, "")}/.well-known/openid-configuration`;
}

// checkDiscovery makes sure a discovery document is the issuer's own and
// names the endpoints the flow needs.
export function checkDiscovery(d: Partial<Discovery>, issuer: string): Discovery {
  if (!d || d.issuer?.replace(/\/+$/, "") !== issuer.replace(/\/+$/, "")) throw new Error(`the discovery document names issuer ${d?.issuer ?? "none"}, not ${issuer}`);
  if (!d.authorization_endpoint || !d.token_endpoint) throw new Error("the discovery document lacks the authorization or token endpoint");
  return d as Discovery;
}

// redirectURI is the console's own address without its query and hash:
// ward sends the browser back there with the code in the query, and the
// console's pages live in the hash.
export function redirectURI(location: { origin: string; pathname: string }): string {
  return location.origin + location.pathname;
}

export function authorizeURL(d: Discovery, p: { clientID: string; redirectURI: string; state: string; nonce: string; challenge: string }): string {
  const u = new URL(d.authorization_endpoint);
  u.searchParams.set("response_type", "code");
  u.searchParams.set("client_id", p.clientID);
  u.searchParams.set("redirect_uri", p.redirectURI);
  u.searchParams.set("scope", scope);
  u.searchParams.set("state", p.state);
  u.searchParams.set("nonce", p.nonce);
  u.searchParams.set("code_challenge", p.challenge);
  u.searchParams.set("code_challenge_method", "S256");
  return u.href;
}

export type Callback = { code: string; state: string } | { error: string; description?: string; state?: string };

// parseCallback reads the query ward sends the browser back with: a code
// and the state, or an error. Anything else is not a callback.
export function parseCallback(search: string): Callback | null {
  const q = new URLSearchParams(search);
  const state = q.get("state") ?? undefined;
  const error = q.get("error");
  if (error) return { error, description: q.get("error_description") ?? undefined, state };
  const code = q.get("code");
  if (code && state) return { code, state };
  return null;
}

// tokenRequest is the form body of a token request from a public client:
// the code with its verifier, or a refresh token. organization, when given
// with a refresh token, switches the session to that ward organization, or
// out of any when empty.
export function tokenRequest(p: { clientID: string } & ({ code: string; redirectURI: string; verifier: string } | { refreshToken: string; organization?: string })): URLSearchParams {
  const body = new URLSearchParams({ client_id: p.clientID });
  if ("code" in p) {
    body.set("grant_type", "authorization_code");
    body.set("code", p.code);
    body.set("redirect_uri", p.redirectURI);
    body.set("code_verifier", p.verifier);
  } else {
    body.set("grant_type", "refresh_token");
    body.set("refresh_token", p.refreshToken);
    if (p.organization !== undefined) body.set("organization", p.organization);
  }
  return body;
}

// tokensFrom reads a token response. Refreshing may leave out the ID token
// or, without rotation, the refresh token: the earlier ones stay.
export function tokensFrom(res: Record<string, unknown>, now: number, earlier?: Tokens): Tokens {
  if (typeof res.access_token !== "string" || !res.access_token) throw new Error("the token response has no access token");
  const expiresIn = typeof res.expires_in === "number" ? res.expires_in : Number(res.expires_in ?? 300);
  return {
    access_token: res.access_token,
    refresh_token: typeof res.refresh_token === "string" ? res.refresh_token : earlier?.refresh_token,
    id_token: typeof res.id_token === "string" ? res.id_token : earlier?.id_token,
    expires_at: now + (Number.isFinite(expiresIn) ? expiresIn : 300) * 1000,
  };
}

// needsRefresh says whether an access token is within margin of expiring.
export function needsRefresh(t: Pick<Tokens, "expires_at">, now: number, margin = 60_000): boolean {
  return t.expires_at - margin <= now;
}

export function decodeJWT(token: string): Record<string, unknown> {
  const part = token.split(".")[1];
  if (!part) throw new Error("the ID token is not a JWT");
  const b64 = part.replace(/-/g, "+").replace(/_/g, "/").padEnd(Math.ceil(part.length / 4) * 4, "=");
  const bytes = Uint8Array.from(atob(b64), (c) => c.charCodeAt(0));
  return JSON.parse(new TextDecoder().decode(bytes));
}

// checkIDToken checks the claims of the ID token the token endpoint gave:
// its issuer, that the console is its audience, the nonce sent with the
// request, and that it has not expired. The token came straight from the
// token endpoint over TLS, which OpenID Connect Core (3.1.3.7) accepts in
// place of checking the signature; ward verifies the access token itself.
export function checkIDToken(idToken: string, p: { issuer: string; clientID: string; nonce: string; now: number }): Record<string, unknown> {
  const c = decodeJWT(idToken);
  if (String(c.iss ?? "").replace(/\/+$/, "") !== p.issuer.replace(/\/+$/, "")) throw new Error("the ID token is from another issuer");
  const aud = Array.isArray(c.aud) ? c.aud : [c.aud];
  if (!aud.includes(p.clientID)) throw new Error("the ID token is for another app");
  if (c.nonce !== p.nonce) throw new Error("the ID token's nonce does not match the sign-in");
  if (typeof c.exp === "number" && c.exp * 1000 < p.now - 60_000) throw new Error("the ID token has expired");
  return c;
}

// endSessionURL signs the browser out of ward and brings it back.
export function endSessionURL(d: Discovery, p: { clientID: string; idToken?: string; redirectURI: string }): string | null {
  if (!d.end_session_endpoint) return null;
  const u = new URL(d.end_session_endpoint);
  u.searchParams.set("client_id", p.clientID);
  if (p.idToken) u.searchParams.set("id_token_hint", p.idToken);
  u.searchParams.set("post_logout_redirect_uri", p.redirectURI);
  return u.href;
}
