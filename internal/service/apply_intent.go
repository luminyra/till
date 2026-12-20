package service

import (
	"context"
	"errors"

	"github.com/luminyra/till/internal/domain"
)

// ApplyIntent brings the payment of a PaymentIntent up to what Stripe says
// of it: a payment that succeeds is posted to the ledger, with its fee once
// Stripe tells it.
type ApplyIntent struct {
	Intent domain.IntentState
	// Payment is till's ID of the payment, from the intent's metadata: it
	// finds a payment that has not recorded its intent yet.
	Payment string
}

type applyIntent struct{ s *Service }

func (h applyIntent) Handle(ctx context.Context, in ApplyIntent) (domain.Payment, error) {
	s := h.s
	p, err := s.store.PaymentByIntent(ctx, in.Intent.ID, true)
	if errors.Is(err, domain.ErrNotFound) && in.Payment != "" {
		p, err = s.store.Payment(ctx, in.Payment, true)
	}
	if err != nil {
		return domain.Payment{}, err
	}
	if err := s.settle(ctx, &p, p.ApplyIntent(in.Intent, s.now())); err != nil {
		return domain.Payment{}, err
	}
	return p, nil
}
