package service

import (
	"context"
	"errors"

	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/stripe"
)

// Stripe knows a request that is sent again by its idempotency key for a day,
// and may do it a second time after. till may have to wait for longer, such as
// for a key in place of one that was revoked. Before it asks again for a refund
// or a subscription, it therefore looks for the one that an earlier request, whose
// answer was lost, may have made. A look that failed, or did not see all there
// is, says nothing: till waits, and does not ask for another.
//
// Payments need no such look: nobody can pay a PaymentIntent or a Checkout
// Session whose secret or address was lost with the answer. Alipay and WeChat Pay
// know a refund by till's ID for good.

// findRefund returns the refund at Stripe that an earlier request for rf made,
// whatever became of it.
func (s *Service) findRefund(ctx context.Context, rf domain.Refund, p domain.Payment) (stripe.Refund, bool, error) {
	if p.StripePaymentIntent == "" {
		return stripe.Refund{}, false, nil // nor can one be made.
	}
	list, err := s.use(ctx).Stripe.Refunds(ctx, p.StripePaymentIntent)
	if err != nil {
		return stripe.Refund{}, false, err
	}
	for _, r := range list {
		if r.Metadata["till_refund"] == rf.ID {
			return r, true, nil
		}
	}
	return stripe.Refund{}, false, nil
}

// findSubscription brings a pending subscription up to what an earlier request
// for it made at Stripe, and reports whether there is anything.
func (s *Service) findSubscription(ctx context.Context, sub domain.Subscription) (domain.Subscription, bool, error) {
	customer, err := s.store.StripeCustomer(ctx, sub.App, sub.Customer)
	if errors.Is(err, domain.ErrNotFound) {
		return sub, false, nil // the customer comes first.
	} else if err != nil {
		return sub, false, err
	}
	if sub.Flow == domain.CheckoutFlow {
		sessions, err := s.use(ctx).Stripe.CheckoutSessions(ctx, customer)
		if err != nil && !noCustomer(err) {
			return sub, false, err
		}
		for _, cs := range sessions {
			if cs.ClientReferenceID == sub.ID() {
				sub, err = s.applySubscriptionSession(ctx, cs)
				return sub, true, err
			}
		}
		return sub, false, nil
	}
	list, err := s.use(ctx).Stripe.Subscriptions(ctx, customer)
	if err != nil && !noCustomer(err) {
		return sub, false, err
	}
	for _, found := range list {
		if found.Metadata["till_subscription"] != sub.ID() {
			continue
		}
		// With its invoice, which the list leaves out.
		ss, err := s.use(ctx).Stripe.Subscription(ctx, found.ID)
		if err != nil {
			return sub, false, err
		}
		sub, err = s.applySubscription(ctx, ss, nil)
		return sub, true, err
	}
	return sub, false, nil
}
