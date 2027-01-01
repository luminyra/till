package payments

import (
	"context"

	"github.com/luminyra/till/internal/domain"
)

// CancelPending cancels a payment that has not reached its provider, and
// returns it as it stands: one submitted meanwhile is left for the caller
// to cancel at the provider.
type CancelPending struct{ Payment string }

type cancelPending struct{ s *Service }

func (h cancelPending) Handle(ctx context.Context, in CancelPending) (domain.Payment, error) {
	s := h.s
	p, err := s.store.Payment(ctx, in.Payment, true)
	if err != nil {
		return domain.Payment{}, err
	}
	if !p.CancelPending(s.now()) {
		return p, nil
	}
	if err := s.store.SavePayment(ctx, &p); err != nil {
		return domain.Payment{}, err
	}
	s.pushPayment(ctx, p)
	return p, s.settlePeriod(ctx, p)
}
