import assert from "node:assert/strict";
import { test } from "node:test";

import { answered, Once } from "./idempotency.ts";

function counter() {
  let n = 0;
  return () => `k${++n}`;
}

const failing = (error: unknown) => (key: string) => Promise.reject(Object.assign(error as object, { key }));

test("an attempt whose outcome is unknown keeps its key", async () => {
  const once = new Once(counter());
  for (const e of [new TypeError("Failed to fetch"), Object.assign(new Error(), { status: 503 }), Object.assign(new Error(), { status: 401 })]) {
    await assert.rejects(once.run(failing(e)));
    assert.equal((e as { key?: string }).key, "k1");
  }
  assert.equal(await once.run(async (key) => key), "k1");
});

test("an answered attempt gives the next one its own key", async () => {
  const once = new Once(counter());
  assert.equal(await once.run(async (key) => key), "k1");
  await assert.rejects(once.run(failing(Object.assign(new Error(), { status: 422 }))));
  assert.equal(await once.run(async (key) => key), "k3");
});

test("answered is a refusal only", () => {
  for (const status of [400, 403, 404, 409, 422]) assert.equal(answered({ status }), true);
  for (const e of [{ status: 500 }, { status: 503 }, { status: 401 }, new Error("x"), null]) assert.equal(answered(e), false);
});
