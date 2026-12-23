import type { DayTotal, Total } from "./api";
import { between } from "./days.ts";

const earlier = (day: string, days: number) => new Date(Date.parse(`${day}T00:00:00Z`) - days * 86_400_000).toISOString().slice(0, 10);

export interface DaySum {
  day: string;
  paid: number;
  refunded: number;
}

// daily is one currency day by day, each day of the range there.
export function daily(days: DayTotal[], currency: string, from: string, to: string): DaySum[] {
  const at = new Map(days.filter((d) => d.currency === currency).map((d) => [d.day, d]));
  return between(from, to).map((day) => ({ day, paid: at.get(day)?.amount ?? 0, refunded: at.get(day)?.refunded ?? 0 }));
}

// before is the days of a longer answer that are as many as a range has and
// end where it starts; undefined when the answer does not reach that far.
export function before(longer: { from: string; days: DayTotal[] }, currency: string, from: string, n: number): DaySum[] | undefined {
  const start = earlier(from, n);
  return start < longer.from ? undefined : daily(longer.days, currency, start, earlier(from, 1));
}

export const sum = (days: DaySum[], key: "paid" | "refunded") => days.reduce((n, d) => n + d[key], 0);

// currenciesOf are those paid in, the one with the most payments first.
export function currenciesOf(totals: Total[]): string[] {
  const count = new Map<string, number>();
  for (const x of totals) count.set(x.currency, (count.get(x.currency) ?? 0) + x.payments);
  return [...count].sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0])).map(([c]) => c);
}
