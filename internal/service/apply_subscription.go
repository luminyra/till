package service

import (
	"context"
	"errors"

	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/stripe"
	"github.com/luminyra/wake"
)

// ApplySubscription brings a subscription up to what Stripe says of it,
// with its latest invoice and, for a paid one, the PaymentIntent that paid
// it: the invoice's payment is recorded and posted as an order's.
type ApplySubscription struct {
	Subscription stripe.Subscription
	Intent       *stripe.PaymentIntent
	audit        *audit
}

type applySubscription struct{ s *Service }

func (h applySubscription) Handle(ctx context.Context, in ApplySubscription) (domain.Subscription, error) {
	s, ss := h.s, in.Subscription
	sub, err := s.store.SubscriptionByStripe(ctx, ss.ID, true)
	if errors.Is(err, domain.ErrNotFound) && ss.Metadata["till_subscription"] != "" {
		sub, err = s.store.Subscription(ctx, ss.Metadata["till_subscription"], true)
	}
	if err != nil {
		return domain.Subscription{}, err
	}
	if err := s.applySubscriptionLocked(ctx, &sub, ss, in.Intent); err != nil {
		return domain.Subscription{}, err
	}
	return sub, s.record(ctx, in.audit, wake.Success, nil)
}
