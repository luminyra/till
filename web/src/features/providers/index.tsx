import { StatusPill } from "@luminyra/console/cells";
import { ErrorAlert } from "@luminyra/console/error-alert";
import { Facts } from "@luminyra/console/facts";
import { PageHeader } from "@luminyra/console/page-header";
import { Section } from "@luminyra/console/section";
import { Button } from "@luminyra/console/ui/button";
import { Skeleton } from "@luminyra/console/ui/skeleton";
import { When } from "@luminyra/console/when";
import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { Plus, Settings2 } from "lucide-react";
import { useTranslation } from "react-i18next";

import { ProviderTile } from "@/components/marks";
import { useMaySetUp } from "@/context/session";
import type { Provider } from "@/lib/api";
import { providersQuery } from "@/lib/queries";

import { Account } from "./account";
import { Broken } from "./broken";

// Providers shows how each payment provider is set up, a card each, and those
// that may be added.
export function Providers() {
  const { t } = useTranslation();
  const q = useQuery(providersQuery);
  const list = q.data ?? [];
  const [on, off] = [list.filter((p) => p.set_up), list.filter((p) => !p.set_up)];
  return (
    <>
      <PageHeader title={t("nav.pages.providers")} description={t("providerSettings.description")} />
      <ErrorAlert error={q.error} className="mb-4" />
      {q.isPending && (
        <div className="grid gap-5 lg:grid-cols-2" role="status" aria-label={t("common.loading")}>
          {Array.from({ length: 2 }, (_, i) => <Skeleton key={i} className="h-56 rounded-xl" />)}
        </div>
      )}
      <div className="flex flex-col gap-5">
        {on.length > 0 && <ul className="grid gap-5 lg:grid-cols-2">{on.map((p) => <Shown key={p.provider} provider={p} />)}</ul>}
        {off.length > 0 && (
          <Section title={t("providerSettings.absent")} description={t("providerSettings.absentHint")}>
            <ul className="grid gap-3 md:grid-cols-2">{off.map((p) => <Absent key={p.provider} provider={p} />)}</ul>
          </Section>
        )}
      </div>
    </>
  );
}

function Shown({ provider: p }: { provider: Provider }) {
  const { t } = useTranslation();
  const name = t(`providers.${p.provider}`);
  return (
    <li className="flex min-w-0 flex-col overflow-hidden rounded-xl border bg-card">
      <div className="flex items-center gap-3 px-4 pt-4 sm:px-5">
        <ProviderTile provider={p.provider} />
        <h2 className="min-w-0 flex-1 truncate text-section">
          <Link to="/providers/$provider" params={{ provider: p.provider }} className="text-link">{name}</Link>
        </h2>
        <StatusPill tone={p.problem || p.refused ? "bad" : p.enabled ? "ok" : "warn"}>{t(p.problem || p.refused ? "providerSettings.attention" : p.enabled ? "providerSettings.on" : "providerSettings.off")}</StatusPill>
      </div>
      <div className="flex flex-1 flex-col gap-4 px-4 py-4 sm:px-5">
        <Broken provider={p} />
        {!p.enabled && <p className="text-sm text-muted-foreground">{t("providerSettings.offHint")}</p>}
        <Facts
          align="end"
          items={[
            [t("providerSettings.account"), p.account && <Account key="account" account={p.account} />],
            [t("providerSettings.openSubscriptions"), String(p.open?.subscriptions ?? 0)],
            [t("providerSettings.openPayments"), String(p.open?.payments ?? 0)],
            [t("providerSettings.updated"), <When key="updated" value={p.update_time} ago />],
          ]}
        />
      </div>
      <div className="border-t px-3 py-2 sm:px-4">
        <Button size="sm" variant="ghost" nativeButton={false} aria-label={`${t("providerSettings.open")} ${name}`} render={<Link to="/providers/$provider" params={{ provider: p.provider }} />}>
          <Settings2 />
          {t("providerSettings.open")}
        </Button>
      </div>
    </li>
  );
}

function Absent({ provider: p }: { provider: Provider }) {
  const { t } = useTranslation();
  const may = useMaySetUp();
  const name = t(`providers.${p.provider}`);
  return (
    <li className="flex min-w-0 flex-col rounded-lg border border-dashed p-4">
      <div className="flex items-center gap-3">
        <ProviderTile provider={p.provider} />
        <h3 className="min-w-0 flex-1 truncate text-sm font-medium">{name}</h3>
        {may ? (
          <Button size="sm" variant="outline" nativeButton={false} aria-label={`${t("providerSettings.setUp")} ${name}`} render={<Link to="/providers/$provider" params={{ provider: p.provider }} />}>
            <Plus />
            {t("providerSettings.setUp")}
          </Button>
        ) : (
          <StatusPill tone="off">{t("providerSettings.notSetUp")}</StatusPill>
        )}
      </div>
      <p className="mt-2 text-xs text-pretty text-muted-foreground">{t(`providerSettings.about.${p.provider}`)}</p>
    </li>
  );
}
