import type { AppRow, AppSettings, Provider, ProviderVersion } from "../src/lib/api.ts";

// What operators set up, made up: a till in simulation, with one plan whose
// price changed, one pack off sale and an app that is turned off.

const at = (days: number) => new Date(Date.now() - days * 86_400_000).toISOString();

const absent = (provider: Provider["provider"], callback: string): Provider => ({ provider, set_up: false, enabled: false, revision: 0, version: 0, settings: {}, secrets: {}, callback_url: `https://pay.example.com${callback}`, callback_path: callback, names: [] });

export const providers: Provider[] = [
  { ...absent("stripe", "/stripe/webhook"), set_up: true, enabled: true, revision: 5, version: 3, account: { id: "acct_1QmockShanyu", name: "山隅书店", live: false, simulated: true, used: true }, settings: { base_url: "http://stripe-fake:12111", api_version: "2026-11-17.clover", webhook_secret_old_until: at(-0.5) }, secrets: { secret_key: "••••4f2a", webhook_secret: "••••9kQz", webhook_secret_old: "••••m3Xw" }, update_time: at(0.4), updated_by: "林夏", open: { payments: 14, refunds: 1, subscriptions: 6 } },
  { ...absent("alipay", "/alipay/notify"), set_up: true, enabled: false, revision: 2, version: 1, account: { id: "2021000000000001", name: "", live: false, simulated: true, used: false }, settings: { app_id: "2021000000000001", gateway: "http://china-fake:12112/alipay/gateway.do", public_key: "-----BEGIN PUBLIC KEY-----\nMIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8A\n-----END PUBLIC KEY-----", flows: "alipay_page, alipay_wap" }, secrets: { private_key: "••••" }, update_time: at(12), updated_by: "import", problem: "unreadable", in_use: 1, open: { payments: 0, refunds: 0, subscriptions: 0 } },
  { ...absent("wechatpay", "/wechatpay/notify"), set_up: true, enabled: true, revision: 1, version: 1, account: { id: "1900000001", name: "", live: false, simulated: true, used: true }, settings: { mch_id: "1900000001", app_id: "wx0000000000000001", merchant_serial: "5157F09EFDC096DE", public_key_id: "PUB_KEY_ID_0119000000", public_key: "-----BEGIN PUBLIC KEY-----", base_url: "http://china-fake:12112/wechatpay" }, secrets: { private_key: "••••", apiv3_key: "••••CDEF" }, refused: { provider: "wechatpay", since: at(1.2), payments: 3, refunds: 1, subscriptions: 0 }, update_time: at(12), updated_by: "import", open: { payments: 3, refunds: 1, subscriptions: 0 } },
  absent("appstore", "/appstore/notify"),
];

export const versions: ProviderVersion[] = [
  { version: 3, settings: { base_url: "http://stripe-fake:12111", api_version: "2026-11-17.clover" }, secrets: { secret_key: "••••4f2a", webhook_secret: "••••9kQz" }, create_time: at(0.4), created_by: "林夏" },
  { version: 2, settings: { base_url: "http://stripe-fake:12111", api_version: "2026-11-17.clover" }, secrets: { secret_key: "••••4f2a", webhook_secret: "••••m3Xw" }, create_time: at(3), created_by: "林夏" },
  { version: 1, settings: { base_url: "http://stripe-fake:12111" }, secrets: { secret_key: "••••7b1c", webhook_secret: "••••m3Xw" }, create_time: at(12), created_by: "import" },
];

const price = (version: number, stripe_price: string, amount: number, currency: string, days: number, subscriptions: number, products: string[] = []) => ({ version, stripe_price, amount, currency, interval: "month", interval_count: 1, app_store_products: products, create_time: at(days), created_by: "林夏", subscriptions });

export function appSettings(id: string, on: boolean): AppSettings {
  return {
    id, enabled: on, revision: 7, providers: on ? [] : ["stripe"], top_up_currencies: ["USD", "JPY"], top_up_min: 500, top_up_max: 50000, bundle_id: on ? "com.example.shanyu" : "", apple_id: on ? 1234567890 : 0, subscription_group: on ? "20990001" : "",
    webhook_enabled: on, webhook_url: on ? "https://shop.example.com/hooks/till" : "", webhook_types: on ? ["payment.*", "refund.*"] : [], ward_key_hint: on ? "••••x81d" : "", webhook_secret_hint: on ? "••••Tn0=" : "", webhook_old_until: on ? at(-0.8) : undefined,
    keys: on ? [{ id: "k1", name: "shop-api", hint: "••••Q7ZP", create_time: at(40), created_by: "import" }, { id: "k2", name: "worker", hint: "••••L2MA", create_time: at(2), created_by: "林夏" }] : [],
    plans: on
      ? [
          { id: "studio-monthly", name: "Studio", trial_days: 14, user_selectable: true, on_sale: true, revision: 3, prices: [price(2, "price_1QstudioNew", 2499, "USD", 5, 2, ["studio.month"]), price(1, "price_1QstudioOld", 1999, "USD", 90, 3, ["studio.month"])] },
          { id: "team-monthly", name: "团队版", trial_days: 0, user_selectable: false, on_sale: true, revision: 1, prices: [price(1, "price_1Qteam", 9900, "USD", 90, 1)] },
          { id: "reader", name: "", trial_days: 0, user_selectable: true, on_sale: false, revision: 2, prices: [price(1, "", 0, "", 60, 0, ["reader.month"])] },
        ]
      : [],
    packs: on
      ? [
          { id: "points-100", name: "100 points", user_selectable: true, on_sale: true, revision: 2, prices: [{ version: 2, amount: 1290, currency: "USD", credit: 100, credit_currency: "PTS", app_store_products: ["points.100"], create_time: at(5), created_by: "林夏" }, { version: 1, amount: 990, currency: "USD", credit: 100, credit_currency: "PTS", app_store_products: ["points.100"], create_time: at(90), created_by: "import" }] },
          { id: "points-1000", name: "ポイント 1000", user_selectable: true, on_sale: false, revision: 2, prices: [{ version: 1, amount: 128000, currency: "JPY", credit: 1000, credit_currency: "PTS", app_store_products: [], create_time: at(90), created_by: "import" }] },
        ]
      : [],
    create_time: at(90), update_time: at(0.4), open: { payments: on ? 14 : 3, refunds: 1, subscriptions: on ? 6 : 0 },
  };
}

export const rows = (shop: string, notes: string): AppRow[] => [
  { id: shop, enabled: true, keys: 2, plans: 2, packs: 1, webhook: true },
  { id: notes, enabled: false, keys: 0, plans: 0, packs: 0, webhook: false },
];

export const prices = [
  { plan: "studio-monthly", stripe_price: "price_1QstudioNew", state: "ok", amount: 2499, currency: "USD", interval: "month", interval_count: 1 },
  { plan: "team-monthly", stripe_price: "price_1Qteam", state: "differs", amount: 10900, currency: "USD", interval: "month", interval_count: 1 },
];

// settingsAnswer answers the part of the API about settings.
export function settingsAnswer(method: string, path: string, shop: string, notes: string): unknown {
  if (method === "POST" && path.endsWith("/keys")) return { key: {}, secret: "till_sk_7Q2M4XK9ZP3R8T5V6W1Y0A2B3C" };
  if (method === "POST" && path.endsWith("/webhook-secret")) return { secret: "whsec_c2VjcmV0LW9mLXRoZS1sb29rLW9ubHk=" };
  if (method !== "GET") return undefined;
  if (path === "/providers") return { providers };
  if (path.endsWith("/versions")) return { versions };
  if (path === "/apps") return { apps: rows(shop, notes) };
  if (path.endsWith("/prices")) return { prices };
  if (path.startsWith("/apps/")) return appSettings(path.slice(6), path.slice(6) === shop);
  return undefined;
}
