package stripe

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
)

// Billing objects are read as Stripe's API versions from 2025-03-31.basil
// on shape them: an invoice names its subscription under parent, its
// payments in payments and the client secret of its PaymentIntent in
// confirmation_secret, and a subscription's period is its items'. The
// older top-level fields are read too, where they are present.

// Price is the part of a Stripe Price that till reads.
type Price struct {
	ID         string `json:"id"`
	Active     bool   `json:"active"`
	Currency   string `json:"currency"`
	UnitAmount int64  `json:"unit_amount"`
	// Recurring is nil for a one-time price.
	Recurring *struct {
		// Interval is day, week, month or year.
		Interval      string `json:"interval"`
		IntervalCount int    `json:"interval_count"`
	} `json:"recurring"`
}

// Price reads a price.
func (c *Client) Price(ctx context.Context, id string) (Price, error) {
	var p Price
	err := c.do(ctx, http.MethodGet, "/v1/prices/"+url.PathEscape(id), Params{}, "", &p)
	return p, err
}

// Customer is the part of a Stripe Customer that till reads.
type Customer struct {
	ID       string            `json:"id"`
	Metadata map[string]string `json:"metadata"`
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

// The statuses of a Subscription.
const (
	SubIncomplete        = "incomplete"
	SubIncompleteExpired = "incomplete_expired"
	SubTrialing          = "trialing"
	SubActive            = "active"
	SubPastDue           = "past_due"
	SubUnpaid            = "unpaid"
	SubCanceled          = "canceled"
	SubPaused            = "paused"
)

// Subscription is the part of a Stripe Subscription that till reads.
type Subscription struct {
	ID       string            `json:"id"`
	Status   string            `json:"status"`
	Customer string            `json:"-"`
	Metadata map[string]string `json:"metadata"`
	// CancelAtPeriodEnd is true when it ends with its period.
	CancelAtPeriodEnd bool  `json:"cancel_at_period_end"`
	CanceledAt        int64 `json:"canceled_at"`
	TrialEnd          int64 `json:"trial_end"`
	Created           int64 `json:"created"`
	// CurrentPeriodStart and CurrentPeriodEnd are those of its first item.
	CurrentPeriodStart int64 `json:"-"`
	CurrentPeriodEnd   int64 `json:"-"`
	// Item and Price are its first, and only, item and that item's price.
	Item  string `json:"-"`
	Price string `json:"-"`
	// LatestInvoice is its latest invoice: its ID alone unless expanded.
	LatestInvoice *Invoice `json:"-"`
}

// UnmarshalJSON reads a subscription, its customer expanded or not, and the
// period and price of its first item.
func (s *Subscription) UnmarshalJSON(data []byte) error {
	type plain Subscription
	var raw struct {
		plain
		Customer           json.RawMessage `json:"customer"`
		LatestInvoice      json.RawMessage `json:"latest_invoice"`
		CurrentPeriodStart int64           `json:"current_period_start"`
		CurrentPeriodEnd   int64           `json:"current_period_end"`
		Items              struct {
			Data []struct {
				ID                 string          `json:"id"`
				Price              json.RawMessage `json:"price"`
				CurrentPeriodStart int64           `json:"current_period_start"`
				CurrentPeriodEnd   int64           `json:"current_period_end"`
			} `json:"data"`
		} `json:"items"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*s = Subscription(raw.plain)
	s.Customer = objectID(raw.Customer)
	s.CurrentPeriodStart, s.CurrentPeriodEnd = raw.CurrentPeriodStart, raw.CurrentPeriodEnd
	if len(raw.Items.Data) > 0 {
		item := raw.Items.Data[0]
		s.Item, s.Price = item.ID, objectID(item.Price)
		if item.CurrentPeriodEnd != 0 {
			s.CurrentPeriodStart, s.CurrentPeriodEnd = item.CurrentPeriodStart, item.CurrentPeriodEnd
		}
	}
	if len(raw.LatestInvoice) > 0 && string(raw.LatestInvoice) != "null" {
		inv := &Invoice{}
		if err := json.Unmarshal(raw.LatestInvoice, inv); err != nil {
			return err
		}
		s.LatestInvoice = inv
	}
	return nil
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

// The statuses of an Invoice.
const (
	InvoiceDraft         = "draft"
	InvoiceOpen          = "open"
	InvoicePaid          = "paid"
	InvoiceVoid          = "void"
	InvoiceUncollectible = "uncollectible"
)

// Invoice is the part of a Stripe Invoice that till reads.
type Invoice struct {
	ID         string `json:"id"`
	Status     string `json:"status"`
	AmountDue  int64  `json:"amount_due"`
	AmountPaid int64  `json:"amount_paid"`
	Currency   string `json:"currency"`
	// Subscription is the subscription that billed it.
	Subscription     string `json:"-"`
	HostedInvoiceURL string `json:"hosted_invoice_url"`
	Attempted        bool   `json:"attempted"`
	AttemptCount     int    `json:"attempt_count"`
	// NextPaymentAttempt is when Stripe tries to collect it again.
	NextPaymentAttempt int64 `json:"next_payment_attempt"`
	// PeriodStart and PeriodEnd are the period its first line bills.
	PeriodStart int64 `json:"-"`
	PeriodEnd   int64 `json:"-"`
	Created     int64 `json:"created"`
	PaidAt      int64 `json:"-"`
	// Reason is why it was made, such as subscription_cycle for a period.
	Reason string `json:"billing_reason"`
	// lines are the periods that it bills, apart from what changes in the
	// middle of a period add.
	lines []period
	// ClientSecret confirms the PaymentIntent that pays it, when its
	// confirmation_secret is expanded.
	ClientSecret string `json:"-"`
	// PaymentIntent is the PaymentIntent that paid it, or else the latest
	// one that tried, when its payments are expanded.
	PaymentIntent string `json:"-"`
}

type period struct{ start, end int64 }

// Bills reports whether the invoice is for a subscription's period from start
// to end, rather than for a change within it.
func (inv Invoice) Bills(start, end int64) bool {
	for _, l := range inv.lines {
		if l.start <= start && l.end >= end {
			return true
		}
	}
	// Stripe lists the first ten lines with an invoice, and those that begin
	// a period may come after them.
	return (inv.Reason == "subscription_create" || inv.Reason == "subscription_cycle") && inv.Created >= start && inv.Created < end
}

// UnmarshalJSON reads an invoice, in the shape of current API versions or
// of older ones.
func (inv *Invoice) UnmarshalJSON(data []byte) error {
	var id string
	if json.Unmarshal(data, &id) == nil {
		*inv = Invoice{ID: id}
		return nil
	}
	type plain Invoice
	var raw struct {
		plain
		Subscription json.RawMessage `json:"subscription"`
		Parent       *struct {
			SubscriptionDetails *struct {
				Subscription json.RawMessage `json:"subscription"`
			} `json:"subscription_details"`
		} `json:"parent"`
		PeriodStart int64 `json:"period_start"`
		PeriodEnd   int64 `json:"period_end"`
		Lines       struct {
			Data []struct {
				Period struct {
					Start int64 `json:"start"`
					End   int64 `json:"end"`
				} `json:"period"`
				Proration bool `json:"proration"`
				Parent    *struct {
					SubscriptionItemDetails *struct {
						Proration bool `json:"proration"`
					} `json:"subscription_item_details"`
					InvoiceItemDetails *struct {
						Proration bool `json:"proration"`
					} `json:"invoice_item_details"`
				} `json:"parent"`
			} `json:"data"`
		} `json:"lines"`
		StatusTransitions struct {
			PaidAt int64 `json:"paid_at"`
		} `json:"status_transitions"`
		ConfirmationSecret *struct {
			ClientSecret string `json:"client_secret"`
		} `json:"confirmation_secret"`
		Payments *struct {
			Data []struct {
				Status  string `json:"status"`
				Payment struct {
					PaymentIntent json.RawMessage `json:"payment_intent"`
				} `json:"payment"`
			} `json:"data"`
		} `json:"payments"`
		PaymentIntent json.RawMessage `json:"payment_intent"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*inv = Invoice(raw.plain)
	inv.Subscription = objectID(raw.Subscription)
	if p := raw.Parent; inv.Subscription == "" && p != nil && p.SubscriptionDetails != nil {
		inv.Subscription = objectID(p.SubscriptionDetails.Subscription)
	}
	inv.PeriodStart, inv.PeriodEnd = raw.PeriodStart, raw.PeriodEnd
	if len(raw.Lines.Data) > 0 && raw.Lines.Data[0].Period.End != 0 {
		inv.PeriodStart, inv.PeriodEnd = raw.Lines.Data[0].Period.Start, raw.Lines.Data[0].Period.End
	}
	for _, l := range raw.Lines.Data {
		prorated := l.Proration
		if p := l.Parent; p != nil {
			prorated = prorated || p.SubscriptionItemDetails != nil && p.SubscriptionItemDetails.Proration ||
				p.InvoiceItemDetails != nil && p.InvoiceItemDetails.Proration
		}
		if !prorated && l.Period.End != 0 {
			inv.lines = append(inv.lines, period{l.Period.Start, l.Period.End})
		}
	}
	inv.PaidAt = raw.StatusTransitions.PaidAt
	if raw.ConfirmationSecret != nil {
		inv.ClientSecret = raw.ConfirmationSecret.ClientSecret
	}
	inv.PaymentIntent = objectID(raw.PaymentIntent)
	if raw.Payments != nil {
		for _, p := range raw.Payments.Data {
			pi := objectID(p.Payment.PaymentIntent)
			if pi == "" {
				continue
			}
			if p.Status == "paid" {
				inv.PaymentIntent = pi
				break
			}
			if inv.PaymentIntent == "" {
				inv.PaymentIntent = pi
			}
		}
	}
	return nil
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
		if id := objectID(d.Invoice); id != "" {
			out = append(out, id)
		}
	}
	return out, nil
}
