package payments

import (
	"context"
	"errors"

	"github.com/luminyra/till/internal/application/payments/stripe"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/wake"
)

// ApplySubscription brings a subscription up to what Stripe says of it,
// with its latest invoice and, for a paid one, the PaymentIntent that paid
// it: the invoice's payment is recorded and posted as an order's.
//
// It changes nothing, and returns till's subscription as it is, for a second one
// that was made for it, and for one that is not settled yet, unless Looked allows
// it: others that were made for it would go on unseen.
type ApplySubscription struct {
	Subscription stripe.Subscription
	Intent       *stripe.PaymentIntent
	Looked       looked
	audit        *audit
}

// looked says what is known of others that were made for a subscription.
type looked int

const (
	// notLooked is nothing, as when a webhook tells of one.
	notLooked looked = iota
	// justMade is the answer to the request that made it: right before it there
	// was no other. There may be if till has the ID of one meanwhile.
	justMade
	// othersEnded is what findSubscription found: the others are canceled.
	othersEnded
)

type applySubscription struct{ s *Service }

func (h applySubscription) Handle(ctx context.Context, in ApplySubscription) (domain.Subscription, error) {
	s, ss := h.s, in.Subscription
	sub, err := s.store.SubscriptionByStripe(ctx, ss.ID, true)
	if errors.Is(err, domain.ErrNotFound) && ss.Metadata["till_subscription"] != "" {
		sub, err = s.store.Subscription(ctx, ss.Metadata["till_subscription"], true)
	}
	switch {
	case err != nil:
		return domain.Subscription{}, err
	case sub.StripeSubscription != "" && sub.StripeSubscription != ss.ID,
		!sub.Settled() && (in.Looked == notLooked || in.Looked == justMade && sub.StripeSubscription != ""):
		return sub, nil
	}
	if err := s.applySubscriptionLocked(ctx, &sub, ss, in.Intent); err != nil {
		return domain.Subscription{}, err
	}
	return sub, s.record(ctx, in.audit, wake.Success, nil)
}
