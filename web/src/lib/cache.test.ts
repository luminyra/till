import assert from "node:assert/strict";
import { test } from "node:test";

import { invalidates, shouldRetry, startsWith, unauthorized } from "./cache.ts";
import { qk } from "./query-keys.ts";

test("shouldRetry retries network and server failures once, never 4xx", () => {
  assert.equal(shouldRetry(0, new TypeError("Failed to fetch")), true);
  assert.equal(shouldRetry(0, Object.assign(new Error("x"), { status: 502 })), true);
  assert.equal(shouldRetry(1, Object.assign(new Error("x"), { status: 502 })), false);
  for (const s of [400, 401, 403, 404, 409, 429]) assert.equal(shouldRetry(0, Object.assign(new Error("x"), { status: s })), false);
});

test("unauthorized is a 401", () => {
  assert.equal(unauthorized(Object.assign(new Error("x"), { status: 401 })), true);
  assert.equal(unauthorized(Object.assign(new Error("x"), { status: 403 })), false);
  assert.equal(unauthorized(new Error("x")), false);
  assert.equal(unauthorized(null), false);
});

test("invalidates follows the mutation's meta", () => {
  assert.equal(invalidates(undefined, ["keys", ""]), true);
  assert.equal(invalidates(undefined, ["config"]), false);
  assert.equal(invalidates(undefined, ["me", "tok"]), false);
  assert.equal(invalidates(undefined, ["me-keys"]), true);
  assert.equal(invalidates(false, ["keys", ""]), false);
  assert.equal(invalidates([["models"], ["catalog"]], ["catalog"]), true);
  assert.equal(invalidates([["models"]], ["models-unpriced"]), false);
  assert.equal(invalidates([["route", "a"]], ["route", "a"]), true);
  assert.equal(invalidates([["route", "a"]], ["route", "b"]), false);
  assert.equal(invalidates([["route"]], ["route-status", "a"]), false);
});

test("startsWith compares objects by value", () => {
  assert.equal(startsWith(["usage", "/p", { by: "day", from: "1" }], ["usage", "/p", { from: "1", by: "day" }]), true);
  assert.equal(startsWith(["usage"], ["usage", "/p"]), false);
});

test("every query key has its own first segment", () => {
  const firsts = Object.entries(qk).map(([, f]) => (f as (...a: string[]) => readonly unknown[])("x", "x", "x")[0]);
  assert.equal(new Set(firsts).size, firsts.length);
});
