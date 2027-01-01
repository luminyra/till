# Till operator client

Import `github.com/luminyra/till/sdk/go/admin` in a trusted console backend.
Use the origin of the dedicated operator listener. Each request takes the
current operator's Ward access token. Do not forward an app key or a customer's
token. Use HTTPS (loopback HTTP is allowed for tests).

```go
c, err := admin.New(origin)
if err != nil { return err }
if _, err = c.Me(ctx, token); err != nil { return err }
filter := admin.PaymentFilter{Paging: admin.Paging{PageSize: 50}}
for {
    page, err := c.Payments(ctx, token, filter)
    if err != nil { return err }
    // Process page.Payments in the caller's authorized scope.
    if page.NextPageToken == "" { break }
    filter.PageToken = page.NextPageToken
}
```

* Read access covers the overview, payments, credits, subscriptions, disputes,
  reconciliation, ledger, audit, provider versions, apps and price checks.
  Audit details use `json.Number` for untyped numbers.
* Operations include refunds, grants, subscription cancellation and resumption
  and starting reconciliation. Reuse the original idempotency key for the same
  refund or grant. An accepted run can still be in progress. Read
  `Reconciliation` again to see its result.
* Setup covers provider configuration and rollback, onboarding, app settings,
  Ward keys, webhook rotation, backend keys, plans, packs
  and the rules of the till. Keep returned
  secrets in backend secret storage. Pass the current revision where required.
  On conflict, reload and review the proposed change before resubmitting.

Use a context deadline. `NewWithClient` copies the supplied HTTP client,
disables its cookie jar and stops redirects. The SDK adds no retry loop.
Use `errors.As` with `*admin.Error` for HTTP status, request ID, code and field.
