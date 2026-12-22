import { getRouteApi, Link } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";

import { Id, TitleCell } from "@/components/cells";
import { DataTable } from "@/components/data-table/data-table";
import { columns } from "@/components/data-table/features";
import { ErrorAlert } from "@/components/error-alert";
import { DayFilter, Filters, PickFilter, TextFilter } from "@/components/filters";
import { Money } from "@/components/money";
import { PageHeader } from "@/components/page-header";
import { State } from "@/components/state";
import { Badge } from "@/components/ui/badge";
import { Card } from "@/components/ui/card";
import { When } from "@/components/when";
import { useFilters } from "@/hooks/use-filters";
import { useLabel } from "@/hooks/use-label";
import { paymentStatuses, providers, useOptions } from "@/hooks/use-options";
import type { Payment } from "@/lib/api";
import { span } from "@/lib/days";
import { pageSize, paymentsQuery, usePages } from "@/lib/queries";

const route = getRouteApi("/payments");

// Payments lists every payment, newest first, and finds one by any of the
// names it goes by.
export function Payments() {
  const { t } = useTranslation();
  const label = useLabel();
  const search = route.useSearch();
  const { set, clear, active, key } = useFilters(search);
  const options = useOptions();
  const { customer, from, to, ...rest } = search;
  const list = usePages(paymentsQuery({ ...rest, customer_id: customer, ...span(from, to) }));
  const col = columns<Payment>();
  const cols = col.columns([
    col.display({
      id: "payment",
      header: t("payments.payment"),
      cell: ({ row: { original: p } }) => (
        <Link to="/payments/$payment" params={{ payment: p.id }} className="group block max-w-72 rounded-sm outline-ring focus-visible:outline-2">
          <TitleCell title={<span className="group-hover:text-brand-ink">{p.description || p.pack || label("payments.purposes", p.purpose)}</span>} sub={<span className="font-mono" title={p.id}>{p.id}</span>} />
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
          {p.disputed && <Badge variant="destructive">{t("payments.disputed")}</Badge>}
          {p.amount_refunded > 0 && <Badge variant="warning">{t(p.amount_refunded >= p.amount ? "payments.refunded" : "payments.partlyRefunded")}</Badge>}
        </span>
      ),
    }),
    col.display({ id: "customer", header: t("common.customer"), cell: ({ row: { original: p } }) => <TitleCell title={<Id>{p.customer_id}</Id>} sub={p.app} /> }),
    col.display({ id: "provider", header: t("payments.provider"), meta: { className: "whitespace-nowrap" }, cell: ({ row: { original: p } }) => label("providers", p.provider) }),
    col.display({ id: "time", header: t("common.created"), cell: ({ row }) => <When value={row.original.create_time} /> }),
  ]);
  return (
    <>
      <PageHeader title={t("nav.pages.payments")} description={t("payments.description")} />
      <ErrorAlert error={list.error} className="mb-4" />
      <Card className="gap-0 py-0">
        <Filters active={active} onClear={clear} search={<TextFilter search label={t("common.search")} placeholder={t("payments.searchHint")} value={search.q} onChange={set("q")} />}>
          <PickFilter label={t("common.status")} value={search.status} items={options.words("payments.statuses", paymentStatuses)} onChange={set("status")} />
          <PickFilter label={t("payments.provider")} value={search.provider} items={options.words("providers", providers)} onChange={set("provider")} />
          <PickFilter label={t("common.app")} value={search.app} items={options.apps} onChange={set("app")} />
          <PickFilter label={t("common.currency")} value={search.currency} items={options.currencies} onChange={set("currency")} />
          <PickFilter label={t("payments.dispute")} value={search.disputed} items={[{ value: "true", label: t("payments.disputed") }]} onChange={set("disputed")} />
          <TextFilter label={t("common.customer")} value={search.customer} onChange={set("customer")} />
          <DayFilter label={t("filters.from")} value={search.from} max={search.to} onChange={set("from")} />
          <DayFilter label={t("filters.to")} value={search.to} min={search.from} onChange={set("to")} />
        </Filters>
        <DataTable key={key} columns={cols} rowId={(p) => p.id} loading={list.loading} empty={active ? t("common.noMatches") : t("payments.empty")} pageSize={pageSize} cursor={list.cursor} />
      </Card>
    </>
  );
}
