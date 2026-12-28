package payments

import (
	"context"

	"github.com/luminyra/till/internal/application/payments/stripe"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/wake"
)

// ResumeSubscription undoes the cancellation of a subscription at the end
// of its period.
type ResumeSubscription struct {
	Caller
	Subscription string
	// audit is recorded with the change, for one an operator asks for.
	audit *audit
}

type resumeSubscription struct{ s *Service }

func (h resumeSubscription) Handle(ctx context.Context, in ResumeSubscription) (domain.Subscription, error) {
	s := h.s
	sub, err := s.Subscription(ctx, in.Caller, in.Subscription)
	if err == nil && !sub.Status.Final() {
		err = s.manages(ctx, sub, "resume it")
	}
	switch {
	case err != nil:
		return sub, err
	case sub.Status.Final():
		return sub, domain.Fail(domain.ErrSubscriptionEnded, "", "resume %s", sub.ID())
	case !sub.CancelAtPeriodEnd || sub.StripeSubscription == "":
		return sub, nil
	}
	if err := s.notClosed(ctx, sub.App, sub.Customer); err != nil {
		return sub, err
	}
	if err := s.record(ctx, in.audit, wake.Pending, nil); err != nil {
		return sub, err
	}
	ss, err := s.use(ctx).Stripe.UpdateSubscription(ctx, sub.StripeSubscription, stripe.NewParams().Set("cancel_at_period_end", "false"), "")
	if err != nil {
		return sub, s.failed(ctx, in.audit, stripeOutcome(sub, "resume", err))
	}
	return s.applySubscription(ctx, ss, in.audit)
}
