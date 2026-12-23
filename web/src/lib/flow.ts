import type { Payment } from "./api";

// Where payments went, for the overview: from the app that asked for one,
// through the provider that took it, to what became of it. It counts payments,
// as amounts of two currencies cannot be added up; the amounts are kept by
// currency beside the counts.

export const results = ["paid", "refunded", "disputed", "failed", "canceled", "open"] as const;
export type Result = (typeof results)[number];

// resultOf is what became of a payment. One whose last attempt was declined
// has failed so far, though its customer may still pay.
export function resultOf(p: Pick<Payment, "status" | "amount" | "amount_refunded" | "disputed" | "failure_code">): Result {
  if (p.status === "succeeded") return p.disputed ? "disputed" : p.amount_refunded >= p.amount ? "refunded" : "paid";
  return p.failure_code ? "failed" : p.status === "canceled" ? "canceled" : "open";
}

const settled = (r: Result) => r !== "open";
const went = (r: Result) => r === "paid" || r === "refunded" || r === "disputed";

// rate is the share of the payments that came to an end that succeeded, and
// undefined when none did.
export function rate(payments: Payment[]): number | undefined {
  const ended = payments.map(resultOf).filter(settled);
  return ended.length ? ended.filter(went).length / ended.length : undefined;
}

export interface Place {
  id: string;
  column: number;
  key: string;
  count: number;
  failed: number;
  // amounts are by currency, and never one sum.
  amounts: Map<string, number>;
}

export interface Band {
  from: string;
  to: string;
  provider: string;
  count: number;
  failed: number;
}

// graph is the flow's nodes, the busiest first and results in their own
// order, and the bands between them.
export function graph(payments: Payment[]): { places: Place[]; bands: Band[] } {
  const places = new Map<string, Place>();
  const bands = new Map<string, Band>();
  for (const p of payments) {
    const result = resultOf(p);
    const failed = Number(result === "failed");
    const keys = [p.app, p.provider, result];
    const ids = keys.map((k, i) => `${i} ${k}`);
    ids.forEach((id, column) => {
      const at = places.get(id) ?? { id, column, key: keys[column], count: 0, failed: 0, amounts: new Map() };
      at.count++;
      at.failed += failed;
      at.amounts.set(p.currency, (at.amounts.get(p.currency) ?? 0) + p.amount);
      places.set(id, at);
      if (!column) return;
      const name = `${ids[column - 1]}\n${id}`;
      const b = bands.get(name) ?? { from: ids[column - 1], to: id, provider: p.provider, count: 0, failed: 0 };
      b.count++;
      b.failed += failed;
      bands.set(name, b);
    });
  }
  const rank = (p: Place) => (p.column === 2 ? results.indexOf(p.key as Result) : -p.count);
  return { places: [...places.values()].sort((a, b) => a.column - b.column || rank(a) - rank(b) || a.key.localeCompare(b.key)), bands: [...bands.values()] };
}

// A band or a node is worth a look when a tenth of it failed, and more than
// once.
export const isFailing = (x: { count: number; failed: number }) => x.failed > 1 && x.failed / x.count >= 0.1;

// reasons are why payments failed, the most frequent first.
export function reasons(payments: Payment[]): { code: string; payments: Payment[] }[] {
  const out = new Map<string, Payment[]>();
  for (const p of payments) if (resultOf(p) === "failed") out.set(p.failure_code!, [...(out.get(p.failure_code!) ?? []), p]);
  return [...out].map(([code, payments]) => ({ code, payments })).sort((a, b) => b.payments.length - a.payments.length || a.code.localeCompare(b.code));
}
