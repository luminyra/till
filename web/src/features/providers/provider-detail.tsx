import { StatusPill } from "@luminyra/console/cells";
import { ConfirmDialog } from "@luminyra/console/confirm-dialog";
import { CopyButton } from "@luminyra/console/copy-button";
import { DetailHeader } from "@luminyra/console/detail-header";
import { RowMenu } from "@luminyra/console/row-menu";
import { Section } from "@luminyra/console/section";
import { Button } from "@luminyra/console/ui/button";
import { When } from "@luminyra/console/when";
import { useMutation, useQuery } from "@tanstack/react-query";
import { getRouteApi } from "@tanstack/react-router";
import { Power, Trash2 } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";

import { Detail } from "@/components/detail";
import { ProviderTile } from "@/components/marks";
import { useMaySetUp } from "@/context/session";
import { api, type Provider, providerPath } from "@/lib/api";
import { providersQuery } from "@/lib/queries";

import { Account } from "./account";
import { Broken } from "./broken";
import { SettingsForm } from "./settings-form";
import { Versions } from "./versions";

const route = getRouteApi("/providers/$provider");

// ProviderDetailPage is a payment provider: whose account it is, what is under
// way with it, its settings and their versions.
export function ProviderDetailPage() {
  const { t } = useTranslation();
  const { provider } = route.useParams();
  const q = useQuery({ ...providersQuery, select: (list) => list.find((p) => p.provider === provider) ?? null });
  return (
    <Detail query={q} title={provider}>
      {(p) => (p ? <Shown key={p.provider} provider={p} /> : <p className="text-sm text-muted-foreground">{t("errors.TILL_NOT_FOUND")}</p>)}
    </Detail>
  );
}

function Shown({ provider: p }: { provider: Provider }) {
  const { t } = useTranslation();
  const may = useMaySetUp();
  const [stopping, setStopping] = useState(false);
  const name = t(`providers.${p.provider}`);
  const turn = (enabled: boolean) => api.post(providerPath(p.provider, "/switch"), { enabled });
  const start = useMutation({ mutationFn: () => turn(true), onSuccess: () => toast.success(t("providerSettings.turnedOn", { name })) });
  const open = { subscriptions: p.open?.subscriptions ?? 0, payments: p.open?.payments ?? 0, refunds: p.open?.refunds ?? 0 };
  return (
    <>
      <DetailHeader
        name={name}
        avatar={<ProviderTile provider={p.provider} className="size-12 rounded-xl" />}
        label={t("providerSettings.facts")}
        status={<StatusPill tone={p.problem || p.refused ? "bad" : p.enabled ? "ok" : p.set_up ? "warn" : "off"}>{t(p.problem || p.refused ? "providerSettings.attention" : p.enabled ? "providerSettings.on" : p.set_up ? "providerSettings.off" : "providerSettings.notSetUp")}</StatusPill>}
        about={t(`providerSettings.about.${p.provider}`)}
        factsClassName={p.set_up ? undefined : "hidden"}
        facts={
          p.set_up
            ? [
                [t("providerSettings.account"), p.account && <Account key="account" account={p.account} />],
                [t("providerSettings.openSubscriptions"), String(open.subscriptions)],
                [t("providerSettings.openPayments"), String(open.payments)],
                [t("providerSettings.openRefunds"), String(open.refunds)],
                [t("providerSettings.updated"), <When key="updated" value={p.update_time} ago />],
                [t("providerSettings.updatedBy"), p.updated_by],
              ]
            : []
        }
        note={p.account?.used ? t("providerSettings.accountStays") : undefined}
        actions={
          may && p.set_up ? (
            <>
              <Button size="sm" variant="outline" disabled={start.isPending} onClick={() => (p.enabled ? setStopping(true) : start.mutate())}>
                <Power />
                {t(p.enabled ? "providerSettings.turnOff" : "providerSettings.turnOn")}
              </Button>
              {!p.account?.used && (
                <RowMenu name={name} danger={{ label: t("providerSettings.delete"), icon: <Trash2 />, confirm: t("providerSettings.deleteConfirm", { name }), onSelect: () => api.del(providerPath(p.provider)) }} />
              )}
            </>
          ) : undefined
        }
      />
      {(p.problem || p.refused) && <div className="mb-5"><Broken provider={p} /></div>}
      <div className="grid items-start gap-5 xl:grid-cols-[minmax(0,1.6fr)_minmax(0,1fr)]">
        <SettingsForm key={p.revision} provider={p} readOnly={!may} />
        <div className="flex min-w-0 flex-col gap-5">
          <Section title={t("providerSettings.callback")} description={t(`providerSettings.callbackHint.${p.provider}`)}>
            <span className="flex min-w-0 items-center gap-2">
              <code className="min-w-0 flex-1 rounded-lg border bg-muted px-3 py-2.5 text-[13px] break-all">{p.callback_url || p.callback_path}</code>
              {p.callback_url && <CopyButton value={p.callback_url} />}
            </span>
            {!p.callback_url && <p className="text-sm text-warning">{t("providerSettings.callbackUnknown")}</p>}
          </Section>
          {p.set_up && <Versions provider={p} readOnly={!may} />}
        </div>
      </div>
      <ConfirmDialog
        open={stopping}
        onOpenChange={setStopping}
        title={t("providerSettings.turnOffTitle", { name })}
        description={t("providerSettings.turnOffConfirm", open)}
        confirmLabel={t("providerSettings.turnOff")}
        done={t("providerSettings.turnedOff", { name })}
        onConfirm={() => turn(false)}
      />
    </>
  );
}
