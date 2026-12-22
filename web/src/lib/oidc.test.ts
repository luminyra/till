import assert from "node:assert/strict";
import { test } from "node:test";

import { authorizeURL, base64url, challenge, checkDiscovery, checkIDToken, decodeJWT, discoveryURL, endSessionURL, needsRefresh, parseCallback, randomToken, redirectURI, tokenRequest, tokensFrom } from "./oidc.ts";

const d = { issuer: "https://auth.example.com", authorization_endpoint: "https://auth.example.com/oauth2/authorize", token_endpoint: "https://auth.example.com/oauth2/token", end_session_endpoint: "https://auth.example.com/oauth2/logout" };

const jwt = (claims: Record<string, unknown>) => `${base64url(new TextEncoder().encode('{"alg":"EdDSA"}'))}.${base64url(new TextEncoder().encode(JSON.stringify(claims)))}.sig`;

test("challenge is S256 of the verifier (RFC 7636 appendix B)", async () => {
  assert.equal(await challenge("dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"), "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM");
});

test("randomToken makes unique 43-character verifiers in the unreserved alphabet", () => {
  const a = randomToken();
  assert.equal(a.length, 43);
  assert.match(a, /^[A-Za-z0-9_-]+$/);
  assert.notEqual(a, randomToken());
});

test("discovery is the issuer's own", () => {
  assert.equal(discoveryURL("https://auth.example.com/"), "https://auth.example.com/.well-known/openid-configuration");
  assert.deepEqual(checkDiscovery(d, "https://auth.example.com/"), d);
  assert.throws(() => checkDiscovery({ ...d, issuer: "https://evil.example.com" }, d.issuer));
  assert.throws(() => checkDiscovery({ issuer: d.issuer }, d.issuer));
});

test("redirectURI drops the query and the hash", () => {
  assert.equal(redirectURI(new URL("https://console.example.com/ward/?code=1#/routes")), "https://console.example.com/ward/");
});

test("authorizeURL asks for a code with PKCE", () => {
  const u = new URL(authorizeURL(d, { clientID: "app", redirectURI: "https://c.example.com/", state: "s", nonce: "n", challenge: "c" }));
  assert.equal(u.origin + u.pathname, d.authorization_endpoint);
  assert.equal(u.searchParams.get("response_type"), "code");
  assert.equal(u.searchParams.get("client_id"), "app");
  assert.equal(u.searchParams.get("redirect_uri"), "https://c.example.com/");
  assert.equal(u.searchParams.get("code_challenge"), "c");
  assert.equal(u.searchParams.get("code_challenge_method"), "S256");
  assert.equal(u.searchParams.get("state"), "s");
  assert.equal(u.searchParams.get("nonce"), "n");
  assert.match(u.searchParams.get("scope") ?? "", /^openid\b/);
});

test("parseCallback reads a code, an error or nothing", () => {
  assert.deepEqual(parseCallback("?code=abc&state=xyz"), { code: "abc", state: "xyz" });
  assert.deepEqual(parseCallback("?error=access_denied&error_description=no&state=xyz"), { error: "access_denied", description: "no", state: "xyz" });
  assert.equal(parseCallback("?code=abc"), null);
  assert.equal(parseCallback(""), null);
});

test("tokenRequest sends the verifier or the refresh token, with the client ID", () => {
  const code = tokenRequest({ clientID: "app", code: "abc", redirectURI: "https://c.example.com/", verifier: "v" });
  assert.equal(code.toString(), "client_id=app&grant_type=authorization_code&code=abc&redirect_uri=https%3A%2F%2Fc.example.com%2F&code_verifier=v");
  const refresh = tokenRequest({ clientID: "app", refreshToken: "r" });
  assert.equal(refresh.toString(), "client_id=app&grant_type=refresh_token&refresh_token=r");
  assert.equal(tokenRequest({ clientID: "app", refreshToken: "r", organization: "o" }).get("organization"), "o");
  assert.equal(tokenRequest({ clientID: "app", refreshToken: "r", organization: "" }).get("organization"), "");
});

test("tokensFrom keeps earlier tokens that a refresh leaves out", () => {
  const first = tokensFrom({ access_token: "a", refresh_token: "r", id_token: "i", expires_in: 900 }, 1000);
  assert.deepEqual(first, { access_token: "a", refresh_token: "r", id_token: "i", expires_at: 901_000 });
  const next = tokensFrom({ access_token: "b", refresh_token: "r2", expires_in: 900 }, 2000, first);
  assert.deepEqual(next, { access_token: "b", refresh_token: "r2", id_token: "i", expires_at: 902_000 });
  assert.throws(() => tokensFrom({}, 0));
});

test("needsRefresh a minute before expiry", () => {
  assert.equal(needsRefresh({ expires_at: 100_000 }, 30_000), false);
  assert.equal(needsRefresh({ expires_at: 100_000 }, 40_000), true);
});

test("checkIDToken checks issuer, audience, nonce and expiry", () => {
  const now = 1_800_000_000_000;
  const good = { iss: d.issuer, aud: "app", nonce: "n", exp: now / 1000 + 300, sub: "u" };
  const p = { issuer: d.issuer, clientID: "app", nonce: "n", now };
  assert.equal(checkIDToken(jwt(good), p).sub, "u");
  assert.equal(decodeJWT(jwt({ name: "Ada 中" })).name, "Ada 中");
  assert.doesNotThrow(() => checkIDToken(jwt({ ...good, aud: ["other", "app"] }), p));
  assert.throws(() => checkIDToken(jwt({ ...good, iss: "https://evil.example.com" }), p), /issuer/);
  assert.throws(() => checkIDToken(jwt({ ...good, aud: "other" }), p), /another app/);
  assert.throws(() => checkIDToken(jwt({ ...good, nonce: "m" }), p), /nonce/);
  assert.throws(() => checkIDToken(jwt({ ...good, exp: now / 1000 - 3600 }), p), /expired/);
  assert.throws(() => checkIDToken("nope", p));
});

test("endSessionURL hints the ID token and comes back", () => {
  const u = new URL(endSessionURL(d, { clientID: "app", idToken: "i", redirectURI: "https://c.example.com/" })!);
  assert.equal(u.searchParams.get("id_token_hint"), "i");
  assert.equal(u.searchParams.get("client_id"), "app");
  assert.equal(u.searchParams.get("post_logout_redirect_uri"), "https://c.example.com/");
  assert.equal(endSessionURL({ ...d, end_session_endpoint: undefined }, { clientID: "app", redirectURI: "x" }), null);
});
