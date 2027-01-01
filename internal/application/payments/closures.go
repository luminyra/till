package payments

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/luminyra/resil"
	"github.com/luminyra/till/internal/application/payments/stripe"
	"github.com/luminyra/till/internal/domain"
)

// What a deleted customer left behind is ended in passes, each of which looks
// at everything again and does what is still to do: a pass that fails, or
// that has to wait, such as for a bank's answer, is followed by another until
// one finds nothing. The customer is settled then, and not before
// closureSettleAfter, so that a request that was under way when they were
// deleted, and made something at a provider after a pass looked there, is
// found too.
//
// Nothing here gives money back: a period that was paid runs to its end.

const (
	// closureLease is how long a pass keeps a closure from the other
	// replicas, and closurePass, shorter, how long it may take.
	closureLease = 5 * time.Minute
	closurePass  = 4 * time.Minute
	// closureSettleAfter is longer than any request to a provider is under
	// way.
	closureSettleAfter = 10 * time.Minute
	// closureInterval is how often a replica looks for closures that are
	// due when nothing wakes it.
	closureInterval = 30 * time.Second
	// closureLate is how old a closure is when its failures are errors in
	// the log, rather than warnings.
	closureLate = time.Hour
	// closureReview is how often till looks again at a closure that waits
	// for a person.
	closureReview = 24 * time.Hour
)

// closureBackoff paces the passes of a closure. They never stop.
var closureBackoff = resil.Retry{Delay: 30 * time.Second, MaxDelay: 15 * time.Minute, Jitter: 0.2}

// The outcomes of a pass, as Metrics counts them.
const (
	// ClosureSettled is one after which nothing can charge the customer.
	ClosureSettled = "settled"
	// ClosureWaiting is one that ended what it could and has to look again.
	ClosureWaiting = "waiting"
	// ClosureFailed is one that a provider or the database failed.
	ClosureFailed = "failed"
	// ClosureReview is one that found something open in till that Stripe
	// does not have, such as when till has the key of another account: a
	// person has to look.
	ClosureReview = "review"
)

// wakeClosures has this replica look for closures that are due now.
func (s *Service) wakeClosures() {
	select {
	case s.closures <- struct{}{}:
	default:
	}
}

// RunClosures ends what could still charge the deleted customers, until ctx
// ends. It runs on each replica. Those that wait for a person are looked at
// when it starts: the Stripe key may be another one now.
func (s *Service) RunClosures(ctx context.Context) error {
	now := s.now()
	if err := s.store.WakeReviews(ctx, now, now.Add(closureLease)); err != nil && ctx.Err() == nil {
		s.log.ErrorContext(ctx, "deleted customers that wait for a person are looked at within a day", slog.Any("error", err))
	}
	timer := time.NewTicker(closureInterval)
	defer timer.Stop()
	for {
		if _, err := s.SettleClosures(ctx); err != nil && ctx.Err() == nil {
			s.log.ErrorContext(ctx, "deleted customers not looked at", slog.Any("error", err))
		}
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
		case <-s.closures:
		}
	}
}

// SettleClosures makes a pass over each closure that is due, and returns how
// many it made. A pass that failed is logged and made again later; an error
// is one of the database's. One whose outcome cannot be written does not keep
// the others from being looked at, and is due again when its lease runs out.
func (s *Service) SettleClosures(ctx context.Context) (int, error) {
	ctx = s.pin(ctx)
	var errs []error
	for n := 0; ; n++ {
		started := s.now()
		c, ok, err := s.store.ClaimClosure(ctx, started, started.Add(closureLease))
		if err != nil || !ok || ctx.Err() != nil {
			return n, errors.Join(append(errs, err)...)
		}
		if err := s.settleClosure(ctx, c, started); err != nil {
			errs = append(errs, fmt.Errorf("customer %s of %s: %w", c.Customer, c.App, err))
		}
	}
}

func (s *Service) settleClosure(ctx context.Context, c Closure, started time.Time) error {
	pass, cancel := context.WithTimeout(ctx, closurePass)
	left, err := s.stopCustomer(pass, c)
	cancel()
	if err != nil && ctx.Err() != nil {
		// till stops: the lease runs out, and another pass is made.
		return nil
	}
	now, quiet := s.now(), c.ClosedAt.Add(closureSettleAfter)
	outcome, next, text := ClosureSettled, now, ""
	switch {
	case err != nil:
		outcome, next, text = ClosureFailed, now.Add(closureBackoff.Backoff(c.Attempts)), err.Error()
		level := slog.LevelWarn
		if now.Sub(c.ClosedAt) >= closureLate {
			level = slog.LevelError
		}
		s.log.Log(ctx, level, "deleted customer may still be charged; trying again", slog.String("app", c.App),
			slog.String("customer", c.Customer), slog.Int("attempts", c.Attempts), slog.Time("next", next), slog.Any("error", err))
	case left.waits != "":
		outcome, next, text = ClosureWaiting, now.Add(closureBackoff.Backoff(c.Attempts)), left.waits
	case len(left.missing) > 0:
		outcome, next, text = ClosureReview, now.Add(closureReview), "Stripe does not have "+strings.Join(left.missing, ", ")
		s.log.ErrorContext(ctx, "deleted customer may still be charged; a person has to look", slog.String("app", c.App),
			slog.String("customer", c.Customer), slog.Any("missing_at_stripe", left.missing))
	case started.Before(quiet):
		outcome, next = ClosureWaiting, quiet
	default:
		s.log.InfoContext(ctx, "deleted customer settled", slog.String("app", c.App), slog.String("customer", c.Customer))
	}
	s.metrics.Closure(ctx, outcome)
	return s.store.FinishClosure(ctx, c, ClosureOutcome{
		Settled: outcome == ClosureSettled, Review: outcome == ClosureReview, Next: next, Error: storable(text),
	}, now)
}

// storable returns the beginning of a provider's text as PostgreSQL takes it:
// without half a character at the end, and without NUL.
func storable(text string) string {
	const most = 2000
	return strings.ReplaceAll(strings.ToValidUTF8(text[:min(len(text), most)], ""), "\x00", "")
}

// closing is one pass over a closure. Its steps do not depend on one
// another: one that fails does not keep the others from being taken.
type closing struct {
	s *Service
	Closure
	errs []error
	left leftover
}

// leftover is what a pass could not end, though nothing failed.
type leftover struct {
	// waits says what has to end by itself.
	waits string
	// missing are what till has as open and Stripe does not have.
	missing []string
}

// fail notes an error. That Stripe does not have something is no failure
// that another try gets over.
func (c *closing) fail(what string, err error) {
	switch {
	case err == nil:
	case stripe.IsNotFound(err):
		c.left.missing = append(c.left.missing, what)
	default:
		c.errs = append(c.errs, fmt.Errorf("%s: %w", what, err))
	}
}

// wait says that something has to end by itself before the customer is
// settled.
func (c *closing) wait(format string, args ...any) { c.left.waits = fmt.Sprintf(format, args...) }

// stopCustomer ends what could still charge a deleted customer, as far as it
// can now.
func (s *Service) stopCustomer(ctx context.Context, cl Closure) (leftover, error) {
	c := &closing{s: s, Closure: cl}
	c.releaseHolds(ctx)
	c.stopPayments(ctx)
	c.stopSubscriptions(ctx)
	return c.left, errors.Join(c.errs...)
}

// releaseHolds gives the credit that the customer's spends hold back to
// their balance, which stays as it is. What a refund holds goes with it.
func (c *closing) releaseHolds(ctx context.Context) {
	s := c.s
	holds, err := s.store.HeldSpends(ctx, TransfersTable, domain.CreditAccount(c.App, c.Customer, "").ID, domain.CodeSpend)
	if err != nil {
		c.fail("held spends", err)
		return
	}
	spends := domain.SpendTransfer(c.App, "")
	for _, h := range holds {
		// The account of "a:b" begins as that of "a" does.
		app, customer, _, ok := creditOwner(h.Account)
		if !ok || app != c.App || customer != c.Customer || len(h.Transfer) <= len(spends) || h.Transfer[:len(spends)] != spends {
			continue
		}
		id := h.Transfer[len(spends):]
		_, err := s.cmd.releaseSpend.Handle(ctx, ReleaseSpend{App: c.App, Backend: true, Spend: id})
		if err != nil && !errors.Is(err, domain.ErrSpendClosed) {
			c.fail("spend "+id, err)
		}
	}
}

// stopPayments cancels the customer's payments that are not paid. One that
// is paid meanwhile stays paid.
func (c *closing) stopPayments(ctx context.Context) {
	s := c.s
	payments, err := s.store.PaymentsToStop(ctx, c.App, c.Customer, c.ClosedAt)
	if err != nil {
		c.fail("payments", err)
		return
	}
	for _, p := range payments {
		if p.Status == domain.Canceled {
			c.fail("canceled payment "+p.ID(), s.recancel(ctx, p))
			continue
		}
		stopped, err := s.cancel(ctx, p)
		switch {
		case errors.Is(err, domain.ErrNotCancelable):
		case err != nil:
			c.fail("payment "+p.ID(), err)
		case !stopped.Status.Final():
			c.wait("payment %s is %s", p.ID(), stopped.Status)
		}
	}
}

// recancel cancels at its provider a payment that till canceled while it was
// being made there, unless that was done.
func (s *Service) recancel(ctx context.Context, p domain.Payment) error {
	switch {
	case trades(p):
		ch, err := s.channel(ctx, p)
		if err != nil {
			return err
		}
		_, err = s.closeTrade(ctx, ch, p)
		return err
	case p.Provider != domain.Stripe:
		return nil
	case p.StripeCheckoutSession == "" && p.StripePaymentIntent == "":
		return nil
	case s.use(ctx).Stripe == nil:
		return s.stripeOff(ctx, p)
	case p.StripeCheckoutSession != "":
		cs, err := s.use(ctx).Stripe.CheckoutSession(ctx, p.StripeCheckoutSession)
		if err != nil || cs.Status != "open" {
			return err
		}
		_, err = s.use(ctx).Stripe.ExpireCheckoutSession(ctx, cs.ID, "")
		return err
	}
	pi, err := s.use(ctx).Stripe.PaymentIntent(ctx, p.StripePaymentIntent)
	if err != nil || pi.Status == stripe.Canceled || pi.Status == stripe.Succeeded {
		return err
	}
	_, err = s.use(ctx).Stripe.CancelPaymentIntent(ctx, pi.ID, "")
	return err
}

// stopSubscriptions ends the customer's subscriptions at Stripe: one whose
// period is paid ends with it, any other at once. Nothing can be done here
// about one of the App Store, which the app was told of.
func (c *closing) stopSubscriptions(ctx context.Context) {
	s := c.s
	open, err := s.store.OpenSubscriptions(ctx, c.App, c.Customer)
	if err != nil {
		c.fail("subscriptions", err)
		return
	}
	known := map[string]bool{}
	for _, sub := range open {
		switch {
		case sub.Provider == domain.AppStore:
		case sub.Prepaid():
			// Nothing recurs: it ends with what is paid, and its open payment
			// is among those that are canceled.
		case sub.StripeSubscription != "":
			known[sub.StripeSubscription] = true
		case sub.StripeCheckoutSession != "":
			c.expireCheckout(ctx, sub)
		default:
			ended, err := s.endPending(ctx, sub, nil)
			c.fail("subscription "+sub.ID(), err)
			if err == nil && ended.StripeSubscription != "" {
				known[ended.StripeSubscription] = true
			} else if err == nil && !ended.Status.Final() {
				c.wait("subscription %s is being made", sub.ID())
			}
		}
	}
	customer, err := s.store.StripeCustomer(ctx, c.App, c.Customer)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		c.fail("Stripe customer", err)
		return
	}
	if customer == "" && len(known) == 0 {
		return
	}
	if s.use(ctx).Stripe == nil {
		// One that was at Stripe before the configuration changed goes on
		// charging there. While till has settings for Stripe that cannot be
		// used, there may be one that till has not heard of.
		if len(known) > 0 || s.use(ctx).Unusable[domain.Stripe] {
			c.fail("subscriptions", s.billing(ctx))
		}
		return
	}
	var live []stripe.Subscription
	if customer != "" {
		live, err = s.use(ctx).Stripe.LiveSubscriptions(ctx, customer)
		if noCustomer(err) {
			// Such as with the key of another account. What till has as
			// open is looked for all the same.
			s.log.WarnContext(ctx, "Stripe does not have a deleted customer", slog.String("app", c.App), slog.String("customer", c.Customer),
				slog.String("stripe_customer", customer))
			err = nil
			if len(known) == 0 {
				// Nothing else tells whether they are at another account.
				err = s.sameAccount(ctx, customer)
			}
			customer = ""
		}
		c.fail("Stripe's subscriptions", err)
	}
	if customer != "" {
		// What Stripe has, whether till heard of it or not.
		c.stopCheckouts(ctx, customer)
		c.voidInvoices(ctx, customer)
		for _, ss := range live {
			known[ss.ID] = true
		}
	}
	for id := range known {
		c.fail("subscription "+id, c.stopSubscription(ctx, id))
	}
	if customer != "" {
		// After the subscriptions, which can be changed until they end.
		c.dropItems(ctx, customer)
	}
}

// noCustomer reports whether err is Stripe's answer that it does not have the
// customer whose things were asked for.
func noCustomer(err error) bool {
	e, ok := errors.AsType[*stripe.Error](err)
	return ok && e.Code == "resource_missing" && (e.Param == "customer" || strings.HasPrefix(e.Message, "No such customer"))
}

// expireCheckout ends a subscription that waits in Stripe's checkout.
func (c *closing) expireCheckout(ctx context.Context, sub domain.Subscription) {
	s := c.s
	if s.use(ctx).Stripe == nil {
		c.fail("subscription "+sub.ID(), s.billing(ctx))
		return
	}
	cs, err := s.expireSession(ctx, sub.StripeCheckoutSession)
	if err == nil {
		// One completed meanwhile made a subscription at Stripe, which is
		// among the customer's.
		_, err = s.applySubscriptionSession(ctx, cs)
	}
	c.fail("checkout of "+sub.ID(), err)
	if err == nil && cs.Status == "open" {
		c.wait("the checkout of %s is open", sub.ID())
	}
}

// expireSession expires a Checkout Session and returns it as it stands.
func (s *Service) expireSession(ctx context.Context, id string) (stripe.CheckoutSession, error) {
	cs, err := s.use(ctx).Stripe.ExpireCheckoutSession(ctx, id, "")
	if err == nil {
		return cs, nil
	}
	// It may have been completed, or have expired.
	now, rerr := s.use(ctx).Stripe.CheckoutSession(ctx, id)
	if rerr != nil || now.Status == "open" {
		return cs, err
	}
	return now, nil
}

func (c *closing) stopCheckouts(ctx context.Context, customer string) {
	sessions, err := c.s.use(ctx).Stripe.OpenCheckoutSessions(ctx, customer)
	c.fail("Stripe's checkouts", err)
	for _, cs := range sessions {
		_, err := c.s.expireSession(ctx, cs.ID)
		c.fail("checkout "+cs.ID, err)
	}
}

// voidInvoices voids what the customer has not paid. An invoice whose
// payment is under way at a bank cannot be voided, and is decided there.
func (c *closing) voidInvoices(ctx context.Context, customer string) {
	s := c.s
	invoices, err := s.use(ctx).Stripe.OpenInvoices(ctx, customer)
	c.fail("Stripe's invoices", err)
	for _, inv := range invoices {
		if inv.PaymentIntent != "" {
			pi, err := s.use(ctx).Stripe.PaymentIntent(ctx, inv.PaymentIntent)
			if err != nil {
				c.fail("invoice "+inv.ID, err)
				continue
			}
			if pi.Status == stripe.Processing {
				c.wait("the payment of invoice %s is under way", inv.ID)
				continue
			}
		}
		if _, err := s.use(ctx).Stripe.VoidInvoice(ctx, inv.ID); err != nil {
			now, rerr := s.use(ctx).Stripe.Invoice(ctx, inv.ID)
			if rerr != nil || now.Status == stripe.InvoiceOpen {
				c.fail("invoice "+inv.ID, err)
				continue
			}
		}
		if err := s.handleInvoice(ctx, inv.ID); err != nil && !errors.Is(err, domain.ErrNotFound) {
			c.fail("invoice "+inv.ID, err)
		}
	}
}

// stopSubscription ends one of the customer's subscriptions at Stripe.
func (c *closing) stopSubscription(ctx context.Context, id string) error {
	s := c.s
	ss, err := s.use(ctx).Stripe.Subscription(ctx, id)
	if err != nil {
		return err
	}
	if ss.Status != stripe.SubCanceled && ss.Status != stripe.SubIncompleteExpired {
		if ss, err = c.endAtStripe(ctx, ss); err != nil {
			return err
		}
	}
	// One that till did not make is ended, and not recorded.
	if _, err := s.applySubscription(ctx, ss, nil); err != nil && !errors.Is(err, domain.ErrNotFound) {
		return err
	}
	return nil
}

// endAtStripe has a live subscription end: with its period when that is paid,
// or in its trial, and at once otherwise.
func (c *closing) endAtStripe(ctx context.Context, ss stripe.Subscription) (stripe.Subscription, error) {
	s := c.s
	if ss.Status == stripe.SubTrialing {
		// Whatever its invoices say: one put in a trial later may have none
		// for it.
		return s.endWithPeriod(ctx, ss)
	}
	processing := false
	if inv := ss.LatestInvoice; inv != nil && inv.Status == stripe.InvoiceOpen && inv.PaymentIntent != "" {
		pi, err := s.use(ctx).Stripe.PaymentIntent(ctx, inv.PaymentIntent)
		if err != nil {
			return ss, err
		}
		processing = pi.Status == stripe.Processing
	}
	if processing {
		// The bank decides whether the period is paid; the next one is
		// not to begin.
		c.wait("the payment of subscription %s is under way", ss.ID)
		if ss.Status == stripe.SubIncomplete {
			return ss, nil
		}
		return s.endWithPeriod(ctx, ss)
	}
	paid, err := s.periodPaid(ctx, ss)
	if err != nil {
		return ss, err
	}
	if inv := ss.LatestInvoice; inv != nil && inv.Status == stripe.InvoiceDraft {
		// The period has just begun, and is not charged yet.
		held, err := s.use(ctx).Stripe.HoldInvoice(ctx, inv.ID)
		if err != nil {
			return ss, err
		}
		switch held.Status {
		case stripe.InvoicePaid:
			paid = paid || held.Bills(ss.CurrentPeriodStart, ss.CurrentPeriodEnd)
		case stripe.InvoiceOpen:
			return ss, fmt.Errorf("invoice %s was charged meanwhile", inv.ID)
		}
	}
	if paid {
		// Also one that is past due for something else than its period.
		switch ss.Status {
		case stripe.SubActive, stripe.SubPastDue, stripe.SubUnpaid:
			return s.endWithPeriod(ctx, ss)
		}
	}
	ended, err := s.use(ctx).Stripe.CancelSubscription(ctx, ss.ID, "")
	if err != nil {
		return s.endedMeanwhile(ctx, ss, err)
	}
	return ended, nil
}

// periodPaid reports whether the current period of a subscription is paid.
// Its latest invoice does not always say so: one made in the middle of the
// period, as in Stripe's dashboard, may be open while the period is paid.
func (s *Service) periodPaid(ctx context.Context, ss stripe.Subscription) (bool, error) {
	inv := ss.LatestInvoice
	if inv == nil || inv.Status == stripe.InvoicePaid && inv.Bills(ss.CurrentPeriodStart, ss.CurrentPeriodEnd) {
		return true, nil
	}
	paid, err := s.use(ctx).Stripe.PaidInvoices(ctx, ss.ID, ss.CurrentPeriodStart)
	return slices.ContainsFunc(paid, func(i stripe.Invoice) bool { return i.Bills(ss.CurrentPeriodStart, ss.CurrentPeriodEnd) }), err
}

// endWithPeriod has a subscription end with its period.
func (s *Service) endWithPeriod(ctx context.Context, ss stripe.Subscription) (stripe.Subscription, error) {
	if ss.CancelAtPeriodEnd {
		return ss, nil
	}
	ending, err := s.use(ctx).Stripe.UpdateSubscription(ctx, ss.ID, stripe.NewParams().Set("cancel_at_period_end", "true"), "")
	if err != nil {
		return s.endedMeanwhile(ctx, ss, err)
	}
	return ending, nil
}

// endedMeanwhile returns a subscription that could not be ended, for err, as
// it had ended.
func (s *Service) endedMeanwhile(ctx context.Context, ss stripe.Subscription, err error) (stripe.Subscription, error) {
	now, rerr := s.use(ctx).Stripe.Subscription(ctx, ss.ID)
	if rerr != nil || now.Status != stripe.SubCanceled && now.Status != stripe.SubIncompleteExpired {
		return ss, err
	}
	return now, nil
}

// dropItems deletes what the customer's next invoice would charge, such as
// what a change of plan added: Stripe charges it also when a subscription
// ends with its period.
func (c *closing) dropItems(ctx context.Context, customer string) {
	items, err := c.s.use(ctx).Stripe.PendingInvoiceItems(ctx, customer)
	c.fail("Stripe's invoice items", err)
	for _, id := range items {
		if err := c.s.use(ctx).Stripe.DeleteInvoiceItem(ctx, id); err != nil && !stripe.IsNotFound(err) {
			c.fail("invoice item "+id, err)
		}
	}
}
