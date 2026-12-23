import { BarList } from "@luminyra/console/charts/bar-list";
import { Metric } from "@luminyra/console/charts/metric";
import { DataTable } from "@luminyra/console/data-table/data-table";
import { ErrorAlert } from "@luminyra/console/error-alert";
import { Facts } from "@luminyra/console/facts";
import { FlowEmpty } from "@luminyra/console/flow-empty";
import { columns } from "@luminyra/console/lib/table";
import { moreLink, overviewColumns, Picture, Todo, Todos } from "@luminyra/console/overview";
import { PageHeader } from "@luminyra/console/page-header";
import { Figures, Section } from "@luminyra/console/section";
import { Segmented } from "@luminyra/console/segmented";
import { SelectDropdown } from "@luminyra/console/select-dropdown";
import { Button } from "@luminyra/console/ui/button";
import { Skeleton } from "@luminyra/console/ui/skeleton";
import { useQuery, type UseQueryResult } from "@tanstack/react-query";
import { getRouteApi, Link, useNavigate } from "@tanstack/react-router";
import { cn } from "cn";
import { ArrowRight, Banknote, CalendarCheck, CircleCheckBig, Repeat, Scale, Undo2 } from "lucide-react";
import { lazy, Suspense, useState } from "react";
import { useTranslation } from "react-i18next";

import { providerColor, ProviderTile } from "@/components/marks";
import { Money } from "@/components/money";
import { State } from "@/components/state";
import { useSession } from "@/context/session";
import { useFailure } from "@/hooks/use-failure";
import { useLabel } from "@/hooks/use-label";
import { useOptions } from "@/hooks/use-options";
import type { Overview, Payment, Total } from "@/lib/api";
import { rate, reasons } from "@/lib/flow";
import { dayName, percent } from "@/lib/format";
import { compact, digits, figure, money } from "@/lib/money";
import { overviewQuery, recentQuery } from "@/lib/queries";
import { before, currenciesOf, daily, sum } from "@/lib/series";

import { FlowView } from "./flow-view";
import { PaymentsDialog, type Shown } from "./payments-dialog";

const Daily = lazy(() => import("./daily").then((m) => ({ default: m.Daily })));

const route = getRouteApi("/");
const everyApp = "every";

// OverviewPage answers, for the range at its top: how much came in, how much
// of it went back and how many payments succeed; what needs doing; then where
// payments went, why some failed, and the money by day, currency and provider.
// Amounts are always of one currency, the one picked.
export function OverviewPage() {
  const { t } = useTranslation();
  const { me } = useSession();
  const search = route.useSearch();
  const { days = 30, app } = search;
  const navigate = useNavigate();
  const options = useOptions();
  const q = useQuery(overviewQuery({ days, app }));
  const o = q.data;
  const recent = useQuery({ ...recentQuery({ from: o && `${o.from}T00:00:00Z`, app }), enabled: !!o });
  const [shown, setShown] = useState<Shown | null>(null);
  const currencies = currenciesOf(o?.totals ?? []);
  const currency = search.currency && currencies.includes(search.currency) ? search.currency : (currencies[0] ?? "");
  const go = (next: Partial<typeof search>) => void navigate({ to: "/", search: { ...search, ...next }, replace: true });
  return (
    <>
      <PageHeader
        title={t("nav.pages.overview")}
        description={o ? t("overview.span", { from: dayName(o.from), to: dayName(o.to) }) : t("overview.description")}
        actions={
          <>
            {me.apps.length > 1 && <SelectDropdown aria-label={t("common.app")} className="w-36" value={app ?? everyApp} items={[{ value: everyApp, label: t("overview.everyApp") }, ...options.apps]} onChange={(v) => go({ app: v === everyApp ? undefined : v })} />}
            {currencies.length > 1 && <SelectDropdown aria-label={t("overview.currency")} className="w-28" value={currency} items={currencies.map((c) => ({ value: c, label: c }))} onChange={(currency) => go({ currency })} />}
            <Segmented label={t("overview.range")} value={String(days)} onChange={(v) => go({ days: v === "7" ? 7 : v === "90" ? 90 : undefined })} items={["7", "30", "90"].map((n) => ({ value: n, label: t("overview.days", { count: Number(n) }) }))} />
          </>
        }
      />
      <ErrorAlert error={q.error} className="mb-5" />
      {(o || !q.error) && (
        <div className={cn("transition-opacity", q.isPlaceholderData && "opacity-60")}>
          <Headline overview={o} days={days} app={app} currency={currency} payments={recent.data?.payments} />
          <div className={overviewColumns}>
            <div>
              <Waiting overview={o} app={app} />
              <Flow overview={o} recent={recent} onSee={(title, payments) => setShown({ title, payments })} />
              <Volume overview={o} currency={currency} />
              <Section flush title={t("overview.totals")} description={t("overview.totalsHint")}>
                <Totals totals={o?.totals} loading={q.isPending} />
              </Section>
            </div>
            <div>
              <Failures recent={recent} onSee={setShown} />
              <Makeup totals={o?.totals} />
              <Reconciled overview={o} />
            </div>
          </div>
        </div>
      )}
      <PaymentsDialog shown={shown} onClose={() => setShown(null)} />
    </>
  );
}

// longer is a range that also holds the one before, where till has one.
const longer: Record<number, number | undefined> = { 7: 30, 30: 90 };

// Headline is the range in four figures. Money is of the currency picked;
// the rate and the disputes count payments of every currency.
function Headline({ overview: o, days, app, currency, payments }: { overview?: Overview; days: number; app?: string; currency: string; payments?: Payment[] }) {
  const { t, i18n } = useTranslation();
  const more = useQuery({ ...overviewQuery({ days: longer[days] ?? days, app }), enabled: !!longer[days] });
  const lng = i18n.resolvedLanguage;
  const now = o && currency ? daily(o.days, currency, o.from, o.to) : [];
  // An answer kept from another range or app says nothing of this one.
  const past = o && currency && longer[days] && more.data && !more.isPlaceholderData ? before(more.data, currency, o.from, days) : undefined;
  const [paid, refunded] = [sum(now, "paid"), sum(now, "refunded")];
  const share = payments && rate(payments);
  const byDay = new Map<string, Payment[]>();
  for (const p of payments ?? []) byDay.set(p.create_time.slice(0, 10), [...(byDay.get(p.create_time.slice(0, 10)) ?? []), p]);
  const rates = [...byDay].map(([day, ps]) => ({ day, rate: rate(ps) })).filter((r): r is { day: string; rate: number } => r.rate !== undefined).sort((a, b) => a.day.localeCompare(b.day));
  const named = (label: string) => (currency ? t("overview.inCurrency", { label, currency }) : label);
  const trend = (key: "paid" | "refunded") => (now.length ? { values: now.map((d) => d[key]), label: (i: number) => `${dayName(now[i].day)}  ${money(now[i][key], currency, lng)}` } : undefined);
  const disputes = o?.attention.open_disputes ?? 0;
  const full = (v: number) => <span title={money(v, currency, lng)}>{figure(v, currency, lng)}</span>;
  return (
    <Figures className="mb-5">
      <Metric icon={Banknote} label={named(t("overview.revenue"))} value={full(paid)} loading={!o} change={{ now: paid, before: past && sum(past, "paid"), good: "up", days }} trend={trend("paid")} />
      <Metric icon={CircleCheckBig} label={t("overview.rate")} value={share === undefined ? "—" : percent(share, 1)} loading={!o || !payments} trend={rates.length > 1 ? { values: rates.map((r) => r.rate), label: (i) => `${dayName(rates[i].day)}  ${percent(rates[i].rate, 1)}` } : undefined} />
      <Metric icon={Undo2} label={named(t("payments.refunds"))} value={full(refunded)} loading={!o} change={{ now: refunded, before: past && sum(past, "refunded"), good: "down", days }} trend={trend("refunded")} />
      <Metric icon={Scale} label={t("overview.openDisputes")} value={disputes} tone={disputes > 0 ? "alert" : undefined} loading={!o} />
    </Figures>
  );
}

type Recent = Pick<UseQueryResult<{ payments: Payment[]; more: boolean }>, "data" | "error">;

// Flow is where the newest payments of the range went, or what it will look
// like.
function Flow({ overview: o, recent: q, onSee }: { overview?: Overview; recent: Recent; onSee: (title: string, payments: Payment[]) => void }) {
  const { t } = useTranslation();
  const n = q.data?.payments.length ?? 0;
  return (
    <Section flush title={t("flow.title")} description={n ? t(q.data!.more ? "flow.newest" : "flow.whole", { count: n }) : t("flow.hint")}>
      <ErrorAlert error={q.error} className="m-4 w-auto sm:m-5" />
      {q.data && o ? (
        n > 0 ? (
          <FlowView payments={q.data.payments} range={{ from: o.from, to: o.to }} onSee={onSee} />
        ) : (
          <FlowEmpty columns={[{ title: t("flow.columns.app"), kind: "application" }, { title: t("flow.columns.provider"), kind: "payment" }, { title: t("flow.columns.result"), kind: "result" }]} action={<Button size="sm" nativeButton={false} render={<Link to="/payments" />}>{t("flow.empty.action")}<ArrowRight /></Button>}>
            {t("flow.empty.text")}
          </FlowEmpty>
        )
      ) : (
        !q.error && <Skeleton className="m-4 h-72 sm:m-5" />
      )}
    </Section>
  );
}

// Failures ranks why payments failed, each opening those it counts.
function Failures({ recent: q, onSee }: { recent: Recent; onSee: (shown: Shown) => void }) {
  const { t } = useTranslation();
  const failure = useFailure();
  if (q.error) return null;
  const list = reasons(q.data?.payments ?? []);
  const few = 6;
  return (
    <Section title={t("overview.failures")} description={t("overview.failuresHint")}>
      {!q.data ? (
        <Skeleton className="h-32" />
      ) : (
        <BarList
          label={t("overview.failures")}
          format={String}
          total={list.reduce((n, r) => n + r.payments.length, 0)}
          empty={t("overview.noFailures")}
          items={list.slice(0, few).map(({ code, payments }) => {
            const { why, fix, known } = failure(code);
            return { key: code, name: why, label: why, value: payments.length, color: "var(--destructive)", note: known ? undefined : code, onOpen: () => onSee({ title: why, hint: fix, payments }) };
          })}
        />
      )}
      {list.length > few && <p className="text-xs text-muted-foreground">{t("overview.moreFailures", { count: list.length - few })}</p>}
    </Section>
  );
}

// Makeup is what the range's payments are made of, by provider and by
// currency. Both count payments; each currency's amount stands beside it.
function Makeup({ totals }: { totals?: Total[] }) {
  const { t, i18n } = useTranslation();
  const label = useLabel();
  if (totals?.length === 0) return null;
  const add = (key: "provider" | "currency") => {
    const out = new Map<string, { count: number; amount: number }>();
    for (const x of totals ?? []) out.set(x[key], { count: (out.get(x[key])?.count ?? 0) + x.payments, amount: (out.get(x[key])?.amount ?? 0) + x.amount });
    return [...out].sort((a, b) => b[1].count - a[1].count);
  };
  return (
    <Section title={t("overview.makeup")} description={t("overview.makeupHint")}>
      {!totals ? (
        <Skeleton className="h-48" />
      ) : (
        <>
          <BarList label={t("payments.provider")} format={String} items={add("provider").map(([key, { count }]) => ({ key, name: label("providers", key), label: label("providers", key), icon: <ProviderTile provider={key} />, value: count, color: providerColor(key) }))} />
          <div className="border-t pt-4">
            <BarList label={t("common.currency")} format={String} items={add("currency").map(([key, { count, amount }]) => ({ key, name: key, label: key, value: count, note: money(amount, key, i18n.resolvedLanguage) }))} />
          </div>
        </>
      )}
    </Section>
  );
}

// Waiting is what is behind those figures and where each is dealt with. till
// has no list of pending refunds, so theirs leads nowhere.
function Waiting({ overview: o, app }: { overview?: Overview; app?: string }) {
  const { t } = useTranslation();
  const { open_disputes: disputes = 0, past_due: pastDue = 0, pending_refunds: refunds = 0 } = o?.attention ?? {};
  const r = o?.reconciliation;
  const problems = r?.problems ?? 0;
  const count = [disputes, pastDue, refunds, problems].filter((n) => n > 0).length;
  return (
    <Todos title={t("overview.todo")} count={count} done={t("overview.todoNone")} loading={!o}>
      {disputes > 0 && (
        <Todo icon={<Scale />} tone="bad" title={t("overview.disputesTodo", { count: disputes })} action={<Link to="/disputes" search={{ state: "open", app }} className={moreLink}>{t("overview.fix.disputes")}</Link>}>
          {t("overview.disputesWait")}
        </Todo>
      )}
      {r && problems > 0 && (
        <Todo icon={<CalendarCheck />} tone="bad" title={t("overview.problemsTodo", { count: problems })} action={<Link to="/reconciliation/$day" params={{ day: r.day }} className={moreLink}>{t("overview.fix.problems")}</Link>}>
          {t("overview.reconciled", { day: dayName(r.day) })}
        </Todo>
      )}
      {pastDue > 0 && (
        <Todo icon={<Repeat />} title={t("overview.pastDueTodo", { count: pastDue })} action={<Link to="/subscriptions" search={{ status: "past_due", app }} className={moreLink}>{t("overview.fix.pastDue")}</Link>}>
          {t("overview.pastDueNote")}
        </Todo>
      )}
      {refunds > 0 && (
        <Todo icon={<Undo2 />} title={t("overview.refundsTodo", { count: refunds })}>
          {t("overview.refundsNote")}
        </Todo>
      )}
    </Todos>
  );
}

// Reconciled is the last day compared with the providers' books.
function Reconciled({ overview: o }: { overview?: Overview }) {
  const { t } = useTranslation();
  const r = o?.reconciliation;
  return (
    <Section title={t("nav.pages.reconciliation")} action={<Link to="/reconciliation" className={moreLink}>{t("overview.everyDay")}</Link>}>
      <div className="flex items-center gap-4">
        <Picture />
        <p className="text-xs text-pretty text-muted-foreground">{t("overview.reconciliationHint")}</p>
      </div>
      {!o ? (
        <Skeleton className="h-16 w-full" />
      ) : r ? (
        <Facts
          align="end"
          items={[
            [t("overview.lastDay"), <Link key="day" to="/reconciliation/$day" params={{ day: r.day }} className="text-link">{dayName(r.day, true)}</Link>],
            [t("common.status"), <State key="state" group="reconciliation.statuses" state={r.status} />],
          ]}
        />
      ) : (
        <p className="text-sm text-muted-foreground">{t("overview.neverReconciled")}</p>
      )}
    </Section>
  );
}

// Volume draws what was paid and refunded each day in the currency picked:
// amounts of two currencies share no axis.
function Volume({ overview: o, currency }: { overview?: Overview; currency: string }) {
  const { t, i18n } = useTranslation();
  if (o?.totals.length === 0) return null;
  return (
    <Section title={currency ? t("overview.inCurrency", { label: t("overview.volume"), currency }) : t("overview.volume")} description={t("overview.volumeHint")}>
      <Suspense fallback={<Skeleton className="h-62" />}>{o ? <Daily days={daily(o.days, currency, o.from, o.to)} format={(v) => (v >= 10_000 * 10 ** digits(currency) ? compact(v, currency, i18n.resolvedLanguage) : figure(v, currency, i18n.resolvedLanguage))} /> : <Skeleton className="h-62" />}</Suspense>
    </Section>
  );
}

function Totals({ totals, loading }: { totals?: Total[]; loading: boolean }) {
  const { t } = useTranslation();
  const label = useLabel();
  const col = columns<Total>();
  const cols = col.columns([
    col.display({ id: "currency", header: t("common.currency"), cell: ({ row }) => <span className="font-medium">{row.original.currency}</span> }),
    col.display({ id: "provider", header: t("payments.provider"), cell: ({ row }) => <span className="flex items-center gap-2.5"><ProviderTile provider={row.original.provider} />{label("providers", row.original.provider)}</span> }),
    col.display({ id: "payments", header: t("nav.pages.payments"), meta: { align: "right" }, cell: ({ row }) => row.original.payments }),
    col.display({ id: "amount", header: t("overview.paid"), meta: { align: "right" }, cell: ({ row: { original: x } }) => <Money amount={x.amount} currency={x.currency} className="font-medium" /> }),
    col.display({ id: "fees", header: t("overview.fees"), meta: { align: "right" }, cell: ({ row: { original: x } }) => <Money amount={x.fees} currency={x.currency} /> }),
    col.display({ id: "refunds", header: t("payments.refunds"), meta: { align: "right" }, cell: ({ row }) => row.original.refunds }),
    col.display({ id: "refunded", header: t("payments.refunded"), meta: { align: "right" }, cell: ({ row: { original: x } }) => <Money amount={x.refunded} currency={x.currency} /> }),
  ]);
  return <DataTable columns={cols} rowId={(x) => `${x.currency}/${x.provider}`} data={totals} loading={loading} empty={t("overview.noVolume")} />;
}
