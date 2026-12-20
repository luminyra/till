package service

import (
	"context"

	"github.com/luminyra/till/internal/domain"
)

// RecordSubscription records a new subscription, before Stripe is asked
// for it. One of the app under the same idempotency key fails with
// cask.ErrConflict.
type RecordSubscription struct{ Subscription domain.Subscription }

type recordSubscription struct{ s *Service }

func (h recordSubscription) Handle(ctx context.Context, in RecordSubscription) (domain.Subscription, error) {
	sub := in.Subscription
	if err := h.s.store.SaveSubscription(ctx, &sub); err != nil {
		return domain.Subscription{}, err
	}
	return sub, nil
}
