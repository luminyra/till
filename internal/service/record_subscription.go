package service

import (
	"context"

	"github.com/luminyra/till/internal/domain"
)

// RecordSubscription records a new subscription, before Stripe is asked
// for it. One of the app under the same idempotency key fails with
// cask.ErrConflict, and one that the customer may not have beside another
// with ErrSubscriptionExists. One of a deleted customer fails with
// ErrCustomerDeleted.
type RecordSubscription struct{ Subscription domain.Subscription }

type recordSubscription struct{ s *Service }

func (h recordSubscription) Handle(ctx context.Context, in RecordSubscription) (domain.Subscription, error) {
	sub := in.Subscription
	if err := h.s.oneSubscription(ctx, sub.App, sub.Customer, sub.IdempotencyKey); err != nil {
		return domain.Subscription{}, err
	}
	if err := h.s.notClosed(ctx, sub.App, sub.Customer); err != nil {
		return domain.Subscription{}, err
	}
	if err := h.s.useAccount(ctx, sub.Provider); err != nil {
		return domain.Subscription{}, err
	}
	if err := h.s.store.SaveSubscription(ctx, &sub); err != nil {
		return domain.Subscription{}, err
	}
	return sub, nil
}
