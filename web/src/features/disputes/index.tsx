import { getRouteApi, Link } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";

import { Id } from "@/components/cells";
import { DataTable } from "@/components/data-table/data-table";
import { columns } from "@/components/data-table/features";
import { ErrorAlert } from "@/components/error-alert";
import { Filters, PickFilter } from "@/components/filters";
import { Money } from "@/components/money";
import { PageHeader } from "@/components/page-header";
import { State } from "@/components/state";
import { Card } from "@/components/ui/card";
import { When } from "@/components/when";
import { useFilters } from "@/hooks/use-filters";
import { useLabel } from "@/hooks/use-label";
import { useOptions } from "@/hooks/use-options";
import type { Dispute } from "@/lib/api";
import { disputesQuery, pageSize, usePages } from "@/lib/queries";

const route = getRouteApi("/disputes");

// Disputes lists the payments that customers dispute with their banks.
// They are answered in Stripe's dashboard, not here.
export function Disputes() {
  const { t } = useTranslation();
  const label = useLabel();
  const search = route.useSearch();
  const { set, clear, active, key } = useFilters(search);
  const options = useOptions();
  const list = usePages(disputesQuery(search));
  const col = columns<Dispute>();
  const cols = col.columns([
    col.display({ id: "id", header: t("disputes.dispute"), cell: ({ row }) => <Id>{row.original.id}</Id> }),
    col.display({ id: "amount", header: t("common.amount"), meta: { align: "right" }, cell: ({ row: { original: d } }) => <Money amount={d.amount} currency={d.currency} className="font-medium" /> }),
    col.display({ id: "status", header: t("common.status"), cell: ({ row }) => <State group="disputes.statuses" state={row.original.status} /> }),
    col.display({ id: "reason", header: t("common.reason"), cell: ({ row }) => label("disputes.reasons", row.original.reason) }),
    col.display({
      id: "payment",
      header: t("payments.payment"),
      cell: ({ row: { original: d } }) => (
        <Link to="/payments/$payment" params={{ payment: d.payment_id }} className="text-link">
          <Id>{d.payment_id}</Id>
        </Link>
      ),
    }),
    col.display({ id: "app", header: t("common.app"), cell: ({ row }) => row.original.app }),
    col.display({ id: "due", header: t("disputes.due"), cell: ({ row: { original: d } }) => <When value={d.open ? d.due_time : undefined} /> }),
    col.display({ id: "time", header: t("disputes.opened"), cell: ({ row }) => <When value={row.original.create_time} /> }),
  ]);
  return (
    <>
      <PageHeader title={t("nav.pages.disputes")} description={t("disputes.description")} />
      <ErrorAlert error={list.error} className="mb-4" />
      <Card className="gap-0 py-0">
        <Filters active={active} onClear={clear}>
          <PickFilter label={t("common.status")} value={search.state} items={options.words("disputes.states", ["open", "closed"])} onChange={set("state")} />
          <PickFilter label={t("common.app")} value={search.app} items={options.apps} onChange={set("app")} />
        </Filters>
        <DataTable key={key} columns={cols} rowId={(d) => d.id} loading={list.loading} empty={active ? t("common.noMatches") : t("disputes.empty")} pageSize={pageSize} cursor={list.cursor} />
      </Card>
    </>
  );
}
