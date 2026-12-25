import { moreLink, Todo } from "@luminyra/console/overview";
import { Link } from "@tanstack/react-router";
import { CalendarCheck, KeyRound, Repeat, Scale, Undo2, UserX } from "lucide-react";
import { useTranslation } from "react-i18next";

import type { Overview } from "@/lib/api";
import { dayName, time } from "@/lib/format";

function counts(o?: Overview) {
  const { open_disputes: disputes = 0, past_due: pastDue = 0, pending_refunds: refunds = 0, disputes_due: due = 0, closures = 0 } = o?.attention ?? {};
  return { refused: o?.refusals?.length ?? 0, closures, due, disputes: disputes - due, pastDue, refunds, problems: o?.reconciliation?.problems ?? 0 };
}

// waiting is how many kinds of things wait for somebody.
export const waiting = (o?: Overview) => Object.values(counts(o)).filter((n) => n > 0).length;

// Waiting is what waits behind an overview's figures and where each is dealt
// with. till has no list of pending refunds, so theirs leads nowhere.
export function Waiting({ overview: o, app }: { overview?: Overview; app?: string }) {
  const { t } = useTranslation();
  const { closures, due, disputes, pastDue, refunds, problems } = counts(o);
  const r = o?.reconciliation;
  const first = o?.closures?.[0];
  return (
    <>
      {o?.refusals?.map((x) => (
        <Todo key={x.provider} icon={<KeyRound />} tone="bad" title={t("overview.refusedTodo", { provider: t(`providers.${x.provider}`) })} action={<Link to="/providers/$provider" params={{ provider: x.provider }} className={moreLink}>{t("overview.fix.refused")}</Link>}>
          {t("overview.refusedNote", { since: time(x.since), count: x.payments + x.refunds + x.subscriptions })}
        </Todo>
      ))}
      {closures > 0 && (
        <Todo icon={<UserX />} tone="bad" title={t("overview.closuresTodo", { count: closures })} action={<Link to="/subscriptions" search={{ q: first?.customer, app: first?.app ?? app }} className={moreLink}>{t("overview.fix.closures")}</Link>}>
          {t("overview.closuresNote", { customers: (o?.closures ?? []).map((c) => c.customer).join(", ") + (closures > (o?.closures?.length ?? 0) ? "…" : "") })}
        </Todo>
      )}
      {due > 0 && (
        <Todo icon={<Scale />} tone="bad" title={t("overview.disputesDueTodo", { count: due })} action={<Link to="/disputes" search={{ state: "open", app }} className={moreLink}>{t("overview.fix.disputes")}</Link>}>
          {t("overview.disputesDueNote")}
        </Todo>
      )}
      {disputes > 0 && (
        <Todo icon={<Scale />} tone="bad" title={t("overview.disputesTodo", { count: disputes })} action={<Link to="/disputes" search={{ state: "open", app }} className={moreLink}>{t("overview.fix.disputes")}</Link>}>
          {t("overview.disputesWait")}
        </Todo>
      )}
      {r && problems > 0 && (
        <Todo icon={<CalendarCheck />} tone="bad" title={t("overview.problemsTodo", { count: problems })} action={<Link to="/reconciliation/$day" params={{ day: r.day }} className={moreLink}>{t("overview.fix.problems")}</Link>}>
          {t("overview.reconciled", { day: dayName(r.day) })}
        </Todo>
      )}
      {pastDue > 0 && (
        <Todo icon={<Repeat />} title={t("overview.pastDueTodo", { count: pastDue })} action={<Link to="/subscriptions" search={{ status: "past_due", app }} className={moreLink}>{t("overview.fix.pastDue")}</Link>}>
          {t("overview.pastDueNote")}
        </Todo>
      )}
      {refunds > 0 && (
        <Todo icon={<Undo2 />} title={t("overview.refundsTodo", { count: refunds })}>
          {t("overview.refundsNote")}
        </Todo>
      )}
    </>
  );
}
