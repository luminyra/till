// The console's language writes its dates too, whatever the browser's is.
export const locale = (): string | undefined => globalThis.document?.documentElement.lang || undefined;

export function time(v: string | undefined): string {
  if (!v) return "—";
  const d = new Date(v);
  return Number.isNaN(d.getTime()) ? v : d.toLocaleString(locale());
}

export function relative(v: string | undefined, now = Date.now()): string {
  if (!v) return "—";
  const s = Math.round((new Date(v).getTime() - now) / 1000);
  const abs = Math.abs(s);
  const fmt = new Intl.RelativeTimeFormat(locale(), { numeric: "auto" });
  if (abs < 60) return fmt.format(s, "second");
  if (abs < 3600) return fmt.format(Math.round(s / 60), "minute");
  if (abs < 86400) return fmt.format(Math.round(s / 3600), "hour");
  return fmt.format(Math.round(s / 86400), "day");
}

// when writes a moment briefly: the time today, else the date and time,
// with the year only when it differs.
export function when(v: string | undefined, now = new Date()): string {
  if (!v) return "—";
  const d = new Date(v);
  if (Number.isNaN(d.getTime())) return v;
  const sameDay = d.toDateString() === now.toDateString();
  if (sameDay) return d.toLocaleTimeString(locale(), { hour: "2-digit", minute: "2-digit", second: "2-digit" });
  return d.toLocaleString(locale(), {
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
    ...(d.getFullYear() === now.getFullYear() ? {} : { year: "numeric" }),
  });
}

// dayName writes a day, YYYY-MM-DD, for reading: Dec 3, or with its year.
export function dayName(day: string, year = false): string {
  const d = new Date(`${day}T00:00:00Z`);
  if (Number.isNaN(d.getTime())) return day;
  return d.toLocaleDateString(locale(), { timeZone: "UTC", month: "short", day: "numeric", ...(year ? { year: "numeric" } : {}) });
}
