# till/api

The API of [till](https://github.com/luminyra/till), for clients that do not want the [SDK](../sdk/go):

- [`proto/till/payment/v1`](proto/till/payment/v1/payment.proto): `PaymentService`, `CreditService`, `SubscriptionService` and `AppStoreService`, the payloads of till's pushes (`BalancePush`, `PaymentPush`, `SubscriptionPush`), and the Go bindings in `gen/go/till/payment/v1` (package `paymentv1`), with their HTTP/JSON routes registered through [trans](https://github.com/luminyra/trans).

The types, NATS subjects and JSON bodies of the events till sends are the module [till/event](../event).

```sh
go get github.com/luminyra/till/api@latest
```

Regenerate the bindings with `make generate` in the till repository.
