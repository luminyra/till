import { zodResolver } from "@hookform/resolvers/zod";
import { DataTable } from "@luminyra/console/data-table/data-table";
import { Copyable, Facts } from "@luminyra/console/facts";
import { FormField } from "@luminyra/console/form-field";
import { DetailHeader } from "@luminyra/console/detail-header";
import { columns } from "@luminyra/console/lib/table";
import { Section } from "@luminyra/console/section";
import { Segmented } from "@luminyra/console/segmented";
import { Badge } from "@luminyra/console/ui/badge";
import { Button } from "@luminyra/console/ui/button";
import { Textarea } from "@luminyra/console/ui/textarea";
import { When } from "@luminyra/console/when";
import { useQuery } from "@tanstack/react-query";
import { getRouteApi, Link } from "@tanstack/react-router";
import { Repeat } from "lucide-react";
import { CircleX, RotateCcw } from "lucide-react";
import { type ReactNode, useState } from "react";
import { useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { z } from "zod";

import { AppName } from "@/components/app-name";
import { Id } from "@/components/cells";
import { Detail } from "@/components/detail";
import { FormDialog } from "@/components/form-dialog";
import { Money } from "@/components/money";
import { State } from "@/components/state";
import { useMayChange } from "@/context/session";
import { useLabel } from "@/hooks/use-label";
import { api, enc, type Invoice, type Subscription } from "@/lib/api";
import { time } from "@/lib/format";
import { subscriptionQuery } from "@/lib/queries";
import { reason } from "@/lib/schemas";

const route = getRouteApi("/subscriptions/$subscription");

const over = (s: Subscription) => s.status === "canceled" || s.status === "incomplete_expired";

// SubscriptionDetailPage is one subscription with its invoices, and where
// an operator ends it or keeps it.
export function SubscriptionDetailPage() {
  const { t } = useTranslation();
  const label = useLabel();
  const mayChange = useMayChange();
  const { subscription: id } = route.useParams();
  const q = useQuery(subscriptionQuery(id));
  return (
    <Detail query={q} title={id}>
      {({ subscription: s, invoices, metadata }) => (
        <>
          <DetailHeader
            name={s.plan}
            icon={Repeat}
            status={
              <>
                <State group="subscriptions.statuses" state={s.status} />
                {s.cancel_at_period_end && !over(s) && <Badge variant="warning">{t("subscriptions.ending")}</Badge>}
              </>
            }
            actions={
              mayChange &&
              !over(s) && (
                <>
                  {s.cancel_at_period_end && <ResumeDialog subscription={s} />}
                  <CancelDialog subscription={s} />
                </>
              )
            }
            label={t("subscriptions.facts")}
            facts={[
              [t("common.app"), <AppName key="app" app={s.app} />],
              [
                t("common.customer"),
                <Link key="customer" to="/payments" search={{ customer: s.customer_id, app: s.app }} className="font-mono text-[13px] text-link break-all">
                  {s.customer_id}
                </Link>,
              ],
              [t("payments.flow"), label("payments.flows", s.flow)],
              [t("subscriptions.period"), s.current_period_end ? `${time(s.current_period_start)} – ${time(s.current_period_end)}` : null],
              ...(s.trial_end ? [[t("subscriptions.trialEnd"), time(s.trial_end)] as [string, ReactNode]] : []),
              ...(s.cancel_time ? [[t("subscriptions.cancelTime"), time(s.cancel_time)] as [string, ReactNode]] : []),
              [t("common.created"), time(s.create_time)],
            ]}
          />
          <Section title={t("subscriptions.facts")}>
            <Facts
              align="end"
              items={[
                [t("subscriptions.id"), <Copyable key="id" value={s.id} />],
                ...(s.reference ? [[t("payments.reference"), <Copyable key="reference" value={s.reference} />] as [string, ReactNode]] : []),
                ...(s.stripe_subscription_id ? [[t("subscriptions.stripeSubscription"), <Copyable key="sub" value={s.stripe_subscription_id} />] as [string, ReactNode]] : []),
                ...(s.stripe_customer_id ? [[t("subscriptions.stripeCustomer"), <Copyable key="cus" value={s.stripe_customer_id} />] as [string, ReactNode]] : []),
                ...Object.entries(metadata).map(([k, v]): [string, ReactNode] => [k, <span key={k} className="break-all">{v}</span>]),
              ]}
            />
          </Section>
          <Section flush title={t("subscriptions.invoices")} className="mt-5">
            <Invoices invoices={invoices} />
          </Section>
        </>
      )}
    </Detail>
  );
}

function Invoices({ invoices }: { invoices: Invoice[] }) {
  const { t } = useTranslation();
  const col = columns<Invoice>();
  const cols = col.columns([
    col.display({ id: "invoice", header: t("subscriptions.invoice"), cell: ({ row }) => <Id>{row.original.stripe_invoice_id}</Id> }),
    col.display({ id: "due", header: t("subscriptions.due"), meta: { align: "right" }, cell: ({ row: { original: i } }) => <Money amount={i.amount_due} currency={i.currency} /> }),
    col.display({ id: "paid", header: t("subscriptions.paid"), meta: { align: "right" }, cell: ({ row: { original: i } }) => <Money amount={i.amount_paid} currency={i.currency} /> }),
    col.display({ id: "status", header: t("common.status"), cell: ({ row }) => <State group="subscriptions.invoiceStatuses" state={row.original.status} /> }),
    col.display({ id: "attempts", header: t("subscriptions.attempts"), meta: { align: "right" }, cell: ({ row }) => row.original.attempt_count }),
    col.display({ id: "next", header: t("subscriptions.nextAttempt"), cell: ({ row }) => <When value={row.original.next_attempt_time} /> }),
    col.display({
      id: "payment",
      header: t("payments.payment"),
      cell: ({ row: { original: i } }) =>
        i.payment_id ? (
          <Link to="/payments/$payment" params={{ payment: i.payment_id }} className="text-link">
            <Id>{i.payment_id}</Id>
          </Link>
        ) : (
          "—"
        ),
    }),
    col.display({ id: "time", header: t("common.created"), cell: ({ row }) => <When value={row.original.create_time} /> }),
  ]);
  return <DataTable columns={cols} rowId={(i) => i.id} data={invoices} empty={t("subscriptions.noInvoices")} />;
}

const cancelSchema = z.object({ when: z.enum(["period", "now"]), reason });

function CancelDialog({ subscription: s }: { subscription: Subscription }) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  // A subscription that already ends with its period, or has none yet, can
  // only be ended now.
  const onlyNow = s.cancel_at_period_end || !s.current_period_end;
  const blank = { when: onlyNow ? ("now" as const) : ("period" as const), reason: "" };
  const form = useForm({ resolver: zodResolver(cancelSchema), defaultValues: blank });
  const values = { plan: s.plan, customer: s.customer_id, time: time(s.current_period_end) };
  return (
    <FormDialog
      form={form}
      trigger={
        <Button variant="outline">
          <CircleX data-icon="inline-start" />
          {t("cancel.open")}
        </Button>
      }
      open={open}
      onOpenChange={(next) => {
        if (next) form.reset(blank);
        setOpen(next);
      }}
      title={t("cancel.title")}
      description={t("cancel.description")}
      submitLabel={t("common.continue")}
      destructive
      review={(v) => ({ text: t(v.when === "now" ? "cancel.reviewNow" : "cancel.reviewPeriod", values), confirmLabel: t(v.when === "now" ? "cancel.confirmNow" : "cancel.confirmPeriod") })}
      done={t("cancel.done")}
      onSubmit={(v) => api.post<Subscription>(`/v1/subscriptions/${enc(s.id)}/cancel`, { at_period_end: v.when === "period", reason: v.reason })}
    >
      {!onlyNow && (
        <FormField control={form.control} name="when" label={t("cancel.when")}>
          {(field) => (
            <Segmented
              className="[&>button]:flex-1"
              label={t("cancel.when")}
              value={field.value}
              onChange={field.onChange}
              items={[
                { value: "period", label: t("cancel.period") },
                { value: "now", label: t("cancel.now") },
              ]}
            />
          )}
        </FormField>
      )}
      <FormField control={form.control} name="reason" label={t("common.reason")} description={t("common.reasonHint")}>
        {(field) => <Textarea {...field} rows={3} maxLength={500} />}
      </FormField>
    </FormDialog>
  );
}

const resumeSchema = z.object({ reason });

function ResumeDialog({ subscription: s }: { subscription: Subscription }) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const form = useForm({ resolver: zodResolver(resumeSchema), defaultValues: { reason: "" } });
  return (
    <FormDialog
      form={form}
      trigger={
        <Button>
          <RotateCcw data-icon="inline-start" />
          {t("resume.open")}
        </Button>
      }
      open={open}
      onOpenChange={(next) => {
        if (next) form.reset({ reason: "" });
        setOpen(next);
      }}
      title={t("resume.title")}
      description={t("resume.description")}
      submitLabel={t("common.continue")}
      review={() => ({ text: t("resume.review", { plan: s.plan, customer: s.customer_id, time: time(s.current_period_end) }), confirmLabel: t("resume.confirm") })}
      done={t("resume.done")}
      onSubmit={(v) => api.post<Subscription>(`/v1/subscriptions/${enc(s.id)}/resume`, v)}
    >
      <FormField control={form.control} name="reason" label={t("common.reason")} description={t("common.reasonHint")}>
        {(field) => <Textarea {...field} rows={3} maxLength={500} />}
      </FormField>
    </FormDialog>
  );
}
