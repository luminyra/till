import assert from "node:assert/strict";
import { test } from "node:test";

import type { Provider } from "./api.ts";
import { dirty, draftOf, fieldsOf, isSecret, mistakes, providerNames, rolls, saveOf } from "./provider-form.ts";

const fresh: Provider = { provider: "stripe", set_up: false, enabled: false, revision: 0, version: 0, settings: {}, secrets: {}, callback_url: "", callback_path: "/stripe/webhook", names: [] };
const saved: Provider = { ...fresh, set_up: true, enabled: false, revision: 4, version: 2, settings: { api_version: "v1" }, secrets: { secret_key: "••••1234", webhook_secret: "••••abcd" } };

test("a provider that is not set up needs its secrets", () => {
  const d = draftOf("stripe", fresh);
  assert.deepEqual(mistakes("stripe", d, fresh), { secret_key: "required", webhook_secret: "required" });
  d.secrets = { secret_key: " sk_test_1 ", webhook_secret: "whsec_1" };
  assert.deepEqual(mistakes("stripe", d, fresh), {});
  assert.deepEqual(saveOf("stripe", d, fresh), { revision: 0, enabled: true, settings: {}, secrets: { secret_key: "sk_test_1", webhook_secret: "whsec_1" }, keep: [], overlap_hours: 0 });
});

test("what is not typed again stays, and is never sent", () => {
  const d = draftOf("stripe", saved);
  assert.equal(dirty("stripe", d, saved), false);
  d.values.api_version = "v2";
  assert.equal(dirty("stripe", d, saved), true);
  assert.deepEqual(saveOf("stripe", d, saved), { revision: 4, enabled: false, settings: { api_version: "v2" }, secrets: {}, keep: ["secret_key", "webhook_secret"], overlap_hours: 0 });
});

test("a new signing secret says how long the one before is taken", () => {
  const d = draftOf("stripe", saved);
  d.secrets.webhook_secret = "whsec_2";
  assert.equal(rolls("stripe", d, saved), true);
  assert.equal(saveOf("stripe", d, saved).overlap_hours, 24);
  assert.deepEqual(saveOf("stripe", d, saved).keep, ["secret_key"]);
  assert.equal(rolls("stripe", { ...d }, fresh), false);
});

test("to another server, the secrets are asked for again", () => {
  const d = draftOf("stripe", saved);
  d.values.base_url = "https://elsewhere.example";
  assert.deepEqual(mistakes("stripe", d, saved), { secret_key: "again", webhook_secret: "again" });
  assert.deepEqual(saveOf("stripe", d, saved).keep, []);
  assert.equal(saveOf("stripe", d, saved).overlap_hours, 0);
});

test("every provider has a form with a secret", () => {
  for (const p of providerNames) assert.ok(fieldsOf(p).some((f) => isSecret(f) && f.required), p);
});
