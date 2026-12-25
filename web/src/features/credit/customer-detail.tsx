import { DataTable } from "@luminyra/console/data-table/data-table";
import { EmptyState } from "@luminyra/console/empty-state";
import { DetailHeader } from "@luminyra/console/detail-header";
import { columns } from "@luminyra/console/lib/table";
import { Section } from "@luminyra/console/section";
import { Segmented } from "@luminyra/console/segmented";
import { When } from "@luminyra/console/when";
import { useQuery } from "@tanstack/react-query";
import { getRouteApi, Link } from "@tanstack/react-router";
import type { TFunction } from "i18next";
import { Wallet } from "lucide-react";
import type { ReactNode } from "react";
import { useState } from "react";
import { useTranslation } from "react-i18next";

import { AppName } from "@/components/app-name";
import { Id } from "@/components/cells";
import { Detail } from "@/components/detail";
import { Money } from "@/components/money";
import { Split } from "@/components/split";
import { useMayChange } from "@/context/session";
import { GrantDialog } from "@/features/credit/grant-dialog";
import { useLabel } from "@/hooks/use-label";
import type { CreditBalance, CreditEntry, Lot } from "@/lib/api";
import { creditCustomerQuery, creditEntriesQuery, pageSize, usePages } from "@/lib/queries";

const route = getRouteApi("/credit/$app/$customer");

// CustomerDetail is a customer's credit in each currency: what is there,
// the lots it is made of, and the statement.
export function CustomerDetail() {
  const { t } = useTranslation();
  const mayChange = useMayChange();
  const { app, customer } = route.useParams();
  const q = useQuery(creditCustomerQuery(app, customer));
  const [picked, setPicked] = useState("");
  return (
    <Detail query={q} title={customer}>
      {({ balances }) => {
        const balance = balances.find((b) => b.currency === picked) ?? balances[0];
        return (
          <>
            <DetailHeader
              name={customer}
              icon={Wallet}
              description={<AppName app={app} />}
              actions={mayChange && <GrantDialog app={app} customer={customer} currencies={balance ? [balance.currency, ...balances.map((b) => b.currency)] : []} />}
              label={t("credit.balance")}
              factsClassName="lg:grid-cols-4"
              facts={balance ? balanceFacts(t, balance) : []}
              note={
                <Link to="/payments" search={{ app, customer }} className="text-link">
                  {t("credit.payments")}
                </Link>
              }
            />
            {balances.length > 1 && <Segmented className="mb-5" label={t("common.currency")} value={balance.currency} onChange={setPicked} items={balances.map((b) => ({ value: b.currency, label: b.currency }))} />}
            {balance ? (
              <div className="flex flex-col gap-5">
                {balance.balance > 0 && (
                  <Section title={t("credit.madeOf")} description={t("credit.madeOfHint")}>
                    <Split label={t("credit.madeOf")} currency={balance.currency} parts={[{ key: "granted", label: t("credit.granted"), amount: balance.granted, color: "var(--chart-2)" }, { key: "purchased", label: t("credit.purchased"), amount: balance.purchased, color: "var(--chart-solo)" }]} />
                  </Section>
                )}
                <Section flush title={t("credit.lots")} description={t("credit.lotsHint")}>
                  <Lots key={balance.currency} lots={balance.lots} currency={balance.currency} />
                </Section>
                <Statement key={balance.currency} app={app} customer={customer} currency={balance.currency} />
              </div>
            ) : (
              <EmptyState>{t("credit.none")}</EmptyState>
            )}
          </>
        );
      }}
    </Detail>
  );
}

function balanceFacts(t: TFunction, b: CreditBalance): [string, ReactNode][] {
  return [
    [t("credit.available"), <Money key="available" amount={b.available} currency={b.currency} className="font-semibold" />],
    [t("credit.granted"), <Money key="granted" amount={b.granted} currency={b.currency} />],
    [t("credit.purchased"), <Money key="purchased" amount={b.purchased} currency={b.currency} />],
    [t("credit.held"), <Money key="held" amount={b.held} currency={b.currency} />],
  ];
}

function Lots({ lots, currency }: { lots: Lot[]; currency: string }) {
  const { t } = useTranslation();
  const label = useLabel();
  const col = columns<Lot>();
  const cols = col.columns([
    col.display({ id: "kind", header: t("credit.kind"), cell: ({ row }) => label("credit.kinds", row.original.kind) }),
    col.display({ id: "remaining", header: t("credit.remaining"), meta: { align: "right" }, cell: ({ row }) => <Money amount={row.original.remaining} currency={currency} /> }),
    col.display({ id: "amount", header: t("credit.of"), meta: { align: "right" }, cell: ({ row }) => <Money amount={row.original.amount} currency={currency} /> }),
    col.display({ id: "expires", header: t("credit.expires"), cell: ({ row: { original: l } }) => (l.expire_time ? <When value={l.expire_time} /> : t("credit.never")) }),
    col.display({ id: "time", header: t("common.created"), cell: ({ row }) => <When value={row.original.create_time} /> }),
  ]);
  return <DataTable columns={cols} rowId={(l) => l.id} data={lots} pageSize={5} empty={t("credit.noLots")} />;
}

function Statement({ app, customer, currency }: { app: string; customer: string; currency: string }) {
  const { t } = useTranslation();
  const label = useLabel();
  const list = usePages(creditEntriesQuery(app, customer, currency));
  const col = columns<CreditEntry>();
  const cols = col.columns([
    col.display({ id: "kind", header: t("credit.entry"), cell: ({ row }) => label("ledger.codes", row.original.kind) }),
    col.display({ id: "change", header: t("credit.change"), meta: { align: "right" }, cell: ({ row }) => <Money signed amount={row.original.amount} currency={currency} /> }),
    col.display({ id: "balance", header: t("credit.balance"), meta: { align: "right" }, cell: ({ row }) => <Money amount={row.original.balance} currency={currency} /> }),
    col.display({ id: "about", header: t("credit.about"), meta: { className: "max-w-xs" }, cell: ({ row: { original: e } }) => <span className="[overflow-wrap:anywhere]">{e.description || "—"}</span> }),
    col.display({
      id: "reference",
      header: t("payments.reference"),
      cell: ({ row: { original: e } }) =>
        e.reference.startsWith("pay_") ? (
          <Link to="/payments/$payment" params={{ payment: e.reference }} className="text-link">
            <Id>{e.reference}</Id>
          </Link>
        ) : e.reference ? (
          <Id>{e.reference}</Id>
        ) : (
          "—"
        ),
    }),
    col.display({ id: "time", header: t("common.time"), cell: ({ row }) => <When value={row.original.create_time} /> }),
  ]);
  return (
    <Section flush title={t("credit.statement")} description={t("credit.statementHint")}>
      <DataTable error={list.error} columns={cols} rowId={(e) => String(e.seq)} loading={list.loading} pageSize={pageSize} cursor={list.cursor} />
    </Section>
  );
}
