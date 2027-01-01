package payments

import (
	"context"

	"github.com/luminyra/till/internal/domain"
)

// RejectPayment cancels a pending payment that its provider refused to
// take, with the provider's code and message, and returns it as it
// stands: one the provider took meanwhile is left as it is.
type RejectPayment struct {
	Payment       string
	Code, Message string
}

type rejectPayment struct{ s *Service }

func (h rejectPayment) Handle(ctx context.Context, in RejectPayment) (domain.Payment, error) {
	s := h.s
	p, err := s.store.Payment(ctx, in.Payment, true)
	if err != nil {
		return domain.Payment{}, err
	}
	if !p.Reject(in.Code, in.Message, s.now()) {
		return p, nil
	}
	if err := s.store.SavePayment(ctx, &p); err != nil {
		return domain.Payment{}, err
	}
	s.pushPayment(ctx, p)
	return p, s.settlePeriod(ctx, p)
}
