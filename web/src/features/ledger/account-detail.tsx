import { DataTable } from "@luminyra/console/data-table/data-table";
import { columns } from "@luminyra/console/lib/table";
import { DetailHeader } from "@luminyra/console/detail-header";
import { Card } from "@luminyra/console/ui/card";
import { When } from "@luminyra/console/when";
import { useQuery } from "@tanstack/react-query";
import { getRouteApi, Link } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";

import { Id } from "@/components/cells";
import { Money } from "@/components/money";
import { useLabel } from "@/hooks/use-label";
import type { LedgerEntry } from "@/lib/api";
import { ledgerAccountsQuery, ledgerEntriesQuery, pageSize, usePages } from "@/lib/queries";

import { AccountTile } from "./index";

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
  const known = useQuery(ledgerAccountsQuery).data?.accounts.find((a) => a.id === account);
  const col = columns<LedgerEntry>();
  const cols = col.columns([
    col.display({ id: "code", header: t("ledger.code"), cell: ({ row }) => label("ledger.codes", row.original.code) }),
    col.display({ id: "change", header: t("credit.change"), meta: { align: "right" }, cell: ({ row }) => <Money signed amount={row.original.change} currency={currency} /> }),
    col.display({ id: "balance", header: t("ledger.balance"), meta: { align: "right" }, cell: ({ row }) => <Money amount={row.original.balance} currency={currency} className="font-medium" /> }),
    col.display({
      id: "other",
      header: t("ledger.counterpart"),
      meta: { className: "min-w-44", wide: true },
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
    col.display({ id: "note", header: t("credit.about"), meta: { className: "min-w-36 max-w-xs max-lg:hidden" }, cell: ({ row }) => <span className="[overflow-wrap:anywhere]">{row.original.note || "—"}</span> }),
    col.display({ id: "time", header: t("common.time"), cell: ({ row }) => <When value={row.original.create_time} /> }),
  ]);
  return (
    <>
      <DetailHeader
        name={account}
        nameClassName="font-mono text-xl [overflow-wrap:anywhere]"
        avatar={<AccountTile id={account} />}
        label={t("ledger.account")}
        description={label("ledger.accounts", parts[0])}
        facts={[
          [t("ledger.balance"), known && <Money key="balance" amount={known.balance} currency={known.currency} className="font-medium" />],
          [t("credit.held"), known && <Money key="held" amount={known.held} currency={known.currency} />],
          [t("ledger.normal"), known && label("ledger.sides", known.normal)],
        ]}
      />
      <Card className="gap-0 py-0">
        <DataTable error={list.error} key={account} columns={cols} rowId={(e) => String(e.seq)} loading={list.loading} empty={t("ledger.noEntries")} pageSize={pageSize} cursor={list.cursor} />
      </Card>
    </>
  );
}
