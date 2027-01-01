package payments

// Keeping subscriptions in step with Stripe: the webhooks and the poller
// apply Stripe's subscriptions and invoices, which are the truth. Those of
// the App Store are in app_store_subscriptions.go.

import (
	"cmp"
	"context"
	"errors"
	"github.com/luminyra/writ"
	"log/slog"
	"maps"
	"strings"
	"time"

	"github.com/luminyra/till/event"
	"github.com/luminyra/till/internal/application/payments/stripe"
	"github.com/luminyra/till/internal/domain"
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

// invoiceIntent reads the PaymentIntent that paid an invoice, with its
// charge and the charge's balance transaction, when the invoice was paid.
func (s *Service) invoiceIntent(ctx context.Context, inv *stripe.Invoice) (*stripe.PaymentIntent, error) {
	if inv == nil || inv.Status != stripe.InvoicePaid || inv.AmountPaid <= 0 || inv.PaymentIntent == "" {
		return nil, nil
	}
	pi, err := s.use(ctx).Stripe.PaymentIntent(ctx, inv.PaymentIntent)
	if err != nil {
		return nil, err
	}
	return &pi, nil
}

// applySubscription brings a subscription up to what Stripe says of it,
// with its latest invoice. Stripe's object is the truth, read from the API:
// its status may go from active to past_due and back, but a subscription
// that ended never comes back, and invoices only move forward. The change
// is recorded in the audit trail when a says that an operator asked for it.
func (s *Service) applySubscription(ctx context.Context, ss stripe.Subscription, a *audit) (domain.Subscription, error) {
	return s.applyLooked(ctx, ss, a, notLooked)
}

// applyLooked is applySubscription with what is known of others that were made for
// till's subscription. When there may be some, it looks for them first.
func (s *Service) applyLooked(ctx context.Context, ss stripe.Subscription, a *audit, l looked) (domain.Subscription, error) {
	pi, err := s.invoiceIntent(ctx, ss.LatestInvoice)
	if err != nil {
		return domain.Subscription{}, err
	}
	if inv := ss.LatestInvoice; inv != nil && inv.Currency != "" {
		if err := s.openCurrency(ctx, strings.ToUpper(inv.Currency)); err != nil {
			return domain.Subscription{}, err
		}
	}
	sub, err := s.cmd.applySub.Handle(ctx, ApplySubscription{Subscription: ss, Intent: pi, Looked: l, audit: a})
	if err != nil {
		return sub, err
	}
	if !sub.Settled() && l != othersEnded {
		if sub, _, err = s.findSubscription(ctx, sub); err != nil {
			return sub, err
		}
		switch sub.StripeSubscription {
		case ss.ID:
			return sub, nil
		case "":
			// Not among those of the customer, and neither is any other.
			return s.applyLooked(ctx, ss, a, othersEnded)
		}
		// The look canceled it, if it was among them.
		if ss, err = s.use(ctx).Stripe.Subscription(ctx, ss.ID); err != nil {
			return sub, err
		}
		if pi, err = s.invoiceIntent(ctx, ss.LatestInvoice); err != nil {
			return sub, err
		}
	}
	if sub.StripeSubscription != ss.ID {
		return sub, s.applyTwin(ctx, sub, ss, pi)
	}
	if sub.Status.Final() && !endedAtStripe(ss) {
		// Ended here while it was being made at Stripe. Whoever told of it tells
		// again when this fails: nothing else looks at one that ended.
		if _, err := s.use(ctx).Stripe.CancelSubscription(ctx, ss.ID, ""); err != nil {
			if _, err = s.endedMeanwhile(ctx, ss, err); err != nil {
				return sub, domain.Fail(domain.ErrStripeUnavailable, "", "cancel %s of %s, which ended: %w", ss.ID, sub.ID(), err)
			}
		}
	}
	return sub, nil
}

// applyTwin ends a second subscription that was made for one of till's, and records
// what it charged.
func (s *Service) applyTwin(ctx context.Context, sub domain.Subscription, ss stripe.Subscription, pi *stripe.PaymentIntent) error {
	if inv := ss.LatestInvoice; inv != nil && inv.Status == stripe.InvoicePaid {
		inv.Subscription = ss.ID
		if _, err := s.cmd.applyInvoice.Handle(ctx, ApplyInvoice{Subscription: sub.ID(), Invoice: *inv, Intent: pi}); err != nil {
			return err
		}
	}
	if endedAtStripe(ss) {
		return nil
	}
	return s.cancelTwin(ctx, sub, ss.ID)
}

// recordTwin records what a second subscription charged, as far as till has not
// heard of it. What fails here is recorded by Stripe's webhook or the
// reconciliation.
func (s *Service) recordTwin(ctx context.Context, sub domain.Subscription, id string) {
	paid, err := s.use(ctx).Stripe.PaidInvoices(ctx, id, 0)
	for _, inv := range paid {
		if known, kerr := s.store.InvoiceByStripe(ctx, inv.ID); kerr == nil && known.Status == domain.InvoicePaid {
			continue
		}
		err = errors.Join(err, s.handleInvoice(ctx, inv.ID))
	}
	if err != nil {
		s.log.WarnContext(ctx, "what a second subscription charged is not recorded yet", slog.String("subscription", sub.ID()),
			slog.String("stripe_subscription", id), slog.Any("error", err))
	}
}

// applySubscriptionLocked brings a subscription, locked in the transaction
// of ctx, up to what Stripe says of it, records its latest invoice, with
// the payment that paid it, and saves it. The subscription records the
// events of both.
func (s *Service) applySubscriptionLocked(ctx context.Context, sub *domain.Subscription, ss stripe.Subscription, pi *stripe.PaymentIntent) error {
	now := s.now()
	st := domain.SubscriptionState{
		ID: ss.ID, Customer: ss.Customer, Item: ss.Item, Price: ss.Price, Status: subscriptionStatusOf(ss.Status),
		CurrentPeriodStart: unix(ss.CurrentPeriodStart), CurrentPeriodEnd: unix(ss.CurrentPeriodEnd),
		TrialEnd: unix(ss.TrialEnd), CanceledAt: unix(ss.CanceledAt), CancelAtPeriodEnd: ss.CancelAtPeriodEnd,
		UpdatePending: ss.UpdatePending,
	}
	if ss.Price != "" {
		st.Plan = s.planOfPrice(ctx, sub.App, ss.Price)
	}
	var (
		inv      domain.Invoice
		payment  *domain.Payment
		invoiced []event.Type
		invoice  func(domain.Subscription) (*domain.LatestInvoice, error)
	)
	if latest := ss.LatestInvoice; latest != nil && latest.Status != "" && latest.Status != stripe.InvoiceDraft {
		invoice = func(applied domain.Subscription) (*domain.LatestInvoice, error) {
			var err error
			if inv, payment, invoiced, err = s.applyInvoiceLocked(ctx, applied, *latest, pi); err != nil {
				return nil, err
			}
			return &domain.LatestInvoice{ID: inv.ID, Open: inv.Status == domain.InvoiceOpen, ClientSecret: latest.ClientSecret}, nil
		}
	}
	changed, err := sub.Apply(st, now, invoice)
	if err != nil {
		return err
	}
	if changed {
		s.pushSubscription(ctx, *sub)
	}
	tellInvoice(sub, inv, payment, invoiced, now)
	if err := s.store.SaveSubscription(ctx, sub); err != nil {
		return err
	}
	if sub.Status == domain.SubIncomplete || !renews(*sub) {
		return nil
	}
	// It is charged again: of a deleted customer it must not be, as when it
	// was resumed while they were deleted.
	reopened, err := s.store.ReopenClosure(ctx, sub.App, sub.Customer, now)
	if reopened {
		s.store.AfterCommit(ctx, func(context.Context) { s.wakeClosures() })
	}
	return err
}

// tellInvoice records the events of an invoice on its subscription: the
// payment that paid it goes with invoice.paid.
func tellInvoice(sub *domain.Subscription, inv domain.Invoice, payment *domain.Payment, events []event.Type, now time.Time) {
	for _, t := range events {
		var p *domain.Payment
		if t == event.InvoicePaid {
			p = payment
		}
		sub.TellInvoice(t, inv, p, now)
	}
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
		inv = domain.Invoice{ID: domain.NewID("inv"), App: sub.App, SubscriptionID: sub.ID(), StripeInvoice: si.ID,
			CreatedAt: cmp.Or(unix(si.Created), now)}
	case err != nil:
		return inv, nil, nil, err
	case inv.SubscriptionID != sub.ID():
		return inv, nil, nil, domain.Fail(domain.ErrNotFound, "", "invoice %s is of %s, not %s", si.ID, inv.SubscriptionID, sub.ID())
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
			second := ""
			if sub.StripeSubscription != "" && si.Subscription != "" && si.Subscription != sub.StripeSubscription {
				second = si.Subscription
			}
			p, err := s.invoicePaymentLocked(ctx, sub, inv, pi, second)
			if err != nil {
				return inv, nil, nil, err
			}
			inv.PaymentID, payment = p.ID(), &p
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
// once: its idempotency key is the Stripe invoice's. second is the subscription
// at Stripe that charged it when that is not till's own, but one made besides.
func (s *Service) invoicePaymentLocked(ctx context.Context, sub domain.Subscription, inv domain.Invoice, pi *stripe.PaymentIntent, second string) (domain.Payment, error) {
	key := domain.StripeKey(inv.StripeInvoice)
	if p, err := s.store.PaymentByKey(ctx, sub.App, key, true); !errors.Is(err, domain.ErrNotFound) {
		return p, err
	}
	now := s.now()
	description := "Subscription " + sub.Plan
	if plan, ok := s.plan(ctx, sub.App, sub.Plan); ok && plan.Name != "" {
		description = plan.Name
	}
	p := domain.Payment{
		Root: writ.NewRoot(domain.NewID("pay")), App: sub.App, Customer: sub.Customer, Purpose: domain.SubscriptionPurpose, Flow: sub.Flow,
		Amount: inv.AmountPaid, Currency: inv.Currency, Status: domain.Succeeded, Description: description,
		Reference: sub.ID(), Metadata: maps.Clone(sub.Metadata), IdempotencyKey: key, RequestHash: key,
		CreatedAt: now, UpdatedAt: now, SucceededAt: now, CheckedAt: now,
	}
	if second != "" {
		if p.Metadata == nil {
			p.Metadata = map[string]string{}
		}
		p.Metadata[domain.SecondSubscription] = second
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
	if err := s.store.SavePayment(ctx, &p); err != nil {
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
	si, err := s.use(ctx).Stripe.Invoice(ctx, id)
	if err != nil {
		return err
	}
	if si.Subscription == "" {
		return nil
	}
	ss, err := s.use(ctx).Stripe.Subscription(ctx, si.Subscription)
	if err != nil {
		return err
	}
	sub, err := s.applySubscription(ctx, ss, nil)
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
	_, err = s.cmd.applyInvoice.Handle(ctx, ApplyInvoice{Subscription: sub.ID(), Invoice: si, Intent: pi})
	return err
}

// applySubscriptionSession brings a subscription of the checkout flow up to
// what Stripe says of its Checkout Session, and of the subscription it made
// once there is one.
func (s *Service) applySubscriptionSession(ctx context.Context, cs stripe.CheckoutSession) (domain.Subscription, error) {
	return s.applySessionLooked(ctx, cs, false)
}

// applySessionLooked is applySubscriptionSession; looked says that there is no
// other session that was made for the subscription, or that findSession chose it.
func (s *Service) applySessionLooked(ctx context.Context, cs stripe.CheckoutSession, looked bool) (domain.Subscription, error) {
	sub, err := s.cmd.applySubSess.Handle(ctx, ApplySubscriptionSession{Session: sessionState(cs), Subscription: cs.Metadata["till_subscription"], Looked: looked})
	if err != nil {
		return sub, err
	}
	if sub.StripeCheckoutSession == "" && !looked {
		// That this one expired, say, does not end it while another is open.
		if sub, _, err = s.findSubscription(ctx, sub); err != nil {
			return sub, err
		}
		if sub.StripeCheckoutSession == "" {
			return s.applySessionLooked(ctx, cs, true)
		}
	}
	if sub.Status.Final() && cs.Status == "open" {
		if _, err := s.use(ctx).Stripe.ExpireCheckoutSession(ctx, cs.ID, ""); err != nil {
			s.log.WarnContext(ctx, "session of an ended subscription not expired", slog.String("subscription", sub.ID()), slog.Any("error", err))
		}
	}
	if cs.Subscription != "" {
		ss, err := s.use(ctx).Stripe.Subscription(ctx, cs.Subscription)
		if err != nil {
			return sub, domain.Fail(domain.ErrStripeUnavailable, "", "subscription of %s: %w", sub.ID(), err)
		}
		return s.applySubscription(ctx, ss, nil)
	}
	return sub, nil
}

// refreshSubscription reads a subscription from its provider and brings it
// up to date, or submits one Stripe never got.
func (s *Service) refreshSubscription(ctx context.Context, sub domain.Subscription) (domain.Subscription, error) {
	switch {
	case sub.Provider == domain.AppStore:
		return s.syncAppStoreSubscription(ctx, sub.App, sub.AppStoreOriginal, nil)
	case sub.Prepaid():
		return sub, nil
	case s.use(ctx).Stripe == nil:
		return sub, s.billing(ctx)
	case sub.Status == domain.SubPending && sub.StripeCheckoutSession == "":
		return s.submitSubscription(ctx, sub, true)
	case sub.StripeSubscription != "":
		ss, err := s.use(ctx).Stripe.Subscription(ctx, sub.StripeSubscription)
		if err != nil {
			return sub, err
		}
		return s.applySubscription(ctx, ss, nil)
	case sub.StripeCheckoutSession != "":
		cs, err := s.use(ctx).Stripe.CheckoutSession(ctx, sub.StripeCheckoutSession)
		if err != nil {
			return sub, err
		}
		return s.applySubscriptionSession(ctx, cs)
	}
	return sub, nil
}

// checkSubscriptions is the poller's part for subscriptions: it ends those
// that never reached Stripe, asks the providers about those that wait for
// something, and Stripe about open invoices.
func (s *Service) checkSubscriptions(ctx context.Context, now time.Time, limit int) (int, error) {
	var errs []error
	n := 0
	abandoned, err := s.store.SubscriptionsAbandoned(ctx, now.Add(-s.cfg.AbandonAfter), now.Add(-s.cfg.PollAfter), limit)
	if err != nil {
		return 0, err
	}
	for _, sub := range abandoned {
		if ctx.Err() != nil {
			break
		}
		n++
		errs = append(errs, s.looked(ctx, LookedSubscription, sub.ID(), sub.Provider, s.abandon(ctx, sub)))
	}
	due, err := s.store.SubscriptionsToCheck(ctx, now.Add(-s.cfg.PollAfter), now, limit)
	if err != nil {
		return n, err
	}
	for _, sub := range due {
		if ctx.Err() != nil {
			break
		}
		n++
		_, err := s.refreshSubscription(ctx, sub)
		switch {
		case errors.Is(err, domain.ErrUnsupported), sub.Provider == domain.AppStore && err != nil && !temporary(err):
			s.log.WarnContext(ctx, "subscription not read from its provider", slog.String("subscription", sub.ID()),
				slog.String("provider", string(sub.Provider)), slog.Any("error", err))
			_ = s.looked(ctx, LookedSubscription, sub.ID(), sub.Provider, err)
		case err != nil && !errors.Is(err, domain.ErrStripeRejected) && !errors.Is(err, domain.ErrCustomerDeleted):
			errs = append(errs, s.looked(ctx, LookedSubscription, sub.ID(), sub.Provider, err))
		}
	}
	if s.use(ctx).Stripe == nil {
		return n, errors.Join(errs...)
	}
	invoices, err := s.store.InvoicesToCheck(ctx, now.Add(-s.cfg.PollAfter), limit)
	if err != nil {
		return n, err
	}
	for _, inv := range invoices {
		if ctx.Err() != nil {
			break
		}
		n++
		errs = append(errs, s.looked(ctx, LookedInvoice, inv.ID, domain.Stripe, s.handleInvoice(ctx, inv.StripeInvoice)))
	}
	return n, errors.Join(errs...)
}

// abandon ends a subscription that has waited for Stripe for too long, unless
// Stripe has it after all.
func (s *Service) abandon(ctx context.Context, sub domain.Subscription) error {
	if s.use(ctx).Stripe == nil && s.use(ctx).Unusable[domain.Stripe] {
		return s.billing(ctx)
	}
	if s.use(ctx).Stripe != nil {
		if _, ok, err := s.findSubscription(ctx, sub); ok || err != nil {
			return err
		}
	}
	_, err := s.endPending(ctx, sub, nil)
	return err
}

// trialEnding applies the subscription that Stripe warns ends its trial
// soon, three days before, and tells the app while it is still trialing.
// HandleEvent handles Stripe's event once, so each warning is told once.
func (s *Service) trialEnding(ctx context.Context, stripeID string) error {
	ss, err := s.use(ctx).Stripe.Subscription(ctx, stripeID)
	if err != nil {
		return err
	}
	sub, err := s.applySubscription(ctx, ss, nil)
	if err != nil {
		return err
	}
	if sub.Status != domain.SubTrialing || !sub.TrialEnd.After(s.now()) {
		return nil
	}
	_, err = s.cmd.warnTrialEnds.Handle(ctx, WarnTrialEnding{Subscription: sub})
	return err
}
