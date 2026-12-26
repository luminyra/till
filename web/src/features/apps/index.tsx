import { StatusPill } from "@luminyra/console/cells";
import { DataTable } from "@luminyra/console/data-table/data-table";
import { columns } from "@luminyra/console/lib/table";
import { PageHeader } from "@luminyra/console/page-header";
import { Button } from "@luminyra/console/ui/button";
import { Card } from "@luminyra/console/ui/card";
import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { Plus } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";

import { AppName } from "@/components/app-name";
import { useMaySetUp } from "@/context/session";
import type { AppRow } from "@/lib/api";
import { appsQuery } from "@/lib/queries";

import { AddApp } from "./add-app";

// Apps lists the apps of ward that till takes payments for.
export function Apps() {
  const { t } = useTranslation();
  const may = useMaySetUp();
  const q = useQuery(appsQuery);
  const [adding, setAdding] = useState(false);
  const col = columns<AppRow>();
  const cols = col.columns([
    col.accessor("id", { header: t("common.app"), cell: ({ row }) => <Link to="/settings" search={{ app: row.original.id }} className="text-link font-medium"><AppName app={row.original.id} /></Link> }),
    col.display({ id: "status", header: t("common.status"), cell: ({ row: { original: a } }) => <StatusPill tone={a.problem ? "bad" : a.enabled ? "ok" : "warn"}>{t(a.problem ? "apps.attention" : a.enabled ? "apps.on" : "apps.off")}</StatusPill> }),
    col.accessor("plans", { header: t("apps.plans"), meta: { align: "right" } }),
    col.accessor("packs", { header: t("apps.packs"), meta: { align: "right" } }),
    col.accessor("keys", { header: t("apps.keys"), meta: { align: "right" } }),
    col.display({ id: "webhook", header: t("apps.webhook"), cell: ({ row }) => <span className={row.original.webhook ? undefined : "text-muted-foreground"}>{t(row.original.webhook ? "apps.webhookOn" : "apps.webhookOff")}</span> }),
  ]);
  return (
    <>
      <PageHeader title={t("nav.pages.settings")} description={t("apps.description")} actions={may && <Button onClick={() => setAdding(true)}><Plus />{t("apps.add")}</Button>} />
      <Card className="overflow-hidden p-0">
        <DataTable error={q.error} columns={cols} rowId={(a) => a.id} data={q.data ?? []} loading={q.isPending} empty={t("apps.empty")} />
      </Card>
      {adding && <AddApp onClose={() => setAdding(false)} />}
    </>
  );
}
