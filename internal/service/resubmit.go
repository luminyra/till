package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/settings"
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

// findSubscription brings a subscription up to what earlier requests for it made
// at Stripe, and reports whether there is anything. Two requests may have made
// two, of which one alone may charge the customer: the one that till has stays, or
// else the one that is furthest, and the others are canceled. Which one stays is
// recorded before any is canceled, so that a webhook that comes meanwhile does not
// have another one stay. When one of them cannot be canceled, it fails, and is to
// be asked again: a pending subscription stays pending until then.
func (s *Service) findSubscription(ctx context.Context, sub domain.Subscription) (domain.Subscription, bool, error) {
	customer, err := s.store.StripeCustomer(ctx, sub.App, sub.Customer)
	if errors.Is(err, domain.ErrNotFound) {
		return sub, false, nil // the customer comes first.
	} else if err != nil {
		return sub, false, err
	}
	// A webhook may have told of it meanwhile.
	if sub, err = s.store.Subscription(ctx, sub.ID(), false); err != nil {
		return sub, false, err
	}
	list, err := s.use(ctx).Stripe.Subscriptions(ctx, customer)
	if noCustomer(err) {
		return sub, false, s.sameAccount(ctx, customer)
	} else if err != nil {
		return sub, false, err
	}
	made := slices.DeleteFunc(list, func(ss stripe.Subscription) bool { return ss.Metadata["till_subscription"] != sub.ID() })
	slices.SortStableFunc(made, func(a, b stripe.Subscription) int {
		return cmp.Or(cmp.Compare(furthest(a), furthest(b)), cmp.Compare(a.Created, b.Created), cmp.Compare(a.ID, b.ID))
	})
	keep := sub.StripeSubscription
	if keep == "" && len(made) > 0 {
		if keep, err = s.store.ClaimSubscription(ctx, sub.ID(), made[0].ID); err != nil {
			return sub, false, err
		}
	}
	for _, ss := range made {
		if ss.ID != keep && !endedAtStripe(ss) {
			if err := s.cancelTwin(ctx, sub, ss.ID); err != nil {
				return sub, false, err
			}
		}
	}
	if keep != "" && (sub.StripeSubscription == "" || sub.Status == domain.SubPending) {
		// With its invoice, which the list leaves out.
		kept, err := s.use(ctx).Stripe.Subscription(ctx, keep)
		if err != nil {
			return sub, false, err
		}
		if sub, err = s.applyKnown(ctx, kept, nil); err != nil {
			return sub, true, err
		}
	}
	for _, ss := range made {
		if ss.ID != keep {
			s.recordTwin(ctx, sub, ss.ID)
		}
	}
	if sub.Flow != domain.CheckoutFlow {
		return sub, keep != "", nil
	}
	return s.findSession(ctx, sub, customer)
}

// findSession is findSubscription for the Checkout Sessions of a subscription, of
// which none is left open but the one that the customer may still pay.
func (s *Service) findSession(ctx context.Context, sub domain.Subscription, customer string) (domain.Subscription, bool, error) {
	list, err := s.use(ctx).Stripe.CheckoutSessions(ctx, customer)
	if noCustomer(err) {
		return sub, sub.StripeSubscription != "", s.sameAccount(ctx, customer)
	} else if err != nil {
		return sub, false, err
	}
	made := slices.DeleteFunc(list, func(cs stripe.CheckoutSession) bool { return cs.ClientReferenceID != sub.ID() })
	keep := sub.StripeCheckoutSession
	if sub.StripeSubscription == "" && keep == "" && len(made) > 0 {
		cs := made[max(0, slices.IndexFunc(made, func(cs stripe.CheckoutSession) bool { return cs.Status == "open" }))]
		// First, so that the others that expire do not end the subscription.
		if sub, err = s.applySubscriptionSession(ctx, cs); err != nil {
			return sub, true, err
		}
		// Another one, if a webhook had it recorded meanwhile.
		keep = sub.StripeCheckoutSession
	}
	for _, cs := range made {
		if cs.ID == keep || cs.Status != "open" {
			continue
		}
		s.log.ErrorContext(ctx, "Stripe has two checkouts of one subscription; one is ended", slog.String("subscription", sub.ID()), slog.String("stripe_checkout_session", cs.ID))
		now, err := s.expireSession(ctx, cs.ID)
		if err == nil && now.Subscription != "" {
			// Paid meanwhile.
			sub, err = s.applySubscriptionSession(ctx, now)
		}
		if err != nil {
			return sub, true, err
		}
	}
	return sub, sub.StripeSubscription != "" || len(made) > 0, nil
}

// furthest orders subscriptions by how much the customer has of them.
func furthest(ss stripe.Subscription) int {
	switch ss.Status {
	case stripe.SubActive, stripe.SubTrialing:
		return 0
	case stripe.SubPastDue:
		return 1
	case stripe.SubUnpaid, stripe.SubPaused:
		return 2
	case stripe.SubCanceled, stripe.SubIncompleteExpired:
		return 4
	}
	return 3
}

func endedAtStripe(ss stripe.Subscription) bool {
	return ss.Status == stripe.SubCanceled || ss.Status == stripe.SubIncompleteExpired
}

// cancelTwin cancels at Stripe a second subscription that was made for one of
// till's, at once.
func (s *Service) cancelTwin(ctx context.Context, sub domain.Subscription, id string) error {
	now, err := s.store.Subscription(ctx, sub.ID(), false)
	if err != nil {
		return err
	}
	if now.StripeSubscription == id {
		return domain.Fail(domain.ErrStripeUnavailable, "", "subscription %s became %s meanwhile", id, sub.ID())
	}
	if _, err := s.use(ctx).Stripe.CancelSubscription(ctx, id, ""); err != nil {
		if _, err = s.endedMeanwhile(ctx, stripe.Subscription{ID: id}, err); err != nil {
			return fmt.Errorf("cancel the second subscription %s of %s: %w", id, sub.ID(), err)
		}
	}
	s.log.ErrorContext(ctx, "Stripe had two subscriptions for one; the second is canceled; what it charged waits in the console to be refunded",
		slog.String("subscription", sub.ID()), slog.String("stripe_subscription", id))
	return nil
}

// sameAccount fails unless till's key is of the account that its Stripe customers
// were made at. An answer that there is no such customer says nothing otherwise:
// what charges them is at the other account.
func (s *Service) sameAccount(ctx context.Context, customer string) error {
	accounts, err := s.store.Accounts(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(accounts, func(a settings.Account) bool { return a.Provider == domain.Stripe })
	if i < 0 {
		return domain.Fail(domain.ErrStripeUnavailable, "", "Stripe does not have customer %s, and till does not know at which account it was made", customer)
	}
	at, err := s.use(ctx).Stripe.Account(ctx)
	if err != nil {
		return err
	}
	if made := accounts[i]; at.ID != made.ID || (at.Livemode && !made.Simulated) != made.Live {
		return domain.Fail(domain.ErrStripeUnavailable, "", "Stripe does not have customer %s: till's key is of account %s (live %v), and the customer was made at %s (live %v)",
			customer, at.ID, at.Livemode, made.ID, made.Live)
	}
	return nil
}
