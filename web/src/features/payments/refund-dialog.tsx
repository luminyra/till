import { zodResolver } from "@hookform/resolvers/zod";
import { FormField } from "@luminyra/console/form-field";
import { Segmented } from "@luminyra/console/segmented";
import { SelectDropdown } from "@luminyra/console/select-dropdown";
import { Button } from "@luminyra/console/ui/button";
import { InputGroup, InputGroupAddon, InputGroupInput } from "@luminyra/console/ui/input-group";
import { Textarea } from "@luminyra/console/ui/textarea";
import { Undo2 } from "lucide-react";
import { useMemo, useState } from "react";
import { useForm, useWatch } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { z } from "zod";

import { FormDialog } from "@/components/form-dialog";
import { useOnce } from "@/hooks/use-once";
import { useOptions } from "@/hooks/use-options";
import { api, enc, type Payment, type Refund } from "@/lib/api";
import { decimal, money, parseAmount } from "@/lib/money";
import { amountIssue, reason } from "@/lib/schemas";

const none = "none";

// RefundDialog refunds what is left of a payment, or part of it, after the
// operator has seen once more how much goes back.
export function RefundDialog({ payment: p, refundable }: { payment: Payment; refundable: number }) {
  const { t, i18n } = useTranslation();
  const [open, setOpen] = useState(false);
  const once = useOnce();
  const options = useOptions();
  const schema = useMemo(
    () =>
      z
        .object({ extent: z.enum(["full", "part"]), amount: z.string(), category: z.string(), reason })
        .superRefine((v, ctx) => {
          const issue = v.extent === "part" && amountIssue(v.amount, p.currency, refundable);
          if (issue) ctx.addIssue({ code: "custom", path: ["amount"], message: issue });
        })
        .transform((v) => ({ amount: v.extent === "full" ? refundable : parseAmount(v.amount, p.currency)!, category: v.category === none ? "" : v.category, reason: v.reason })),
    [p.currency, refundable],
  );
  const blank = { extent: "full" as const, amount: "", category: none, reason: "" };
  const form = useForm({ resolver: zodResolver(schema), defaultValues: blank });
  const extent = useWatch({ control: form.control, name: "extent" });
  const left = money(refundable, p.currency, i18n.resolvedLanguage);
  return (
    <FormDialog
      form={form}
      trigger={
        <Button variant="outline">
          <Undo2 data-icon="inline-start" />
          {t("refund.open")}
        </Button>
      }
      open={open}
      onOpenChange={(next) => {
        if (next) form.reset(blank);
        setOpen(next);
      }}
      title={t("refund.title")}
      description={t("refund.description", { amount: left })}
      submitLabel={t("common.continue")}
      destructive
      review={(v) => {
        const amount = money(v.amount, p.currency, i18n.resolvedLanguage);
        return { text: t(p.purpose === "top_up" ? "refund.reviewCredit" : "refund.review", { amount, customer: p.customer_id }), confirmLabel: t("refund.confirm", { amount }) };
      }}
      done={t("refund.done")}
      onSubmit={(v) => once.run((idempotency_key) => api.post<Refund>(`/v1/payments/${enc(p.id)}/refunds`, { ...v, idempotency_key }))}
    >
      <FormField control={form.control} name="extent" label={t("refund.extent")}>
        {(field) => (
          <Segmented
            className="[&>button]:flex-1"
            label={t("refund.extent")}
            value={field.value}
            onChange={field.onChange}
            items={[
              { value: "full", label: t("refund.full", { amount: left }) },
              { value: "part", label: t("refund.part") },
            ]}
          />
        )}
      </FormField>
      {extent === "part" && (
        <FormField control={form.control} name="amount" label={t("common.amount")}>
          {({ ref, ...field }) => (
            <InputGroup>
              <InputGroupInput {...field} ref={ref} inputMode="decimal" autoComplete="off" placeholder={decimal(refundable, p.currency)} className="tabular-nums" />
              <InputGroupAddon align="inline-end">{p.currency}</InputGroupAddon>
            </InputGroup>
          )}
        </FormField>
      )}
      <FormField control={form.control} name="category" label={t("refund.category")} description={t("refund.categoryHint")}>
        {(field) => <SelectDropdown {...field} items={[{ value: none, label: t("refund.categories.none") }, ...options.words("refund.categories", ["requested_by_customer", "duplicate", "fraudulent"])]} />}
      </FormField>
      <FormField control={form.control} name="reason" label={t("common.reason")} description={t("common.reasonHint")}>
        {(field) => <Textarea {...field} rows={3} maxLength={500} />}
      </FormField>
    </FormDialog>
  );
}
