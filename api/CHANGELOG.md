# Changelog

## [Unreleased]

## [0.9.0] - 2027-01-02

Released as `api/v0.9.0`.

### Added

- `Subscription.next_plan_id` and `next_plan_time`: the plan that a prepaid subscription goes on with from its next period on, chosen with `ChangeSubscription`.

## [0.8.0] - 2027-01-01

Released as `api/v0.8.0`.

### Added

- `SubscriptionService.PaySubscription`: ask for the payment of a period of a prepaid subscription. `Plan.prepaid` and `flows`, `Subscription.prepaid` and `payment`, and `CreateSubscriptionRequest.client_ip` and `payer_openid`.

### Changed

- The comments say when `ChangeSubscription` takes effect, and that a plan's trial is given once.

## [0.7.1] - 2026-12-29

Released as `api/v0.7.1`.

### Changed

- Requires the latest Luminyra releases.

## [0.7.0] - 2026-12-27

Released as `api/v0.7.0`.

### Added

- `CreditService.SettleSpend`: end a held spend by what was used. An `amount` of 0 returns the whole hold, where `CaptureSpend` takes it all, and leaving `amount` out is refused. It needs a till that has it; an older one answers `Unimplemented` and changes nothing.

## [0.6.0] - 2026-12-24

Released as `api/v0.6.0`.

### Added

- `AppStoreService`, for purchases in Apple's App Store: `GetAppStoreAccount`, with the account token and products an app gives StoreKit, and `SubmitAppStoreTransaction`.
- `FLOW_APP_STORE` and `PROVIDER_APP_STORE`, on what was bought there: a client that does not know them reads an unknown value, only in apps that sell in the App Store. `Subscription`: `provider`, `manage_url` and `app_store_original_transaction_id`. `Invoice`: `app_store_transaction_id`.

## [0.5.0] - 2026-12-23

Released as `api/v0.5.0`.

### Removed

- **Breaking:** the package `event`. Import the module `github.com/luminyra/till/event` instead, which does not bring gRPC and protobuf along; the names are the same.

### Added

- `Flow`: `FLOW_ALIPAY_APP`, `FLOW_WECHAT_MINI_PROGRAM` and `FLOW_WECHAT_APP`. `Payment`: `order_string`, for Alipay's SDK in an app, and `wechat_app`, a `WeChatAppParams` for WeChat's OpenSDK. A Mini Program's `wx.requestPayment` takes `jsapi`, and needs `payer_openid`.

## [0.4.1] - 2026-12-21

Released as `api/v0.4.1`.

### Changed

- Requires trans/rest v0.6.1.

## [0.4.0] - 2026-12-18

Released as `api/v0.4.0`.

### Added

- `Flow`: `FLOW_ALIPAY_PAGE`, `FLOW_ALIPAY_WAP`, `FLOW_WECHAT_NATIVE`, `FLOW_WECHAT_H5` and `FLOW_WECHAT_JSAPI`, for payments with Alipay and WeChat Pay in CNY.
- `Provider` and `WeChatJSAPIParams`.
- `Payment`: `provider`, `provider_trade_id`, `redirect_url`, `code_url`, `jsapi` and `expire_time`. `CreatePaymentRequest`: `client_ip`, for WeChat Pay's H5, and `payer_openid`, for its JSAPI. `Refund`: `provider_refund_id`.
- `event`: `Payment.Provider`, `Payment.ProviderTradeID` and `Refund.ProviderRefundID`.
- `ListPacks`, `Pack`; `CreatePaymentRequest.pack`; `Payment.pack`, `credit` and `credit_currency`; `Refund.credit`. `event`: `Payment.Pack`, `Credit` and `CreditCurrency`.
- `CreatePaymentRequest.client_ip` and `FLOW_WECHAT_H5` document that till takes a gateway user's address from the signed identity instead; comments only.
- `GrantCreditRequest.expire_time` and `purchased`; `Balance.granted`, `purchased`, `expiring` and `next_expire_time`; `Entry.description`, and the entry kind `expiry`.

### Changed

- Requires trans/rest v0.6.0 and trans/proto v0.3.4.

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
