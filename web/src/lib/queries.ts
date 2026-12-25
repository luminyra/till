import type { Cursor } from "@luminyra/console/data-table/data-table";
import { infiniteQueryOptions, queryOptions, useInfiniteQuery } from "@tanstack/react-query";

import { api, appPath, type AppRow, type AppSettings, type AuditEvent, type CreditAccount, type CreditCustomer, type CreditEntry, type CreditTotal, type Dispute, enc, type LedgerAccount, type LedgerEntry, type Overview, type Payment, type PaymentDetail, type PriceCheck, type Provider, providerPath, type ProviderVersion, type Query, type ReconciledDay, type Subscription, type SubscriptionDetail } from "@/lib/api";
import { qk } from "@/lib/query-keys";

// How many rows a page of a table has, which is one page of the API.
export const pageSize = 25;

// A day's reconciliation runs in the background: the console asks again
// while one does.
const whileRunning = 2_000;

// till's lists come in pages, each with the token of the next.
function pages<T>(key: readonly unknown[], path: string, name: string, query?: Query, interval?: (items: T[]) => number | false) {
  return infiniteQueryOptions({
    queryKey: key,
    queryFn: async ({ pageParam }) => {
      const r = await api.get<Record<string, unknown>>(path, { ...query, page_size: pageSize, page_token: pageParam });
      return { items: (r[name] ?? []) as T[], next: String(r.next_page_token ?? "") };
    },
    initialPageParam: "",
    getNextPageParam: (last) => last.next || undefined,
    refetchInterval: interval && ((q) => interval(q.state.data?.pages.flatMap((p) => p.items) ?? [])),
  });
}

// usePages reads such a list as a table's cursor.
export function usePages<T>(options: ReturnType<typeof pages<T>>): { cursor: Cursor<T>; error: Error | null; loading: boolean } {
  const q = useInfiniteQuery(options);
  return {
    cursor: { pages: q.data?.pages.map((p) => p.items) ?? [], hasMore: q.hasNextPage, loading: q.isFetching, load: () => q.fetchNextPage() },
    error: q.error,
    loading: q.isPending,
  };
}

export const overviewQuery = (filter: { days: number; app?: string }) => queryOptions({ queryKey: qk.overview(filter), queryFn: () => api.get<Overview>("/v1/overview", filter), placeholderData: (last) => last });

// till counts neither payments that failed nor subscriptions by status: the
// console counts the newest itself, sampled at most, and says so.
const sampled = 1_000;

async function sample<T>(path: string, name: string, query: Query): Promise<{ items: T[]; more: boolean }> {
  const items: T[] = [];
  for (let page_token = ""; ; ) {
    const r = await api.get<Record<string, unknown>>(path, { ...query, page_size: 200, page_token });
    items.push(...((r[name] ?? []) as T[]));
    page_token = String(r.next_page_token ?? "");
    if (!page_token || items.length >= sampled) return { items, more: !!page_token };
  }
}

export const recentQuery = (filter: { from?: string; app?: string }) =>
  queryOptions({ queryKey: qk.recent(filter), queryFn: () => sample<Payment>("/v1/payments", "payments", filter).then(({ items, more }) => ({ payments: items, more })), staleTime: 60_000 });
export const subscriptionSampleQuery = (app = "") => queryOptions({ queryKey: qk.subscriptionSample(app), queryFn: () => sample<Subscription>("/v1/subscriptions", "subscriptions", { app }), staleTime: 60_000 });

export const paymentsQuery = (filter: Record<string, string | undefined>) => pages<Payment>(qk.payments(filter), "/v1/payments", "payments", filter);
export const paymentQuery = (id: string) => queryOptions({ queryKey: qk.payment(id), queryFn: () => api.get<PaymentDetail>(`/v1/payments/${enc(id)}`) });

// The newest of one customer's, for a glance at them.
const few = 5;
export const latestPaymentsQuery = (app: string, customer: string) =>
  queryOptions({ queryKey: qk.latestPayments(app, customer), queryFn: () => api.get<{ payments?: Payment[] }>("/v1/payments", { app, customer_id: customer, page_size: few }).then((r) => r.payments ?? []) });
// till finds subscriptions by any of their names, the customer's among them.
export const latestSubscriptionsQuery = (app: string, customer: string) =>
  queryOptions({
    queryKey: qk.latestSubscriptions(app, customer),
    queryFn: () => api.get<{ subscriptions?: Subscription[] }>("/v1/subscriptions", { app, q: customer, page_size: few }).then((r) => (r.subscriptions ?? []).filter((s) => s.customer_id === customer)),
  });

export const creditQuery = (filter: Record<string, string | undefined>) => pages<CreditAccount>(qk.credit(filter), "/v1/credit", "accounts", filter);
export const creditCustomerQuery = (app: string, customer: string) => queryOptions({ queryKey: qk.creditCustomer(app, customer), queryFn: () => api.get<CreditCustomer>("/v1/credit/customer", { app, customer_id: customer }) });
export const creditEntriesQuery = (app: string, customer: string, currency: string) => pages<CreditEntry>(qk.creditEntries(app, customer, currency), "/v1/credit/entries", "entries", { app, customer_id: customer, currency });

export const subscriptionsQuery = (filter: Record<string, string | undefined>) => pages<Subscription>(qk.subscriptions(filter), "/v1/subscriptions", "subscriptions", filter);
export const subscriptionQuery = (id: string) => queryOptions({ queryKey: qk.subscription(id), queryFn: () => api.get<SubscriptionDetail>(`/v1/subscriptions/${enc(id)}`) });

export const disputesQuery = (filter: Record<string, string | undefined>) => pages<Dispute>(qk.disputes(filter), "/v1/disputes", "disputes", filter);

export const reconciliationsQuery = pages<ReconciledDay>(qk.reconciliations(), "/v1/reconciliations", "days", undefined, (days) => (days.some((d) => d.running) ? whileRunning : false));
export const reconciliationQuery = (day: string) =>
  queryOptions({ queryKey: qk.reconciliation(day), queryFn: () => api.get<ReconciledDay>(`/v1/reconciliations/${enc(day)}`), refetchInterval: (q) => (q.state.data?.running ? whileRunning : false) });

export const ledgerAccountsQuery = queryOptions({ queryKey: qk.ledgerAccounts(), queryFn: () => api.get<{ accounts: LedgerAccount[]; credit: CreditTotal[] }>("/v1/ledger/accounts") });
export const ledgerEntriesQuery = (account: string) => pages<LedgerEntry>(qk.ledgerEntries(account), "/v1/ledger/entries", "entries", { account });

export const auditQuery = (filter: Record<string, string | undefined>) => pages<AuditEvent>(qk.audit(filter), "/v1/audit", "events", filter);

export const providersQuery = queryOptions({ queryKey: qk.providers(), queryFn: () => api.get<{ providers: Provider[] }>("/v1/providers").then((r) => r.providers) });
export const providerVersionsQuery = (provider: string) => queryOptions({ queryKey: qk.providerVersions(provider), queryFn: () => api.get<{ versions: ProviderVersion[] }>(providerPath(provider, "/versions")).then((r) => r.versions) });
export const appsQuery = queryOptions({ queryKey: qk.apps(), queryFn: () => api.get<{ apps: AppRow[] }>("/v1/apps").then((r) => r.apps) });
export const appSettingsQuery = (app: string) => queryOptions({ queryKey: qk.appSettings(app), queryFn: () => api.get<AppSettings>(appPath(app)) });
// Stripe is asked only when an operator wants to know.
export const priceChecksQuery = (app: string) => queryOptions({ queryKey: qk.priceChecks(app), queryFn: () => api.get<{ prices: PriceCheck[] }>(appPath(app, "/prices")).then((r) => r.prices), enabled: false, retry: false, gcTime: 0 });
