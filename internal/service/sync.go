package service

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"time"

	"github.com/luminyra/book"
	"github.com/luminyra/till/api/event"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/stripe"
)

// statusOf maps a PaymentIntent's status to a payment's.
func statusOf(pi stripe.PaymentIntent) domain.Status {
	switch pi.Status {
	case stripe.RequiresAction:
		return domain.RequiresAction
	case stripe.Processing, stripe.RequiresCapture:
		return domain.Processing
	case stripe.Succeeded:
		return domain.Succeeded
	case stripe.Canceled:
		return domain.Canceled
	}
	return domain.RequiresPayment
}

// applyIntent brings the payment of a PaymentIntent up to what Stripe says
// of it. Stripe is the truth: the intent is read from the API, never taken
// from a webhook's body, and a payment only moves forward, so that events
// that come late or twice change nothing.
func (s *Service) applyIntent(ctx context.Context, pi stripe.PaymentIntent) (domain.Payment, error) {
	if err := s.openCurrency(ctx, strings.ToUpper(pi.Currency)); err != nil {
		return domain.Payment{}, err
	}
	var p domain.Payment
	err := s.db.Tx(ctx, func(ctx context.Context) error {
		var err error
		p, err = s.store.PaymentByIntent(ctx, pi.ID, true)
		if errors.Is(err, domain.ErrNotFound) && pi.Metadata["till_payment"] != "" {
			p, err = s.store.Payment(ctx, pi.Metadata["till_payment"], true)
		}
		if err != nil {
			return err
		}
		return s.applyIntentLocked(ctx, &p, pi)
	})
	if err == nil && p.Status == domain.Canceled && pi.Status != stripe.Canceled && pi.Status != stripe.Succeeded {
		// Canceled here while it was being made at Stripe.
		if _, cerr := s.stripe.CancelPaymentIntent(ctx, pi.ID, stripeKey(p.ID, "cancel")); cerr != nil {
			s.log.WarnContext(ctx, "intent of a canceled payment not canceled", slog.String("payment", p.ID), slog.Any("error", cerr))
		}
	}
	return p, err
}

func (s *Service) applyIntentLocked(ctx context.Context, p *domain.Payment, pi stripe.PaymentIntent) error {
	old := *p
	now := s.now()
	p.StripePaymentIntent = pi.ID
	if p.Flow == domain.IntentFlow && p.Purpose != domain.SubscriptionPurpose && pi.ClientSecret != "" {
		p.ClientSecret = pi.ClientSecret
	}
	var bt *stripe.BalanceTransaction
	if ch := pi.LatestCharge; ch != nil && ch.ID != "" {
		p.StripeCharge = ch.ID
		p.Disputed = p.Disputed || ch.Disputed
		bt = ch.BalanceTransaction
	}
	next := statusOf(pi)
	switch {
	case p.Status == domain.Succeeded:
		// A payment that succeeded stays so; refunds and disputes are told
		// of apart.
	case p.Status == domain.Canceled && next != domain.Succeeded:
	default:
		p.Status = next
	}
	if e := pi.LastPaymentError; e != nil && p.Status != domain.Succeeded {
		p.FailureCode, p.FailureMessage = cmp.Or(e.DeclineCode, e.Code, e.Type), e.Message
	} else if p.Status == domain.Succeeded {
		p.FailureCode, p.FailureMessage = "", ""
	}
	var events []event.Type
	if p.Status == domain.Succeeded && old.Status != domain.Succeeded {
		p.SucceededAt = now
		if err := s.postPayment(ctx, *p); err != nil {
			return err
		}
		events = append(events, event.PaymentSucceeded)
		s.metrics.PaymentSucceeded(ctx, p.App, p.Currency, p.Amount)
	}
	if p.Status == domain.Canceled && old.Status != domain.Canceled {
		events = append(events, event.PaymentCanceled)
	}
	if p.FailureCode != "" && (p.FailureCode != old.FailureCode || p.FailureMessage != old.FailureMessage) {
		events = append(events, event.PaymentFailed)
	}
	if p.Disputed && !old.Disputed {
		events = append(events, event.PaymentDisputed)
	}
	if p.Status == domain.Succeeded && p.Fee == 0 && bt != nil && bt.Fee > 0 && strings.EqualFold(bt.Currency, p.Currency) {
		p.Fee = bt.Fee
		if err := s.postFee(ctx, *p); err != nil {
			return err
		}
	}
	p.CheckedAt = now
	if changed(old, *p) {
		p.UpdatedAt = now
		s.pushPayment(ctx, *p)
	}
	if err := s.store.UpdatePayment(ctx, *p); err != nil {
		return err
	}
	for _, t := range events {
		if err := s.notify.Payment(ctx, t, *p); err != nil {
			return err
		}
	}
	return nil
}

// changed reports whether anything but the time of the last look changed.
func changed(a, b domain.Payment) bool {
	return a.Status != b.Status || a.ClientSecret != b.ClientSecret || a.CheckoutURL != b.CheckoutURL ||
		a.StripePaymentIntent != b.StripePaymentIntent || a.StripeCheckoutSession != b.StripeCheckoutSession ||
		a.StripeCharge != b.StripeCharge || a.AmountRefunded != b.AmountRefunded || a.Fee != b.Fee ||
		a.FailureCode != b.FailureCode || a.FailureMessage != b.FailureMessage || a.Disputed != b.Disputed ||
		!a.SucceededAt.Equal(b.SucceededAt) || a.ProviderTrade != b.ProviderTrade || a.RedirectURL != b.RedirectURL ||
		a.CodeURL != b.CodeURL || !reflect.DeepEqual(a.JSAPI, b.JSAPI)
}

// postPayment posts a payment that succeeded, into the account of its
// provider: an order's amount is income, a top-up's the customer's credit.
func (s *Service) postPayment(ctx context.Context, p domain.Payment) error {
	t := book.Transfer{ID: "payment:" + p.ID, Debit: domain.BalanceAccount(p.Provider, p.Currency), Amount: p.Amount,
		Metadata: map[string]string{"payment": p.ID, "app": p.App, "customer": p.Customer}}
	switch {
	case p.Purpose == domain.TopUp && p.Pack != "":
		// A pack is a sale, and credits the pack's credit from packs, in
		// its own currency.
		t.Credit, t.Code = domain.Account("sales", p.Currency), domain.CodeSale
		if _, err := s.ledger.Post(ctx, t); err != nil {
			return err
		}
		return s.creditPayment(ctx, p, "pack:"+p.ID, domain.Account("packs", p.CreditCurrency), p.Credit, p.CreditCurrency)
	case p.Purpose == domain.TopUp:
		return s.creditPayment(ctx, p, t.ID, t.Debit, p.Amount, p.Currency)
	default:
		t.Credit, t.Code = domain.Account("sales", p.Currency), domain.CodeSale
	}
	_, err := s.ledger.Post(ctx, t)
	return err
}

// creditPayment credits the customer of a top-up or a pack, as a lot of
// purchased credit. The merchant accounts of a pack's credit currency were
// opened when its payment was created.
func (s *Service) creditPayment(ctx context.Context, p domain.Payment, id, from string, amount int64, currency string) error {
	account, err := s.ledger.Open(ctx, domain.CreditAccount(p.App, p.Customer, currency))
	if err != nil {
		return err
	}
	if err := s.addLot(ctx, account.ID, id, domain.LotPurchased, amount, time.Time{}); err != nil {
		return err
	}
	meta := map[string]string{"payment": p.ID, "app": p.App, "customer": p.Customer}
	if p.Pack != "" {
		meta["pack"], meta["description"] = p.Pack, p.Description
	}
	_, err = s.ledger.Post(ctx, book.Transfer{ID: id, Debit: from, Credit: account.ID, Amount: amount, Code: domain.CodeTopUp, Metadata: meta})
	if err == nil {
		s.pushBalance(ctx, p.App, p.Customer, currency, id)
	}
	return err
}

// postFee posts the provider's fee of a payment.
func (s *Service) postFee(ctx context.Context, p domain.Payment) error {
	_, err := s.ledger.Post(ctx, book.Transfer{ID: "fee:" + p.ID, Debit: domain.Account("fees", p.Currency),
		Credit: domain.BalanceAccount(p.Provider, p.Currency), Amount: p.Fee, Code: domain.CodeFee,
		Metadata: map[string]string{"payment": p.ID, "app": p.App}})
	return err
}

// applySession brings the payment of a Checkout Session up to what Stripe
// says of it, and of its PaymentIntent once there is one.
func (s *Service) applySession(ctx context.Context, cs stripe.CheckoutSession) (domain.Payment, error) {
	var p domain.Payment
	err := s.db.Tx(ctx, func(ctx context.Context) error {
		var err error
		p, err = s.store.PaymentBySession(ctx, cs.ID, true)
		if errors.Is(err, domain.ErrNotFound) && cs.ClientReferenceID != "" {
			p, err = s.store.Payment(ctx, cs.ClientReferenceID, true)
		}
		if err != nil {
			return err
		}
		old := p
		now := s.now()
		p.StripeCheckoutSession, p.CheckoutURL = cs.ID, cmp.Or(cs.URL, p.CheckoutURL)
		p.StripePaymentIntent = cmp.Or(cs.PaymentIntent, p.StripePaymentIntent)
		var events []event.Type
		switch {
		case p.Status.Final():
		case cs.Status == "expired":
			p.Status = domain.Canceled
			events = append(events, event.PaymentCanceled)
		case p.Status == domain.Pending:
			p.Status = domain.RequiresPayment
		}
		p.CheckedAt = now
		if changed(old, p) {
			p.UpdatedAt = now
			s.pushPayment(ctx, p)
		}
		if err := s.store.UpdatePayment(ctx, p); err != nil {
			return err
		}
		for _, t := range events {
			if err := s.notify.Payment(ctx, t, p); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return p, err
	}
	if p.Status == domain.Canceled && cs.Status == "open" {
		if _, err := s.stripe.ExpireCheckoutSession(ctx, cs.ID, stripeKey(p.ID, "expire")); err != nil {
			s.log.WarnContext(ctx, "session of a canceled payment not expired", slog.String("payment", p.ID), slog.Any("error", err))
		}
	}
	// The intent says whether, and how, it was paid.
	if cs.PaymentIntent != "" && cs.Status != "expired" {
		pi, err := s.stripe.PaymentIntent(ctx, cs.PaymentIntent)
		if err != nil {
			return p, domain.Fail(domain.ErrStripeUnavailable, "", "intent of %s: %v", p.ID, err)
		}
		return s.applyIntent(ctx, pi)
	}
	return p, nil
}

// refresh reads a payment from its provider and brings it up to date.
func (s *Service) refresh(ctx context.Context, p domain.Payment) (domain.Payment, error) {
	switch {
	case trades(p):
		return s.refreshTrade(ctx, p)
	case s.stripe == nil:
		return p, s.stripeOff(p)
	case p.Status == domain.Pending:
		return s.submit(ctx, p)
	case p.StripeCheckoutSession != "" && p.Flow == domain.CheckoutFlow:
		cs, err := s.stripe.CheckoutSession(ctx, p.StripeCheckoutSession)
		if err != nil {
			return p, err
		}
		return s.applySession(ctx, cs)
	case p.StripePaymentIntent != "":
		pi, err := s.stripe.PaymentIntent(ctx, p.StripePaymentIntent)
		if err != nil {
			return p, err
		}
		return s.applyIntent(ctx, pi)
	}
	return p, nil
}

// HandleEvent handles a webhook event from Stripe, whose signature the
// caller verified. It reads the object the event is about from the API and
// acts on that. An event handled before, or about an object till did not
// make, changes nothing.
func (s *Service) HandleEvent(ctx context.Context, e stripe.Event) error {
	if s.stripe == nil {
		return domain.Fail(domain.ErrUnsupported, "", "Stripe event %s without Stripe", e.ID)
	}
	handled, err := s.store.RecordEvent(ctx, e.ID, e.Type, s.now())
	if err != nil {
		return err
	}
	if handled {
		s.metrics.StripeEvent(ctx, e.Type, "duplicate")
		return nil
	}
	err = s.handle(ctx, e)
	if errors.Is(err, domain.ErrNotFound) {
		// Not one of till's: another integration of the account made it.
		s.log.DebugContext(ctx, "Stripe event about an object till did not make", slog.String("event", e.ID), slog.String("type", e.Type))
		err = nil
	}
	if err != nil {
		s.metrics.StripeEvent(ctx, e.Type, "failed")
		return err
	}
	s.metrics.StripeEvent(ctx, e.Type, "handled")
	return s.store.EventHandled(ctx, e.ID, s.now())
}

func (s *Service) handle(ctx context.Context, e stripe.Event) error {
	obj := e.Data.Object
	switch {
	case e.Type == "customer.subscription.trial_will_end":
		return s.trialEnding(ctx, obj.ID)
	case obj.Object == "payment_intent":
		pi, err := s.stripe.PaymentIntent(ctx, obj.ID)
		if err != nil {
			return err
		}
		_, err = s.applyIntent(ctx, pi)
		return err
	case obj.Object == "checkout.session":
		cs, err := s.stripe.CheckoutSession(ctx, obj.ID)
		if err != nil {
			return err
		}
		if cs.Mode == "subscription" {
			_, err = s.applySubscriptionSession(ctx, cs)
		} else {
			_, err = s.applySession(ctx, cs)
		}
		return err
	case obj.Object == "subscription":
		ss, err := s.stripe.Subscription(ctx, obj.ID)
		if err != nil {
			return err
		}
		_, err = s.applySubscription(ctx, ss)
		return err
	case obj.Object == "invoice":
		return s.handleInvoice(ctx, obj.ID)
	case obj.Object == "invoice_payment" && obj.Invoice != "":
		return s.handleInvoice(ctx, obj.Invoice)
	case obj.Object == "refund":
		r, err := s.stripe.Refund(ctx, obj.ID)
		if err != nil {
			return err
		}
		_, err = s.applyRefund(ctx, r)
		return err
	case obj.Object == "charge" || obj.Object == "dispute":
		intent := obj.PaymentIntent
		if intent == "" && obj.Charge != "" {
			p, err := s.store.PaymentByCharge(ctx, obj.Charge)
			if err != nil {
				return err
			}
			intent = p.StripePaymentIntent
		}
		if intent == "" {
			return nil
		}
		pi, err := s.stripe.PaymentIntent(ctx, intent)
		if err != nil {
			return err
		}
		_, err = s.applyIntent(ctx, pi)
		return err
	}
	return nil
}

// Check asks the providers about the payments, refunds, subscriptions and
// invoices that no webhook or notification has settled within PollAfter,
// submits those the providers never got, and cancels payments and
// subscriptions that were not paid within AbandonAfter. limit bounds each kind; it returns how many it
// looked at.
func (s *Service) Check(ctx context.Context, limit int) (int, error) {
	now := s.now()
	var errs []error
	n := 0
	abandoned, err := s.store.PaymentsAbandoned(ctx, now.Add(-s.cfg.AbandonAfter), limit)
	if err != nil {
		return 0, err
	}
	for _, p := range abandoned {
		n++
		if _, err := s.cancel(ctx, p); err != nil && !errors.Is(err, domain.ErrNotCancelable) {
			errs = append(errs, err)
		}
	}
	due, err := s.store.PaymentsToCheck(ctx, now.Add(-s.cfg.PollAfter), now.Add(-s.cfg.AbandonAfter), limit)
	if err != nil {
		return n, err
	}
	for _, p := range due {
		n++
		_, err := s.refresh(ctx, p)
		switch {
		case errors.Is(err, domain.ErrUnsupported):
			// Of a provider no longer configured: nothing to ask.
			s.log.WarnContext(ctx, "payment of a provider that is not configured", slog.String("payment", p.ID), slog.String("provider", string(p.Provider)))
		case err != nil && !errors.Is(err, domain.ErrStripeRejected) && !errors.Is(err, domain.ErrProviderRejected):
			errs = append(errs, err)
		}
	}
	refunds, err := s.store.RefundsToCheck(ctx, now.Add(-s.cfg.PollAfter), limit)
	if err != nil {
		return n, err
	}
	for _, r := range refunds {
		n++
		if err := s.refreshRefund(ctx, r); errors.Is(err, domain.ErrUnsupported) {
			s.log.WarnContext(ctx, "refund of a provider that is not configured", slog.String("refund", r.ID))
		} else if err != nil {
			errs = append(errs, err)
		}
	}
	if s.stripe == nil {
		return n, errors.Join(errs...)
	}
	m, err := s.checkSubscriptions(ctx, now, limit)
	return n + m, errors.Join(append(errs, err)...)
}

// PruneEvents forgets the IDs of the providers' events received before
// before.
func (s *Service) PruneEvents(ctx context.Context, before time.Time) error {
	_, err := s.store.PruneEvents(ctx, before)
	return err
}
