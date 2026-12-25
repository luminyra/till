import { zodResolver } from "@hookform/resolvers/zod";
import { ConfirmDialog } from "@luminyra/console/confirm-dialog";
import { FormDialog } from "@luminyra/console/form-dialog";
import { FormField } from "@luminyra/console/form-field";
import { Row } from "@luminyra/console/section";
import { Button } from "@luminyra/console/ui/button";
import { Input } from "@luminyra/console/ui/input";
import { useState } from "react";
import { useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { z } from "zod";

import { useMaySetUp } from "@/context/session";
import { api, appPath, type AppSettings } from "@/lib/api";
import { customer as text } from "@/lib/schemas";

// WardKey is the key with which till asks ward whom it deleted. It is written
// and never read.
export function WardKey({ app: a }: { app: AppSettings }) {
  const { t } = useTranslation();
  const may = useMaySetUp();
  const [open, setOpen] = useState(false);
  const form = useForm({ resolver: zodResolver(z.object({ key: text })), defaultValues: { key: "" } });
  const set = (key: string) => api.put(appPath(a.id, "/ward-key"), { key });
  const title = t(a.ward_key_hint ? "apps.wardKeyReplace" : "apps.wardKeySet");
  return (
    <Row title={t("apps.wardKey")} description={t("apps.wardKeyHint")}>
      <div className="flex flex-wrap items-center gap-2 text-sm">
        <span className={a.ward_key_hint ? "mr-1 font-mono text-[13px]" : "mr-1 text-muted-foreground"}>{a.ward_key_hint || t("apps.wardKeyNone")}</span>
        {may && (
          <FormDialog form={form} trigger={<Button size="sm" variant="outline">{title}</Button>} open={open} onOpenChange={(next) => { if (next) form.reset(); setOpen(next); }} title={title} description={t("apps.wardKeyChecked")} onSubmit={(v) => set(v.key)}>
            <FormField control={form.control} name="key" label={t("apps.wardKeyLabel")}>
              {(field) => <Input {...field} type="password" autoComplete="new-password" spellCheck={false} placeholder="sk_…" />}
            </FormField>
          </FormDialog>
        )}
        {may && a.ward_key_hint && <ConfirmDialog trigger={<Button size="sm" variant="ghost">{t("apps.wardKeyRemove")}</Button>} description={t("apps.wardKeyRemoveConfirm")} confirmLabel={t("apps.wardKeyRemove")} onConfirm={() => set("")} />}
      </div>
    </Row>
  );
}
