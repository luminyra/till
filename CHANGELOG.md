# Changelog

All notable changes to this project are documented in this file. The format
is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this
project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).
The `api` and `sdk` modules keep their own changelogs.

## [Unreleased]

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
