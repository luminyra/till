type Filter = Record<string, string | number | undefined>;

// qk names every query the console caches; each key starts with its own
// first segment and holds one shape of data.
export const qk = {
  config: () => ["config"] as const,
  wardCallback: () => ["ward-callback"] as const,
  me: (session: string) => ["me", session] as const,
  overview: (filter: Filter) => ["overview", filter] as const,
  recent: (filter: Filter) => ["recent", filter] as const,
  subscriptionSample: (app: string) => ["subscription-sample", app] as const,
  payments: (filter: Filter) => ["payments", filter] as const,
  payment: (id: string) => ["payment", id] as const,
  latestPayments: (app: string, customer: string) => ["latest-payments", app, customer] as const,
  latestSubscriptions: (app: string, customer: string) => ["latest-subscriptions", app, customer] as const,
  credit: (filter: Filter) => ["credit", filter] as const,
  creditCustomer: (app: string, customer: string) => ["credit-customer", app, customer] as const,
  creditEntries: (app: string, customer: string, currency: string) => ["credit-entries", app, customer, currency] as const,
  subscriptions: (filter: Filter) => ["subscriptions", filter] as const,
  subscription: (id: string) => ["subscription", id] as const,
  disputes: (filter: Filter) => ["disputes", filter] as const,
  reconciliations: () => ["reconciliations"] as const,
  reconciliation: (day: string) => ["reconciliation", day] as const,
  ledgerAccounts: () => ["ledger-accounts"] as const,
  ledgerEntries: (account: string) => ["ledger-entries", account] as const,
  providers: () => ["providers"] as const,
  providerVersions: (provider: string) => ["provider-versions", provider] as const,
  apps: () => ["apps"] as const,
  appSettings: (app: string) => ["app-settings", app] as const,
  priceChecks: (app: string) => ["price-checks", app] as const,
  audit: (filter: Filter) => ["audit", filter] as const,
};
