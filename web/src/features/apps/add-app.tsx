import { zodResolver } from "@hookform/resolvers/zod";
import { FormDialog } from "@luminyra/console/form-dialog";
import { FormField } from "@luminyra/console/form-field";
import { Input } from "@luminyra/console/ui/input";
import { useQueryClient } from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import { useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { z } from "zod";

import { api, type Me } from "@/lib/api";
import { customer } from "@/lib/schemas";

// AddApp has till serve another app of ward, appId if it is known, and goes on
// to its settings.
export function AddApp({ appId = "", onClose }: { appId?: string; onClose: () => void }) {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const queries = useQueryClient();
  const form = useForm({ resolver: zodResolver(z.object({ id: customer })), defaultValues: { id: appId } });
  return (
    <FormDialog
      form={form}
      open
      onOpenChange={(open) => !open && onClose()}
      title={t("apps.add")}
      description={t("apps.addHint")}
      submitLabel={t("apps.add")}
      done={t("apps.added")}
      onSubmit={async (v) => {
        await api.post("/v1/apps", v);
        // Its pages need the list that it is in.
        queries.setQueriesData<Me>({ queryKey: ["me"] }, (me) => me && { ...me, apps: [...new Set([...me.apps, v.id])] });
        void navigate({ to: "/settings", search: { app: v.id } });
      }}
    >
      <FormField control={form.control} name="id" label={t("apps.id")} description={t("apps.idHint")}>
        {(field) => <Input {...field} autoComplete="off" spellCheck={false} className="font-mono" />}
      </FormField>
    </FormDialog>
  );
}
