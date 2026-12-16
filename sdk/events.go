package till

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/luminyra/dove"
	"github.com/luminyra/till/api/event"
)

// Events handles till's events, each kind with its function; a nil one
// drops its events. Deliveries come at least once: drop an event whose ID
// was handled. Return an error to have the event delivered again.
type Events struct {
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
	// InvoicePaid is told of an invoice paid, with the payment that paid
	// it when it was not free.
	InvoicePaid func(ctx context.Context, m event.Message[event.InvoiceData]) error
	// InvoicePaymentFailed is told of an attempt to pay an invoice that
	// failed.
	InvoicePaymentFailed func(ctx context.Context, m event.Message[event.InvoiceData]) error
}

// Handle handles the body of an event whose delivery ID is id. Events of
// types it does not know are dropped.
func (e Events) Handle(ctx context.Context, id string, body []byte) error {
	var head struct {
		Type event.Type `json:"type"`
	}
	if err := json.Unmarshal(body, &head); err != nil {
		return fmt.Errorf("till: event body: %w", err)
	}
	switch head.Type {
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
	var m event.Message[D]
	if err := json.Unmarshal(body, &m); err != nil {
		return fmt.Errorf("till: event body: %w", err)
	}
	if id != "" {
		m.ID = id
	}
	return fn(ctx, m)
}

// Dove returns a dove handler of the events, for a consumer of the stream
// that till publishes to. A body that is not JSON is dropped for good.
func (e Events) Dove() dove.Handler {
	return func(ctx context.Context, m dove.Message) error {
		if !json.Valid(m.Payload) {
			return dove.Permanent(errors.New("till: event body is not JSON"))
		}
		return e.Handle(ctx, m.ID, m.Payload)
	}
}

// NewConsumer consumes the events from src, such as a dove/nats source of
// till's stream over Subjects.
func NewConsumer(src dove.Source, e Events, cfg dove.ConsumerConfig) *dove.Consumer {
	return dove.NewConsumer(src, e.Dove(), cfg)
}

// Subjects returns the subjects of every event under prefix, or under
// event.DefaultSubjectPrefix when it is empty. Subject returns those of an
// app.
func Subjects(prefix string) string {
	if prefix == "" {
		prefix = event.DefaultSubjectPrefix
	}
	return prefix + ".>"
}

// Subject returns the subjects of the events of one app under prefix.
func Subject(prefix, app string) string {
	if prefix == "" {
		prefix = event.DefaultSubjectPrefix
	}
	return prefix + "." + app + ".>"
}
