import { DataTable } from "@luminyra/console/data-table/data-table";
import { ErrorAlert } from "@luminyra/console/error-alert";
import { Facts } from "@luminyra/console/facts";
import { columns } from "@luminyra/console/lib/table";
import { Count, Counts, moreLink, overviewColumns, Picture, Todo, Todos } from "@luminyra/console/overview";
import { PageHeader } from "@luminyra/console/page-header";
import { Section } from "@luminyra/console/section";
import { Segmented } from "@luminyra/console/segmented";
import { SelectDropdown } from "@luminyra/console/select-dropdown";
import { Skeleton } from "@luminyra/console/ui/skeleton";
import { useQuery } from "@tanstack/react-query";
import { getRouteApi, Link, useNavigate } from "@tanstack/react-router";
import { cn } from "cn";
import { CalendarCheck, Repeat, Scale, Undo2 } from "lucide-react";
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";

import { Columns } from "@/components/charts/columns";
import { Money } from "@/components/money";
import { State } from "@/components/state";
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

// OverviewPage is how the money goes: in a line what wants a look now, then
// what to do about it, what was paid and refunded by currency and provider
// over the last days, and how the last reconciliation went.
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
      <PageHeader
        title={t("nav.pages.overview")}
        description={<Attention overview={o} />}
        actions={
          me.apps.length > 1 && (
            <SelectDropdown
              aria-label={t("common.app")}
              className="w-36"
              value={app ?? everyApp}
              items={[{ value: everyApp, label: t("overview.everyApp") }, ...options.apps]}
              onChange={(v) => void navigate({ to: "/", search: { ...search, app: v === everyApp ? undefined : v }, replace: true })}
            />
          )
        }
      />
      <ErrorAlert error={q.error} className="mb-5" />
      {(o || !q.error) && (
        <div className={cn(overviewColumns, "transition-opacity", q.isPlaceholderData && "opacity-60")}>
          <div>
            <Waiting overview={o} app={app} />
            <Volume
              overview={o}
              range={
                <Segmented
                  label={t("overview.range")}
                  value={String(days)}
                  onChange={(v) => void navigate({ to: "/", search: { ...search, days: v === "7" ? 7 : v === "90" ? 90 : undefined }, replace: true })}
                  items={["7", "30", "90"].map((n) => ({ value: n, label: t("overview.days", { count: Number(n) }) }))}
                />
              }
            />
            <Section flush title={t("overview.totals")} description={o && t("overview.span", { from: dayName(o.from), to: dayName(o.to) })}>
              <Totals totals={o?.totals} loading={q.isPending} />
            </Section>
          </div>
          <div>
            <Reconciled overview={o} />
          </div>
        </div>
      )}
    </>
  );
}

// Attention is how much wants a look now, whatever the range.
function Attention({ overview: o }: { overview?: Overview }) {
  const { t } = useTranslation();
  if (!o) return <Counts>{null}</Counts>;
  const { open_disputes: disputes, past_due: pastDue, pending_refunds: refunds } = o.attention;
  const problems = o.reconciliation?.problems;
  return (
    <Counts>
      <Count label={t("overview.openDisputes")} tone={disputes > 0 ? "bad" : undefined}>{disputes}</Count>
      <Count label={t("overview.pastDue")} tone={pastDue > 0 ? "warn" : undefined}>{pastDue}</Count>
      <Count label={t("overview.pendingRefunds")} tone={refunds > 0 ? "warn" : undefined}>{refunds}</Count>
      <Count label={t("overview.problems")} tone={problems ? "bad" : undefined}>{problems ?? "—"}</Count>
    </Counts>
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

// Volume draws what was paid each day in one currency: amounts of two
// currencies share no axis. The range is that of the totals under it too.
function Volume({ overview: o, range }: { overview?: Overview; range: ReactNode }) {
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
      action={range}
    >
      {currencies.length > 1 && <Segmented label={t("common.currency")} value={currency} onChange={setPicked} items={currencies.map((c) => ({ value: c, label: c }))} />}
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
