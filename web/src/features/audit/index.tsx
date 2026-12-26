import { DataTable } from "@luminyra/console/data-table/data-table";
import { columns } from "@luminyra/console/lib/table";
import { EntityIcon } from "@luminyra/console/entity-icon";
import { PageHeader } from "@luminyra/console/page-header";
import { Card } from "@luminyra/console/ui/card";
import { Hint, When } from "@luminyra/console/when";
import { getRouteApi, Link } from "@tanstack/react-router";
import { Blocks, CalendarCheck, CalendarX2, Gift, History, KeyRound, Landmark, type LucideIcon, Package, Repeat, Tag, Undo2 } from "lucide-react";
import { useTranslation } from "react-i18next";

import { RangeFilter, Filters, PickFilter, TextFilter } from "@luminyra/console/filters";
import { AppFilter } from "@/components/app-filter";
import { State } from "@/components/state";
import { useFilters } from "@luminyra/console/lib/use-filters";
import { Raw } from "@/components/raw";
import { useLabel } from "@/hooks/use-label";
import { actions, outcomes, useOptions } from "@/hooks/use-options";
import type { AuditEvent } from "@/lib/api";
import { summary } from "@/lib/audit";
import { span } from "@/lib/days";
import { auditQuery, pageSize, usePages } from "@/lib/queries";

const route = getRouteApi("/audit");

// Audit lists every change operators made through the console, newest
// first: who, what, why, and what came of it.
export function Audit() {
  const { t, i18n } = useTranslation();
  const label = useLabel();
  const search = route.useSearch();
  const { set, put, clear, active, key } = useFilters(search);
  const options = useOptions();
  const list = usePages(auditQuery({ app: search.app, operator_id: search.operator, action: search.action, outcome: search.outcome, resource_id: search.resource, ...span(search.from, search.to) }));
  const col = columns<AuditEvent>();
  const cols = col.columns([
    col.display({
      id: "action",
      header: t("audit.action"),
      cell: ({ row: { original: e } }) => (
        <span className="flex items-center gap-3">
          <ActionTile action={e.action} />
          <span className="flex min-w-0 flex-col gap-0.5">
            <span className="font-medium">{label("audit.actions", e.action.replace(".", "_"))}</span>
            <Resource event={e} />
          </span>
        </span>
      ),
    }),
    col.display({ id: "outcome", header: t("audit.outcome"), cell: ({ row }) => <State group="audit.outcomes" state={row.original.outcome} /> }),
    col.display({
      id: "operator",
      header: t("audit.operator"),
      cell: ({ row: { original: e } }) => (
        <span className="flex min-w-0 flex-col max-sm:items-end">
          <span className="[overflow-wrap:anywhere]">{e.operator_name || e.operator_id}</span>
          {e.operator_name && (
            <span className="max-w-44 truncate font-mono text-xs text-muted-foreground" title={e.operator_id}>
              {e.operator_id}
            </span>
          )}
        </span>
      ),
    }),
    col.display({ id: "reason", header: t("common.reason"), meta: { className: "max-w-xs", wide: true }, cell: ({ row }) => <span className="text-pretty [overflow-wrap:anywhere]">{row.original.reason || "—"}</span> }),
    col.display({
      id: "details",
      header: t("audit.details"),
      meta: { className: "max-w-xs", wide: true },
      cell: ({ row: { original: { details: { error, ...rest }, ...e } } }) => (
        <span className="flex flex-col gap-1">
          <Hint content={<pre className="font-mono text-xs">{JSON.stringify({ ...rest, error, client_ip: e.client_ip, request_id: e.request_id }, null, 2)}</pre>}>
            <code className="line-clamp-2 font-mono text-xs [overflow-wrap:anywhere] whitespace-normal text-muted-foreground">{summary(rest, i18n.resolvedLanguage) || (error ? t("audit.error") : "—")}</code>
          </Hint>
          {!!error && <Raw>{String(error)}</Raw>}
        </span>
      ),
    }),
    col.display({ id: "time", header: t("common.time"), cell: ({ row }) => <When value={row.original.time} /> }),
  ]);
  return (
    <>
      <PageHeader title={t("nav.pages.audit")} description={t("audit.description")} />
      <Card className="gap-0 py-0">
        <Filters active={active} onClear={clear}>
          <PickFilter label={t("audit.action")} value={search.action} items={actions.map((a) => ({ value: a, label: label("audit.actions", a.replace(".", "_")) }))} onChange={set("action")} />
          <PickFilter label={t("audit.outcome")} value={search.outcome} items={options.words("audit.outcomes", outcomes)} onChange={set("outcome")} />
          <AppFilter value={search.app} onChange={set("app")} />
          <TextFilter label={t("audit.operatorId")} value={search.operator} onChange={set("operator")} />
          <TextFilter label={t("audit.resource")} value={search.resource} onChange={set("resource")} />
          <RangeFilter label={t("filters.dates")} from={search.from} to={search.to} onChange={(from, to) => put({ from, to })} />
        </Filters>
        <DataTable error={list.error} key={key} columns={cols} rowId={(e) => e.id} loading={list.loading} empty={active ? t("common.noMatches") : t("audit.empty")} pageSize={pageSize} cursor={list.cursor} />
      </Card>
    </>
  );
}

const marks: Record<string, LucideIcon> = { "payment.refund": Undo2, "credit.grant": Gift, "subscription.cancel": CalendarX2, "subscription.resume": Repeat, "reconciliation.run": CalendarCheck };
// What was set up has the mark of its kind.
const kinds: Record<string, LucideIcon> = { provider: Landmark, app: Blocks, key: KeyRound, plan: Tag, pack: Package };

function ActionTile({ action }: { action: string }) {
  const Icon = marks[action] ?? kinds[action.split(".")[0]] ?? History;
  return <EntityIcon kind="payment" mark={<Icon />} />;
}

// Resource names what was changed, with a link to its page.
function Resource({ event: e }: { event: AuditEvent }) {
  const className = "font-mono text-xs font-normal text-link [overflow-wrap:anywhere]";
  const id = e.resource_id;
  if (e.resource_type === "payment") return <Link to="/payments/$payment" params={{ payment: id }} className={className}>{id}</Link>;
  if (e.resource_type === "subscription") return <Link to="/subscriptions/$subscription" params={{ subscription: id }} className={className}>{id}</Link>;
  if (e.resource_type === "reconciliation") return <Link to="/reconciliation/$day" params={{ day: id }} className={className}>{id}</Link>;
  if (e.resource_type === "provider") return <Link to="/providers/$provider" params={{ provider: id }} className={className}>{id}</Link>;
  if (e.app && ["app", "key", "plan", "pack"].includes(e.resource_type)) return <Link to="/settings" search={{ app: e.app }} className={className}>{id}</Link>;
  // A customer's credit is app/customer/currency, and the customer's own ID
  // may have a slash.
  const m = e.resource_type === "credit" && /^([^/]+)\/(.+)\/([^/]+)$/.exec(id);
  if (m) return <Link to="/credit/$app/$customer" params={{ app: m[1], customer: m[2] }} className={className}>{id}</Link>;
  return <span className="font-mono text-xs text-muted-foreground">{id}</span>;
}
