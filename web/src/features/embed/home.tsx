import { HomeBody, Unserved, useHost } from "@luminyra/console/embed";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";

import { useSession } from "@/context/session";
import { useTestProviders } from "@/components/layout/test-mode";
import { Waiting, waiting } from "@/features/overview/waiting";
import { figure } from "@/lib/money";
import { overviewQuery } from "@/lib/queries";
import { currenciesOf } from "@/lib/series";

const days = 30;

// Home is till on the first page of a unified console: the last 30 days in
// the currency most was paid in, and what waits for somebody.
export function Home() {
  const { t, i18n } = useTranslation();
  const { me } = useSession();
  const app = useHost()?.app || undefined;
  const fakes = useTestProviders();
  const served = !app || me.apps.includes(app);
  const { data: o, error } = useQuery({ ...overviewQuery({ days, app }), enabled: served });
  if (!served) return <Unserved />;
  const totals = o?.totals ?? [];
  const [currency] = currenciesOf(totals);
  const sum = (key: "amount" | "refunded") => totals.filter((x) => x.currency === currency).reduce((n, x) => n + x[key], 0);
  const named = (label: string) => (currency ? t("overview.inCurrency", { label, currency }) : label);
  const amount = (key: "amount" | "refunded") => (currency ? figure(sum(key), currency, i18n.resolvedLanguage) : "—");
  return (
    <>
      {fakes && <p className="border-b bg-warning/10 px-4 py-2 text-xs text-pretty sm:px-5">{t("testMode.description", { providers: fakes })}</p>}
      <HomeBody
      loading={!o}
      error={o ? null : error}
      figures={[
        { label: named(t("overview.revenue")), value: amount("amount") },
        { label: named(t("payments.refunds")), value: amount("refunded") },
        { label: t("nav.pages.payments"), value: totals.reduce((n, x) => n + x.payments, 0).toLocaleString(i18n.resolvedLanguage) },
      ]}
      count={waiting(o)}
      done={t("overview.todoNone")}
    >
      <Waiting overview={o} app={app} />
      </HomeBody>
    </>
  );
}
