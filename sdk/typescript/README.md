# @luminyra/till

Payments, top-ups, refund history, balance, ledger, subscriptions, invoices and App Store submissions.
Browser ES modules with TypeScript declarations and no runtime dependencies.

## Install from source

With Node 22 or later, run `npm ci`, `npm test` and `npm pack` in
`sdk/typescript`. In your application install the resulting archive.

```sh
npm install /path/to/luminyra-till-0.1.0.tgz
```

## Usage

```ts
import { TillClient } from '@luminyra/till'

const till = new TillClient({ baseUrl: '/till', accessToken })
const plans = await till.listPlans()
const balance = await till.getBalance({ customerId: userId, currency: 'USD' })
```

Use the signed-in user's ID for customer paths. Keep one stable
`idempotencyKey` per payment creation, subscription creation or plan change, including retries.
Use 1–128 ASCII letters, digits or the characters `._:@/+=-`.
Browser payments are top-ups. Leave credit grants and issuing refunds to the backend.

## Payment actions and status

```ts
import { paymentAction, waitForPayment } from '@luminyra/till'
const payment = await till.getPayment({ id }, signal)
const action = paymentAction(payment)
if (action.kind === 'redirect') showCheckoutLink(action.url)
if (action.kind === 'qr') renderQRCode(action.codeUrl)
if (action.kind === 'stripe') await confirmWithStripe(action.clientSecret)
const result = await waitForPayment(till, id, { signal, onUpdate: renderStatus })
if (result.status === 'PAYMENT_STATUS_SUCCEEDED') showReceipt(result)
```

Handle the flows your app offers. The action can also carry WeChat JSAPI,
Mini Program, WeChat App or Alipay App parameters, indicate StoreKit, or
report `wait` or `settled`. The caller owns provider SDKs and navigation.
Keep signed parameters and client secrets out of logs. After a redirect,
resume polling with the original payment ID. Only a server-reported success
confirms payment.

Polling uses GetPayment only, resolves on success or cancellation and
honors Retry-After on 429, 502, 503 and 504. The default `intervalMs` is
2000 and `timeoutMs` is 120000. Aborting or reaching the deadline stops
waiting and leaves the payment itself unchanged.

Use the service's HTTPS base URL including any gateway prefix. The sample
paths assume a same-origin gateway. HTTP is allowed only on localhost.
Supply the user's short-lived `accessToken` as a string or a callback
returning the latest token, optionally async. Never ship machine credentials.
You can inject `fetch` for testing.

HTTP failures throw `HttpError` with `status`, `code`, `message`, `details`
and `retryAfter`. Pass an optional `AbortSignal` last to cancel a request.
Fetch and abort errors propagate directly. Writes are never retried automatically.
A request takes at most 30 seconds, plus the wait of a long poll. Set `timeoutMs` for
another limit, or 0 for none but your signal.

## Contracts

The `Till` type namespace follows ProtoJSON with lowerCamelCase,
decimal strings for 64-bit integers, Base64 bytes, enum names and timestamp
strings. Path fields are required. The server enforces business rules.

Review access and HTTP bindings before changing the shared user method
list in [sdk/contract/rpc.json](../../sdk/contract/rpc.json). Run `npm run generate` after
changing this list or the service's [protobuf contracts](../../api/proto).
The [generator](tool/generate.mjs) is the same file in every service.
Change it in [luminyra/.github](https://github.com/luminyra/.github/blob/main/sdk/generate.mjs)
and copy it over. Check in the generated source. `npm test` checks for drift, compiles the
package and its typed consumer, and runs mock transport tests.
