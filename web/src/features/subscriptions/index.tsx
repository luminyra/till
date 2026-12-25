import { DataTable } from "@luminyra/console/data-table/data-table";
import { columns } from "@luminyra/console/lib/table";
import { PageHeader } from "@luminyra/console/page-header";
import { type StatePart, StateBar } from "@luminyra/console/charts/state-bar";
import { EntityIcon } from "@luminyra/console/entity-icon";
import { Badge } from "@luminyra/console/ui/badge";
import { Card } from "@luminyra/console/ui/card";
import { When } from "@luminyra/console/when";
import { useQuery } from "@tanstack/react-query";
import { getRouteApi, Link } from "@tanstack/react-router";
import { Repeat } from "lucide-react";
import { useTranslation } from "react-i18next";

import { AppName } from "@/components/app-name";
import { Id, TitleCell } from "@/components/cells";
import { Filters, PickFilter, TextFilter } from "@luminyra/console/filters";
import { State } from "@/components/state";
import { useFilters } from "@luminyra/console/lib/use-filters";
import { useLabel } from "@/hooks/use-label";
import { subscriptionStatuses, useOptions } from "@/hooks/use-options";
import type { Subscription } from "@/lib/api";
import { toneOf } from "@/lib/tone";
import { pageSize, subscriptionSampleQuery, subscriptionsQuery, usePages } from "@/lib/queries";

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
          <TitleCell mark={<EntityIcon kind="payment" mark={<Repeat />} />} title={<span className="group-hover:text-brand-ink">{s.plan}</span>} sub={<span className="font-mono" title={s.id}>{s.id}</span>} />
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
    col.display({ id: "customer", header: t("common.customer"), cell: ({ row: { original: s } }) => <TitleCell title={<Id>{s.customer_id}</Id>} sub={<AppName app={s.app} />} /> }),
    col.display({ id: "period", header: t("subscriptions.periodEnd"), cell: ({ row }) => <When value={row.original.current_period_end} /> }),
    col.display({ id: "time", header: t("common.created"), cell: ({ row }) => <When value={row.original.create_time} /> }),
  ]);
  return (
    <>
      <PageHeader title={t("nav.pages.subscriptions")} description={t("subscriptions.description")} />
      <States app={search.app} onPick={set("status")} />
      <Card className="gap-0 py-0">
        <Filters active={active} onClear={clear} search={<TextFilter search label={t("common.search")} placeholder={t("subscriptions.searchHint")} value={search.q} onChange={set("q")} />}>
          <PickFilter label={t("common.status")} value={search.status} items={options.words("subscriptions.statuses", subscriptionStatuses)} onChange={set("status")} />
          <PickFilter label={t("common.app")} value={search.app} items={options.apps} onChange={set("app")} />
          <TextFilter label={t("subscriptions.plan")} value={search.plan} onChange={set("plan")} />
        </Filters>
        <DataTable error={list.error} key={key} columns={cols} rowId={(s) => s.id} loading={list.loading} empty={active ? t("common.noMatches") : t("subscriptions.empty")} pageSize={pageSize} cursor={list.cursor} />
      </Card>
    </>
  );
}

// States is how many subscriptions are in each state, each a press away from
// its list. Nothing shows until that is known, or while there are none.
function States({ app, onPick }: { app?: string; onPick: (status: string) => void }) {
  const { t } = useTranslation();
  const label = useLabel();
  const { data } = useQuery(subscriptionSampleQuery(app));
  if (!data?.items.length) return null;
  const n = (status: string) => data.items.filter((s) => s.status === status).length;
  return (
    <div className="mb-5 rounded-xl border bg-card px-4 py-4 sm:px-5">
      <StateBar label={t("subscriptions.states")} parts={subscriptionStatuses.map((key) => ({ key, label: label("subscriptions.statuses", key), count: n(key), tone: key === "trialing" ? "ok" : (toneOf(key) as StatePart["tone"]), onOpen: () => onPick(key) }))}>
        <p className="text-sm text-muted-foreground">{t(data.more ? "subscriptions.newest" : "subscriptions.whole", { count: data.items.length })}</p>
      </StateBar>
    </div>
  );
}
