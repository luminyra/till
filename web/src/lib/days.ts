// Days, as YYYY-MM-DD. A list's filter takes days of the operator's own
// calendar; till's figures and reconciliations are of days in UTC.

// span is the moments, in RFC 3339, between which the days from and to lie,
// both included, in the browser's time zone. An empty day is no bound.
export function span(from: string | undefined, to: string | undefined): { from?: string; to?: string } {
  return { from: start(from, 0), to: start(to, 1) };
}

function start(day: string | undefined, plus: number): string | undefined {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(day ?? "");
  if (!m) return undefined;
  const d = new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3]) + plus);
  return Number.isNaN(d.getTime()) ? undefined : d.toISOString();
}

// between lists the days in UTC from one to another, both included.
export function between(from: string, to: string): string[] {
  const out: string[] = [];
  const last = Date.parse(`${to}T00:00:00Z`);
  for (let t = Date.parse(`${from}T00:00:00Z`); t <= last; t += 86_400_000) out.push(new Date(t).toISOString().slice(0, 10));
  return out;
}

// daysLeft is how many whole days there are until a moment: none on the last
// day, and fewer once it has passed.
export function daysLeft(until: string, now = Date.now()): number {
  return Math.floor((Date.parse(until) - now) / 86_400_000);
}

// yesterday is the last day in UTC that is over, which is the latest that
// can be reconciled.
export function yesterday(now = Date.now()): string {
  return new Date(now - 86_400_000).toISOString().slice(0, 10);
}
