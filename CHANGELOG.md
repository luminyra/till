# Changelog

All notable changes to this project are documented in this file. The format
is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this
project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).
The `api`, `event` and `sdk` modules keep their own changelogs.

## [Unreleased]

## [0.23.0, sdk/go 0.4.0, sdk/typescript 0.2.0, sdk/swift 0.2.0, sdk/kotlin 0.3.0] - 2027-01-01

Released as `v0.23.0`, `sdk/go/v0.4.0`, `sdk/typescript/v0.2.0`, `sdk/swift/v0.2.0` and `sdk/kotlin/v0.3.0`.

The migration `0003_prepaid.sql` adds columns to `subscriptions` and `invoices`, and `0004_simulated.sql` the tables `simulated_trades` and `simulated_refunds`. Update every replica before giving a plan a price of its own: one of a version before asks Stripe about its subscriptions.

### Added

- Prepaid subscriptions, paid period by period with Alipay or WeChat Pay and without Stripe. A plan may have a price of its own in CNY, set with `amount`, `currency`, `interval` and `interval_count` in `PUT /v1/apps/{app}/plans/{id}` of the admin API or in an imported configuration. `CreateSubscription` takes the flows of Alipay and WeChat Pay for it, and `PaySubscription` pays the next period, pays the first in another way or changes the plan. See [Prepaid subscriptions](README.md#prepaid-subscriptions).
- Simulated payments: with `simulated` in the settings of Alipay or WeChat Pay, no merchant's account is needed, and customers pay on a page of till's under `/simulated/`, where no money moves. See [Simulated payments](README.md#simulated-payments). A gateway in front of till has to pass the path on.
- `http.public_url` may be an `http` address of the computer itself, for simulated payments. Real providers still need an https one.
- sdk/typescript: `paymentAction` takes an https `codeUrl`, which a simulated WeChat Pay has.
- The event `subscription.expiring`, and the job `till.periods`, which sends it and ends the subscriptions whose time is over.
- The admin API says which subscriptions are `prepaid`, their `open_payment_id`, and the periods of invoices.
- sdk/go: `Events.SubscriptionExpiring`, and the new fields of `admin.PlanSettings`, `Subscription` and `Invoice`.
- sdk/typescript, sdk/swift, sdk/kotlin: `paySubscription`, and the new fields of plans and subscriptions.

### Changed

- A till with Alipay or WeChat Pay and no Stripe answers `TILL_NOT_FOUND` for a subscription it does not have, where it was `TILL_UNSUPPORTED`.

## [0.22.0, sdk/go 0.3.0] - 2027-01-01

Released as `v0.22.0` and `sdk/go/v0.3.0`.

The migration `0002_rules.sql` adds the tables `payment_rules` and `reconcile_schedule`. Update every replica before setting rules in the console: one of a version before still follows its configuration file.

### Added

- The currencies that payments may be made in, the time of the daily reconciliation and the days it takes can be set in the console, with `GET` and `PUT /v1/rules` of the admin API and a role of `admin.settings_roles`. They hold for the till as a whole, within about a second and without a restart. What is not set follows `payments.currencies`, `reconciliation.at` and `reconciliation.days` as before.
- sdk/go: `admin.Client.Rules` and `UpdateRules` read and change them.
- A currency cannot be taken off while a plan or pack on sale, the top-ups of an app or a provider that is on needs it. Taken off, it is so for new payments alone.

### Changed

- The job `till.reconcile` looks every minute whether the daily reconciliation is due, and runs each date once, on one replica. Its tick metrics count every look; `till.reconciliations` counts the days as before. A till that was down at the time now runs the reconciliation when it is back the same day, where it waited for the next day before.

## [0.21.0, sdk/go 0.2.0] - 2027-01-01

Released as `v0.21.0` and `sdk/go/v0.2.0`.

### Added

- The admin API's `POST /v1/apps/{app}/webhook-secret` takes the `revision` of the app in its query, and refuses with `TILL_SETTINGS_CHANGED` once the app has another. A console that asks again after a lost answer no longer stops the secret still in use. Without `revision` it works as before.
- The overview of the admin API counts the subscriptions that are `unpaid` apart. `past_due` still counts both.
- sdk/go: `admin.Attention.Unpaid` has that count. It is 0 with a till that does not say.

## [sdk/typescript 0.1.1] - 2026-12-31

Released as `sdk/typescript/v0.1.1`.

### Added

- clients: The TypeScript client is on npm: `npm install @luminyra/till`.

## [0.20.0] - 2026-12-31

Released as `v0.20.0`.

### Changed

- `ChangeSubscription` to a plan that costs more, or with another billing period, charges the difference at once and makes the change when it is paid. Until then the subscription keeps its plan and has a `client_secret` to pay with, for up to 23 hours. The change was made before, and charged with the next invoice. Stripe refuses it for payment methods without pending updates, such as SEPA Direct Debit.
- `ChangeSubscription` to a plan that costs no more, for as long a period, credits what it saves of a paid period to the customer's balance at Stripe at once, with an invoice of 0. The next invoice uses it, also that of a change back, and it stays when the subscription is canceled. It waited for the subscription's next invoice before.
- A customer gets the trial of a plan once in an app, whichever plan and provider it was with. A backend gives another with `trial_days`.
- A refund made in a provider's console, or by Apple, takes back what is left of the credit that the payment bought, and writes off only what was spent. It took nothing before unless all of it was there, and could take credit of other payments.

### Fixed

- A Checkout Session that another integration of the Stripe account made no longer counts for a payment or subscription of till's because of its `client_reference_id`. till knows its own by their metadata.
- The payment of a Stripe invoice and a refund made in Stripe's dashboard are recorded under keys that no request can use, so a payment with the `idempotency_key` `stripe:<invoice>` no longer keeps an invoice's from being recorded.

### Dependencies

- Requires `tick v0.4.2`.

## [sdk/kotlin 0.2.0] - 2026-12-31

Released as `sdk/kotlin/v0.2.0`.

### Added

- clients: The Kotlin client is a Kotlin Multiplatform library for the JVM, Android and iOS.

### Changed

- clients: **Breaking** in Kotlin: `httpClient` is a Ktor `HttpClient` instead of an `OkHttpClient`, network failures are `kotlinx.io.IOException` (still `java.io.IOException` on the JVM and Android), and Android needs API 26.
- clients: In Kotlin, `PaymentAction.Redirect` keeps the address exactly as the provider sent it.

## [0.19.0] - 2026-12-31

Released as `v0.19.0`.

### Dependencies

- Require `dove v0.7.0`, `pier/api v0.1.2`, `pier/sdk v0.3.0`, `ward/sdk v0.15.0`.

### Added

- An app that ward deleted without till hearing of it is turned off, and what was paid is kept too, once ward left it out of its answers for a day of hourly checks. Nothing is removed while ward does not answer, or when most apps are missing.

### Changed

- clients: A request takes at most 30 seconds, in Swift 30 seconds without data, plus the wait of a long poll. TypeScript waited without a limit; set `timeoutMs` for another one.

### Fixed

- clients: A response with an enum value newer than the client no longer fails in Swift or loses the value in Kotlin. Swift has `.unknown(String)`, so a `switch` needs a `default`. Kotlin enums are value classes with the same constants, whose `name` is what the server sent: `entries` and `valueOf` are gone, and a `when` needs an `else`.
- clients: Kotlin refuses an enrollment key with a service prefix, such as `berth_enroll_`, as TypeScript and Swift do.

## [sdk 0.10.0] - 2026-12-31

Released as `sdk/v0.10.0`.

### Added

- sdk: `sdk/admin` calls till's operator API from a trusted backend: finance and settings.
- sdk: `WaitPayment` polls a payment until it is settled, for five minutes unless the context has a deadline.

## [0.18.0] - 2026-12-30

Released as `v0.18.0`.

### Changed

- Use official payment sandboxes for checkout testing and remove the deployable fake payment service. Keep provider fixtures for tests.
- Validate a single JSON payload for admin and Ward requests and use shared operator display names.

## [0.17.1, api 0.7.1, sdk 0.9.1] - 2026-12-29

Released as `v0.17.1`, `api/v0.7.1`, `sdk/v0.9.1`.

### Dependencies

- [`till`](https://github.com/luminyra/till/compare/v0.17.0...v0.17.1) updates its Go module dependencies, including `moor v0.4.2`, `moor/nats v0.3.1`, `obs/otelcask v0.1.6`, `trans v0.8.1`.
- [`api`](https://github.com/luminyra/till/compare/api/v0.7.0...api/v0.7.1) updates its Go module dependencies, including `trans/rest v0.7.1`.
- [`sdk`](https://github.com/luminyra/till/compare/sdk/v0.9.0...sdk/v0.9.1) updates its Go module dependencies, including `resil v0.8.1`.

## [0.17.0] - 2026-12-29

Released as `v0.17.0`.

### Added

- The admin listener supports the shared Deck operations to list and enable Ward apps and set their Ward read keys under `/v1/admin/apps`. Existing `/v1/apps` endpoints and permissions are unchanged.

## [0.16.0] - 2026-12-28

Released as `v0.16.0`.

### Added

- **When ward deletes an app, till stops charging its customers**: it turns the app off, deletes the keys of its backends and closes every customer, as when ward deletes them. Payments, refunds, invoices and the ledger are kept, and only an app that was never used is deleted. It hears of it over NATS with `ward.events`, or by a webhook of ward's configuration, and needs a ward that sends `app.deleted`. There is nothing to configure and no database change; apps deleted before are not found by it.

### Fixed

- Concurrent requests for the same refund now return the same refund ID even when it takes all that was left. A request waiting for the payment lock could previously fail with `TILL_NOT_REFUNDABLE`.

### Changed

- The standalone `web/` directory has been removed. Use the [till management pages in Deck](https://github.com/luminyra/deck/tree/main/modules/till).

## [0.15.0] - 2026-12-27

Released as `v0.15.0`.

### Changed

- Web console: the settings of an app are called App settings, and stand in the order that every console has: its status, what the service does for it, its webhook, the keys for its backends, its key at ward, and deleting it. An app is set up rather than added, as it is made at ward. till has them on a page of their own, at `/settings`; the addresses under `/apps` lead there. In deck, an app that till does not serve can be set up on the spot.
- Web console: a payment, a subscription, a customer's credit, a day, an account, an app and a provider open in a dialog over the list, each with an address of its own. The list keeps its filters and its place. What was typed there and not saved is asked about before it is lost.

## [0.14.0] - 2026-12-27

Released as `v0.14.0`.

### Upgrading an existing database

`0001_init.sql` changes in place. From 0.13.0, stop till and back up the database and `till.toml`. Run **all three SQL blocks below in order** before importing settings or starting till. The first two checksums identify intermediate builds. Only the third matches this release.

**1. Add customer closures.** Start here for 0.13.0 (checksum `ac18a2be…`).

```sql
BEGIN;

CREATE TABLE customer_closures (
  app             TEXT NOT NULL,
  customer        TEXT NOT NULL,
  deleted_at      TIMESTAMPTZ NOT NULL,
  closed_at       TIMESTAMPTZ NOT NULL,
  attempts        INTEGER NOT NULL DEFAULT 0,
  next_attempt_at TIMESTAMPTZ NOT NULL,
  last_error      TEXT NOT NULL DEFAULT '',
  review_since    TIMESTAMPTZ NULL,
  settled_at      TIMESTAMPTZ NULL,
  PRIMARY KEY (app, customer)
);
CREATE INDEX customer_closures_due ON customer_closures (next_attempt_at) WHERE settled_at IS NULL;

UPDATE cask_migrations SET checksum = 'ee825ee5b08ed8f486a49141852a5bd4b5de47ad2ca461b2918a32a88ea9ef9a' WHERE version = 1;

COMMIT;
```

**2. Add the settings tables and the column for plan changes.** Start here if you already ran step 1 or have a build of `main` with checksum `ee825ee5…`. Stop till and back up the database and `till.toml` first.

```sql
BEGIN;

CREATE TABLE apps (
  app_id     TEXT PRIMARY KEY,
  enabled    BOOLEAN NOT NULL DEFAULT true,
  settings   JSONB NOT NULL DEFAULT '{}',
  secrets    TEXT NOT NULL DEFAULT '',
  hints      JSONB NOT NULL DEFAULT '{}',
  revision   BIGINT NOT NULL DEFAULT 1,
  created_at TIMESTAMPTZ NOT NULL,
  updated_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE app_keys (
  id         TEXT PRIMARY KEY,
  app_id     TEXT NOT NULL REFERENCES apps (app_id) ON DELETE CASCADE,
  name       TEXT NOT NULL,
  digest     TEXT NOT NULL UNIQUE,
  hint       TEXT NOT NULL,
  created_at TIMESTAMPTZ NOT NULL,
  created_by TEXT NOT NULL DEFAULT ''
);
CREATE INDEX app_keys_app ON app_keys (app_id, created_at, id);

CREATE TABLE channels (
  provider   TEXT PRIMARY KEY,
  enabled    BOOLEAN NOT NULL,
  live       INTEGER NOT NULL,
  latest     INTEGER NOT NULL,
  revision   BIGINT NOT NULL DEFAULT 1,
  created_at TIMESTAMPTZ NOT NULL,
  updated_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE channel_versions (
  provider   TEXT NOT NULL REFERENCES channels (provider) ON DELETE CASCADE,
  version    INTEGER NOT NULL,
  settings   JSONB NOT NULL DEFAULT '{}',
  secrets    TEXT NOT NULL DEFAULT '',
  hints      JSONB NOT NULL DEFAULT '{}',
  created_at TIMESTAMPTZ NOT NULL,
  created_by TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (provider, version)
);

CREATE TABLE provider_accounts (
  provider  TEXT PRIMARY KEY,
  account   TEXT NOT NULL,
  live      BOOLEAN NOT NULL,
  simulated BOOLEAN NOT NULL,
  name      TEXT NOT NULL DEFAULT '',
  used      BOOLEAN NOT NULL DEFAULT false,
  bound_at  TIMESTAMPTZ NOT NULL,
  refused_since   TIMESTAMPTZ NULL,
  refused_at      TIMESTAMPTZ NULL,
  refused_version INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE plans (
  app_id          TEXT NOT NULL REFERENCES apps (app_id) ON DELETE CASCADE,
  id              TEXT NOT NULL,
  name            TEXT NOT NULL DEFAULT '',
  trial_days      INTEGER NOT NULL DEFAULT 0,
  user_selectable BOOLEAN NOT NULL DEFAULT false,
  on_sale         BOOLEAN NOT NULL DEFAULT true,
  revision        BIGINT NOT NULL DEFAULT 1,
  created_at      TIMESTAMPTZ NOT NULL,
  updated_at      TIMESTAMPTZ NOT NULL,
  PRIMARY KEY (app_id, id)
);

CREATE TABLE plan_prices (
  app_id             TEXT NOT NULL,
  plan_id            TEXT NOT NULL,
  version            INTEGER NOT NULL,
  stripe_price       TEXT NOT NULL DEFAULT '',
  amount             BIGINT NOT NULL DEFAULT 0,
  currency           TEXT NOT NULL DEFAULT '',
  bill_interval      TEXT NOT NULL DEFAULT '',
  interval_count     INTEGER NOT NULL DEFAULT 0,
  app_store_products JSONB NOT NULL DEFAULT '[]',
  created_at         TIMESTAMPTZ NOT NULL,
  created_by         TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (app_id, plan_id, version),
  FOREIGN KEY (app_id, plan_id) REFERENCES plans (app_id, id) ON DELETE CASCADE
);

CREATE TABLE packs (
  app_id          TEXT NOT NULL REFERENCES apps (app_id) ON DELETE CASCADE,
  id              TEXT NOT NULL,
  name            TEXT NOT NULL DEFAULT '',
  user_selectable BOOLEAN NOT NULL DEFAULT false,
  on_sale         BOOLEAN NOT NULL DEFAULT true,
  revision        BIGINT NOT NULL DEFAULT 1,
  created_at      TIMESTAMPTZ NOT NULL,
  updated_at      TIMESTAMPTZ NOT NULL,
  PRIMARY KEY (app_id, id)
);

CREATE TABLE pack_prices (
  app_id             TEXT NOT NULL,
  pack_id            TEXT NOT NULL,
  version            INTEGER NOT NULL,
  amount             BIGINT NOT NULL CHECK (amount > 0),
  currency           TEXT NOT NULL,
  credit             BIGINT NOT NULL CHECK (credit > 0),
  credit_currency    TEXT NOT NULL,
  app_store_products JSONB NOT NULL DEFAULT '[]',
  created_at         TIMESTAMPTZ NOT NULL,
  created_by         TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (app_id, pack_id, version),
  FOREIGN KEY (app_id, pack_id) REFERENCES packs (app_id, id) ON DELETE CASCADE
);

CREATE TABLE settings_revision (
  id       BOOLEAN PRIMARY KEY DEFAULT true CHECK (id),
  revision BIGINT NOT NULL
);
INSERT INTO settings_revision (revision) VALUES (1);

ALTER TABLE subscription_changes ADD COLUMN applied_at TIMESTAMPTZ NULL;

UPDATE cask_migrations SET checksum = 'b7c3363d751a9a42352c9083af47936de91656d18e5c6d7f848b7638220c83d6' WHERE version = 1;

COMMIT;
```

**3. Add the index and set the release checksum.** Start here if you already ran step 2 or have a build of `main` with checksum `b7c3363d…`. Stop till and back up the database first.

```sql
BEGIN;

CREATE INDEX IF NOT EXISTS payments_second ON payments (succeeded_at, id) WHERE metadata ? 'till_second_subscription';
ANALYZE payments;

UPDATE cask_migrations SET checksum = 'a87a10688125501aab46487acf6eb5a453c54537704812147223be7dca42ea74' WHERE version = 1;

COMMIT;
```

**After step 3**, move the providers and apps into the database if they are still in the file. **till no longer takes `[[apps]]`, `[stripe]`, `[alipay]`, `[wechatpay]`, `[appstore]`, `ward.secret_keys` and `webhooks.allow_private_networks`.**

1. Keep the old file as `old.toml`. In the new `till.toml`, leave those settings out, and set `secrets.key` or `secrets.key_file` with what `till keygen` prints, `http.public_url`, and, for fakes or internal webhooks, `channels.allow_networks`.
2. `till import old.toml -config till.toml` asks the providers whose accounts the keys are of, and says what it would move. The providers, also fakes, have to be up. Run it again with `-yes`. It moves all or nothing, once.
3. Start till. Backends keep their `till_sk_` keys.
4. In ward, add the role `till.settings` to the console's app, and give it to those who may change the settings.

**Going back.** To undo step 3 alone, stop till and restore checksum `b7c3363d751a9a42352c9083af47936de91656d18e5c6d7f848b7638220c83d6`. The index may stay. To go back across step 2, restore the database backup and the old `till.toml`.

**Going back to 0.13.0 after step 1 alone.** With till stopped, restore the backup or restore the old checksum and leave `customer_closures` in place:

```sql
UPDATE cask_migrations SET checksum = 'ac18a2bea5515290fc728e449655eb1618468c598e5abbe92835fce892272d1a' WHERE version = 1;
```

0.13.0 knows nothing of deleted customers: it sells to them again, and what `GET /closures` still listed is not ended. Subscriptions that already end with their period at Stripe do so all the same. Events go out with the old body again, so go back with their receivers. To upgrade again after leaving `customer_closures` in place, restore the step 1 checksum, continue with steps 2 and 3, and [catch up](README.md#deleted-customers) with the deletions since.

**After the upgrade**, turn on `ward.events` or `ward.webhook`, then find those whom ward deleted before with `till customer close APP`, look through the list, and close them with `-yes`: [how](README.md#deleted-customers). It takes a secret key of the app at ward that only reads, `rk_`, in the app's settings in the console.

### Added

- The console can be embedded in [deck](https://github.com/luminyra/deck), one console for all services: `web/` is a package that exports its pages, a card for deck's first page, and what till knows of one customer. By itself it works as before.
- **The payment providers, the apps, their plans and packs are set up in the console,** and kept in the database: see [Setting till up](README.md#setting-till-up). A change holds for every replica within about a second, without a restart. Provider secrets are sealed with the key of `[secrets]` and never shown again. till asks a provider whose account a key is of, and whether money moves, before it saves it. A provider stays with the account that payments are recorded at, and test accounts are never mixed with live ones. Every save is a version that can be restored.
- Another price of a plan or a pack is a new version: subscriptions keep the price they have, and what was paid for in the App Store credits what it did at the time. Plans and packs can be taken off sale. The console compares the plans with their prices at Stripe.
- The console and the log say when a provider refuses till's key, since when, and how much waits for another; after an hour the log has it as an error. The metric `till.provider.key_refused` has it in seconds, by provider.
- The console's overview shows the deleted customers who may still be charged and wait for a person, and the disputes whose evidence is due within three days, with what to do. The metrics `till.closures.review` and `till.disputes.due` count them.
- The console's overview lists each payment that a second subscription at Stripe charged, with the customer and what is left to refund, and leads to it; it goes away once it is refunded. The metric `till.refunds.due` counts them. Such a payment has the second subscription's ID as `till_second_subscription` in its metadata.
- The role `till.settings`, `admin.settings_roles`, may change these settings. It is apart from `till.admin`, which refunds and grants credit.
- `till import` moves the settings of an old configuration file into the database, `till keygen` makes a key for `[secrets]`, and `till test-data delete` empties a till that took no real money before it goes live.
- The console says on every page which providers take no real money: those with a test key, a sandbox or a fake. `GET /v1/me` of the admin API lists them as `test_providers`, and till warns of them when it starts.
- `examples/checkout`, a shop to try paying in from a browser, in front of the fakes, for people who have the operators' role in ward.
- The fakes of Stripe, of Alipay and WeChat Pay, and of the App Store keep what they know in the file of `-state`, so that a payment can still be refunded after a restart. Without it, they forget as before.
- `cmd/stripe-fake` simulates disputes and payouts, by its control API.
- The console names an app, and shows its icon, as [ward](https://github.com/luminyra/ward) does, in place of its ID. It reads them from the browser, at ward's public `/oauth2/apps`, and keeps them for a minute; while ward is out of reach, or is one without icons, and for an app that ward does not know, the ID stands there as before. The console's `Content-Security-Policy` needs ward's origin in `img-src`, beside `connect-src`; the nginx image does that by itself.
- `Events.AppID` of the SDK: a receiver that serves one app names it, and events of any other are logged and dropped.
- till stops charging the users and machines that ward deletes: see [Deleted customers](README.md#deleted-customers). Subscriptions at Stripe end with the period that was paid, without a refund, unpaid ones at once; payments that are not paid are canceled, also at Alipay and WeChat Pay; held credit is released; the ledger and the payments stay. A provider that is away is asked again until it answers. Nothing new is sold to them: requests fail with `TILL_CUSTOMER_DELETED`. Turn on `ward.events`, over NATS, or `ward.webhook`, on the internal listener; it needs a ward whose events are on their app's subject. No credit is granted to them either, also not from the console. A subscription whose period is paid keeps it, also when another invoice of the period is open.
- The event `subscription.cancellation_needed` tells of a deleted customer's subscription in the App Store, which only they can cancel.
- `till customer close APP [ID...]` finds the customers whose deletion till never heard of: it asks ward, lists what each would lose, and closes them with `-yes`. `POST /closures` on the internal listener closes one.
- `GET /closures` on the internal listener and the metric `till.closures` show what is still to be ended. One that Stripe does not have, such as with the key of another account, waits there for a person, who settles it with `till customer settle`.
- `SettleSpend`, `POST /v1/spends/{id}:settle`, ends a hold by what was used: it takes `amount` and returns the rest, and 0 returns it all. `amount` may not be left out. `CaptureSpend` still takes the whole hold for 0. Requires till/api with `SettleSpend`.

### Changed

- **Breaking:** the key of an app at ward, with which `till customer close` asks who was deleted, must only read, `rk_`, which takes ward's of 26 December 2026 or later. ward has to say that it is the app's and only reads before it is saved; while ward does not answer, till saves nothing and says that. A full key, `sk_`, is refused, an import leaves it out and says so, and one that is stored already is not used, which `till check` finds: make a read-only one at ward, enter it in the console, and revoke the old one.
- The poller looks at what a provider did not answer for in turn, so that however many payments and refunds wait for one provider, those of the others get theirs. A payment or a subscription that is given up after `payments.abandon_after` waits for a look at the provider first.
- A day is no longer reconciled as `ok` while the settings of a provider that is set up cannot be used: it has the problem `provider_unusable`, and is run again by itself for 85 days.
- `till test-data delete -yes` refuses while a till serves with the database.
- The callbacks are at `/stripe/webhook`, `/alipay/notify`, `/wechatpay/notify` and `/appstore/notify`, and can no longer be moved. Alipay and WeChat Pay are told to post there under `http.public_url`.
- Providers and webhooks at internal addresses are refused but for the networks in `channels.allow_networks`.
- `till check` asks the providers and Stripe about what is in the database. `till key` is gone: the console makes the keys of backends.
- **Breaking:** events have the body of Luminyra's other services, `{"type","timestamp","data"}` with `data.appId` and `data.userId`, on NATS and in webhooks, and names in camel case: see [event/CHANGELOG.md](event/CHANGELOG.md). Replace till and what receives its events together, once `till_events` and `till_webhooks` hold nothing that waits: what was queued before goes out with the old body.
- The SDK takes no event without `data.appId`, such as one of a till up to v0.13.0 with its other body: it fails, so that till or the broker sends it again, and says so in the log. It would have come without its customer and plan.
- Events on NATS say their `content-type`. An app whose ID has a dot, or another character that is no letter, digit, `-` or `_`, gets its events on a subject with that character as `%XX`.
- The web console is green until another color is picked, so that one sees which console it is. The crumbs stand in the top bar.
- In the web console the disputes begin with how many wait for an answer and by when, the credit with what customers hold of each currency, and an account of the ledger with its balance; the filters over a list are one line.

### Fixed

- `/metrics` answers while the database accepts connections and does not answer. It waited for the database without end, so that monitoring took till for down. After 2 seconds it leaves out `till.closures.review`, `till.disputes.due`, `till.refunds.due` and `till.provider.key_refused`, which are read from the database, and logs a warning.
- Turning an app on or adding one while ward is out of reach no longer locks out the users of every app until it is back: till keeps the keys of ward that it has. It checks tokens, app IDs and ward keys with `ward/sdk/apps` now, as lark, crate and murmur do. A user of an app that is off is in the log at info, with the app.
- till starts while NATS is down, and connects in the background. Its payment API no longer waits for NATS, and its events stay in the outbox until they are published.
- A refund or a subscription that Stripe did not answer for is looked for at Stripe before it is asked for again. Stripe forgets idempotency keys after a day, and a request sent again after that, as once a refused key was replaced, refunded or subscribed twice.
- Canceling a subscription that Stripe made, but whose answer was lost, cancels it at Stripe at once, and no longer only when a webhook tells of it. While Stripe cannot be asked, it fails with `TILL_STRIPE_UNAVAILABLE` and may be sent again.
- A subscription that Stripe has twice, as requests sent again after a day made them, charges once: the one that the customer has stays, and the other is canceled at Stripe, with an error in the log that names it. What it charged is recorded at once, for somebody to refund. Which one stays is decided once, also when webhooks and requests come at the same time, and nothing is recorded of it before the others are canceled: whatever tells of one while they cannot be fails, and is tried again. When the customer was deleted in Stripe meanwhile, the subscription ends here as it did there. Canceling the subscription cancels both, and fails with `TILL_STRIPE_UNAVAILABLE`, to be sent again, while one of them cannot be.
- That Stripe does not have a customer no longer counts as having no subscription unless till's key is of the account that the customer was made at. Otherwise canceling fails, and a deleted customer is not settled.
- A change of plan that is asked for again with its idempotency key goes through also when the plan has been taken off sale since, and does not undo a later change.
- A deleted customer is not settled while the settings of Stripe cannot be used.
- The console counts the days until a dispute is due the same way over the list as in it, and shows subscriptions on trial in the same color in both places.
- A request that is sent again with its idempotency key returns what it made, also when the plan, the pack or the flow is no longer offered. A subscription that Stripe did not answer for is asked for again with the price and the trial that it was first asked for with.
- A payment, refund or subscription is no longer given up when Stripe, WeChat Pay or the App Store does not take the key, as after it was rolled: it waits, and goes through with the next key.
- Canceling a payment or a checkout is sent to Stripe without an idempotency key. With one, a cancellation that Stripe once refused, or failed, was answered with that for a day.
- Capturing a negative amount says that the amount must not be negative, not that it is more than was held.
- After a restart of PostgreSQL the first requests no longer fail with an internal error: till does not use a pooled connection that the server has closed, with the driver of `cask/postgres`, and begins a transaction again when its connection is lost meanwhile.

### Security

- An error about the configuration no longer quotes a value that is malformed or lacks its quotation marks, which may be a secret, and one about a `nats.url` does not quote the address, which may hold a password.
- **Breaking:** `telemetry.otlp_endpoint` must be `host:port` or a gRPC target such as `dns:///collector:4317`; one with `http://`, `https://` or a password is refused at the start, without quoting it. A `nats.url` needs a scheme or a port, as in `nats://nats` or `nats:4222`: a password in its place was looked up as the name of a server, and the log told it.
- `till check` finds a malformed `events.nats.url`, `ward.events.nats.url` or `push.nats.url`, such as a host name alone, and so does the start, before it connects to anything. Until now only the attempt to connect did.

## [sdk 0.9.0] - 2026-12-27

Released as `sdk/v0.9.0`.

### Added

- sdk: the package `usage`, which charges credit for usage: it holds, prices and takes.
- sdk: `SubscriptionCancellationNeeded`.
- sdk: `Events.AppID`: a receiver that serves one app names it, and events of any other are logged and dropped.

### Changed

- **Breaking:** sdk: `Subjects(prefix, app)` takes the place of `Subjects(prefix)` and `Subject(prefix, app)`. An empty app is every app.
- sdk: requires api v0.7.0, event v0.3.0 and dove/envelope v0.2.0.

## [event 0.3.0, api 0.7.0] - 2026-12-27

Released as `event/v0.3.0`, `api/v0.7.0`.

### Added

- event: `SubscriptionCancellationNeeded`, and `appId` and `userId` in the data of every event.
- api: `SettleSpend`, which takes 0 for 0.

### Changed

- **Breaking:** event: `Message` is that of dove/envelope, the body that the events of all services share. The app is in the data, as `appId`.
- event: requires dove/envelope v0.2.0.

## [0.13.0] - 2026-12-24

Released as `v0.13.0`.

### Upgrading an existing database

`0001_init.sql` changes in place. From 0.12.0, stop till, back up the database, and run this SQL before the new version starts, with or without the App Store. Without its last statement, the new checksum, till refuses to start.

```sql
BEGIN;

ALTER TABLE payments
  DROP CONSTRAINT payments_amount_check,
  ADD CONSTRAINT payments_amount_check CHECK (amount >= 0),
  ADD COLUMN app_store_signed_at TIMESTAMPTZ NULL;
CREATE UNIQUE INDEX payments_app_store ON payments (provider_trade) WHERE provider = 'appstore';

CREATE TABLE app_store_accounts (
  token      TEXT PRIMARY KEY,
  app        TEXT NOT NULL,
  customer   TEXT NOT NULL,
  created_at TIMESTAMPTZ NOT NULL,
  UNIQUE (app, customer)
);
CREATE TABLE app_store_cursors (
  bundle     TEXT PRIMARY KEY,
  read_to    TIMESTAMPTZ NOT NULL,
  checked_at TIMESTAMPTZ NOT NULL
);

ALTER TABLE subscriptions
  ADD COLUMN provider            TEXT NOT NULL DEFAULT 'stripe',
  ADD COLUMN app_store_original  TEXT NOT NULL DEFAULT '',
  ADD COLUMN app_store_signed_at TIMESTAMPTZ NULL;
CREATE UNIQUE INDEX subscriptions_app_store_customer ON subscriptions (app, customer)
  WHERE provider = 'appstore' AND status NOT IN ('canceled', 'incomplete_expired');
CREATE UNIQUE INDEX subscriptions_app_store_open ON subscriptions (app_store_original)
  WHERE app_store_original <> '' AND status NOT IN ('canceled', 'incomplete_expired');
CREATE INDEX subscriptions_app_store ON subscriptions (app_store_original, created_at) WHERE app_store_original <> '';

ALTER TABLE invoices
  DROP CONSTRAINT invoices_stripe_invoice_key,
  ALTER COLUMN stripe_invoice SET DEFAULT '',
  ADD COLUMN app_store_transaction TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX invoices_stripe ON invoices (stripe_invoice) WHERE stripe_invoice <> '';
CREATE UNIQUE INDEX invoices_app_store ON invoices (app_store_transaction) WHERE app_store_transaction <> '';

UPDATE cask_migrations SET checksum = 'ac18a2bea5515290fc728e449655eb1618468c598e5abbe92835fce892272d1a' WHERE version = 1;

COMMIT;
```

### Added

- Apple's App Store as a provider, for credit packs and subscriptions sold inside iOS and macOS apps with StoreKit 2; off until `[appstore]` and an app's `appstore` are set. The app gives StoreKit the account token of the new `GetAppStoreAccount` and hands the signed transaction to `SubmitAppStoreTransaction`. till checks Apple's signature, certificate chain and revocation, reads the transaction from the App Store Server API, and records it once, for its owner alone, whether the app or Apple's notification (version 2, at `/appstore/notify`) comes first. Refunds by Apple, in part, in full or reversed, renewals, grace periods, billing retries, upgrades and ends are followed, and what no notification told of is found in Apple's notification history, by polling and by the reconciliation. Apple's commission and payouts are not known to till: see Limitations in the README. New settings `appstore.*`, `apps[].appstore`, `appstore_products` of packs and plans; new errors `TILL_APP_STORE_MANAGED` and `TILL_SUBSCRIPTION_EXISTS`; new ledger account `appstore:<CUR>`.
- In an app that sells subscriptions in the App Store, a customer has at most one subscription that has not ended, at Stripe or in the App Store. Other apps are as before.
- `till check` proves the App Store key of each app.
- `cmd/appstore-fake`, a fake App Store for development and tests, and its image, the Dockerfile's target `appstore-fake`.
- The admin API returns `provider`, `manage_url` and `app_store_original_transaction_id` of subscriptions and `app_store_transaction_id` of invoices, and takes `provider=appstore`.
- The console's `config.json` takes a `look_domain`, such as `example.com`: the language, the scheme and the theme color picked in one console below it are then those of all, and so are the first two when picked on the login page of a ward with the same `look_domain`. Without it nothing changes. An older console ignores it.
- The overview of the web console draws how payments go, from the app through the provider to the result, and has the success rate, why payments failed, and what payments are made of. Amounts are of one currency at a time, which can be picked, and never added up across currencies.
- A payment has a timeline that says why it failed and what to do, and a bar of what was kept and refunded. The payments say why they failed in the list. Reconciliation shows the last four weeks a day each, and what each problem means; disputes count the days left to answer; subscriptions are counted by status.

### Changed

- Errors in the console say what to do, in the language of the page; the exact words of till or a provider are kept beneath, and what did not load can be read again in place.
- The edges of fields and buttons in the web console are lighter and alike, and darken when pointed at or when the system asks for more contrast; a field, its label and the button beside it line up. Days are picked from a calendar in the console's language, not the browser's own date field.
- The language, the theme color and the scheme are three buttons in the console's top bar. The user menu no longer has them, and on a phone it shows the picture alone.

### Fixed

- The console takes over a language and a scheme from its address only when they come with the answer to its own sign-in.
- What the console says about a sign-in at ward that failed is in the language of the page.

## [0.12.0] - 2026-12-23

Released as `v0.12.0`. The schema is unchanged. Deploy the console again.

### Changed

- The console has a new look, the one Luminyra's consoles share: white cards on a cool page, in light and dark, with blue for what is pressed, selected or linked. Its shell, tables, forms and dialogs come from `@luminyra/console`. The language and the scheme can also be picked on the sign-in page, and go to ward's and back.
- The overview opens with its figures in one line and lists what to do about them, each with a link to where it is done; pending refunds, which till has no list of, only as a number. An app picked there stays picked in the lists it leads to.
- Dates follow the browser's region, as in the other consoles.
- Requires resil v0.8.1, whose `SharedLimiter` no longer races when a new key arrives as a window ends.

### Fixed

- A list that could not be read says why in place of its rows, and no longer also says that it is empty.
- In the user menu, the arrow keys reach the theme colors.
- A detail page has its heading while it loads.
- A quick second click on the button of a dialog or a form no longer sends it twice.
- `pnpm dev` serves the console again: it failed on the shared package's dependencies.

## [0.11.0] - 2026-12-23

Released as `v0.11.0`.

### Upgrading an existing database

From 0.10.1, stop till, back up the database, and run this SQL before the new version starts. It is one transaction and all that the entries below need, with or without the console. Without its last statement, the new checksum of `0001_init.sql`, till refuses to start.

```sql
BEGIN;

-- Alipay and WeChat Pay in apps.
ALTER TABLE payments
  ADD COLUMN IF NOT EXISTS order_string TEXT NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS wechat_app JSONB NULL;

-- The daily bills of Alipay and WeChat Pay.
CREATE TABLE IF NOT EXISTS bill_entries (
  provider   TEXT NOT NULL,
  object     TEXT NOT NULL,
  payment_id TEXT NOT NULL REFERENCES payments (id),
  day        DATE NOT NULL,
  fee        BIGINT NOT NULL,
  PRIMARY KEY (provider, object)
);

-- Disputes, and what the console lists and searches by.
CREATE INDEX IF NOT EXISTS payments_created ON payments (created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS payments_any_customer ON payments (customer, created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS payments_reference ON payments (reference) WHERE reference <> '';
CREATE INDEX IF NOT EXISTS payments_trade ON payments (provider_trade) WHERE provider_trade <> '';
CREATE INDEX IF NOT EXISTS refunds_succeeded ON refunds (updated_at) WHERE status = 'succeeded';
CREATE TABLE IF NOT EXISTS disputes (
  id         TEXT PRIMARY KEY,
  app        TEXT NOT NULL,
  payment_id TEXT NOT NULL REFERENCES payments (id),
  amount     BIGINT NOT NULL,
  currency   TEXT NOT NULL,
  reason     TEXT NOT NULL,
  status     TEXT NOT NULL,
  due_at     TIMESTAMPTZ NULL,
  created_at TIMESTAMPTZ NOT NULL,
  checked_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS disputes_created ON disputes (created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS disputes_payment ON disputes (payment_id);
CREATE INDEX IF NOT EXISTS disputes_open ON disputes (checked_at) WHERE status NOT IN ('won', 'lost', 'warning_closed', 'prevented');
CREATE INDEX IF NOT EXISTS subscriptions_created ON subscriptions (created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS book_accounts_credit ON book_accounts (id text_pattern_ops) WHERE no_overdraft;
CREATE INDEX IF NOT EXISTS book_transfers_payment ON book_transfers ((metadata->>'payment')) WHERE metadata->>'payment' IS NOT NULL;

-- The audit trail: Schema() of github.com/luminyra/wake v0.2.2.
CREATE TABLE IF NOT EXISTS wake_events (
  id uuid PRIMARY KEY,
  stream text NOT NULL,
  seq bigint NOT NULL DEFAULT 0,
  occurred_at timestamptz NOT NULL,
  recorded_at timestamptz NOT NULL,
  actor_kind text NOT NULL,
  actor_id text NOT NULL,
  on_behalf_of_kind text NOT NULL DEFAULT '',
  on_behalf_of_id text NOT NULL DEFAULT '',
  action text NOT NULL,
  resource_type text NOT NULL,
  resource_id text NOT NULL DEFAULT '',
  parent_type text NOT NULL DEFAULT '',
  parent_id text NOT NULL DEFAULT '',
  outcome text NOT NULL,
  reason text NOT NULL DEFAULT '',
  request_id text NOT NULL DEFAULT '',
  trace_id text NOT NULL DEFAULT '',
  client_ip text NOT NULL DEFAULT '',
  user_agent text NOT NULL DEFAULT '',
  attrs json NOT NULL DEFAULT '{}',
  prev_hash text NOT NULL DEFAULT '',
  hash text NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX IF NOT EXISTS wake_events_chain ON wake_events (stream, seq) WHERE seq > 0;
CREATE INDEX IF NOT EXISTS wake_events_stream ON wake_events (stream, occurred_at, id);
CREATE INDEX IF NOT EXISTS wake_events_time ON wake_events (occurred_at, id);
CREATE INDEX IF NOT EXISTS wake_events_actor ON wake_events (actor_id, occurred_at, id);
CREATE INDEX IF NOT EXISTS wake_events_resource ON wake_events (resource_type, resource_id, occurred_at, id);
CREATE INDEX IF NOT EXISTS wake_events_request ON wake_events (request_id) WHERE request_id <> '';
CREATE INDEX IF NOT EXISTS wake_events_trace ON wake_events (trace_id) WHERE trace_id <> '';
CREATE TABLE IF NOT EXISTS wake_events_heads (
  stream text PRIMARY KEY,
  seq bigint NOT NULL,
  hash text NOT NULL,
  purged_seq bigint NOT NULL DEFAULT 0,
  purged_hash text NOT NULL DEFAULT ''
);
CREATE OR REPLACE FUNCTION wake_events_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  RAISE EXCEPTION 'wake: % is append-only', TG_TABLE_NAME;
END
$$;
CREATE OR REPLACE TRIGGER wake_events_append_only BEFORE UPDATE ON wake_events
  FOR EACH ROW EXECUTE FUNCTION wake_events_append_only();

UPDATE cask_migrations SET checksum = '693821a52bf3cfd61de6af33834f647f90371a30e568c0756a89b0365cc2b463' WHERE version = 1;

COMMIT;
```

### Added

- A web console in `web/`, a static site in English and Simplified Chinese: an overview by currency and provider, search of payments with their timeline and ledger entries, refunds, customers' credit with grants, subscriptions with cancel and resume, disputes, the daily reconciliation with a button to run a day again, the ledger's accounts and an audit log. Operators sign in at ward; the role `till.admin` may change things and `till.viewer` may read.
- The admin API it calls, on a listener of its own (`admin.addr`, `:8081`), off until `admin.console_app` names the console's app in ward. `admin.admin_roles`, `admin.viewer_roles` and `admin.cors_origins` set who may call it and from where. Every change is recorded with the operator, the reason and the outcome, a refund or grant in the same transaction. Requires wake v0.2.2.
- Disputes are kept with their reason, state and evidence deadline, read from Stripe on `charge.dispute.*` events, daily while they are open, and when a reconciliation finds one. A restricted Stripe key needs permission to read disputes.
- WeChat Pay in Mini Programs (`wechat_mini_program`, whose `jsapi` a Mini Program passes to `wx.requestPayment`) and in mobile apps (`wechat_app`, whose `wechat_app` is the signed `PayReq` of WeChat's OpenSDK), turned on by `wechatpay.mini_program_app_id` and `wechatpay.mobile_app_id`; and Alipay's app payment (`alipay_app`, alipay.trade.app.pay), whose `order_string` goes to Alipay's SDK, turned on by listing it in `alipay.flows`. `cmd/china-fake` takes them.
- The daily bills of Alipay (trade and account) and WeChat Pay (trade and fund flow), turned on by `alipay.bills.enabled` and `wechatpay.bills.enabled`, both off by default. The reconciliation downloads and proves them, reads them strictly, posts the fees of payments, what refunds give back of them, withdrawals and other movements once each, settles a payment that only the bill tells of, and reports what does not match. Bills that were late or refused, and days left out, are read again on later days.
- Refunds made in the consoles of Alipay and WeChat Pay are found by their notifications and their daily bills, and recorded and posted once, with the credit handling and events of other refunds. What cannot be recorded for sure is reported, with the new problem `refund_exceeds_payment` for a refund of more than is left. `cmd/china-fake` makes such refunds.

### Changed

- An Alipay refund counts as made only when the refund query answers `REFUND_SUCCESS`, as Alipay's documentation now says; an answer without `refund_status` used to count too.
- New IDs are TypeIDs made by [mark](https://github.com/luminyra/mark) of a UUIDv7. Their form, length and order are those of the IDs before, which stay valid.

### Fixed

- `cmd/stripe-fake`: the payment and Checkout pages show amounts with the decimals that Stripe gives the currency, 500 JPY as `500` and 1500 KWD as `1.500`. They showed two for every currency.
- Canceling a subscription whose customer finishes the checkout at the same moment cancels it at Stripe. It used to stay active.
- till creates its NATS stream again when the stream is deleted while till runs. Events stayed in the outbox until a restart.
- `till check` reports an `auth.jwks_url`, or an `auth.issuer` that ward's keys are read from, that is plain http on another machine without `auth.jwks.allow_http`. It passed, and till then refused to start.
- A call to Stripe that is rate limited waits as long as Stripe's `Retry-After` says before the next attempt, up to ten seconds; a longer one ends the attempts, and the call fails as temporary at once. till used to try again after its own backoff of half a second, and be refused again.

### Security

- `success_url` and `cancel_url` must be an https URL, or an http one whose host is `localhost` or a loopback address. The check compared the start of the text, so it also took `http://localhost.evil.com` and `http://localhost@evil.com`. URLs with a user name or password, or without a host, are refused too, and `http://[::1]` is taken.

## [0.10.1] - 2026-12-22

Released as `v0.10.1`.

### Security

- Requires seal v0.9.2, which keeps service tokens on the origin they were sent to when a redirect leaves it.
- Spans no longer record the path or query values of an app's webhook URL, which may hold a secret (obs/telemetry v0.9.0).

### Changed

- The `http.server.*` metrics no longer carry `server.address` and `server.port`, which came from the client's `Host` header: update dashboards and alert rules that use them (obs/telemetry v0.9.0).

### Fixed

- A NATS connection survives refused credentials, such as during a rotation, instead of closing for good (dove/nats v0.7.3).
- A webhook failure whose text holds NUL or invalid UTF-8 is retried with backoff instead of every few seconds (hail v0.9.3).

## [0.10.0] - 2026-12-21

Released as `v0.10.0`.

### Changed

- **Breaking:** an app's webhook has an explicit switch, `apps[].webhook.enabled`, off by default. Off, nothing is sent to it and its URL, secrets and types are not checked, so a half-filled or stale webhook no longer blocks start; on, it is checked and sent to as before. Add `enabled = true` to each `[apps.webhook]` that should receive events:

  ```toml
  [apps.webhook]
  enabled = true
  url = "https://shop.example.com/hooks/till"
  secrets = ["whsec_..."]
  ```

## [0.9.4] - 2026-12-21

Released as `v0.9.4`.

### Changed

- Dependencies are updated to their latest releases. The apps' webhook secrets, `apps[].webhook.secrets`, must decode to at least 16 bytes (hail v0.9.1); till refuses to start with a shorter one.
- Pushes use pier/sdk v0.2.1, which opens pier's routes bucket read-only instead of creating it, so the replicas pier chose for it are kept and till's NATS user no longer needs to manage the bucket's stream. Until a pier node has created the bucket, pushes are dropped and the SDK binds again later.
- Event metrics carry `messaging.destination.template` instead of `messaging.destination.name` (obs/oteldove v0.3.0); update dashboards and alerts that filter on the old attribute.

### Fixed

- Updating a row with `updated` or `version` in the set is refused instead of corrupting optimistic locking (cask v0.7.0).
- Outbox: on budget exhaustion only the first failure counts, and the publisher's timeout stays under half the lease (dove/outbox v0.5.1); invalid NATS header keys fail permanently (dove/nats v0.7.2).
- Durable timers skip invalid stored entries instead of failing, and bound the store's calls to 30 seconds (tick v0.3.1).
- Ledger: postings validate code and metadata limits and hold expiries to microseconds (book v0.2.1).
- Access tokens: a JWKS fetch that runs out of time reports the keys as unavailable (503), and a duplicate `kid` sets aside only that key (seal v0.9.1).
- Webhook deliveries retry a misconfigured endpoint again, as documented (hail v0.9.2).
- A service component starts at most once (srv v0.8.2).

## [0.9.3] - 2026-12-20

Released as `v0.9.3`.

### Fixed

- A pack refunded in Stripe's dashboard no longer takes back its credit twice. Its share is now reckoned net of what the payment's other refunds took or hold, and recorded as the refund's `credit`, so a later refund through till, or a dashboard refund of the rest, takes only what is left. Before, a dashboard refund of the rest took back the pack's whole credit, and its credit was not counted by later refunds.
- A Stripe PaymentIntent that succeeded posts its payment only when it received the payment's amount in its currency; one that did not is logged and refused with `TILL_PROVIDER_REJECTED`, as Alipay and WeChat Pay trades already were. An intent whose `till_payment` metadata names a payment that has another PaymentIntent no longer takes it over.
- A database error reading the rows a payment or subscription update affected is returned as such, not as a retryable version conflict.
- A backend-only command whose input names no caller is refused instead of allowed.

### Changed

- Checkout sessions are created with `adaptive_pricing[enabled]=false`, so the PaymentIntent collects the payment's own amount and currency.

## [0.9.2] - 2026-12-20

Released as `v0.9.2`.

### Changed

- Requires writ v0.3.0 and writ/writsql v0.3.0, whose mappers take the command's context. Events, their headers, webhooks and the ledger's postings are unchanged.

## [0.9.1] - 2026-12-20

Released as `v0.9.1`.

### Changed

- The changes run through `writsql.CommitTo` with two sinks, one that queues the events for the webhooks and writsql's outbox, which stages them `WithoutHeaders`, instead of a layer that collected the events and raised them again and a relay that removed the `writ-*` headers. `writ.Log` tells till's refusals by `RefusedWhen`. Events, their headers, webhooks and the ledger's postings are unchanged.
- Requires writ v0.2.0 and writ/writsql v0.2.0.

## [0.9.0] - 2026-12-20

Released as `v0.9.0`.

### Changed

- till's use cases run as [writ](https://github.com/luminyra/writ) commands, one per file in `internal/service`, behind one chain of layers: otelwrit's trace and `writ.call.duration`, `writ.Log`, which logs till's refusals at info, the caller's checks and the input's validation. The changes that providers' answers lead to, such as `payments.ApplyIntent`, `payments.ApplyTrade`, `refunds.SettleRefund` or `subscriptions.ApplySubscription`, each run in one transaction through `writsql.Commit`.
- Payments and subscriptions are versioned writ aggregates. Their rules (a payment only moves forward, a subscription that ended never comes back) and the events they tell of are theirs, in `internal/domain`, and a write updates the row only at the version it read; a lost race fails with `WRIT_CONFLICT` instead of overwriting.
- The events are recorded by the aggregates and staged by `writsql.Commit`, in the outbox, and queued for the webhooks, in the transaction of their change, replacing the hand-written staging. Subjects, bodies, message IDs, keys and the `Till-Event-Type` and `Till-App-Id` headers are as before; the relay leaves out the `writ-*` headers that writsql adds. The ledger's postings are unchanged.
- **Breaking:** `0001_init.sql` changed in place: `payments` and `subscriptions` have a `version` column. Recreate the database.
- Requires writ v0.1.0, writ/writsql v0.1.0 and writ/otelwrit v0.1.0, and memo v0.9.1 through writsql.

## [0.8.0] - 2026-12-18

Released as `v0.8.0`.

### Added

- Alipay and WeChat Pay, next to Stripe, for payments in CNY. Flows `alipay_page` (alipay.trade.page.pay) and `alipay_wap` (alipay.trade.wap.pay), signed with RSA2, in public-key or certificate mode; `wechat_native`, `wechat_h5` and `wechat_jsapi` of WeChat Pay's API v3, signed with WECHATPAY2-SHA256-RSA2048 and verified with its platform certificates or public key. Trades are queried, closed when canceled or expired after `payments.trade_timeout`, and refunded, with their refunds queried, under till's IDs. Their notifications, at `alipay.notify_path` and `wechatpay.notify_path`, are verified, WeChat Pay's resources decrypted with the APIv3 key, and only tell till to read the trade from the provider. Payments post to `alipay:CNY` and `wechatpay:CNY`.
- `[alipay]` and `[wechatpay]`, each optional; `payments.trade_timeout`, `2h` by default.
- The daily reconciliation reads back the day's Alipay and WeChat Pay trades, settles those whose notification was lost and reports `status_mismatch` and `amount_mismatch`.
- Errors `TILL_PROVIDER_UNAVAILABLE`, `TILL_PROVIDER_REJECTED` and `TILL_UNSUPPORTED`; the metric `till.provider.notifications`.
- Fakes of Alipay and WeChat Pay for the tests, `internal/alipay/alipaytest` and `internal/wechatpay/wechatpaytest`.
- Credit lots: every top-up, pack and grant is a lot, and spends and holds take from what expires first, then granted, then purchased credit, oldest first. `GetBalance` splits what is available into `granted` and `purchased` and tells what expires next.
- Grants that expire, with `expire_time`: every minute what is left of them is posted to `expired:<CUR>` as an `expiry` entry. Grants of `purchased` credit, posted from `opening:<CUR>`, for balances moved from another system.
- Credit packs, `apps[].packs`: `ListPacks`, and `CreatePayment` with `pack`, which credits the pack's credit, in the price's currency or the app's own such as `PTS`, posted from `packs:<CUR>`. A refund of a pack's payment takes back its share of the credit. Payments, refunds and the `payment.*` events carry the pack and its credit.
- `ListEntries` gives each entry's description: the spend's, the grant's reason or the pack's name.
- `WECHAT_H5` for users behind a gateway: till takes `client_ip` from the signed `Identity-Client-Ip` the gateway forwards, not from the request, since a browser does not know its public address and a client could name any. Backends keep naming `client_ip`; users with an access token too.
- `cmd/china-fake` and the image target `china-fake`: a fake of Alipay's gateway and WeChat Pay's API v3 for development and test platforms, with a cashier page, a page that lists and pays trades, a control API, and signed notifications posted to till. It keeps its keys in `-keys-dir` and writes the `[alipay]` and `[wechatpay]` sections that point till at it. `alipaytest` and `wechatpaytest` gain `Unstarted`, `Handler`, `UseKeys`, listings of their trades, and keep what each trade named.

### Changed

- `[stripe]` is optional: a till may take Alipay and WeChat Pay alone. Without Stripe, its flows and `SubscriptionService` fail with `TILL_UNSUPPORTED`, and apps may list no plans.
- **Breaking:** `0001_init.sql` changed in place: payments and refunds have provider and pack columns, `stripe_events` is `provider_events`, and `credit_lots` and `credit_holds` keep the lots. Recreate the database.
- **Breaking:** the ledger opens `opening`, `packs` and `expired` accounts per currency. `service.Service.Grant` takes a `GrantRequest`.
- Requires api v0.4.0, ward api/v0.4.0, event/v0.2.0 and sdk/v0.8.0, srv v0.8.1, seal v0.9.0, hail v0.8.1, cask v0.6.0, book v0.2.0, trans v0.7.0 (the webhook client's guard is `trans/client`'s), trans/rpc v0.7.0, trans/rest v0.6.0 and obs/telemetry v0.8.0.
- `till version` reports the VCS revision of a build without a module version, through `srv.Version`.

## [0.7.0] - 2026-12-16

Released as `v0.7.0`.

### Added

- `[identity]`: both listeners serve mutual TLS with till's seal/workload identity and learn the calling service, and till reads ward's keys with it. Requires seal v0.8.0, trans/rest v0.5.0 and trans/rpc v0.6.0.

## [0.6.0] - 2026-12-16

Released as `v0.6.0`, with `api/v0.3.0` and `sdk/v0.5.0`.

### Added

- `subscription.trial_ending`: Stripe's `customer.subscription.trial_will_end` tells the app, once per warning, that a trial ends within three days while the subscription is still trialing. Add the event to Stripe's webhook endpoint.
- `cmd/stripe-fake`: `POST /fake/subscriptions/<id>/trial_will_end` posts Stripe's warning for a subscription in its trial.

### Changed

- Pushes go through `github.com/luminyra/pier/sdk` instead of a moor router assembled in till; the commands, payloads and settings are unchanged.
- The plans are priced by a plain srv worker instead of a hand-written runner.
- Upgraded ward/sdk v0.7.0, obs/oteltrans v0.2.0 and codec v0.5.0.

## [0.5.0] - 2026-12-16

Released as `v0.5.0`.

### Added

- `cmd/stripe-fake`: the fake Stripe of the tests as a command and an image (`--target stripe-fake`), for local platforms and never for production. It serves Stripe's API to till, a payment page per PaymentIntent and a Checkout page per session, a control API to pay, complete, expire and renew, and posts Stripe's signed events to till's webhook when its state changes.

### Fixed

- Keys printed by `till key` (the prefix and 26 characters) failed the configuration's check, which wanted 32; it now takes 26 or more.

## [0.4.0] - 2026-12-16

Released as `v0.4.0`, with `sdk/v0.4.0`.

### Added

- `[discovery]` registers till's gRPC address in Consul while it is ready and withdraws it before draining; requires disc consul/v0.5.0.
- sdk: `Connect` dials till through trans/rpc, for `disc:///till`, tracing, deadlines, retries and a breaker.

## [0.3.0] - 2026-12-16

Released as `v0.3.0`.

### Added

- Subscriptions: plans per app in `[[apps.plans]]` (`id`, `name`, `stripe_price`, `trial_days`, `user_selectable`), priced from Stripe's Prices and refreshed hourly; `SubscriptionService` with `ListPlans`, `CreateSubscription` (PaymentIntent with `default_incomplete`, or Checkout in subscription mode), `GetSubscription`, `ListSubscriptions`, `ChangeSubscription` (same currency, Stripe's proration), `CancelSubscription` (now or at the period's end), `ResumeSubscription` and `ListInvoices`.
- One Stripe customer per app and customer, created idempotently.
- Webhooks `customer.subscription.*`, `invoice.paid`, `invoice.payment_failed`, `invoice.finalized`, `invoice.updated`, `invoice_payment.paid` and `checkout.session.*` in subscription mode, read back from Stripe; subscriptions that ended stay ended and invoices only move forward. The poller settles subscriptions and open invoices that no webhook settled.
- Each paid invoice becomes a payment of purpose `subscription`, referencing the subscription, posted to `sales` with its fee as an order is; it can be refunded and the reconciliation matches its charge.
- Events `subscription.created`, `subscription.updated`, `subscription.canceled`, `invoice.paid` (with the payment) and `invoice.payment_failed`.
- Pushes through pier with `[push]`: `BalancePush`, `PaymentPush` and `SubscriptionPush`, as commands `service<<16 | 1..3` to user `<app>:<customer>`, after commit, at most once; the `till.pushes` metric.
- `till check` reads the plans' prices from Stripe, and skips them when Stripe cannot be reached.
- Error `TILL_SUBSCRIPTION_ENDED`.

### Changed

- Requires till/api v0.2.0, moor v0.4.0, moor/nats v0.2.1 and pier/api v0.1.1.


## [0.2.0] - 2026-12-16

Released as `v0.2.0`.

### Changed

- **Breaking:** the configuration file, and the Consul key, are TOML. `deploy/till.yaml` is now `deploy/till.toml`, and the image runs `-config /etc/till/till.toml`. Sections become tables such as `[stripe]`, and each app is an `[[apps]]` table. Environment variables and flags are unchanged.
- Requires ward/sdk v0.6.0, seal v0.7.0, conf v0.5.0, cask v0.5.0, sl v0.7.0, srv v0.7.0, dove nats/v0.7.0, outbox/v0.4.0 and obs/telemetry v0.7.0.

## [0.1.0] - 2026-12-15

Released as `v0.1.0`.

### Added

- Payments of one Stripe account for several apps: PaymentIntents and Checkout Sessions, for orders and for top-ups of prepaid credit, with idempotency keys forwarded to Stripe.
- A forward-only payment state machine driven by Stripe's API: signed webhooks verified with till's own `Stripe-Signature` check (tolerance, several v1 signatures, secret rotation), deduplicated by event ID, and a poller for what webhooks miss.
- Full and partial refunds, cancellation and abandonment, disputes, and refunds made in Stripe's dashboard.
- A double-entry ledger on [book](https://github.com/luminyra/book): sales, fees, refunds, payouts, adjustments and each customer's credit, with grants, spends and holds.
- Daily reconciliation of Stripe's balance transactions, run once across replicas, with the problems it finds kept per day.
- `PaymentService` and `CreditService` over gRPC and HTTP/JSON, for backends with till keys and users with ward's tokens or a gateway's signed identity.
- Events to NATS JetStream through a transactional outbox and to the apps' webhooks through hail.
- `till check`, `till key` and `till version`; metrics, traces and logs through obs.
