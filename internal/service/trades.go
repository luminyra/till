package service

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/luminyra/till/api/event"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/provider"
)

// The payments of Alipay and WeChat Pay are trades: till asks the provider
// for a trade under the payment's ID, reads it back by that ID, closes it
// when the payment is canceled or the trade expires, and refunds it under
// the refund's ID. As with Stripe, what the provider's API says is the
// truth: a notification only tells till to read the trade, and a payment
// only moves forward.

// tradeGrace is how long after its expiry a trade not paid is closed:
// the providers' clocks and ours differ a little.
const tradeGrace = time.Minute

// available reports whether a payment may be made with a flow.
func (s *Service) available(f domain.Flow) error {
	switch p := f.Provider(); {
	case p == domain.Stripe && s.stripe != nil:
		return nil
	case p == domain.Stripe:
		return domain.Fail(domain.ErrUnsupported, "This till takes no payments with Stripe.", "flow %s without Stripe", f)
	case s.channels[p] == nil || !s.channels[p].Supports(f):
		return domain.Fail(domain.ErrUnsupported, "This till takes no payments with "+string(f)+".", "flow %s not configured", f)
	}
	return nil
}

// channel returns the channel of a payment's provider.
func (s *Service) channel(p domain.Payment) (provider.Channel, error) {
	if ch := s.channels[p.Provider]; ch != nil {
		return ch, nil
	}
	return nil, domain.Fail(domain.ErrUnsupported, "", "payment %s of %s, which is not configured", p.ID, p.Provider)
}

// trades reports whether a payment is one of a provider of trades.
func trades(p domain.Payment) bool { return p.Provider != "" && p.Provider != domain.Stripe }

// stripeOff fails a payment of Stripe's when till has no Stripe account,
// as after a configuration changed.
func (s *Service) stripeOff(p domain.Payment) error {
	if s.stripe == nil {
		return domain.Fail(domain.ErrUnsupported, "This till is not configured with Stripe.", "payment %s of Stripe without Stripe", p.ID)
	}
	return nil
}

func order(p domain.Payment) provider.Order {
	return provider.Order{ID: p.ID, Flow: p.Flow, Amount: p.Amount, Currency: p.Currency, Description: p.Description,
		ReturnURL: p.SuccessURL, CancelURL: p.CancelURL, ClientIP: p.ClientIP, OpenID: p.PayerOpenID, ExpiresAt: p.ExpiresAt}
}

// providerFailure turns a provider's error into till's.
func providerFailure(p domain.Payment, what string, err error) error {
	if e := provider.Rejected(err); e != nil {
		return domain.Fail(domain.ErrProviderRejected, "The payment provider refused: "+cmp.Or(e.Message, e.Code), "%s %s: %v", what, p.ID, err)
	}
	if errors.Is(err, domain.ErrUnsupported) {
		return err
	}
	return domain.Fail(domain.ErrProviderUnavailable, "", "%s %s: %v", what, p.ID, err)
}

// submitTrade asks the provider for the payment's trade, or for it again,
// and records what the customer pays with.
func (s *Service) submitTrade(ctx context.Context, p domain.Payment) (domain.Payment, error) {
	ch, err := s.channel(p)
	if err != nil {
		return p, err
	}
	co, err := ch.Create(ctx, order(p))
	if err == nil {
		return s.applyCheckout(ctx, ch, p.ID, co)
	}
	if provider.Rejected(err) == nil {
		s.log.WarnContext(ctx, "payment provider did not answer", slog.String("payment", p.ID),
			slog.String("provider", string(p.Provider)), slog.Any("error", err))
		return p, providerFailure(p, "payment", err)
	}
	// Refused: a trade made by an earlier attempt, perhaps paid, decides;
	// without one the payment is canceled.
	if t, qerr := ch.Query(ctx, p.ID); qerr == nil && t.Status != provider.TradeNotFound {
		if p, qerr = s.applyTrade(ctx, p.ID, t, false); qerr != nil {
			return p, qerr
		}
		return p, nil
	}
	e := provider.Rejected(err)
	err = s.db.Tx(ctx, func(ctx context.Context) error {
		locked, err := s.store.Payment(ctx, p.ID, true)
		if err != nil || locked.Status != domain.Pending {
			p = locked
			return err
		}
		locked.Status, locked.FailureCode, locked.FailureMessage = domain.Canceled, e.Code, e.Message
		locked.UpdatedAt, locked.CheckedAt = s.now(), s.now()
		p = locked
		if err := s.store.UpdatePayment(ctx, locked); err != nil {
			return err
		}
		s.pushPayment(ctx, locked)
		return s.notify.Payment(ctx, event.PaymentCanceled, locked)
	})
	if err != nil {
		return p, err
	}
	return p, providerFailure(p, "payment", e)
}

// applyCheckout records what the customer pays a trade with.
func (s *Service) applyCheckout(ctx context.Context, ch provider.Channel, id string, co provider.Checkout) (domain.Payment, error) {
	var p domain.Payment
	err := s.db.Tx(ctx, func(ctx context.Context) error {
		var err error
		if p, err = s.store.Payment(ctx, id, true); err != nil {
			return err
		}
		if p.Status.Final() {
			return nil
		}
		old := p
		now := s.now()
		p.RedirectURL, p.CodeURL, p.JSAPI = co.RedirectURL, co.CodeURL, co.JSAPI
		if p.Status == domain.Pending {
			p.Status = domain.RequiresPayment
		}
		p.CheckedAt = now
		if changed(old, p) {
			p.UpdatedAt = now
			s.pushPayment(ctx, p)
		}
		return s.store.UpdatePayment(ctx, p)
	})
	if err == nil && p.Status == domain.Canceled {
		// Canceled here while it was being made: close what was made.
		if cerr := ch.Close(ctx, p.ID); cerr != nil {
			s.log.WarnContext(ctx, "trade of a canceled payment not closed", slog.String("payment", p.ID), slog.Any("error", cerr))
		}
	}
	return p, err
}

// statusOfTrade maps a trade's status to a payment's: what a trade that
// does not exist means depends on whether till closed it.
func statusOfTrade(t provider.Trade, closed bool) domain.Status {
	switch t.Status {
	case provider.TradePaying:
		return domain.Processing
	case provider.TradePaid:
		return domain.Succeeded
	case provider.TradeClosed, provider.TradeFailed:
		return domain.Canceled
	case provider.TradeNotFound:
		if closed {
			return domain.Canceled
		}
	}
	return domain.RequiresPayment
}

// applyTrade brings a payment up to what its provider says of its trade,
// read from the provider's API. closed is true when till has just closed
// the trade, so that one that never existed is canceled.
func (s *Service) applyTrade(ctx context.Context, id string, t provider.Trade, closed bool) (domain.Payment, error) {
	p, err := s.store.Payment(ctx, id, false)
	if err != nil {
		return p, err
	}
	if err := s.openCurrency(ctx, p.Currency); err != nil {
		return p, err
	}
	err = s.db.Tx(ctx, func(ctx context.Context) error {
		if p, err = s.store.Payment(ctx, id, true); err != nil {
			return err
		}
		old := p
		now := s.now()
		next := statusOfTrade(t, closed)
		if next == domain.Succeeded && (t.Amount != p.Amount || t.Currency != p.Currency) {
			// Never post what was not asked for: tell the operator.
			s.log.ErrorContext(ctx, "the provider's trade does not match the payment", slog.String("payment", p.ID),
				slog.String("provider", string(p.Provider)), slog.Int64("trade_amount", t.Amount), slog.Int64("amount", p.Amount),
				slog.String("trade_currency", t.Currency))
			return domain.Fail(domain.ErrProviderRejected, "", "trade %s of %d %s for payment %s of %d %s", t.ID, t.Amount, t.Currency, p.ID, p.Amount, p.Currency)
		}
		p.ProviderTrade = cmp.Or(t.ID, p.ProviderTrade)
		switch {
		case p.Status == domain.Succeeded:
			// A payment that succeeded stays so; refunds are told of apart.
		case p.Status == domain.Canceled && next != domain.Succeeded:
		case p.Status == domain.Pending && next == domain.RequiresPayment:
			// Not submitted yet: submitTrade moves it.
		default:
			p.Status = next
		}
		if t.Status == provider.TradeFailed && p.Status == domain.Canceled {
			p.FailureCode, p.FailureMessage = cmp.Or(p.FailureCode, t.State), cmp.Or(p.FailureMessage, "The provider failed to take the payment.")
		} else if p.Status == domain.Succeeded {
			p.FailureCode, p.FailureMessage = "", ""
		}
		var events []event.Type
		if p.Status == domain.Succeeded && old.Status != domain.Succeeded {
			p.SucceededAt = now
			// The payer has paid: what they paid with is no longer needed.
			p.CodeURL, p.JSAPI = "", nil
			if err := s.postPayment(ctx, p); err != nil {
				return err
			}
			events = append(events, event.PaymentSucceeded)
			s.metrics.PaymentSucceeded(ctx, p.App, p.Currency, p.Amount)
		}
		if p.Status == domain.Canceled && old.Status != domain.Canceled {
			// What the customer would pay with is withdrawn; a trade paid all
			// the same still succeeds, by notification or reconciliation.
			p.RedirectURL, p.CodeURL, p.JSAPI = "", "", nil
			events = append(events, event.PaymentCanceled)
		}
		if p.FailureCode != "" && p.FailureCode != old.FailureCode {
			events = append(events, event.PaymentFailed)
		}
		p.CheckedAt = now
		if changed(old, p) {
			p.UpdatedAt = now
			s.pushPayment(ctx, p)
		}
		if err := s.store.UpdatePayment(ctx, p); err != nil {
			return err
		}
		for _, typ := range events {
			if err := s.notify.Payment(ctx, typ, p); err != nil {
				return err
			}
		}
		return nil
	})
	return p, err
}

// refreshTrade reads a payment's trade and brings the payment up to date;
// a trade not paid by the time it expires is closed.
func (s *Service) refreshTrade(ctx context.Context, p domain.Payment) (domain.Payment, error) {
	if p.Status == domain.Pending {
		return s.submitTrade(ctx, p)
	}
	ch, err := s.channel(p)
	if err != nil {
		return p, err
	}
	t, err := ch.Query(ctx, p.ID)
	if err != nil {
		return p, providerFailure(p, "query", err)
	}
	if (t.Status == provider.TradeNotFound || t.Status == provider.TradeUnpaid) && !p.ExpiresAt.IsZero() &&
		s.now().After(p.ExpiresAt.Add(tradeGrace)) {
		return s.closeTrade(ctx, ch, p)
	}
	return s.applyTrade(ctx, p.ID, t, false)
}

// closeTrade closes a payment's trade and records what became of it: paid
// meanwhile, or canceled.
func (s *Service) closeTrade(ctx context.Context, ch provider.Channel, p domain.Payment) (domain.Payment, error) {
	closeErr := ch.Close(ctx, p.ID)
	t, err := ch.Query(ctx, p.ID)
	if err != nil {
		return p, providerFailure(p, "cancel", cmp.Or(closeErr, err))
	}
	if t.Status == provider.TradeUnpaid || t.Status == provider.TradePaying {
		// Not closed: it may yet be paid.
		if p, err = s.applyTrade(ctx, p.ID, t, false); err != nil {
			return p, err
		}
		return p, providerFailure(p, "cancel", cmp.Or(closeErr, errors.New("the trade is still open")))
	}
	return s.applyTrade(ctx, p.ID, t, true)
}

// refreshTradeCheckout makes a trade again for a payment asked for again,
// so that the customer gets what to pay with afresh, such as WeChat Pay's
// H5 URL, which lasts minutes.
func (s *Service) refreshTradeCheckout(ctx context.Context, p domain.Payment) (domain.Payment, error) {
	if p.Status != domain.RequiresPayment || !p.ExpiresAt.IsZero() && !s.now().Before(p.ExpiresAt) {
		return p, nil
	}
	ch, err := s.channel(p)
	if err != nil {
		return p, err
	}
	co, err := ch.Create(ctx, order(p))
	if err != nil {
		// Paid or closed meanwhile, or not reachable: what the trade says
		// decides, and the payment as it is does otherwise.
		if refreshed, rerr := s.refreshTrade(ctx, p); rerr == nil {
			return refreshed, nil
		}
		return p, nil
	}
	return s.applyCheckout(ctx, ch, p.ID, co)
}

// HandleNotification handles a provider's notification, which the channel
// verified: it reads the trade or refund it names from the provider and
// acts on that. A notification handled before, or about a payment till did
// not make, changes nothing.
func (s *Service) HandleNotification(ctx context.Context, from domain.Provider, n provider.Notification) error {
	id := ""
	if n.ID != "" {
		id = string(from) + ":" + n.ID
		handled, err := s.store.RecordEvent(ctx, id, string(from)+"."+n.Type, s.now())
		if err != nil {
			return err
		}
		if handled {
			s.metrics.Notification(ctx, string(from), "duplicate")
			return nil
		}
	}
	err := s.handleNotification(ctx, from, n)
	if errors.Is(err, domain.ErrNotFound) {
		s.log.DebugContext(ctx, "notification about a payment till did not make", slog.String("provider", string(from)),
			slog.String("order", n.OrderID), slog.String("refund", n.RefundID))
		err = nil
	}
	if err != nil {
		s.metrics.Notification(ctx, string(from), "failed")
		return err
	}
	s.metrics.Notification(ctx, string(from), "handled")
	if id == "" {
		return nil
	}
	return s.store.EventHandled(ctx, id, s.now())
}

func (s *Service) handleNotification(ctx context.Context, from domain.Provider, n provider.Notification) error {
	if n.RefundID != "" {
		rf, err := s.store.Refund(ctx, n.RefundID, false)
		if err == nil {
			p, err := s.store.Payment(ctx, rf.PaymentID, false)
			if err != nil {
				return err
			}
			if p.Provider != from {
				return domain.Fail(domain.ErrNotFound, "", "refund %s is not of %s", rf.ID, from)
			}
			if !rf.Status.Final() {
				return s.refreshRefund(ctx, rf)
			}
			return nil
		}
		if !errors.Is(err, domain.ErrNotFound) || n.OrderID == "" {
			return err
		}
	}
	p, err := s.store.Payment(ctx, n.OrderID, false)
	if err != nil {
		return err
	}
	if p.Provider != from {
		return domain.Fail(domain.ErrNotFound, "", "payment %s is not of %s", p.ID, from)
	}
	if p.Status == domain.Succeeded {
		return nil
	}
	ch, err := s.channel(p)
	if err != nil {
		return err
	}
	t, err := ch.Query(ctx, p.ID)
	if err != nil {
		return providerFailure(p, "query", err)
	}
	_, err = s.applyTrade(ctx, p.ID, t, false)
	return err
}

func refundOrder(rf domain.Refund, p domain.Payment) provider.RefundOrder {
	return provider.RefundOrder{ID: rf.ID, OrderID: p.ID, Amount: rf.Amount, Total: p.Amount, Currency: p.Currency, Reason: rf.Reason}
}

// submitTradeRefund asks the provider for a refund of a trade, under the
// refund's ID, so that asking again makes no second refund.
func (s *Service) submitTradeRefund(ctx context.Context, rf domain.Refund, p domain.Payment) (domain.Refund, error) {
	ch, err := s.channel(p)
	if err != nil {
		return rf, err
	}
	pr, err := ch.Refund(ctx, refundOrder(rf, p))
	if err == nil {
		return s.applyTradeRefund(ctx, rf.ID, pr)
	}
	e := provider.Rejected(err)
	if e == nil {
		s.log.WarnContext(ctx, "payment provider did not answer; the refund stays pending", slog.String("refund", rf.ID),
			slog.String("provider", string(p.Provider)), slog.Any("error", err))
		return rf, nil
	}
	// Refused: a refund made by an earlier attempt decides; without one the
	// refund failed and gives the credit back.
	if pr, qerr := ch.QueryRefund(ctx, refundOrder(rf, p)); qerr == nil && pr.Status != provider.RefundNotFound {
		return s.applyTradeRefund(ctx, rf.ID, pr)
	}
	err = s.db.Tx(ctx, func(ctx context.Context) error {
		p, err := s.store.Payment(ctx, rf.PaymentID, true)
		if err != nil {
			return err
		}
		if rf, err = s.store.Refund(ctx, rf.ID, true); err != nil || rf.Status.Final() {
			return err
		}
		return s.closeRefund(ctx, &rf, p, domain.RefundFailed, cmp.Or(e.Message, e.Code))
	})
	return rf, err
}

// refreshTradeRefund reads a pending refund from the provider, and asks for
// one the provider does not have again.
func (s *Service) refreshTradeRefund(ctx context.Context, rf domain.Refund, p domain.Payment) error {
	ch, err := s.channel(p)
	if err != nil {
		return err
	}
	pr, err := ch.QueryRefund(ctx, refundOrder(rf, p))
	if err != nil {
		return providerFailure(p, "refund "+rf.ID, err)
	}
	if pr.Status == provider.RefundNotFound {
		_, err = s.submitTradeRefund(ctx, rf, p)
		return err
	}
	_, err = s.applyTradeRefund(ctx, rf.ID, pr)
	return err
}

// applyTradeRefund brings a refund up to what its provider says of it.
func (s *Service) applyTradeRefund(ctx context.Context, id string, pr provider.Refund) (domain.Refund, error) {
	rf, err := s.store.Refund(ctx, id, false)
	if err != nil {
		return rf, err
	}
	if err := s.openCurrency(ctx, rf.Currency); err != nil {
		return rf, err
	}
	err = s.db.Tx(ctx, func(ctx context.Context) error {
		p, err := s.store.Payment(ctx, rf.PaymentID, true)
		if err != nil {
			return err
		}
		if rf, err = s.store.Refund(ctx, id, true); err != nil {
			return err
		}
		rf.ProviderRefund = cmp.Or(pr.ProviderID, rf.ProviderRefund)
		rf.CheckedAt = s.now()
		var next domain.RefundStatus
		switch pr.Status {
		case provider.RefundSucceeded:
			next = domain.RefundSucceeded
		case provider.RefundFailed:
			next = domain.RefundFailed
		}
		if rf.Status.Final() || next == "" {
			return s.store.UpdateRefund(ctx, rf)
		}
		return s.closeRefund(ctx, &rf, p, next, pr.FailureReason)
	})
	return rf, err
}
