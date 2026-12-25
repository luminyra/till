import assert from "node:assert/strict";
import { test } from "node:test";

import type { AppSettings, Pack, Plan } from "./api.ts";
import { choicesOf, packBody, reprices, subscribed } from "./offers.ts";

const app = { id: "shop", enabled: true, revision: 3, providers: [], top_up_currencies: ["USD"], top_up_min: 100, top_up_max: 0, bundle_id: "", apple_id: 0, subscription_group: "", webhook_enabled: false, webhook_url: "", webhook_types: [], ward_key_hint: "••••1234", keys: [], plans: [], packs: [] } as unknown as AppSettings;

test("an app is saved whole, of the revision that was read, without what till keeps", () => {
  const body = choicesOf(app, { enabled: false });
  assert.equal(body.revision, 3);
  assert.equal(body.enabled, false);
  assert.deepEqual(body.top_up_currencies, ["USD"]);
  assert.ok(!("ward_key_hint" in body) && !("id" in body));
});

test("a pack says when its price is another", () => {
  const pack: Pack = { id: "p", name: "P", user_selectable: true, on_sale: true, revision: 1, prices: [{ version: 2, amount: 990, currency: "USD", credit: 100, credit_currency: "PTS", app_store_products: [], create_time: "", created_by: "" }] };
  const now = packBody(pack);
  const keys = ["amount", "currency", "credit", "credit_currency", "app_store_products"] as const;
  assert.equal(reprices(now, { ...now, name: "Other" }, [...keys]), false);
  assert.equal(reprices(now, { ...now, amount: 1290 }, [...keys]), true);
  assert.equal(reprices(undefined, now, [...keys]), false);
});

test("a plan's subscriptions are those of all its prices, each price once", () => {
  const price = (stripe_price: string, subscriptions: number) => ({ stripe_price, subscriptions });
  const plan = { prices: [price("price_3", 2), price("price_2", 0), price("price_1", 3), price("price_3", 2)] } as unknown as Plan;
  assert.equal(subscribed(plan), 5);
});
