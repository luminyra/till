import assert from "node:assert/strict";
import { test } from "node:test";

import { toneOf } from "./tone.ts";

test("a state has a tone, and an unknown one is quiet", () => {
  assert.equal(toneOf("succeeded"), "ok");
  assert.equal(toneOf("needs_response"), "bad");
  assert.equal(toneOf("past_due"), "warn");
  assert.equal(toneOf("constructor"), "off");
  assert.equal(toneOf(undefined), "off");
});
