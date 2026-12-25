import { zodResolver } from "@hookform/resolvers/zod";
import { StatusPill } from "@luminyra/console/cells";
import { DataTable } from "@luminyra/console/data-table/data-table";
import { FormDialog } from "@luminyra/console/form-dialog";
import { FormField } from "@luminyra/console/form-field";
import { columns } from "@luminyra/console/lib/table";
import { PageHeader } from "@luminyra/console/page-header";
import { Button } from "@luminyra/console/ui/button";
import { Card } from "@luminyra/console/ui/card";
import { Input } from "@luminyra/console/ui/input";
import { useQuery } from "@tanstack/react-query";
import { Link, useNavigate } from "@tanstack/react-router";
import { Plus } from "lucide-react";
import { useState } from "react";
import { useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { z } from "zod";

import { AppName } from "@/components/app-name";
import { useMaySetUp } from "@/context/session";
import { api, type AppRow } from "@/lib/api";
import { appsQuery } from "@/lib/queries";
import { customer as id } from "@/lib/schemas";

// Apps lists the apps of ward that till takes payments for.
export function Apps() {
  const { t } = useTranslation();
  const may = useMaySetUp();
  const q = useQuery(appsQuery);
  const col = columns<AppRow>();
  const cols = col.columns([
    col.accessor("id", { header: t("common.app"), cell: ({ row }) => <Link to="/apps/$id" params={{ id: row.original.id }} className="text-link font-medium"><AppName app={row.original.id} /></Link> }),
    col.display({ id: "status", header: t("common.status"), cell: ({ row: { original: a } }) => <StatusPill tone={a.problem ? "bad" : a.enabled ? "ok" : "warn"}>{t(a.problem ? "apps.attention" : a.enabled ? "apps.on" : "apps.off")}</StatusPill> }),
    col.accessor("plans", { header: t("apps.plans"), meta: { align: "right" } }),
    col.accessor("packs", { header: t("apps.packs"), meta: { align: "right" } }),
    col.accessor("keys", { header: t("apps.keys"), meta: { align: "right" } }),
    col.display({ id: "webhook", header: t("apps.webhook"), cell: ({ row }) => <span className={row.original.webhook ? undefined : "text-muted-foreground"}>{t(row.original.webhook ? "apps.webhookOn" : "apps.webhookOff")}</span> }),
  ]);
  return (
    <>
      <PageHeader title={t("nav.pages.apps")} description={t("apps.description")} actions={may && <AddApp />} />
      <Card className="overflow-hidden p-0">
        <DataTable error={q.error} columns={cols} rowId={(a) => a.id} data={q.data ?? []} loading={q.isPending} empty={t("apps.empty")} />
      </Card>
    </>
  );
}

// AddApp has till serve another app of ward, and goes on to its page.
function AddApp() {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const [open, setOpen] = useState(false);
  const form = useForm({ resolver: zodResolver(z.object({ id })), defaultValues: { id: "" } });
  return (
    <FormDialog
      form={form}
      trigger={<Button><Plus />{t("apps.add")}</Button>}
      open={open}
      onOpenChange={(next) => { if (next) form.reset(); setOpen(next); }}
      title={t("apps.add")}
      description={t("apps.addHint")}
      submitLabel={t("apps.add")}
      done={t("apps.added")}
      onSubmit={async (v) => {
        await api.post("/v1/apps", v);
        void navigate({ to: "/apps/$id", params: { id: v.id } });
      }}
    >
      <FormField control={form.control} name="id" label={t("apps.id")} description={t("apps.idHint")}>
        {(field) => <Input {...field} autoComplete="off" spellCheck={false} className="font-mono" />}
      </FormField>
    </FormDialog>
  );
}
