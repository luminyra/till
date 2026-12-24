# till/sdk

The Go SDK of [till](https://github.com/luminyra/till) for an app's backend. The package is named `till`; import it by name:

```go
import till "github.com/luminyra/till/sdk"
```

```sh
go get github.com/luminyra/till/sdk@latest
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

## Hearing from till

`Events` has a function per kind of event. Serve it as a webhook, verified with the app's webhook secrets:

```go
handler, err := till.Webhook{
	Events: till.Events{
		PaymentSucceeded: func(ctx context.Context, m event.Message[event.PaymentData]) error {
			return orders.MarkPaid(ctx, m.Data.Payment.Reference, m.ID)
		},
		SubscriptionUpdated: func(ctx context.Context, m event.Message[event.SubscriptionData]) error {
			return accounts.SetPlan(ctx, m.Data.Subscription.CustomerID, m.Data.Subscription.PlanID, m.Data.Subscription.Status)
		},
	},
	Secrets: []string{os.Getenv("TILL_WEBHOOK_SECRET")},
}.Handler()
http.Handle("POST /hooks/till", handler)
```

The handler answers 204 once the function returns nil, and 500 to an error, after which till sends the event again. An event that does not decode is logged and answered 204: no retry would help. Its log records carry `source=till`.

Or consume it from NATS JetStream with dove, `till.NewConsumer(source, events, dove.ConsumerConfig{})`, over `till.Subject("", "shop")`. Events come at least once: drop an event ID you handled. A body that is not an event, or whose data does not match its type, is marked `dove.Permanent`; a function's error has it delivered again.

The module depends on [till/api](../api), [till/event](../event), dove, hail and gRPC, not on till itself.
