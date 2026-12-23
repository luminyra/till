import { DataTable } from "@luminyra/console/data-table/data-table";
import { Copyable, Facts } from "@luminyra/console/facts";
import { DetailHeader } from "@luminyra/console/detail-header";
import { columns } from "@luminyra/console/lib/table";
import { Section } from "@luminyra/console/section";
import { Badge } from "@luminyra/console/ui/badge";
import { When } from "@luminyra/console/when";
import { useQuery } from "@tanstack/react-query";
import { getRouteApi, Link } from "@tanstack/react-router";
import { cn } from "cn";
import { CreditCard } from "lucide-react";
import { useTranslation } from "react-i18next";

import { Id } from "@/components/cells";
import { Detail } from "@/components/detail";
import { Money } from "@/components/money";
import { State } from "@/components/state";
import { useMayChange } from "@/context/session";
import { RefundDialog } from "@/features/payments/refund-dialog";
import { useLabel } from "@/hooks/use-label";
import type { Dispute, Moment, Payment, Refund, Transfer } from "@/lib/api";
import { paymentQuery } from "@/lib/queries";
import { toneOf } from "@/lib/tone";

const route = getRouteApi("/payments/$payment");

// PaymentDetailPage is all that is known of one payment: what became of
// it, the refunds and disputes, and what it posted to the ledger.
export function PaymentDetailPage() {
  const { t } = useTranslation();
  const label = useLabel();
  const mayChange = useMayChange();
  const { payment: id } = route.useParams();
  const q = useQuery(paymentQuery(id));
  return (
    <Detail query={q} title={id}>
      {({ payment: p, refundable, refunds, disputes, transfers, timeline, metadata }) => (
        <>
          <DetailHeader
            name={p.description || p.pack || label("payments.purposes", p.purpose)}
            icon={CreditCard}
            status={
              <>
                <Money amount={p.amount} currency={p.currency} className="text-base font-semibold text-foreground" />
                <State group="payments.statuses" state={p.status} />
                {p.disputed && <Badge variant="destructive">{t("payments.disputed")}</Badge>}
              </>
            }
            actions={mayChange && refundable > 0 && <RefundDialog payment={p} refundable={refundable} />}
            label={t("payments.facts")}
            facts={[
              [t("common.app"), p.app],
              [
                t("common.customer"),
                <Link key="customer" to="/payments" search={{ customer: p.customer_id, app: p.app }} className="font-mono text-[13px] text-link break-all">
                  {p.customer_id}
                </Link>,
              ],
              [t("payments.purpose"), label("payments.purposes", p.purpose)],
              [t("payments.provider"), `${label("providers", p.provider)} · ${label("payments.flows", p.flow)}`],
              ...(p.credit ? [[t("payments.creditBought"), <Money key="credit" amount={p.credit} currency={p.credit_currency ?? p.currency} />] as [string, React.ReactNode]] : []),
              ...(p.fee ? [[t("payments.fee"), <Money key="fee" amount={p.fee} currency={p.currency} />] as [string, React.ReactNode]] : []),
              ...(p.amount_refunded ? [[t("payments.refunded"), <Money key="refunded" amount={p.amount_refunded} currency={p.currency} />] as [string, React.ReactNode]] : []),
              ...(p.status === "succeeded" ? [[t("payments.refundable"), <Money key="refundable" amount={refundable} currency={p.currency} />] as [string, React.ReactNode]] : []),
            ]}
          />
          <div className="grid grid-cols-1 items-start gap-5 lg:grid-cols-12">
            <Section title={t("payments.timeline")} className="lg:col-span-7">
              <Timeline moments={timeline} />
            </Section>
            <Section title={t("payments.facts")} className="lg:col-span-5">
              <PaymentFacts payment={p} metadata={metadata} />
            </Section>
          </div>
          {refunds.length > 0 && (
            <Section flush title={t("payments.refunds")} className="mt-5">
              <Refunds refunds={refunds} />
            </Section>
          )}
          {disputes.length > 0 && (
            <Section flush title={t("nav.pages.disputes")} description={t("disputes.answerAtStripe")} className="mt-5">
              <DisputesOf disputes={disputes} />
            </Section>
          )}
          <Section flush title={t("payments.ledger")} description={t("payments.ledgerHint")} className="mt-5">
            <Transfers transfers={transfers} />
          </Section>
        </>
      )}
    </Detail>
  );
}

function PaymentFacts({ payment: p, metadata }: { payment: Payment; metadata: Record<string, string> }) {
  const { t } = useTranslation();
  // Facts that a payment may not have are left out rather than dashed.
  const some = (name: string, value: string | undefined): [string, React.ReactNode][] => (value ? [[name, <Copyable key={name} value={value} />]] : []);
  return (
    <Facts
      align="end"
      items={[
        [t("payments.id"), <Copyable key="id" value={p.id} />],
        ...some(t("payments.reference"), p.reference),
        ...some(t("payments.providerId"), p.provider_id),
        ...some(t("payments.charge"), p.charge_id),
        ...some(t("payments.checkout"), p.checkout_session_id),
        ...(p.failure_code ? [[t("payments.failure"), p.failure_message ? `${p.failure_message} (${p.failure_code})` : p.failure_code] as [string, React.ReactNode]] : []),
        ...Object.entries(metadata).map(([k, v]): [string, React.ReactNode] => [k, <span key={k} className="break-all">{v}</span>]),
      ]}
    />
  );
}

const dots = { ok: "bg-success", warn: "bg-warning", bad: "bg-destructive", off: "bg-muted-foreground", info: "bg-brand-ink" } as const;

// What a step of the timeline says of how things stand.
const steps: Record<string, string> = { succeeded: "succeeded", canceled: "canceled", refund_requested: "pending", refund_succeeded: "succeeded", refund_failed: "failed", refund_canceled: "canceled", disputed: "needs_response", created: "open" };

function Timeline({ moments }: { moments: Moment[] }) {
  const { t } = useTranslation();
  const label = useLabel();
  return (
    <ol className="flex flex-col">
      {moments.map((m, i) => (
        <li key={i} className="relative flex gap-4 pb-6 last:pb-0">
          {i < moments.length - 1 && <span className="absolute top-4 bottom-0 left-[4.5px] w-px bg-border" aria-hidden="true" />}
          <span className={cn("relative mt-1.5 size-2.5 shrink-0 rounded-full ring-4 ring-card", dots[toneOf(steps[m.kind])])} aria-hidden="true" />
          <div className="flex min-w-0 flex-1 flex-col gap-0.5 text-sm">
            <div className="flex flex-wrap items-baseline justify-between gap-x-4">
              <span className="font-medium">
                {label("payments.moments", m.kind)}
                {!!m.amount && m.currency && (
                  <>
                    {" "}
                    <Money amount={m.amount} currency={m.currency} className="font-normal" />
                  </>
                )}
              </span>
              <When value={m.time} />
            </div>
            {m.object && <span className="truncate font-mono text-xs text-muted-foreground" title={m.object}>{m.object}</span>}
            {m.operator && <span className="text-muted-foreground">{t("payments.by", { name: m.operator })}</span>}
            {m.external && <span className="text-muted-foreground">{t("payments.external")}</span>}
            {m.reason && <span className="text-pretty break-words text-muted-foreground">{m.kind === "disputed" ? label("disputes.reasons", m.reason) : m.reason}</span>}
          </div>
        </li>
      ))}
    </ol>
  );
}

function Refunds({ refunds }: { refunds: Refund[] }) {
  const { t } = useTranslation();
  const label = useLabel();
  const col = columns<Refund>();
  const cols = col.columns([
    col.display({ id: "id", header: t("payments.refundId"), cell: ({ row }) => <Id>{row.original.id}</Id> }),
    col.display({ id: "amount", header: t("common.amount"), meta: { align: "right" }, cell: ({ row: { original: r } }) => <Money amount={r.amount} currency={r.currency} /> }),
    col.display({
      id: "status",
      header: t("common.status"),
      cell: ({ row: { original: r } }) => (
        <span className="flex flex-col gap-1 max-sm:items-end">
          <State group="refund.statuses" state={r.status} />
          {r.failure_reason && <span className="text-xs text-muted-foreground">{r.failure_reason}</span>}
        </span>
      ),
    }),
    col.display({ id: "category", header: t("refund.category"), cell: ({ row: { original: r } }) => (r.external ? t("payments.external") : r.category ? label("refund.categories", r.category) : "—") }),
    col.display({ id: "provider", header: t("payments.providerId"), meta: { className: "max-md:hidden" }, cell: ({ row }) => (row.original.provider_id ? <Id>{row.original.provider_id}</Id> : "—") }),
    col.display({ id: "time", header: t("common.created"), cell: ({ row }) => <When value={row.original.create_time} /> }),
  ]);
  return <DataTable columns={cols} rowId={(r) => r.id} data={refunds} />;
}

function DisputesOf({ disputes }: { disputes: Dispute[] }) {
  const { t } = useTranslation();
  const label = useLabel();
  const col = columns<Dispute>();
  const cols = col.columns([
    col.display({ id: "id", header: t("disputes.dispute"), cell: ({ row }) => <Id>{row.original.id}</Id> }),
    col.display({ id: "amount", header: t("common.amount"), meta: { align: "right" }, cell: ({ row: { original: d } }) => <Money amount={d.amount} currency={d.currency} /> }),
    col.display({ id: "status", header: t("common.status"), cell: ({ row }) => <State group="disputes.statuses" state={row.original.status} /> }),
    col.display({ id: "reason", header: t("common.reason"), cell: ({ row }) => label("disputes.reasons", row.original.reason) }),
    col.display({ id: "due", header: t("disputes.due"), cell: ({ row: { original: d } }) => <When value={d.open ? d.due_time : undefined} /> }),
  ]);
  return <DataTable columns={cols} rowId={(d) => d.id} data={disputes} />;
}

function Transfers({ transfers }: { transfers: Transfer[] }) {
  const { t } = useTranslation();
  const label = useLabel();
  const col = columns<Transfer>();
  const account = (id: string) => (
    <Link to="/ledger/$account" params={{ account: id }} className="font-mono text-[13px] text-link [overflow-wrap:anywhere]">
      {id}
    </Link>
  );
  const cols = col.columns([
    col.display({ id: "code", header: t("ledger.code"), cell: ({ row: { original: x } }) => label("ledger.codes", x.code) }),
    col.display({ id: "amount", header: t("common.amount"), meta: { align: "right" }, cell: ({ row: { original: x } }) => <Money amount={x.amount} currency={x.currency} /> }),
    col.display({ id: "debit", header: t("ledger.debit"), meta: { wide: true }, cell: ({ row }) => account(row.original.debit) }),
    col.display({ id: "credit", header: t("ledger.credit"), meta: { wide: true }, cell: ({ row }) => account(row.original.credit) }),
    col.display({ id: "time", header: t("common.time"), cell: ({ row }) => <When value={row.original.created_at} /> }),
  ]);
  return <DataTable columns={cols} rowId={(x) => x.id} data={transfers} empty={t("payments.noTransfers")} />;
}
