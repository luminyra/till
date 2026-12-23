import { localeOf } from "@luminyra/console/lib/format";

export { localeOf as locale, relative, time, when } from "@luminyra/console/lib/format";

// dayName writes a day, YYYY-MM-DD, for reading: Dec 3, or with its year.
export function dayName(day: string, year = false): string {
  const d = new Date(`${day}T00:00:00Z`);
  if (Number.isNaN(d.getTime())) return day;
  return d.toLocaleDateString(localeOf(), { timeZone: "UTC", month: "short", day: "numeric", ...(year ? { year: "numeric" } : {}) });
}
