import { DataTable } from "@luminyra/console/data-table/data-table";
import { ErrorAlert } from "@luminyra/console/error-alert";
import { IdTicket } from "@luminyra/console/id-ticket";
import { columns } from "@luminyra/console/lib/table";
import { Section } from "@luminyra/console/section";
import { useQuery } from "@tanstack/react-query";
import { getRouteApi, Link } from "@tanstack/react-router";
import { CalendarCheck } from "lucide-react";
import { CircleCheck } from "lucide-react";
import { useTranslation } from "react-i18next";

import { Detail } from "@/components/detail";
import { State } from "@/components/state";
import { useMayChange } from "@/context/session";
import { RunButton } from "@/features/reconciliation/run-button";
import { useLabel } from "@/hooks/use-label";
import type { Problem } from "@/lib/api";
import { dayName, time } from "@/lib/format";
import { reconciliationQuery } from "@/lib/queries";

const route = getRouteApi("/reconciliation/$day");

// DayDetail is one day's reconciliation and what did not match.
export function DayDetail() {
  const { t } = useTranslation();
  const mayChange = useMayChange();
  const { day } = route.useParams();
  const q = useQuery(reconciliationQuery(day));
  return (
    <Detail query={q} title={day}>
      {(d) => (
        <>
          <IdTicket
            name={dayName(d.day, true)}
            icon={CalendarCheck}
            status={<State group="reconciliation.statuses" state={d.running ? "processing" : (d.status ?? "absent")} pulse={d.running} />}
            actions={mayChange && <RunButton day={d} />}
            label={t("reconciliation.result")}
            facts={
              d.run_time
                ? [
                  [t("reconciliation.transactions"), String(d.transactions)],
                  [t("reconciliation.matched"), String(d.matched)],
                  [t("reconciliation.posted"), String(d.posted)],
                  [t("reconciliation.lastRun"), time(d.run_time)],
                  ]
                : []
            }
          />
          {d.error && <ErrorAlert error={t("reconciliation.failed", { error: d.error })} className="mb-6" />}
          {d.run_time ? (
            <div className="flex flex-col gap-6">
              <Section flush title={t("reconciliation.problems")} description={d.problems.length > 0 ? t("reconciliation.problemsHint") : undefined}>
                {d.problems.length > 0 ? (
                  <Problems problems={d.problems} />
                ) : (
                  <p className="flex items-center gap-2 px-6 pb-6 text-sm text-muted-foreground">
                    <CircleCheck className="size-4 text-success" aria-hidden="true" />
                    {t("reconciliation.noProblems")}
                  </p>
                )}
              </Section>
            </div>
          ) : (
            <p className="text-sm text-muted-foreground">{t("reconciliation.never")}</p>
          )}
        </>
      )}
    </Detail>
  );
}

function Problems({ problems }: { problems: Problem[] }) {
  const { t } = useTranslation();
  const label = useLabel();
  const col = columns<Problem & { row: number }>();
  const cols = col.columns([
    col.display({ id: "kind", header: t("reconciliation.problem"), cell: ({ row }) => <span className="font-medium">{label("reconciliation.kinds", row.original.kind)}</span> }),
    col.display({ id: "detail", header: t("reconciliation.detail"), meta: { className: "max-w-md", wide: true }, cell: ({ row }) => <span className="text-pretty [overflow-wrap:anywhere]">{row.original.detail}</span> }),
    col.display({ id: "object", header: t("reconciliation.object"), meta: { wide: true }, cell: ({ row }) => <span className="font-mono text-[13px] [overflow-wrap:anywhere]">{row.original.object || "—"}</span> }),
    col.display({
      id: "payment",
      header: t("payments.payment"),
      meta: { wide: true },
      cell: ({ row: { original: p } }) =>
        p.payment ? (
          <Link to="/payments/$payment" params={{ payment: p.payment }} className="font-mono text-[13px] text-link [overflow-wrap:anywhere]">
            {p.payment}
          </Link>
        ) : (
          "—"
        ),
    }),
  ]);
  return <DataTable columns={cols} rowId={(p) => String(p.row)} data={problems.map((p, row) => ({ ...p, row }))} />;
}
