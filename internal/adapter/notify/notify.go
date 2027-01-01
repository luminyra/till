// Package notify tells apps' backends what happened to their payments and
// subscriptions. The aggregates record till's events as domain.Event; in
// the transaction of the command that saved them, writsql.CommitTo hands
// them to two sinks: Webhooks queues them for the apps' webhooks, and
// writsql.Outbox stages the messages Mapper makes of them in the outbox,
// which the relay publishes to NATS.
// An event is sent once the change commits, and never for a change rolled
// back.
package notify

import (
	"cmp"
	"context"
	"encoding/json"

	"github.com/luminyra/cask"
	"github.com/luminyra/dove"
	"github.com/luminyra/dove/outbox"
	"github.com/luminyra/errs"
	"github.com/luminyra/hail"
	"github.com/luminyra/till/event"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/writ"
	"github.com/luminyra/writ/writsql"
)

// Events says how transactional commands publish domain events: in the
// command's transaction, events are queued for apps' webhooks and staged in the
// outbox for NATS.
type Events struct {
	// Outbox stages the events that its relay publishes to NATS; nil
	// stages none, and runs the changes in a transaction of the database.
	Outbox *outbox.Outbox
	// Publish says whether the events go to NATS, on Prefix, the app and
	// the type.
	Publish bool
	Prefix  string
	// Webhooks queues the events of the apps whose webhook takes them, as
	// HasWebhook says; nil queues none.
	Webhooks   *hail.Queue
	HasWebhook func(app string, t event.Type) bool
}

// Commit returns the writ.Layer that runs a change command in a transaction of
// db and delivers its recorded domain events to the configured webhook and
// outbox sinks.
func Commit(db *cask.DB, events Events) writ.Layer {
	sinks := []writsql.Sink{Webhooks(events.Webhooks, events.HasWebhook)}
	if events.Outbox != nil {
		sinks = append(sinks, writsql.Outbox(db, events.Outbox, Mapper(events.Prefix, events.Publish), writsql.WithoutHeaders()))
	}
	return writsql.CommitTo(db, sinks...)
}

// Mapper returns the mapper of the outbox's sink: the message that publishes
// an event to NATS, on prefix, the app and the type, keyed by its payment's
// or subscription's ID, with till's headers. With publish false, as when
// till's events are not published, it stages none.
func Mapper(prefix string, publish bool) writsql.Mapper {
	return func(_ context.Context, e writ.Event) ([]dove.Message, error) {
		ev, ok := e.(*domain.Event)
		if !ok || !publish {
			return nil, nil
		}
		body, err := Body(ev)
		if err != nil {
			return nil, err
		}
		t := ev.Type()
		return []dove.Message{{
			ID: ev.ID, Topic: event.Subject(prefix, ev.App, t), Key: ev.Aggregate, Payload: body, Time: ev.At,
			Headers: map[string]string{dove.HeaderContentType: "application/json", event.HeaderType: string(t), event.HeaderApp: ev.App},
		}}, nil
	}
}

// Webhooks returns the sink of writsql.CommitTo that queues a command's
// events for the webhooks of their apps, in its transaction, beside the
// outbox's sink. hasWebhook reports whether an app has a webhook that
// takes events of a type. A nil queue queues nothing.
func Webhooks(queue *hail.Queue, hasWebhook func(app string, t event.Type) bool) writsql.Sink {
	return func(ctx context.Context, events []writ.Event) error {
		if queue == nil || hasWebhook == nil {
			return nil
		}
		for _, e := range events {
			ev, ok := e.(*domain.Event)
			if !ok || !hasWebhook(ev.App, ev.Type()) {
				continue
			}
			body, err := Body(ev)
			if err != nil {
				return err
			}
			if err := queue.Enqueue(ctx, nil, hail.Event{ID: ev.ID, Tenant: ev.App, Key: ev.Aggregate, Type: ev.Name, Payload: body}); err != nil {
				return errs.Wrap(err, "till: queue webhook")
			}
		}
		return nil
	}
}

// Body returns the body of an event, the same on NATS and in a webhook.
func Body(e *domain.Event) ([]byte, error) {
	var data any
	switch {
	case e.Invoice != nil:
		d := event.InvoiceData{AppID: e.App, UserID: e.Subscription.Customer, Invoice: Invoice(*e.Invoice), Subscription: Subscription(*e.Subscription)}
		if e.Payment != nil {
			p := Payment(*e.Payment)
			d.Payment = &p
		}
		data = d
	case e.Refund != nil:
		data = event.RefundData{AppID: e.App, UserID: e.Payment.Customer, Refund: Refund(*e.Refund), Payment: Payment(*e.Payment)}
	case e.Subscription != nil:
		data = event.SubscriptionData{AppID: e.App, UserID: e.Subscription.Customer, Subscription: Subscription(*e.Subscription)}
	default:
		data = event.PaymentData{AppID: e.App, UserID: e.Payment.Customer, Payment: Payment(*e.Payment)}
	}
	body, err := json.Marshal(event.Message[any]{Type: e.Type(), Timestamp: e.At.UTC(), Data: data})
	if err != nil {
		return nil, errs.Wrap(err, "till: encode event")
	}
	return body, nil
}

// Payment returns a payment as events tell of it.
func Payment(p domain.Payment) event.Payment {
	return event.Payment{
		ID: p.ID(), CustomerID: p.Customer, Purpose: string(p.Purpose), Amount: p.Amount, Currency: p.Currency,
		Status: string(p.Status), Description: p.Description, Reference: p.Reference, Metadata: p.Metadata,
		AmountRefunded: p.AmountRefunded, Fee: p.Fee, FailureCode: p.FailureCode, FailureMessage: p.FailureMessage,
		Disputed: p.Disputed, StripePaymentIntentID: p.StripePaymentIntent, Provider: string(cmp.Or(p.Provider, domain.Stripe)),
		ProviderTradeID: p.ProviderTrade, Pack: p.Pack, Credit: p.Credit, CreditCurrency: p.CreditCurrency,
		CreateTime: p.CreatedAt, SucceedTime: p.SucceededAt,
	}
}

// Refund returns a refund as events tell of it.
func Refund(r domain.Refund) event.Refund {
	return event.Refund{
		ID: r.ID, PaymentID: r.PaymentID, Amount: r.Amount, Currency: r.Currency, Status: string(r.Status),
		Reason: r.Reason, FailureReason: r.FailureReason, StripeRefundID: r.StripeRefund, ProviderRefundID: r.ProviderRefund,
		CreateTime: r.CreatedAt,
	}
}

// Subscription returns a subscription as events tell of it.
func Subscription(s domain.Subscription) event.Subscription {
	return event.Subscription{
		ID: s.ID(), CustomerID: s.Customer, PlanID: s.Plan, Status: string(s.Status), Reference: s.Reference,
		Metadata: s.Metadata, CurrentPeriodStart: s.CurrentPeriodStart, CurrentPeriodEnd: s.CurrentPeriodEnd,
		TrialEnd: s.TrialEnd, CancelAtPeriodEnd: s.CancelAtPeriodEnd, CancelTime: s.CanceledAt,
		StripeSubscriptionID: s.StripeSubscription, CreateTime: s.CreatedAt, Provider: string(cmp.Or(s.Provider, domain.Stripe)),
		ManageURL: s.ManageURL(), AppStoreOriginalTransactionID: s.AppStoreOriginal, Prepaid: s.Prepaid(),
	}
}

// Invoice returns an invoice as events tell of it.
func Invoice(i domain.Invoice) event.Invoice {
	return event.Invoice{
		ID: i.ID, SubscriptionID: i.SubscriptionID, PaymentID: i.PaymentID, AmountDue: i.AmountDue,
		AmountPaid: i.AmountPaid, Currency: i.Currency, Status: string(i.Status), PeriodStart: i.PeriodStart,
		PeriodEnd: i.PeriodEnd, HostedInvoiceURL: i.HostedURL, AttemptCount: i.AttemptCount,
		NextAttemptTime: i.NextAttemptAt, StripeInvoiceID: i.StripeInvoice, CreateTime: i.CreatedAt, PaidTime: i.PaidAt,
		AppStoreTransactionID: i.AppStoreTransaction,
	}
}
