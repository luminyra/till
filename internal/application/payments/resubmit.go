package payments

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/luminyra/till/internal/application/payments/stripe"
	"github.com/luminyra/till/internal/application/settings"
	"github.com/luminyra/till/internal/domain"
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

// # One subscription of till's, several at Stripe
//
// Stripe may have several subscriptions that were made for one of till's: S, the
// one that stays, and others, O. O exists when a request was sent again after Stripe
// forgot its idempotency key, or by an earlier till. At most one may go on charging.
//
// The row of till's subscription is in one of these states. Its status does not
// tell them apart: with the checkout flow it is incomplete, not pending, in both
// empty and claimed.
//
//	empty    neither stripe_subscription nor stripe_customer: nobody has looked.
//	claimed  stripe_subscription alone: S is chosen, and O may go on.
//	settled  both: every O that there was has ended.
//	ended    canceled or expired, whichever of the three it was.
//
// Two rules hold it together. A row leaves claimed only for settled, and only in
// findSubscription, after every O was canceled. And whoever brings news of a
// subscription at Stripe while the row is empty or claimed runs findSubscription
// before anything of it is recorded; when that fails, so does the news, and the row
// stays as it is. S never changes once it is claimed.
//
// What stops findSubscription, and what it leaves:
//
//	where                            row      going on at Stripe  who ends it
//	listing fails                    empty    S, O                the next news
//	exit after listing               empty    S, O                the next news
//	exit after claiming              claimed  S, O                the next news
//	canceling O fails, or exit       claimed  S, O                the next news
//	exit after some O were canceled  claimed  S, other O          the next news
//	reading S or recording it fails  claimed  S                   the next news records S
//	exit after recording S           settled  S                   nobody has to
//	recording what O charged fails   settled  S                   Stripe's events of its invoices, the reconciliation
//
// The next news, whichever comes first, and what goes on once it went through:
//
//	news                          empty        claimed      settled, O made since
//	webhook of S                  S            S            S, O: O has a webhook of its own
//	webhook or invoice of O       S            S            S
//	the poller, by PollAfter      S            S            S, O: as above
//	the request sent again        S            S (1)        S, O: as above
//	the answer to the request     S (2)        S            S: it is an O itself, and is canceled
//	reconciliation of a charge    S            S            S
//	cancel, at once               none         none         none
//	cancel, with the period       S, to end    S, to end    S, to end
//	the customer is deleted       none (3)     none (3)     none (3)
//	any, after the customer was
//	deleted in Stripe (4)         none         none         none
//	given up after AbandonAfter   S            S            -
//
//	(1) With the checkout flow the row is not pending, and the request returns it
//	    as it is: the poller comes next.
//	(2) Recorded without a look: the look right before the request found nothing.
//	(3) Or to end with a period that is paid, or the trial.
//	(4) Stripe cancels the active subscriptions of a customer that is deleted, and
//	    lets nothing more be done with them; the customer can still be read, as
//	    deleted: https://docs.stripe.com/api/customers/delete. It does not say
//	    whether their subscriptions are listed after that by customer, or there is
//	    no such customer. Either will do: in the second case, once the account is
//	    known to be the right one, S is read by its ID and recorded as it ended.
//
// News that fails comes again: Stripe sends an event for three days, the poller
// looks every PollAfter, a deleted customer is looked at until nothing is left, and
// who cancels is told to try again. A row that is empty or claimed is pending or
// incomplete, and so the poller's, unless it ended.
//
// When it ended, the poller passes it over, and the webhook alone tells of what was
// still being made then: it ends S and every O, or fails and is sent again. Such a
// row was empty, as one that has an S is not ended but by what becomes of S.
//
// For an O that is made after the row was settled, which takes a process that was
// about to make it and did not live to hear the answer, its own webhook is the one
// that ends it, or, had it failed for three days, that of its next invoice and the
// reconciliation of what that charged.
//
// Checkout Sessions are alike, but harmless: the customer has the address of the
// recorded one alone, and Stripe expires the others within a day. News of any while
// none is recorded has findSession choose one, so that one that expired does not end
// a subscription that another may still start.
//
// The tests in one_subscription_integration_test.go go through these tables.

// findSubscription brings a subscription up to what earlier requests for it made
// at Stripe, and reports whether there is anything. Of several, the one that till
// has stays, or else the one that is furthest, and the others are canceled. When
// one of them cannot be, it fails, and is to be asked again: see above.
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
		if err := s.sameAccount(ctx, customer); err != nil || sub.StripeSubscription == "" || sub.Settled() {
			return sub, sub.StripeSubscription != "", err
		}
		// Deleted at Stripe, which canceled all that charged them.
		kept, err := s.use(ctx).Stripe.Subscription(ctx, sub.StripeSubscription)
		if err != nil {
			return sub, true, err
		}
		sub, err = s.applyLooked(ctx, kept, nil, othersEnded)
		return sub, true, err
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
	if keep != "" && !sub.Settled() {
		// With its invoice, which the list leaves out.
		kept, err := s.use(ctx).Stripe.Subscription(ctx, keep)
		if err != nil {
			return sub, false, err
		}
		if sub, err = s.applyLooked(ctx, kept, nil, othersEnded); err != nil {
			return sub, true, err
		}
	}
	for _, ss := range made { // the row is settled.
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
	made := slices.DeleteFunc(list, func(cs stripe.CheckoutSession) bool { return cs.Metadata["till_subscription"] != sub.ID() })
	keep := sub.StripeCheckoutSession
	if sub.StripeSubscription == "" && keep == "" && len(made) > 0 {
		cs := made[max(0, slices.IndexFunc(made, func(cs stripe.CheckoutSession) bool { return cs.Status == "open" }))]
		// First, so that the others that expire do not end the subscription.
		if sub, err = s.applySessionLooked(ctx, cs, true); err != nil {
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
