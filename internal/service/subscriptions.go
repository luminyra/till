package service

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"maps"
	"strings"
	"time"

	"github.com/luminyra/cask"
	"github.com/luminyra/till/api/event"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/store"
	"github.com/luminyra/till/internal/stripe"
)

// ownsSubscription reports whether the caller may see a subscription.
func (c Caller) ownsSubscription(s domain.Subscription) bool {
	return s.App == c.App && (c.Backend || s.Customer == c.User)
}

// CreateSubscription subscribes a customer to a plan, or returns the
// subscription the idempotency key started. A user subscribes themselves,
// to the plans users may choose, with the plan's trial.
func (s *Service) CreateSubscription(ctx context.Context, c Caller, r domain.SubscriptionRequest) (domain.Subscription, error) {
	r.Flow = cmp.Or(r.Flow, domain.IntentFlow)
	customer, err := c.customer(r.Customer)
	if err != nil {
		return domain.Subscription{}, err
	}
	r.Customer = customer
	if err := r.Validate(); err != nil {
		return domain.Subscription{}, err
	}
	plan, ok := s.plan(c.App, r.Plan)
	if !ok {
		return domain.Subscription{}, domain.Fail(domain.ErrInvalid, "plan_id names no plan of the app.", "plan %q of %s", r.Plan, c.App)
	}
	if !c.Backend {
		switch {
		case !plan.UserSelectable:
			return domain.Subscription{}, domain.Fail(domain.ErrForbidden, "Users may not subscribe themselves to this plan.", "user plan %s", plan.ID)
		case r.TrialDays != 0:
			return domain.Subscription{}, domain.Fail(domain.ErrForbidden, "Only the app's backend sets trial_days.", "user trial of %d days", r.TrialDays)
		}
	}
	sub, err := s.store.SubscriptionByKey(ctx, c.App, r.IdempotencyKey)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		sub = domain.NewSubscription(c.App, r, s.now())
		if err = s.store.InsertSubscription(ctx, sub); errors.Is(err, cask.ErrConflict) {
			// Another request with the key won the race.
			sub, err = s.store.SubscriptionByKey(ctx, c.App, r.IdempotencyKey)
		}
		if err != nil {
			return domain.Subscription{}, err
		}
	case err != nil:
		return domain.Subscription{}, err
	}
	if sub.RequestHash != r.Hash() {
		return domain.Subscription{}, domain.Fail(domain.ErrConflict, "", "subscription %s under key %s", sub.ID, r.IdempotencyKey)
	}
	if sub.Status == domain.SubPending {
		return s.submitSubscription(ctx, sub)
	}
	return sub, nil
}

// subscriptionMetadata returns the Stripe metadata of a subscription: the
// app's, and till's own keys, by which webhooks find it.
func subscriptionMetadata(sub domain.Subscription) map[string]string {
	m := map[string]string{"till_subscription": sub.ID, "till_app": sub.App, "till_customer": sub.Customer, "till_plan": sub.Plan}
	maps.Copy(m, sub.Metadata)
	if sub.Reference != "" {
		m["till_reference"] = sub.Reference
	}
	return m
}

// stripeCustomer returns the Stripe customer of an app's customer, made
// once.
func (s *Service) stripeCustomer(ctx context.Context, app, customer string) (string, error) {
	id, err := s.store.StripeCustomer(ctx, app, customer)
	if !errors.Is(err, domain.ErrNotFound) {
		return id, err
	}
	created, err := s.stripe.CreateCustomer(ctx, stripe.NewParams().Metadata("metadata",
		map[string]string{"till_app": app, "till_customer": customer}), stripeKey("customer", app, customer))
	if err != nil {
		return "", err
	}
	return s.store.SaveStripeCustomer(ctx, app, customer, created.ID, s.now())
}

// submitSubscription creates the subscription, or its Checkout Session, at
// Stripe.
func (s *Service) submitSubscription(ctx context.Context, sub domain.Subscription) (domain.Subscription, error) {
	plan, ok := s.plan(sub.App, sub.Plan)
	if !ok {
		return s.subscriptionRejected(ctx, sub, "plan_removed", "The plan is no longer offered.")
	}
	customer, err := s.stripeCustomer(ctx, sub.App, sub.Customer)
	if err != nil {
		return s.subscriptionSubmitFailed(ctx, sub, err)
	}
	trial := plan.TrialDays
	if sub.TrialDays != 0 {
		trial = max(sub.TrialDays, 0)
	}
	meta := subscriptionMetadata(sub)
	if sub.Flow == domain.CheckoutFlow {
		params := stripe.NewParams().Set("mode", "subscription").Set("customer", customer).
			Set("line_items[0][price]", plan.StripePrice).Int("line_items[0][quantity]", 1).
			Set("success_url", sub.SuccessURL).Set("cancel_url", sub.CancelURL).Set("client_reference_id", sub.ID).
			Metadata("metadata", meta).Metadata("subscription_data[metadata]", meta)
		if trial > 0 {
			params.Int("subscription_data[trial_period_days]", int64(trial))
		}
		session, err := s.stripe.CreateCheckoutSession(ctx, params, stripeKey(sub.ID, "create"))
		if err != nil {
			return s.subscriptionSubmitFailed(ctx, sub, err)
		}
		return s.applySubscriptionSession(ctx, session)
	}
	params := stripe.NewParams().Set("customer", customer).Set("items[0][price]", plan.StripePrice).
		Set("payment_behavior", "default_incomplete").Set("payment_settings[save_default_payment_method]", "on_subscription").
		Metadata("metadata", meta)
	if trial > 0 {
		params.Int("trial_period_days", int64(trial))
	}
	ss, err := s.stripe.CreateSubscription(ctx, params, stripeKey(sub.ID, "create"))
	if err != nil {
		return s.subscriptionSubmitFailed(ctx, sub, err)
	}
	return s.applySubscription(ctx, ss)
}

// subscriptionSubmitFailed handles a subscription that Stripe did not take:
// one it refused ends; for one it may take later, the caller tries again
// with the same key, or the poller does.
func (s *Service) subscriptionSubmitFailed(ctx context.Context, sub domain.Subscription, err error) (domain.Subscription, error) {
	var se *stripe.Error
	if !errors.As(err, &se) || se.Temporary() {
		s.log.WarnContext(ctx, "Stripe did not answer", slog.String("subscription", sub.ID), slog.Any("error", err))
		return sub, domain.Fail(domain.ErrStripeUnavailable, "", "subscription %s: %v", sub.ID, err)
	}
	return s.subscriptionRejected(ctx, sub, cmp.Or(se.Code, se.Type), se.Message)
}

// subscriptionRejected ends a pending subscription that cannot be made.
func (s *Service) subscriptionRejected(ctx context.Context, sub domain.Subscription, code, message string) (domain.Subscription, error) {
	sub, err := s.endPending(ctx, sub)
	if err != nil {
		return sub, err
	}
	return sub, domain.Fail(domain.ErrStripeRejected, "Stripe refused the subscription: "+message, "subscription %s: %s %s", sub.ID, code, message)
}

// endPending cancels a subscription that has not reached Stripe, and
// returns it as it is when it has.
func (s *Service) endPending(ctx context.Context, sub domain.Subscription) (domain.Subscription, error) {
	err := s.db.Tx(ctx, func(ctx context.Context) error {
		locked, err := s.store.Subscription(ctx, sub.ID, true)
		if err != nil {
			return err
		}
		sub = locked
		if locked.Status != domain.SubPending && locked.StripeSubscription != "" || locked.Status.Final() {
			return nil
		}
		return s.endLocked(ctx, &sub, domain.SubCanceled)
	})
	return sub, err
}

// endLocked ends a subscription that Stripe has not billed, in the
// transaction of ctx, with it locked.
func (s *Service) endLocked(ctx context.Context, sub *domain.Subscription, status domain.SubscriptionStatus) error {
	now := s.now()
	sub.Status, sub.CheckoutURL, sub.ClientSecret, sub.CanceledAt = status, "", "", now
	sub.UpdatedAt, sub.CheckedAt = now, now
	if err := s.store.UpdateSubscription(ctx, *sub); err != nil {
		return err
	}
	s.pushSubscription(ctx, *sub)
	return s.notify.Subscription(ctx, event.SubscriptionCanceled, *sub)
}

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

// Subscription returns a subscription the caller may see.
func (s *Service) Subscription(ctx context.Context, c Caller, id string) (domain.Subscription, error) {
	sub, err := s.store.Subscription(ctx, id, false)
	if err != nil {
		return domain.Subscription{}, err
	}
	if !c.ownsSubscription(sub) {
		return domain.Subscription{}, domain.Fail(domain.ErrNotFound, "", "subscription %s of another caller", id)
	}
	return sub, nil
}

// ListSubscriptions lists the subscriptions a caller may see, newest first.
func (s *Service) ListSubscriptions(ctx context.Context, c Caller, q store.SubscriptionQuery) ([]domain.Subscription, error) {
	q.App = c.App
	if !c.Backend {
		if q.Customer != "" && q.Customer != c.User {
			return nil, domain.Fail(domain.ErrForbidden, "A user sees their own subscriptions alone.", "user %s listed %s", c.User, q.Customer)
		}
		q.Customer = c.User
	}
	return s.store.ListSubscriptions(ctx, q)
}

// ListInvoices lists the invoices of a subscription the caller may see,
// newest first.
func (s *Service) ListInvoices(ctx context.Context, c Caller, q store.InvoiceQuery) ([]domain.Invoice, error) {
	if _, err := s.Subscription(ctx, c, q.Subscription); err != nil {
		return nil, err
	}
	return s.store.ListInvoices(ctx, q)
}

// stripeOutcome turns a failed call to Stripe about a subscription into
// till's error.
func stripeOutcome(sub domain.Subscription, what string, err error) error {
	var se *stripe.Error
	if errors.As(err, &se) && !se.Temporary() {
		return domain.Fail(domain.ErrStripeRejected, "Stripe refused: "+se.Message, "%s %s: %v", what, sub.ID, err)
	}
	return domain.Fail(domain.ErrStripeUnavailable, "", "%s %s: %v", what, sub.ID, err)
}

// CancelSubscription ends a subscription, at once or with its period.
// Canceling an ended subscription returns it.
func (s *Service) CancelSubscription(ctx context.Context, c Caller, id string, atPeriodEnd bool) (domain.Subscription, error) {
	sub, err := s.Subscription(ctx, c, id)
	if err != nil {
		return sub, err
	}
	switch {
	case sub.Status.Final():
		return sub, nil
	case sub.StripeSubscription != "":
		var ss stripe.Subscription
		// Setting either is idempotent, so a retry needs no key; a key
		// would replay an earlier answer after a resume.
		if atPeriodEnd && sub.Status != domain.SubIncomplete {
			ss, err = s.stripe.UpdateSubscription(ctx, sub.StripeSubscription, stripe.NewParams().Set("cancel_at_period_end", "true"), "")
		} else {
			ss, err = s.stripe.CancelSubscription(ctx, sub.StripeSubscription, "")
		}
		if err != nil {
			// It may have ended already: what Stripe says now decides.
			now, rerr := s.stripe.Subscription(ctx, sub.StripeSubscription)
			if rerr != nil || now.Status != stripe.SubCanceled && now.Status != stripe.SubIncompleteExpired && !(atPeriodEnd && now.CancelAtPeriodEnd) {
				return sub, stripeOutcome(sub, "cancel", err)
			}
			ss = now
		}
		return s.applySubscription(ctx, ss)
	case sub.StripeCheckoutSession != "":
		cs, err := s.stripe.ExpireCheckoutSession(ctx, sub.StripeCheckoutSession, stripeKey(sub.ID, "expire"))
		if err != nil {
			if cs, err = s.stripe.CheckoutSession(ctx, sub.StripeCheckoutSession); err != nil {
				return sub, stripeOutcome(sub, "cancel", err)
			}
		}
		if sub, err = s.endPending(ctx, sub); err != nil {
			return sub, err
		}
		if cs.Status == "expired" || cs.Subscription == "" {
			return sub, nil
		}
		// Paid meanwhile: end what the checkout made.
		return s.applySubscriptionSession(ctx, cs)
	}
	if sub, err = s.endPending(ctx, sub); err != nil || sub.Status.Final() {
		return sub, err
	}
	// Submitted meanwhile: cancel it at Stripe.
	return s.CancelSubscription(ctx, c, id, atPeriodEnd)
}

// ResumeSubscription undoes a cancellation at the end of the period.
func (s *Service) ResumeSubscription(ctx context.Context, c Caller, id string) (domain.Subscription, error) {
	sub, err := s.Subscription(ctx, c, id)
	switch {
	case err != nil:
		return sub, err
	case sub.Status.Final():
		return sub, domain.Fail(domain.ErrSubscriptionEnded, "", "resume %s", sub.ID)
	case !sub.CancelAtPeriodEnd || sub.StripeSubscription == "":
		return sub, nil
	}
	ss, err := s.stripe.UpdateSubscription(ctx, sub.StripeSubscription, stripe.NewParams().Set("cancel_at_period_end", "false"), "")
	if err != nil {
		return sub, stripeOutcome(sub, "resume", err)
	}
	return s.applySubscription(ctx, ss)
}

// ChangeSubscription moves a subscription to another plan of the same
// currency, once per idempotency key, prorated as Stripe prorates.
func (s *Service) ChangeSubscription(ctx context.Context, c Caller, id, planID, key string) (domain.Subscription, error) {
	switch {
	case !domain.ValidKey(key):
		return domain.Subscription{}, domain.Fail(domain.ErrInvalid, "idempotency_key is required: 1 to 128 letters, digits and ._:@/+=-", "change key %q", key)
	case !domain.ValidPlanID(planID):
		return domain.Subscription{}, domain.Fail(domain.ErrInvalid, "plan_id must name one of the app's plans", "plan %q", planID)
	}
	sub, err := s.Subscription(ctx, c, id)
	if err != nil {
		return sub, err
	}
	plan, ok := s.plan(c.App, planID)
	switch {
	case !ok:
		return sub, domain.Fail(domain.ErrInvalid, "plan_id names no plan of the app.", "plan %q of %s", planID, c.App)
	case !c.Backend && !plan.UserSelectable:
		return sub, domain.Fail(domain.ErrForbidden, "Users may not subscribe themselves to this plan.", "user plan %s", plan.ID)
	}
	recordedSub, recordedPlan, err := s.store.RecordChange(ctx, c.App, key, sub.ID, planID, s.now())
	if err != nil {
		return sub, err
	}
	if recordedSub != sub.ID || recordedPlan != planID {
		return sub, domain.Fail(domain.ErrConflict, "", "change of %s under key %s", recordedSub, key)
	}
	switch {
	case sub.Status.Final():
		return sub, domain.Fail(domain.ErrSubscriptionEnded, "", "change %s", sub.ID)
	case sub.Plan == planID:
		return sub, nil
	case sub.Status == domain.SubPending:
		return sub, domain.Fail(domain.ErrStripeUnavailable, "", "change of %s before it reached Stripe", sub.ID)
	case sub.StripeSubscription == "" || sub.StripeItem == "":
		return sub, domain.Fail(domain.ErrInvalid, "The subscription's checkout is not complete yet.", "change of %s in checkout", sub.ID)
	}
	from, err := s.price(ctx, sub.StripePrice)
	if err != nil {
		return sub, stripeOutcome(sub, "price of", err)
	}
	to, err := s.price(ctx, plan.StripePrice)
	if err != nil {
		return sub, stripeOutcome(sub, "price of", err)
	}
	if !strings.EqualFold(from.Currency, to.Currency) {
		return sub, domain.Fail(domain.ErrInvalid, "A subscription changes only to a plan of the same currency.",
			"change of %s from %s to %s", sub.ID, from.Currency, to.Currency)
	}
	ss, err := s.stripe.UpdateSubscription(ctx, sub.StripeSubscription, stripe.NewParams().
		Set("items[0][id]", sub.StripeItem).Set("items[0][price]", plan.StripePrice), stripeKey(sub.ID, "change", key))
	if err != nil {
		return sub, stripeOutcome(sub, "change", err)
	}
	return s.applySubscription(ctx, ss)
}
