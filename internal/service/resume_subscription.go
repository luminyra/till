package service

import (
	"context"

	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/stripe"
)

// ResumeSubscription undoes the cancellation of a subscription at the end
// of its period.
type ResumeSubscription struct {
	Caller
	Subscription string
}

type resumeSubscription struct{ s *Service }

func (h resumeSubscription) Handle(ctx context.Context, in ResumeSubscription) (domain.Subscription, error) {
	s := h.s
	sub, err := s.Subscription(ctx, in.Caller, in.Subscription)
	switch {
	case err != nil:
		return sub, err
	case sub.Status.Final():
		return sub, domain.Fail(domain.ErrSubscriptionEnded, "", "resume %s", sub.ID())
	case !sub.CancelAtPeriodEnd || sub.StripeSubscription == "":
		return sub, nil
	}
	ss, err := s.stripe.UpdateSubscription(ctx, sub.StripeSubscription, stripe.NewParams().Set("cancel_at_period_end", "false"), "")
	if err != nil {
		return sub, stripeOutcome(sub, "resume", err)
	}
	return s.applySubscription(ctx, ss)
}
