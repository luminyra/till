import type { ServerResponse } from "node:http";
import type { Connect, Plugin } from "vite";

import type { AuditEvent, CreditAccount, CreditCustomer, CreditEntry, Dispute, Invoice, LedgerAccount, LedgerEntry, Me, Overview, Payment, PaymentDetail, ReconciledDay, Subscription } from "../src/lib/api.ts";
import { settingsAnswer } from "./settings.ts";

// mock answers as till's admin API does, with made-up data, for looking at
// the console without a till or a ward. Changes are accepted and forgotten.
// The cookie "look" shows the console's other states: empty, error, slow,
// denied, viewer, who may only read, or old, a till that names no test_providers.

const at = (days: number, hours = 0) => new Date(Date.now() - (days * 24 + hours) * 3_600_000).toISOString();
const date = (days: number) => at(days).slice(0, 10);

// ward's word on its apps: the first has an icon, and that of the second
// cannot be had.
const shop = "01a2a202-8d43-7a49-bd6d-8588e016ad4d";
const notes = "01a2a202-8d51-76f5-a2d8-edf9261bb394";
const wardApps = (url: URL) => ({ apps: [{ app_id: shop, name: "山隅书店" }, { app_id: notes, name: "Fieldnotes" }].filter((a) => url.searchParams.getAll("app_id").includes(a.app_id)).map((a) => ({ ...a, icon_url: `${url.origin}/oauth2/apps/${a.app_id}/icon/look/128.png` })) });
const wardIcon = '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><rect width="64" height="64" fill="#0f766e"/><path d="M12 20l18 5v24l-18-5zM52 20l-18 5v24l18-5z" fill="#fff"/></svg>';

const me: Me = { id: "usr_linxia", name: "林夏", role: "admin", settings: true, apps: [shop, notes], currencies: ["USD", "JPY", "KRW", "UGX", "CNY", "PTS"], test_providers: ["alipay", "stripe", "wechatpay"] };

const payment = (n: number, currency: string, amount: number, status: string, rest: Partial<Payment> = {}): Payment => ({
  id: `pay_01kd4x7m${String(n).padStart(4, "0")}q8r2v5w9z3`, app: n % 3 === 2 ? notes : shop, customer_id: `customer-${1040 + n * 7}`, purpose: "order", provider: "stripe", flow: "payment_intent", status, amount, currency,
  amount_refunded: 0, fee: status === "succeeded" ? Math.round(amount * 0.03) : 0, disputed: false, create_time: at(n * 0.7, 1), update_time: at(n * 0.7), ...(status === "succeeded" ? { succeed_time: at(n * 0.7) } : {}), ...rest,
});
const payments: Payment[] = [
  payment(1, "USD", 4890, "succeeded", { description: "The Winter Catalogue, hardcover", reference: "order-88213", provider_id: "pi_3QmockA1", charge_id: "ch_3QmockA1", amount_refunded: 1200, disputed: true }),
  payment(2, "JPY", 128000, "succeeded", { purpose: "top_up", pack: "ポイント 1000", credit: 1000, credit_currency: "PTS" }),
  payment(3, "KRW", 45000, "processing", { description: "겨울 도록" }),
  payment(4, "UGX", 7500000, "succeeded", { description: "Annual membership" }),
  payment(5, "CNY", 23800, "succeeded", { description: "山隅书店年度会员", provider: "wechatpay", flow: "wechat_native", amount_refunded: 23800 }),
  payment(6, "USD", 1500, "requires_action", { description: "Notebook" }),
  payment(7, "CNY", 9900, "canceled", { provider: "alipay", flow: "alipay_page", failure_code: "expired", failure_message: "The customer did not pay in time" }),
  payment(8, "USD", 1999, "succeeded", { purpose: "subscription", description: "Studio, monthly" }),
];

// Some hundred older payments, the same at every start, so that counts and
// shares have something to count.
let seed = 11;
const random = () => ((seed = (seed * 16807) % 2147483647) - 1) / 2147483646;
const pick = <T>(xs: [T, number][]): T => {
  let n = random() * xs.reduce((s, [, w]) => s + w, 0);
  return xs.find(([, w]) => (n -= w) <= 0)?.[0] ?? xs[0][0];
};
const declines: [string, string][] = [["insufficient_funds", "Your card has insufficient funds."], ["card_declined", "Your card was declined."], ["generic_decline", "Your card was declined."], ["expired_card", "Your card has expired."], ["authentication_required", "Your card was declined. This transaction requires authentication."], ["incorrect_cvc", "Your card's security code is incorrect."], ["issuer_not_available", "The card issuer could not be reached, so the payment could not be authorized."]];
for (let i = 0; i < 460; i++) {
  const n = 9 + i;
  const [currency, provider, flow, unit] = pick<[string, string, string, number]>([[["USD", "stripe", "payment_intent", 1999], 34], [["USD", "stripe", "checkout", 4590], 14], [["JPY", "stripe", "payment_intent", 3200], 12], [["KRW", "stripe", "payment_intent", 18500], 4], [["CNY", "wechatpay", "wechat_native", 6800], 20], [["CNY", "alipay", "alipay_page", 12800], 16]]);
  const amount = unit * pick([[1, 6], [2, 3], [3, 1]]);
  const days = 0.15 + (i / 460) * 89 + random() * 0.15;
  const time = { create_time: at(days, 0.05), update_time: at(days) };
  const how = pick<string>([["ok", 84], ["declined", provider === "stripe" ? 9 : 0], ["expired", provider === "stripe" ? 1 : 7], ["canceled", 2], ["open", i < 14 ? 40 : 0]]);
  const rest: Partial<Payment> = { app: n % 4 === 3 ? notes : shop, provider, flow, reference: `order-${88200 - i}`, ...time };
  if (how === "ok") payments.push(payment(n, currency, amount, "succeeded", { ...rest, succeed_time: at(days), amount_refunded: random() < 0.05 ? pick([[amount, 3], [Math.floor(amount / 2), 1]]) : 0, disputed: provider === "stripe" && random() < 0.012 }));
  else if (how === "declined") { const [failure_code, failure_message] = pick(declines.map((d, k) => [d, 7 - k])); payments.push(payment(n, currency, amount, random() < 0.7 ? "requires_payment" : "canceled", { ...rest, failure_code, failure_message })); }
  else if (how === "expired") payments.push(payment(n, currency, amount, "canceled", { ...rest, failure_code: "expired", failure_message: "The customer did not pay in time" }));
  else payments.push(payment(n, currency, amount, how === "canceled" ? "canceled" : pick([["processing", 1], ["requires_action", 1]]), rest));
}
payments.sort((a, b) => b.create_time.localeCompare(a.create_time));
const first = payments.find((p) => p.reference === "order-88213")!;
// twice is a payment that a second subscription charged.
const twice: Payment = payment(777, "USD", 1999, "succeeded", { purpose: "subscription", description: "Studio", customer_id: "customer-1054", reference: "sub_01kd4x7m0002", provider_id: "pi_3QmockTwice", charge_id: "ch_3QmockTwice", create_time: at(0.7), update_time: at(0.7), succeed_time: at(0.7) });
const dispute = (n: number, status: string, open: boolean): Dispute => ({ id: `dp_1Qmock${n}`, app: shop, payment_id: first.id, amount: 4890, currency: "USD", reason: n % 2 ? "product_not_received" : "fraudulent", status, open, ...(open ? { due_time: at(-6) } : {}), create_time: at(3 * n), check_time: at(0.1) });
const disputes = [dispute(1, "needs_response", true), dispute(2, "under_review", true), dispute(3, "won", false)];
const detail = (p: Payment): PaymentDetail => ({
  payment: p,
  metadata: p === twice ? { till_second_subscription: "sub_1QmockSecond" } : p.reference ? { campaign: "winter-2026" } : {},
  refundable: p.status === "succeeded" ? p.amount - p.amount_refunded : 0,
  refunds: p.amount_refunded ? [{ id: "ref_01kd4x7m0001a", payment_id: p.id, amount: p.amount_refunded, currency: p.currency, status: "pending", category: "requested_by_customer", provider_id: "re_3QmockA1", external: false, create_time: at(0.4), update_time: at(0.4) }] : [],
  disputes: p.disputed ? disputes.slice(0, 1) : [],
  transfers: p.status === "succeeded" ? [{ id: "t1", debit: `stripe:${p.currency}`, credit: `sales:${p.app}:${p.currency}`, amount: p.amount, currency: p.currency, code: "sale", state: "posted", created_at: p.succeed_time! }, { id: "t2", debit: `fees:stripe:${p.currency}`, credit: `stripe:${p.currency}`, amount: p.fee, currency: p.currency, code: "fee", state: "posted", created_at: p.succeed_time! }] : [],
  timeline: [
    { time: p.create_time, kind: "created", amount: p.amount, currency: p.currency },
    ...(p.succeed_time ? [{ time: p.succeed_time, kind: "succeeded", object: p.charge_id }] : []),
    ...(p.amount_refunded ? [{ time: at(0.4), kind: "refund_requested", object: "ref_01kd4x7m0001a", amount: p.amount_refunded, currency: p.currency, operator: "林夏", reason: "One of two copies came damaged." }] : []),
    ...(p.disputed ? [{ time: at(0.2), kind: "disputed", object: "dp_1Qmock1", amount: p.amount, currency: p.currency, reason: "product_not_received" }] : []),
  ],
});

const subscription = (n: number, plan: string, status: string, rest: Partial<Subscription> = {}): Subscription => ({ id: `sub_01kd4x7m${String(n).padStart(4, "0")}`, app: shop, customer_id: `customer-${1040 + n * 7}`, plan, flow: "checkout", status, cancel_at_period_end: false, stripe_subscription_id: `sub_1Qmock${n}`, stripe_customer_id: `cus_mock${n}`, current_period_start: at(20), current_period_end: at(-10), create_time: at(50 * n), ...rest });
const subscriptions = [subscription(1, "studio-monthly", "past_due"), subscription(2, "studio-yearly", "active", { cancel_at_period_end: true }), subscription(3, "reader-monthly", "trialing", { trial_end: at(-4) }), subscription(4, "reader-monthly", "canceled", { cancel_time: at(12) })];
const invoices: Invoice[] = [
  { id: "inv_1", stripe_invoice_id: "in_1Qmock2", amount_due: 1999, amount_paid: 0, currency: "USD", status: "open", attempt_count: 2, next_attempt_time: at(-2), create_time: at(1) },
  { id: "inv_0", payment_id: payments.find((p) => p.purpose === "subscription")!.id, stripe_invoice_id: "in_1Qmock1", amount_due: 1999, amount_paid: 1999, currency: "USD", status: "paid", attempt_count: 1, create_time: at(31), pay_time: at(31) },
];

const credit: CreditAccount[] = [
  { app: shop, customer_id: "customer-1054", currency: "PTS", balance: 1350, available: 1300, held: 50, create_time: at(120) },
  { app: shop, customer_id: "customer-1054", currency: "JPY", balance: 12800, available: 12800, held: 0, create_time: at(80) },
  { app: notes, customer_id: "org/lakeside-research-library", currency: "USD", balance: 250000, available: 250000, held: 0, create_time: at(33) },
];
const customer: CreditCustomer = {
  app: shop, customer_id: "customer-1054",
  balances: [
    { currency: "PTS", balance: 1350, available: 1300, held: 50, granted: 350, purchased: 1000, lots: [{ id: "l1", kind: "grant", amount: 500, remaining: 350, expire_time: at(-40), create_time: at(20) }, { id: "l2", kind: "purchased", amount: 1000, remaining: 1000, create_time: at(1.4) }] },
    { currency: "JPY", balance: 12800, available: 12800, held: 0, granted: 0, purchased: 12800, lots: [{ id: "l3", kind: "purchased", amount: 12800, remaining: 12800, create_time: at(80) }] },
  ],
};
const entries: CreditEntry[] = [
  { seq: 3, kind: "top_up", amount: 1000, balance: 1350, reference: payments.find((p) => p.pack)!.id, create_time: at(1.4) },
  { seq: 2, kind: "spend", amount: -150, balance: 350, reference: "order-88190", description: "Reading room, two hours", create_time: at(4) },
  { seq: 1, kind: "grant", amount: 500, balance: 500, reference: "", description: "Sorry for the late parcel", create_time: at(20) },
];

const day = (n: number, rest: Partial<ReconciledDay> = {}): ReconciledDay => ({ day: date(n), status: "ok", transactions: 40 + n * 3, matched: 40 + n * 3, posted: 0, problems: [], run_time: at(n - 1, 3), running: false, ...rest });
const days: ReconciledDay[] = [
  day(1, { status: "problems", matched: 40, posted: 1, problems: [{ kind: "amount_mismatch", object: "ch_3QmockA1", detail: "till has 48.90 USD, Stripe 47.90 USD", payment: first.id }, { kind: "unknown_charge", object: "ch_3QmockZZ", detail: "A charge of 12.00 USD that no payment is known for" }] }),
  day(2), day(3, { running: true }), ...Array.from({ length: 26 }, (_, i) => day(i + 4, i === 9 ? { status: "problems", matched: 78, problems: [{ kind: "fee_mismatch", object: "ch_3QmockB7", detail: "till has a fee of 0.59 USD, Stripe 0.61 USD" }] } : {})),
];
const accounts: LedgerAccount[] = [["stripe", "USD", 18240055], ["fees:stripe", "USD", 541200], [`sales:${shop}`, "USD", 19320100], ["stripe", "JPY", 3128000], [`sales:${shop}`, "JPY", 3128000], ["stripe", "KRW", 945000], ["stripe", "UGX", 7500000], ["wechatpay", "CNY", 238000]].map(([id, currency, balance]) => ({ id: `${id}:${currency}`, currency: String(currency), normal: String(id).startsWith("sales") ? "credit" : "debit", balance: Number(balance), held: 0, create_time: at(200) }));
const ledger: LedgerEntry[] = [
  { seq: 2, transfer: "t2", code: "fee", side: "credit", debit: "fees:stripe:USD", credit: "stripe:USD", change: -147, balance: 18240055, payment_id: first.id, create_time: at(0.7) },
  { seq: 1, transfer: "t1", code: "sale", side: "debit", debit: "stripe:USD", credit: `sales:${shop}:USD`, change: 4890, balance: 18240202, payment_id: first.id, note: "order-88213", create_time: at(0.7) },
];
const audit: AuditEvent[] = [
  { id: "a1", time: at(0.4), app: shop, operator_id: "usr_linxia", operator_name: "林夏", action: "payment.refund", resource_type: "payment", resource_id: first.id, outcome: "success", reason: "One of two copies came damaged.", request_id: "req_1", client_ip: "203.0.113.8", details: { amount: 1200, currency: "USD" } },
  { id: "a2", time: at(20), app: shop, operator_id: "usr_linxia", operator_name: "林夏", action: "credit.grant", resource_type: "credit", resource_id: `${shop}/customer-1054/PTS`, outcome: "success", reason: "Sorry for the late parcel", details: { amount: 500, currency: "PTS" } },
  { id: "a3", time: at(21), operator_id: "usr_tomas", operator_name: "", action: "reconciliation.run", resource_type: "reconciliation", resource_id: date(1), outcome: "failed", details: { error: "stripe: 503" } },
];

function overview(span: number, app: string): Overview {
  const from = date(span - 1);
  const paid = payments.filter((p) => p.succeed_time && p.succeed_time.slice(0, 10) >= from && (!app || p.app === app));
  const totals = new Map<string, Overview["totals"][number]>();
  const range = new Map<string, Overview["days"][number]>();
  for (const p of paid) {
    const t = totals.get(`${p.currency} ${p.provider}`) ?? { currency: p.currency, provider: p.provider, payments: 0, amount: 0, fees: 0, refunds: 0, refunded: 0 };
    totals.set(`${p.currency} ${p.provider}`, { ...t, payments: t.payments + 1, amount: t.amount + p.amount, fees: t.fees + p.fee, refunds: t.refunds + (p.amount_refunded ? 1 : 0), refunded: t.refunded + p.amount_refunded });
    const day = p.succeed_time!.slice(0, 10);
    const d = range.get(`${day} ${p.currency}`) ?? { day, currency: p.currency, payments: 0, amount: 0, refunded: 0 };
    range.set(`${day} ${p.currency}`, { ...d, payments: d.payments + 1, amount: d.amount + p.amount, refunded: d.refunded + p.amount_refunded });
  }
  return {
    from, to: date(0),
    totals: [...totals.values()].sort((x, y) => x.currency.localeCompare(y.currency) || x.provider.localeCompare(y.provider)),
    days: [...range.values()].sort((x, y) => x.day.localeCompare(y.day)),
    attention: app === notes ? { open_disputes: 0, pending_refunds: 0, past_due: 0 } : { open_disputes: 2, pending_refunds: 3, past_due: 1, disputes_due: 1, closures: 1, refunds_due: 2 },
    refusals: [{ provider: "wechatpay", since: at(1.2), payments: 3, refunds: 1, subscriptions: 0 }],
    refunds_due: app === notes ? [] : [{ payment_id: twice.id, app: shop, customer: twice.customer_id, amount: twice.amount, currency: "USD", succeed_time: at(0.7) }],
    closures: app === notes ? [] : [{ app: shop, customer: "customer-1031", since: at(0.3) }],
    reconciliation: { day: days[0].day, status: days[0].status!, problems: days[0].problems.length },
  };
}

function search(q: URLSearchParams) {
  const size = Number(q.get("page_size") ?? 50), skip = Number(q.get("page_token") ?? 0), text = q.get("q") ?? "";
  const from = q.get("from") ?? "", to = q.get("to") ?? "";
  const found = payments.filter((p) => ["app", "customer_id", "currency", "status", "provider", "disputed"].every((k) => !q.get(k) || String(p[k as keyof Payment]) === q.get(k)) && (!text || [p.id, p.customer_id, p.reference, p.provider_id].includes(text)) && (!from || Date.parse(p.create_time) >= Date.parse(from)) && (!to || Date.parse(p.create_time) < Date.parse(to)));
  return { payments: found.slice(skip, skip + size), next_page_token: found.length > skip + size ? String(skip + size) : "" };
}

function answer(method: string, url: URL): unknown {
  const p = decodeURIComponent(url.pathname).replace(/^\/v1/, "");
  const q = url.searchParams;
  const matches = (x: object) => [...q].every(([k, v]) => k.startsWith("page_") || !(k in x) || String((x as Record<string, unknown>)[k]) === v);
  const set = settingsAnswer(method, p, shop, notes);
  if (set !== undefined) return set;
  if (method !== "GET") return {};
  if (p === "/overview") return overview(Number(q.get("days") ?? 30), q.get("app") ?? "");
  if (p === "/payments") return search(q);
  if (p.startsWith("/payments/")) { const x = [...payments, twice].find((x) => p.endsWith(x.id)); return x && detail(x); }
  if (p === "/subscriptions") return { subscriptions: subscriptions.filter(matches) };
  if (p.startsWith("/subscriptions/")) { const x = subscriptions.find((x) => p.endsWith(x.id)); return x && { subscription: x, metadata: { seats: "3" }, invoices }; }
  if (p === "/credit") return { accounts: credit.filter(matches) };
  if (p === "/credit/customer") return customer;
  if (p === "/credit/entries") return { entries };
  if (p === "/disputes") return { disputes: disputes.filter((d) => q.get("state") !== "open" || d.open) };
  if (p === "/reconciliations") return { days };
  if (p.startsWith("/reconciliations/")) return days.find((d) => p.endsWith(d.day)) ?? { day: p.slice(17), transactions: 0, matched: 0, posted: 0, problems: [], running: false };
  if (p === "/ledger/accounts") return { accounts, credit: [{ currency: "PTS", accounts: 214, balance: 88210, held: 50 }, { currency: "JPY", accounts: 12, balance: 128000, held: 0 }] };
  if (p === "/ledger/entries") return { entries: ledger };
  if (p === "/audit") return { events: audit.filter(matches) };
  return undefined;
}

// empty is what a till that has just started answers.
function empty(v: object): object {
  if ("attention" in v) return { ...v, totals: [], days: [], attention: { open_disputes: 0, pending_refunds: 0, past_due: 0 }, refusals: [], closures: [], refunds_due: [], reconciliation: undefined };
  return Object.fromEntries(Object.entries(v).map(([k, x]) => [k, Array.isArray(x) ? [] : x]));
}

const b64 = (v: object) => Buffer.from(JSON.stringify(v)).toString("base64url");

const json = (res: ServerResponse, v: unknown, status = 200) => {
  res.statusCode = status;
  res.setHeader("Content-Type", "application/json");
  res.end(JSON.stringify(v));
};

// api is till's admin API alone. A state other than the usual is in the
// address, as /look-error/v1/payments. bridge's preview has it too.
export const api: Connect.NextHandleFunction = (req, res, next) => {
  const url = new URL(req.url ?? "/", "http://look");
  const [, state, rest] = /^(?:\/look-(\w+))?(\/v1\/.*)$/.exec(url.pathname) ?? [];
  if (!rest) return next();
  url.pathname = rest;
  if (state === "denied") return json(res, { code: "TILL_ROLE_REQUIRED", message: "no role in the console" }, 403);
  if (rest === "/v1/me") return json(res, state === "viewer" ? { ...me, role: "viewer", settings: false } : state === "old" ? { ...me, test_providers: undefined } : me);
  if (state === "slow") return;
  if (state === "error") return json(res, { code: "TILL_INTERNAL", message: "internal error" }, 500);
  const found = answer(req.method ?? "GET", url);
  if (found === undefined) return json(res, { code: "TILL_NOT_FOUND", message: "not found" }, 404);
  json(res, state === "empty" ? empty(found as object) : found);
};

export function mock(): Plugin {
  const handle: Connect.NextHandleFunction = async (req, res, next) => {
    const url = new URL(req.url ?? "/", `http://${req.headers.host}`);
    // The API's requests carry no cookies: the state goes in their address.
    const picked = /(?:^|; )look=(\w+)/.exec(req.headers.cookie ?? "")?.[1];
    if (url.pathname === "/oauth2/apps") return json(res, wardApps(url));
    if (url.pathname.startsWith(`/oauth2/apps/${shop}/icon/`)) return void res.writeHead(200, { "Content-Type": "image/svg+xml" }).end(wardIcon);
    if (url.pathname.startsWith("/oauth2/apps/")) return void res.writeHead(404).end();
    if (url.pathname === "/config.json") return json(res, { issuer: url.origin, client_id: "look", server: picked ? `/look-${picked}/` : "/" });
    // A ward that lets everyone in at once: the nonce comes back in the code.
    const at = (p: string) => `${url.origin}/oauth2/${p}`;
    if (url.pathname === "/.well-known/openid-configuration") return json(res, { issuer: url.origin, authorization_endpoint: at("authorize"), token_endpoint: at("token"), end_session_endpoint: at("logout") });
    if (url.pathname === "/oauth2/token") {
      let form = "";
      for await (const chunk of req) form += chunk;
      const nonce = Buffer.from(new URLSearchParams(form).get("code") ?? "", "base64url").toString();
      return json(res, { access_token: "look", token_type: "Bearer", expires_in: 86_400, id_token: `${b64({ alg: "none" })}.${b64({ iss: url.origin, aud: "look", nonce, sub: "look", exp: Math.floor(Date.now() / 1000) + 86_400 })}.` });
    }
    if (url.pathname.startsWith("/oauth2/")) {
      const to = new URL(url.searchParams.get("redirect_uri") ?? "/", url.origin);
      if (url.searchParams.has("nonce")) to.searchParams.set("code", Buffer.from(url.searchParams.get("nonce")!).toString("base64url"));
      to.searchParams.set("state", url.searchParams.get("state") ?? "");
      return void res.writeHead(302, { Location: to.href }).end();
    }
    api(req, res, next);
  };
  return {
    name: "till-mock",
    configureServer: (server) => void server.middlewares.use(handle),
    configurePreviewServer: (server) => void server.middlewares.use(handle),
  };
}
