// Package stripe defines the payment operations and values used by till.
package stripe

import (
	"context"
	"time"
)

type Payments interface {
	CreatePaymentIntent(ctx context.Context, p Params, idempotencyKey string) (PaymentIntent, error)
	PaymentIntent(ctx context.Context, id string) (PaymentIntent, error)
	CancelPaymentIntent(ctx context.Context, id, idempotencyKey string) (PaymentIntent, error)
	CreateCheckoutSession(ctx context.Context, p Params, idempotencyKey string) (CheckoutSession, error)
	CheckoutSession(ctx context.Context, id string) (CheckoutSession, error)
	ExpireCheckoutSession(ctx context.Context, id, idempotencyKey string) (CheckoutSession, error)
	Charge(ctx context.Context, id string) (Charge, error)
	CreateRefund(ctx context.Context, p Params, idempotencyKey string) (Refund, error)
	Refund(ctx context.Context, id string) (Refund, error)
	Dispute(ctx context.Context, id string) (Dispute, error)
	BalanceTransactions(ctx context.Context, from, to time.Time) ([]BalanceTransaction, error)
}

type Billing interface {
	Price(ctx context.Context, id string) (Price, error)
	CreateCustomer(ctx context.Context, p Params, idempotencyKey string) (Customer, error)
	CreateSubscription(ctx context.Context, p Params, idempotencyKey string) (Subscription, error)
	Subscription(ctx context.Context, id string) (Subscription, error)
	UpdateSubscription(ctx context.Context, id string, p Params, idempotencyKey string) (Subscription, error)
	CancelSubscription(ctx context.Context, id, idempotencyKey string) (Subscription, error)
	Invoice(ctx context.Context, id string) (Invoice, error)
	InvoicesOfIntent(ctx context.Context, intent string) ([]string, error)
}

type CustomerActivity interface {
	LiveSubscriptions(ctx context.Context, customer string) ([]Subscription, error)
	Subscriptions(ctx context.Context, customer string) ([]Subscription, error)
	Refunds(ctx context.Context, paymentIntent string) ([]Refund, error)
	CheckoutSessions(ctx context.Context, customer string) ([]CheckoutSession, error)
	OpenCheckoutSessions(ctx context.Context, customer string) ([]CheckoutSession, error)
	OpenInvoices(ctx context.Context, customer string) ([]Invoice, error)
	PaidInvoices(ctx context.Context, subscription string, since int64) ([]Invoice, error)
	VoidInvoice(ctx context.Context, id string) (Invoice, error)
	HoldInvoice(ctx context.Context, id string) (Invoice, error)
	PendingInvoiceItems(ctx context.Context, customer string) ([]string, error)
	DeleteInvoiceItem(ctx context.Context, id string) error
}

type Gateway interface {
	Payments
	Billing
	CustomerActivity
	Account(ctx context.Context) (Account, error)
}
