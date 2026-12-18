// Package notify tells apps' backends what happened to their payments and
// subscriptions: it
// stages each event in the transaction of the change it tells of, in the
// outbox that the relay publishes to NATS and in the queue of the app's
// webhook, so that an event is sent once the change commits and never for
// a change rolled back.
package notify

import (
	"cmp"
	"context"
	"encoding/json"
	"time"
	"uuid"

	"github.com/luminyra/cask"
	"github.com/luminyra/dove"
	"github.com/luminyra/errs"
	"github.com/luminyra/hail"
	"github.com/luminyra/till/api/event"
	"github.com/luminyra/till/internal/domain"
)

// Stager stages events. A nil Outbox or Webhooks leaves that way out.
type Stager struct {
	DB *cask.DB
	// Outbox stages the events published to NATS, in the transaction of the
	// context; Wake wakes its relay after the commit.
	Outbox dove.Publisher
	Wake   func()
	// Prefix comes before the app and the type in the NATS subject.
	Prefix string
	// Webhooks queues the events of the apps with a webhook.
	Webhooks *hail.Queue
	// HasWebhook reports whether an app has a webhook that takes events
	// of a type.
	HasWebhook func(app string, t event.Type) bool
	Now        func() time.Time
}

// Payment stages an event about a payment.
func (s *Stager) Payment(ctx context.Context, t event.Type, p domain.Payment) error {
	return s.stage(ctx, t, p.App, p.ID, event.PaymentData{Payment: Payment(p)})
}

// Refund stages an event about a refund.
func (s *Stager) Refund(ctx context.Context, t event.Type, r domain.Refund, p domain.Payment) error {
	return s.stage(ctx, t, p.App, p.ID, event.RefundData{Refund: Refund(r), Payment: Payment(p)})
}

// Subscription stages an event about a subscription.
func (s *Stager) Subscription(ctx context.Context, t event.Type, sub domain.Subscription) error {
	return s.stage(ctx, t, sub.App, sub.ID, event.SubscriptionData{Subscription: Subscription(sub)})
}

// Invoice stages an event about an invoice of a subscription, with the
// payment that paid it when p is not nil.
func (s *Stager) Invoice(ctx context.Context, t event.Type, inv domain.Invoice, sub domain.Subscription, p *domain.Payment) error {
	data := event.InvoiceData{Invoice: Invoice(inv), Subscription: Subscription(sub)}
	if p != nil {
		payment := Payment(*p)
		data.Payment = &payment
	}
	return s.stage(ctx, t, sub.App, sub.ID, data)
}

func (s *Stager) stage(ctx context.Context, t event.Type, app, key string, data any) error {
	if s == nil {
		return nil
	}
	id := uuid.NewV7().String()
	body, err := json.Marshal(event.Message[any]{ID: id, Type: t, App: app, Time: s.Now().UTC(), Data: data})
	if err != nil {
		return errs.Wrap(err, "till: encode event")
	}
	if s.Outbox != nil {
		msg := dove.Message{ID: id, Topic: event.Subject(s.Prefix, app, t), Key: key, Payload: body,
			Headers: map[string]string{event.HeaderType: string(t), event.HeaderApp: app}}
		if err := s.Outbox.Publish(ctx, msg); err != nil {
			return errs.Wrap(err, "till: stage event")
		}
		if s.Wake != nil {
			s.DB.AfterCommit(ctx, func(context.Context) { s.Wake() })
		}
	}
	if s.Webhooks != nil && s.HasWebhook != nil && s.HasWebhook(app, t) {
		if err := s.Webhooks.Enqueue(ctx, nil, hail.Event{ID: id, Tenant: app, Key: key, Type: string(t), Payload: body}); err != nil {
			return errs.Wrap(err, "till: queue webhook")
		}
	}
	return nil
}

// Payment returns a payment as events tell of it.
func Payment(p domain.Payment) event.Payment {
	return event.Payment{
		ID: p.ID, CustomerID: p.Customer, Purpose: string(p.Purpose), Amount: p.Amount, Currency: p.Currency,
		Status: string(p.Status), Description: p.Description, Reference: p.Reference, Metadata: p.Metadata,
		AmountRefunded: p.AmountRefunded, Fee: p.Fee, FailureCode: p.FailureCode, FailureMessage: p.FailureMessage,
		Disputed: p.Disputed, StripePaymentIntentID: p.StripePaymentIntent, Provider: string(cmp.Or(p.Provider, domain.Stripe)),
		ProviderTradeID: p.ProviderTrade, Pack: p.Pack, Credit: p.Credit, CreditCurrency: p.CreditCurrency,
		CreatedAt: p.CreatedAt, SucceededAt: p.SucceededAt,
	}
}

// Refund returns a refund as events tell of it.
func Refund(r domain.Refund) event.Refund {
	return event.Refund{
		ID: r.ID, PaymentID: r.PaymentID, Amount: r.Amount, Currency: r.Currency, Status: string(r.Status),
		Reason: r.Reason, FailureReason: r.FailureReason, StripeRefundID: r.StripeRefund, ProviderRefundID: r.ProviderRefund,
		CreatedAt: r.CreatedAt,
	}
}

// Subscription returns a subscription as events tell of it.
func Subscription(s domain.Subscription) event.Subscription {
	return event.Subscription{
		ID: s.ID, CustomerID: s.Customer, PlanID: s.Plan, Status: string(s.Status), Reference: s.Reference,
		Metadata: s.Metadata, CurrentPeriodStart: s.CurrentPeriodStart, CurrentPeriodEnd: s.CurrentPeriodEnd,
		TrialEnd: s.TrialEnd, CancelAtPeriodEnd: s.CancelAtPeriodEnd, CanceledAt: s.CanceledAt,
		StripeSubscriptionID: s.StripeSubscription, CreatedAt: s.CreatedAt,
	}
}

// Invoice returns an invoice as events tell of it.
func Invoice(i domain.Invoice) event.Invoice {
	return event.Invoice{
		ID: i.ID, SubscriptionID: i.SubscriptionID, PaymentID: i.PaymentID, AmountDue: i.AmountDue,
		AmountPaid: i.AmountPaid, Currency: i.Currency, Status: string(i.Status), PeriodStart: i.PeriodStart,
		PeriodEnd: i.PeriodEnd, HostedInvoiceURL: i.HostedURL, AttemptCount: i.AttemptCount,
		NextAttemptAt: i.NextAttemptAt, StripeInvoiceID: i.StripeInvoice, CreatedAt: i.CreatedAt, PaidAt: i.PaidAt,
	}
}
