# Changelog

## [Unreleased]

## [0.5.0] - 2027-01-02

Released as `event/v0.5.0`.

### Added

- `Subscription.NextPlanID` and `NextPlanTime`: the plan that a prepaid subscription goes on with from its next period on.

## [0.4.0] - 2027-01-01

Released as `event/v0.4.0`.

### Added

- `SubscriptionExpiring`, `subscription.expiring`: the paid time of a prepaid subscription ends within three days. `Subscription.Prepaid` tells them.

## [0.3.0] - 2026-12-27

Released as `event/v0.3.0`.

### Added

- `SubscriptionCancellationNeeded`, `subscription.cancellation_needed`: a customer whom ward deleted has a subscription in the App Store that only they can cancel. Its data is `SubscriptionData`; ask them to, with `manageUrl`.

### Changed

- **Breaking:** the body is the one of Luminyra's other services, `{"type","timestamp","data"}`, and `Message` is `envelope.Message`. The app is `data.appId`, before `app`, the customer is also `data.userId`, and `timestamp` was `time`. The ID is no longer in the body: it is the `webhook-id` header or dove's message ID, which `Decode` takes.
- **Breaking:** names are in camel case, those of till's API: `customerId` for `customer_id`, `createTime` for `created_at`, `succeedTime`, `cancelTime`, `paidTime` and `nextAttemptTime` for `succeeded_at`, `canceled_at`, `paid_at` and `next_attempt_at`. The Go fields follow: `CreateTime` for `CreatedAt`.
- The subject of an app whose ID has characters other than letters, digits, `-` and `_` has them as `%XX`: `till.events.shop%2Eeu.payment.succeeded`. The filter of the app `shop` no longer takes the events of `shop.eu`.
- A body without a type is malformed.

## [0.2.0] - 2026-12-24

Released as `event/v0.2.0`.

### Added

- `Subscription`: `Provider`, `ManageURL` and `AppStoreOriginalTransactionID`. `Invoice`: `AppStoreTransactionID`. `Payment.Provider` may be `appstore`. `RefundFailed` also tells of a refund that had succeeded and that the App Store reversed; its status is `canceled`.

## [0.1.0] - 2026-12-23

Released as `event/v0.1.0`.

### Added

- The module, with what was `github.com/luminyra/till/api/event`, which is gone: change the import path, the names, bodies and subjects are the same. `Type` and `ErrMalformed` are those of dove's envelope module, so that errors now read `malformed event body` without `till/event:`.
- `Subjects`, the filter of the subjects of an app's events, or of every app's.
