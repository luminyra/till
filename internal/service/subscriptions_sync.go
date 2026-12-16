package service

// Keeping subscriptions in step with Stripe: the webhooks and the poller
// apply Stripe's subscriptions and invoices, which are the truth.

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"maps"
	"strings"
	"time"

	"github.com/luminyra/till/api/event"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/stripe"
)

// subscriptionStatusOf maps a Stripe subscription's status to a
// subscription's. A paused subscription, whose trial ended without a way to
// pay, is not paid for: unpaid.
func subscriptionStatusOf(status string) domain.SubscriptionStatus {
	switch status {
	case stripe.SubTrialing:
		return domain.SubTrialing
	case stripe.SubActive:
		return domain.SubActive
	case stripe.SubPastDue:
		return domain.SubPastDue
	case stripe.SubUnpaid, stripe.SubPaused:
		return domain.SubUnpaid
	case stripe.SubCanceled:
		return domain.SubCanceled
	case stripe.SubIncompleteExpired:
		return domain.SubIncompleteExpired
	}
	return domain.SubIncomplete
}

func unix(t int64) time.Time {
	if t <= 0 {
		return time.Time{}
	}
	return time.Unix(t, 0).UTC()
}

// updated reports whether a subscription changed in a way that its
// subscription.updated event tells of.
func updated(a, b domain.Subscription) bool {
	return a.Status != b.Status || a.Plan != b.Plan || !a.CurrentPeriodStart.Equal(b.CurrentPeriodStart) ||
		!a.CurrentPeriodEnd.Equal(b.CurrentPeriodEnd) || !a.TrialEnd.Equal(b.TrialEnd) ||
		a.CancelAtPeriodEnd != b.CancelAtPeriodEnd || !a.CanceledAt.Equal(b.CanceledAt)
}

// subscriptionChanged reports whether anything but the time of the last
// look changed.
func subscriptionChanged(a, b domain.Subscription) bool {
	return updated(a, b) || a.StripeSubscription != b.StripeSubscription || a.StripeCheckoutSession != b.StripeCheckoutSession ||
		a.CheckoutURL != b.CheckoutURL || a.ClientSecret != b.ClientSecret || a.LatestInvoice != b.LatestInvoice ||
		a.StripePrice != b.StripePrice || a.StripeItem != b.StripeItem || a.StripeCustomer != b.StripeCustomer
}

// invoiceIntent reads the PaymentIntent that paid an invoice, with its
// charge and the charge's balance transaction, when the invoice was paid.
func (s *Service) invoiceIntent(ctx context.Context, inv *stripe.Invoice) (*stripe.PaymentIntent, error) {
	if inv == nil || inv.Status != stripe.InvoicePaid || inv.AmountPaid <= 0 || inv.PaymentIntent == "" {
		return nil, nil
	}
	pi, err := s.stripe.PaymentIntent(ctx, inv.PaymentIntent)
	if err != nil {
		return nil, err
	}
	return &pi, nil
}

// applySubscription brings a subscription up to what Stripe says of it,
// with its latest invoice. Stripe's object is the truth, read from the API:
// its status may go from active to past_due and back, but a subscription
// that ended never comes back, and invoices only move forward.
func (s *Service) applySubscription(ctx context.Context, ss stripe.Subscription) (domain.Subscription, error) {
	pi, err := s.invoiceIntent(ctx, ss.LatestInvoice)
	if err != nil {
		return domain.Subscription{}, err
	}
	if inv := ss.LatestInvoice; inv != nil && inv.Currency != "" {
		if err := s.openCurrency(ctx, strings.ToUpper(inv.Currency)); err != nil {
			return domain.Subscription{}, err
		}
	}
	var sub domain.Subscription
	err = s.db.Tx(ctx, func(ctx context.Context) error {
		var err error
		sub, err = s.store.SubscriptionByStripe(ctx, ss.ID, true)
		if errors.Is(err, domain.ErrNotFound) && ss.Metadata["till_subscription"] != "" {
			sub, err = s.store.Subscription(ctx, ss.Metadata["till_subscription"], true)
		}
		if err != nil {
			return err
		}
		return s.applySubscriptionLocked(ctx, &sub, ss, pi)
	})
	if err == nil && sub.Status.Final() && ss.Status != stripe.SubCanceled && ss.Status != stripe.SubIncompleteExpired {
		// Ended here while it was being made at Stripe.
		if _, cerr := s.stripe.CancelSubscription(ctx, ss.ID, ""); cerr != nil {
			s.log.WarnContext(ctx, "Stripe subscription of an ended one not canceled", slog.String("subscription", sub.ID), slog.Any("error", cerr))
		}
	}
	return sub, err
}

func (s *Service) applySubscriptionLocked(ctx context.Context, sub *domain.Subscription, ss stripe.Subscription, pi *stripe.PaymentIntent) error {
	old := *sub
	now := s.now()
	sub.StripeSubscription = ss.ID
	sub.StripeCustomer = cmp.Or(ss.Customer, sub.StripeCustomer)
	sub.StripeItem = cmp.Or(ss.Item, sub.StripeItem)
	if ss.Price != "" {
		sub.StripePrice = ss.Price
		sub.Plan = cmp.Or(s.planOfPrice(sub.App, ss.Price), sub.Plan)
	}
	if !sub.Status.Final() {
		sub.Status = subscriptionStatusOf(ss.Status)
	}
	if ss.CurrentPeriodEnd > 0 {
		sub.CurrentPeriodStart, sub.CurrentPeriodEnd = unix(ss.CurrentPeriodStart), unix(ss.CurrentPeriodEnd)
	}
	sub.TrialEnd = unix(ss.TrialEnd)
	sub.CancelAtPeriodEnd = ss.CancelAtPeriodEnd && !sub.Status.Final()
	sub.CanceledAt = cmp.Or(unix(ss.CanceledAt), sub.CanceledAt)
	if sub.Status != domain.SubIncomplete {
		sub.CheckoutURL = ""
	}
	var (
		inv      domain.Invoice
		payment  *domain.Payment
		invoiced []event.Type
	)
	if latest := ss.LatestInvoice; latest != nil && latest.Status != "" && latest.Status != stripe.InvoiceDraft {
		var err error
		if inv, payment, invoiced, err = s.applyInvoiceLocked(ctx, *sub, *latest, pi); err != nil {
			return err
		}
		sub.LatestInvoice = inv.ID
		awaiting := sub.Status == domain.SubIncomplete || sub.Status == domain.SubPastDue || sub.Status == domain.SubUnpaid
		if inv.Status == domain.InvoiceOpen && awaiting {
			sub.ClientSecret = cmp.Or(latest.ClientSecret, sub.ClientSecret)
		} else {
			sub.ClientSecret = ""
		}
	}
	if sub.Status.Final() {
		sub.ClientSecret = ""
	}
	sub.CheckedAt = now
	if subscriptionChanged(old, *sub) {
		sub.UpdatedAt = now
		s.pushSubscription(ctx, *sub)
	}
	if err := s.store.UpdateSubscription(ctx, *sub); err != nil {
		return err
	}
	var events []event.Type
	switch {
	case old.StripeSubscription == "" && !old.Status.Final():
		events = append(events, event.SubscriptionCreated)
	case updated(old, *sub) && !(sub.Status.Final() && !old.Status.Final()):
		events = append(events, event.SubscriptionUpdated)
	}
	if sub.Status.Final() && !old.Status.Final() {
		events = append(events, event.SubscriptionCanceled)
	}
	for _, t := range events {
		if err := s.notify.Subscription(ctx, t, *sub); err != nil {
			return err
		}
	}
	for _, t := range invoiced {
		var p *domain.Payment
		if t == event.InvoicePaid {
			p = payment
		}
		if err := s.notify.Invoice(ctx, t, inv, *sub, p); err != nil {
			return err
		}
	}
	return nil
}

// invoiceStatusOf maps a Stripe invoice's status to an invoice's; a draft
// is open.
func invoiceStatusOf(status string) domain.InvoiceStatus {
	switch status {
	case stripe.InvoicePaid:
		return domain.InvoicePaid
	case stripe.InvoiceVoid:
		return domain.InvoiceVoid
	case stripe.InvoiceUncollectible:
		return domain.InvoiceUncollectible
	}
	return domain.InvoiceOpen
}

// applyInvoiceLocked records an invoice of a subscription as Stripe says it
// stands, with the subscription locked in the transaction of ctx. An
// invoice only moves forward. A paid one gets its payment, of purpose
// subscription, posted to the ledger as an order is. It returns the events
// to tell of, for the caller to stage.
func (s *Service) applyInvoiceLocked(ctx context.Context, sub domain.Subscription, si stripe.Invoice, pi *stripe.PaymentIntent) (domain.Invoice, *domain.Payment, []event.Type, error) {
	now := s.now()
	inv, err := s.store.InvoiceByStripe(ctx, si.ID)
	isNew := errors.Is(err, domain.ErrNotFound)
	switch {
	case isNew:
		inv = domain.Invoice{ID: domain.NewID("inv_"), App: sub.App, SubscriptionID: sub.ID, StripeInvoice: si.ID,
			CreatedAt: cmp.Or(unix(si.Created), now)}
	case err != nil:
		return inv, nil, nil, err
	case inv.SubscriptionID != sub.ID:
		return inv, nil, nil, domain.Fail(domain.ErrNotFound, "", "invoice %s is of %s, not %s", si.ID, inv.SubscriptionID, sub.ID)
	}
	old := inv
	inv.Status = old.Status.Next(invoiceStatusOf(si.Status))
	if !old.Status.Final() {
		inv.AmountDue, inv.AmountPaid, inv.Currency = si.AmountDue, si.AmountPaid, strings.ToUpper(si.Currency)
		inv.PeriodStart, inv.PeriodEnd, inv.HostedURL = unix(si.PeriodStart), unix(si.PeriodEnd), si.HostedInvoiceURL
		inv.StripePaymentIntent = cmp.Or(si.PaymentIntent, inv.StripePaymentIntent)
	}
	inv.AttemptCount = max(inv.AttemptCount, si.AttemptCount)
	inv.NextAttemptAt = time.Time{}
	if inv.Status == domain.InvoiceOpen {
		inv.NextAttemptAt = unix(si.NextPaymentAttempt)
	}
	var (
		events  []event.Type
		payment *domain.Payment
	)
	if inv.Status == domain.InvoicePaid && old.Status != domain.InvoicePaid {
		inv.PaidAt = cmp.Or(unix(si.PaidAt), now)
		if inv.AmountPaid > 0 && inv.PaymentID == "" {
			p, err := s.invoicePaymentLocked(ctx, sub, inv, pi)
			if err != nil {
				return inv, nil, nil, err
			}
			inv.PaymentID, payment = p.ID, &p
		}
		events = append(events, event.InvoicePaid)
	}
	if inv.Status == domain.InvoiceOpen && si.Attempted && inv.AttemptCount > inv.FailedAttempts {
		inv.FailedAttempts = inv.AttemptCount
		events = append(events, event.InvoicePaymentFailed)
	}
	if isNew || inv != old {
		inv.UpdatedAt = now
	}
	inv.CheckedAt = now
	if isNew {
		err = s.store.InsertInvoice(ctx, inv)
	} else {
		err = s.store.UpdateInvoice(ctx, inv)
	}
	return inv, payment, events, err
}

// invoicePaymentLocked records and posts the payment of a paid invoice,
// once: its idempotency key is the Stripe invoice's.
func (s *Service) invoicePaymentLocked(ctx context.Context, sub domain.Subscription, inv domain.Invoice, pi *stripe.PaymentIntent) (domain.Payment, error) {
	key := "stripe:" + inv.StripeInvoice
	if p, err := s.store.PaymentByKey(ctx, sub.App, key, true); !errors.Is(err, domain.ErrNotFound) {
		return p, err
	}
	now := s.now()
	description := "Subscription " + sub.Plan
	if plan, ok := s.plan(sub.App, sub.Plan); ok && plan.Name != "" {
		description = plan.Name
	}
	p := domain.Payment{
		ID: domain.NewID("pay_"), App: sub.App, Customer: sub.Customer, Purpose: domain.SubscriptionPurpose, Flow: sub.Flow,
		Amount: inv.AmountPaid, Currency: inv.Currency, Status: domain.Succeeded, Description: description,
		Reference: sub.ID, Metadata: maps.Clone(sub.Metadata), IdempotencyKey: key, RequestHash: key,
		CreatedAt: now, UpdatedAt: now, SucceededAt: now, CheckedAt: now,
	}
	var bt *stripe.BalanceTransaction
	if pi != nil {
		p.StripePaymentIntent = pi.ID
		if ch := pi.LatestCharge; ch != nil && ch.ID != "" {
			p.StripeCharge, p.Disputed, bt = ch.ID, ch.Disputed, ch.BalanceTransaction
		}
	}
	if bt != nil && bt.Fee > 0 && strings.EqualFold(bt.Currency, p.Currency) {
		p.Fee = bt.Fee
	}
	if err := s.store.InsertPayment(ctx, p); err != nil {
		return p, err
	}
	if err := s.postPayment(ctx, p); err != nil {
		return p, err
	}
	if p.Fee > 0 {
		if err := s.postFee(ctx, p); err != nil {
			return p, err
		}
	}
	s.metrics.PaymentCreated(ctx, p.App, p.Purpose)
	s.metrics.PaymentSucceeded(ctx, p.App, p.Currency, p.Amount)
	s.pushPayment(ctx, p)
	return p, nil
}

// handleInvoice reads an invoice from Stripe and brings its subscription,
// and the invoice, up to date. An invoice of no subscription of till's
// changes nothing.
func (s *Service) handleInvoice(ctx context.Context, id string) error {
	si, err := s.stripe.Invoice(ctx, id)
	if err != nil {
		return err
	}
	if si.Subscription == "" {
		return nil
	}
	ss, err := s.stripe.Subscription(ctx, si.Subscription)
	if err != nil {
		return err
	}
	sub, err := s.applySubscription(ctx, ss)
	if err != nil || ss.LatestInvoice != nil && ss.LatestInvoice.ID == si.ID {
		return err
	}
	// An earlier invoice, such as one paid late.
	pi, err := s.invoiceIntent(ctx, &si)
	if err != nil {
		return err
	}
	if err := s.openCurrency(ctx, strings.ToUpper(si.Currency)); err != nil {
		return err
	}
	return s.db.Tx(ctx, func(ctx context.Context) error {
		locked, err := s.store.Subscription(ctx, sub.ID, true)
		if err != nil {
			return err
		}
		inv, payment, events, err := s.applyInvoiceLocked(ctx, locked, si, pi)
		if err != nil {
			return err
		}
		for _, t := range events {
			var p *domain.Payment
			if t == event.InvoicePaid {
				p = payment
			}
			if err := s.notify.Invoice(ctx, t, inv, locked, p); err != nil {
				return err
			}
		}
		return nil
	})
}

// applySubscriptionSession brings a subscription of the checkout flow up to
// what Stripe says of its Checkout Session, and of the subscription it made
// once there is one.
func (s *Service) applySubscriptionSession(ctx context.Context, cs stripe.CheckoutSession) (domain.Subscription, error) {
	var sub domain.Subscription
	err := s.db.Tx(ctx, func(ctx context.Context) error {
		var err error
		sub, err = s.store.SubscriptionBySession(ctx, cs.ID, true)
		if errors.Is(err, domain.ErrNotFound) && cs.ClientReferenceID != "" {
			sub, err = s.store.Subscription(ctx, cs.ClientReferenceID, true)
		}
		if err != nil {
			return err
		}
		old := sub
		now := s.now()
		sub.StripeCheckoutSession = cs.ID
		switch {
		case sub.Status.Final():
		case cs.Status == "expired" && sub.StripeSubscription == "":
			return s.endLocked(ctx, &sub, domain.SubIncompleteExpired)
		case sub.Status == domain.SubPending:
			sub.Status = domain.SubIncomplete
		}
		if cs.Status == "open" && sub.Status == domain.SubIncomplete {
			sub.CheckoutURL = cmp.Or(cs.URL, sub.CheckoutURL)
		} else {
			sub.CheckoutURL = ""
		}
		sub.CheckedAt = now
		if subscriptionChanged(old, sub) {
			sub.UpdatedAt = now
			s.pushSubscription(ctx, sub)
		}
		return s.store.UpdateSubscription(ctx, sub)
	})
	if err != nil {
		return sub, err
	}
	if sub.Status.Final() && cs.Status == "open" {
		if _, err := s.stripe.ExpireCheckoutSession(ctx, cs.ID, stripeKey(sub.ID, "expire")); err != nil {
			s.log.WarnContext(ctx, "session of an ended subscription not expired", slog.String("subscription", sub.ID), slog.Any("error", err))
		}
	}
	if cs.Subscription != "" {
		ss, err := s.stripe.Subscription(ctx, cs.Subscription)
		if err != nil {
			return sub, domain.Fail(domain.ErrStripeUnavailable, "", "subscription of %s: %v", sub.ID, err)
		}
		return s.applySubscription(ctx, ss)
	}
	return sub, nil
}

// refreshSubscription reads a subscription from Stripe and brings it up to
// date, or submits one Stripe never got.
func (s *Service) refreshSubscription(ctx context.Context, sub domain.Subscription) (domain.Subscription, error) {
	switch {
	case sub.Status == domain.SubPending && sub.StripeCheckoutSession == "":
		return s.submitSubscription(ctx, sub)
	case sub.StripeSubscription != "":
		ss, err := s.stripe.Subscription(ctx, sub.StripeSubscription)
		if err != nil {
			return sub, err
		}
		return s.applySubscription(ctx, ss)
	case sub.StripeCheckoutSession != "":
		cs, err := s.stripe.CheckoutSession(ctx, sub.StripeCheckoutSession)
		if err != nil {
			return sub, err
		}
		return s.applySubscriptionSession(ctx, cs)
	}
	return sub, nil
}

// checkSubscriptions is the poller's part for subscriptions: it ends those
// that never reached Stripe, asks Stripe about those that wait for
// something, and about open invoices.
func (s *Service) checkSubscriptions(ctx context.Context, now time.Time, limit int) (int, error) {
	var errs []error
	n := 0
	abandoned, err := s.store.SubscriptionsAbandoned(ctx, now.Add(-s.cfg.AbandonAfter), limit)
	if err != nil {
		return 0, err
	}
	for _, sub := range abandoned {
		n++
		if _, err := s.endPending(ctx, sub); err != nil {
			errs = append(errs, err)
		}
	}
	due, err := s.store.SubscriptionsToCheck(ctx, now.Add(-s.cfg.PollAfter), now, limit)
	if err != nil {
		return n, err
	}
	for _, sub := range due {
		n++
		if _, err := s.refreshSubscription(ctx, sub); err != nil && !errors.Is(err, domain.ErrStripeRejected) {
			errs = append(errs, err)
		}
	}
	invoices, err := s.store.InvoicesToCheck(ctx, now.Add(-s.cfg.PollAfter), limit)
	if err != nil {
		return n, err
	}
	for _, inv := range invoices {
		n++
		if err := s.handleInvoice(ctx, inv.StripeInvoice); err != nil {
			errs = append(errs, err)
		}
	}
	return n, errors.Join(errs...)
}

// trialEnding applies the subscription that Stripe warns ends its trial
// soon, three days before, and tells the app while it is still trialing.
// HandleEvent handles Stripe's event once, so each warning is told once.
func (s *Service) trialEnding(ctx context.Context, stripeID string) error {
	ss, err := s.stripe.Subscription(ctx, stripeID)
	if err != nil {
		return err
	}
	sub, err := s.applySubscription(ctx, ss)
	if err != nil {
		return err
	}
	if sub.Status != domain.SubTrialing || !sub.TrialEnd.After(s.now()) {
		return nil
	}
	return s.db.Tx(ctx, func(ctx context.Context) error {
		return s.notify.Subscription(ctx, event.SubscriptionTrialEnding, sub)
	})
}
