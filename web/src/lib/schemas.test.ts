import assert from "node:assert/strict";
import { test } from "node:test";

import { amountIssue, currency, customer, day, reason } from "./schemas.ts";

test("a reason may not be blank nor endless", () => {
  assert.equal(reason.safeParse("  ").success, false);
  assert.equal(reason.parse(" broken on arrival "), "broken on arrival");
  assert.equal(reason.safeParse("x".repeat(501)).success, false);
});

test("a customer and a currency are normalized", () => {
  assert.equal(customer.safeParse("").success, false);
  assert.equal(customer.parse(" u-1 "), "u-1");
  assert.equal(currency.parse(" pts "), "PTS");
  assert.equal(currency.safeParse("US").success, false);
});

test("an amount is positive, of the currency, and at most the maximum", () => {
  assert.equal(amountIssue("12.50", "USD", 1250), null);
  assert.notEqual(amountIssue("12.51", "USD", 1250), null);
  assert.notEqual(amountIssue("0", "USD", 1250), null);
  assert.notEqual(amountIssue("1.5", "JPY", 1250), null);
  assert.notEqual(amountIssue("ten", "USD", 1250), null);
});

test("a day is empty or YYYY-MM-DD", () => {
  assert.equal(day.safeParse("").success, true);
  assert.equal(day.safeParse("2026-12-23").success, true);
  assert.equal(day.safeParse("23/12/2026").success, false);
});
