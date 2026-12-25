import { DataTable } from "@luminyra/console/data-table/data-table";
import type { Person as Of } from "@luminyra/console/embed";
import { ErrorAlert } from "@luminyra/console/error-alert";
import { Facts } from "@luminyra/console/facts";
import { columns } from "@luminyra/console/lib/table";
import { moreLink } from "@luminyra/console/overview";
import { List, ListItem, Section } from "@luminyra/console/section";
import { When } from "@luminyra/console/when";
import { type UseQueryResult, useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";

import { TitleCell } from "@/components/cells";
import { ProviderTile } from "@/components/marks";
import { Money } from "@/components/money";
import { State } from "@/components/state";
import { useSession } from "@/context/session";
import { useLabel } from "@/hooks/use-label";
import type { Payment } from "@/lib/api";
import { figure } from "@/lib/money";
import { creditCustomerQuery, latestPaymentsQuery, latestSubscriptionsQuery } from "@/lib/queries";

// Person is what till knows of one customer of one app, for the page about a
// user in a unified console: their newest payments, their credit and their
// subscriptions, each leading to the whole of it here.
export function Person({ app, user }: Of) {
  const { t } = useTranslation();
  const { me } = useSession();
  if (!me.apps.includes(app)) return <p className="text-sm text-muted-foreground">{t("embed.unserved", { name: "till" })}</p>;
  return (
    <div className="grid grid-cols-1 items-start gap-5 xl:grid-cols-[minmax(0,1fr)_22rem]">
      <Payments app={app} user={user} />
      <div className="grid grid-cols-1 gap-5 md:max-xl:grid-cols-2">
        <Credit app={app} user={user} />
        <Subscriptions app={app} user={user} />
      </div>
    </div>
  );
}

function Payments({ app, user }: Of) {
  const { t } = useTranslation();
  const label = useLabel();
  const q = useQuery(latestPaymentsQuery(app, user));
  const col = columns<Payment>();
  const cols = col.columns([
    col.display({
      id: "payment",
      header: t("payments.payment"),
      cell: ({ row: { original: p } }) => (
        <Link to="/payments/$payment" params={{ payment: p.id }} className="group block max-w-64 rounded-sm outline-ring focus-visible:outline-2">
          <TitleCell mark={<ProviderTile provider={p.provider} />} title={<span className="group-hover:text-brand-ink">{p.description || p.pack || label("payments.purposes", p.purpose)}</span>} />
        </Link>
      ),
    }),
    col.display({ id: "amount", header: t("common.amount"), meta: { align: "right" }, cell: ({ row: { original: p } }) => <Money amount={p.amount} currency={p.currency} className="font-medium" /> }),
    col.display({ id: "status", header: t("common.status"), cell: ({ row }) => <State group="payments.statuses" state={row.original.status} /> }),
    col.display({ id: "time", header: t("common.created"), cell: ({ row }) => <When value={row.original.create_time} /> }),
  ]);
  return (
    <Section flush title={t("nav.pages.payments")} action={!!q.data?.length && <Link to="/payments" search={{ app, customer: user }} className={moreLink}>{t("embedded.allPayments")}</Link>}>
      <DataTable columns={cols} rowId={(p) => p.id} data={q.data} loading={q.isPending} error={q.error} empty={t("embedded.noPayments")} />
    </Section>
  );
}

function Credit({ app, user }: Of) {
  const { t, i18n } = useTranslation();
  const q = useQuery(creditCustomerQuery(app, user));
  const balances = q.data?.balances ?? [];
  return (
    <Section flush={!balances.length} title={t("nav.pages.credit")} action={balances.length > 0 && <Link to="/credit/$app/$customer" params={{ app, customer: user }} className={moreLink}>{t("credit.statement")}</Link>}>
      <Read query={q} empty={!balances.length && t("credit.none")}>
        <Facts align="end" items={balances.map((b) => [b.currency, <span key={b.currency} className="font-medium tabular-nums">{figure(b.available, b.currency, i18n.resolvedLanguage)}</span>])} />
      </Read>
    </Section>
  );
}

function Subscriptions({ app, user }: Of) {
  const { t } = useTranslation();
  const q = useQuery(latestSubscriptionsQuery(app, user));
  const list = q.data ?? [];
  return (
    <Section flush title={t("nav.pages.subscriptions")}>
      <Read query={q} empty={!list.length && t("embedded.noSubscriptions")}>
        <List>
          {list.map((s) => (
            <ListItem key={s.id}>
              <Link to="/subscriptions/$subscription" params={{ subscription: s.id }} className="min-w-0 truncate rounded-sm font-medium outline-ring hover:text-brand-ink focus-visible:outline-2">
                {s.plan}
              </Link>
              <State group="subscriptions.statuses" state={s.status} />
            </ListItem>
          ))}
        </List>
      </Read>
    </Section>
  );
}

// Read is a small card's content once it was read, or why it was not.
function Read({ query, empty, children }: { query: UseQueryResult; empty: ReactNode; children: ReactNode }) {
  if (query.error) return <ErrorAlert error={query.error} className="m-4 w-auto" />;
  if (query.isPending) return <List loading />;
  return empty ? <List empty={empty} /> : children;
}
