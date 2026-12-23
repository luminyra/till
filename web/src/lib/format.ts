import { localeOf } from "@luminyra/console/lib/format";

export { localeOf as locale, relative, time, when } from "@luminyra/console/lib/format";

// dayName writes a day, YYYY-MM-DD, for reading: Dec 3, or with its year.
export function dayName(day: string, year = false): string {
  const d = new Date(`${day}T00:00:00Z`);
  if (Number.isNaN(d.getTime())) return day;
  return d.toLocaleDateString(localeOf(), { timeZone: "UTC", month: "short", day: "numeric", ...(year ? { year: "numeric" } : {}) });
}

// percent writes a part of a whole, with a decimal where it is small.
export function percent(part: number, whole: number): string {
  const p = whole ? (part / whole) * 100 : 0;
  return `${p > 0 && p < 10 ? p.toFixed(1) : Math.round(p)}%`;
}
