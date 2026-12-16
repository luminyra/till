<img align="right" src="https://images.luminyra.dev/luminyra/github/till/logo-v5.webp" alt="A brass cash register with a paper receipt." width="96" height="96">

# till

[![CI](https://github.com/luminyra/till/actions/workflows/ci.yml/badge.svg)](https://github.com/luminyra/till/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/luminyra/till/sdk.svg)](https://pkg.go.dev/github.com/luminyra/till/sdk)
[![Go 1.27+](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/doc/devel/release)

till takes your apps' payments through Stripe and keeps the books. Your backends ask it for a payment; the customer pays with Stripe.js or on Stripe Checkout; Stripe tells till; till records the money in a double-entry ledger and tells your backend by webhook or NATS. Customers can also top up prepaid credit, which your backends then spend, hold and capture, or subscribe to plans that Stripe bills every period.

- **One Stripe account, several apps.** Each app has its own till keys, webhook and payments. Users of [ward](https://github.com/luminyra/ward) top up and read their own payments with their access tokens, or behind a gateway such as [quay](https://github.com/luminyra/quay).
- **PaymentIntents and Checkout.** An order or a top-up is paid with a PaymentIntent, whose client secret goes to Stripe.js, or a Checkout Session, whose URL the customer opens. till never sees or stores card data.
- **Charged once.** Every request carries your idempotency key. till keeps it and forwards a key of its own to Stripe, so a retry, from any replica and after any failure, returns the first payment and makes no second charge.
- **Stripe is the truth.** Signed webhooks are verified by till's own `Stripe-Signature` check, with a tolerance, several signatures and rolled secrets. till reads the object from Stripe's API before acting, and payments only move forward, so late, repeated or forged events change nothing. A poller asks Stripe about what no webhook settled.
- **Refunds and cancellation.** Full and partial refunds, several per payment, with Stripe's reasons; refunds Stripe settles later; refunds made in Stripe's dashboard. Payments not paid are canceled at Stripe, and abandoned ones after `payments.abandon_after`.
- **Books that balance.** Every payment, fee, refund, payout, dispute and change of credit is a transfer in [book](https://github.com/luminyra/book), in int64 minor units, posted once under an ID derived from Stripe's objects.
- **Subscriptions.** Plans in the configuration, priced by Stripe Prices. Customers subscribe with Stripe.js or Checkout, with trials; backends cancel, resume and change plans. Each paid invoice becomes a payment in the books, as an order's.
- **Prepaid credit.** Top-ups credit the customer. Backends grant credit, spend it, or hold it for a job and capture what it used; holds expire by themselves. A refund of a top-up takes its credit back first and is refused once it is spent.
- **Daily reconciliation.** Each day's balance transactions are matched against payments and refunds. Fees that came late, payouts and other movements are posted; what does not match is reported.
- **Told after commit.** Events are written in the transaction of the change and sent after it commits, to NATS JetStream through a [dove](https://github.com/luminyra/dove) outbox and to each app's webhook through [hail](https://github.com/luminyra/hail), signed as Standard Webhooks are.
- **Pushed to devices.** With `push.enabled`, changes of a customer's balance, payments and subscriptions reach their connected devices through [pier](https://github.com/luminyra/pier), at once.
- **Replicas.** till keeps its state in PostgreSQL; run as many replicas as you like. Jobs run once per occurrence across them.

<p align="center"><img src="https://images.luminyra.dev/luminyra/github/till/cover.webp" alt="A brass cash register with its drawer open and three coins on the counter." width="640"></p>

## Contents

[Status](#status) · [Quick start](#quick-start) · [How it works](#how-it-works) · [Payments](#payments) · [Refunds](#refunds) · [Credit](#credit) · [Subscriptions](#subscriptions) · [Pushes](#pushes) · [Events](#events) · [Reconciliation](#reconciliation) · [API](#api) · [Errors](#errors) · [Configuration](#configuration) · [Operating till](#operating-till) · [Limitations](#limitations) · [Development](#development)

## Status

Pre-1.0. The API, events and configuration may change between minor versions. The database schema is one migration, `0001_init.sql`.

Three modules:

| Module | What it is |
| --- | --- |
| `github.com/luminyra/till` | The service, `cmd/till`. |
| [`github.com/luminyra/till/api`](api) | The protobuf API and its Go bindings, and the event types. |
| [`github.com/luminyra/till/sdk`](sdk) | The Go SDK for backends, package `till`: a client, a webhook receiver and a NATS consumer. |

## Quick start

```sh
go install github.com/luminyra/till/cmd/till@latest
till key                                   # a key for your app's backend
till check -config deploy/till.toml        # validate the configuration
till -config deploy/till.toml              # serve
```

In Stripe's dashboard, add a webhook endpoint at `https://<till>/stripe/webhook` for `payment_intent.*`, `checkout.session.*`, `charge.refunded`, `charge.dispute.*` and `refund.*`, and, with plans, `customer.subscription.created`, `customer.subscription.updated`, `customer.subscription.deleted`, `customer.subscription.trial_will_end`, `invoice.paid`, `invoice.payment_failed`, `invoice.finalized`, `invoice.updated` and `invoice_payment.paid`. Put its signing secret in `stripe.webhook_secrets`.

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
customer ──pays with Stripe.js or Checkout──────────────────────────▶ Stripe
Stripe ──signed webhook──▶ till ──reads the intent──▶ Stripe
till: payment succeeded → ledger transfer → event (outbox → NATS, hail → webhook)
```

A payment is `pending` until Stripe has it, then `requires_payment`, `requires_action`, `processing`, and finally `succeeded` or `canceled`. A failed attempt leaves it `requires_payment` with `failure_code`, and the customer may try again.

## Payments

- **Purpose.** `ORDER` is income of the app; only backends create orders. `TOP_UP` credits the customer; users may top up themselves in the currencies and bounds of `apps[].top_up`. `SUBSCRIPTION` payments are made by till alone, one per paid invoice.
- **Flow.** `PAYMENT_INTENT` (default) returns `client_secret`. `CHECKOUT` returns `checkout_url` and needs `success_url`.
- **Idempotency.** `idempotency_key` is required. The same key with the same request returns the same payment; with another request it fails with `TILL_IDEMPOTENCY_CONFLICT`. If Stripe cannot be reached the payment stays `pending`: retry with the same key, or the poller submits it.
- **Metadata.** Up to 40 keys; till adds `till_payment`, `till_app`, `till_customer`, `till_purpose` and `till_reference` to Stripe's metadata.
- **Fees.** Stripe's fee is read from the charge's balance transaction and posted. A payment settled in another currency gets its fee reported by the reconciliation instead.

## Refunds

Backends refund all of what is left (no `amount`) or part of it, as often as there is money left. Refunds Stripe settles later stay `pending` until its webhook or the poller says `succeeded` or `failed`. A top-up's refund first holds the customer's credit and is refused with `TILL_INSUFFICIENT_CREDIT` when it was spent; a failed refund gives it back. Refunds made in Stripe's dashboard are recorded too; one of spent credit is written off to `adjustments`.

<p align="center"><a href="https://images.luminyra.dev/luminyra/github/till/demo.webp"><img src="https://images.luminyra.dev/luminyra/github/till/demo.webp" alt="A successful 5,000-cent payment has 1,200 cents refunded and 800 pending. Another 3,000 cents can be refunded." width="760"></a></p>

## Credit

Each customer has a credit account per currency, `credit:<app>:<customer>:<CUR>`, that never goes below zero.

| RPC | What it does |
| --- | --- |
| `GetBalance`, `ListEntries` | Balance, available, held, and the statement, newest first. |
| `GrantCredit` | Credit nobody paid for, once per key, from `promotions`. |
| `SpendCredit` | Take credit under a spend ID; with `hold`, reserve it until `CaptureSpend` takes all or part, `ReleaseSpend` returns it, or `hold_timeout` passes. |

## Subscriptions

Each app lists its plans:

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

`service` is `push.service`, 16 by default, which pier must not route to a backend. Client secrets are left out. Pushes are sent after commit, at most once and best effort: one that cannot be delivered is dropped, and a client reads the state again when it reconnects.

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

Bodies are `{"id","type","app","time","data"}` with `data.payment` and, for refunds, `data.refund`; subscription events carry `data.subscription`, invoice events `data.invoice` and `data.subscription`; see [`api/event`](api/event). On NATS they are published to `till.events.<app>.<type>` in stream `TILL_EVENTS` with `events.enabled`. Webhooks go to `apps[].webhook.url`, filtered by `types`, retried with backoff for `webhooks.lifetime`. Both deliver at least once.

## Reconciliation

Every day at `reconciliation.at` (UTC), till reconciles the previous `reconciliation.days` days of Stripe's balance transactions:

- charges are matched to payments, and a payment whose webhook was lost is settled from its charge; an invoice's charge is matched to its subscription payment the same way;
- late fees are posted; `fee_mismatch`, `amount_mismatch`, `status_mismatch` and `currency_conversion` are reported;
- refunds are matched to refunds;
- payouts are posted to `bank`, other movements such as dispute withdrawals to `adjustments`;
- payments that succeeded with no balance transaction are reported.

Running a day again posts nothing twice. `GET /reconciliations` on the internal listener lists the latest days with their problems; `POST /reconciliations?day=YYYY-MM-DD` reconciles a day now.

## API

`till.payment.v1` over gRPC and HTTP/JSON ([proto](api/proto/till/payment/v1/payment.proto)):

| HTTP | RPC | Callers |
| --- | --- | --- |
| `POST /v1/payments` | `CreatePayment` | backends; users for top-ups |
| `GET /v1/payments/{id}`, `GET /v1/payments` | `GetPayment`, `ListPayments` | backends; users for their own |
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

## Errors

Errors carry a reason in domain `till.luminyra.dev`:

| Reason | Status |
| --- | --- |
| `TILL_INVALID_ARGUMENT`, `TILL_INVALID_PAGE_TOKEN` | InvalidArgument / 400 |
| `TILL_NOT_FOUND` | NotFound / 404 |
| `TILL_FORBIDDEN` | PermissionDenied / 403 |
| `TILL_IDEMPOTENCY_CONFLICT` | AlreadyExists / 409 |
| `TILL_NOT_REFUNDABLE`, `TILL_NOT_CANCELABLE`, `TILL_INSUFFICIENT_CREDIT`, `TILL_SPEND_CLOSED`, `TILL_SUBSCRIPTION_ENDED`, `TILL_STRIPE_REJECTED` | FailedPrecondition / 400 |
| `TILL_STRIPE_UNAVAILABLE` | Unavailable / 503: retry with the same key |

## Configuration

TOML from `-config` or `TILL_CONFIG`, then `TILL_` variables such as `TILL_STRIPE_SECRET_KEY`. See [deploy/till.toml](deploy/till.toml).

| Setting | Default | Meaning |
| --- | --- | --- |
| `apps[].id`, `keys`, `webhook`, `top_up` | | Each app: its ward ID, till keys, webhook and the top-ups users may start. |
| `apps[].plans[].id`, `name`, `stripe_price`, `trial_days`, `user_selectable` | | The app's plans: a recurring Stripe Price each, a trial of up to 730 days, and whether users may choose it. |
| `auth.issuer`, `jwks_url`, `gateway_secrets` | | ward, for users; leave out to serve backends only. |
| `stripe.secret_key`, `webhook_secrets` | | The account's key and the endpoint's signing secrets. |
| `stripe.webhook_path` | `/stripe/webhook` | Where Stripe posts, on the HTTP listener. |
| `stripe.api_version` | the account's | Pins `Stripe-Version`. |
| `payments.currencies` | any | Currencies payments may be made in. |
| `payments.poll_interval`, `poll_after`, `abandon_after` | `1m`, `10m`, `72h` | The poller. |
| `payments.hold_timeout` | `1h` | Default lifetime of a credit hold. |
| `reconciliation.at`, `days`, `disabled` | `03:00`, `3` | The daily reconciliation. |
| `database.url` | | PostgreSQL. |
| `events.enabled`, `nats.url`, `subject_prefix`, `stream` | off, , `till.events`, `TILL_EVENTS` | Events to NATS. |
| `webhooks.timeout`, `lifetime`, `allow_private_networks` | `15s`, `72h`, off | Delivery of the apps' webhooks. |
| `push.enabled`, `service`, `routes_bucket`, `prefix` | off, `16`, `moor_routes`, `im.push` | Pushes through pier: its command service, routes bucket and `nats.push_prefix`. |
| `push.nats.url`, `queue`, `timeout` | `nats://127.0.0.1:4222`, `1024`, `5s` | pier's NATS, connected in the background; pushes waiting, and the time for one. |
| `http.addr`, `grpc.addr`, `internal.addr` | `:8080`, `:9090`, `:9100` | Listeners. |
| `log`, `telemetry`, `lifecycle` | | [sl](https://github.com/luminyra/sl), [obs](https://github.com/luminyra/obs) and [srv](https://github.com/luminyra/srv). |
| `discovery` | off | `enabled`, `address` (till's gRPC listener as its callers reach it), `consul` and `name`: registers till in Consul while it is ready and withdraws it before draining, so that the SDK's `Connect` reaches it as `disc:///till`. See [disc](https://github.com/luminyra/disc). |
| `identity` | off | till's identity among the platform's services ([seal/workload](https://github.com/luminyra/seal/tree/main/workload)): both listeners serve mutual TLS as `spiffe://<trust_domain>/till` and learn the calling service from its certificate or a service token, and till reads ward's keys with its certificate. A listener that Stripe posts to directly needs `client_certs = "optional"`; behind a gateway, `require`. |

## Operating till

- **Listeners.** HTTP/JSON and the Stripe webhook on `http.addr`; gRPC on `grpc.addr`; `/livez`, `/readyz`, `/metrics` and `/reconciliations` on `internal.addr`, which must stay inside the cluster.
- **Metrics.** `till.payments.created`, `till.payments.succeeded`, `till.payments.amount`, `till.refunds.succeeded`, `till.refunds.amount`, `till.stripe.events`, `till.reconciliations`, `till.pushes`, besides those of trans, cask, hail, tick and the outbox.
- **Migrations.** till applies `0001_init.sql` at start. It holds till's tables, book's ledger (`book_*`), the event outbox (`till_events*`) and the webhook queue (`till_webhooks*`).
- **Keys.** Rotate a till key by listing the new one next to the old, then removing the old. Rotate Stripe's webhook secret by listing both.

## Limitations

- One Stripe account, no Stripe Connect.
- Subscriptions have one plan each, of quantity one; no metered or tiered prices, coupons or taxes from till. A trial collects no card up front.
- Subscriptions need a Stripe API version from 2025-03-31 (basil) on, as an account's default is today, or `stripe.api_version` pinning one.
- Fees of payments settled in another currency are reported, not posted.
- A user's access token names one app; a user tops up and spends in that app only.

## Development

```sh
make test          # unit tests of every module
make integration   # with a disposable PostgreSQL in Docker and an embedded NATS
make check         # formatting, tidy, vet, go fix, tests and coverage
make live          # against Stripe's test mode, with STRIPE_SECRET_KEY=sk_test_...
make generate      # the API's Go bindings, with buf
```

The tests use a fake Stripe (`internal/stripe/stripetest`) that answers as Stripe does: test payment methods, idempotency, error bodies, balance transactions, prices, customers, subscriptions, invoices and signed events.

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
