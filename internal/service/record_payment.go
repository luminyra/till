package service

import (
	"context"

	"github.com/luminyra/till/internal/domain"
)

// RecordPayment records a new payment, before its provider is asked for
// it. A payment of the app under the same idempotency key fails with
// cask.ErrConflict, and one of a deleted customer with ErrCustomerDeleted.
type RecordPayment struct{ Payment domain.Payment }

type recordPayment struct{ s *Service }

func (h recordPayment) Handle(ctx context.Context, in RecordPayment) (domain.Payment, error) {
	p := in.Payment
	if err := h.s.store.LockSubscriber(ctx, p.App, p.Customer); err != nil {
		return domain.Payment{}, err
	}
	if err := h.s.notClosed(ctx, p.App, p.Customer); err != nil {
		return domain.Payment{}, err
	}
	if err := h.s.useAccount(ctx, p.Provider); err != nil {
		return domain.Payment{}, err
	}
	if err := h.s.store.SavePayment(ctx, &p); err != nil {
		return domain.Payment{}, err
	}
	return p, nil
}
