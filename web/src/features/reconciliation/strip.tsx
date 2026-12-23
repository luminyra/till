import { Section } from "@luminyra/console/section";
import { Link } from "@tanstack/react-router";
import { cn } from "cn";
import { Check, LoaderCircle, Minus, TriangleAlert } from "lucide-react";
import { useTranslation } from "react-i18next";

import { useLabel } from "@/hooks/use-label";
import type { ReconciledDay } from "@/lib/api";
import { between, yesterday } from "@/lib/days";
import { dayName } from "@/lib/format";

const looks = {
  ok: { icon: Check, look: "bg-success/10 text-success" },
  problems: { icon: TriangleAlert, look: "bg-warning/15 text-warning ring-1 ring-warning/50" },
  processing: { icon: LoaderCircle, look: "bg-brand-wash text-brand-ink" },
  absent: { icon: Minus, look: "border border-dashed text-muted-foreground" },
} as const;

const shown = 28;

// Strip is the last four weeks a day each, so that a day with problems or one
// that was never compared stands out, and is a press away.
export function Strip({ days }: { days: ReconciledDay[] }) {
  const { t } = useTranslation();
  const label = useLabel();
  const last = yesterday();
  const at = new Map(days.map((d) => [d.day, d]));
  // The list may reach less far back than the strip: those days are not known.
  const reach = days.length >= shown ? "" : (days.at(-1)?.day ?? "");
  const range = between(new Date(Date.parse(`${last}T00:00:00Z`) - (shown - 1) * 86_400_000).toISOString().slice(0, 10), last).filter((d) => d >= reach);
  const stateOf = (day: string): keyof typeof looks => {
    const d = at.get(day);
    return !d ? "absent" : d.running ? "processing" : d.status === "ok" ? "ok" : d.status ? "problems" : "absent";
  };
  const counts = new Map<string, number>();
  for (const d of range) counts.set(stateOf(d), (counts.get(stateOf(d)) ?? 0) + 1);
  return (
    <Section className="mb-5" title={t("reconciliation.strip")} description={t("reconciliation.stripHint")}>
      <ul className="grid grid-cols-7 gap-1.5 sm:grid-cols-14" aria-label={t("reconciliation.strip")}>
        {range.map((day) => {
          const state = stateOf(day);
          const { icon: Icon, look } = looks[state];
          const n = at.get(day)?.problems.length ?? 0;
          return (
            <li key={day}>
              <Link to="/reconciliation/$day" params={{ day }} className={cn("flex h-13 flex-col items-center justify-center gap-0.5 rounded-lg outline-ring hover:brightness-95 focus-visible:outline-2 focus-visible:outline-offset-2 dark:hover:brightness-125", look)} title={`${dayName(day)}, ${label("reconciliation.statuses", state)}`}>
                <span className="flex items-center gap-0.5 text-xs font-medium"><Icon className="size-3.5" aria-hidden="true" />{n > 0 && n}</span>
                <span className="text-[11px] whitespace-nowrap tabular-nums">{Number(day.slice(5, 7))}/{Number(day.slice(8))}</span>
                <span className="sr-only">{label("reconciliation.statuses", state)}</span>
              </Link>
            </li>
          );
        })}
      </ul>
      <ul className="flex flex-wrap gap-x-4 gap-y-1 text-sm" aria-hidden="true">
        {(["ok", "problems", "processing", "absent"] as const).filter((s) => counts.get(s)).map((s) => {
          const Icon = looks[s].icon;
          return <li key={s} className="flex items-center gap-1.5"><span className={cn("grid size-5 place-items-center rounded", looks[s].look)}><Icon className="size-3" /></span>{label("reconciliation.statuses", s)} <span className="font-medium tabular-nums">{counts.get(s)}</span></li>;
        })}
      </ul>
    </Section>
  );
}
