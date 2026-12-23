import assert from "node:assert/strict";
import { test } from "node:test";

import { before, currenciesOf, daily, sum } from "./series.ts";

const day = (day: string, currency: string, amount: number) => ({ day, currency, payments: 1, amount, refunded: 1 });

test("a range has every day, in one currency", () => {
  assert.deepEqual(daily([day("2026-12-02", "USD", 5), day("2026-12-02", "JPY", 900)], "USD", "2026-12-01", "2026-12-03").map((d) => d.paid), [0, 5, 0]);
});

test("the range before ends where this one starts, or is not known", () => {
  const longer = { from: "2026-11-25", days: [day("2026-11-30", "USD", 7), day("2026-12-01", "USD", 5), day("2026-11-28", "USD", 1)] };
  assert.equal(sum(before(longer, "USD", "2026-12-01", 3)!, "paid"), 8);
  assert.equal(before(longer, "USD", "2026-12-01", 7), undefined);
});

test("the currency paid in most comes first", () => {
  const total = (currency: string, payments: number) => ({ currency, provider: "stripe", payments, amount: 0, fees: 0, refunds: 0, refunded: 0 });
  assert.deepEqual(currenciesOf([total("CNY", 3), total("USD", 4), total("CNY", 2)]), ["CNY", "USD"]);
});
