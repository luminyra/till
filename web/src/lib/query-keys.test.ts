import assert from "node:assert/strict";
import { test } from "node:test";

import { qk } from "./query-keys.ts";

test("every query key has its own first segment", () => {
  const firsts = Object.entries(qk).map(([, f]) => (f as (...a: string[]) => readonly unknown[])("x", "x")[0]);
  assert.equal(new Set(firsts).size, firsts.length);
});
