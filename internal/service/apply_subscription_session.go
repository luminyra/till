package service

import (
	"context"
	"errors"

	"github.com/luminyra/till/internal/domain"
)

// ApplySubscriptionSession brings a subscription of the checkout flow up
// to what Stripe says of its Checkout Session: one that expired before it
// made a subscription ends it.
type ApplySubscriptionSession struct {
	Session domain.SessionState
	// Subscription is till's ID of the subscription, the session's
	// client_reference_id.
	Subscription string
}

type applySubscriptionSession struct{ s *Service }

func (h applySubscriptionSession) Handle(ctx context.Context, in ApplySubscriptionSession) (domain.Subscription, error) {
	s := h.s
	sub, err := s.store.SubscriptionBySession(ctx, in.Session.ID, true)
	if errors.Is(err, domain.ErrNotFound) && in.Subscription != "" {
		sub, err = s.store.Subscription(ctx, in.Subscription, true)
		if err == nil && sub.StripeCheckoutSession != "" {
			// A second one that was made for it. What it sold says so itself.
			return sub, nil
		}
	}
	if err != nil {
		return domain.Subscription{}, err
	}
	if sub.ApplySession(in.Session, s.now()) {
		s.pushSubscription(ctx, sub)
	}
	if err := s.store.SaveSubscription(ctx, &sub); err != nil {
		return domain.Subscription{}, err
	}
	return sub, nil
}
