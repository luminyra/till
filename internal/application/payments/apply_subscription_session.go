package payments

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
	// Subscription is till's ID of the subscription, which the metadata of
	// till's own sessions names, as that of a payment does.
	Subscription string
	// Looked says that it was looked at beside all others that were made for the
	// subscription, or was just made. Without, nothing changes for a subscription
	// that has none yet.
	Looked bool
}

type applySubscriptionSession struct{ s *Service }

func (h applySubscriptionSession) Handle(ctx context.Context, in ApplySubscriptionSession) (domain.Subscription, error) {
	s := h.s
	sub, err := s.store.SubscriptionBySession(ctx, in.Session.ID, true)
	if errors.Is(err, domain.ErrNotFound) && in.Subscription != "" {
		sub, err = s.store.Subscription(ctx, in.Subscription, true)
		if err == nil && (sub.StripeCheckoutSession != "" || !in.Looked) {
			// A second one that was made for it, or one that may be. What it sold
			// says so itself.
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
