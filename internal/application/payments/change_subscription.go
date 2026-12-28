package payments

import (
	"context"
	"errors"
	"strings"

	"github.com/luminyra/till/internal/application/payments/stripe"
	"github.com/luminyra/till/internal/domain"
)

// ChangeSubscription moves a subscription to another plan of the same
// currency, once per idempotency key, prorated as Stripe prorates.
type ChangeSubscription struct {
	Caller
	Subscription, Plan, IdempotencyKey string
}

// Validate checks the request.
func (c ChangeSubscription) Validate() error {
	switch {
	case !domain.ValidKey(c.IdempotencyKey):
		return domain.Fail(domain.ErrInvalid, "idempotency_key is required: 1 to 128 letters, digits and ._:@/+=-", "change key %q", c.IdempotencyKey)
	case !domain.ValidPlanID(c.Plan):
		return domain.Fail(domain.ErrInvalid, "plan_id must name one of the app's plans", "plan %q", c.Plan)
	}
	return nil
}

type changeSubscription struct{ s *Service }

func (h changeSubscription) Handle(ctx context.Context, in ChangeSubscription) (domain.Subscription, error) {
	s, c, planID, key := h.s, in.Caller, in.Plan, in.IdempotencyKey
	sub, err := s.Subscription(ctx, c, in.Subscription)
	if err != nil {
		return sub, err
	}
	if err := s.manages(ctx, sub, "change its plan"); err != nil {
		return sub, err
	}
	plan, ok := s.plan(ctx, c.App, planID)
	// What was begun goes on, whatever became of the plan since.
	change, err := s.store.Change(ctx, c.App, key)
	again := err == nil && change.Subscription == sub.ID() && change.Plan == planID
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return sub, err
	}
	if again && change.Applied {
		return sub, nil
	}
	switch {
	case !ok || plan.Retired && !again:
		return sub, domain.Fail(domain.ErrInvalid, "plan_id names no plan of the app.", "plan %q of %s", planID, c.App)
	case plan.StripePrice == "":
		return sub, domain.Fail(domain.ErrUnsupported, "The plan is sold in the App Store alone.", "plan %s without a Stripe price", plan.ID)
	case !c.Backend && !plan.UserSelectable && !again:
		return sub, domain.Fail(domain.ErrForbidden, "Users may not subscribe themselves to this plan.", "user plan %s", plan.ID)
	}
	recordedSub, recordedPlan, err := s.store.RecordChange(ctx, c.App, key, sub.ID(), planID, s.now())
	if err != nil {
		return sub, err
	}
	if recordedSub != sub.ID() || recordedPlan != planID {
		return sub, domain.Fail(domain.ErrConflict, "", "change of %s under key %s", recordedSub, key)
	}
	switch {
	case sub.Status.Final():
		return sub, domain.Fail(domain.ErrSubscriptionEnded, "", "change %s", sub.ID())
	case sub.Plan == planID:
		return sub, s.store.ChangeApplied(ctx, c.App, key, s.now())
	case sub.Status == domain.SubPending:
		return sub, domain.Fail(domain.ErrStripeUnavailable, "", "change of %s before it reached Stripe", sub.ID())
	case sub.StripeSubscription == "" || sub.StripeItem == "":
		return sub, domain.Fail(domain.ErrInvalid, "The subscription's checkout is not complete yet.", "change of %s in checkout", sub.ID())
	}
	if err := s.notClosed(ctx, sub.App, sub.Customer); err != nil {
		return sub, err
	}
	if again {
		// Stripe may have changed it, and the answer was lost.
		ss, err := s.use(ctx).Stripe.Subscription(ctx, sub.StripeSubscription)
		if err != nil {
			return sub, stripeOutcome(sub, "change", err)
		}
		if sub, err = s.applySubscription(ctx, ss, nil); err != nil {
			return sub, err
		}
		if sub.Status.Final() {
			return sub, domain.Fail(domain.ErrSubscriptionEnded, "", "change %s", sub.ID())
		}
		if sub.Plan == planID {
			return sub, s.store.ChangeApplied(ctx, c.App, key, s.now())
		}
	}
	from, err := s.price(ctx, sub.StripePrice)
	if err != nil {
		return sub, stripeOutcome(sub, "price of", err)
	}
	to, err := s.price(ctx, plan.StripePrice)
	if err != nil {
		return sub, stripeOutcome(sub, "price of", err)
	}
	if !strings.EqualFold(from.Currency, to.Currency) {
		return sub, domain.Fail(domain.ErrInvalid, "A subscription changes only to a plan of the same currency.",
			"change of %s from %s to %s", sub.ID(), from.Currency, to.Currency)
	}
	ss, err := s.use(ctx).Stripe.UpdateSubscription(ctx, sub.StripeSubscription, stripe.NewParams().
		Set("items[0][id]", sub.StripeItem).Set("items[0][price]", plan.StripePrice), stripeKey(sub.ID(), "change", key, plan.StripePrice))
	if err != nil {
		return sub, stripeOutcome(sub, "change", err)
	}
	if err := s.store.ChangeApplied(ctx, c.App, key, s.now()); err != nil {
		return sub, err
	}
	return s.applySubscription(ctx, ss, nil)
}
