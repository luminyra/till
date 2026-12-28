package stripe

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"

	contract "github.com/luminyra/till/internal/application/payments/stripe"
)

// Billing objects are read as Stripe's API versions from 2025-03-31.basil
// on shape them: an invoice names its subscription under parent, its
// payments in payments and the client secret of its PaymentIntent in
// confirmation_secret, and a subscription's period is its items'. The
// older top-level fields are read too, where they are present.

// Price reads a price.
func (c *Client) Price(ctx context.Context, id string) (Price, error) {
	var p Price
	err := c.do(ctx, http.MethodGet, "/v1/prices/"+url.PathEscape(id), Params{}, "", &p)
	return p, err
}

// CreateCustomer creates a customer.
func (c *Client) CreateCustomer(ctx context.Context, p Params, idempotencyKey string) (Customer, error) {
	var out Customer
	err := c.do(ctx, http.MethodPost, "/v1/customers", p, idempotencyKey, &out)
	return out, err
}

// Customer reads a customer. Of one that was deleted Stripe has the ID alone.
func (c *Client) Customer(ctx context.Context, id string) (Customer, error) {
	var out Customer
	err := c.do(ctx, http.MethodGet, "/v1/customers/"+url.PathEscape(id), Params{}, "", &out)
	return out, err
}

// subscriptionExpand expands what till reads of a subscription's latest
// invoice: the client secret of its payment and its payments.
var subscriptionExpand = []string{"latest_invoice.confirmation_secret", "latest_invoice.payments"}

// CreateSubscription creates a subscription and returns it with its latest
// invoice expanded.
func (c *Client) CreateSubscription(ctx context.Context, p Params, idempotencyKey string) (Subscription, error) {
	var s Subscription
	err := c.do(ctx, http.MethodPost, "/v1/subscriptions", p.Expand(subscriptionExpand...), idempotencyKey, &s)
	return s, err
}

// Subscription reads a subscription with its latest invoice expanded.
func (c *Client) Subscription(ctx context.Context, id string) (Subscription, error) {
	var s Subscription
	err := c.do(ctx, http.MethodGet, "/v1/subscriptions/"+url.PathEscape(id), NewParams().Expand(subscriptionExpand...), "", &s)
	return s, err
}

// UpdateSubscription changes a subscription and returns it with its latest
// invoice expanded.
func (c *Client) UpdateSubscription(ctx context.Context, id string, p Params, idempotencyKey string) (Subscription, error) {
	var s Subscription
	err := c.do(ctx, http.MethodPost, "/v1/subscriptions/"+url.PathEscape(id), p.Expand(subscriptionExpand...), idempotencyKey, &s)
	return s, err
}

// CancelSubscription ends a subscription at once.
func (c *Client) CancelSubscription(ctx context.Context, id, idempotencyKey string) (Subscription, error) {
	var s Subscription
	err := c.do(ctx, http.MethodDelete, "/v1/subscriptions/"+url.PathEscape(id), NewParams().Expand(subscriptionExpand...), idempotencyKey, &s)
	return s, err
}

// Invoice reads an invoice with its payments and confirmation secret.
func (c *Client) Invoice(ctx context.Context, id string) (Invoice, error) {
	var inv Invoice
	err := c.do(ctx, http.MethodGet, "/v1/invoices/"+url.PathEscape(id), NewParams().Expand("confirmation_secret", "payments"), "", &inv)
	return inv, err
}

// InvoicesOfIntent returns the IDs of the invoices that a PaymentIntent
// pays, through Stripe's invoice payments.
func (c *Client) InvoicesOfIntent(ctx context.Context, intent string) ([]string, error) {
	var page struct {
		Data []struct {
			Invoice json.RawMessage `json:"invoice"`
		} `json:"data"`
	}
	p := NewParams().Set("payment[type]", "payment_intent").Set("payment[payment_intent]", intent).Int("limit", 10)
	if err := c.do(ctx, http.MethodGet, "/v1/invoice_payments", p, "", &page); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(page.Data))
	for _, d := range page.Data {
		if id := contract.ObjectID(d.Invoice); id != "" {
			out = append(out, id)
		}
	}
	return out, nil
}
