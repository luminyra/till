package payments

import (
	"context"

	"github.com/luminyra/till/internal/domain"
)

// CancelPayment cancels a payment the caller may see that has not
// succeeded: at its provider, or here when it has not reached one.
type CancelPayment struct {
	Caller
	Payment string
}

type cancelPayment struct{ s *Service }

func (h cancelPayment) Handle(ctx context.Context, in CancelPayment) (domain.Payment, error) {
	p, err := h.s.Payment(ctx, in.Caller, in.Payment)
	if err != nil {
		return domain.Payment{}, err
	}
	return h.s.cancel(ctx, p)
}
