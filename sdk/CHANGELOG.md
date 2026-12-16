# Changelog

## [Unreleased]

## [0.3.0] - 2026-12-16

Released as `sdk/v0.3.0`.

### Added

- `Client.Subscriptions`, a `SubscriptionServiceClient`.
- `Events` handlers `SubscriptionCreated`, `SubscriptionUpdated`, `SubscriptionCanceled`, `InvoicePaid` and `InvoicePaymentFailed`.

### Changed

- Requires till/api v0.2.0.


## [0.2.0] - 2026-12-16

Released as `sdk/v0.2.0`.

### Changed

- **Breaking:** `ClientConfig` carries `toml` tags instead of `yaml` tags, for configuration files in TOML.

## [0.1.0] - 2026-12-15

Released as `sdk/v0.1.0`.

### Added

- `Dial` and `New`: a client of till's `PaymentService` and `CreditService` with an app's till key, and `AsUser` for a user's ward token.
- `Events`, with `Handle`, `Dove` and `NewConsumer`, and `Webhook`, which verifies hail's Standard Webhooks signatures.
