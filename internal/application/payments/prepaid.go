package payments

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/wake"
)

// expiryNotice is how long before its end the app is told that a prepaid
// subscription expires.
const expiryNotice = 3 * 24 * time.Hour

// periods bounds how many prepaid subscriptions a run of SettlePeriods takes.
const periods = 500

// payPeriod returns a prepaid subscription with the payment that waits to be
// paid, asked for at its provider, or asked for again so that what the customer
// pays with is fresh.
func (s *Service) payPeriod(ctx context.Context, sub domain.Subscription) (domain.Subscription, error) {
	if sub.OpenPayment == "" {
		return sub, nil
	}
	p, err := s.store.Payment(ctx, sub.OpenPayment, false)
	if err != nil {
		return sub, err
	}
	if p.Status == domain.Pending {
		p, err = s.submit(ctx, p)
	} else {
		p, err = s.refreshTradeCheckout(ctx, p)
	}
	if err != nil {
		return sub, err
	}
	if p.Status.Final() {
		// Paid, or another request took its place.
		return s.SubscriptionNow(ctx, sub.ID())
	}
	sub.Payment = &p
	return sub, nil
}

// withPayment fills in the open payment of a prepaid subscription, as it is.
func (s *Service) withPayment(ctx context.Context, sub domain.Subscription) (domain.Subscription, error) {
	if sub.OpenPayment == "" {
		return sub, nil
	}
	p, err := s.store.Payment(ctx, sub.OpenPayment, false)
	if err == nil && !p.Status.Final() {
		sub.Payment = &p
	}
	return sub, err
}

// newPeriod makes the payment and the invoice of a period, and has the
// subscription wait for them, in the transaction of ctx. amount is what is left
// to pay of the plan's price. The caller saves the subscription, before
// savePeriod.
func (s *Service) newPeriod(ctx context.Context, sub *domain.Subscription, plan domain.Plan, r domain.PeriodRequest, amount int64, replaces bool) (domain.Payment, domain.Invoice, error) {
	now := s.now()
	p := domain.NewPayment(sub.App, r.Payment(*sub, plan, amount), now)
	p.RequestHash = r.Hash()
	// Whole seconds, as the providers take them.
	p.ExpiresAt = now.Add(s.cfg.TradeTimeout).Truncate(time.Second)
	if err := s.useAccount(ctx, p.Provider); err != nil {
		return p, domain.Invoice{}, err
	}
	inv := domain.Invoice{ID: domain.NewID("inv"), App: sub.App, SubscriptionID: sub.ID(), PaymentID: p.ID(), AmountDue: amount,
		Currency: plan.Currency, Status: domain.InvoiceOpen, Plan: plan.ID, Interval: plan.Interval, IntervalCount: plan.IntervalCount,
		Value: plan.Amount, Replaces: replaces, CreatedAt: now, UpdatedAt: now}
	sub.Await(inv, p, now)
	return p, inv, nil
}

func (s *Service) savePeriod(ctx context.Context, p *domain.Payment, inv domain.Invoice) error {
	if err := s.store.SavePayment(ctx, p); err != nil {
		return err
	}
	return s.store.InsertInvoice(ctx, inv)
}

// settlePeriod brings a prepaid subscription up to what became of a payment of
// it, in the transaction of ctx, which has the payment locked. A payment that is
// not final, or of something else, changes nothing.
func (s *Service) settlePeriod(ctx context.Context, p domain.Payment) error {
	if p.Purpose != domain.SubscriptionPurpose || !trades(p) || !p.Status.Final() {
		return nil
	}
	inv, err := s.store.InvoiceByPayment(ctx, p.ID())
	if err != nil {
		return err
	}
	paid := p.Status == domain.Succeeded
	if inv.Status == domain.InvoicePaid || !paid && inv.Status != domain.InvoiceOpen {
		return nil
	}
	sub, err := s.store.Subscription(ctx, inv.SubscriptionID, true)
	if err != nil {
		return err
	}
	now, next := s.now(), ""
	open, err := s.store.OpenInvoices(ctx, sub.ID())
	if err != nil {
		return err
	}
	for _, o := range open {
		if o.ID != inv.ID {
			next = o.PaymentID
			break
		}
	}
	switch {
	case paid && sub.Status.Final():
		// The provider closed the trade before till ended the subscription, and
		// says now that it was paid. One that ended never comes back.
		s.log.ErrorContext(ctx, "a subscription that had ended was paid; refund the payment", slog.String("subscription", sub.ID()), slog.String("payment", p.ID()))
		inv.Status, inv.AmountPaid, inv.AttemptCount, inv.PaidAt, inv.UpdatedAt = domain.InvoicePaid, p.Amount, 1, now, now
		if err := s.store.FlagSecond(ctx, p.ID(), sub.ID()); err != nil {
			return err
		}
		return s.store.UpdateInvoice(ctx, inv)
	case paid:
		sub.PayPeriod(&inv, p, next, now)
	default:
		inv.Status, inv.UpdatedAt = domain.InvoiceVoid, now
		if sub.Status.Final() {
			return s.store.UpdateInvoice(ctx, inv)
		}
		sub.LosePayment(next, now)
	}
	if err := s.store.UpdateInvoice(ctx, inv); err != nil {
		return err
	}
	if err := s.store.SaveSubscription(ctx, &sub); err != nil {
		return err
	}
	s.pushSubscription(ctx, sub)
	return nil
}

// unused returns what the paid time of a subscription that is not over is worth,
// less what was refunded of it.
func (s *Service) unused(ctx context.Context, sub domain.Subscription, now time.Time) (int64, error) {
	invoices, err := s.store.ListInvoices(ctx, InvoiceQuery{Subscription: sub.ID(), Limit: 100})
	if err != nil {
		return 0, err
	}
	refunded := map[string]int64{}
	for _, inv := range invoices {
		if inv.Status != domain.InvoicePaid || !inv.PeriodEnd.After(now) {
			continue
		}
		p, err := s.store.Payment(ctx, inv.PaymentID, false)
		if err != nil {
			return 0, err
		}
		refunded[inv.ID] = p.AmountRefunded
	}
	return domain.Unused(invoices, refunded, now), nil
}

// cancelPrepaid ends a prepaid subscription, now or with the time that is paid.
// It charges nobody by itself, so that at the end of the period only a payment
// under way is left to cancel.
func (s *Service) cancelPrepaid(ctx context.Context, in CancelSubscription, sub domain.Subscription) (domain.Subscription, error) {
	if err := s.record(ctx, in.audit, wake.Pending, nil); err != nil {
		return sub, err
	}
	for {
		if sub.OpenPayment != "" {
			p, err := s.store.Payment(ctx, sub.OpenPayment, false)
			if err == nil {
				_, err = s.cancel(ctx, p)
			}
			if err != nil && !errors.Is(err, domain.ErrNotCancelable) {
				return sub, s.failed(ctx, in.audit, err)
			}
			if sub, err = s.store.Subscription(ctx, sub.ID(), false); err != nil {
				return sub, s.failed(ctx, in.audit, err)
			}
			if sub.OpenPayment == p.ID() {
				// Being settled by another request.
				return sub, s.failed(ctx, in.audit, domain.Fail(domain.ErrProviderUnavailable, "", "payment %s of %s is not settled", p.ID(), sub.ID()))
			}
			continue
		}
		if sub.Status.Final() || in.AtPeriodEnd {
			return sub, s.record(ctx, in.audit, wake.Success, nil)
		}
		ended, err := s.cmd.endPrepaid.Handle(ctx, EndPrepaid{Subscription: sub.ID(), audit: in.audit})
		if err != nil || ended.Status.Final() {
			return ended, err
		}
		sub = ended
	}
}

// SettlePeriods ends the prepaid subscriptions whose time is over, and tells the
// apps of those that expire soon. It returns how many it changed.
func (s *Service) SettlePeriods(ctx context.Context) (int, error) {
	now, n := s.now(), 0
	over, err := s.store.PrepaidOver(ctx, now, periods)
	errs := []error{err}
	expiring, err := s.store.PrepaidExpiring(ctx, now, now.Add(expiryNotice), periods)
	errs = append(errs, err)
	for _, id := range append(over, expiring...) {
		if ctx.Err() != nil {
			break
		}
		if _, err := s.cmd.lapse.Handle(ctx, Lapse{Subscription: id}); err != nil {
			errs = append(errs, err)
			continue
		}
		n++
	}
	return n, errors.Join(errs...)
}
