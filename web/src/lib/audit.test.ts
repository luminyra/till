import assert from "node:assert/strict";
import { test } from "node:test";

import { summary } from "./audit.ts";

test("an event's details read as a line", () => {
  assert.equal(summary({ amount: 1234, category: "", currency: "USD", customer: "u-1" }, "en"), "12.34 USD, customer: u-1");
  assert.equal(summary({ at_period_end: false, plan: "pro" }), "at_period_end: false, plan: pro");
  assert.equal(summary({ amount: 5 }), "amount: 5");
  assert.equal(summary({}), "");
});
