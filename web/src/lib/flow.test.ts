import assert from "node:assert/strict";
import { test } from "node:test";

import type { Payment } from "./api";
import { graph, rate, reasons, resultOf } from "./flow.ts";

const payment = (over: Partial<Payment>) => ({ app: "shop", provider: "stripe", status: "succeeded", amount: 100, currency: "USD", amount_refunded: 0, disputed: false, ...over }) as Payment;

test("what became of a payment", () => {
  assert.equal(resultOf(payment({})), "paid");
  assert.equal(resultOf(payment({ amount_refunded: 40 })), "paid");
  assert.equal(resultOf(payment({ amount_refunded: 100 })), "refunded");
  assert.equal(resultOf(payment({ amount_refunded: 100, disputed: true })), "disputed");
  assert.equal(resultOf(payment({ status: "requires_payment", failure_code: "card_declined" })), "failed");
  assert.equal(resultOf(payment({ status: "canceled" })), "canceled");
  assert.equal(resultOf(payment({ status: "processing" })), "open");
});

test("the rate leaves out payments under way, and a refund was a success", () => {
  assert.equal(rate([payment({}), payment({ amount_refunded: 100 }), payment({ status: "canceled" }), payment({ status: "canceled", failure_code: "expired" }), payment({ status: "processing" })]), 0.5);
  assert.equal(rate([payment({ status: "processing" })]), undefined);
});

test("amounts of two currencies are never one sum", () => {
  const { places, bands } = graph([payment({}), payment({ currency: "JPY", amount: 5000 }), payment({ amount: 50 })]);
  assert.deepEqual([...places[0].amounts], [["USD", 150], ["JPY", 5000]]);
  assert.deepEqual(bands.map((b) => b.count), [3, 3]);
});

test("reasons are ranked", () => {
  const no = (failure_code: string) => payment({ status: "canceled", failure_code });
  assert.deepEqual(reasons([no("a"), no("b"), no("b"), payment({})]).map((r) => [r.code, r.payments.length]), [["b", 2], ["a", 1]]);
});
