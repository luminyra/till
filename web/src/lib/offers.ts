import type { AppChoices, AppSettings, Pack, Plan } from "./api.ts";

// choicesOf are what an app is saved with: all of them, with those that change.
export function choicesOf(a: AppSettings, change: Partial<AppChoices & { enabled: boolean }> = {}) {
  const { providers, top_up_currencies, top_up_min, top_up_max, bundle_id, apple_id, subscription_group, webhook_enabled, webhook_url, webhook_types } = a;
  return { revision: a.revision, enabled: a.enabled, providers, top_up_currencies, top_up_min, top_up_max, bundle_id, apple_id, subscription_group, webhook_enabled, webhook_url, webhook_types, ...change };
}

// planBody and packBody are what a plan and a pack are saved with, as they are.
export const planBody = (p: Plan) => ({ revision: p.revision, name: p.name, user_selectable: p.user_selectable, on_sale: p.on_sale, trial_days: p.trial_days, stripe_price: p.prices[0].stripe_price, app_store_products: p.prices[0].app_store_products });
export const packBody = (p: Pack) => ({ revision: p.revision, name: p.name, user_selectable: p.user_selectable, on_sale: p.on_sale, amount: p.prices[0].amount, currency: p.prices[0].currency, credit: p.prices[0].credit, credit_currency: p.prices[0].credit_currency, app_store_products: p.prices[0].app_store_products });

// reprices says that what is typed is another price than the one in force, so
// that who bought before keeps theirs.
export const reprices = <T extends object>(before: T | undefined, after: T, keys: (keyof T)[]) => !!before && keys.some((k) => JSON.stringify(before[k]) !== JSON.stringify(after[k]));

// subscribed counts the subscriptions of a plan over all its prices. Versions
// with the same price at Stripe have the same subscriptions.
export const subscribed = (p: Plan) => [...new Map(p.prices.map((x) => [x.stripe_price, x.subscriptions])).values()].reduce((n, x) => n + x, 0);

// dashboard is where Stripe shows a price.
export const dashboard = (price: string, live: boolean) => `https://dashboard.stripe.com/${live ? "" : "test/"}prices/${encodeURIComponent(price)}`;

// eventGroups are the prefixes of the events that a webhook may take.
export const eventGroups = ["payment.*", "refund.*", "subscription.*", "invoice.*"];
