import { DataTable } from "@luminyra/console/data-table/data-table";
import { columns } from "@luminyra/console/lib/table";
import { EntityIcon } from "@luminyra/console/entity-icon";
import { PageHeader } from "@luminyra/console/page-header";
import { Section } from "@luminyra/console/section";
import { Segmented } from "@luminyra/console/segmented";
import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { ArrowLeftRight, Coins, Landmark, type LucideIcon, Percent, TrendingUp, Undo2 } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";

import { ProviderTile } from "@/components/marks";
import { Money } from "@/components/money";
import { useLabel } from "@/hooks/use-label";
import type { CreditTotal, LedgerAccount } from "@/lib/api";
import { ledgerAccountsQuery } from "@/lib/queries";

const icons: Record<string, LucideIcon> = { bank: Landmark, fees: Percent, sales: TrendingUp, refunds: Undo2, adjustments: ArrowLeftRight, credit: Coins, packs: Coins, promotions: Coins, usage: Coins, expired: Coins };

export function AccountTile({ id, className }: { id: string; className?: string }) {
  const kind = id.split(":")[0];
  if (["stripe", "alipay", "wechatpay"].includes(kind)) return <ProviderTile provider={kind} />;
  const Icon = icons[kind] ?? ArrowLeftRight;
  return <EntityIcon kind="value" mark={<Icon />} className={className} />;
}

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
        <Link to="/ledger/$account" params={{ account: a.id }} className="flex items-center gap-2.5 rounded-sm outline-ring focus-visible:outline-2">
          <AccountTile id={a.id} />
          <span className="flex min-w-0 flex-col">
            <span className="font-medium">{label("ledger.accounts", a.id.split(":")[0])}</span>
            <span className="font-mono text-xs font-normal text-link [overflow-wrap:anywhere]">{a.id}</span>
          </span>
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
      <div className="flex flex-col gap-5">
        <Section flush title={t("ledger.own")} action={currencies.length > 1 && currency && <Segmented className="max-sm:h-auto max-sm:flex-wrap" label={t("common.currency")} value={currency} onChange={setPicked} items={currencies.map((c) => ({ value: c, label: c }))} />}>
          <DataTable error={q.error} columns={cols} rowId={(a) => a.id} data={accounts.filter((a) => a.currency === currency)} loading={q.isPending} empty={t("ledger.empty")} />
        </Section>
        <Section flush title={t("ledger.creditTotals")} description={t("ledger.creditHint")}>
          <DataTable error={q.error} columns={totalCols} rowId={(c) => c.currency} data={q.data?.credit} loading={q.isPending} empty={t("credit.empty")} />
        </Section>
      </div>
    </>
  );
}
