package payments

import (
	"context"

	"github.com/luminyra/till/internal/domain"
)

// RecordPeriod records the payment of a period of a prepaid subscription, before
// its provider is asked for it, and returns the subscription that waits for it.
// The payment that it waited for before is to be canceled. One under the same key
// fails with ErrDuplicate.
type RecordPeriod struct {
	App, Customer, Subscription string
	Plan                        domain.Plan
	Request                     domain.PeriodRequest
}

type recordPeriod struct{ s *Service }

func (h recordPeriod) Handle(ctx context.Context, in RecordPeriod) (domain.Subscription, error) {
	s := h.s
	if err := s.store.LockSubscriber(ctx, in.App, in.Customer); err != nil {
		return domain.Subscription{}, err
	}
	if err := s.notClosed(ctx, in.App, in.Customer); err != nil {
		return domain.Subscription{}, err
	}
	sub, err := s.store.Subscription(ctx, in.Subscription, true)
	if err != nil {
		return domain.Subscription{}, err
	}
	if sub.Status.Final() {
		return domain.Subscription{}, domain.Fail(domain.ErrSubscriptionEnded, "", "pay %s", sub.ID())
	}
	amount := in.Plan.Amount
	replaces := in.Plan.ID != sub.Plan && sub.Status != domain.SubIncomplete
	if replaces {
		unused, err := s.unused(ctx, sub, s.now())
		if err != nil {
			return domain.Subscription{}, err
		}
		if amount -= unused; amount <= 0 {
			return domain.Subscription{}, domain.Fail(domain.ErrInvalid, "What is left of the plan is worth more than the new one costs: change once it is over.",
				"change of %s to %s, with %d left", sub.ID(), in.Plan.ID, unused)
		}
	}
	p, inv, err := s.newPeriod(ctx, &sub, in.Plan, in.Request, amount, replaces)
	if err != nil {
		return domain.Subscription{}, err
	}
	if err := s.savePeriod(ctx, &p, inv); err != nil {
		return domain.Subscription{}, err
	}
	if err := s.store.SaveSubscription(ctx, &sub); err != nil {
		return domain.Subscription{}, err
	}
	return sub, nil
}
