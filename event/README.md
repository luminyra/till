# till/event

What [till](https://github.com/luminyra/till) tells apps' backends of: the types, NATS subjects and JSON bodies of the events it posts to webhooks and publishes to NATS JetStream.

```sh
go get github.com/luminyra/till/event@latest
```

The module depends on the standard library and dove's event envelope alone, so any service can decode till's events without till's gRPC contract. `TypeOf` tells what an event is, `Decode[event.PaymentData]` reads it, and their errors on a body that is not an event match `ErrMalformed`. The [SDK](../sdk) receives the events by webhook or with dove.

It was `github.com/luminyra/till/api/event` before; change the import path, the names are the same.
