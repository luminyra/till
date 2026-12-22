import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useState } from "react";
import { useTranslation } from "react-i18next";

import { DataTable } from "@/components/data-table/data-table";
import { columns } from "@/components/data-table/features";
import { ErrorAlert } from "@/components/error-alert";
import { Money } from "@/components/money";
import { PageHeader } from "@/components/page-header";
import { Section } from "@/components/section";
import { Segmented } from "@/components/segmented";
import { useLabel } from "@/hooks/use-label";
import type { CreditTotal, LedgerAccount } from "@/lib/api";
import { ledgerAccountsQuery } from "@/lib/queries";

// Ledger lists till's own accounts with their balances, and what customers
// hold in credit as a sum per currency. Nothing in it can be changed here.
export function Ledger() {
  const { t } = useTranslation();
  const label = useLabel();
  const q = useQuery(ledgerAccountsQuery);
  const [picked, setPicked] = useState("");
  const accounts = q.data?.accounts ?? [];
  // Currencies with something in them come first.
  const used = new Set(accounts.filter((a) => a.balance !== 0).map((a) => a.currency));
  const currencies = [...new Set(accounts.map((a) => a.currency))].sort((a, b) => Number(used.has(b)) - Number(used.has(a)) || a.localeCompare(b));
  const currency = currencies.includes(picked) ? picked : currencies[0];
  const col = columns<LedgerAccount>();
  const cols = col.columns([
    col.accessor("id", {
      header: t("ledger.account"),
      cell: ({ row: { original: a } }) => (
        <Link to="/ledger/$account" params={{ account: a.id }} className="flex flex-col rounded-sm outline-ring focus-visible:outline-2">
          <span className="font-mono text-[13px] text-link [overflow-wrap:anywhere]">{a.id}</span>
          <span className="text-xs font-normal text-muted-foreground">{label("ledger.accounts", a.id.split(":")[0])}</span>
        </Link>
      ),
    }),
    col.display({ id: "balance", header: t("ledger.balance"), meta: { align: "right" }, cell: ({ row: { original: a } }) => <Money amount={a.balance} currency={a.currency} className="font-medium" /> }),
    col.display({ id: "normal", header: t("ledger.normal"), cell: ({ row }) => label("ledger.sides", row.original.normal) }),
  ]);
  const totals = columns<CreditTotal>();
  const totalCols = totals.columns([
    totals.display({ id: "currency", header: t("common.currency"), cell: ({ row }) => row.original.currency }),
    totals.display({ id: "accounts", header: t("ledger.customers"), meta: { align: "right" }, cell: ({ row }) => row.original.accounts }),
    totals.display({ id: "balance", header: t("ledger.balance"), meta: { align: "right" }, cell: ({ row: { original: c } }) => <Money amount={c.balance} currency={c.currency} className="font-medium" /> }),
    totals.display({ id: "held", header: t("credit.held"), meta: { align: "right" }, cell: ({ row: { original: c } }) => <Money amount={c.held} currency={c.currency} /> }),
  ]);
  return (
    <>
      <PageHeader title={t("nav.pages.ledger")} description={t("ledger.description")} />
      <ErrorAlert error={q.error} className="mb-4" />
      <div className="flex flex-col gap-6">
        <Section flush title={t("ledger.own")} action={currencies.length > 1 && currency && <Segmented className="max-sm:h-auto max-sm:flex-wrap" label={t("common.currency")} value={currency} onChange={setPicked} items={currencies.map((c) => ({ value: c, label: c }))} />}>
          <DataTable columns={cols} rowId={(a) => a.id} data={accounts.filter((a) => a.currency === currency)} loading={q.isPending} empty={t("ledger.empty")} />
        </Section>
        <Section flush title={t("ledger.creditTotals")} description={t("ledger.creditHint")}>
          <DataTable columns={totalCols} rowId={(c) => c.currency} data={q.data?.credit} loading={q.isPending} empty={t("credit.empty")} />
        </Section>
      </div>
    </>
  );
}
