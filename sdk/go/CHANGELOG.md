# Changelog

## [Unreleased]

## [0.4.0] - 2027-01-01

Released as `sdk/go/v0.4.0`.

### Added

- `Events.SubscriptionExpiring`.
- `admin.PlanSettings`: `Amount`, `Currency`, `Interval` and `IntervalCount`, the price of a prepaid plan. `admin.Subscription`: `Prepaid` and `OpenPaymentID`. `admin.Invoice`: `PeriodStart`, `PeriodEnd` and `Plan`.

## [0.3.0] - 2027-01-01

Released as `sdk/go/v0.3.0`.

### Added

- `admin.Client.Rules` and `UpdateRules`: the currencies of new payments, and the time and days of the daily reconciliation. A till before them answers 404.

## [0.2.0] - 2027-01-01

Released as `sdk/go/v0.2.0`.

### Added

- `admin.Attention.Unpaid`: the subscriptions that are unpaid, which `PastDue` counts too. It is 0 with a till that does not say.

## [0.1.0] - 2026-12-31

Released as `sdk/go/v0.1.0`.

### Added

- The package `usage` charges customers' credit for what is priced only once it was used: it holds the most a call may cost, asks a `Meter` what it did cost, and takes that. Charges are kept in a `Store` of the app's, `usage.Postgres` or its own, so that a crash of the app, till or the meter neither loses a charge nor takes it twice. A cost that the meter does not know is asked for again for `UnknownGrace`, `DefaultUnknownGrace` of 5 minutes unless set, before the hold is given back. It works with a till that is already out: it needs no `SettleSpend`. The meter for calls to models through weir is `github.com/luminyra/weir/sdk/meter`.

- `Events.SubscriptionCancellationNeeded` handles `subscription.cancellation_needed`.
- `usage.ErrCustomerDeleted`: `Hold` fails with it for a customer whom ward deleted. A call that was under way when they were ends `Short`, with nothing taken, as till gave its hold back.

### Changed

- **Breaking:** events come as [till/event](../event/CHANGELOG.md) now has them: `m.Data.AppID` for `m.App`, `m.Timestamp` for `m.Time`, `m.Data.UserID` for the customer. An SDK of before cannot read them, nor this one those of an older till.
- **Breaking:** `Subjects(prefix, app)` takes the app, as the SDKs of the other services do. `Subject` is gone.
- Requires till/api with `SettleSpend`.

## [0.8.0] - 2026-12-24

Released as `sdk/v0.8.0`.

### Added

- `Client.AppStore`, for a backend that stands between its iOS or macOS app and till: customers' account tokens, and the transactions of what they bought in the App Store.

### Changed

- Requires till/api v0.6.0, till/event v0.2.0 and trans/rpc v0.8.1.

## [0.7.0] - 2026-12-23

Released as `sdk/v0.7.0`.

### Changed

- The events are those of the new module `github.com/luminyra/till/event`; `till/api/event` is gone, so change the import path of handlers written with it; the names are the same.
- `Events.Dove` and `NewConsumer` drop an event whose type or data does not decode as permanent, as they did a body that is not JSON. It was delivered again up to `MaxAttempts`. A handler's own error is still delivered again, unless it matches `event.ErrMalformed`. `Events.Handle` fails with an error matching `event.ErrMalformed`.
- `Webhook.Handler` answers 204 to a signed event that does not decode, after logging it, instead of 500, for which till sent it again until `webhooks.lifetime` ran out. The handler is now a `hail.Receiver`: its log messages are `webhook failed` and `webhook dropped` with `source=till`, in place of `till webhook failed`, and it logs refused signatures at the debug level.
- The README and the example cover payments in WeChat Mini Programs and in mobile apps, which need till/api v0.5.0.
- Requires till/api v0.5.0, till/event v0.1.0, dove v0.6.0, hail v0.10.0 and trans/rpc v0.8.0.

## [0.6.2] - 2026-12-22

Released as `sdk/v0.6.2`.

### Changed

- Requires hail v0.9.3.

## [0.6.1] - 2026-12-21

Released as `sdk/v0.6.1`.

### Changed

- Dependencies are updated to their latest releases. With hail v0.9.1 and later, `Webhook.Handler` refuses a secret that decodes to fewer than 16 bytes (`hail.ErrSecretTooShort`) instead of verifying with it.
- Requires till/api v0.4.1.

## [0.6.0] - 2026-12-18

Released as `sdk/v0.6.0`.

### Added

- `ExampleClient_china` and the README show payments with Alipay and WeChat Pay, through the flows, `redirect_url`, `code_url` and `jsapi` of till/api's `Payment`; requires api v0.4.0.
- The README tells that a backend passes the payer's `ClientIp` for `FLOW_WECHAT_H5`, while till takes it from the gateway for users behind one.
- `ExampleClient_packs` and an expiring grant in `ExampleClient_credit`; the README tells of packs and the order credit is spent in.

### Changed

- Requires api v0.4.0, hail v0.8.1 and trans/rpc v0.7.0.

## [0.5.0] - 2026-12-16

Released as `sdk/v0.5.0`.

### Added

- `Events.SubscriptionTrialEnding` handles `subscription.trial_ending`; requires api/v0.3.0.

## [0.4.0] - 2026-12-16

Released as `sdk/v0.4.0`.

### Added

- `Connect` dials till through `github.com/luminyra/trans/rpc` with its `ClientOptions`: a `disc:///till` address with a discoverer, balanced round robin, and the interceptors and stats handlers of `obs/oteltrans.Client` for tracing, deadlines, retries and a breaker.

### Changed

- `Dial` goes through `Connect`, so it balances round robin over the addresses a target resolves to instead of picking the first.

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
