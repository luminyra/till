import { moreLink, Todo } from "@luminyra/console/overview";
import { Link } from "@tanstack/react-router";
import { CalendarCheck, Repeat, Scale, Undo2 } from "lucide-react";
import { useTranslation } from "react-i18next";

import type { Overview } from "@/lib/api";
import { dayName } from "@/lib/format";

function counts(o?: Overview) {
  const { open_disputes: disputes = 0, past_due: pastDue = 0, pending_refunds: refunds = 0 } = o?.attention ?? {};
  return { disputes, pastDue, refunds, problems: o?.reconciliation?.problems ?? 0 };
}

// waiting is how many kinds of things wait for somebody.
export const waiting = (o?: Overview) => Object.values(counts(o)).filter((n) => n > 0).length;

// Waiting is what waits behind an overview's figures and where each is dealt
// with. till has no list of pending refunds, so theirs leads nowhere.
export function Waiting({ overview: o, app }: { overview?: Overview; app?: string }) {
  const { t } = useTranslation();
  const { disputes, pastDue, refunds, problems } = counts(o);
  const r = o?.reconciliation;
  return (
    <>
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
