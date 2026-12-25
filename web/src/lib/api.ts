import { shareLook } from "@luminyra/console/lib/look";
import { serverURL } from "@luminyra/console/lib/server";
import { SessionOver, type WardProvider } from "@luminyra/console/lib/ward";
import type { Connection } from "@luminyra/console/embed";

import { i18n } from "./text";
import { ward } from "./ward";

// ApiError is a refusal of till's: its HTTP status, its code, such as
// TILL_NOT_REFUNDABLE, and what the console says of it; detail is till's own
// words, in English.
export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    message: string,
    readonly detail = "",
    // field is the setting at fault, by its name in the API.
    readonly field = "",
  ) {
    super(message);
  }
}

// ConsoleConfig is config.json, beside index.html: the ward to sign in at,
// the console's app there, and where till's admin API is. A server is
// resolved against the console's own address, so "/" is its own origin, as
// behind one reverse proxy.
export interface ConsoleConfig extends WardProvider {
  server: string;
}

let settings: ConsoleConfig = { issuer: "", client_id: "", server: "" };
let bearer = ward.bearer;

// settled is the configuration in force.
export const settled = () => settings;

// connect takes the place of config.json and of signing in at ward, in a page
// that this console is embedded in.
export function connect(to: Connection) {
  settings = { ...to.ward, server: to.server };
  bearer = to.bearer;
}

export async function config(): Promise<ConsoleConfig> {
  const res = await fetch(new URL("config.json", document.baseURI), { cache: "no-store" });
  // A host that answers every path with index.html, as single-page hosts
  // and the dev server do, has no config.json either.
  const json = res.headers.get("content-type")?.includes("json") ?? false;
  if (!res.ok && res.status !== 404) throw new ApiError(res.status, "", res.statusText);
  const cfg: Partial<ConsoleConfig & { look_domain: string }> = res.ok && json ? await res.json() : {};
  shareLook(cfg.look_domain);
  if (!cfg.issuer || !cfg.client_id || !cfg.server) throw new Error(i18n.t("login.unconfigured"));
  settings = { issuer: cfg.issuer, client_id: cfg.client_id, server: serverURL(cfg.server, window.location.href).href };
  return settings;
}

export type Query = Record<string, string | number | undefined>;

// request calls till's admin API as the signed-in operator.
async function request<T>(method: string, path: string, { body, query }: { body?: unknown; query?: Query } = {}): Promise<T> {
  let token: string;
  try {
    token = await bearer();
  } catch (e) {
    throw e instanceof SessionOver ? new ApiError(401, "", e.message) : e;
  }
  const url = new URL(path.replace(/^\//, ""), settings.server);
  for (const [k, v] of Object.entries(query ?? {})) if (v !== undefined && v !== "") url.searchParams.set(k, String(v));
  const headers: Record<string, string> = { Authorization: `Bearer ${token}` };
  if (body !== undefined) headers["Content-Type"] = "application/json";
  const res = await reach(url, { method, headers, credentials: "omit", body: body === undefined ? undefined : JSON.stringify(body) });
  const text = await res.text();
  if (!res.ok) throw refusal(res.status, text || res.statusText);
  return (text ? JSON.parse(text) : undefined) as T;
}

// reach fetches from till. Browsers say only that they failed to, each in
// words of its own; the console says it in its language. The error has no
// status, as whether till got the request is not known.
async function reach(url: URL, init: RequestInit): Promise<Response> {
  try {
    return await fetch(url, init);
  } catch (e) {
    throw new Error(i18n.t("errors.unreachable"), { cause: e });
  }
}

// refusal reads the body of an error, {code, message}. The console words it in
// its language, by the code or else by the status, and keeps till's words,
// which are in English and may tell more.
function refusal(status: number, text: string): ApiError {
  let code = "";
  let detail = text.trim() || String(status);
  let field = "";
  try {
    const v = JSON.parse(text) as { code?: unknown; message?: unknown; field?: unknown };
    field = String(v?.field ?? "");
    code = String(v?.code ?? "");
    detail = String(v?.message ?? detail);
  } catch {
    // Not till's own answer, such as a proxy's.
  }
  const known = code && i18n.exists(`errors.${code}`) ? `errors.${code}` : i18n.language?.startsWith("zh") ? (status >= 500 ? "errors.server" : status === 429 ? "errors.busy" : "errors.request") : "";
  return new ApiError(status, code, known ? i18n.t(known as "errors.TILL_INTERNAL") : detail, detail, field);
}

export const api = {
  get: <T>(path: string, query?: Query) => request<T>("GET", path, { query }),
  post: <T>(path: string, body: unknown = {}) => request<T>("POST", path, { body }),
  put: <T>(path: string, body: unknown) => request<T>("PUT", path, { body }),
  del: <T>(path: string) => request<T>("DELETE", path),
};

export const enc = encodeURIComponent;

// me is who signed in, and what they may do.
export const me = () => api.get<Me>("/v1/me");

// --- shapes of till's admin API ---
// Amounts are whole numbers in the currency's smallest unit, and times
// RFC 3339; a time that is not there is left out.

export type Role = "viewer" | "admin";

export interface Me {
  id: string;
  name: string;
  role: Role;
  // settings says that they may change the providers, the apps and what the apps
  // sell, which the role does not tell.
  settings?: boolean;
  apps: string[];
  currencies: string[];
  // The providers that take no real money: sandboxes and fakes. A till older
  // than this console does not say.
  test_providers?: string[];
}

export interface Overview {
  from: string;
  to: string;
  totals: Total[];
  days: DayTotal[];
  attention: { open_disputes: number; pending_refunds: number; past_due: number; disputes_due?: number; closures?: number; refunds_due?: number };
  // refusals are the providers that refuse till's key, and closures the first
  // of the deleted customers who may still be charged.
  refusals?: Refusal[];
  closures?: { app: string; customer: string; since: string }[];
  // refunds_due are the first of the payments that a second subscription
  // charged, with what is left to refund.
  refunds_due?: { payment_id: string; app: string; customer: string; amount: number; currency: string; succeed_time: string }[];
  reconciliation?: { day: string; status: string; problems: number };
}

// Refusal is a provider that refuses till's key, and what waits for another.
export interface Refusal {
  provider: ProviderName;
  since: string;
  payments: number;
  refunds: number;
  subscriptions: number;
}

export interface Total {
  currency: string;
  provider: string;
  payments: number;
  amount: number;
  fees: number;
  refunds: number;
  refunded: number;
}

export interface DayTotal {
  day: string;
  currency: string;
  payments: number;
  amount: number;
  refunded: number;
}

// secondSubscription is the metadata with which till marks a payment that a
// second subscription at Stripe charged.
export const secondSubscription = "till_second_subscription";

export interface Payment {
  id: string;
  app: string;
  customer_id: string;
  purpose: string;
  provider: string;
  flow: string;
  status: string;
  amount: number;
  currency: string;
  amount_refunded: number;
  fee: number;
  disputed: boolean;
  description?: string;
  reference?: string;
  pack?: string;
  credit?: number;
  credit_currency?: string;
  provider_id?: string;
  charge_id?: string;
  checkout_session_id?: string;
  failure_code?: string;
  failure_message?: string;
  create_time: string;
  update_time: string;
  succeed_time?: string;
}

export interface Refund {
  id: string;
  payment_id: string;
  amount: number;
  currency: string;
  status: string;
  category?: string;
  failure_reason?: string;
  provider_id?: string;
  external: boolean;
  create_time: string;
  update_time: string;
}

export interface Dispute {
  id: string;
  app: string;
  payment_id: string;
  amount: number;
  currency: string;
  reason: string;
  status: string;
  open: boolean;
  due_time?: string;
  create_time: string;
  check_time: string;
}

export interface Transfer {
  id: string;
  debit: string;
  credit: string;
  amount: number;
  currency: string;
  code: string;
  state: string;
  created_at: string;
}

// Moment is one step of a payment's timeline.
export interface Moment {
  time: string;
  kind: string;
  object?: string;
  amount?: number;
  currency?: string;
  operator?: string;
  reason?: string;
  external?: boolean;
}

export interface PaymentDetail {
  payment: Payment;
  metadata: Record<string, string>;
  refundable: number;
  refunds: Refund[];
  disputes: Dispute[];
  transfers: Transfer[];
  timeline: Moment[];
}

export interface CreditAccount {
  app: string;
  customer_id: string;
  currency: string;
  balance: number;
  available: number;
  held: number;
  create_time: string;
}

export interface Lot {
  id: string;
  kind: string;
  amount: number;
  remaining: number;
  expire_time?: string;
  create_time: string;
}

export interface CreditBalance {
  currency: string;
  balance: number;
  available: number;
  held: number;
  granted: number;
  purchased: number;
  lots: Lot[];
}

export interface CreditCustomer {
  app: string;
  customer_id: string;
  balances: CreditBalance[];
}

export interface CreditEntry {
  seq: number;
  kind: string;
  amount: number;
  balance: number;
  reference: string;
  description?: string;
  create_time: string;
}

export interface Subscription {
  id: string;
  app: string;
  customer_id: string;
  plan: string;
  flow: string;
  status: string;
  reference?: string;
  cancel_at_period_end: boolean;
  stripe_subscription_id?: string;
  stripe_customer_id?: string;
  current_period_start?: string;
  current_period_end?: string;
  trial_end?: string;
  cancel_time?: string;
  create_time: string;
}

export interface Invoice {
  id: string;
  payment_id?: string;
  stripe_invoice_id: string;
  amount_due: number;
  amount_paid: number;
  currency: string;
  status: string;
  attempt_count: number;
  next_attempt_time?: string;
  create_time: string;
  pay_time?: string;
}

export interface SubscriptionDetail {
  subscription: Subscription;
  metadata: Record<string, string>;
  invoices: Invoice[];
}

export interface ReconciledDay {
  day: string;
  status?: string;
  transactions: number;
  matched: number;
  posted: number;
  problems: Problem[];
  run_time?: string;
  running: boolean;
  error?: string;
}

export interface Problem {
  kind: string;
  object: string;
  detail: string;
  payment?: string;
}

export interface LedgerAccount {
  id: string;
  currency: string;
  normal: string;
  balance: number;
  held: number;
  create_time: string;
}

export interface CreditTotal {
  currency: string;
  accounts: number;
  balance: number;
  held: number;
}

export interface LedgerEntry {
  seq: number;
  transfer: string;
  code: string;
  side: string;
  debit: string;
  credit: string;
  change: number;
  balance: number;
  payment_id?: string;
  note?: string;
  create_time: string;
}

export interface AuditEvent {
  id: string;
  time: string;
  app?: string;
  operator_id: string;
  operator_name: string;
  action: string;
  resource_type: string;
  resource_id: string;
  outcome: string;
  reason?: string;
  request_id?: string;
  client_ip?: string;
  details: Record<string, unknown>;
}

// --- what operators set up ---

export type ProviderName = "stripe" | "alipay" | "wechatpay" | "appstore";

// Open is how much goes on that a change of the settings concerns.
export interface Open {
  payments: number;
  refunds: number;
  subscriptions: number;
}

export interface Provider {
  provider: ProviderName;
  set_up: boolean;
  enabled: boolean;
  revision: number;
  version: number;
  account?: { id: string; name: string; live: boolean; simulated: boolean; used: boolean };
  settings: Record<string, string>;
  // secrets are what may be shown of each secret, such as how it ends.
  secrets: Record<string, string>;
  problem?: "sealed" | "invalid" | "unreadable";
  refused?: Refusal;
  in_use?: number;
  update_time?: string;
  updated_by?: string;
  callback_url: string;
  callback_path: string;
  names: { name: string; secret: boolean }[];
  open?: Open;
}

export interface ProviderVersion {
  version: number;
  settings: Record<string, string>;
  secrets: Record<string, string>;
  create_time: string;
  created_by: string;
}

export interface AppRow {
  id: string;
  enabled: boolean;
  keys: number;
  plans: number;
  packs: number;
  webhook: boolean;
  problem?: string;
}

// AppChoices are what an app is saved with, all at once.
export interface AppChoices {
  providers: ProviderName[];
  top_up_currencies: string[];
  top_up_min: number;
  top_up_max: number;
  bundle_id: string;
  apple_id: number;
  subscription_group: string;
  webhook_enabled: boolean;
  webhook_url: string;
  webhook_types: string[];
}

export interface AppKey {
  id: string;
  name: string;
  hint: string;
  create_time: string;
  created_by: string;
}

export interface PlanPrice {
  version: number;
  stripe_price: string;
  amount: number;
  currency: string;
  interval: string;
  interval_count: number;
  app_store_products: string[];
  create_time: string;
  created_by: string;
  subscriptions: number;
}

interface Offer {
  id: string;
  name: string;
  user_selectable: boolean;
  on_sale: boolean;
  revision: number;
}

// The first price of a plan or a pack is the one in force.
export interface Plan extends Offer {
  trial_days: number;
  prices: PlanPrice[];
}

export interface PackPrice {
  version: number;
  amount: number;
  currency: string;
  credit: number;
  credit_currency: string;
  app_store_products: string[];
  create_time: string;
  created_by: string;
}

export interface Pack extends Offer {
  prices: PackPrice[];
}

export interface AppSettings extends AppChoices {
  id: string;
  enabled: boolean;
  revision: number;
  ward_key_hint: string;
  webhook_secret_hint: string;
  webhook_old_until?: string;
  problem?: string;
  keys: AppKey[];
  plans: Plan[];
  packs: Pack[];
  create_time: string;
  update_time: string;
  open?: Open;
}

// PriceCheck is what Stripe says of the price of a plan now.
export interface PriceCheck {
  plan: string;
  stripe_price: string;
  state: "ok" | "missing" | "archived" | "differs" | "unknown";
  amount: number;
  currency: string;
  interval: string;
  interval_count: number;
}

export const providerPath = (p: string, rest = "") => `/v1/providers/${enc(p)}${rest}`;
export const appPath = (app: string, rest = "") => `/v1/apps/${enc(app)}${rest}`;
