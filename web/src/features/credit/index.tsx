import { DataTable } from "@luminyra/console/data-table/data-table";
import { columns } from "@luminyra/console/lib/table";
import { PageHeader } from "@luminyra/console/page-header";
import { Card } from "@luminyra/console/ui/card";
import { When } from "@luminyra/console/when";
import { getRouteApi, Link } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";

import { Filters, PickFilter, TextFilter } from "@luminyra/console/filters";
import { Money } from "@/components/money";
import { useMayChange } from "@/context/session";
import { GrantDialog } from "@/features/credit/grant-dialog";
import { useFilters } from "@luminyra/console/lib/use-filters";
import { useOptions } from "@/hooks/use-options";
import type { CreditAccount } from "@/lib/api";
import { creditQuery, pageSize, usePages } from "@/lib/queries";

const route = getRouteApi("/credit");

// Credit lists the customers' prepaid credit, an account per currency.
export function Credit() {
  const { t } = useTranslation();
  const mayChange = useMayChange();
  const search = route.useSearch();
  const { set, clear, active, key } = useFilters(search);
  const options = useOptions();
  const list = usePages(creditQuery({ app: search.app, customer_id: search.customer, currency: search.currency }));
  const col = columns<CreditAccount>();
  const cols = col.columns([
    col.display({
      id: "customer",
      header: t("common.customer"),
      cell: ({ row: { original: a } }) => (
        <Link to="/credit/$app/$customer" params={{ app: a.app, customer: a.customer_id }} className="font-mono text-[13px] text-link [overflow-wrap:anywhere]">
          {a.customer_id}
        </Link>
      ),
    }),
    col.display({ id: "app", header: t("common.app"), cell: ({ row }) => row.original.app }),
    col.display({ id: "available", header: t("credit.available"), meta: { align: "right" }, cell: ({ row: { original: a } }) => <Money amount={a.available} currency={a.currency} className="font-medium" /> }),
    col.display({ id: "held", header: t("credit.held"), meta: { align: "right" }, cell: ({ row: { original: a } }) => <Money amount={a.held} currency={a.currency} /> }),
    col.display({ id: "time", header: t("credit.since"), cell: ({ row }) => <When value={row.original.create_time} /> }),
  ]);
  return (
    <>
      <PageHeader title={t("nav.pages.credit")} description={t("credit.description")} actions={mayChange && <GrantDialog />} />
      <Card className="gap-0 py-0">
        <Filters active={active} onClear={clear} search={<TextFilter search label={t("common.customer")} placeholder={t("credit.searchHint")} value={search.customer} onChange={set("customer")} />}>
          <PickFilter label={t("common.app")} value={search.app} items={options.apps} onChange={set("app")} />
          <PickFilter label={t("common.currency")} value={search.currency} items={options.currencies} onChange={set("currency")} />
        </Filters>
        <DataTable error={list.error} key={key} columns={cols} rowId={(a) => `${a.app}/${a.customer_id}/${a.currency}`} loading={list.loading} empty={active ? t("common.noMatches") : t("credit.empty")} pageSize={pageSize} cursor={list.cursor} />
      </Card>
    </>
  );
}
