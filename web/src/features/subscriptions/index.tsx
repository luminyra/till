import { getRouteApi, Link } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";

import { Id, TitleCell } from "@/components/cells";
import { DataTable } from "@/components/data-table/data-table";
import { columns } from "@/components/data-table/features";
import { ErrorAlert } from "@/components/error-alert";
import { Filters, PickFilter, TextFilter } from "@/components/filters";
import { PageHeader } from "@/components/page-header";
import { State } from "@/components/state";
import { Badge } from "@/components/ui/badge";
import { Card } from "@/components/ui/card";
import { When } from "@/components/when";
import { useFilters } from "@/hooks/use-filters";
import { subscriptionStatuses, useOptions } from "@/hooks/use-options";
import type { Subscription } from "@/lib/api";
import { pageSize, subscriptionsQuery, usePages } from "@/lib/queries";

const route = getRouteApi("/subscriptions");

// Subscriptions lists every subscription, newest first.
export function Subscriptions() {
  const { t } = useTranslation();
  const search = route.useSearch();
  const { set, clear, active, key } = useFilters(search);
  const options = useOptions();
  const list = usePages(subscriptionsQuery(search));
  const col = columns<Subscription>();
  const cols = col.columns([
    col.display({
      id: "subscription",
      header: t("subscriptions.plan"),
      cell: ({ row: { original: s } }) => (
        <Link to="/subscriptions/$subscription" params={{ subscription: s.id }} className="group block max-w-72 rounded-sm outline-ring focus-visible:outline-2">
          <TitleCell title={<span className="group-hover:text-brand-ink">{s.plan}</span>} sub={<span className="font-mono" title={s.id}>{s.id}</span>} />
        </Link>
      ),
    }),
    col.display({
      id: "status",
      header: t("common.status"),
      cell: ({ row: { original: s } }) => (
        <span className="flex flex-wrap items-center gap-1.5 max-sm:justify-end">
          <State group="subscriptions.statuses" state={s.status} />
          {s.cancel_at_period_end && s.status !== "canceled" && <Badge variant="warning">{t("subscriptions.ending")}</Badge>}
        </span>
      ),
    }),
    col.display({ id: "customer", header: t("common.customer"), cell: ({ row: { original: s } }) => <TitleCell title={<Id>{s.customer_id}</Id>} sub={s.app} /> }),
    col.display({ id: "period", header: t("subscriptions.periodEnd"), cell: ({ row }) => <When value={row.original.current_period_end} /> }),
    col.display({ id: "time", header: t("common.created"), cell: ({ row }) => <When value={row.original.create_time} /> }),
  ]);
  return (
    <>
      <PageHeader title={t("nav.pages.subscriptions")} description={t("subscriptions.description")} />
      <ErrorAlert error={list.error} className="mb-4" />
      <Card className="gap-0 py-0">
        <Filters active={active} onClear={clear} search={<TextFilter search label={t("common.search")} placeholder={t("subscriptions.searchHint")} value={search.q} onChange={set("q")} />}>
          <PickFilter label={t("common.status")} value={search.status} items={options.words("subscriptions.statuses", subscriptionStatuses)} onChange={set("status")} />
          <PickFilter label={t("common.app")} value={search.app} items={options.apps} onChange={set("app")} />
          <TextFilter label={t("subscriptions.plan")} value={search.plan} onChange={set("plan")} />
        </Filters>
        <DataTable key={key} columns={cols} rowId={(s) => s.id} loading={list.loading} empty={active ? t("common.noMatches") : t("subscriptions.empty")} pageSize={pageSize} cursor={list.cursor} />
      </Card>
    </>
  );
}
