package payments

import (
	"context"
	"errors"
	"log/slog"

	"github.com/luminyra/till/internal/application/payments/stripe"
	"github.com/luminyra/till/internal/domain"
)

// HandleStripeEvent handles a webhook event from Stripe, whose signature
// the caller verified, once: the event's ID is recorded first, and marked
// handled once the changes it led to are done, so that a redelivery
// changes nothing.
type HandleStripeEvent struct{ Event stripe.Event }

type handleStripeEvent struct{ s *Service }

func (h handleStripeEvent) Handle(ctx context.Context, in HandleStripeEvent) (struct{}, error) {
	s, e := h.s, in.Event
	if s.use(ctx).Stripe == nil {
		return struct{}{}, domain.Fail(domain.ErrUnsupported, "", "Stripe event %s without Stripe", e.ID)
	}
	handled, err := s.store.RecordEvent(ctx, e.ID, e.Type, s.now())
	if err != nil {
		return struct{}{}, err
	}
	if handled {
		s.metrics.StripeEvent(ctx, e.Type, "duplicate")
		return struct{}{}, nil
	}
	err = s.handle(ctx, e)
	if errors.Is(err, domain.ErrNotFound) {
		// Not one of till's: another integration of the account made it.
		s.log.DebugContext(ctx, "Stripe event about an object till did not make", slog.String("event", e.ID), slog.String("type", e.Type))
		err = nil
	}
	if err != nil {
		s.metrics.StripeEvent(ctx, e.Type, "failed")
		return struct{}{}, err
	}
	s.metrics.StripeEvent(ctx, e.Type, "handled")
	return struct{}{}, s.store.EventHandled(ctx, e.ID, s.now())
}
