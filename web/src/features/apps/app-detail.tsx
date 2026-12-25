import { StatusPill } from "@luminyra/console/cells";
import { AppMark } from "@luminyra/console/app-mark";
import { ConfirmDialog } from "@luminyra/console/confirm-dialog";
import { DetailHeader } from "@luminyra/console/detail-header";
import { Settings } from "@luminyra/console/section";
import { Button } from "@luminyra/console/ui/button";
import { When } from "@luminyra/console/when";
import { RowMenu } from "@luminyra/console/row-menu";
import { useMutation, useQuery } from "@tanstack/react-query";
import { getRouteApi } from "@tanstack/react-router";
import { Power, Trash2 } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";

import { Detail } from "@/components/detail";
import { useMaySetUp } from "@/context/session";
import { useApps } from "@/hooks/use-apps";
import { api, appPath, type AppSettings } from "@/lib/api";
import { choicesOf } from "@/lib/offers";
import { appSettingsQuery } from "@/lib/queries";

import { InStore, ProvidersRow, TopUp } from "./choices";
import { Keys } from "./keys";
import { Packs } from "./packs";
import { Plans } from "./plans";
import { WardKey } from "./ward-key";
import { Webhook } from "./webhook";

const route = getRouteApi("/apps/$id");

// AppDetailPage is an app: what it sells, who may call for it, and where its
// events go.
export function AppDetailPage() {
  const { id: app } = route.useParams();
  const q = useQuery(appSettingsQuery(app));
  return <Detail query={q} title={app}>{(a) => <Shown key={a.id} app={a} />}</Detail>;
}

function Shown({ app: a }: { app: AppSettings }) {
  const { t } = useTranslation();
  const may = useMaySetUp();
  const known = useApps()(a.id);
  const navigate = route.useNavigate();
  const [stopping, setStopping] = useState(false);
  const turn = (enabled: boolean) => api.put(appPath(a.id), choicesOf(a, { enabled }));
  const start = useMutation({ mutationFn: () => turn(true), onSuccess: () => toast.success(t("apps.turnedOn", { name: known.name })) });
  const open = { subscriptions: a.open?.subscriptions ?? 0, payments: a.open?.payments ?? 0 };
  return (
    <>
      <DetailHeader
        name={known.name}
        avatar={<AppMark {...known} />}
        label={t("apps.facts")}
        status={<StatusPill tone={a.problem ? "bad" : a.enabled ? "ok" : "warn"}>{t(a.problem ? "apps.attention" : a.enabled ? "apps.on" : "apps.off")}</StatusPill>}
        about={a.problem ? t(`apps.problems.${a.problem as "sealed"}`) : a.enabled ? undefined : t("apps.offHint")}
        facts={[
          [t("apps.id"), <code key="id" className="text-xs break-all">{a.id}</code>],
          [t("apps.openSubscriptions"), String(open.subscriptions)],
          [t("apps.openPayments"), String(open.payments)],
          [t("common.created"), <When key="created" value={a.create_time} />],
          [t("apps.updated"), <When key="updated" value={a.update_time} ago />],
        ]}
        actions={
          may ? (
            <>
              <Button size="sm" variant="outline" disabled={start.isPending} onClick={() => (a.enabled ? setStopping(true) : start.mutate())}>
                <Power />
                {t(a.enabled ? "apps.turnOff" : "apps.turnOn")}
              </Button>
              <RowMenu
                name={known.name}
                danger={{
                  label: t("apps.delete"),
                  icon: <Trash2 />,
                  confirm: t("apps.deleteConfirm", { name: known.name }),
                  onSelect: async () => {
                    await api.del(appPath(a.id));
                    void navigate({ to: "/apps" });
                  },
                }}
              />
            </>
          ) : undefined
        }
      />
      <div className="flex flex-col gap-5">
        <Plans app={a} />
        <Packs app={a} />
        <Settings>
          <ProvidersRow app={a} />
          <TopUp app={a} />
          <InStore app={a} />
          <Webhook app={a} />
          <WardKey app={a} />
        </Settings>
        <Keys app={a} />
      </div>
      <ConfirmDialog
        open={stopping}
        onOpenChange={setStopping}
        title={t("apps.turnOffTitle", { name: known.name })}
        description={t("apps.turnOffConfirm", open)}
        confirmLabel={t("apps.turnOff")}
        done={t("apps.turnedOff", { name: known.name })}
        onConfirm={() => turn(false)}
      />
    </>
  );
}
