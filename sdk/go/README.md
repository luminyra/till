# till/sdk

The Go SDK of [till](https://github.com/luminyra/till) for an app's backend. The package is named `till`; import it by name:

```go
import till "github.com/luminyra/till/sdk/go"
```

```sh
go get github.com/luminyra/till/sdk/go@latest
```

## Calling till

```go
client, err := till.Dial(till.ClientConfig{Address: "till.internal:9090", Key: os.Getenv("TILL_KEY")})
p, err := client.Payments.CreatePayment(ctx, &paymentv1.CreatePaymentRequest{
	CustomerId: "user-42", Purpose: paymentv1.Purpose_PURPOSE_ORDER,
	Amount: 1999, Currency: "USD", IdempotencyKey: "order-1001",
})
// Give p.ClientSecret to Stripe.js, or send the customer to p.CheckoutUrl.
```

With Alipay or WeChat Pay, in CNY, choose the flow: `FLOW_ALIPAY_PAGE` and `FLOW_ALIPAY_WAP` return `RedirectUrl`, Alipay's cashier; `FLOW_WECHAT_NATIVE` returns `CodeUrl` to show as a QR code; `FLOW_WECHAT_H5` returns `RedirectUrl` and needs `ClientIp`, the payer's address, which a backend passes on (a user's call through a gateway gets it from the gateway's signed identity); `FLOW_WECHAT_JSAPI` returns `Jsapi`, the parameters of `WeixinJSBridge`, and needs `PayerOpenid`; `FLOW_WECHAT_MINI_PROGRAM` returns `Jsapi` too, for `wx.requestPayment`, and needs the payer's openid in the Mini Program. In mobile apps, `FLOW_WECHAT_APP` returns `WechatApp`, the `PayReq` of WeChat's OpenSDK, and `FLOW_ALIPAY_APP` returns `OrderString`, which the app passes to Alipay's SDK unchanged.

`Connect` takes the options of [trans/rpc](https://github.com/luminyra/trans) instead of gRPC dial options: with a discoverer, `Address` may be `disc:///till`, and [obs/oteltrans](https://github.com/luminyra/obs) `Client` adds tracing, a default deadline, retries of idempotent methods and a breaker.

`client.Credits` reads, grants, spends, holds, captures and releases customers' prepaid credit; grants may expire, and spends use what expires first, then granted, then purchased credit. `client.Payments.ListPacks` lists the app's credit packs, which `CreatePaymentRequest.Pack` buys. `client.Subscriptions` lists the plans and subscribes customers to them:

```go
sub, err := client.Subscriptions.CreateSubscription(ctx, &paymentv1.CreateSubscriptionRequest{
	CustomerId: "user-42", PlanId: "pro-monthly", IdempotencyKey: "subscribe-user-42",
})
// Give sub.ClientSecret to Stripe.js to pay the first invoice.
```

An iOS or macOS app may call till itself with the user's token. When the backend stands between, `client.AppStore` gives it the account token for StoreKit and takes the signed transaction of what the user bought:

```go
acc, err := client.AppStore.GetAppStoreAccount(ctx, &paymentv1.GetAppStoreAccountRequest{CustomerId: "user-42"})
// The app: product.purchase(options: [.appAccountToken(acc.AppAccountToken)])
got, err := client.AppStore.SubmitAppStoreTransaction(ctx, &paymentv1.SubmitAppStoreTransactionRequest{
	CustomerId: "user-42", SignedTransaction: jws, // the VerificationResult's jwsRepresentation
})
// got.Payment credited a pack, or got.Subscription is under way: the app finishes the transaction.
```

`AsUser(ctx, token)` calls as a user with ward's access token instead of the app's key.

A capture with `Amount` 0 takes the whole hold. Where the amount may be 0, call `SettleSpend` (a till of this version or later), `ReleaseSpend`, or use `usage`:

## Charging for usage

The package [`usage`](usage) charges for what is priced only once it was used, such as a call to a model. It holds the most a call may cost, asks a meter what it did cost, and takes that much:

```go
charges, err := usage.New(client.Credits, meter, usage.NewPostgres(db), usage.Config{
	Settled: func(ctx context.Context, c usage.Charge) error { return notify(ctx, c) }, // optional
})
go charges.Run(ctx) // settles, also what an earlier process left

c, err := charges.Hold(ctx, usage.Request{ID: "user-42:req-7", Customer: "user-42", Currency: "USD", Max: 50, Ref: traceID})
if err != nil {
	return err // usage.ErrNoCredit, usage.ErrCustomerDeleted, usage.ErrExists for a request made before, usage.ErrInvalid, or till is away
}
defer charges.Done(ctx, c)
// Make the call, over by c.EndsAt.
```

**The meter** says what a charge did cost. For calls to models through [weir](https://github.com/luminyra/weir), take that of [`weir/sdk/go/meter`](https://github.com/luminyra/weir/tree/main/sdk/go#charging-with-till), which finds the cost by the trace that weir's SDK gives each call:

```go
costs, err := weir.New(weir.ClientConfig{URL: "https://models.example.com", Tokens: machine})
cfg := usage.Config{} // the same for both
m, err := meter.New(costs, meter.Config{Price: meter.RoundUp(toll.Cent)}, cfg)
charges, err := usage.New(client.Credits, m, usage.NewPostgres(db), cfg)

trace := weir.NewTrace() // its ID is the charge's Ref, and weir.WithTrace gives it to the call
```

For anything else, write a `MeterFunc`, a function from a charge to a `Reading`. The package knows no gateway and requires none, and the cost is in the charge's currency, so rounding is up to you.

| Reading | Meaning | What happens |
| --- | --- | --- |
| `Final` | The cost will not change | It is taken, and the rest of the hold returned; 0 returns it all |
| `Pending` | The cost is still to come | Asked again, for `GiveUp` (24 hours); then `Unpriced` |
| `Absent` | The meter knows of no usage | Asked again, for `Grace` (2 minutes); then `Unmetered` |
| `Unknown` | The meter does not know the cost, and most likely never will | Asked again, for `UnknownGrace` (5 minutes); then `Unpriced` |
| an error | The meter could not be asked | Asked again until it answers |
| a negative cost | A mistake of the meter's | Asked again, for `GiveUp`; then `Unpriced` |

**The `Ref`** is what the meter finds the usage by, and every charge needs one of its own: two with the same would both be charged for all of its usage. `Postgres` refuses the second with `ErrExists`. Make it up yourself rather than take one from a request. Should the call turn out to be known by another, set `c.Ref` to that before `Done`.

**A charge ends** in one of these states, and `Settled` hears of it, more than once if the app stops in between:

| State | What was taken |
| --- | --- |
| `Charged` | The cost. What it is over the hold, or all of it when the hold ran out, is a second spend, `<id>:rest`, or `<SHA-256 of id>:rest` if that ID is taken |
| `Free` | Nothing: the cost is 0, or the hold failed and there was no call |
| `Short` | `Paid`, less than `Cost`: the customer had too little left for the rest. The rest is taken whole or not at all, so what they had left stays theirs, and it is not tried again |
| `Unmetered`, `Unpriced` | Nothing, and the hold is returned. Look at `Unpriced` charges: something was used. To charge for it after all, `SpendCredit` under an ID of your own |

- **Once, and always.** The charge is stored before till hears of it, the cost before it is taken, and every call to till repeats under the same ID. So whatever stops at whatever moment, the next `Run`, of this process or another that shares the store, goes on from there.
- **A killed app** leaves its charge open until `CallTimeout` (10 minutes) after the hold: only then is the call surely over. Set it to just over your longest call.
- **The store** is a table in your database. `usage.Schema` creates `till_charges` for PostgreSQL; put it in a migration. `NewPostgres` takes a `*sql.DB` of any driver; with pgx, `stdlib.OpenDBFromPool(pool)`. For another database, implement the four methods of `Store`. Rows whose `due_at` is null are done with.
- **An ID** is good for one charge, up to 123 letters, digits and `._:@/+=-` that do not end in `:rest`, except that a refused hold may be tried again under its ID. It is the ID of a spend in till too, so give the spends you make yourself, and those of another app or store with the same till app, other IDs. A hold under an ID that till has for another spend fails with `ErrExists` and leaves that spend alone.
- **Clocks.** The times are by the clocks of your machines. Keep them in step, as NTP does: one that is ahead by more than `Grace` may give a hold back before the meter has its record, and that call is not charged. Seconds do no harm.

[quay's chain example](https://github.com/luminyra/quay/tree/main/examples/chain) is a whole app that charges for models this way.

## Hearing from till

`Events` has a function per kind of event. Serve it as a webhook, verified with the app's webhook secrets:

```go
handler, err := till.Webhook{
	Events: till.Events{
		PaymentSucceeded: func(ctx context.Context, m event.Message[event.PaymentData]) error {
			return orders.MarkPaid(ctx, m.Data.Payment.Reference, m.ID)
		},
		SubscriptionUpdated: func(ctx context.Context, m event.Message[event.SubscriptionData]) error {
			return accounts.SetPlan(ctx, m.Data.UserID, m.Data.Subscription.PlanID, m.Data.Subscription.Status)
		},
	},
	Secrets: []string{os.Getenv("TILL_WEBHOOK_SECRET")},
}.Handler()
http.Handle("POST /hooks/till", handler)
```

The handler answers 204 once the function returns nil, and 500 to an error, after which till sends the event again. An event that does not decode is logged and answered 204: no retry would help. Its log records carry `source=till`.

Or consume it from NATS JetStream with dove. The backend of an app reads the consumer that the operator [made for it](https://github.com/luminyra/dove#let-an-app-read-its-own-events-alone), `nats.NewGrantConsumer(conn, nats.Grant{Stream: "TILL_EVENTS", Consumer: "shop"}, events.Dove(), dove.ConsumerConfig{})`; a service of the platform subscribes to `till.Subjects("", "")`, every app's. Name the app you serve in `Events.AppID`: events of another are logged and dropped. An empty `AppID` takes the events of every app and says nothing about it: over a webhook or a consumer that several apps share, always set it. With a wrong one every event is logged, acknowledged and dropped, and does not come again: compare it with the app's ID at ward. Events come at least once: drop an event ID you handled. A body that is not an event, or whose data does not match its type, is marked `dove.Permanent`; a function's error has it delivered again.

The module depends on [till/api](../api), [till/event](../event), dove, hail and gRPC, not on till itself.

### Waiting for payment (source checkout)

After handling any customer action, call `client.WaitPayment(ctx, id, 2*time.Second)`.
It only reads. Check the returned status for success or cancellation. A canceled
context or timeout never cancels the payment. Resume with the same ID.
Use the separate [admin package](admin/README.md) for console operations.
