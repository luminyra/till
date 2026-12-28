package payments

import (
	"context"
	"errors"

	"github.com/luminyra/till/internal/domain"
)

// ApplySession brings the payment of a Checkout Session up to what Stripe
// says of the session: one that expired unpaid cancels the payment.
type ApplySession struct {
	Session domain.SessionState
	// Payment is till's ID of the payment, the session's
	// client_reference_id.
	Payment string
}

type applySession struct{ s *Service }

func (h applySession) Handle(ctx context.Context, in ApplySession) (domain.Payment, error) {
	s := h.s
	p, err := s.store.PaymentBySession(ctx, in.Session.ID, true)
	if errors.Is(err, domain.ErrNotFound) && in.Payment != "" {
		p, err = s.store.Payment(ctx, in.Payment, true)
	}
	if err != nil {
		return domain.Payment{}, err
	}
	if err := s.settle(ctx, &p, p.ApplySession(in.Session, s.now())); err != nil {
		return domain.Payment{}, err
	}
	return p, nil
}
