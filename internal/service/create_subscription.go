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
	again := true
	sub, err := s.store.SubscriptionByKey(ctx, c.App, r.IdempotencyKey)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		plan, err := h.offered(ctx, c, r)
		if err != nil {
			return domain.Subscription{}, err
		}
		sub = domain.NewSubscription(c.App, r, s.now())
		// What it is asked for with stays as it is now, whatever becomes of the
		// plan: Stripe takes a request again only as it was.
		sub.StripePrice = plan.StripePrice
		if sub.TrialDays == 0 {
			sub.TrialDays = cmp.Or(plan.TrialDays, -1)
		}
		again = false
		if sub, err = s.cmd.recordSub.Handle(ctx, RecordSubscription{Subscription: sub}); errors.Is(err, cask.ErrConflict) {
			// Another request with the key won the race.
			again = true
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
		return s.submitSubscription(ctx, sub, again)
	}
	return sub, nil
}

// offered returns the plan that a request is for, if the caller may subscribe
// to it.
func (h createSubscription) offered(ctx context.Context, c Caller, r domain.SubscriptionRequest) (domain.Plan, error) {
	s := h.s
	if !s.use(ctx).takes(c.App, domain.Stripe) {
		return domain.Plan{}, domain.Fail(domain.ErrUnsupported, "This till takes no new subscriptions for the app now.", "subscriptions closed to %s", c.App)
	}
	plan, ok := s.plan(ctx, c.App, r.Plan)
	if !ok || plan.Retired {
		return domain.Plan{}, domain.Fail(domain.ErrInvalid, "plan_id names no plan of the app.", "plan %q of %s", r.Plan, c.App)
	}
	if plan.StripePrice == "" {
		return domain.Plan{}, domain.Fail(domain.ErrUnsupported, "The plan is sold in the App Store alone.", "plan %s without a Stripe price", plan.ID)
	}
	if !c.Backend {
		switch {
		case !plan.UserSelectable:
			return domain.Plan{}, domain.Fail(domain.ErrForbidden, "Users may not subscribe themselves to this plan.", "user plan %s", plan.ID)
		case r.TrialDays != 0:
			return domain.Plan{}, domain.Fail(domain.ErrForbidden, "Only the app's backend sets trial_days.", "user trial of %d days", r.TrialDays)
		}
	}
	return plan, nil
}
