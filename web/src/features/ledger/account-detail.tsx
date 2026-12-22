import { getRouteApi, Link } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";

import { Id } from "@/components/cells";
import { DataTable } from "@/components/data-table/data-table";
import { columns } from "@/components/data-table/features";
import { ErrorAlert } from "@/components/error-alert";
import { Money } from "@/components/money";
import { PageHeader } from "@/components/page-header";
import { Card } from "@/components/ui/card";
import { When } from "@/components/when";
import { useLabel } from "@/hooks/use-label";
import type { LedgerEntry } from "@/lib/api";
import { ledgerEntriesQuery, pageSize, usePages } from "@/lib/queries";

const route = getRouteApi("/ledger/$account");

// AccountDetail is the entries of one account, newest first. The currency
// is the last part of an account's ID.
export function AccountDetail() {
  const { t } = useTranslation();
  const label = useLabel();
  const { account } = route.useParams();
  const parts = account.split(":");
  const currency = parts.at(-1) ?? "";
  const list = usePages(ledgerEntriesQuery(account));
  const col = columns<LedgerEntry>();
  const cols = col.columns([
    col.display({ id: "code", header: t("ledger.code"), cell: ({ row }) => label("ledger.codes", row.original.code) }),
    col.display({ id: "change", header: t("credit.change"), meta: { align: "right" }, cell: ({ row }) => <Money signed amount={row.original.change} currency={currency} /> }),
    col.display({ id: "balance", header: t("ledger.balance"), meta: { align: "right" }, cell: ({ row }) => <Money amount={row.original.balance} currency={currency} className="font-medium" /> }),
    col.display({
      id: "other",
      header: t("ledger.counterpart"),
      meta: { wide: true },
      cell: ({ row: { original: e } }) => {
        const other = e.debit === account ? e.credit : e.debit;
        return (
          <Link to="/ledger/$account" params={{ account: other }} className="font-mono text-[13px] text-link [overflow-wrap:anywhere]">
            {other}
          </Link>
        );
      },
    }),
    col.display({
      id: "payment",
      header: t("payments.payment"),
      cell: ({ row: { original: e } }) =>
        e.payment_id ? (
          <Link to="/payments/$payment" params={{ payment: e.payment_id }} className="text-link">
            <Id>{e.payment_id}</Id>
          </Link>
        ) : (
          "—"
        ),
    }),
    col.display({ id: "note", header: t("credit.about"), meta: { className: "max-w-xs max-lg:hidden" }, cell: ({ row }) => <span className="[overflow-wrap:anywhere]">{row.original.note || "—"}</span> }),
    col.display({ id: "time", header: t("common.time"), cell: ({ row }) => <When value={row.original.create_time} /> }),
  ]);
  return (
    <>
      <PageHeader title={account} description={label("ledger.accounts", parts[0])} />
      <ErrorAlert error={list.error} className="mb-4" />
      <Card className="gap-0 py-0">
        <DataTable key={account} columns={cols} rowId={(e) => String(e.seq)} loading={list.loading} empty={t("ledger.noEntries")} pageSize={pageSize} cursor={list.cursor} />
      </Card>
    </>
  );
}
