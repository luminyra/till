package payments

import (
	"context"

	"github.com/luminyra/till/internal/domain"
)

// SettleCustomer records that an operator resolved a pending closure.
type SettleCustomer struct {
	App, Customer string
}

type settleCustomer struct{ s *Service }

func (h settleCustomer) Handle(ctx context.Context, in SettleCustomer) (struct{}, error) {
	ok, err := h.s.store.SettleReviewed(ctx, in.App, in.Customer, h.s.now())
	if err != nil {
		return struct{}{}, err
	}
	if !ok {
		return struct{}{}, domain.Fail(domain.ErrNotFound, "The customer does not wait for a person.", "settle customer %q of %s", in.Customer, in.App)
	}
	return struct{}{}, nil
}
