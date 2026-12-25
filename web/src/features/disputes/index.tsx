import { DataTable } from "@luminyra/console/data-table/data-table";
import { columns } from "@luminyra/console/lib/table";
import { PageHeader } from "@luminyra/console/page-header";
import { EntityIcon } from "@luminyra/console/entity-icon";
import { Figure, Figures } from "@luminyra/console/section";
import { Badge } from "@luminyra/console/ui/badge";
import { Card } from "@luminyra/console/ui/card";
import { When } from "@luminyra/console/when";
import { useInfiniteQuery } from "@tanstack/react-query";
import { getRouteApi, Link } from "@tanstack/react-router";
import { Clock, MessageSquareWarning, Scale } from "lucide-react";
import { useTranslation } from "react-i18next";

import { AppFilter } from "@/components/app-filter";
import { AppName } from "@/components/app-name";
import { Id } from "@/components/cells";
import { Filters, PickFilter } from "@luminyra/console/filters";
import { Money } from "@/components/money";
import { State } from "@/components/state";
import { useFilters } from "@luminyra/console/lib/use-filters";
import { useLabel } from "@/hooks/use-label";
import { useOptions } from "@/hooks/use-options";
import type { Dispute } from "@/lib/api";
import { daysLeft } from "@/lib/days";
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
    col.display({ id: "id", header: t("disputes.dispute"), cell: ({ row }) => <span className="flex items-center gap-2.5"><EntityIcon kind="result" mark={<Scale className={row.original.open ? "text-destructive" : undefined} />} /><Id>{row.original.id}</Id></span> }),
    col.display({ id: "amount", header: t("common.amount"), meta: { align: "right" }, cell: ({ row: { original: d } }) => <Money amount={d.amount} currency={d.currency} className="font-medium" /> }),
    col.display({ id: "status", header: t("common.status"), cell: ({ row }) => <State group="disputes.statuses" state={row.original.status} /> }),
    col.display({ id: "reason", header: t("common.reason"), meta: { className: "min-w-40" }, cell: ({ row }) => label("disputes.reasons", row.original.reason) }),
    col.display({
      id: "payment",
      header: t("payments.payment"),
      cell: ({ row: { original: d } }) => (
        <Link to="/payments/$payment" params={{ payment: d.payment_id }} className="text-link">
          <Id>{d.payment_id}</Id>
        </Link>
      ),
    }),
    col.display({ id: "app", header: t("common.app"), cell: ({ row }) => <AppName app={row.original.app} /> }),
    col.display({ id: "due", header: t("disputes.due"), cell: ({ row: { original: d } }) => <Due dispute={d} /> }),
    col.display({ id: "time", header: t("disputes.opened"), cell: ({ row }) => <When value={row.original.create_time} /> }),
  ]);
  return (
    <>
      <PageHeader title={t("nav.pages.disputes")} description={t("disputes.description")} />
      <Standing app={search.app} />
      <Card className="gap-0 py-0">
        <Filters active={active} onClear={clear}>
          <PickFilter label={t("common.status")} value={search.state} items={options.words("disputes.states", ["open", "closed"])} onChange={set("state")} />
          <AppFilter value={search.app} onChange={set("app")} />
        </Filters>
        <DataTable error={list.error} key={key} columns={cols} rowId={(d) => d.id} loading={list.loading} empty={active ? t("common.noMatches") : t("disputes.empty")} pageSize={pageSize} cursor={list.cursor} />
      </Card>
    </>
  );
}

// Standing is how many disputes are open, how many of them wait for an answer
// and when the first of those is due, whatever the list below is narrowed to.
function Standing({ app }: { app?: string }) {
  const { t } = useTranslation();
  const q = useInfiniteQuery(disputesQuery({ state: "open", app }));
  const open = q.data?.pages.flatMap((p) => p.items) ?? [];
  const asked = open.filter((d) => d.status.endsWith("needs_response"));
  const next = asked.flatMap((d) => d.due_time ?? []).sort()[0];
  // The API counts none: past the pages read there may be more.
  const written = (n: number) => (q.data ? (q.hasNextPage ? `${n}+` : n) : "—");
  return (
    <Figures columns={3} className="mb-5">
      <Figure icon={Scale} label={t("disputes.figures.open")} loading={q.isPending} value={written(open.length)} sub={app && <AppName app={app} />} />
      <Figure icon={MessageSquareWarning} label={t("disputes.figures.asked")} loading={q.isPending} value={written(asked.length)} tone={asked.length ? "alert" : undefined} sub={t(asked.length ? "disputes.answerAtStripe" : "disputes.figures.noneAsked")} />
      <Figure icon={Clock} label={t("disputes.figures.next")} loading={q.isPending} value={next ? <Left until={next} /> : "—"} sub={next && <When value={next} />} />
    </Figures>
  );
}

// Left is how many days there are to answer in, the same wherever it stands.
function Left({ until }: { until: string }) {
  const { t } = useTranslation();
  const left = daysLeft(until);
  return left < 0 ? t("disputes.late") : left === 0 ? t("disputes.today") : t("disputes.left", { count: left });
}

// Due is when an open dispute must be answered by, and how many days are left
// while it waits for an answer: one that is answered late is lost.
function Due({ dispute: d }: { dispute: Dispute }) {
  if (!d.open || !d.due_time) return <When value={undefined} />;
  return (
    <span className="flex flex-wrap items-center gap-2 max-sm:justify-end">
      <When value={d.due_time} />
      {d.status.endsWith("needs_response") && <Badge variant={daysLeft(d.due_time) < 3 ? "destructive" : "warning"}><Left until={d.due_time} /></Badge>}
    </span>
  );
}
