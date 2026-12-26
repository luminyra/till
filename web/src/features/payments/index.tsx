import { DataTable } from "@luminyra/console/data-table/data-table";
import { columns } from "@luminyra/console/lib/table";
import { PageHeader } from "@luminyra/console/page-header";
import { Segmented } from "@luminyra/console/segmented";
import { Badge } from "@luminyra/console/ui/badge";
import { Card } from "@luminyra/console/ui/card";
import { When } from "@luminyra/console/when";
import { getRouteApi, Link } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";

import { AppFilter } from "@/components/app-filter";
import { AppName } from "@/components/app-name";
import { Id, TitleCell } from "@/components/cells";
import { RangeFilter, Filters, PickFilter, TextFilter } from "@luminyra/console/filters";
import { ProviderTile } from "@/components/marks";
import { Money } from "@/components/money";
import { State } from "@/components/state";
import { useFailure } from "@/hooks/use-failure";
import { useFilters } from "@luminyra/console/lib/use-filters";
import { useLabel } from "@/hooks/use-label";
import { paymentStatuses, providers, useOptions } from "@/hooks/use-options";
import type { Payment } from "@/lib/api";
import { span } from "@/lib/days";
import { pageSize, paymentsQuery, usePages } from "@/lib/queries";

const route = getRouteApi("/payments");

const quicks = ["all", "requires_payment", "canceled", "disputed"] as const;

// Payments lists every payment, newest first, and finds one by any of the
// names it goes by.
export function Payments() {
  const { t } = useTranslation();
  const label = useLabel();
  const search = route.useSearch();
  const { set, put, clear, active, key } = useFilters(search);
  const options = useOptions();
  const navigate = route.useNavigate();
  const failure = useFailure();
  const { customer, from, to, ...rest } = search;
  const list = usePages(paymentsQuery({ ...rest, customer_id: customer, ...span(from, to) }));
  // The payments an operator looks for most, a press away.
  const quick = search.disputed ? (search.status ? undefined : "disputed") : (quicks.find((q) => q === (search.status ?? "all")) ?? undefined);
  const pick = (v: (typeof quicks)[number]) => void navigate({ to: "/payments", search: { ...search, status: v === "all" || v === "disputed" ? undefined : v, disputed: v === "disputed" ? "true" : undefined }, replace: true });
  const col = columns<Payment>();
  const cols = col.columns([
    col.display({
      id: "payment",
      header: t("payments.payment"),
      cell: ({ row: { original: p } }) => (
        <Link to="/payments/$payment" params={{ payment: p.id }} search className="group block max-w-72 rounded-sm outline-ring focus-visible:outline-2">
          <TitleCell mark={<ProviderTile provider={p.provider} />} title={<span className="group-hover:text-brand-ink">{p.description || p.pack || label("payments.purposes", p.purpose)}</span>} sub={<span className="font-mono" title={p.id}>{p.id}</span>} />
        </Link>
      ),
    }),
    col.display({ id: "amount", header: t("common.amount"), meta: { align: "right" }, cell: ({ row: { original: p } }) => <Money amount={p.amount} currency={p.currency} className="font-medium" /> }),
    col.display({
      id: "status",
      header: t("common.status"),
      cell: ({ row: { original: p } }) => (
        <span className="flex flex-wrap items-center gap-1.5 max-sm:justify-end">
          <State group="payments.statuses" state={p.status} />
          {p.failure_code && p.status !== "succeeded" && <span className="w-full text-xs text-pretty text-destructive">{failure(p.failure_code).why}</span>}
          {p.disputed && <Badge variant="destructive">{t("payments.disputed")}</Badge>}
          {p.amount_refunded > 0 && <Badge variant="warning">{t(p.amount_refunded >= p.amount ? "payments.refunded" : "payments.partlyRefunded")}</Badge>}
        </span>
      ),
    }),
    col.display({ id: "customer", header: t("common.customer"), cell: ({ row: { original: p } }) => <TitleCell title={<Id>{p.customer_id}</Id>} sub={<AppName app={p.app} />} /> }),
    col.display({ id: "provider", header: t("payments.provider"), meta: { className: "whitespace-nowrap" }, cell: ({ row: { original: p } }) => label("providers", p.provider) }),
    col.display({ id: "time", header: t("common.created"), cell: ({ row }) => <When value={row.original.create_time} /> }),
  ]);
  return (
    <>
      <PageHeader title={t("nav.pages.payments")} description={t("payments.description")} />
      <Card className="gap-0 py-0">
        <Filters
          active={active}
          onClear={clear}
          quick={<Segmented size="sm" className="max-w-full overflow-x-auto" label={t("payments.quick.label")} value={quick} onChange={pick} items={quicks.map((value) => ({ value, label: t(`payments.quick.${value}`) }))} />}
          search={<TextFilter search label={t("common.search")} placeholder={t("payments.searchHint")} value={search.q} onChange={set("q")} />}
        >
          <PickFilter label={t("common.status")} value={search.status} items={options.words("payments.statuses", paymentStatuses)} onChange={set("status")} />
          <PickFilter label={t("payments.provider")} value={search.provider} items={options.words("providers", providers)} onChange={set("provider")} />
          <AppFilter value={search.app} onChange={set("app")} />
          <PickFilter label={t("common.currency")} value={search.currency} items={options.currencies} onChange={set("currency")} />
          <PickFilter label={t("payments.dispute")} value={search.disputed} items={[{ value: "true", label: t("payments.disputed") }]} onChange={set("disputed")} />
          <TextFilter label={t("common.customer")} value={search.customer} onChange={set("customer")} />
          <RangeFilter label={t("filters.dates")} from={search.from} to={search.to} onChange={(from, to) => put({ from, to })} />
        </Filters>
        <DataTable error={list.error} key={key} columns={cols} rowId={(p) => p.id} loading={list.loading} empty={active ? t("common.noMatches") : t("payments.empty")} pageSize={pageSize} cursor={list.cursor} />
      </Card>
    </>
  );
}
