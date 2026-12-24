package service

import (
	"context"

	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/stripe"
	"github.com/luminyra/wake"
)

// CancelSubscription ends a subscription the caller may see, at once or,
// with AtPeriodEnd, with its period. Canceling an ended subscription
// returns it.
type CancelSubscription struct {
	Caller
	Subscription string
	AtPeriodEnd  bool
	// audit is recorded with the change, for one an operator asks for.
	audit *audit
}

type cancelSubscription struct{ s *Service }

func (h cancelSubscription) Handle(ctx context.Context, in CancelSubscription) (domain.Subscription, error) {
	s, atPeriodEnd := h.s, in.AtPeriodEnd
	sub, err := s.Subscription(ctx, in.Caller, in.Subscription)
	if err != nil {
		return sub, err
	}
	if sub.Status.Final() {
		return sub, nil
	}
	if err := s.manages(sub, "cancel it"); err != nil {
		return sub, err
	}
	if err := s.record(ctx, in.audit, wake.Pending, nil); err != nil {
		return sub, err
	}
	switch {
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
				return sub, s.failed(ctx, in.audit, stripeOutcome(sub, "cancel", err))
			}
			ss = now
		}
		return s.applySubscription(ctx, ss, in.audit)
	case sub.StripeCheckoutSession != "":
		cs, err := s.stripe.ExpireCheckoutSession(ctx, sub.StripeCheckoutSession, stripeKey(sub.ID(), "expire"))
		if err != nil {
			if cs, err = s.stripe.CheckoutSession(ctx, sub.StripeCheckoutSession); err != nil {
				return sub, s.failed(ctx, in.audit, stripeOutcome(sub, "cancel", err))
			}
		}
		if sub, err = s.endPending(ctx, sub, in.audit); err != nil {
			return sub, err
		}
		if !sub.Status.Final() {
			// Paid meanwhile, and recorded: cancel it at Stripe.
			return h.Handle(ctx, in)
		}
		if cs.Status == "expired" || cs.Subscription == "" {
			return sub, nil
		}
		// Paid meanwhile: end what the checkout made.
		return s.applySubscriptionSession(ctx, cs)
	}
	if sub, err = s.endPending(ctx, sub, in.audit); err != nil || sub.Status.Final() {
		return sub, err
	}
	// Submitted meanwhile: cancel it at Stripe.
	return h.Handle(ctx, in)
}
