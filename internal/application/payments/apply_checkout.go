package payments

import (
	"context"

	"github.com/luminyra/till/internal/domain"
)

// ApplyCheckout records what the customer pays a payment's trade with. A
// payment that is final takes none.
type ApplyCheckout struct {
	Payment  string
	Checkout domain.Checkout
}

type applyCheckout struct{ s *Service }

func (h applyCheckout) Handle(ctx context.Context, in ApplyCheckout) (domain.Payment, error) {
	s := h.s
	p, err := s.store.Payment(ctx, in.Payment, true)
	if err != nil {
		return domain.Payment{}, err
	}
	o, ok := p.ApplyCheckout(in.Checkout, s.now())
	if !ok {
		return p, nil
	}
	if err := s.settle(ctx, &p, o); err != nil {
		return domain.Payment{}, err
	}
	return p, nil
}
