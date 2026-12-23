import { DataTable } from "@luminyra/console/data-table/data-table";
import { DatePicker } from "@luminyra/console/date-picker";
import { columns } from "@luminyra/console/lib/table";
import { PageHeader } from "@luminyra/console/page-header";
import { Button } from "@luminyra/console/ui/button";
import { Card } from "@luminyra/console/ui/card";
import { When } from "@luminyra/console/when";
import { Link, useNavigate } from "@tanstack/react-router";
import { CalendarSearch } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";

import { State } from "@/components/state";
import { useMayChange } from "@/context/session";
import { RunButton } from "@/features/reconciliation/run-button";
import { Strip } from "@/features/reconciliation/strip";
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
    col.display({ id: "run", header: t("reconciliation.lastRun"), meta: { className: "sm:max-xl:hidden" }, cell: ({ row }) => <When value={row.original.run_time} /> }),
    ...(mayChange ? [col.display({ id: "actions", header: "", cell: ({ row }) => <RunButton day={row.original} small /> })] : []),
  ]);
  return (
    <>
      <PageHeader title={t("nav.pages.reconciliation")} description={t("reconciliation.description")} actions={<GoToDay />} />
      {list.cursor.pages[0]?.length > 0 && <Strip days={list.cursor.pages.flat()} />}
      <Card className="gap-0 py-0">
        <DataTable error={list.error} columns={cols} rowId={(d) => d.day} loading={list.loading} empty={t("reconciliation.empty")} pageSize={pageSize} cursor={list.cursor} />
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
      <DatePicker aria-label={t("reconciliation.day")} value={day} max={yesterday()} onChange={setDay} className="w-44" />
      <Button type="submit" variant="outline" disabled={!day}>
        <CalendarSearch data-icon="inline-start" />
        {t("reconciliation.open")}
      </Button>
    </form>
  );
}
