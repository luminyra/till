import { moreLink, Todo } from "@luminyra/console/overview";
import { Link } from "@tanstack/react-router";
import { CalendarCheck, CopyX, KeyRound, Repeat, Scale, Undo2, UserX } from "lucide-react";
import { useTranslation } from "react-i18next";

import type { Overview } from "@/lib/api";
import { dayName, time } from "@/lib/format";
import { money } from "@/lib/money";

function counts(o?: Overview) {
  const { open_disputes: disputes = 0, past_due: pastDue = 0, pending_refunds: refunds = 0, disputes_due: due = 0, closures = 0, refunds_due: twice = 0 } = o?.attention ?? {};
  return { refused: o?.refusals?.length ?? 0, closures, twice, due, disputes: disputes - due, pastDue, refunds, problems: o?.reconciliation?.problems ?? 0 };
}

// waiting is how many kinds of things wait for somebody.
export const waiting = (o?: Overview) => Object.values(counts(o)).filter((n) => n > 0).length;

// Waiting is what waits behind an overview's figures and where each is dealt
// with, the most pressing first: a dispute that nobody answers in time is lost,
// and a card shows but the first few. till has no list of pending refunds, so
// theirs leads nowhere.
export function Waiting({ overview: o, app }: { overview?: Overview; app?: string }) {
  const { t, i18n } = useTranslation();
  const { closures, twice, due, disputes, pastDue, refunds, problems } = counts(o);
  const r = o?.reconciliation;
  const first = o?.closures?.[0];
  return (
    <>
      {due > 0 && (
        <Todo icon={<Scale />} tone="bad" title={t("overview.disputesDueTodo", { count: due })} action={<Link to="/disputes" search={{ state: "open", app }} className={moreLink}>{t("overview.fix.disputes")}</Link>}>
          {t("overview.disputesDueNote")}
        </Todo>
      )}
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
      {o?.refunds_due?.map((x) => (
        <Todo key={x.payment_id} icon={<CopyX />} tone="bad" title={t("overview.twiceTodo", { customer: x.customer, amount: money(x.amount, x.currency, i18n.resolvedLanguage) })} action={<Link to="/payments/$payment" params={{ payment: x.payment_id }} aria-label={`${t("overview.fix.twice")} ${x.payment_id}`} className={moreLink}>{t("overview.fix.twice")}</Link>}>
          {t("overview.twiceNote", { time: time(x.succeed_time) })}
        </Todo>
      ))}
      {twice > (o?.refunds_due?.length ?? 0) && (
        <Todo icon={<CopyX />} tone="bad" title={t("overview.twiceMore", { count: twice - (o?.refunds_due?.length ?? 0) })}>
          {t("overview.twiceMoreNote")}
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
