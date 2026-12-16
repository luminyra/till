# Changelog

All notable changes to this project are documented in this file. The format
is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this
project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).
The `api` and `sdk` modules keep their own changelogs.

## [Unreleased]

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
