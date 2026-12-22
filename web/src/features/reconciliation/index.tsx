import { Link, useNavigate } from "@tanstack/react-router";
import { CalendarSearch } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";

import { DataTable } from "@/components/data-table/data-table";
import { columns } from "@/components/data-table/features";
import { ErrorAlert } from "@/components/error-alert";
import { PageHeader } from "@/components/page-header";
import { State } from "@/components/state";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { When } from "@/components/when";
import { useMayChange } from "@/context/session";
import { RunButton } from "@/features/reconciliation/run-button";
import type { ReconciledDay } from "@/lib/api";
import { yesterday } from "@/lib/days";
import { pageSize, reconciliationsQuery, usePages } from "@/lib/queries";

// Reconciliation lists the days compared with the providers, newest first.
export function Reconciliation() {
  const { t } = useTranslation();
  const mayChange = useMayChange();
  const list = usePages(reconciliationsQuery);
  const col = columns<ReconciledDay>();
  const cols = col.columns([
    col.display({
      id: "day",
      header: t("reconciliation.day"),
      cell: ({ row: { original: d } }) => (
        <Link to="/reconciliation/$day" params={{ day: d.day }} className="font-medium text-link tabular-nums">
          {d.day}
        </Link>
      ),
    }),
    col.display({ id: "status", header: t("common.status"), cell: ({ row: { original: d } }) => <State group="reconciliation.statuses" state={d.running ? "processing" : d.status} pulse={d.running} /> }),
    col.display({ id: "transactions", header: t("reconciliation.transactions"), meta: { align: "right" }, cell: ({ row }) => row.original.transactions }),
    col.display({ id: "matched", header: t("reconciliation.matched"), meta: { align: "right" }, cell: ({ row }) => row.original.matched }),
    col.display({ id: "posted", header: t("reconciliation.posted"), meta: { align: "right" }, cell: ({ row }) => row.original.posted }),
    col.display({ id: "problems", header: t("reconciliation.problems"), meta: { align: "right" }, cell: ({ row }) => row.original.problems.length }),
    col.display({ id: "run", header: t("reconciliation.lastRun"), cell: ({ row }) => <When value={row.original.run_time} /> }),
    ...(mayChange ? [col.display({ id: "actions", header: "", cell: ({ row }) => <RunButton day={row.original} small /> })] : []),
  ]);
  return (
    <>
      <PageHeader title={t("nav.pages.reconciliation")} description={t("reconciliation.description")} actions={<GoToDay />} />
      <ErrorAlert error={list.error} className="mb-4" />
      <Card className="gap-0 py-0">
        <DataTable columns={cols} rowId={(d) => d.day} loading={list.loading} empty={t("reconciliation.empty")} pageSize={pageSize} cursor={list.cursor} />
      </Card>
    </>
  );
}

// GoToDay opens a day by its date, one never reconciled too.
function GoToDay() {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const [day, setDay] = useState("");
  return (
    <form
      className="flex items-center gap-2"
      onSubmit={(e) => {
        e.preventDefault();
        if (day) void navigate({ to: "/reconciliation/$day", params: { day } });
      }}
    >
      <Input type="date" aria-label={t("reconciliation.day")} value={day} max={yesterday()} onChange={(e) => setDay(e.target.value)} className="w-40 tabular-nums" />
      <Button type="submit" variant="outline" disabled={!day}>
        <CalendarSearch data-icon="inline-start" />
        {t("reconciliation.open")}
      </Button>
    </form>
  );
}
