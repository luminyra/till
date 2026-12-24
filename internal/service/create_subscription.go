package service

import (
	"cmp"
	"context"
	"errors"

	"github.com/luminyra/cask"
	"github.com/luminyra/till/internal/domain"
)

// CreateSubscription subscribes a customer to a plan, or returns the
// subscription its idempotency key started: it records the subscription,
// then makes it at Stripe. A user subscribes themselves, to the plans
// users may choose, with the plan's trial.
type CreateSubscription struct {
	Caller
	Request domain.SubscriptionRequest
}

type createSubscription struct{ s *Service }

func (h createSubscription) Handle(ctx context.Context, in CreateSubscription) (domain.Subscription, error) {
	s, c, r := h.s, in.Caller, in.Request
	r.Flow = cmp.Or(r.Flow, domain.IntentFlow)
	customer, err := c.customer(r.Customer)
	if err != nil {
		return domain.Subscription{}, err
	}
	r.Customer = customer
	if err := r.Validate(); err != nil {
		return domain.Subscription{}, err
	}
	plan, ok := s.plan(c.App, r.Plan)
	if !ok {
		return domain.Subscription{}, domain.Fail(domain.ErrInvalid, "plan_id names no plan of the app.", "plan %q of %s", r.Plan, c.App)
	}
	if plan.StripePrice == "" {
		return domain.Subscription{}, domain.Fail(domain.ErrUnsupported, "The plan is sold in the App Store alone.", "plan %s without a Stripe price", plan.ID)
	}
	if !c.Backend {
		switch {
		case !plan.UserSelectable:
			return domain.Subscription{}, domain.Fail(domain.ErrForbidden, "Users may not subscribe themselves to this plan.", "user plan %s", plan.ID)
		case r.TrialDays != 0:
			return domain.Subscription{}, domain.Fail(domain.ErrForbidden, "Only the app's backend sets trial_days.", "user trial of %d days", r.TrialDays)
		}
	}
	sub, err := s.store.SubscriptionByKey(ctx, c.App, r.IdempotencyKey)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		sub = domain.NewSubscription(c.App, r, s.now())
		if sub, err = s.cmd.recordSub.Handle(ctx, RecordSubscription{Subscription: sub}); errors.Is(err, cask.ErrConflict) {
			// Another request with the key won the race.
			sub, err = s.store.SubscriptionByKey(ctx, c.App, r.IdempotencyKey)
		}
		if err != nil {
			return domain.Subscription{}, err
		}
	case err != nil:
		return domain.Subscription{}, err
	}
	if sub.RequestHash != r.Hash() {
		return domain.Subscription{}, domain.Fail(domain.ErrConflict, "", "subscription %s under key %s", sub.ID(), r.IdempotencyKey)
	}
	if sub.Status == domain.SubPending {
		return s.submitSubscription(ctx, sub)
	}
	return sub, nil
}
