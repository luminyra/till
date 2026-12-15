<img align="right" src="https://images.luminyra.dev/luminyra/github/till/logo-v5.webp" alt="A brass cash register with a paper receipt." width="96" height="96">

# till

[![CI](https://github.com/luminyra/till/actions/workflows/ci.yml/badge.svg)](https://github.com/luminyra/till/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/luminyra/till/sdk.svg)](https://pkg.go.dev/github.com/luminyra/till/sdk)
[![Go 1.27+](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/doc/devel/release)

till takes your apps' payments through Stripe and keeps the books. Your backends ask it for a payment; the customer pays with Stripe.js or on Stripe Checkout; Stripe tells till; till records the money in a double-entry ledger and tells your backend by webhook or NATS. Customers can also top up prepaid credit, which your backends then spend, hold and capture.

- **One Stripe account, several apps.** Each app has its own till keys, webhook and payments. Users of [ward](https://github.com/luminyra/ward) top up and read their own payments with their access tokens, or behind a gateway such as [quay](https://github.com/luminyra/quay).
- **PaymentIntents and Checkout.** An order or a top-up is paid with a PaymentIntent, whose client secret goes to Stripe.js, or a Checkout Session, whose URL the customer opens. till never sees or stores card data.
- **Charged once.** Every request carries your idempotency key. till keeps it and forwards a key of its own to Stripe, so a retry, from any replica and after any failure, returns the first payment and makes no second charge.
- **Stripe is the truth.** Signed webhooks are verified by till's own `Stripe-Signature` check, with a tolerance, several signatures and rolled secrets. till reads the object from Stripe's API before acting, and payments only move forward, so late, repeated or forged events change nothing. A poller asks Stripe about what no webhook settled.
- **Refunds and cancellation.** Full and partial refunds, several per payment, with Stripe's reasons; refunds Stripe settles later; refunds made in Stripe's dashboard. Payments not paid are canceled at Stripe, and abandoned ones after `payments.abandon_after`.
- **Books that balance.** Every payment, fee, refund, payout, dispute and change of credit is a transfer in [book](https://github.com/luminyra/book), in int64 minor units, posted once under an ID derived from Stripe's objects.
- **Prepaid credit.** Top-ups credit the customer. Backends grant credit, spend it, or hold it for a job and capture what it used; holds expire by themselves. A refund of a top-up takes its credit back first and is refused once it is spent.
- **Daily reconciliation.** Each day's balance transactions are matched against payments and refunds. Fees that came late, payouts and other movements are posted; what does not match is reported.
- **Told after commit.** Events are written in the transaction of the change and sent after it commits, to NATS JetStream through a [dove](https://github.com/luminyra/dove) outbox and to each app's webhook through [hail](https://github.com/luminyra/hail), signed as Standard Webhooks are.
- **Replicas.** till keeps its state in PostgreSQL; run as many replicas as you like. Jobs run once per occurrence across them.

<p align="center"><img src="https://images.luminyra.dev/luminyra/github/till/cover.webp" alt="A brass cash register with its drawer open and three coins on the counter." width="640"></p>

## Contents

[Status](#status) · [Quick start](#quick-start) · [How it works](#how-it-works) · [Payments](#payments) · [Refunds](#refunds) · [Credit](#credit) · [Events](#events) · [Reconciliation](#reconciliation) · [API](#api) · [Errors](#errors) · [Configuration](#configuration) · [Operating till](#operating-till) · [Limitations](#limitations) · [Development](#development)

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

In Stripe's dashboard, add a webhook endpoint at `https://<till>/stripe/webhook` for `payment_intent.*`, `checkout.session.*`, `charge.refunded`, `charge.dispute.*` and `refund.*`, and put its signing secret in `stripe.webhook_secrets`.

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

- **Purpose.** `ORDER` is income of the app; only backends create orders. `TOP_UP` credits the customer; users may top up themselves in the currencies and bounds of `apps[].top_up`.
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

## Events

| Type | When |
| --- | --- |
| `payment.succeeded` | A payment was paid. |
| `payment.failed` | An attempt to pay failed. |
| `payment.canceled` | A payment was canceled, expired or abandoned. |
| `payment.disputed` | The customer disputed the charge. |
| `refund.succeeded`, `refund.failed` | A refund settled. |

Bodies are `{"id","type","app","time","data"}` with `data.payment` and, for refunds, `data.refund`; see [`api/event`](api/event). On NATS they are published to `till.events.<app>.<type>` in stream `TILL_EVENTS` with `events.enabled`. Webhooks go to `apps[].webhook.url`, filtered by `types`, retried with backoff for `webhooks.lifetime`. Both deliver at least once.

## Reconciliation

Every day at `reconciliation.at` (UTC), till reconciles the previous `reconciliation.days` days of Stripe's balance transactions:

- charges are matched to payments, and a payment whose webhook was lost is settled from its charge;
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

Backends send `Authorization: Bearer till_sk_…`. Users send ward's access token, or come through a gateway that signs `Identity-*` headers with `auth.gateway_secrets`.

## Errors

Errors carry a reason in domain `till.luminyra.dev`:

| Reason | Status |
| --- | --- |
| `TILL_INVALID_ARGUMENT`, `TILL_INVALID_PAGE_TOKEN` | InvalidArgument / 400 |
| `TILL_NOT_FOUND` | NotFound / 404 |
| `TILL_FORBIDDEN` | PermissionDenied / 403 |
| `TILL_IDEMPOTENCY_CONFLICT` | AlreadyExists / 409 |
| `TILL_NOT_REFUNDABLE`, `TILL_NOT_CANCELABLE`, `TILL_INSUFFICIENT_CREDIT`, `TILL_SPEND_CLOSED`, `TILL_STRIPE_REJECTED` | FailedPrecondition / 400 |
| `TILL_STRIPE_UNAVAILABLE` | Unavailable / 503: retry with the same key |

## Configuration

TOML from `-config` or `TILL_CONFIG`, then `TILL_` variables such as `TILL_STRIPE_SECRET_KEY`. See [deploy/till.toml](deploy/till.toml).

| Setting | Default | Meaning |
| --- | --- | --- |
| `apps[].id`, `keys`, `webhook`, `top_up` | | Each app: its ward ID, till keys, webhook and the top-ups users may start. |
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
| `http.addr`, `grpc.addr`, `internal.addr` | `:8080`, `:9090`, `:9100` | Listeners. |
| `log`, `telemetry`, `lifecycle` | | [sl](https://github.com/luminyra/sl), [obs](https://github.com/luminyra/obs) and [srv](https://github.com/luminyra/srv). |

## Operating till

- **Listeners.** HTTP/JSON and the Stripe webhook on `http.addr`; gRPC on `grpc.addr`; `/livez`, `/readyz`, `/metrics` and `/reconciliations` on `internal.addr`, which must stay inside the cluster.
- **Metrics.** `till.payments.created`, `till.payments.succeeded`, `till.payments.amount`, `till.refunds.succeeded`, `till.refunds.amount`, `till.stripe.events`, `till.reconciliations`, besides those of trans, cask, hail, tick and the outbox.
- **Migrations.** till applies `0001_init.sql` at start. It holds till's tables, book's ledger (`book_*`), the event outbox (`till_events*`) and the webhook queue (`till_webhooks*`).
- **Keys.** Rotate a till key by listing the new one next to the old, then removing the old. Rotate Stripe's webhook secret by listing both.

## Limitations

- One Stripe account, no Stripe Connect and no subscriptions.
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

The tests use a fake Stripe (`internal/stripe/stripetest`) that answers as Stripe does: test payment methods, idempotency, error bodies, balance transactions and signed events.

## License

MIT
