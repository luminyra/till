import { DocumentTitle } from "@luminyra/console/console";
import { DataTable } from "@luminyra/console/data-table/data-table";
import { ErrorAlert } from "@luminyra/console/error-alert";
import { columns } from "@luminyra/console/lib/table";
import { Section } from "@luminyra/console/section";
import { Segmented } from "@luminyra/console/segmented";
import { SelectDropdown } from "@luminyra/console/select-dropdown";
import { Skeleton } from "@luminyra/console/ui/skeleton";
import { useQuery } from "@tanstack/react-query";
import { getRouteApi, Link, useNavigate } from "@tanstack/react-router";
import { cn } from "cn";
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";

import { Columns } from "@/components/charts/columns";
import { Money } from "@/components/money";
import { useSession } from "@/context/session";
import { useLabel } from "@/hooks/use-label";
import { useOptions } from "@/hooks/use-options";
import type { Overview, Total } from "@/lib/api";
import { between } from "@/lib/days";
import { dayName } from "@/lib/format";
import { compact, money } from "@/lib/money";
import { overviewQuery } from "@/lib/queries";

const route = getRouteApi("/");
const everyApp = "every";

// OverviewPage is how the money goes: what wants a look, and what was paid
// and refunded by currency and provider over the last days.
export function OverviewPage() {
  const { t } = useTranslation();
  const { me } = useSession();
  const search = route.useSearch();
  const { days = 30, app } = search;
  const navigate = useNavigate();
  const options = useOptions();
  const q = useQuery(overviewQuery({ days, app }));
  const o = q.data;
  return (
    <>
      <section className="ticket mb-6 grid overflow-hidden rounded-3xl bg-ticket [--notch:12px] [--stub:calc(100%-17rem)] max-lg:mask-none lg:grid-cols-[1fr_17rem]">
        <DocumentTitle>{t("nav.pages.overview")}</DocumentTitle>
        <div className="flex min-w-0 flex-col justify-between gap-8 p-5 sm:p-8">
          <div>
            <h1 className="text-title">{t("nav.pages.overview")}</h1>
            <p className="mt-1 text-pretty text-muted-foreground">{t("overview.hello", { name: me.name || me.id })}</p>
            <div className="mt-5 flex flex-wrap items-center gap-2">
            {me.apps.length > 1 && (
              <SelectDropdown
                aria-label={t("common.app")}
                className="w-40"
                value={app ?? everyApp}
                items={[{ value: everyApp, label: t("overview.everyApp") }, ...options.apps]}
                onChange={(v) => void navigate({ to: "/", search: { ...search, app: v === everyApp ? undefined : v }, replace: true })}
              />
            )}
            <Segmented
              label={t("overview.range")}
              value={String(days)}
              onChange={(v) => void navigate({ to: "/", search: { ...search, days: v === "7" ? 7 : v === "90" ? 90 : undefined }, replace: true })}
              items={["7", "30", "90"].map((n) => ({ value: n, label: t("overview.days", { count: Number(n) }) }))}
            />
            </div>
          </div>
        </div>
        <div className="drawing hidden items-center border-l-2 border-dashed border-background lg:grid">
          <img src={`${import.meta.env.BASE_URL}cover.webp`} alt="" width={640} height={480} className="w-full" />
        </div>
      </section>
      <ErrorAlert error={q.error} className="mb-4" />
      <Attention overview={o} />
      <div className={cn("flex flex-col gap-6 transition-opacity", q.isPlaceholderData && "opacity-60")}>
        <Volume overview={o} />
        <Section flush title={t("overview.totals")} description={o && t("overview.span", { from: dayName(o.from), to: dayName(o.to) })}>
          <Totals totals={o?.totals} loading={q.isPending} />
        </Section>
      </div>
    </>
  );
}

// What a stub's color says, each dark enough for white on it.
const inks = { calm: "bg-[#0e7a72]", look: "bg-[#c2470f]", quiet: "bg-[#5a6785]" } as const;

// Attention is what wants a look now, whatever the range.
function Attention({ overview: o }: { overview?: Overview }) {
  const { t } = useTranslation();
  if (!o) {
    return (
      <ul className="mb-8 grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-4" aria-hidden="true">
        {Array.from({ length: 4 }, (_, i) => (
          <Skeleton key={i} className="h-24 rounded-2xl" />
        ))}
      </ul>
    );
  }
  const { open_disputes: disputes, past_due: pastDue, pending_refunds: refunds } = o.attention;
  const r = o.reconciliation;
  return (
    <ul className="mb-8 grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-4">
      <Pass stub={disputes} ink={disputes > 0 ? "look" : "calm"} title={t("overview.openDisputes")} note={t(disputes > 0 ? "overview.disputesWait" : "overview.nothingOpen")} link={(props) => <Link to="/disputes" search={{ state: "open" }} {...props} />} />
      <Pass stub={pastDue} ink={pastDue > 0 ? "look" : "calm"} title={t("overview.pastDue")} note={t(pastDue > 0 ? "overview.pastDueNote" : "overview.allPaid")} link={(props) => <Link to="/subscriptions" search={{ status: "past_due" }} {...props} />} />
      <Pass stub={refunds} ink={refunds > 0 ? "look" : "calm"} title={t("overview.pendingRefunds")} note={t(refunds > 0 ? "overview.refundsNote" : "overview.allSettled")} />
      <Pass
        stub={r ? r.problems : "—"}
        ink={!r ? "quiet" : r.problems > 0 ? "look" : "calm"}
        title={t("overview.problems")}
        note={r ? t("overview.reconciled", { day: dayName(r.day) }) : t("overview.neverReconciled")}
        link={(props) => (r ? <Link to="/reconciliation/$day" params={{ day: r.day }} {...props} /> : <Link to="/reconciliation" {...props} />)}
      />
    </ul>
  );
}

// Pass is one figure to know at a glance, on its stub, what it means
// beside it, and the page that has more.
function Pass({ stub, ink, title, note, link }: { stub: ReactNode; ink: keyof typeof inks; title: string; note: string; link?: (props: { className: string; children: ReactNode }) => ReactNode }) {
  const className = "ticket [--notch:7px] [--stub:4.5rem] group grid h-full min-h-24 grid-cols-[var(--stub)_1fr] overflow-hidden rounded-2xl bg-ticket ring-ring outline-none ring-inset focus-visible:ring-2";
  const children = (
    <>
      <span className={cn("grid place-items-center border-r-2 border-dashed border-background text-2xl font-semibold text-white tabular-nums", inks[ink])}>{stub}</span>
      <span className="flex min-w-0 flex-col justify-center gap-0.5 px-4 py-3">
        <span className={cn("font-medium", link && "transition-colors group-hover:text-brand-ink")}>{title}</span>
        <span className="text-xs text-pretty text-muted-foreground">{note}</span>
      </span>
    </>
  );
  return <li className="min-w-0">{link ? link({ className, children }) : <div className={className}>{children}</div>}</li>;
}

// Volume draws what was paid each day in one currency: amounts of two
// currencies share no axis.
function Volume({ overview: o }: { overview?: Overview }) {
  const { t, i18n } = useTranslation();
  const [picked, setPicked] = useState("");
  // The currency most is paid in comes first.
  const count = new Map<string, number>();
  for (const x of o?.totals ?? []) count.set(x.currency, (count.get(x.currency) ?? 0) + x.payments);
  const currencies = [...count].sort((a, b) => b[1] - a[1]).map(([c]) => c);
  const currency = currencies.includes(picked) ? picked : (currencies[0] ?? "");
  const paid = new Map(o?.days.filter((d) => d.currency === currency).map((d) => [d.day, d.amount]));
  const lng = i18n.resolvedLanguage;
  return (
    <Section
      title={t("overview.volume")}
      description={t("overview.volumeHint")}
      action={currencies.length > 1 && <Segmented label={t("common.currency")} value={currency} onChange={setPicked} items={currencies.map((c) => ({ value: c, label: c }))} />}
    >
      {o ? (
        <Columns label={t("overview.paid")} data={between(o.from, o.to).map((day) => ({ label: dayName(day), value: paid.get(day) ?? 0 }))} format={(v) => money(v, currency, lng)} tick={(v) => compact(v, currency, lng)} />
      ) : (
        <Skeleton className="h-55 w-full" />
      )}
    </Section>
  );
}

function Totals({ totals, loading }: { totals?: Total[]; loading: boolean }) {
  const { t } = useTranslation();
  const label = useLabel();
  const col = columns<Total>();
  const cols = col.columns([
    col.display({ id: "currency", header: t("common.currency"), cell: ({ row }) => <span className="font-medium">{row.original.currency}</span> }),
    col.display({ id: "provider", header: t("payments.provider"), cell: ({ row }) => label("providers", row.original.provider) }),
    col.display({ id: "payments", header: t("nav.pages.payments"), meta: { align: "right" }, cell: ({ row }) => row.original.payments }),
    col.display({ id: "amount", header: t("overview.paid"), meta: { align: "right" }, cell: ({ row: { original: x } }) => <Money amount={x.amount} currency={x.currency} className="font-medium" /> }),
    col.display({ id: "fees", header: t("overview.fees"), meta: { align: "right" }, cell: ({ row: { original: x } }) => <Money amount={x.fees} currency={x.currency} /> }),
    col.display({ id: "refunds", header: t("payments.refunds"), meta: { align: "right" }, cell: ({ row }) => row.original.refunds }),
    col.display({ id: "refunded", header: t("payments.refunded"), meta: { align: "right" }, cell: ({ row: { original: x } }) => <Money amount={x.refunded} currency={x.currency} /> }),
  ]);
  return <DataTable columns={cols} rowId={(x) => `${x.currency}/${x.provider}`} data={totals} loading={loading} empty={t("overview.noVolume")} />;
}
