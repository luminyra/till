# Changelog

## [Unreleased]

## [0.3.0] - 2026-12-16

Released as `api/v0.3.0`.

### Added

- `event`: `subscription.trial_ending`, sent once per trial when Stripe warns that it ends within three days and the subscription is still trialing.

## [0.2.0] - 2026-12-16

Released as `api/v0.2.0`.

### Added

- `SubscriptionService`: `ListPlans`, `CreateSubscription`, `GetSubscription`, `ListSubscriptions`, `ChangeSubscription`, `CancelSubscription`, `ResumeSubscription` and `ListInvoices`, with `Plan`, `Subscription`, `Invoice` and their statuses.
- `PURPOSE_SUBSCRIPTION` for the payments of invoices.
- The push payloads `BalancePush`, `PaymentPush` and `SubscriptionPush`.
- `event`: `subscription.created`, `subscription.updated`, `subscription.canceled`, `invoice.paid` and `invoice.payment_failed`, with `SubscriptionData`, `InvoiceData`, `Subscription` and `Invoice`.


## [0.1.0] - 2026-12-15

Released as `api/v0.1.0`.

### Added

- `till.payment.v1`: `PaymentService` and `CreditService`, with their gRPC, HTTP/JSON and trans bindings in `gen/go/till/payment/v1`.
- `event`: the types, subjects and bodies of till's events, standard library only.
