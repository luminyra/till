package payments

import (
	"context"

	"github.com/luminyra/till/internal/domain"
)

// RecordSubscription records a new subscription, before Stripe is asked
// for it. One of the app under the same idempotency key fails with
// ErrDuplicate, and one that the customer may not have beside another
// with ErrSubscriptionExists. One of a deleted customer fails with
// ErrCustomerDeleted.
//
// One that asks for no trial of its own takes the plan's, once for a customer of
// an app: who had a trial, or has one waiting to start, gets none.
type RecordSubscription struct {
	Subscription domain.Subscription
	// PlanTrial is the trial of the plan, in days.
	PlanTrial int
}

type recordSubscription struct{ s *Service }

func (h recordSubscription) Handle(ctx context.Context, in RecordSubscription) (domain.Subscription, error) {
	sub := in.Subscription
	if err := h.s.oneSubscription(ctx, sub.App, sub.Customer, sub.IdempotencyKey); err != nil {
		return domain.Subscription{}, err
	}
	if err := h.s.notClosed(ctx, sub.App, sub.Customer); err != nil {
		return domain.Subscription{}, err
	}
	if sub.TrialDays == 0 {
		// The lock on the subscriber that oneSubscription took lets no other
		// start meanwhile.
		sub.TrialDays = -1
		if in.PlanTrial > 0 {
			had, err := h.s.store.HadTrial(ctx, sub.App, sub.Customer)
			if err != nil {
				return domain.Subscription{}, err
			}
			if !had {
				sub.TrialDays = in.PlanTrial
			}
		}
	}
	if err := h.s.useAccount(ctx, sub.Provider); err != nil {
		return domain.Subscription{}, err
	}
	if err := h.s.store.SaveSubscription(ctx, &sub); err != nil {
		return domain.Subscription{}, err
	}
	return sub, nil
}
