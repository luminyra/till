package service

import (
	"context"

	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/stripe"
)

// CancelSubscription ends a subscription the caller may see, at once or,
// with AtPeriodEnd, with its period. Canceling an ended subscription
// returns it.
type CancelSubscription struct {
	Caller
	Subscription string
	AtPeriodEnd  bool
}

type cancelSubscription struct{ s *Service }

func (h cancelSubscription) Handle(ctx context.Context, in CancelSubscription) (domain.Subscription, error) {
	s, atPeriodEnd := h.s, in.AtPeriodEnd
	sub, err := s.Subscription(ctx, in.Caller, in.Subscription)
	if err != nil {
		return sub, err
	}
	switch {
	case sub.Status.Final():
		return sub, nil
	case sub.StripeSubscription != "":
		var ss stripe.Subscription
		// Setting either is idempotent, so a retry needs no key; a key
		// would replay an earlier answer after a resume.
		if atPeriodEnd && sub.Status != domain.SubIncomplete {
			ss, err = s.stripe.UpdateSubscription(ctx, sub.StripeSubscription, stripe.NewParams().Set("cancel_at_period_end", "true"), "")
		} else {
			ss, err = s.stripe.CancelSubscription(ctx, sub.StripeSubscription, "")
		}
		if err != nil {
			// It may have ended already: what Stripe says now decides.
			now, rerr := s.stripe.Subscription(ctx, sub.StripeSubscription)
			if rerr != nil || now.Status != stripe.SubCanceled && now.Status != stripe.SubIncompleteExpired && !(atPeriodEnd && now.CancelAtPeriodEnd) {
				return sub, stripeOutcome(sub, "cancel", err)
			}
			ss = now
		}
		return s.applySubscription(ctx, ss)
	case sub.StripeCheckoutSession != "":
		cs, err := s.stripe.ExpireCheckoutSession(ctx, sub.StripeCheckoutSession, stripeKey(sub.ID(), "expire"))
		if err != nil {
			if cs, err = s.stripe.CheckoutSession(ctx, sub.StripeCheckoutSession); err != nil {
				return sub, stripeOutcome(sub, "cancel", err)
			}
		}
		if sub, err = s.endPending(ctx, sub); err != nil {
			return sub, err
		}
		if cs.Status == "expired" || cs.Subscription == "" {
			return sub, nil
		}
		// Paid meanwhile: end what the checkout made.
		return s.applySubscriptionSession(ctx, cs)
	}
	if sub, err = s.endPending(ctx, sub); err != nil || sub.Status.Final() {
		return sub, err
	}
	// Submitted meanwhile: cancel it at Stripe.
	return h.Handle(ctx, in)
}
