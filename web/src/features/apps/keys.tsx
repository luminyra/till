import { zodResolver } from "@hookform/resolvers/zod";
import { ConfirmDialog } from "@luminyra/console/confirm-dialog";
import { DataTable } from "@luminyra/console/data-table/data-table";
import { FormDialog } from "@luminyra/console/form-dialog";
import { FormField } from "@luminyra/console/form-field";
import { columns } from "@luminyra/console/lib/table";
import { SecretDialog } from "@luminyra/console/secret-dialog";
import { Section } from "@luminyra/console/section";
import { Button } from "@luminyra/console/ui/button";
import { Input } from "@luminyra/console/ui/input";
import { When } from "@luminyra/console/when";
import { Plus } from "lucide-react";
import { useState } from "react";
import { useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { z } from "zod";

import { useMaySetUp } from "@/context/session";
import { api, appPath, type AppKey, type AppSettings, enc } from "@/lib/api";
import { customer as text } from "@/lib/schemas";

// Keys are those of an app's backends. A new one is shown once.
export function Keys({ app: a }: { app: AppSettings }) {
  const { t } = useTranslation();
  const may = useMaySetUp();
  const [open, setOpen] = useState(false);
  const [made, setMade] = useState<{ name: string; secret: string } | null>(null);
  const [gone, setGone] = useState<AppKey>();
  const form = useForm({ resolver: zodResolver(z.object({ name: text })), defaultValues: { name: "" } });
  const col = columns<AppKey>();
  const cols = col.columns([
    col.accessor("name", {
      header: t("appKeys.name"),
      cell: ({ row: { original: k } }) => (
        <span className="flex min-w-0 flex-col">
          <span className="font-medium break-all">{k.name}</span>
          <code className="text-xs text-muted-foreground">{k.hint}</code>
        </span>
      ),
    }),
    col.accessor("create_time", {
      header: t("common.created"),
      cell: ({ row: { original: k } }) => (
        <span className="flex flex-col">
          <When value={k.create_time} />
          <span className="text-xs text-muted-foreground">{k.created_by === "import" ? t("providerVersions.import") : k.created_by}</span>
        </span>
      ),
    }),
    ...(may
      ? [col.display({ id: "actions", header: () => <span className="sr-only">{t("common.actions")}</span>, meta: { align: "right" }, cell: ({ row: { original: k } }) => <Button size="sm" variant="quietDanger" aria-label={`${t("appKeys.revoke")} ${k.name}`} onClick={() => setGone(k)}>{t("appKeys.revoke")}</Button> })]
      : []),
  ]);
  return (
    <Section
      flush
      title={t("appKeys.title")}
      description={t("appKeys.hint")}
      action={
        may && (
          <FormDialog
            form={form}
            trigger={<Button size="sm" variant="outline"><Plus />{t("appKeys.create")}</Button>}
            open={open}
            onOpenChange={(next) => { if (next) form.reset(); setOpen(next); }}
            title={t("appKeys.create")}
            submitLabel={t("appKeys.create")}
            done={null}
            onSubmit={async (v) => setMade({ name: v.name, secret: (await api.post<{ secret: string }>(appPath(a.id, "/keys"), v)).secret })}
          >
            <FormField control={form.control} name="name" label={t("appKeys.name")} description={t("appKeys.nameHint")}>
              {(field) => <Input {...field} autoComplete="off" spellCheck={false} placeholder="shop-api" />}
            </FormField>
          </FormDialog>
        )
      }
    >
      <DataTable columns={cols} rowId={(k) => k.id} data={a.keys} empty={t("appKeys.empty")} />
      <SecretDialog value={made?.secret ?? null} title={t("appKeys.made", { name: made?.name ?? "" })} description={t("appKeys.madeHint")} onClose={() => setMade(null)} />
      {gone && <ConfirmDialog open onOpenChange={(next) => !next && setGone(undefined)} description={t("appKeys.revokeConfirm", { name: gone.name })} confirmLabel={t("appKeys.revoke")} done={t("appKeys.revoked")} onConfirm={() => api.del(appPath(a.id, `/keys/${enc(gone.id)}`))} />}
    </Section>
  );
}
