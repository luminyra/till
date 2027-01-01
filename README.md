<img align="right" src="https://images.luminyra.dev/luminyra/github/till/logo-v5.webp" alt="A brass cash register with a paper receipt." width="96" height="96">

# till

[![CI](https://github.com/luminyra/till/actions/workflows/ci.yml/badge.svg)](https://github.com/luminyra/till/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/luminyra/till/sdk/go.svg)](https://pkg.go.dev/github.com/luminyra/till/sdk/go)
[![Go 1.27+](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/doc/devel/release)

till takes your apps' payments through Stripe, Alipay and WeChat Pay, and what customers buy in your iOS and macOS apps through Apple's App Store, and keeps the books. Your backends ask it for a payment; the customer pays with Stripe.js or on Stripe Checkout, on Alipay's cashier, or with WeChat; the provider tells till; till records the money in a double-entry ledger and tells your backend by webhook or NATS. Customers can also top up prepaid credit, which your backends then spend, hold and capture, or subscribe to plans that Stripe bills every period.

- **One Stripe account, several apps.** Each app has its own till keys, webhook and payments. Users of [ward](https://github.com/luminyra/ward) top up and read their own payments with their access tokens, or behind a gateway such as [quay](https://github.com/luminyra/quay).
- **PaymentIntents and Checkout.** An order or a top-up is paid with a PaymentIntent, whose client secret goes to Stripe.js, or a Checkout Session, whose URL the customer opens. till never sees or stores card data.
- **Simulated payments.** Alipay and WeChat Pay can be simulated with one switch in the console and no merchant's account: the customer pays on a page of till's, no money moves, and all else goes as with a real payment.
- **Alipay and WeChat Pay.** In CNY, Alipay's cashier for computers and phones, and WeChat Pay's Native QR code, H5 and JSAPI, through their APIs with till's own RSA2 and WECHATPAY2-SHA256-RSA2048 signatures. A till takes Stripe, the Chinese providers, or both, as it is configured.
- **The App Store.** Credit packs and subscriptions sold inside an app with StoreKit. The app hands the signed transaction to till, which checks Apple's signature and reads the transaction from Apple; it is credited once, to the customer it was bought for, whether the app or Apple's notification tells of it first.
- **Charged once.** Every request carries your idempotency key. till keeps it and forwards a key of its own to Stripe, so a retry, from any replica and after any failure, returns the first payment and makes no second charge.
- **The provider is the truth.** Stripe's webhooks are verified by till's own `Stripe-Signature` check, with a tolerance, several signatures and rolled secrets; Alipay's notifications by RSA2, WeChat Pay's by its platform certificate or public key, their resources decrypted with the APIv3 key. till reads the payment from the provider's API before acting, and payments only move forward, so late, repeated or forged events change nothing. A poller asks the providers about what no webhook settled.
- **Refunds and cancellation.** Full and partial refunds, several per payment, with Stripe's reasons; refunds Stripe settles later; refunds made in Stripe's dashboard, or in the consoles of Alipay and WeChat Pay. Payments not paid are canceled at Stripe, and abandoned ones after `payments.abandon_after`.
- **Books that balance.** Every payment, fee, refund, payout, dispute and change of credit is a transfer in [book](https://github.com/luminyra/book), in int64 minor units, posted once under an ID derived from Stripe's objects.
- **Subscriptions.** Plans priced by Stripe Prices, sold in the App Store, or paid period by period with Alipay and WeChat Pay. Customers subscribe with Stripe.js or Checkout, with trials; backends cancel, resume and change plans. Each paid invoice becomes a payment in the books, as an order's.
- **Prepaid credit.** Top-ups and credit packs credit the customer. Backends grant credit, which may expire, spend it, or hold it for a job and capture what it used; holds expire by themselves. Spends use what expires first, then granted, then purchased credit. A refund of a top-up takes its credit back first and is refused once it is spent.
- **Daily reconciliation.** Each day's Stripe balance transactions are matched against payments and refunds, and each day's Alipay and WeChat Pay trades are read back. Fees that came late, payouts and other movements are posted; what does not match is reported.
- **Told after commit.** Events are written in the transaction of the change and sent after it commits, to NATS JetStream through a [dove](https://github.com/luminyra/dove) outbox and to each app's webhook through [hail](https://github.com/luminyra/hail), signed as Standard Webhooks are.
- **Pushed to devices.** With `push.enabled`, changes of a customer's balance, payments and subscriptions reach their connected devices through [pier](https://github.com/luminyra/pier), at once.
- **A console for operators.** The Payments pages in [Deck](https://github.com/luminyra/deck) let people who sign in at ward look into payments, credit, subscriptions, disputes, reconciliations and the ledger, refund and grant, with every change in an audit log.
- **Replicas.** till keeps its state in PostgreSQL; run as many replicas as you like. Jobs run once per occurrence across them.

<p align="center"><img src="https://images.luminyra.dev/luminyra/github/till/cover.webp" alt="A brass cash register with its drawer open and three coins on the counter." width="640"></p>

**Client SDKs** · [TypeScript](sdk/typescript) · [Swift](sdk/swift) · [Kotlin](sdk/kotlin)

Use these clients for payments, balance and subscriptions. Keep application secrets on the backend with the [Go SDK](sdk/go).

## Contents

[Status](#status) · [Quick start](#quick-start) · [How it works](#how-it-works) · [Payments](#payments) · [Refunds](#refunds) · [Credit](#credit) · [Subscriptions](#subscriptions) · [The App Store](#the-app-store) · [Deleted customers](#deleted-customers) · [Pushes](#pushes) · [Events](#events) · [Reconciliation](#reconciliation) · [The web console](#the-web-console) · [Setting till up](#setting-till-up) · [API](#api) · [Errors](#errors) · [Configuration](#configuration) · [Operating till](#operating-till) · [Limitations](#limitations) · [Development](#development)

## Status

Pre-1.0. The API, events and configuration may change between minor versions. Database migrations run at startup. See the v0.14.0 [upgrade instructions](CHANGELOG.md) before upgrading from v0.13.0.

Four modules:

| Module | What it is |
| --- | --- |
| `github.com/luminyra/till` | The service, `cmd/till`. |
| [`github.com/luminyra/till/api`](api) | The protobuf API and its Go bindings. |
| [`github.com/luminyra/till/sdk/go`](sdk/go) | The Go SDK for backends, package `till`: a client, a webhook receiver, a NATS consumer, and [`usage`](sdk/go/README.md#charging-for-usage), which holds credit for a call and takes what it cost. |
| [`github.com/luminyra/till/event`](event) | The events till sends, for services that decode them without the SDK or gRPC. |

## Quick start

```sh
go install github.com/luminyra/till/cmd/till@latest
till keygen                                # a key for [secrets], which seals what till stores
till check -config deploy/till.toml        # validate the configuration, the providers and the plans
till -config deploy/till.toml              # serve
```

Then set till up in [the web console](#the-web-console): the payment providers, the apps with their backends' keys, and the plans and packs they sell. See [Setting till up](#setting-till-up).

With Stripe, in Stripe's dashboard, add a webhook endpoint at `https://<till>/stripe/webhook` for `payment_intent.*`, `checkout.session.*`, `charge.refunded`, `charge.dispute.*` and `refund.*`, and, with plans, `customer.subscription.created`, `customer.subscription.updated`, `customer.subscription.deleted`, `customer.subscription.trial_will_end`, `invoice.paid`, `invoice.payment_failed`, `invoice.finalized`, `invoice.updated` and `invoice_payment.paid`. Enter its signing secret in the console. Alipay and WeChat Pay are told where to post with every trade, under `http.public_url`, so nothing is set in their consoles but the keys. The App Store is set up as [below](#setting-it-up).

From your backend, with the [SDK](sdk/go):

```go
client, _ := till.Dial(till.ClientConfig{Address: "till.internal:9090", Key: os.Getenv("TILL_KEY")})
p, err := client.Payments.CreatePayment(ctx, &paymentv1.CreatePaymentRequest{
	CustomerId: "user-42", Purpose: paymentv1.Purpose_PURPOSE_ORDER, Reference: "order-1001",
	Amount: 1999, Currency: "USD", IdempotencyKey: "order-1001",
})
// Hand p.ClientSecret to Stripe.js; ship once payment.succeeded arrives.
```

Or over HTTP/JSON:

```sh
curl -H "Authorization: Bearer $TILL_KEY" https://till.example.com/v1/payments \
  -d '{"customer_id":"user-42","purpose":"PURPOSE_ORDER","amount":1999,"currency":"USD","idempotency_key":"order-1001"}'
```

## How it works

```
backend ──CreatePayment──▶ till ──PaymentIntent / Checkout Session──▶ Stripe
                                ──signed cashier URL / order────────▶ Alipay, WeChat Pay
customer ──pays with Stripe.js, Checkout, Alipay or WeChat──────────▶ the provider
provider ──signed webhook or notification──▶ till ──reads the payment──▶ provider
till: payment succeeded → ledger transfer → event (outbox → NATS, hail → webhook)
```

A payment is `pending` until its provider has it, then `requires_payment`, `requires_action`, `processing`, and finally `succeeded` or `canceled`. A failed attempt leaves it `requires_payment` with `failure_code`, and the customer may try again.

Inside, till's use cases are [writ](https://github.com/luminyra/writ) commands. Those that apps and providers call, such as `CreatePayment` or a Stripe webhook, talk to the provider outside any transaction: what till asks a provider for is recorded first, under till's ID, so that a retry asks for the same thing. What the provider says then runs as a change, such as `payments.ApplyIntent` or `refunds.SettleRefund`, in one transaction: it locks the payment or subscription, applies the change, whose rules are the aggregate's (a payment only moves forward, one that succeeded stays so, a subscription that ended never comes back), posts to the ledger what the change asks for, and writes the row only at the version it read, so that a webhook and a user's call that race cannot both win. The events the change records are queued for the webhook and staged in the outbox in that same transaction, by the two sinks of `writsql.CommitTo`: an event goes out if and only if its change commits. The outbox stages them without writ's own `writ-*` headers, so that messages carry till's headers only. Every command is traced and measured (`writ.call.duration`) and logged once, refusals at info.

## Payments

- **Purpose.** `ORDER` is income of the app; only backends create orders. `TOP_UP` credits the customer; users may top up themselves in the currencies and bounds of `apps[].top_up`. `SUBSCRIPTION` payments are made by till alone, one per paid invoice.
- **Flow.** The flow chooses the provider; `provider` on the payment says which took it.

  | Flow | Provider | Returns | Needs |
  | --- | --- | --- | --- |
  | `PAYMENT_INTENT` (default) | Stripe | `client_secret` | |
  | `CHECKOUT` | Stripe | `checkout_url` | `success_url` |
  | `ALIPAY_PAGE` | Alipay, `alipay.trade.page.pay` | `redirect_url`, the cashier for computers | CNY |
  | `ALIPAY_WAP` | Alipay, `alipay.trade.wap.pay` | `redirect_url`, the cashier for phones | CNY |
  | `ALIPAY_APP` | Alipay, `alipay.trade.app.pay` | `order_string`, for Alipay's SDK in a mobile app | CNY |
  | `WECHAT_NATIVE` | WeChat Pay | `code_url`, to show as a QR code | CNY |
  | `WECHAT_H5` | WeChat Pay | `redirect_url`, for phones' browsers | CNY, `client_ip` (from the gateway, for users behind one) |
  | `WECHAT_JSAPI` | WeChat Pay | `jsapi`, for `WeixinJSBridge` inside WeChat | CNY, `payer_openid`, of the official account |
  | `WECHAT_MINI_PROGRAM` | WeChat Pay | `jsapi`, for a Mini Program's `wx.requestPayment` | CNY, `payer_openid`, of the Mini Program |
  | `WECHAT_APP` | WeChat Pay | `wechat_app`, a `PayReq` for WeChat's OpenSDK in a mobile app | CNY |

  A flow of a provider the till is not configured with fails with `TILL_UNSUPPORTED`.
- **Alipay and WeChat Pay.** Their trade's `out_trade_no` is the payment's ID, and a refund's `out_request_no` or `out_refund_no` the refund's. A trade may be paid until `expire_time`, `payments.trade_timeout` after the payment was created; till closes it after. For Alipay, `success_url` is the cashier's `return_url` and `cancel_url` its `quit_url` on phones, `alipay.return_url` by default. WeChat's H5 page lasts five minutes: call `CreatePayment` again with the same key for a fresh one, and for the parameters of JSAPI, a Mini Program or an app signed afresh. Alipay makes the trade when the customer opens the cashier, or the app hands `order_string` to its SDK, so till has nothing to ask until then.
- **Apps.** A mobile app passes `order_string` to Alipay's SDK unchanged; as Alipay takes no `/`, `=` or `&` in its subject, till puts spaces for them there. For WeChat's OpenSDK it fills a `PayReq` from `wechat_app`: `app_id`, `partner_id`, `prepay_id`, `package` (`packageValue` on Android), `nonce_str`, `time_stamp` and `sign`. A Mini Program calls `wx.requestPayment` with `jsapi`'s `timeStamp`, `nonceStr`, `package`, `signType` and `paySign`. What the SDK or `wx.requestPayment` returns on the device proves nothing: wait for the payment to be `succeeded`. The Mini Program and the mobile app each have an appid of their own, which must be bound to the merchant.
- **Idempotency.** `idempotency_key` is required. The same key with the same request returns the same payment; with another request it fails with `TILL_IDEMPOTENCY_CONFLICT`. If the provider cannot be reached the payment stays `pending`: retry with the same key, or the poller submits it.
- **Metadata.** Up to 40 keys; till adds `till_payment`, `till_app`, `till_customer`, `till_purpose` and `till_reference` to Stripe's metadata. `till_payment` only finds a payment that has no PaymentIntent yet or has that one: another intent naming it is ignored.
- **Amount check.** A payment is posted only when what the provider collected matches it: a Stripe PaymentIntent that succeeded must have received the payment's amount in its currency, and an Alipay or WeChat Pay trade must be paid for them. One that does not is logged as an error and refused with `TILL_PROVIDER_REJECTED`, and posts nothing. Checkout sessions are created with Adaptive Pricing off, so that Stripe collects the payment's own currency.
- **Fees.** Stripe's fee is read from the charge's balance transaction and posted. A payment settled in another currency gets its fee reported by the reconciliation instead. Alipay's and WeChat Pay's fees are in their daily bills, and posted from them when the [bills are turned on](#the-bills-of-alipay-and-wechat-pay).
- **Accounts.** A payment is posted to the account of its provider's money: `stripe:<CUR>`, `alipay:CNY`, `wechatpay:CNY` or `appstore:<CUR>`.

## Refunds

Use the same `idempotency_key` to retry a refund. Concurrent calls can see different stages of the same refund, such as `pending` and `succeeded`. Both return its ID. Use a new key for each further refund.

Backends refund all of what is left (no `amount`) or part of it, as often as there is money left. Refunds the provider settles later, as Stripe and WeChat Pay may, stay `pending` until its webhook, its notification or the poller says `succeeded` or `failed`; Alipay refunds at once. A top-up's refund first holds the customer's credit and is refused with `TILL_INSUFFICIENT_CREDIT` when it was spent; a failed refund gives it back. Refunds made in Stripe's dashboard are recorded too, and so are [those made in the consoles of Alipay and WeChat Pay](#refunds-made-in-the-consoles-of-alipay-and-wechat-pay); they take back what is left of the credit that the payment itself bought, no other credit, and what was spent of it is written off to `adjustments`. A pack's refund made there takes back its share of the pack's credit net of what the payment's other refunds took or hold, all that is left when it refunds the rest, and records it as the refund's `credit`, so a later refund through till does not take it again.

<p align="center"><a href="https://images.luminyra.dev/luminyra/github/till/demo.webp"><img src="https://images.luminyra.dev/luminyra/github/till/demo.webp" alt="A successful 5,000-cent payment has 1,200 cents refunded and 800 pending. Another 3,000 cents can be refunded." width="760"></a></p>

## Credit

Each customer has a credit account per currency, `credit:<app>:<customer>:<CUR>`, that never goes below zero. Its currency may be the app's own, such as `PTS` for points, which nobody pays in: packs sell it.

| RPC | What it does |
| --- | --- |
| `GetBalance`, `ListEntries` | Balance, available, held, what is available split into `granted` and `purchased`, what `expiring` expires first at `next_expire_time`; and the statement, newest first, with each spend's description, grant's reason or pack's name. |
| `GrantCredit` | Credit nobody paid for, once per key, from `promotions`, expiring at `expire_time` when set. With `purchased`, credit paid for outside till, such as an opening balance moved from another system, from `opening`. |
| `SpendCredit` | Take credit under a spend ID; with `hold`, reserve it until `SettleSpend` or `CaptureSpend` takes all or part, `ReleaseSpend` returns it, or `hold_timeout` passes. |
| `SettleSpend` | End a hold by what was used: take `amount` and return the rest. 0 means 0 and returns it all, and `amount` may not be left out. |

- **What a hold ends as.** `CaptureSpend` with `amount` 0, or without one, takes the whole hold. That stays as it is for the apps that rely on it. Where the amount is computed and may be 0, call `SettleSpend`, or `ReleaseSpend` for 0.
- **Charging for usage.** When the cost is known only after the fact, as with a call to a model, the SDK's [`usage`](sdk/go/README.md#charging-for-usage) package holds, asks what it cost, takes that and survives restarts on the way. For models called through [weir](https://github.com/luminyra/weir), its [SDK](https://github.com/luminyra/weir/tree/main/sdk/go#charging-with-till) says what a call cost.
- **Lots.** Every top-up, pack and grant is a lot of credit, kept next to the ledger. Spends and holds take from the lots in a fixed order: those that expire, soonest first; then granted credit; then purchased; each oldest first. A capture of part of a hold gives back what it did not use to the lots it took last; a release or a hold that times out gives all back.
- **Expiry.** Every minute, what is left of lots that expired is posted from the customer to `expired:<CUR>`, as an `expiry` entry whose reference is the grant. Credit held when its lot expired expires when the hold gives it back.
- **Packs.** Each app lists packs: a price, and the credit it buys, in the price's currency or the app's own.

  A pack has an ID, a name, a price in a currency, the credit it buys, in that currency or one of the app's own such as `PTS`, and whether users may buy it themselves. Add it to the app in the [console](#setting-till-up).

  `ListPacks` returns them, those users may buy for users, with the flows the till takes. `CreatePayment` with `pack` makes a top-up of the pack's amount and currency, by any flow; once paid, the amount is a sale and the pack's credit is posted from `packs:<CUR>` as a lot of purchased credit. A refund of a pack's payment takes back its share of the credit, all that is left for the last refund, and is refused when the customer spent it.

## Subscriptions

This section is of the subscriptions that Stripe bills; those that customers pay with Alipay or WeChat Pay are [prepaid](#prepaid-subscriptions), and those that they make in an app are in [the App Store](#subscriptions-in-the-app-store). A till with none of them fails `SubscriptionService` with `TILL_UNSUPPORTED`. Each app lists its plans:

A plan has an ID, a name, a recurring price at Stripe, a trial of up to 730 days, and whether users may subscribe themselves. Add it to the app in the [console](#setting-till-up).

till reads each plan's amount, currency and interval from Stripe's Price, at start and every hour; `ListPlans` returns the plans it could price. `till check` reads the prices too and fails on a price that is missing, inactive, one-time or without a fixed amount; when Stripe cannot be reached, it says so and skips them.

| RPC | What it does |
| --- | --- |
| `ListPlans` | The app's plans; users see those with `user_selectable`. |
| `CreateSubscription` | Subscribes a customer, once per `idempotency_key`. `PAYMENT_INTENT` (default) returns the first invoice's `client_secret` for Stripe.js; `CHECKOUT` returns `checkout_url`. Users subscribe themselves to `user_selectable` plans; only backends set `trial_days` (a negative value means no trial). Without it, a customer gets the plan's trial [once](#one-trial-for-each-customer). |
| `GetSubscription`, `ListSubscriptions`, `ListInvoices` | Read subscriptions and their invoices, newest first; users read their own. |
| `CancelSubscription` | Ends it now, or with `at_period_end` when the period ends. |
| `ResumeSubscription` | Undoes a cancellation at the period's end. |
| `PaySubscription` | Asks for the payment of a period of a [prepaid subscription](#prepaid-subscriptions), once per `idempotency_key`. |
| `ChangeSubscription` | Moves it to another plan of the same currency, prorated as Stripe prorates, once per `idempotency_key`. A plan that costs more takes effect [once the difference is paid](#changing-to-a-plan-that-costs-more). |

A subscription is `pending` until Stripe has it, then `incomplete` until the first invoice is paid, `trialing` or `active`, `past_due` or `unpaid` while an invoice is not paid, and finally `canceled` or `incomplete_expired`. till keeps one Stripe customer per app and customer.

Stripe's subscription and invoice, read from its API, are the truth: a subscription that ended never comes back, and an invoice moves only from open to paid, void or uncollectible, so late or repeated webhooks change nothing. Each paid invoice becomes a `SUBSCRIPTION` payment whose `reference` is the subscription's ID, posted to `sales` with its fee as an order is. It can be refunded, and the reconciliation matches its charge. The poller asks Stripe about subscriptions that wait for something and about open invoices.

#### One trial for each customer

A plan's trial is for a customer's first one in the app: who had a trial of any plan, at Stripe or in the App Store, or has a subscription that may still start one, such as an open checkout, subscribes without. A checkout that was canceled or expired unpaid does not count. `ListPlans` returns `trial_days` all the same. A backend that sets `trial_days` gives another trial. till knows customers by their ID: who signs up again is another customer.

#### Changing to a plan that costs more

Stripe charges the difference for the rest of the period at once, with the payment method on file, and makes the change when it is paid. Until then `ChangeSubscription` returns the subscription with its old plan, an open invoice and a `client_secret`, with which the customer confirms the payment or pays with another card; `subscription.updated` tells of the new plan. A change that is not paid within 23 hours, or before the period ends, comes to nothing: ask again with a new `idempotency_key`. Stripe does this for cards, wallets and [some other methods](https://docs.stripe.com/billing/subscriptions/pending-updates), and refuses the change for the rest, such as SEPA Direct Debit. A change to a plan that costs no more, for as long a period, is made at once. What it saves goes to the customer's [invoice balance](https://docs.stripe.com/billing/customer/balance) at Stripe, and their next invoices in the app use it, such as that of a change back or of another subscription. While the period is not paid, or something else waits for the next invoice, it waits for that invoice too.

A customer may have several subscriptions at Stripe, unless the app sells subscriptions in the App Store: then they have [one](#one-subscription-for-each-customer).

### Prepaid subscriptions

Alipay and WeChat Pay charge nobody by themselves here, so the customer pays each period. Such a plan has a price of its own in CNY, set in the console, for a number of days, weeks, months or years, three years at most; it has no Stripe price. `ListPlans` returns it with `prepaid` and the `flows` that can pay it now. It needs nothing but the merchant accounts that take single payments; the automatic deductions of Alipay and WeChat Pay, which need contracts of their own, are not used.

1. `CreateSubscription` with one of the `flows` returns the subscription, `INCOMPLETE`, with its `payment`: show that to the customer as any [payment](#payments). With a trial it is `TRIALING`, and nothing is paid. A customer of an app has one subscription when it is prepaid: another fails with `TILL_SUBSCRIPTION_EXISTS`.
2. Once it is paid the subscription is `ACTIVE` until `current_period_end`. An unpaid one ends, `INCOMPLETE_EXPIRED`, when its payment expires after `payments.trade_timeout`.
3. Within three days of the end comes `subscription.expiring`, once: remind the customer. `PaySubscription` asks for the next period, at the plan's price of that day, by the same provider or the other. It begins where the one before ends, however early it is paid. Months keep the day of the first one, in China's time: from 31 January to 28 February and then to 31 March.
4. At the end a subscription without a payment under way is `CANCELED`, within a minute, and never comes back: the customer subscribes again. With one under way it is `PAST_DUE` until that is paid or expires.

`PaySubscription` also

- pays the first period in another way, such as with WeChat Pay after all. The payment before is canceled at its provider first; if it was just paid, the subscription is returned as it is then, and nothing more is asked for.
- changes the plan, with `plan_id`. The new plan takes the place of the old as soon as it is paid, with a whole period from then on, and costs less what is left of the periods paid before. One that costs no more than that is refused: change when the period is over.

`CancelSubscription` ends it at once, without a refund, and cancels its open payment; with `at_period_end` it only cancels that payment, since nothing renews by itself. `ResumeSubscription` and `ChangeSubscription` fail with `TILL_UNSUPPORTED`. Each period has an invoice and a `SUBSCRIPTION` payment. A refund leaves the subscription as it is: cancel it too when it should end. Money that a provider reports after the subscription ended buys nothing; the overview of the console lists that payment to be refunded.

## The App Store

Apple takes the money for what is sold inside an app, with StoreKit, in the app. till starts nothing there: it learns of a purchase afterwards, from the app and from Apple, and then reads it from Apple's [App Store Server API](https://developer.apple.com/documentation/appstoreserverapi), which is the truth.

```
app  ──GetAppStoreAccount──▶ till: the customer's account token, the products
app  ──Product.purchase(options: [.appAccountToken(token)])──▶ StoreKit, Apple
app  ──SubmitAppStoreTransaction(jwsRepresentation)──▶ till ──Get Transaction Info──▶ Apple
Apple ──App Store Server Notification V2──▶ till ──the same──▶ Apple
till: payment succeeded → ledger, credit → event; the app calls transaction.finish()
```

| RPC | What it does |
| --- | --- |
| `GetAppStoreAccount` | The customer's `app_account_token`, a UUID that is theirs for good; the `products` to ask StoreKit for, with the pack and credit or the plan each sells; the `environment` till takes; and `open_subscription_id`. |
| `SubmitAppStoreTransaction` | Takes the `jwsRepresentation` of a StoreKit transaction and returns the `payment` of a pack or the `subscription`. Handing it in again returns the same. |

What the app does:

1. Read `GetAppStoreAccount` before it sells. Do not sell when the app's `AppTransaction.environment` is not till's `environment`, nor a subscription while `open_subscription_id` is one that is not the App Store's.
2. Give the token to every purchase. It is how till knows whose a transaction is; one without a token is nobody's and is refused.
3. Hand in each transaction, those of `Transaction.updates` and `Transaction.unfinished` too, and call `finish()` once till has answered. On `TILL_PROVIDER_UNAVAILABLE` try again later. On `TILL_FORBIDDEN` the purchase was made by another customer of the app on the same device: leave it unfinished for them.

till accepts a transaction only when its JWS is signed with ES256 by a certificate that goes back to one of [Apple's root certificates](https://www.apple.com/certificateauthority/), which are built in and never taken from the message, through certificates with Apple's marker extensions, valid now and, as Apple's OCSP responder says, not revoked: the checks of Apple's own [App Store Server Library](https://github.com/apple/app-store-server-library-node). Its bundle ID and environment must be the app's. Then the transaction that Apple's API gives counts, not the one handed in.

- **Once.** A transaction is recorded under its ID, with a lock and a unique index over every app, so that it credits once however often, from wherever and at the same time it arrives. Handed in by another customer, it fails with `TILL_FORBIDDEN` and does not say whose it is.
- **Packs.** A pack's App Store products are consumables that sell it. The payment is a `TOP_UP` with flow `APP_STORE`, of what the customer paid in their storefront's currency, not the pack's `amount`; it credits the pack's `credit` for each of the transaction's quantity. `user_selectable` does not matter there: Apple sells a product to anyone. Free with an offer code, it credits all the same, with an amount of zero.
- **Amounts.** Apple gives prices in [thousandths of the currency's unit](https://developer.apple.com/documentation/appstoreserverapi/price); till keeps the smallest unit, as Stripe counts it: 1990 USD is 199 cents, 300000 JPY is 300.
- **Refunds.** Only Apple refunds: `RefundPayment` fails with `TILL_APP_STORE_MANAGED`, and customers ask in the app or at [reportaproblem.apple.com](https://reportaproblem.apple.com). till records what Apple gave back, in part or in full, as an external refund, and takes back the credit as [other external refunds](#refunds) do: what is left of the pack's credit is taken. For what was spent already no other credit is, the money is still booked as refunded, and a warning is logged. When Apple reverses a refund after a dispute, the refund becomes `CANCELED`, `refund.failed` tells of it with the reason `refund_reversed`, and the credit it took is given back.

### Subscriptions in the App Store

A plan's App Store products are auto-renewable subscriptions of the app's one subscription group; a plan may have a Stripe price too, or only those. `ListPlans` lists the plans that Stripe prices; the products of the App Store are in `GetAppStoreAccount`, and StoreKit has their prices.

A subscription's state is that of [Get All Subscription Statuses](https://developer.apple.com/documentation/appstoreserverapi/get-all-subscription-statuses):

| The App Store says | till's status | The customer |
| --- | --- | --- |
| 1, active, in a free trial | `TRIALING` | has the service |
| 1, active | `ACTIVE` | has the service |
| 4, in the Billing Grace Period | `PAST_DUE` | keeps the service while Apple tries to collect, when the grace period is on in App Store Connect |
| 3, in billing retry | `UNPAID` | has not paid; Apple tries for up to 60 days, after which it is active again or expired |
| 2, expired | `CANCELED` | has no service |
| 5, revoked, as by a full refund | `CANCELED` | has no service |

- **Renewals.** Every transaction that charged a period becomes an invoice, `PAID`, with its `SUBSCRIPTION` payment; a free period has an invoice of zero and no payment. An upgrade takes effect, and is charged, at once and changes the plan; a downgrade does at the next renewal, and until then nothing shows it.
- **It ends for good.** A canceled subscription never comes back, as everywhere in till. When the customer subscribes again, or Apple reverses the refund that revoked it, it is a new subscription with the same `app_store_original_transaction_id`.
- **Theirs to change.** `CancelSubscription`, `ResumeSubscription` and `ChangeSubscription`, by backends and in the console alike, fail with `TILL_APP_STORE_MANAGED`: a server cannot do it at Apple. Send the customer to the subscription's `manage_url`, [apps.apple.com/account/subscriptions](https://apps.apple.com/account/subscriptions), or show `AppStore.showManageSubscriptions(in:)`. `cancel_at_period_end` is true once they turned the renewal off.
- **Another customer.** An Apple Account has one subscription in a group. When it subscribes with the token of another customer of the app, the first customer's subscription ends in till and the other's begins.

#### One subscription for each customer

In an app that sells subscriptions in the App Store, a customer has at most one that has not ended, wherever it is billed. till enforces it in the transaction that starts one, under a lock of the customer, so that two started at once leave one:

- `CreateSubscription` fails with `TILL_SUBSCRIPTION_EXISTS` while there is another, also one at Stripe that waits for its first payment: cancel that first.
- A purchase in the App Store ends the customer's subscriptions at Stripe that were never paid. Beside one that was paid it is refused with `TILL_SUBSCRIPTION_EXISTS`. **Apple has the customer's money then**, and till cannot give it back: check `open_subscription_id` before selling. till logs an error; when the subscription at Stripe ends, handing the transaction in again starts the App Store's.

Apps that sell no subscriptions in the App Store are as they were.

### What is missed

Apple sends a notification that till did not take five times more, over six and a half days, but [only once in the sandbox](https://developer.apple.com/documentation/appstoreservernotifications/responding-to-app-store-server-notifications). Every `payments.poll_after` till also reads Apple's [notification history](https://developer.apple.com/documentation/appstoreserverapi/get-notification-history) for those it did not take, from where it last read without a failure, up to 180 days back. The poller reads subscriptions whose period is over or whose payment failed, and the others once a day, with their whole new history. The daily reconciliation reads back the App Store payments of its days, records refunds, and reports `amount_mismatch` and `status_mismatch`.

### The books

`appstore:<CUR>` holds what customers paid Apple, taxes included, less what Apple gave back: `sales` gets the full price. Apple's commission, the taxes it withholds, currency conversion and its payouts are in no answer of the API but only in the [financial reports](https://developer.apple.com/help/app-store-connect/getting-paid/download-financial-reports) of App Store Connect, monthly, and Apple says [not to use the API's prices for revenue](https://developer.apple.com/documentation/appstoreserverapi/jwstransactiondecodedpayload). So till posts no fee for these payments (`fee` stays 0, which means unknown, not free) and no payout, and the balance of `appstore:<CUR>` only grows. Take proceeds from Apple's reports, not from till.

### Setting it up

In the console, first enter the app's bundle ID, its Apple ID and the subscription group of its plans under the app. Then set up the App Store under the payment providers with an In-App Purchase key (App Store Connect → Users and Access → Integrations → In-App Purchase): its issuer ID, key ID, `.p8` file and environment. Last, give the packs and plans the products that sell them.

In App Store Connect, set the app's App Store Server Notifications URL, **version 2**, to `https://<till>/appstore/notify`. Before a key is saved, and with `till check`, till proves that Apple takes it for each bundle ID; it cannot check product IDs or the group.

**A till is of one environment.** Purchases of TestFlight, developers and App Review are in the sandbox, where nobody pays, also in the version that is later released. A production till refuses them, so that they never become real credit. Run a second till with its own database and the environment sandbox, set its URL as the sandbox URL in App Store Connect, and have the app choose by `AppTransaction.environment`; without it, App Review cannot complete a purchase.

### Testing with a real app

The tests and the official App Store sandbox follow Apple's documentation; only the sandbox proves that Apple does. Before going live, with a sandbox till that Apple reaches, an app with the products in App Store Connect, and a [Sandbox Apple Account](https://developer.apple.com/help/app-store-connect/test-in-app-purchases/overview-of-testing-in-sandbox):

1. `till check -config sandbox.toml` says `appstore ok`.
2. Buy a pack with the token of `GetAppStoreAccount` and hand it in: one payment, of the storefront's price, and the credit once. Hand it in again, and as another customer.
3. Buy another and do not hand it in: Apple's notification credits it (`till.provider.notifications` with `provider=appstore`).
4. Stop till, buy, start it: within `payments.poll_after` it is credited from the history.
5. Subscribe, let it renew (a month lasts minutes there), upgrade, downgrade, turn the renewal off at `manage_url`, let it expire, and subscribe again. Compare each state with the table above.
6. Turn on Billing Grace Period and failing renewals for the account, and see `PAST_DUE`, `UNPAID` and the recovery.
7. Ask for a refund with `beginRefundRequest(in:)`, and see the refund and the credit taken back; also once the credit was spent.
8. Compare `appstore:<CUR>` after the first month in production with Apple's financial report.

## Deleted customers

A customer of till is a user of the app at [ward](https://github.com/luminyra/ward), or one of its machines, under the same ID. When ward deletes them, till stops charging them. It hears of it over NATS, with `ward.events`, by webhook, with `ward.webhook`, or both; with neither it logs a warning at the start and goes on charging. ward sends an event for each app, and each app's customer is closed by itself. An event that comes twice, late, or before the customer's first request does the same.

From then on, `CreatePayment`, `CreateSubscription`, `ResumeSubscription`, `ChangeSubscription`, `GetAppStoreAccount`, a new `SpendCredit` and a new `GrantCredit`, also from the console, fail for the customer with `TILL_CUSTOMER_DELETED`. Reading, canceling and refunding go on, and so does a request repeated under its key. What the customer paid stays paid: nothing is refunded by itself, and the ledger, the payments and the balance are kept.

| What the customer has | What till does |
| --- | --- |
| A subscription at Stripe whose period is paid, or in its trial | It ends with its period, and is not charged again, also when something else that was invoiced within the period is not paid: that invoice is voided. Pending invoice items, such as what a change of plan added, are deleted: Stripe would charge them at the end. |
| One at Stripe whose period is not paid, or not begun: `incomplete`, `past_due`, `unpaid`, a draft or open invoice | It ends at once, and the invoice is voided or held. |
| A payment under way at a bank, of an order or an invoice | The bank decides. till waits for it, and ends the subscription with its period meanwhile. |
| A payment or a checkout that is not paid | It is canceled, at Stripe, Alipay or WeChat Pay. One paid just before stays paid. |
| Credit held by a spend | The hold is released. Settling or capturing it later fails with `TILL_SPEND_CLOSED`. |
| A subscription in the App Store | Only the customer can end it: see below. |

Nothing recurs at Alipay and WeChat Pay: a [prepaid subscription](#prepaid-subscriptions) ends with the time that is paid, and its open payment is canceled.

till does this right after the event and again until nothing is left, however long a provider is away: each customer has a row in `customer_closures`, tried again after 30 seconds, then ever later, up to 15 minutes apart, by whichever replica comes first. A customer is settled at the earliest ten minutes after the event, by a look that finds nothing, so that what Stripe was making in that moment is found too. All of the customer's subscriptions at Stripe are ended, also those made in Stripe's dashboard, and one that is resumed there later is ended again. `GET /closures` on the internal listener lists who is not settled, and why; `till.closures` counts the looks by `outcome`, and a failure is logged as an error once the customer has waited for an hour. A subscription of a provider that was taken out of the configuration cannot be ended, and stays in the list.

**When a person has to look.** till may have a subscription, a checkout or a payment as open that Stripe says it does not have. Then till has the key of another Stripe account, or it was removed there. Trying again does not help, and calling it done could have the customer charged once the key is right again. So the customer stays in `GET /closures` with a `reviewTime` and what is missing in `lastError`, an error is logged, and till looks again once a day and whenever it starts. Put the key right and restart till, and the rest goes by itself. Make sure first that the key is the right account's: with the wrong one, everything looks missing, and who is settled then goes on being charged by the right one. If it is, and nothing there charges the customer, settle them:

```sh
till customer settle shop CUSTOMER... -config till.toml        # why each waits; changes nothing
till customer settle shop CUSTOMER... -yes -config till.toml
```

Should Stripe tell of a subscription of theirs that renews after all, till ends it as before.

**When ward deletes an app**, with `app.deleted`, till asks ward whether the app is gone, and then turns the app off, deletes the keys of its backends and closes every one of its customers as above, so that nothing is sold for it and nobody is charged for it any more. **What was paid stays**, and so does the app, turned off, with its plans and settings: payments, refunds, invoices and the ledger are records that you may have to keep, and refunds go on from the console. The app's webhook, if it is on, still hears how its subscriptions end; turn it off if nobody listens there. Only an app that no customer ever used is deleted. The audit log has it by `ward`. The event comes over NATS, and to a webhook of ward's own configuration, whose secret goes in `ward.webhook.secrets`; the app's own webhook at ward cannot hear of it. till may also have missed the event, as when it was down for longer than ward's stream keeps it, 7 days, or hears of none: every hour, each replica asks ward which of the apps it still has, and one that is missing for 24 checks in a row, about a day, is turned off in the same way. The first miss is logged as a warning with the app, and a restart starts the count again. While ward does not answer, nothing counts, and when most apps are missing, or the console's own app, nothing is removed and the log has an error each time: ward may then be the wrong one, or run on old data.

**Deletions that till never heard of** go on being charged: those from before you turned `ward.events` or `ward.webhook` on, and those of an outage longer than ward keeps its events, 7 days in NATS by default and 72 hours for a webhook. till finds them by asking ward about all its customers, one app at a time. Do it once after turning either on, and after such an outage. Give it a secret key of the app at ward that only reads, `rk_`, in the app's settings in the console, which `till customer close` alone uses. ward has to confirm that it is the app's and only reads before till saves it, so ward has to be up then. A full key, `sk_`, is refused, since it could give a user of the app any role:

```sh
till customer close shop -config till.toml        # who was deleted, and what each still has; changes nothing
till customer close shop -yes -config till.toml   # asks again, and closes them, for good
```

IDs after the app limit it to these. It does what the event would have done, the tills that serve end the rest within half a minute, and it can be repeated. Nothing opens a closed customer again.

It takes nobody for deleted whom ward does not say to be gone, by the [rules all services share](https://github.com/luminyra/ward/tree/main/sdk/go/leavers):

- ward has to confirm that the key is this app's. A full key, `sk_`, that an earlier till stored is not used: replace it in the console; `till check` finds it, and asks ward about the others. till asks at `ward.origin`, or else `auth.issuer`.
- Only an ID as ward makes them is asked about: a UUID in lower case, or `machine_` and one. Others, such as an app's own `guest-7`, are left alone.
- Only ward's own answer `USER_NOT_FOUND` or `MACHINE_NOT_FOUND` counts. Any other answer leaves the ID unclear: it is named, nothing is done about it, and the command exits with 1. Run it again.
- When ward knows not a single one of the app's customers, it stops, also for IDs you name, since then more likely something else is wrong.
- When somebody whom ward does not have was made after everyone whom it has, it lists them and stops: ward may run on old data. If it does not, and it was the newest who left, name their IDs to close them.
- An ID that till has nothing of is skipped, and an app that it does not serve is refused.

**After ward was restored from a backup, do not use `-yes`** before you compared the lines, which say when each ID was made: ward does not know who signed up between the backup and the restore, and they are not deleted. Once somebody signs up at the restored ward, the check of when they were made no longer notices. Nor use it with the address of a ward that is not the live one, such as a copy for tests.

`POST /closures` on the internal listener closes one customer without asking ward, for a program that knows of the deletion: `{"app":"shop","customer":"…"}` as `application/json`, with a `deleteTime` that is not in the future if you know it. It says whether that was news, and answers 404 for a customer till has nothing of.

**The App Store.** Apple lets nobody but the customer cancel, so tell them before they delete their account:

1. Before the deletion, list the customer's subscriptions. For each with `provider` `appstore` that is neither ended nor has `cancel_at_period_end`, say that Apple goes on charging, and show `AppStore.showManageSubscriptions(in:)` or open its `manage_url`.
2. After the deletion, till sends the app `subscription.cancellation_needed`, whose subscription has the `manageUrl`: at once, and again each time Apple charges the customer or they turn the renewal on. What Apple charged is recorded as before.

**The first step is not optional.** Once the account is deleted there is no way to write to them, unless the app keeps an address of its own: ward's `user.deleted` has the user's ID alone, and bell sends nothing to a user who was deleted. To remind them after the deletion, only an address that the app itself kept, and that they agreed to being used for this, will do. A client integration should refuse to delete an account while its user has not confirmed these subscriptions.

## Pushes

With `push.enabled`, till tells a customer's connected devices at once when their credit, a payment or a subscription changes. It delivers through [pier](https://github.com/luminyra/pier)'s SDK, over pier's routes and node inboxes in NATS, to user `<app>:<customer>`, with a moor `Push` frame whose payload is protobuf:

| Command | Payload | When |
| --- | --- | --- |
| `service<<16 \| 1` | `BalancePush` | A top-up, grant, spend, hold, capture, release, expiry or top-up refund changed the balance. |
| `service<<16 \| 2` | `PaymentPush` | A payment changed. |
| `service<<16 \| 3` | `SubscriptionPush` | A subscription changed. |

till opens pier's routes bucket read-only and never creates it: until a pier node has created it, pushes are dropped and the SDK binds again later, so till's NATS user needs only to read the bucket and publish to the node inboxes.

`service` is `push.service`, 16 by default, which pier must not route to a backend. Client secrets, `jsapi`, `order_string` and `wechat_app` are left out. Pushes are sent after commit, at most once and best effort: one that cannot be delivered is dropped, and a client reads the state again when it reconnects.

## Events

| Type | When |
| --- | --- |
| `payment.succeeded` | A payment was paid. |
| `payment.failed` | An attempt to pay failed. |
| `payment.canceled` | A payment was canceled, expired or abandoned. |
| `payment.disputed` | The customer disputed the charge. |
| `refund.succeeded`, `refund.failed` | A refund settled; `refund.failed`, with the status `canceled`, also when the App Store [reversed](#the-app-store) one that had succeeded. |
| `subscription.created` | Stripe has the subscription, or till learned of one in the App Store. |
| `subscription.updated` | Its status, plan, period, trial or cancellation changed. |
| `subscription.canceled` | It ended: canceled or never paid. |
| `subscription.trial_ending` | Its trial ends within three days, as Stripe warns, and it is still trialing: remind the customer. Once per warning. |
| `subscription.expiring` | The paid time or the trial of a [prepaid subscription](#prepaid-subscriptions) ends within three days: remind the customer to pay for the next period. Once for each end. |
| `subscription.cancellation_needed` | A [deleted customer](#deleted-customers) has a subscription in the App Store that goes on: ask them to cancel it. When they are deleted, and each time Apple charges them. |
| `invoice.paid` | An invoice was paid; with `data.payment` when there was money to pay. |
| `invoice.payment_failed` | An attempt to pay an invoice failed. |

Each event is staged in the transaction of the change it tells of, and carries the payment or subscription as that change left it. Bodies are `{"type","timestamp","data"}`, as those of Luminyra's other services, with names in camel case; `data` has the `appId`, the customer as `userId`, and `data.payment` and, for refunds, `data.refund`; subscription events carry `data.subscription`, invoice events `data.invoice` and `data.subscription`; see [`event`](event). On NATS they are published to `till.events.<app>.<type>` in stream `TILL_EVENTS`, which till creates when it is missing, also when it is deleted while till runs, with `events.enabled`, with dove's `Dove-Id`, the event's ID, which is the `webhook-id` header of a webhook, and `Dove-Key`, the payment's ID (the subscription's for subscription and invoice events), which keeps one payment's events in order, and the headers `Till-Event-Type`, `Till-App-Id` and `content-type`. Subscribe to `till.events.<app>.>` for one app's events; a character of the app's ID other than a letter, a digit, `-` or `_` is written as `%XX`, such as `shop%2Eeu`. [dove](https://github.com/luminyra/dove#let-an-app-read-its-own-events-alone) describes the NATS permissions that let an app read its own alone. Webhooks go to `apps[].webhook.url` when `apps[].webhook.enabled` is set, filtered by `types`, retried with backoff for `webhooks.lifetime`. Both deliver at least once.

## Reconciliation

Every day at a time in UTC, `03:00` by default, till reconciles the days before, 3 by default, of Stripe's balance transactions. Both are [set in the console](#rules), or else by `reconciliation.at` and `reconciliation.days`. Each date has one run, on one replica, however the time is changed:

- charges are matched to payments, and a payment whose webhook was lost is settled from its charge; an invoice's charge is matched to its subscription payment the same way;
- late fees are posted; `fee_mismatch`, `amount_mismatch`, `status_mismatch` and `currency_conversion` are reported;
- refunds are matched to refunds;
- payouts are posted to `bank`, other movements such as dispute withdrawals to `adjustments`;
- payments that succeeded with no balance transaction are reported.

With Alipay or WeChat Pay, it reads back the trade of each of their payments made on those days: one paid whose notification was lost is settled and posted, and one that the provider says otherwise of, or of another amount, is reported as `status_mismatch` or `amount_mismatch`. Fees and withdrawals are in their bills, which are read when turned on.

### The bills of Alipay and WeChat Pay

With `alipay.bills` or `wechatpay.bills` turned on, till then downloads that provider's bills of the same date, which are of a day of China (UTC+8): Alipay's trade bill (`trade`) and account bill (`signcustomer`), or WeChat Pay's trade bill (`ALL`) and the fund flow bill of the merchant's basic account. It proves each file, WeChat Pay's by the SHA1 in its signed answer, Alipay's by the signed URL at its own host over https, and reads it strictly: every column it needs, every amount to the fen and the totals must be right, or nothing of the bill is used. Then:

- payments are matched, and one the bill proves paid is settled if it was not; its fee is posted to `fees` and becomes the payment's `fee`;
- refunds are matched, those made in the provider's console are recorded, and what the provider gave back of the fee, once the refund succeeded, is posted from `fees`; the payment's `fee` stays what it was;
- withdrawals and deposits are posted to `bank`, any other movement to `adjustments`, and the latter reported;
- payments and refunds that succeeded that day but are in no bill are reported.

Every transfer has the ID of the payment, refund or movement it is about, and `bill_entries` notes each payment and refund when its fee is posted, so a bill read again, by one replica or two, posts nothing twice.

| Problem | Meaning |
| --- | --- |
| `bill_unavailable` | The bill is not made yet, could not be fetched, or is empty though till took payments or refunded that day. WeChat Pay makes bills after 10:00 in China and Alipay by about 9:00, so keep the time at `02:00` UTC or later. |
| `bill_invalid` | The bill could not be proved or read, as when the merchant account still has WeChat Pay's old format; nothing of it was posted. |
| `provider_unusable` | The settings of the provider could not be used, as after the key of `[secrets]` was lost, so that nothing of the day was compared with it. Enter them again. |
| `refund_unsettled` | A refund in the bill has not settled yet, and its fee waits; or one made in the console could not be read from the provider, or may be one already recorded, and is not recorded yet. |
| `refund_exceeds_payment` | A refund made in the console is of more than is left of the payment. It is not recorded. |
| `unknown_trade`, `unknown_refund` | An order that is not one of till's, as when the merchant account is shared. Nothing is posted for it. At most 50 of each are listed. |
| `amount_mismatch`, `status_mismatch`, `fee_mismatch` | The bill and till, or the bill and the provider's API, disagree; what till has posted stays, and a console refund in question is not recorded. Alipay closes a trade refunded in full, so the reconciliation that first finds such a console refund also reports the payment's `status_mismatch`, once. |
| `settlement_mismatch` | The provider settles less than the order's amount, as for a coupon the merchant pays for. The fee is posted; the difference is not. |
| `missing_in_bill`, `repeated_in_bill` | A payment or refund that succeeded but no bill has, or one that a bill has again. |
| `adjustment` | A movement posted to `adjustments`. |
| `unknown_movement`, `movement_conflict` | A movement of one of till's orders of a kind till does not know, a fee of an order that the trade bill does not have, or one posted before with other contents; not posted. |

### Refunds made in the consoles of Alipay and WeChat Pay

A refund that someone makes in the provider's console, not through till, reaches till in two ways: by the provider's notification, when it sends one to the payment's notify URL, and by the bill of its day. Either way till asks the provider's API about it by the provider's own number, `out_request_no` or `out_refund_no`, and records it once under that number, whichever comes first and however often. From there it is a refund like any other: it counts against what is left to refund, posts `refunds`, takes back credit as [above](#refunds), and sends `refund.succeeded`; one that WeChat Pay has not settled is `pending` until the poller sees it settle. till never asks a provider to make or repeat such a refund.

- Alipay's query is made for refunds asked for by the API. A refund it does not know is recorded from the bill, which is proved, unless a refund of the same amount that no bill has yet may be the same one; then it is `refund_unsettled`.
- Alipay's bill may have no number for a refund. The first of a payment is recorded under the payment's ID; till cannot tell others from it, so they are reported as `repeated_in_bill` and not recorded.
- A closed WeChat Pay refund moved no money and is not recorded.

The daily job reads the bills of a day with `bill_unavailable`, `bill_invalid`, `refund_unsettled` or `provider_unusable` again, beyond the days that each run takes, for 85 days, and those of days since the first reconciled that were left out, as when till was down: the providers keep them for about three months.

### Running a day

Running a day again posts nothing twice. `GET /reconciliations` on the internal listener lists the latest days with their problems; `POST /reconciliations?day=YYYY-MM-DD` reconciles a day now. The [console](#the-web-console) does both.

## The web console

[Deck](https://github.com/luminyra/deck) provides the Payments pages at `#/till` in English and Simplified Chinese.

| Page | What it has |
| --- | --- |
| Overview | What wants a look: open disputes, past-due subscriptions, pending refunds and the problems of the last reconciliation. Volume, payments, refunds and fees by currency and provider over 7, 30 or 90 days. |
| Payments | Search by the ID of a payment, customer, refund or dispute, by reference or by the provider's IDs, and by state, provider, app, currency and date. A payment has its timeline, refunds, disputes and ledger entries. **Refund** in full or in part. |
| Subscriptions | With their invoices. **Cancel** at the period's end or now, and **resume**. |
| Credit | Customers' balances, lots and statements. **Grant** credit, which may expire. |
| Disputes | What Stripe tells of each: reason, state and when evidence is due. They are answered in Stripe's dashboard. |
| Reconciliation | Each day's result and problems. **Run again**. |
| Ledger | till's accounts, their balances and entries, read-only. |
| Audit log | Who changed what, when, why and with what outcome. |
| Apps | Which apps of ward till serves, with their plans, packs, webhook, top-ups and backend keys. |
| Payment providers | The merchant account of each, its keys and their versions, and the address it posts to. |
| Payment rules | The currencies of new payments, and when the daily reconciliation runs, of how many days. |

Operators sign in at [ward](https://github.com/luminyra/ward) by OpenID Connect with Deck's operator app. Name that app in till's configuration.

```toml
[admin]
console_app = "pay-console"                             # its ID in ward; not an app that till serves
# cors_origins = ["https://deck.example.com"]           # for direct cross-origin API calls
```

The admin API that the console calls is JSON over HTTP on `admin.addr`, apart from the API of the apps: a till key, an identity header or the token of an app's user opens nothing there. Every call needs an unexpired access token that ward issued to a person, not a machine, for `console_app`, with one of `admin_roles`, `settings_roles` or `viewer_roles`. Refunds, grants and cancellations need one of `admin_roles`, and changes of the providers, the apps, what they sell and the rules one of `settings_roles`; neither includes the other, so give both to who does both. A role taken away counts once the access token, which ward issues for minutes, is renewed. Its shapes serve this console and may change with it; the apps' API is for programs.

Deck uses these admin endpoints to set up an existing Ward app in Till. The payment settings and their existing `/v1/apps` routes stay available.

| Request | Result |
| --- | --- |
| `GET /v1/admin/apps` | Lists `apps` with `appId`, `enabled` and an optional `problem`. Any console role may read it. |
| `POST /v1/admin/apps` with `{"appId":"shop"}` | Enables a new app in Till. Requires a settings role. An app already served returns HTTP 400. |
| `POST /v1/admin/apps/shop:setWardKey` with `{"key":"rk_…"}` | Saves the app's read-only Ward key. An empty key removes it. Requires a settings role. |

Both writes return `{"appId":"shop"}` on success. No key is returned.

- **Once.** A refund and a grant carry an idempotency key; the same key with other contents is refused. Canceling, resuming and running a day again may be repeated.
- **Audited.** A refund and a grant need a reason, and canceling and resuming may have one. Every change is recorded with the operator's user ID and name, the request ID and the address it came from, by [wake](https://github.com/luminyra/wake) in the table `wake_events`, which refuses updates. A refund or a grant commits together with its record. Canceling and resuming ask Stripe first and running a day takes a while, so those are recorded as `pending` before they start and as `success`, with the change, or `failed` after; a `pending` one with nothing after it was cut short.
- **Reasons.** The reason of a grant is also the note of its ledger entry, which the customer's app may show in `ListEntries`.
- **Sandbox and test payments.** Use official provider test accounts and test payment methods, or [simulated payments](#simulated-payments). The console says so on every page and names the configured test environment, and till logs a warning when it starts. `GET /v1/me` lists them as `test_providers`. Give a till that takes real money a database of its own: nothing in the ledger tells the two apart.
- **Disputes** are read from Stripe when a `charge.dispute.*` event arrives, once a day while they are open, and when a reconciliation comes across one. A restricted Stripe key needs permission to read disputes; without it, payments are still marked as disputed and till logs a warning.

Set `TILL_SERVER` on [Deck](https://github.com/luminyra/deck#deploy) to the admin listener (`admin.addr`), such as `http://till:8081`. If till uses a separate Ward app, set `TILL_APP` to its ID on Deck as well.

## Setting till up

The payment providers, the apps, the plans and packs they sell, and the [rules](#rules) are in the database and changed in the console. A change holds for every replica within about a second, without a restart. What is under way ends with the settings it began with.

- **Secrets** are sealed with the key of `[secrets]` before they are stored, together with the settings beside them: who can only write to the database cannot have them sent to another address. They can be replaced but not read back: the console shows how one ends. The keys and signing secrets that till makes are shown once.
- **Checked first.** Before the settings of a provider are saved, till asks the provider whose account they are of and whether real money moves, without a transaction. What the provider does not take is not saved. WeChat Pay gives no way to check the APIv3 key.
- **A restricted Stripe key** needs to read refunds, subscriptions, customers and Checkout Sessions too: till looks there before it asks again for what Stripe did not answer, and waits while it may not.
- **One account.** Only the account that took a payment can refund, cancel and reconcile it. Once anything is recorded with a provider, its keys can be replaced by others of the same account, and those of another account are refused with `TILL_ACCOUNT_IN_USE`: start another till for that one.
- **All test or all live.** The test mode and the live mode of a Stripe account are two accounts to till, though they have one ID. A till never mixes accounts where money moves with test accounts or sandboxes (`TILL_MIXED_MODES`), since credit bought in a test could be spent as if it were paid for. To go live, stop till, back the database up and run `till test-data delete -yes`: it deletes payments, subscriptions, credit and ledger, and keeps the apps, what they sell and the audit log. It refuses when a live account is set up, and while a till serves.
- **Rolling keys.** Replace a provider's key while it works. When a provider does not take the key for a while, payments and refunds wait and go through with the next: the console shows since when, and how many. Before till asks Stripe again for a refund or a subscription whose answer was lost, it looks for it there, however long that took, so that none is made twice. If Stripe has two subscriptions for one all the same, till keeps the one that the customer has, cancels the other at once, and logs an error that names it. What it charged is recorded, with the second one's ID as `till_second_subscription` in the payment's metadata, and not refunded by itself: the console's overview lists each such payment until it is refunded, which takes `till.admin`. A payment whose refund is under way, or that the customer's bank disputes or took back, is not listed. Stripe's signing secret before the new one is taken for as long as you say, up to 7 days. When you restore an earlier version of the settings with another signing secret, the one of now is taken for 24 hours more.
- **Another server.** When the address that a secret is sent to changes, the secret has to be entered again, so that nobody can have a stored one sent to a server of theirs. Internal addresses are refused but for `channels.allow_networks`.
- **Turned off,** a provider takes no new payments and subscriptions. Refunds, renewals, notifications and reconciliation go on. An app that is turned off cannot call till, but its subscriptions go on being charged and its events are sent.
- **Prices do not change, they are followed by others.** Another price of a plan is for new subscriptions; those there are keep theirs, but for prepaid ones, whose next period costs the plan's latest. A pack that a customer paid for in the App Store credits what it did at the time. Off sale, a plan or pack takes no new customers. The console compares the plans with their prices at Stripe.
- **The key of a backend can do all that the backend may,** refunds and grants of credit among them. Who has `till.settings` can make one, and so can refund and grant credit without `till.admin`: give the role to those whom you trust with that, and look at `key.create` in the audit log.
- **Broken settings** concern their provider or app alone, which goes on with those from before; the console says so. After a start there are none from before: then a provider's payments and refunds wait, and an app is not served and its events wait, until its settings are saved again.
- **The key of `[secrets]`.** Rotate it by putting the old key under `secrets.previous` by its ID, setting the new one with another `key_id`, and restarting: till seals everything again at the start, after which the old key can go. Lost, the providers' keys have to be entered again; nothing else is lost.

### Rules

The currencies that new payments may be made in, the time of the daily reconciliation and the days it takes hold for the till as a whole: its apps share one ledger and one account at each provider, and a reconciliation is of that account. An app narrows by itself what its users may top up in.

| Request | Result |
| --- | --- |
| `GET /v1/rules` | What operators set as `currencies`, `reconcile_at` and `reconcile_days`, where `null` follows the configuration file; the rules `in_force`, those `configured`, what `uses` a currency now, the `next_reconcile_time` and the `revision`. Any console role may read it. |
| `PUT /v1/rules` with `{"revision":0,"currencies":["USD"],"reconcile_at":"04:00","reconcile_days":3}` | Replaces all three. Requires a settings role. `TILL_SETTINGS_CHANGED` once the rules have another revision. |

- **Not set,** a rule follows the configuration file, also when that changes. An empty list of currencies is not that: it takes every currency.
- **A currency taken off** is so for new payments alone. Payments that were begun in it can still be paid, and their notifications, refunds, invoices, reconciliation and ledger go on. While a plan or pack on sale, the top-ups of an app or a provider that is on still needs the currency, it cannot be taken off (`TILL_IN_USE`).
- **Another time** never leaves a day out or runs it twice, with any number of replicas. Moved later than now on a day that had its run, it holds from the next day. Moved back past now on a day that had none, that day's run starts within a minute.

`till import OLD.toml -config till.toml` moves the providers and apps of a configuration file from before they were in the database, once. It says what it would move; `-yes` does it. Payments that are recorded already have to be known to the account that the keys are of: otherwise it writes nothing. A key at ward that starts with `sk_` is left out, and the import says so: enter one that only reads, `rk_`, in the console.

## API

`till.payment.v1` over gRPC and HTTP/JSON ([proto](api/proto/till/payment/v1/payment.proto)):

| HTTP | RPC | Callers |
| --- | --- | --- |
| `POST /v1/payments` | `CreatePayment` | backends; users for top-ups |
| `GET /v1/payments/{id}`, `GET /v1/payments` | `GetPayment`, `ListPayments` | backends; users for their own |
| `GET /v1/packs` | `ListPacks` | backends; users see the packs they may buy |
| `POST /v1/payments/{id}:cancel` | `CancelPayment` | backends; users for their own |
| `POST /v1/payments/{payment_id}/refunds`, `GET` | `RefundPayment`, `ListRefunds` | backends; users list their own |
| `GET /v1/customers/{customer_id}/balances/{currency}` and `/entries` | `GetBalance`, `ListEntries` | backends; users for their own |
| `POST …/balances/{currency}:grant`, `:spend` | `GrantCredit`, `SpendCredit` | backends |
| `GET /v1/spends/{id}`, `POST …:settle`, `…:capture`, `…:release` | `GetSpend`, `SettleSpend`, `CaptureSpend`, `ReleaseSpend` | backends |
| `GET /v1/plans` | `ListPlans` | backends; users see the plans they may choose |
| `POST /v1/subscriptions`, `GET /v1/subscriptions/{id}`, `GET /v1/subscriptions` | `CreateSubscription`, `GetSubscription`, `ListSubscriptions` | backends; users for their own |
| `POST /v1/subscriptions/{id}:cancel`, `:resume`, `:change`, `:pay` | `CancelSubscription`, `ResumeSubscription`, `ChangeSubscription`, `PaySubscription` | backends; users for their own |
| `GET /v1/subscriptions/{subscription_id}/invoices` | `ListInvoices` | backends; users for their own |
| `GET /v1/app-store/account`, `POST /v1/app-store/transactions` | `GetAppStoreAccount`, `SubmitAppStoreTransaction` | backends; users for their own |

Backends send `Authorization: Bearer till_sk_…`. Users send ward's access token, or come through a gateway that signs `Identity-*` headers with `auth.gateway_secrets`.

A browser does not know its public address, which WeChat Pay's H5 needs. For a user who comes through the gateway, till takes `client_ip` from the signed `Identity-Client-Ip`, the address the gateway saw (behind its `trusted_proxies`, the one they report), and ignores the request's. It reads the header only when the identity's signature verifies, and the signature covers the address, so a client can neither forge nor change it; quay also strips any `Identity-*` header a client sends. A backend's call never takes an address from headers: backends name `client_ip` themselves. A user who calls with an access token, which carries no address, names it as a backend does. The address is kept only for `WECHAT_H5` payments.

## Errors

Errors carry a reason in domain `till.luminyra.dev`:

| Reason | Status |
| --- | --- |
| `TILL_INVALID_ARGUMENT`, `TILL_INVALID_PAGE_TOKEN` | InvalidArgument / 400 |
| `TILL_NOT_FOUND` | NotFound / 404 |
| `TILL_FORBIDDEN` | PermissionDenied / 403 |
| `TILL_IDEMPOTENCY_CONFLICT` | AlreadyExists / 409 |
| `TILL_NOT_REFUNDABLE`, `TILL_NOT_CANCELABLE`, `TILL_INSUFFICIENT_CREDIT`, `TILL_SPEND_CLOSED`, `TILL_SUBSCRIPTION_ENDED`, `TILL_STRIPE_REJECTED`, `TILL_PROVIDER_REJECTED`, `TILL_UNSUPPORTED`, `TILL_APP_STORE_MANAGED`, `TILL_SUBSCRIPTION_EXISTS`, `TILL_CUSTOMER_DELETED` | FailedPrecondition / 400 |
| `TILL_STRIPE_UNAVAILABLE`, `TILL_PROVIDER_UNAVAILABLE` | Unavailable / 503: retry with the same key |

`TILL_PROVIDER_*` are Alipay's, WeChat Pay's and the App Store's; `TILL_UNSUPPORTED` is a flow, or subscriptions, of a provider the till is not configured with, or an App Store purchase of the other environment or of a kind till does not take. `TILL_APP_STORE_MANAGED` is for the customer to do at Apple. `TILL_CUSTOMER_DELETED` is of a customer [whom ward deleted](#deleted-customers).

## Configuration

TOML from `-config` or `TILL_CONFIG`, then `TILL_` variables such as `TILL_SECRETS_KEY`. See [deploy/till.toml](deploy/till.toml). It has what till needs to start; the rest is [set up in the console](#setting-till-up).

| Setting | Default | Meaning |
| --- | --- | --- |
| `secrets.key` or `key_file`, `key_id`, `previous` | , `1` | The key that seals the secrets in the database, base64 of 32 bytes, from `till keygen`; its ID; and the keys before it, by ID. Required. |
| `channels.allow_networks` | none | Internal networks where providers and webhooks may be reached, such as `["10.1.2.3/32"]` for an internal provider endpoint. Every other address that is not public is refused. |
| `auth.issuer`, `jwks_url`, `gateway_secrets` | | ward, for users; leave out to serve backends only. |
| `ward.events.enabled`, `nats.url`, `stream`, `subject_prefix`, `group` | off, `nats://127.0.0.1:4222`, `WARD_EVENTS`, `ward.events`, `till` | Hear of [deleted customers](#deleted-customers) over NATS: ward's stream and its `nats.subject_prefix`, and the durable consumer that till's replicas share. NATS and the stream may come after till. |
| `ward.origin` | `auth.issuer` | ward's HTTP address, where till asks what its apps are, checks their keys and, with [`till customer close`](#deleted-customers), who was deleted. |
| `ward.webhook.path`, `secrets`, `app_secrets` | `/hooks/ward`, , | Hear of them by ward's webhook, on the internal listener: the `whsec_` secrets of webhooks that take the events of every app, and those of each app's own, by its ID. Without a secret the path is not served. Subscribe it to `user.deleted` and `machine.deleted`. |
| `payments.currencies` | any | Currencies payments may be made in, until [set in the console](#rules); with Alipay or WeChat Pay, CNY among them. |
| `payments.trade_timeout` | `2h` | How long an Alipay or WeChat Pay trade may be paid. |
| `admin.console_app` | | The ID in ward of the [web console](#the-web-console)'s app, not one that till serves. Turns the admin API on; needs `auth.issuer`. |
| `admin.admin_roles`, `settings_roles`, `viewer_roles` | `["till.admin"]`, `["till.settings"]`, `["till.viewer"]` | The roles in that app that may refund, grant and cancel; that may change the providers, the apps and what they sell; and that may only read. |
| `admin.addr`, `cors_origins` | `:8081`, | The admin API's listener, and the origins the console is served from. |
| `payments.poll_interval`, `poll_after`, `abandon_after` | `1m`, `10m`, `72h` | The poller. |
| `payments.hold_timeout` | `1h` | Default lifetime of a credit hold. |
| `reconciliation.at`, `days`, `disabled` | `03:00`, `3` | The daily reconciliation, in UTC. The time and the days hold until [set in the console](#rules). |
| `database.url` | | PostgreSQL. |
| `events.enabled`, `nats.url`, `subject_prefix`, `stream` | off, , `till.events`, `TILL_EVENTS` | Events to NATS. |
| `webhooks.timeout`, `lifetime` | `15s`, `72h` | Delivery of the apps' webhooks. |
| `push.enabled`, `service`, `routes_bucket`, `prefix` | off, `16`, `moor_routes`, `im.push` | Pushes through pier: its command service, routes bucket and `nats.push_prefix`. |
| `push.nats.url`, `queue`, `timeout` | `nats://127.0.0.1:4222`, `1024`, `5s` | pier's NATS, connected in the background; pushes waiting, and the time for one. |
| `http.public_url` | | till's https address on the internet, under which the providers post: `/stripe/webhook`, `/alipay/notify`, `/wechatpay/notify` and `/appstore/notify`. Alipay and WeChat Pay need it, also when they are [simulated](#simulated-payments), whose page is under `/simulated/`. |
| `http.addr`, `grpc.addr`, `internal.addr` | `:8080`, `:9090`, `:9100` | Listeners. |
| `log`, `telemetry`, `lifecycle` | | [sl](https://github.com/luminyra/sl), [obs](https://github.com/luminyra/obs) and [srv](https://github.com/luminyra/srv). |
| `discovery` | off | `enabled`, `address` (till's gRPC listener as its callers reach it), `consul` and `name`: registers till in Consul while it is ready and withdraws it before draining, so that the SDK's `Connect` reaches it as `disc:///till`. See [disc](https://github.com/luminyra/disc). |
| `identity` | off | till's identity among the platform's services ([seal/workload](https://github.com/luminyra/seal/tree/main/workload)): every listener for callers serves mutual TLS as `spiffe://<trust_domain>/till` and learns the calling service from its certificate or a service token, and till reads ward's keys with its certificate. A listener that Stripe posts to directly needs `client_certs = "optional"`; behind a gateway, `require`. |

## Operating till

- **Listeners.** HTTP/JSON, the Stripe webhook and the notifications of Alipay, WeChat Pay and the App Store on `http.addr`; gRPC on `grpc.addr`; `/livez`, `/readyz`, `/metrics`, `/reconciliations`, `/closures` and ward's webhook on `internal.addr`, which must stay inside the cluster.
- **The admin listener.** `admin.addr` is meant for operators' browsers: serve it over HTTPS, and only where they are if you can. With `[identity]` it serves mutual TLS like the others, so browsers reach it through a gateway or a proxy with a certificate, unless `client_certs` is `optional`.
- **What needs a person,** read from the database at each scrape, for 2 seconds at most: while it does not answer, `/metrics` is without these, has all others, and the log warns. Alert on their absence too. `till.closures.review`, the deleted customers who may still be charged; `till.disputes.due`, the open disputes whose evidence is due within three days and not given; `till.refunds.due`, the payments that a second subscription charged and nobody has refunded; `till.provider.key_refused`, for how many seconds a provider has refused till's key, by `provider`, 0 while it does not. They are gauges, and each replica reports the same.
- **Metrics.** `till.payments.created`, `till.payments.succeeded`, `till.payments.amount`, `till.refunds.succeeded`, `till.refunds.amount`, `till.stripe.events`, `till.provider.notifications`, `till.reconciliations`, `till.closures`, `till.pushes`, besides those of trans, cask, hail, tick, the outbox and writ (`writ.call.duration`, by `writ.operation`).
- **Migrations.** Keep `0001_init.sql` as shipped in v0.15.0 and add later changes in new files. From v0.13.0, stop till, back up the database and configuration, then run all three SQL blocks in the v0.14.0 [changelog](CHANGELOG.md) before importing settings or starting till. The schema holds till's tables, whose payments and subscriptions carry a `version`, book's ledger (`book_*`), the event outbox (`till_events*`), the webhook queue (`till_webhooks*`) and the audit log of the console (`wake_events*`).
- **Keys.** Rotate a till key by creating the new one in the console, giving it to the backend and revoking the old. For the rest see [Setting till up](#setting-till-up).

## Limitations

- **The App Store's proceeds are not in till.** Its commission, taxes, conversion and payouts are only in Apple's financial reports, which till does not read; see [the books](#the-books). `appstore:<CUR>` is therefore never reconciled with a bank account, and `payments.currencies` does not bound its currencies, which are the storefronts'.
- Of the App Store, till takes consumables and auto-renewable subscriptions that the customer bought for themselves: no non-consumables, non-renewing subscriptions, Family Sharing, subscription bundles, or purchases of several seats. For a monthly plan with a 12-month commitment it books what each month's transaction says. An app has one bundle ID and one subscription group.
- Apple does not tell of a prorated refund of an upgrade unless the old transaction says it was revoked; till books what the transaction says. Credit of a pack that was free is not taken back when Apple revokes it.
- `CONSUMPTION_REQUEST` is not answered: Apple wants [the customer's consent](https://developer.apple.com/documentation/appstoreserverapi/send-consumption-information), which till does not know. Purchases made outside the app without a token, as by redeeming an offer code in the App Store, are refused; till does not call Set App Account Token.
- A downgrade that waits for the next renewal is not shown, and `subscription.trial_ending` is not sent for the App Store.
- One Stripe account, no Stripe Connect; one App Store Connect key, in one environment; one Alipay application and one WeChat Pay merchant, no service providers' sub-merchants.
- Alipay and WeChat Pay take CNY alone. Their fees and withdrawals are posted from their bills alone, the day after, and only when the bills are turned on. With the bills off, a refund made in their consoles is recorded only if the provider notifies till of it; if several Alipay refunds of one payment have no number, only the first is recorded and the others are reported.
- Of WeChat Pay's accounts the bills are of the basic one; bills in its old format, without 应结订单金额, are refused. Coupons that the merchant pays for are reported, not posted, and so is what orders that are not till's cost.
- When ward deletes a customer, till cannot end their subscription in the App Store; it tells the app each time Apple charges them. ward disabling a user changes nothing in till.
- Subscriptions have one plan each, of quantity one; no metered or tiered prices, coupons or taxes from till. A trial collects no card up front.
- Subscriptions need a Stripe API version from 2025-03-31 (basil) on, as an account's default is today, or an API version set for the provider in the console.
- Fees of payments settled in another currency are reported, not posted.
- The console searches by whole IDs, customers' credit by the start of the customer's ID, and has no export. It does not answer disputes or post to the ledger. A grant from it is promotional and of at most 1,000,000,000 of the currency's smallest unit; what a grant gave cannot be taken back there. It runs a day again that is over and at most 400 days old.
- Disputes from before till kept them appear once Stripe sends an event of theirs or the day their money was withdrawn is reconciled again. Alipay's and WeChat Pay's complaints are not read.
- The audit log covers what operators do in the console, not calls with till keys or the internal listener. It grows forever; till deletes nothing of it.
- A user's access token names one app; a user tops up and spends in that app only.

## Development

```sh
make test          # unit tests of every module
make integration   # with a disposable PostgreSQL in Docker and an embedded NATS
make check         # formatting, tidy, vet, go fix, tests and coverage
make live          # against Stripe's test mode, with STRIPE_SECRET_KEY=sk_test_...
make generate      # the API's Go bindings, with buf
```

The payment service owns its channel interfaces and values in `internal/application/payments/{stripe,appstore,provider}`. The adapters implement them and own credentials, HTTP calls and signature verification. `internal/adapter/live` supplies a snapshot of the enabled clients. Each operation keeps that snapshot through a settings change.

The console changes settings through typed commands in `internal/application/settings`. Its queries read directly. Payment use cases are in `internal/application/payments`, one command per file: an input, which checks itself when it can, and its handler. `commands.go` builds them with their layers. The rules of payments and subscriptions, and the events they record, are in `internal/domain`; `internal/adapter/notify` turns the events into webhooks and outbox messages.

The tests use an offline Stripe test fixture (`internal/adapter/stripe/stripetest`) that models: test payment methods, idempotency, error bodies, balance transactions, prices, customers, subscriptions, invoices and signed events. Offline Alipay (`internal/adapter/alipay/alipaytest`) and WeChat Pay (`internal/adapter/wechatpay/wechatpaytest`) fixtures check the requests' signatures, sign their answers, keep trades and refunds, and make signed notifications, WeChat Pay's encrypted. The App Store test fixture (`internal/adapter/appstore/appstoretest`) checks the tokens of the API, signs with a chain like Apple's, answers OCSP and keeps transactions and subscriptions; the chain check is also tested with certificates that the App Store has signed with, and `TILL_TEST_APPLE_OCSP=1` asks Apple's responder about them.

### Simulated payments

Alipay and WeChat Pay are simulated by till itself when `simulated` is on in their settings in the console. It needs no merchant's account and no keys, only `http.public_url`. Use it to try an app out, and for WeChat Pay, which has no sandbox.

- **How it is paid.** `redirect_url` is a page of till's, under `/simulated/`, where the customer pays or closes the order, and then goes to `success_url` or `cancel_url`. For the flow `wechat_native`, `code_url` is the same address: any phone's camera opens it, and `redirect_url` opens it without a phone. A script pays with `curl -X POST <redirect_url>/pay`, or closes the order with `/refuse`.
- **What is the same.** The payment settles at once and goes through the ledger, credit, subscriptions, refunds, events and webhooks as a real one does. An order that is not paid in time is closed. Refunds succeed at once.
- **What it does not show.** The flows are `alipay_page`, `alipay_wap`, `wechat_native` and `wechat_h5`; those that open the app of Alipay or WeChat fail with `TILL_UNSUPPORTED`. It has no fees and no daily bills, and says nothing of whether the keys and signatures of a real account work: try Alipay's sandbox before going live.
- **Never beside real money.** A till with a live account refuses it, as [test accounts](#setting-till-up), and the console says on every page which providers are simulated. **Whoever can order in the app then gets what they order, and credit, for nothing:** do not turn it on where the public buys. To go live, run `till test-data delete -yes` first.
- **On your own computer,** `http.public_url` may be an `http` address of it, such as `http://127.0.0.1:8080`. A real provider cannot be set up with such an address.

Whatever is in front of till has to pass `/simulated/` on, as it does the providers' paths.

### A shop to try paying in

`examples/checkout` is a small shop in front of till. It creates payments and subscriptions through till and sends the customer to the official provider checkout page returned by till. Stripe uses its official Test Mode with a `sk_test_...` key and Stripe Checkout. Apple Sandbox purchases must be started by an iOS or macOS app with StoreKit and an App Store Connect Sandbox Tester, so the web example only explains that requirement. **It is an example application, not a payment provider or a production checkout.**

```sh
DEMO_TILL_KEY=till_sk_... go run ./examples/checkout -addr 127.0.0.1:8094 \
  -url https://shop.example.com/demo -console https://deck.example.com \
  -till 127.0.0.1:9090 -issuer https://auth.example.com -client-id pay-console
```

- **Who may open it.** People who sign in at ward to the app `-client-id` and have `-role` in it, `till.admin` by default. The app may be the console's: add `<url>/callback` to its redirect URIs. The access token stays in a cookie that no script reads, and is checked at every request.
- **Provider test environments.** Configure Stripe with its official Test Mode credentials and webhook signing secret. Configure Alipay with its official sandbox gateway when that adapter is enabled. WeChat Pay API v3 has no separate official sandbox endpoint, so use the provider's documented merchant test configuration, or [simulate it](#simulated-payments). Apple transactions are verified through Apple's official Sandbox services and StoreKit client.
- **Tests.** Offline unit tests use provider-specific fixtures under `internal/adapter/*/*test` and small in-process service substitutes under `examples/checkout`. These are test-only helpers and are not deployable payment services.
- **The key** is one of an app of its own in till, such as `demo`, so that what was tried stands apart. The customer is whoever signed in.

## License

MIT
