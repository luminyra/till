<img align="right" src="https://images.luminyra.dev/luminyra/github/till/logo-v5.webp" alt="A brass cash register with a paper receipt." width="96" height="96">

# till

[![CI](https://github.com/luminyra/till/actions/workflows/ci.yml/badge.svg)](https://github.com/luminyra/till/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/luminyra/till/sdk.svg)](https://pkg.go.dev/github.com/luminyra/till/sdk)
[![Go 1.27+](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/doc/devel/release)

till takes your apps' payments through Stripe, Alipay and WeChat Pay and keeps the books. Your backends ask it for a payment; the customer pays with Stripe.js or on Stripe Checkout, on Alipay's cashier, or with WeChat; the provider tells till; till records the money in a double-entry ledger and tells your backend by webhook or NATS. Customers can also top up prepaid credit, which your backends then spend, hold and capture, or subscribe to plans that Stripe bills every period.

- **One Stripe account, several apps.** Each app has its own till keys, webhook and payments. Users of [ward](https://github.com/luminyra/ward) top up and read their own payments with their access tokens, or behind a gateway such as [quay](https://github.com/luminyra/quay).
- **PaymentIntents and Checkout.** An order or a top-up is paid with a PaymentIntent, whose client secret goes to Stripe.js, or a Checkout Session, whose URL the customer opens. till never sees or stores card data.
- **Alipay and WeChat Pay.** In CNY, Alipay's cashier for computers and phones, and WeChat Pay's Native QR code, H5 and JSAPI, through their APIs with till's own RSA2 and WECHATPAY2-SHA256-RSA2048 signatures. A till takes Stripe, the Chinese providers, or both, as it is configured.
- **Charged once.** Every request carries your idempotency key. till keeps it and forwards a key of its own to Stripe, so a retry, from any replica and after any failure, returns the first payment and makes no second charge.
- **The provider is the truth.** Stripe's webhooks are verified by till's own `Stripe-Signature` check, with a tolerance, several signatures and rolled secrets; Alipay's notifications by RSA2, WeChat Pay's by its platform certificate or public key, their resources decrypted with the APIv3 key. till reads the payment from the provider's API before acting, and payments only move forward, so late, repeated or forged events change nothing. A poller asks the providers about what no webhook settled.
- **Refunds and cancellation.** Full and partial refunds, several per payment, with Stripe's reasons; refunds Stripe settles later; refunds made in Stripe's dashboard, or in the consoles of Alipay and WeChat Pay. Payments not paid are canceled at Stripe, and abandoned ones after `payments.abandon_after`.
- **Books that balance.** Every payment, fee, refund, payout, dispute and change of credit is a transfer in [book](https://github.com/luminyra/book), in int64 minor units, posted once under an ID derived from Stripe's objects.
- **Subscriptions.** Plans in the configuration, priced by Stripe Prices. Customers subscribe with Stripe.js or Checkout, with trials; backends cancel, resume and change plans. Each paid invoice becomes a payment in the books, as an order's.
- **Prepaid credit.** Top-ups and credit packs credit the customer. Backends grant credit, which may expire, spend it, or hold it for a job and capture what it used; holds expire by themselves. Spends use what expires first, then granted, then purchased credit. A refund of a top-up takes its credit back first and is refused once it is spent.
- **Daily reconciliation.** Each day's Stripe balance transactions are matched against payments and refunds, and each day's Alipay and WeChat Pay trades are read back. Fees that came late, payouts and other movements are posted; what does not match is reported.
- **Told after commit.** Events are written in the transaction of the change and sent after it commits, to NATS JetStream through a [dove](https://github.com/luminyra/dove) outbox and to each app's webhook through [hail](https://github.com/luminyra/hail), signed as Standard Webhooks are.
- **Pushed to devices.** With `push.enabled`, changes of a customer's balance, payments and subscriptions reach their connected devices through [pier](https://github.com/luminyra/pier), at once.
- **A console for operators.** [`web/`](web) is a static site where people who sign in at ward look into payments, credit, subscriptions, disputes, reconciliations and the ledger, refund and grant, with every change in an audit log.
- **Replicas.** till keeps its state in PostgreSQL; run as many replicas as you like. Jobs run once per occurrence across them.

<p align="center"><img src="https://images.luminyra.dev/luminyra/github/till/cover.webp" alt="A brass cash register with its drawer open and three coins on the counter." width="640"></p>

## Contents

[Status](#status) · [Quick start](#quick-start) · [How it works](#how-it-works) · [Payments](#payments) · [Refunds](#refunds) · [Credit](#credit) · [Subscriptions](#subscriptions) · [Pushes](#pushes) · [Events](#events) · [Reconciliation](#reconciliation) · [The web console](#the-web-console) · [API](#api) · [Errors](#errors) · [Configuration](#configuration) · [Operating till](#operating-till) · [Limitations](#limitations) · [Development](#development)

## Status

Pre-1.0. The API, events and configuration may change between minor versions. The database schema is one migration, `0001_init.sql`.

Four modules:

| Module | What it is |
| --- | --- |
| `github.com/luminyra/till` | The service, `cmd/till`. |
| [`github.com/luminyra/till/api`](api) | The protobuf API and its Go bindings. |
| [`github.com/luminyra/till/sdk`](sdk) | The Go SDK for backends, package `till`: a client, a webhook receiver and a NATS consumer. |
| [`github.com/luminyra/till/event`](event) | The events till sends, for services that decode them without the SDK or gRPC. |

## Quick start

```sh
go install github.com/luminyra/till/cmd/till@latest
till key                                   # a key for your app's backend
till check -config deploy/till.toml        # validate the configuration
till -config deploy/till.toml              # serve
```

With Stripe, in Stripe's dashboard, add a webhook endpoint at `https://<till>/stripe/webhook` for `payment_intent.*`, `checkout.session.*`, `charge.refunded`, `charge.dispute.*` and `refund.*`, and, with plans, `customer.subscription.created`, `customer.subscription.updated`, `customer.subscription.deleted`, `customer.subscription.trial_will_end`, `invoice.paid`, `invoice.payment_failed`, `invoice.finalized`, `invoice.updated` and `invoice_payment.paid`. Put its signing secret in `stripe.webhook_secrets`. With Alipay or WeChat Pay, set `alipay.notify_url` and `wechatpay.notify_url` to the public URLs of `https://<till>/alipay/notify` and `https://<till>/wechatpay/notify`; till sends them with every trade, so nothing is set in their consoles but the keys.

From your backend, with the [SDK](sdk):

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
- **Accounts.** A payment is posted to the account of its provider's money: `stripe:<CUR>`, `alipay:CNY` or `wechatpay:CNY`.

## Refunds

Backends refund all of what is left (no `amount`) or part of it, as often as there is money left. Refunds the provider settles later, as Stripe and WeChat Pay may, stay `pending` until its webhook, its notification or the poller says `succeeded` or `failed`; Alipay refunds at once. A top-up's refund first holds the customer's credit and is refused with `TILL_INSUFFICIENT_CREDIT` when it was spent; a failed refund gives it back. Refunds made in Stripe's dashboard are recorded too, and so are [those made in the consoles of Alipay and WeChat Pay](#refunds-made-in-the-consoles-of-alipay-and-wechat-pay); one of spent credit is written off to `adjustments`. A pack's refund made there takes back its share of the pack's credit net of what the payment's other refunds took or hold, all that is left when it refunds the rest, and records it as the refund's `credit`, so a later refund through till does not take it again.

<p align="center"><a href="https://images.luminyra.dev/luminyra/github/till/demo.webp"><img src="https://images.luminyra.dev/luminyra/github/till/demo.webp" alt="A successful 5,000-cent payment has 1,200 cents refunded and 800 pending. Another 3,000 cents can be refunded." width="760"></a></p>

## Credit

Each customer has a credit account per currency, `credit:<app>:<customer>:<CUR>`, that never goes below zero. Its currency may be the app's own, such as `PTS` for points, which nobody pays in: packs sell it.

| RPC | What it does |
| --- | --- |
| `GetBalance`, `ListEntries` | Balance, available, held, what is available split into `granted` and `purchased`, what `expiring` expires first at `next_expire_time`; and the statement, newest first, with each spend's description, grant's reason or pack's name. |
| `GrantCredit` | Credit nobody paid for, once per key, from `promotions`, expiring at `expire_time` when set. With `purchased`, credit paid for outside till, such as an opening balance moved from another system, from `opening`. |
| `SpendCredit` | Take credit under a spend ID; with `hold`, reserve it until `CaptureSpend` takes all or part, `ReleaseSpend` returns it, or `hold_timeout` passes. |

- **Lots.** Every top-up, pack and grant is a lot of credit, kept next to the ledger. Spends and holds take from the lots in a fixed order: those that expire, soonest first; then granted credit; then purchased; each oldest first. A capture of part of a hold gives back what it did not use to the lots it took last; a release or a hold that times out gives all back.
- **Expiry.** Every minute, what is left of lots that expired is posted from the customer to `expired:<CUR>`, as an `expiry` entry whose reference is the grant. Credit held when its lot expired expires when the hold gives it back.
- **Packs.** Each app lists packs: a price, and the credit it buys, in the price's currency or the app's own.

  ```toml
  [[apps.packs]]
  id = "points-100"
  name = "100 points"
  amount = 9900           # CNY 99.00
  currency = "CNY"
  credit = 100
  credit_currency = "PTS" # the price's currency when left out
  user_selectable = true  # users may buy it themselves
  ```

  `ListPacks` returns them, those users may buy for users, with the flows the till takes. `CreatePayment` with `pack` makes a top-up of the pack's amount and currency, by any flow; once paid, the amount is a sale and the pack's credit is posted from `packs:<CUR>` as a lot of purchased credit. A refund of a pack's payment takes back its share of the credit, all that is left for the last refund, and is refused when the customer spent it.

## Subscriptions

Subscriptions are Stripe's alone: a till without Stripe fails `SubscriptionService` with `TILL_UNSUPPORTED`, and its configuration may list no plans. Each app lists its plans:

```toml
[[apps.plans]]
id = "pro-monthly"
name = "Pro"
stripe_price = "price_1Q..."   # a recurring Price in Stripe
trial_days = 14
user_selectable = true         # users may subscribe themselves
```

till reads each plan's amount, currency and interval from Stripe's Price, at start and every hour; `ListPlans` returns the plans it could price. `till check` reads the prices too and fails on a price that is missing, inactive, one-time or without a fixed amount; when Stripe cannot be reached, it says so and skips them.

| RPC | What it does |
| --- | --- |
| `ListPlans` | The app's plans; users see those with `user_selectable`. |
| `CreateSubscription` | Subscribes a customer, once per `idempotency_key`. `PAYMENT_INTENT` (default) returns the first invoice's `client_secret` for Stripe.js; `CHECKOUT` returns `checkout_url`. Users subscribe themselves to `user_selectable` plans; only backends set `trial_days` (a negative value means no trial). |
| `GetSubscription`, `ListSubscriptions`, `ListInvoices` | Read subscriptions and their invoices, newest first; users read their own. |
| `CancelSubscription` | Ends it now, or with `at_period_end` when the period ends. |
| `ResumeSubscription` | Undoes a cancellation at the period's end. |
| `ChangeSubscription` | Moves it to another plan of the same currency, prorated as Stripe prorates, once per `idempotency_key`. |

A subscription is `pending` until Stripe has it, then `incomplete` until the first invoice is paid, `trialing` or `active`, `past_due` or `unpaid` while an invoice is not paid, and finally `canceled` or `incomplete_expired`. till keeps one Stripe customer per app and customer.

Stripe's subscription and invoice, read from its API, are the truth: a subscription that ended never comes back, and an invoice moves only from open to paid, void or uncollectible, so late or repeated webhooks change nothing. Each paid invoice becomes a `SUBSCRIPTION` payment whose `reference` is the subscription's ID, posted to `sales` with its fee as an order is. It can be refunded, and the reconciliation matches its charge. The poller asks Stripe about subscriptions that wait for something and about open invoices.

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
| `refund.succeeded`, `refund.failed` | A refund settled. |
| `subscription.created` | Stripe has the subscription. |
| `subscription.updated` | Its status, plan, period, trial or cancellation changed. |
| `subscription.canceled` | It ended: canceled or never paid. |
| `subscription.trial_ending` | Its trial ends within three days, as Stripe warns, and it is still trialing: remind the customer. Once per warning. |
| `invoice.paid` | An invoice was paid; with `data.payment` when there was money to pay. |
| `invoice.payment_failed` | An attempt to pay an invoice failed. |

Each event is staged in the transaction of the change it tells of, and carries the payment or subscription as that change left it. Bodies are `{"id","type","app","time","data"}` with `data.payment` and, for refunds, `data.refund`; subscription events carry `data.subscription`, invoice events `data.invoice` and `data.subscription`; see [`event`](event). On NATS they are published to `till.events.<app>.<type>` in stream `TILL_EVENTS`, which till creates when it is missing, also when it is deleted while till runs, with `events.enabled`, with dove's `Dove-Id`, the event's `id`, and `Dove-Key`, the payment's ID (the subscription's for subscription and invoice events), which keeps one payment's events in order, and the headers `Till-Event-Type` and `Till-App-Id`. Webhooks go to `apps[].webhook.url` when `apps[].webhook.enabled` is set, filtered by `types`, retried with backoff for `webhooks.lifetime`. Both deliver at least once.

## Reconciliation

Every day at `reconciliation.at` (UTC), till reconciles the previous `reconciliation.days` days of Stripe's balance transactions:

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
| `bill_unavailable` | The bill is not made yet, could not be fetched, or is empty though till took payments or refunded that day. WeChat Pay makes bills after 10:00 in China and Alipay by about 9:00, so keep `reconciliation.at` at `02:00` UTC or later. |
| `bill_invalid` | The bill could not be proved or read, as when the merchant account still has WeChat Pay's old format; nothing of it was posted. |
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

The daily job reads the bills of a day with `bill_unavailable`, `bill_invalid` or `refund_unsettled` again, beyond `reconciliation.days`, for 85 days, and those of days since the first reconciled that were left out, as when till was down: the providers keep them for about three months.

### Running a day

Running a day again posts nothing twice. `GET /reconciliations` on the internal listener lists the latest days with their problems; `POST /reconciliations?day=YYYY-MM-DD` reconciles a day now. The [console](#the-web-console) does both.

## The web console

[`web/`](web) is a static site, built and deployed apart from till, in English and Simplified Chinese. It shows:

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

Operators sign in at [ward](https://github.com/luminyra/ward) by OpenID Connect with an app of the console's own. Turn it on by naming that app:

```toml
[admin]
console_app = "pay-console"                             # its ID in ward; not one of [[apps]]
cors_origins = ["https://pay-console.example.com"]      # where the console is served
```

The admin API that the console calls is JSON over HTTP on `admin.addr`, apart from the API of the apps: a till key, an identity header or the token of an app's user opens nothing there. Every call needs an unexpired access token that ward issued to a person, not a machine, for `console_app`, with one of `admin_roles` or `viewer_roles`, and every change needs one of `admin_roles`. A role taken away counts once the access token, which ward issues for minutes, is renewed. Its shapes serve this console and may change with it; the apps' API is for programs.

- **Once.** A refund and a grant carry an idempotency key; the same key with other contents is refused. Canceling, resuming and running a day again may be repeated.
- **Audited.** A refund and a grant need a reason, and canceling and resuming may have one. Every change is recorded with the operator's user ID and name, the request ID and the address it came from, by [wake](https://github.com/luminyra/wake) in the table `wake_events`, which refuses updates. A refund or a grant commits together with its record. Canceling and resuming ask Stripe first and running a day takes a while, so those are recorded as `pending` before they start and as `success`, with the change, or `failed` after; a `pending` one with nothing after it was cut short.
- **Reasons.** The reason of a grant is also the note of its ledger entry, which the customer's app may show in `ListEntries`.
- **Disputes** are read from Stripe when a `charge.dispute.*` event arrives, once a day while they are open, and when a reconciliation comes across one. A restricted Stripe key needs permission to read disputes; without it, payments are still marked as disputed and till logs a warning.

See [web/README.md](web/README.md) for the app in ward, building and deploying.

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
| `GET /v1/spends/{id}`, `POST …:capture`, `…:release` | `GetSpend`, `CaptureSpend`, `ReleaseSpend` | backends |
| `GET /v1/plans` | `ListPlans` | backends; users see the plans they may choose |
| `POST /v1/subscriptions`, `GET /v1/subscriptions/{id}`, `GET /v1/subscriptions` | `CreateSubscription`, `GetSubscription`, `ListSubscriptions` | backends; users for their own |
| `POST /v1/subscriptions/{id}:cancel`, `:resume`, `:change` | `CancelSubscription`, `ResumeSubscription`, `ChangeSubscription` | backends; users for their own |
| `GET /v1/subscriptions/{subscription_id}/invoices` | `ListInvoices` | backends; users for their own |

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
| `TILL_NOT_REFUNDABLE`, `TILL_NOT_CANCELABLE`, `TILL_INSUFFICIENT_CREDIT`, `TILL_SPEND_CLOSED`, `TILL_SUBSCRIPTION_ENDED`, `TILL_STRIPE_REJECTED`, `TILL_PROVIDER_REJECTED`, `TILL_UNSUPPORTED` | FailedPrecondition / 400 |
| `TILL_STRIPE_UNAVAILABLE`, `TILL_PROVIDER_UNAVAILABLE` | Unavailable / 503: retry with the same key |

`TILL_PROVIDER_*` are Alipay's and WeChat Pay's; `TILL_UNSUPPORTED` is a flow, or subscriptions, of a provider the till is not configured with.

## Configuration

TOML from `-config` or `TILL_CONFIG`, then `TILL_` variables such as `TILL_STRIPE_SECRET_KEY`. See [deploy/till.toml](deploy/till.toml). Each of `[stripe]`, `[alipay]` and `[wechatpay]` is optional, but one is needed; a section that is set is checked whole, so partial credentials fail `till check` and the start.

| Setting | Default | Meaning |
| --- | --- | --- |
| `apps[].id`, `keys`, `webhook`, `top_up` | | Each app: its ward ID, till keys, webhook and the top-ups users may start. |
| `apps[].webhook.enabled`, `url`, `secrets`, `types` | off | The app's webhook. Off, nothing is sent to it and its URL and secrets are not checked; on, `url` must be http or https and each secret `whsec_` and base64 of at least 16 bytes. |
| `apps[].plans[].id`, `name`, `stripe_price`, `trial_days`, `user_selectable` | | The app's plans: a recurring Stripe Price each, a trial of up to 730 days, and whether users may choose it. |
| `apps[].packs[].id`, `name`, `amount`, `currency`, `credit`, `credit_currency`, `user_selectable` | | The app's credit packs: a price, the credit it buys, in `currency` or the app's own, and whether users may buy it. |
| `auth.issuer`, `jwks_url`, `gateway_secrets` | | ward, for users; leave out to serve backends only. |
| `stripe.secret_key`, `webhook_secrets` | | The account's key and the endpoint's signing secrets. Leave `[stripe]` out for a till without Stripe. |
| `stripe.webhook_path` | `/stripe/webhook` | Where Stripe posts, on the HTTP listener. |
| `stripe.api_version` | the account's | Pins `Stripe-Version`. |
| `alipay.app_id`, `seller_id` | | The application on Alipay's open platform, which turns Alipay on, and the merchant's PID, `2088…`, which answers and notifications must name. |
| `alipay.private_key` or `private_key_file` | | The application's RSA2 key, PEM or Alipay's bare base64. |
| `alipay.public_key` or `public_key_file` | | Alipay's public key, in public-key mode. |
| `alipay.app_cert_file`, `alipay_cert_file`, `root_cert_file` | | The application's certificate, Alipay's and Alipay's root, in certificate mode instead. |
| `alipay.notify_url`, `notify_path` | , `/alipay/notify` | The public https URL of the path where Alipay posts. |
| `alipay.return_url`, `gateway`, `flows`, `timeout` | , Alipay's, the cashiers, `30s` | Where customers go back once paid; `https://openapi-sandbox.dl.alipaydev.com/gateway.do` for the sandbox; `alipay_page`, `alipay_wap` and, only when listed, `alipay_app`, which the application must have signed up for. |
| `alipay.bills.enabled` | off | Read Alipay's daily trade and account bills in the reconciliation. The application needs Alipay's bill product. |
| `wechatpay.mch_id`, `app_id`, `jsapi_app_id` | | The merchant, which turns WeChat Pay on; the appid of Native and H5; that of JSAPI's official account, `app_id` by default. |
| `wechatpay.mini_program_app_id`, `mobile_app_id` | | The appid of the Mini Program and of the mobile app; each turns its flow on. |
| `wechatpay.merchant_serial`, `private_key` or `private_key_file`, `apiv3_key` | | The merchant's API certificate's serial number and key, and its APIv3 key of 32 bytes. |
| `wechatpay.public_key_id`, `public_key` or `public_key_file` | | WeChat Pay's public key, `PUB_KEY_ID_…`. |
| `wechatpay.platform_cert_file` | | WeChat Pay's platform certificates, instead or as well while moving to the public key. |
| `wechatpay.notify_url`, `notify_path` | , `/wechatpay/notify` | The public https URL of the path where WeChat Pay posts, for payments and refunds. |
| `wechatpay.flows`, `timeout` | all, `30s` | `wechat_native`, `wechat_h5`, `wechat_jsapi`, and `wechat_mini_program` and `wechat_app`, which need their app IDs. |
| `wechatpay.bills.enabled` | off | Read WeChat Pay's daily trade and fund flow bills in the reconciliation. |
| `payments.currencies` | any | Currencies payments may be made in; with Alipay or WeChat Pay, CNY among them. |
| `payments.trade_timeout` | `2h` | How long an Alipay or WeChat Pay trade may be paid. |
| `admin.console_app` | | The ID in ward of the [web console](#the-web-console)'s app, not one of `apps`. Turns the admin API on; needs `auth.issuer`. |
| `admin.admin_roles`, `viewer_roles` | `["till.admin"]`, `["till.viewer"]` | The roles in that app that may change things, and those that may only read. |
| `admin.addr`, `cors_origins` | `:8081`, | The admin API's listener, and the origins the console is served from. |
| `payments.poll_interval`, `poll_after`, `abandon_after` | `1m`, `10m`, `72h` | The poller. |
| `payments.hold_timeout` | `1h` | Default lifetime of a credit hold. |
| `reconciliation.at`, `days`, `disabled` | `03:00`, `3` | The daily reconciliation, in UTC. |
| `database.url` | | PostgreSQL. |
| `events.enabled`, `nats.url`, `subject_prefix`, `stream` | off, , `till.events`, `TILL_EVENTS` | Events to NATS. |
| `webhooks.timeout`, `lifetime`, `allow_private_networks` | `15s`, `72h`, off | Delivery of the apps' webhooks. |
| `push.enabled`, `service`, `routes_bucket`, `prefix` | off, `16`, `moor_routes`, `im.push` | Pushes through pier: its command service, routes bucket and `nats.push_prefix`. |
| `push.nats.url`, `queue`, `timeout` | `nats://127.0.0.1:4222`, `1024`, `5s` | pier's NATS, connected in the background; pushes waiting, and the time for one. |
| `http.addr`, `grpc.addr`, `internal.addr` | `:8080`, `:9090`, `:9100` | Listeners. |
| `log`, `telemetry`, `lifecycle` | | [sl](https://github.com/luminyra/sl), [obs](https://github.com/luminyra/obs) and [srv](https://github.com/luminyra/srv). |
| `discovery` | off | `enabled`, `address` (till's gRPC listener as its callers reach it), `consul` and `name`: registers till in Consul while it is ready and withdraws it before draining, so that the SDK's `Connect` reaches it as `disc:///till`. See [disc](https://github.com/luminyra/disc). |
| `identity` | off | till's identity among the platform's services ([seal/workload](https://github.com/luminyra/seal/tree/main/workload)): every listener for callers serves mutual TLS as `spiffe://<trust_domain>/till` and learns the calling service from its certificate or a service token, and till reads ward's keys with its certificate. A listener that Stripe posts to directly needs `client_certs = "optional"`; behind a gateway, `require`. |

## Operating till

- **Listeners.** HTTP/JSON, the Stripe webhook and the notifications of Alipay and WeChat Pay on `http.addr`; gRPC on `grpc.addr`; `/livez`, `/readyz`, `/metrics` and `/reconciliations` on `internal.addr`, which must stay inside the cluster.
- **The admin listener.** `admin.addr` is meant for operators' browsers: serve it over HTTPS, and only where they are if you can. With `[identity]` it serves mutual TLS like the others, so browsers reach it through a gateway or a proxy with a certificate, unless `client_certs` is `optional`.
- **Metrics.** `till.payments.created`, `till.payments.succeeded`, `till.payments.amount`, `till.refunds.succeeded`, `till.refunds.amount`, `till.stripe.events`, `till.provider.notifications`, `till.reconciliations`, `till.pushes`, besides those of trans, cask, hail, tick, the outbox and writ (`writ.call.duration`, by `writ.operation`).
- **Migrations.** till applies `0001_init.sql` at start; until 1.0 it is edited in place, so a new version needs a new database. It holds till's tables, whose payments and subscriptions carry a `version`, book's ledger (`book_*`), the event outbox (`till_events*`), the webhook queue (`till_webhooks*`) and the audit log of the console (`wake_events*`).
- **Keys.** Rotate a till key by listing the new one next to the old, then removing the old. Rotate Stripe's webhook secret by listing both. WeChat Pay's platform certificates and public key may be set together while moving from one to the other.

## Limitations

- One Stripe account, no Stripe Connect; one Alipay application and one WeChat Pay merchant, no service providers' sub-merchants.
- Alipay and WeChat Pay take CNY alone. Their fees and withdrawals are posted from their bills alone, the day after, and only when the bills are turned on. With the bills off, a refund made in their consoles is recorded only if the provider notifies till of it; if several Alipay refunds of one payment have no number, only the first is recorded and the others are reported.
- Of WeChat Pay's accounts the bills are of the basic one; bills in its old format, without 应结订单金额, are refused. Coupons that the merchant pays for are reported, not posted, and so is what orders that are not till's cost.
- Subscriptions have one plan each, of quantity one; no metered or tiered prices, coupons or taxes from till. A trial collects no card up front.
- Subscriptions need a Stripe API version from 2025-03-31 (basil) on, as an account's default is today, or `stripe.api_version` pinning one.
- Fees of payments settled in another currency are reported, not posted.
- The console searches by whole IDs, customers' credit by the start of the customer's ID, and has no export. It does not answer disputes, post to the ledger or change the configuration. A grant from it is promotional and of at most 1,000,000,000 of the currency's smallest unit; what a grant gave cannot be taken back there. It runs a day again that is over and at most 400 days old.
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
make web-check     # lint, types, tests and build of the web console, with Node 24 and pnpm
```

The use cases are in `internal/service`, one command per file: an input, which checks itself when it can, and its handler. `commands.go` builds them with their layers. The rules of payments and subscriptions, and the events they record, are in `internal/domain`; `internal/notify` turns the events into webhooks and outbox messages.

The tests use a fake Stripe (`internal/stripe/stripetest`) that answers as Stripe does: test payment methods, idempotency, error bodies, balance transactions, prices, customers, subscriptions, invoices and signed events. Fakes of Alipay (`internal/alipay/alipaytest`) and WeChat Pay (`internal/wechatpay/wechatpaytest`) check the requests' signatures, sign their answers, keep trades and refunds, and make signed notifications, WeChat Pay's encrypted.

### A fake Alipay and WeChat Pay for development and tests

`cmd/china-fake` serves the Alipay and WeChat Pay fakes over HTTP, so that a development or test platform takes CNY payments without a merchant account. **It is not Alipay or WeChat Pay and never for production:** it moves no money and keeps trades in memory.

```sh
go run ./cmd/china-fake -addr :12112 -public-url http://127.0.0.1:12112 \
  -keys-dir ./china-fake -till-url http://127.0.0.1:8080
cat ./china-fake/till.toml >> till.toml     # [alipay] and [wechatpay], pointed at the fake
docker build -f Dockerfile --target china-fake ..   # its image, from the workspace root
```

On its first start it makes its keys in `-keys-dir` (the application's and Alipay's, the merchant's and WeChat Pay's) and reads them on the next, so till keeps trusting it; it writes `till.toml` there, the `[alipay]` and `[wechatpay]` sections with `gateway` and `base_url` at `-public-url` and the fakes' IDs. till wants https notify URLs, so they name `https://till.localhost/…`: the fake posts each notification to the same path on `-till-url`, or to the `notify_url` itself without it. Each flag may come from a `CHINA_FAKE_` variable instead, such as `CHINA_FAKE_TILL_URL`. It serves:

| Path | What |
| --- | --- |
| `/gateway.do` | Alipay's gateway, as till calls it: `alipay.trade.query`, `close`, `refund`, `fastpay.refund.query` and the bills' `downloadurl.query`, RSA2-signed both ways. Opened in a browser, the `redirect_url` of `ALIPAY_PAGE` and `ALIPAY_WAP` is the cashier, which makes the trade and pays it. An `order_string` of `ALIPAY_APP` is paid through `/fake/alipay/pay`. |
| `/v3/...` | WeChat Pay's API v3: Native, H5, JSAPI, Mini Program and app orders, query, close, refunds, refund query and daily bills, signed both ways. |
| `/wechatpay/h5/<out_trade_no>` | The `redirect_url` of `WECHAT_H5`: pay the order. |
| `/` | Every trade and order, each with a Pay button: scan nothing, pay `WECHAT_NATIVE`, `WECHAT_JSAPI`, `WECHAT_MINI_PROGRAM` and `WECHAT_APP` here. |
| `POST /fake/alipay/pay` with `url=<redirect_url>` or `order_string=<order_string>`, `POST /fake/alipay/trades/<out_trade_no>/pay` | Pays an Alipay trade, opening its cashier first, or one already opened. |
| `POST /fake/wechatpay/orders/<out_trade_no>/pay` | Pays a WeChat Pay order. |
| `POST /fake/alipay/trades/<out_trade_no>/refund`, `POST /fake/wechatpay/orders/<out_trade_no>/refund` with `amount=<fen>` | Refunds a paid trade as the merchant's console does, without till, and posts the notification. |

When a trade is paid it posts the signed notification the provider would, `TRADE_SUCCESS` as a form signed with RSA2 or `TRANSACTION.SUCCESS` with its resource encrypted with the APIv3 key, half a second later (`-notify-delay`), retrying for about a minute while till does not answer `success` or 2xx. WeChat Pay refunds succeed at once and post `REFUND.SUCCESS`; `-wechatpay-refund-status PROCESSING` leaves them for till's poller. Alipay refunds succeed at once, as Alipay's do. `out_trade_no` is till's payment ID. The bills of a day, with a fee of 0.60%, come when the providers' would: the day after, from 9:00 or 10:00 in China.

### A fake Stripe for local platforms

`cmd/stripe-fake` serves that fake over HTTP, so that till runs on one machine without a Stripe account, as in [quay's local platform](https://github.com/luminyra/quay/tree/main/examples/platform). **It is not Stripe and never for production:** it moves no money, keeps everything in memory, takes only made-up `sk_test_` keys (`sk_test_fake` by default) and refuses live ones.

```sh
go run ./cmd/stripe-fake -addr :12111 -public-url http://127.0.0.1:12111 \
  -webhook-url http://127.0.0.1:8080/stripe/webhook -webhook-secret whsec_local \
  -price price_pro=1500:usd:month
# till.toml: stripe = { base_url = "http://127.0.0.1:12111", secret_key = "sk_test_fake", webhook_secrets = ["whsec_local"] }
docker build -f Dockerfile --target stripe-fake ..   # its image, from the workspace root
```

Each flag may come from a `STRIPE_FAKE_` variable instead (`STRIPE_FAKE_PRICES` separated by commas). It serves:

| Path | What |
| --- | --- |
| `/v1/...` | Stripe's API, as till calls it. |
| `/pay/<client secret>` | A payment page for a PaymentIntent, what Stripe.js would show: pay with a test Visa, decline, or ask for 3-D Secure and then complete or fail it. |
| `/checkout/<session>` | The page of the `checkout_url` till returns, under `-public-url`: pay or decline, then on to `success_url`. |
| `POST /fake/payment_intents/<id or client secret>/confirm` | Pays an intent, with `payment_method` `pm_card_visa` (default), `pm_card_chargeDeclined`, `pm_card_threeDSecure2Required` or `pm_card_settle_eur`. |
| `POST /fake/checkout/sessions/<id>/complete`, `/expire` | Completes a session with a test method, or expires it. |
| `POST /fake/subscriptions/<id>/trial_will_end` | Posts `customer.subscription.trial_will_end` for a subscription in its trial, as Stripe does three days before it ends. |
| `POST /fake/subscriptions/<id>/renew` | Starts the next period: bills it and charges the card that paid, or `payment_method`; ends a subscription canceled at the period's end. |

Whenever its state changes, through these or through till's own calls (cancellations, Checkout expiry, refunds, subscriptions created, changed or canceled), it posts the events Stripe would to `-webhook-url`, signed with `-webhook-secret`, half a second later, retrying for about a minute: `payment_intent.*`, `checkout.session.*`, `refund.created` and `charge.refunded`, `invoice.*` and `customer.subscription.*`. Disputes, payouts and refunds that settle later are not simulated; till's poller covers anything a lost event missed.

## License

MIT
