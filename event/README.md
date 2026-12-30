# till/event

What [till](https://github.com/luminyra/till) tells apps' backends of: the types, NATS subjects and JSON bodies of the events it posts to webhooks and publishes to NATS JetStream.

```sh
go get github.com/luminyra/till/event@latest
```

```json
{"type":"payment.succeeded","timestamp":"2026-12-25T08:00:00Z","data":{"appId":"shop","userId":"ada","payment":{"id":"pay_1","customerId":"ada","amount":1999,…}}}
```

`Message[D]` is that body, the same as of Luminyra's other services: every `data` begins with `appId` and `userId`, the customer, and names are in camel case, times such as `createTime`. The event's ID is not in it: it is the `webhook-id` header of a webhook and dove's message ID on NATS, the same in every delivery and either way, so drop one you have handled.

`Subject(prefix, app, type)` is where till publishes an event, `till.events.shop.payment.succeeded`, and `Subjects(prefix, app)` filters those of an app, or of every app without one.

The module depends on the standard library and dove's event envelope alone, so any service can decode till's events without till's gRPC contract. `TypeOf` tells what an event is, `Decode[event.PaymentData]` reads it, and their errors on a body that is not an event match `ErrMalformed`. The [SDK](../sdk/go) receives the events by webhook or with dove.

It was `github.com/luminyra/till/api/event` before; change the import path, the names are the same.
