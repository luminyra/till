import { DataTable } from "@luminyra/console/data-table/data-table";
import { Copyable, Facts } from "@luminyra/console/facts";
import { DetailHeader } from "@luminyra/console/detail-header";
import { columns } from "@luminyra/console/lib/table";
import { Section } from "@luminyra/console/section";
import { Badge } from "@luminyra/console/ui/badge";
import { When } from "@luminyra/console/when";
import { useQuery } from "@tanstack/react-query";
import { getRouteApi, Link } from "@tanstack/react-router";
import { TriangleAlert } from "lucide-react";
import { useTranslation } from "react-i18next";

import { AppName } from "@/components/app-name";
import { Id } from "@/components/cells";
import { Detail } from "@/components/detail";
import { ProviderTile } from "@/components/marks";
import { Money } from "@/components/money";
import { Raw } from "@/components/raw";
import { Split } from "@/components/split";
import { State } from "@/components/state";
import { useMayChange } from "@/context/session";
import { RefundDialog } from "@/features/payments/refund-dialog";
import { Failure, Timeline } from "@/features/payments/timeline";
import { useLabel } from "@/hooks/use-label";
import { type Dispute, type Payment, type Refund, secondSubscription, type Transfer } from "@/lib/api";
import { money } from "@/lib/money";
import { paymentQuery } from "@/lib/queries";

const route = getRouteApi("/payments/$payment");

// PaymentDetailPage is all that is known of one payment: what became of
// it, the refunds and disputes, and what it posted to the ledger.
export function PaymentDetailPage() {
  const { t, i18n } = useTranslation();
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
            mark={<ProviderTile provider={p.provider} className="size-12 rounded-xl [&_svg]:size-6" />}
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
              [t("common.app"), <AppName key="app" app={p.app} />],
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
          {metadata[secondSubscription] && refundable > 0 && (
            <div role="status" className="mb-5 flex gap-2.5 rounded-lg border border-destructive/30 bg-destructive/5 px-3 py-2.5 text-sm">
              <TriangleAlert className="mt-0.5 size-4 shrink-0 text-destructive" aria-hidden="true" />
              <p className="min-w-0 text-pretty"><span className="font-medium">{t("payments.twice")}</span> {t(mayChange ? "payments.twiceNote" : "payments.twiceAsk")}</p>
            </div>
          )}
          {p.status === "succeeded" && (
            <Section title={t("payments.money")} description={t("payments.moneyHint")} className="mb-5">
              <Split
                label={t("payments.money")}
                currency={p.currency}
                parts={[
                  { key: "kept", label: t("payments.kept"), amount: p.amount - p.amount_refunded, color: "var(--chart-solo)" },
                  { key: "refunded", label: t("payments.refunded"), amount: p.amount_refunded, color: "var(--chart-2)" },
                ]}
              />
              {p.fee > 0 && <p className="text-sm text-muted-foreground">{t("payments.net", { fee: money(p.fee, p.currency, i18n.resolvedLanguage), net: money(p.amount - p.amount_refunded - p.fee, p.currency, i18n.resolvedLanguage) })}</p>}
            </Section>
          )}
          <div className="grid grid-cols-1 items-start gap-5 lg:grid-cols-12">
            <Section title={t("payments.timeline")} className="lg:col-span-7">
              <Timeline payment={p} moments={timeline} />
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
        ...(p.failure_code ? [[t("payments.failure"), <Failure key="failure" payment={p} />] as [string, React.ReactNode]] : []),
        ...Object.entries(metadata).map(([k, v]): [string, React.ReactNode] => [k, <span key={k} className="break-all">{v}</span>]),
      ]}
    />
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
          {r.failure_reason && <Raw>{r.failure_reason}</Raw>}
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
