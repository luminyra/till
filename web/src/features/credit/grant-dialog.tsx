import { zodResolver } from "@hookform/resolvers/zod";
import { useHost } from "@luminyra/console/embed";
import { DatePicker } from "@luminyra/console/date-picker";
import { FormField } from "@luminyra/console/form-field";
import { toDay } from "@luminyra/console/lib/days";
import { SelectDropdown } from "@luminyra/console/select-dropdown";
import { Button } from "@luminyra/console/ui/button";
import { Input } from "@luminyra/console/ui/input";
import { Textarea } from "@luminyra/console/ui/textarea";
import { Gift } from "lucide-react";
import { useId, useState } from "react";
import { useForm, useWatch } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { z } from "zod";

import { FormDialog } from "@/components/form-dialog";
import { useSession } from "@/context/session";
import { useOnce } from "@/hooks/use-once";
import { useOptions } from "@/hooks/use-options";
import { api, type CreditBalance } from "@/lib/api";
import { span } from "@/lib/days";
import { dayName } from "@/lib/format";
import { money, parseAmount } from "@/lib/money";
import { amountIssue, currency, customer, day, reason } from "@/lib/schemas";

// till refuses a larger grant from the console.
const maxGrant = 1_000_000_000;

const schema = z
  .object({ app: z.string().min(1), customer_id: customer, currency, amount: z.string(), expires: day, reason })
  .superRefine((v, ctx) => {
    const issue = amountIssue(v.amount, v.currency, maxGrant);
    if (issue) ctx.addIssue({ code: "custom", path: ["amount"], message: issue });
  })
  .transform((v) => ({ ...v, amount: parseAmount(v.amount, v.currency)! }));

// GrantDialog gives a customer credit that nobody paid for: the customer
// whose page it is on, or any.
export function GrantDialog({ app, customer: of, currencies = [] }: { app?: string; customer?: string; currencies?: string[] }) {
  const { t, i18n } = useTranslation();
  const { me } = useSession();
  const host = useHost();
  const [open, setOpen] = useState(false);
  const once = useOnce();
  const options = useOptions();
  const known = useId();
  const offered = [...new Set([...currencies, ...me.currencies])];
  const blank = { app: app ?? me.apps.find((a) => a === host?.app) ?? me.apps[0] ?? "", customer_id: of ?? "", currency: offered[0] ?? "", amount: "", expires: "", reason: "" };
  const form = useForm({ resolver: zodResolver(schema), defaultValues: blank });
  const unit = useWatch({ control: form.control, name: "currency" }).trim().toUpperCase();
  return (
    <FormDialog
      form={form}
      trigger={
        <Button>
          <Gift data-icon="inline-start" />
          {t("grant.open")}
        </Button>
      }
      open={open}
      onOpenChange={(next) => {
        if (next) form.reset(blank);
        setOpen(next);
      }}
      title={t("grant.title")}
      description={t("grant.description")}
      submitLabel={t("common.continue")}
      review={(v) => {
        const amount = money(v.amount, v.currency, i18n.resolvedLanguage);
        return {
          text: t(v.expires ? "grant.reviewExpiring" : "grant.review", { amount, customer: v.customer_id, app: options.apps.find((a) => a.value === v.app)?.label ?? v.app, day: dayName(v.expires, true) }),
          confirmLabel: t("grant.confirm", { amount }),
        };
      }}
      done={t("grant.done")}
      onSubmit={({ expires, ...v }) => once.run((idempotency_key) => api.post<CreditBalance>("/v1/credit/grants", { ...v, expire_time: span(undefined, expires).to, idempotency_key }))}
    >
      {!of && (
        <div className="grid gap-5 sm:grid-cols-2">
          <FormField control={form.control} name="app" label={t("common.app")}>
            {(field) => <SelectDropdown {...field} items={options.apps} />}
          </FormField>
          <FormField control={form.control} name="customer_id" label={t("common.customer")}>
            {(field) => <Input {...field} autoComplete="off" spellCheck={false} className="font-mono" />}
          </FormField>
        </div>
      )}
      <div className="grid gap-5 sm:grid-cols-2">
        <FormField control={form.control} name="amount" label={t("common.amount")}>
          {(field) => <Input {...field} inputMode="decimal" autoComplete="off" className="tabular-nums" />}
        </FormField>
        <FormField control={form.control} name="currency" label={t("common.currency")}>
          {(field) => (
            <>
              <Input {...field} list={known} autoComplete="off" spellCheck={false} maxLength={3} className="uppercase" />
              <datalist id={known}>
                {offered.map((c) => (
                  <option key={c} value={c} />
                ))}
              </datalist>
            </>
          )}
        </FormField>
      </div>
      <FormField control={form.control} name="expires" label={t("grant.expires")} description={t("grant.expiresHint", { currency: unit })}>
        {(field) => <DatePicker {...field} min={toDay(new Date())} clearable className="sm:w-52" />}
      </FormField>
      <FormField control={form.control} name="reason" label={t("common.reason")} description={t("grant.reasonHint")}>
        {(field) => <Textarea {...field} rows={3} maxLength={500} />}
      </FormField>
    </FormDialog>
  );
}
