import { DataTable } from "@luminyra/console/data-table/data-table";
import { columns } from "@luminyra/console/lib/table";
import { PageHeader } from "@luminyra/console/page-header";
import { Figure, Figures } from "@luminyra/console/section";
import { Card } from "@luminyra/console/ui/card";
import { When } from "@luminyra/console/when";
import { useQuery } from "@tanstack/react-query";
import { getRouteApi, Link } from "@tanstack/react-router";
import { Coins, Wallet } from "lucide-react";
import { useTranslation } from "react-i18next";

import { Filters, PickFilter, TextFilter } from "@luminyra/console/filters";
import { AppFilter } from "@/components/app-filter";
import { AppName } from "@/components/app-name";
import { TitleCell } from "@/components/cells";
import { Money } from "@/components/money";
import { useMayChange } from "@/context/session";
import { GrantDialog } from "@/features/credit/grant-dialog";
import { useFilters } from "@luminyra/console/lib/use-filters";
import { useOptions } from "@/hooks/use-options";
import type { CreditAccount } from "@/lib/api";
import { creditQuery, ledgerAccountsQuery, pageSize, usePages } from "@/lib/queries";

const route = getRouteApi("/credit");

// Owed is what customers hold of each currency, all apps together: the four
// that most hold.
function Owed() {
  const { t } = useTranslation();
  const q = useQuery(ledgerAccountsQuery);
  const totals = [...(q.data?.credit ?? [])].sort((a, b) => b.accounts - a.accounts).slice(0, 4);
  if (totals.length === 0) return null;
  return (
    <Figures className="mb-5">
      {totals.map((c) => (
        <Figure key={c.currency} icon={Coins} label={t("credit.owed", { currency: c.currency })} value={<Money amount={c.balance} currency={c.currency} />} sub={<>{t("credit.holders", { count: c.accounts })} · {t("credit.held")} <Money amount={c.held} currency={c.currency} /></>} />
      ))}
    </Figures>
  );
}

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
        <Link to="/credit/$app/$customer" params={{ app: a.app, customer: a.customer_id }} search className="group block rounded-sm outline-ring focus-visible:outline-2">
          <TitleCell icon={Wallet} title={<span className="font-mono text-[13px] whitespace-normal [overflow-wrap:anywhere] group-hover:text-brand-ink">{a.customer_id}</span>} sub={<AppName app={a.app} />} />
        </Link>
      ),
    }),
    col.display({ id: "available", header: t("credit.available"), meta: { align: "right" }, cell: ({ row: { original: a } }) => <Money amount={a.available} currency={a.currency} className="font-medium" /> }),
    col.display({ id: "held", header: t("credit.held"), meta: { align: "right" }, cell: ({ row: { original: a } }) => <Money amount={a.held} currency={a.currency} /> }),
    col.display({ id: "time", header: t("credit.since"), cell: ({ row }) => <When value={row.original.create_time} /> }),
  ]);
  return (
    <>
      <PageHeader title={t("nav.pages.credit")} description={t("credit.description")} actions={mayChange && <GrantDialog />} />
      <Owed />
      <Card className="gap-0 py-0">
        <Filters active={active} onClear={clear} search={<TextFilter search label={t("common.customer")} placeholder={t("credit.searchHint")} value={search.customer} onChange={set("customer")} />}>
          <AppFilter value={search.app} onChange={set("app")} />
          <PickFilter label={t("common.currency")} value={search.currency} items={options.currencies} onChange={set("currency")} />
        </Filters>
        <DataTable error={list.error} key={key} columns={cols} rowId={(a) => `${a.app}/${a.customer_id}/${a.currency}`} loading={list.loading} empty={active ? t("common.noMatches") : t("credit.empty")} pageSize={pageSize} cursor={list.cursor} />
      </Card>
    </>
  );
}
