package till

import (
	"context"
	"fmt"

	"github.com/luminyra/dove"
	"github.com/luminyra/dove/envelope"
	"github.com/luminyra/till/event"
)

// Events handles till's events, each kind with its function; a nil one
// drops its events. Deliveries come at least once: drop an event whose ID
// was handled. Return an error to have the event delivered again.
type Events struct {
	// AppID is the app that the receiver serves. An event of any other fails
	// with event.ErrMalformed, so that it is logged and dropped. Empty takes
	// the events of every app.
	AppID string
	// PaymentSucceeded is told of a payment that was paid: ship the order,
	// or show the credit.
	PaymentSucceeded func(ctx context.Context, m event.Message[event.PaymentData]) error
	// PaymentFailed is told of an attempt to pay that failed; the customer
	// may try again.
	PaymentFailed func(ctx context.Context, m event.Message[event.PaymentData]) error
	// PaymentCanceled is told of a payment canceled or abandoned.
	PaymentCanceled func(ctx context.Context, m event.Message[event.PaymentData]) error
	// PaymentDisputed is told of a payment whose customer disputed it.
	PaymentDisputed func(ctx context.Context, m event.Message[event.PaymentData]) error
	// Refund is told of a refund that succeeded or failed.
	Refund func(ctx context.Context, m event.Message[event.RefundData]) error
	// SubscriptionCreated is told of a subscription that reached Stripe.
	SubscriptionCreated func(ctx context.Context, m event.Message[event.SubscriptionData]) error
	// SubscriptionUpdated is told of a subscription whose status, plan,
	// period or cancellation changed: grant or withdraw what it pays for.
	SubscriptionUpdated func(ctx context.Context, m event.Message[event.SubscriptionData]) error
	// SubscriptionCanceled is told of a subscription that ended.
	SubscriptionCanceled func(ctx context.Context, m event.Message[event.SubscriptionData]) error
	// SubscriptionTrialEnding is told of a trial that ends within three
	// days: remind the customer of the first charge.
	SubscriptionTrialEnding func(ctx context.Context, m event.Message[event.SubscriptionData]) error
	// SubscriptionExpiring is told of a prepaid subscription whose paid time, or
	// trial, ends within three days: remind the customer to pay for the next
	// period, which nothing charges by itself.
	SubscriptionExpiring func(ctx context.Context, m event.Message[event.SubscriptionData]) error
	// SubscriptionCancellationNeeded is told of a deleted customer's
	// subscription in the App Store, which goes on charging them until they
	// cancel it: ask them to, at its ManageURL.
	SubscriptionCancellationNeeded func(ctx context.Context, m event.Message[event.SubscriptionData]) error
	// InvoicePaid is told of an invoice paid, with the payment that paid
	// it when it was not free.
	InvoicePaid func(ctx context.Context, m event.Message[event.InvoiceData]) error
	// InvoicePaymentFailed is told of an attempt to pay an invoice that
	// failed.
	InvoicePaymentFailed func(ctx context.Context, m event.Message[event.InvoiceData]) error
}

// Handle handles the body of an event whose delivery ID is id. Events of
// types it does not know are dropped. A body that is not an event fails with
// an error matching event.ErrMalformed.
//
// An event without data.appId, such as one of a till up to v0.13.0 with its
// other body, fails with an error that does not match it, so that it is not
// acknowledged: it would come without its customer and plan.
func (e Events) Handle(ctx context.Context, id string, body []byte) error {
	t, err := event.TypeOf(body)
	if err != nil {
		return fmt.Errorf("till: %w", err)
	}
	if head, err := envelope.HeadOf(body); err != nil {
		return fmt.Errorf("till: %w", err)
	} else if head.AppID == "" {
		return fmt.Errorf("till: %s names no app in data.appId, as with a till up to v0.13.0, whose events this SDK does not read", t)
	}
	if err := envelope.ForApp(body, e.AppID); err != nil {
		return fmt.Errorf("till: %w", err)
	}
	switch t {
	case event.PaymentSucceeded:
		return deliver(ctx, id, body, e.PaymentSucceeded)
	case event.PaymentFailed:
		return deliver(ctx, id, body, e.PaymentFailed)
	case event.PaymentCanceled:
		return deliver(ctx, id, body, e.PaymentCanceled)
	case event.PaymentDisputed:
		return deliver(ctx, id, body, e.PaymentDisputed)
	case event.RefundSucceeded, event.RefundFailed:
		return deliver(ctx, id, body, e.Refund)
	case event.SubscriptionCreated:
		return deliver(ctx, id, body, e.SubscriptionCreated)
	case event.SubscriptionUpdated:
		return deliver(ctx, id, body, e.SubscriptionUpdated)
	case event.SubscriptionCanceled:
		return deliver(ctx, id, body, e.SubscriptionCanceled)
	case event.SubscriptionTrialEnding:
		return deliver(ctx, id, body, e.SubscriptionTrialEnding)
	case event.SubscriptionExpiring:
		return deliver(ctx, id, body, e.SubscriptionExpiring)
	case event.SubscriptionCancellationNeeded:
		return deliver(ctx, id, body, e.SubscriptionCancellationNeeded)
	case event.InvoicePaid:
		return deliver(ctx, id, body, e.InvoicePaid)
	case event.InvoicePaymentFailed:
		return deliver(ctx, id, body, e.InvoicePaymentFailed)
	}
	return nil
}

func deliver[D any](ctx context.Context, id string, body []byte, fn func(context.Context, event.Message[D]) error) error {
	if fn == nil {
		return nil
	}
	m, err := event.Decode[D](id, body)
	if err != nil {
		return fmt.Errorf("till: %w", err)
	}
	return fn(ctx, m)
}

// Dove returns a dove handler of the events, for a consumer of the stream
// that till publishes to. A body that is not an event can never be handled,
// so its error is marked dove.Permanent.
func (e Events) Dove() dove.Handler { return dove.EventHandler(e.Handle, event.ErrMalformed) }

// NewConsumer consumes the events from src, such as a subscription of
// dove/nats to Subjects("", app) on till's stream.
func NewConsumer(src dove.Source, e Events, cfg dove.ConsumerConfig) *dove.Consumer {
	return dove.NewConsumer(src, e.Dove(), cfg)
}

// Subjects returns the NATS subject filter of every event that till
// publishes of app under prefix, its events.subject_prefix: such as
// till.events.<app>.>. An empty prefix means event.DefaultSubjectPrefix, and
// an empty app takes every app's.
func Subjects(prefix, app string) string { return event.Subjects(prefix, app) }
