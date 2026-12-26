import { StatusPill } from "@luminyra/console/cells";
import { ConfirmDialog } from "@luminyra/console/confirm-dialog";
import { CopyButton } from "@luminyra/console/copy-button";
import { useHost } from "@luminyra/console/embed";
import { ErrorAlert } from "@luminyra/console/error-alert";
import { Facts } from "@luminyra/console/facts";
import { useAction } from "@luminyra/console/lib/use-action";
import { PageHeader } from "@luminyra/console/page-header";
import { Row, Settings } from "@luminyra/console/section";
import { SelectDropdown } from "@luminyra/console/select-dropdown";
import { Button } from "@luminyra/console/ui/button";
import { Skeleton } from "@luminyra/console/ui/skeleton";
import { When } from "@luminyra/console/when";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { getRouteApi } from "@tanstack/react-router";
import { Trash2 } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";

import { useMaySetUp, useSession } from "@/context/session";
import { useApps } from "@/hooks/use-apps";
import { api, appPath, type AppSettings, type Me } from "@/lib/api";
import { choicesOf } from "@/lib/offers";
import { appSettingsQuery } from "@/lib/queries";

import { InStore, ProvidersRow, TopUp } from "./choices";
import { Apps } from "./index";
import { Keys } from "./keys";
import { Packs } from "./packs";
import { Plans } from "./plans";
import { WardKey } from "./ward-key";
import { Webhook } from "./webhook";

const route = getRouteApi("/settings");

// AppSettingsPage is what till keeps of an app: what it sells, who may call for
// it, and where its events go. Without an app in the address it lists them.
export function AppSettingsPage() {
  const { app } = route.useSearch();
  return app ? <One key={app} app={app} /> : <Apps />;
}

function One({ app }: { app: string }) {
  const { t } = useTranslation();
  const { me } = useSession();
  const hosted = !!useHost();
  const known = useApps();
  const navigate = route.useNavigate();
  const q = useQuery(appSettingsQuery(app));
  return (
    <>
      <PageHeader
        title={t("nav.pages.settings")}
        description={t("apps.settingsHint")}
        actions={me.apps.length > 1 && !hosted && <SelectDropdown aria-label={t("common.app")} className="w-44" value={app} items={me.apps.map((id) => ({ value: id, label: known(id).name }))} onChange={(app) => void navigate({ to: "/settings", search: { app }, replace: true })} />}
      />
      <ErrorAlert error={q.error} className="mb-5" />
      {q.isPending && <Skeleton className="h-96 rounded-xl" role="status" aria-label={t("common.loading")} />}
      {q.data && <Shown app={q.data} />}
    </>
  );
}

function Shown({ app: a }: { app: AppSettings }) {
  const { t } = useTranslation();
  const may = useMaySetUp();
  const open = { subscriptions: a.open?.subscriptions ?? 0, payments: a.open?.payments ?? 0 };
  return (
    <div className="flex flex-col gap-5">
      {a.problem && <ErrorAlert error={t(`apps.problems.${a.problem as "sealed"}`)} />}
      <Settings>
        <Row title={t("apps.id")}>
          <div className="flex flex-col gap-4">
            <span className="flex min-w-0 items-center gap-1 text-sm">
              <code className="min-w-0 break-all">{a.id}</code>
              <CopyButton value={a.id} compact />
            </span>
            <Facts
              align="end"
              items={[
                [t("apps.openSubscriptions"), String(open.subscriptions)],
                [t("apps.openPayments"), String(open.payments)],
                [t("common.created"), <When key="created" value={a.create_time} />],
                [t("apps.updated"), <When key="updated" value={a.update_time} ago />],
              ]}
            />
          </div>
        </Row>
        <Status app={a} open={open} />
      </Settings>
      <Plans app={a} />
      <Packs app={a} />
      <Settings>
        <ProvidersRow app={a} />
        <TopUp app={a} />
        <InStore app={a} />
      </Settings>
      <Settings>
        <Webhook app={a} />
      </Settings>
      <Keys app={a} />
      <Settings>
        <WardKey app={a} />
      </Settings>
      {may && <Delete app={a} />}
    </div>
  );
}

function Status({ app: a, open }: { app: AppSettings; open: { subscriptions: number; payments: number } }) {
  const { t } = useTranslation();
  const may = useMaySetUp();
  const { name } = useApps()(a.id);
  const turn = (enabled: boolean) => api.put(appPath(a.id), choicesOf(a, { enabled }));
  const start = useAction({ mutationFn: () => turn(true), onSuccess: () => toast.success(t("apps.turnedOn", { name })) });
  return (
    <Row title={t("common.status")} description={t("apps.statusHint")}>
      <span className="flex flex-wrap items-center gap-3">
        <StatusPill tone={a.problem ? "bad" : a.enabled ? "ok" : "warn"}>{t(a.problem ? "apps.attention" : a.enabled ? "apps.on" : "apps.off")}</StatusPill>
        {may &&
          (a.enabled ? (
            <ConfirmDialog
              trigger={<Button size="sm" variant="outline">{t("apps.turnOff")}</Button>}
              title={t("apps.turnOffTitle", { name })}
              description={t("apps.turnOffConfirm", open)}
              confirmLabel={t("apps.turnOff")}
              done={t("apps.turnedOff", { name })}
              onConfirm={() => turn(false)}
            />
          ) : (
            <Button size="sm" variant="outline" disabled={start.isPending} onClick={() => start.mutate()}>{t("apps.turnOn")}</Button>
          ))}
      </span>
    </Row>
  );
}

function Delete({ app: a }: { app: AppSettings }) {
  const { t } = useTranslation();
  const { name } = useApps()(a.id);
  const navigate = route.useNavigate();
  const queries = useQueryClient();
  const [gone, setGone] = useState(false);
  return (
    <Settings>
      <Row title={t("apps.delete")} description={t("apps.deleteHint")}>
        <ConfirmDialog
          trigger={<Button size="sm" variant="destructive" disabled={gone}><Trash2 />{t("apps.delete")}</Button>}
          title={t("apps.deleteTitle", { name })}
          description={t("apps.deleteConfirm", { name })}
          confirmLabel={t("apps.delete")}
          onConfirm={async () => {
            await api.del(appPath(a.id));
            setGone(true);
            await navigate({ to: "/settings", search: {}, replace: true });
            queries.setQueriesData<Me>({ queryKey: ["me"] }, (me) => me && { ...me, apps: me.apps.filter((id) => id !== a.id) });
          }}
        />
      </Row>
    </Settings>
  );
}
