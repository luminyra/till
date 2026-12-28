package payments

import (
	"context"

	"github.com/luminyra/till/internal/application/payments/stripe"
)

// ApplyInvoice records an invoice of a subscription other than its latest,
// such as one paid late, as Stripe says it stands, with the PaymentIntent
// that paid it. The subscription records the invoice's events.
type ApplyInvoice struct {
	Subscription string
	Invoice      stripe.Invoice
	Intent       *stripe.PaymentIntent
}

type applyInvoice struct{ s *Service }

func (h applyInvoice) Handle(ctx context.Context, in ApplyInvoice) (struct{}, error) {
	s := h.s
	sub, err := s.store.Subscription(ctx, in.Subscription, true)
	if err != nil {
		return struct{}{}, err
	}
	inv, payment, events, err := s.applyInvoiceLocked(ctx, sub, in.Invoice, in.Intent)
	if err != nil || len(events) == 0 {
		return struct{}{}, err
	}
	tellInvoice(&sub, inv, payment, events, s.now())
	return struct{}{}, s.store.SaveSubscription(ctx, &sub)
}
