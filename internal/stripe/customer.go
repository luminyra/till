package stripe

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
)

// What a customer still has at Stripe: what may yet charge them, for till to
// stop when they are deleted.

// list reads every page of a list, or fails: a part of it is never returned.
func list[T any](ctx context.Context, c *Client, path string, params func() Params, id func(T) string) ([]T, error) {
	var out []T
	after := ""
	for {
		var page struct {
			Object  string `json:"object"`
			Data    []T    `json:"data"`
			HasMore bool   `json:"has_more"`
		}
		if err := c.do(ctx, http.MethodGet, path, params().Int("limit", 100).Set("starting_after", after), "", &page); err != nil {
			return nil, err
		}
		if page.Object != "list" || page.HasMore && len(page.Data) == 0 {
			// Not the whole list: what is missing may be what is looked for.
			return nil, fmt.Errorf("stripe: GET %s: the answer is no complete list", path)
		}
		out = append(out, page.Data...)
		if !page.HasMore {
			return out, nil
		}
		after = id(page.Data[len(page.Data)-1])
	}
}

// LiveSubscriptions lists the subscriptions of a customer that have not been
// canceled, their latest invoices by ID alone.
func (c *Client) LiveSubscriptions(ctx context.Context, customer string) ([]Subscription, error) {
	return list(ctx, c, "/v1/subscriptions", func() Params { return NewParams().Set("customer", customer) },
		func(s Subscription) string { return s.ID })
}

// Subscriptions lists all subscriptions of a customer, those that ended too,
// their latest invoices by ID alone.
func (c *Client) Subscriptions(ctx context.Context, customer string) ([]Subscription, error) {
	return list(ctx, c, "/v1/subscriptions", func() Params { return NewParams().Set("customer", customer).Set("status", "all") },
		func(s Subscription) string { return s.ID })
}

// Refunds lists all refunds of a PaymentIntent, those that failed or were
// canceled too.
func (c *Client) Refunds(ctx context.Context, paymentIntent string) ([]Refund, error) {
	return list(ctx, c, "/v1/refunds", func() Params { return NewParams().Set("payment_intent", paymentIntent) },
		func(r Refund) string { return r.ID })
}

// CheckoutSessions lists all Checkout Sessions of a customer, those that
// expired too.
func (c *Client) CheckoutSessions(ctx context.Context, customer string) ([]CheckoutSession, error) {
	return list(ctx, c, "/v1/checkout/sessions", func() Params { return NewParams().Set("customer", customer) },
		func(s CheckoutSession) string { return s.ID })
}

// OpenCheckoutSessions lists the Checkout Sessions that a customer may still
// pay.
func (c *Client) OpenCheckoutSessions(ctx context.Context, customer string) ([]CheckoutSession, error) {
	return list(ctx, c, "/v1/checkout/sessions", func() Params { return NewParams().Set("customer", customer).Set("status", "open") },
		func(s CheckoutSession) string { return s.ID })
}

// OpenInvoices lists the invoices of a customer that wait to be paid, with
// their payments.
func (c *Client) OpenInvoices(ctx context.Context, customer string) ([]Invoice, error) {
	return list(ctx, c, "/v1/invoices", func() Params {
		return NewParams().Set("customer", customer).Set("status", InvoiceOpen).Expand("data.payments")
	}, func(i Invoice) string { return i.ID })
}

// PaidInvoices lists the paid invoices of a subscription that were made at
// since, in Unix time, or later.
func (c *Client) PaidInvoices(ctx context.Context, subscription string, since int64) ([]Invoice, error) {
	return list(ctx, c, "/v1/invoices", func() Params {
		return NewParams().Set("subscription", subscription).Set("status", InvoicePaid).Int("created[gte]", since)
	}, func(i Invoice) string { return i.ID })
}

// VoidInvoice makes an open invoice one that nobody can pay any more. Stripe
// refuses for one that is paid, or whose payment is under way.
func (c *Client) VoidInvoice(ctx context.Context, id string) (Invoice, error) {
	var inv Invoice
	err := c.do(ctx, http.MethodPost, "/v1/invoices/"+url.PathEscape(id)+"/void", NewParams(), "", &inv)
	return inv, err
}

// HoldInvoice keeps Stripe from finalizing a draft invoice, and from
// charging it, by itself.
func (c *Client) HoldInvoice(ctx context.Context, id string) (Invoice, error) {
	var inv Invoice
	err := c.do(ctx, http.MethodPost, "/v1/invoices/"+url.PathEscape(id), NewParams().Set("auto_advance", "false"), "", &inv)
	return inv, err
}

// PendingInvoiceItems lists the items of a customer that no invoice has yet,
// such as the prorations of a change of plan: the next invoice charges them,
// also the last one of a subscription that ends with its period.
func (c *Client) PendingInvoiceItems(ctx context.Context, customer string) ([]string, error) {
	type item struct {
		ID string `json:"id"`
	}
	items, err := list(ctx, c, "/v1/invoiceitems", func() Params { return NewParams().Set("customer", customer).Set("pending", "true") },
		func(i item) string { return i.ID })
	ids := make([]string, len(items))
	for i, it := range items {
		ids[i] = it.ID
	}
	return ids, err
}

// DeleteInvoiceItem deletes an item that no invoice has yet.
func (c *Client) DeleteInvoiceItem(ctx context.Context, id string) error {
	var out struct{}
	return c.do(ctx, http.MethodDelete, "/v1/invoiceitems/"+url.PathEscape(id), Params{}, "", &out)
}
