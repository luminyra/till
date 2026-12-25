package service

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/luminyra/book"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/store"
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

// intentState returns what Stripe says of a PaymentIntent, as the
// payment takes it.
func intentState(pi stripe.PaymentIntent) domain.IntentState {
	st := domain.IntentState{ID: pi.ID, Status: statusOf(pi), ClientSecret: pi.ClientSecret,
		AmountReceived: pi.AmountReceived, Currency: strings.ToUpper(pi.Currency)}
	if ch := pi.LatestCharge; ch != nil && ch.ID != "" {
		st.Charge, st.Disputed = ch.ID, ch.Disputed
		if bt := ch.BalanceTransaction; bt != nil {
			st.Fee, st.FeeCurrency = bt.Fee, bt.Currency
		}
	}
	if e := pi.LastPaymentError; e != nil {
		st.Failed, st.FailureCode, st.FailureMessage = true, cmp.Or(e.DeclineCode, e.Code, e.Type), e.Message
	}
	return st
}

// sessionState returns what Stripe says of a Checkout Session.
func sessionState(cs stripe.CheckoutSession) domain.SessionState {
	return domain.SessionState{ID: cs.ID, URL: cs.URL, PaymentIntent: cs.PaymentIntent, Open: cs.Status == "open", Expired: cs.Status == "expired"}
}

// applyIntent brings the payment of a PaymentIntent up to what Stripe says
// of it. Stripe is the truth: the intent is read from the API, never taken
// from a webhook's body, and a payment only moves forward, so that events
// that come late or twice change nothing.
func (s *Service) applyIntent(ctx context.Context, pi stripe.PaymentIntent) (domain.Payment, error) {
	if err := s.openCurrency(ctx, strings.ToUpper(pi.Currency)); err != nil {
		return domain.Payment{}, err
	}
	p, err := s.cmd.applyIntent.Handle(ctx, ApplyIntent{Intent: intentState(pi), Payment: pi.Metadata["till_payment"]})
	if err == nil && p.Status == domain.Canceled && pi.Status != stripe.Canceled && pi.Status != stripe.Succeeded {
		// Canceled here while it was being made at Stripe.
		if _, cerr := s.use(ctx).Stripe.CancelPaymentIntent(ctx, pi.ID, ""); cerr != nil {
			s.log.WarnContext(ctx, "intent of a canceled payment not canceled", slog.String("payment", p.ID()), slog.Any("error", cerr))
		}
	}
	return p, err
}

// settle does, in the transaction of ctx, what a change of a payment asks
// for, then saves the payment: it posts a payment that succeeded and a fee
// just learned, and tells the customer's devices of a change once it
// commits.
func (s *Service) settle(ctx context.Context, p *domain.Payment, o domain.Outcome) error {
	if o.Succeeded {
		if err := s.postPayment(ctx, *p); err != nil {
			return err
		}
		s.metrics.PaymentSucceeded(ctx, p.App, p.Currency, p.Amount)
	}
	if o.FeeAdded {
		if err := s.postFee(ctx, *p); err != nil {
			return err
		}
	}
	if o.Changed {
		s.pushPayment(ctx, *p)
	}
	return s.store.SavePayment(ctx, p)
}

// postPayment posts a payment that succeeded, into the account of its
// provider: an order's amount is income, a top-up's the customer's credit.
func (s *Service) postPayment(ctx context.Context, p domain.Payment) error {
	t := book.Transfer{ID: "payment:" + p.ID(), Debit: domain.BalanceAccount(p.Provider, p.Currency), Amount: p.Amount,
		Metadata: map[string]string{"payment": p.ID(), "app": p.App, "customer": p.Customer}}
	switch {
	case p.Purpose == domain.TopUp && p.Pack != "":
		// A pack is a sale, and credits the pack's credit from packs, in
		// its own currency. An offer of the App Store may give one free.
		t.Credit, t.Code = domain.Account("sales", p.Currency), domain.CodeSale
		if p.Amount > 0 {
			if _, err := s.ledger.Post(ctx, t); err != nil {
				return err
			}
		}
		return s.creditPayment(ctx, p, "pack:"+p.ID(), domain.Account("packs", p.CreditCurrency), p.Credit, p.CreditCurrency)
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
	meta := map[string]string{"payment": p.ID(), "app": p.App, "customer": p.Customer}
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
	_, err := s.ledger.Post(ctx, book.Transfer{ID: "fee:" + p.ID(), Debit: domain.Account("fees", p.Currency),
		Credit: domain.BalanceAccount(p.Provider, p.Currency), Amount: p.Fee, Code: domain.CodeFee,
		Metadata: map[string]string{"payment": p.ID(), "app": p.App}})
	return err
}

// applySession brings the payment of a Checkout Session up to what Stripe
// says of it, and of its PaymentIntent once there is one.
func (s *Service) applySession(ctx context.Context, cs stripe.CheckoutSession) (domain.Payment, error) {
	p, err := s.cmd.applySession.Handle(ctx, ApplySession{Session: sessionState(cs), Payment: cs.ClientReferenceID})
	if err != nil {
		return p, err
	}
	if p.Status == domain.Canceled && cs.Status == "open" {
		if _, err := s.use(ctx).Stripe.ExpireCheckoutSession(ctx, cs.ID, ""); err != nil {
			s.log.WarnContext(ctx, "session of a canceled payment not expired", slog.String("payment", p.ID()), slog.Any("error", err))
		}
	}
	// The intent says whether, and how, it was paid.
	if cs.PaymentIntent != "" && cs.Status != "expired" {
		pi, err := s.use(ctx).Stripe.PaymentIntent(ctx, cs.PaymentIntent)
		if err != nil {
			return p, domain.Fail(domain.ErrStripeUnavailable, "", "intent of %s: %w", p.ID(), err)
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
	case s.use(ctx).Stripe == nil:
		return p, s.stripeOff(ctx, p)
	case p.Status == domain.Pending:
		return s.submit(ctx, p)
	case p.StripeCheckoutSession != "" && p.Flow == domain.CheckoutFlow:
		cs, err := s.use(ctx).Stripe.CheckoutSession(ctx, p.StripeCheckoutSession)
		if err != nil {
			return p, err
		}
		return s.applySession(ctx, cs)
	case p.StripePaymentIntent != "":
		pi, err := s.use(ctx).Stripe.PaymentIntent(ctx, p.StripePaymentIntent)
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
	_, err := s.cmd.handleStripeEvent.Handle(ctx, HandleStripeEvent{Event: e})
	return err
}

func (s *Service) handle(ctx context.Context, e stripe.Event) error {
	obj := e.Data.Object
	switch {
	case e.Type == "customer.subscription.trial_will_end":
		return s.trialEnding(ctx, obj.ID)
	case obj.Object == "payment_intent":
		pi, err := s.use(ctx).Stripe.PaymentIntent(ctx, obj.ID)
		if err != nil {
			return err
		}
		_, err = s.applyIntent(ctx, pi)
		return err
	case obj.Object == "checkout.session":
		cs, err := s.use(ctx).Stripe.CheckoutSession(ctx, obj.ID)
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
		ss, err := s.use(ctx).Stripe.Subscription(ctx, obj.ID)
		if err != nil {
			return err
		}
		_, err = s.applySubscription(ctx, ss, nil)
		return err
	case obj.Object == "invoice":
		return s.handleInvoice(ctx, obj.ID)
	case obj.Object == "invoice_payment" && obj.Invoice != "":
		return s.handleInvoice(ctx, obj.Invoice)
	case obj.Object == "refund":
		r, err := s.use(ctx).Stripe.Refund(ctx, obj.ID)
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
		pi, err := s.use(ctx).Stripe.PaymentIntent(ctx, intent)
		if err != nil {
			return err
		}
		p, err := s.applyIntent(ctx, pi)
		if err != nil || obj.Object != "dispute" {
			return err
		}
		return s.refreshDispute(ctx, obj.ID, p)
	}
	return nil
}

// Check asks the providers about the payments, refunds, subscriptions and
// invoices that no webhook or notification has settled within PollAfter,
// reads the notifications that the App Store could not deliver,
// and once a day about the disputes still open; it submits those the providers never got, and cancels payments and
// subscriptions that were not paid within AbandonAfter. limit bounds each kind; it returns how many it
// looked at.
func (s *Service) Check(ctx context.Context, limit int) (int, error) {
	ctx = s.pin(ctx)
	now := s.now()
	var errs []error
	n := 0
	abandoned, err := s.store.PaymentsAbandoned(ctx, now.Add(-s.cfg.AbandonAfter), now.Add(-s.cfg.PollAfter), limit)
	if err != nil {
		return 0, err
	}
	for _, p := range abandoned {
		if ctx.Err() != nil {
			break
		}
		n++
		if _, err := s.cancel(ctx, p); err != nil && !errors.Is(err, domain.ErrNotCancelable) {
			errs = append(errs, s.looked(ctx, store.LookedPayment, p.ID(), p.Provider, err))
		}
	}
	due, err := s.store.PaymentsToCheck(ctx, now.Add(-s.cfg.PollAfter), now.Add(-s.cfg.AbandonAfter), limit)
	if err != nil {
		return n, err
	}
	for _, p := range due {
		if ctx.Err() != nil {
			break
		}
		n++
		_, err := s.refresh(ctx, p)
		switch {
		case errors.Is(err, domain.ErrUnsupported):
			// Of a provider no longer configured: nothing to ask.
			s.log.WarnContext(ctx, "payment of a provider that is not configured", slog.String("payment", p.ID()), slog.String("provider", string(p.Provider)))
			_ = s.looked(ctx, store.LookedPayment, p.ID(), p.Provider, err)
		case err != nil && !errors.Is(err, domain.ErrStripeRejected) && !errors.Is(err, domain.ErrProviderRejected) && !errors.Is(err, domain.ErrCustomerDeleted):
			errs = append(errs, s.looked(ctx, store.LookedPayment, p.ID(), p.Provider, err))
		}
	}
	refunds, err := s.store.RefundsToCheck(ctx, now.Add(-s.cfg.PollAfter), limit)
	if err != nil {
		return n, err
	}
	for _, r := range refunds {
		if ctx.Err() != nil {
			break
		}
		n++
		err := s.refreshRefund(ctx, r.Refund)
		if errors.Is(err, domain.ErrUnsupported) {
			s.log.WarnContext(ctx, "refund of a provider that is not configured", slog.String("refund", r.ID))
			_ = s.looked(ctx, store.LookedRefund, r.ID, r.Provider, err)
			continue
		}
		errs = append(errs, s.looked(ctx, store.LookedRefund, r.ID, r.Provider, err))
	}
	if s.use(ctx).Stripe != nil {
		d, err := s.checkDisputes(ctx, now, limit)
		s.heard(ctx, domain.Stripe, err)
		n, errs = n+d, append(errs, err)
	}
	missed, err := s.checkAppStore(ctx, now)
	s.heard(ctx, domain.AppStore, err)
	errs, n = append(errs, err), n+missed
	if s.use(ctx).Stripe != nil || s.use(ctx).AppStore != nil {
		m, err := s.checkSubscriptions(ctx, now, limit)
		errs, n = append(errs, err), n+m
	}
	return n, errors.Join(append(errs, s.reportRefusals(ctx))...)
}

// looked notes that the poller looked at something to no avail for err, so that
// it looks at what comes after first the next time: however many wait for one
// provider, the others get their turn. It returns err for the poller to report,
// but for a refused key, which reportRefusals does once for all.
func (s *Service) looked(ctx context.Context, what store.Looked, id string, p domain.Provider, err error) error {
	if err == nil {
		return nil
	}
	// Also when the time of this look has run out.
	ctx = context.WithoutCancel(ctx)
	noted := s.store.Look(ctx, what, id, s.now())
	if s.heard(ctx, p, err) {
		return noted
	}
	return errors.Join(err, noted)
}

// PruneEvents forgets the IDs of the providers' events received before
// before.
func (s *Service) PruneEvents(ctx context.Context, before time.Time) error {
	_, err := s.store.PruneEvents(ctx, before)
	return err
}
