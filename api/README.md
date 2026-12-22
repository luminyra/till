# till/api

The API of [till](https://github.com/luminyra/till), for clients that do not want the [SDK](../sdk):

- [`proto/till/payment/v1`](proto/till/payment/v1/payment.proto): `PaymentService`, `CreditService` and `SubscriptionService`, the payloads of till's pushes (`BalancePush`, `PaymentPush`, `SubscriptionPush`), and the Go bindings in `gen/go/till/payment/v1` (package `paymentv1`), with their HTTP/JSON routes registered through [trans](https://github.com/luminyra/trans).
- `event`: deprecated names for the module [till/event](../event), which holds the types, NATS subjects and JSON bodies of the events till sends.

```sh
go get github.com/luminyra/till/api@latest
```

Regenerate the bindings with `make generate` in the till repository.
