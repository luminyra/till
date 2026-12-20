package domain

import (
	"time"
	"uuid"

	"github.com/luminyra/till/api/event"
	"github.com/luminyra/writ"
)

// Event tells apps' backends of a change of one of their payments,
// refunds, subscriptions or invoices. Its Name is the event's type, such
// as payment.succeeded. Its aggregate is the payment, for the payment and
// refund events, or the subscription, for the subscription and invoice
// events: the one whose ID keys the message, so that one payment's or one
// subscription's events stay in order.
//
// The aggregates record events as they change, and the repository hands
// them to the command with writ.Track once it has written the change.
// Package notify turns them into the messages of the outbox and the
// webhooks, in the command's transaction.
type Event struct {
	writ.EventMeta
	// ID identifies the event: it is the message ID on NATS, the webhook-id
	// of a webhook and the id in the body.
	ID  string
	App string
	// Payment is the payment of a payment event, the payment as a refund
	// left it, or the payment that paid an invoice.
	Payment      *Payment
	Refund       *Refund
	Subscription *Subscription
	Invoice      *Invoice
}

// Type returns the event's type.
func (e *Event) Type() event.Type { return event.Type(e.Name) }

func newEvent(t event.Type, app string, at time.Time) *Event {
	return &Event{Name: string(t), At: at, ID: uuid.NewV7().String(), App: app}
}

// snapshot returns a copy of the payment as it is, without its events.
func (p *Payment) snapshot() *Payment {
	c := *p
	c.Root = writ.LoadRoot(p.ID(), p.Version())
	return &c
}

// snapshot returns a copy of the subscription as it is, without its
// events.
func (s *Subscription) snapshot() *Subscription {
	c := *s
	c.Root = writ.LoadRoot(s.ID(), s.Version())
	return &c
}

// Tell records an event of type t about the payment as it is now.
func (p *Payment) Tell(t event.Type, at time.Time) {
	e := newEvent(t, p.App, at)
	e.Payment = p.snapshot()
	p.Record(e)
}

// TellRefund records an event of type t about a refund of the payment,
// with the payment as it is now.
func (p *Payment) TellRefund(t event.Type, rf Refund, at time.Time) {
	e := newEvent(t, p.App, at)
	e.Refund, e.Payment = &rf, p.snapshot()
	p.Record(e)
}

// Tell records an event of type t about the subscription as it is now.
func (s *Subscription) Tell(t event.Type, at time.Time) {
	e := newEvent(t, s.App, at)
	e.Subscription = s.snapshot()
	s.Record(e)
}

// TellInvoice records an event of type t about an invoice of the
// subscription, with the subscription as it is now and, when paid is not
// nil, the payment that paid the invoice.
func (s *Subscription) TellInvoice(t event.Type, inv Invoice, paid *Payment, at time.Time) {
	e := newEvent(t, s.App, at)
	e.Invoice, e.Subscription = &inv, s.snapshot()
	if paid != nil {
		e.Payment = paid.snapshot()
	}
	s.Record(e)
}

// TrialEnding returns the event that warns that the subscription's trial
// ends soon. It changes nothing of the subscription, which does not record
// it: raise it with writ.Raise.
func (s Subscription) TrialEnding(at time.Time) *Event {
	e := newEvent(event.SubscriptionTrialEnding, s.App, at)
	e.Aggregate, e.Subscription = s.ID(), s.snapshot()
	return e
}
