package service

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"time"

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

// available reports whether an app may take a new payment with a flow.
func (s *Service) available(ctx context.Context, app string, f domain.Flow) error {
	in := s.use(ctx)
	if !in.takes(app, f.Provider()) {
		return domain.Fail(domain.ErrUnsupported, "This till takes no payments with "+string(f)+" for the app now.", "flow %s closed to %s", f, app)
	}
	switch p := f.Provider(); {
	case p == domain.Stripe && s.use(ctx).Stripe != nil:
		return nil
	case p == domain.Stripe:
		return domain.Fail(domain.ErrUnsupported, "This till takes no payments with Stripe.", "flow %s without Stripe", f)
	case s.use(ctx).Channels[p] == nil || !s.use(ctx).Channels[p].Supports(f):
		return domain.Fail(domain.ErrUnsupported, "This till takes no payments with "+string(f)+".", "flow %s not configured", f)
	}
	return nil
}

// channel returns the channel of a payment's provider.
func (s *Service) channel(ctx context.Context, p domain.Payment) (provider.Channel, error) {
	if ch := s.use(ctx).Channels[p.Provider]; ch != nil {
		return ch, nil
	}
	return nil, domain.Fail(domain.ErrUnsupported, "", "payment %s of %s, which is not configured", p.ID(), p.Provider)
}

// trades reports whether a payment is one of a provider of trades.
func trades(p domain.Payment) bool {
	return p.Provider == domain.Alipay || p.Provider == domain.WeChatPay
}

// stripeOff fails a payment of Stripe's when till has no Stripe account,
// as after a configuration changed.
func (s *Service) stripeOff(ctx context.Context, p domain.Payment) error {
	if s.use(ctx).Stripe == nil {
		return domain.Fail(domain.ErrUnsupported, "This till is not configured with Stripe.", "payment %s of Stripe without Stripe", p.ID())
	}
	return nil
}

func order(p domain.Payment) provider.Order {
	return provider.Order{ID: p.ID(), Flow: p.Flow, Amount: p.Amount, Currency: p.Currency, Description: p.Description,
		ReturnURL: p.SuccessURL, CancelURL: p.CancelURL, ClientIP: p.ClientIP, OpenID: p.PayerOpenID, ExpiresAt: p.ExpiresAt}
}

// providerFailure turns a provider's error into till's.
func providerFailure(p domain.Payment, what string, err error) error {
	if e := provider.Rejected(err); e != nil {
		return domain.Fail(domain.ErrProviderRejected, "The payment provider refused: "+cmp.Or(e.Message, e.Code), "%s %s: %v", what, p.ID(), err)
	}
	if errors.Is(err, domain.ErrUnsupported) {
		return err
	}
	return domain.Fail(domain.ErrProviderUnavailable, "", "%s %s: %v", what, p.ID(), err)
}

// submitTrade asks the provider for the payment's trade, or for it again,
// and records what the customer pays with.
func (s *Service) submitTrade(ctx context.Context, p domain.Payment) (domain.Payment, error) {
	ch, err := s.channel(ctx, p)
	if err != nil {
		return p, err
	}
	if p, err = s.refuseClosed(ctx, p); err != nil {
		return p, err
	}
	co, err := ch.Create(ctx, order(p))
	if err == nil {
		return s.applyCheckout(ctx, ch, p.ID(), co)
	}
	if provider.Rejected(err) == nil {
		s.log.WarnContext(ctx, "payment provider did not answer", slog.String("payment", p.ID()),
			slog.String("provider", string(p.Provider)), slog.Any("error", err))
		return p, providerFailure(p, "payment", err)
	}
	// Refused: a trade made by an earlier attempt, perhaps paid, decides;
	// without one the payment is canceled.
	if t, qerr := ch.Query(ctx, p.ID()); qerr == nil && t.Status != provider.TradeNotFound {
		if p, qerr = s.applyTrade(ctx, p.ID(), t, false); qerr != nil {
			return p, qerr
		}
		return p, nil
	}
	e := provider.Rejected(err)
	rejected, err := s.cmd.rejectPayment.Handle(ctx, RejectPayment{Payment: p.ID(), Code: e.Code, Message: e.Message})
	if err != nil {
		return p, err
	}
	p = rejected
	return p, providerFailure(p, "payment", e)
}

// applyCheckout records what the customer pays a trade with.
func (s *Service) applyCheckout(ctx context.Context, ch provider.Channel, id string, co domain.Checkout) (domain.Payment, error) {
	p, err := s.cmd.applyCheckout.Handle(ctx, ApplyCheckout{Payment: id, Checkout: co})
	if err == nil && p.Status == domain.Canceled {
		// Canceled here while it was being made: close what was made.
		if cerr := ch.Close(ctx, p.ID()); cerr != nil {
			s.log.WarnContext(ctx, "trade of a canceled payment not closed", slog.String("payment", p.ID()), slog.Any("error", cerr))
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
	return s.cmd.applyTrade.Handle(ctx, ApplyTrade{Payment: id, Trade: t, Closed: closed})
}

// refreshTrade reads a payment's trade and brings the payment up to date;
// a trade not paid by the time it expires is closed.
func (s *Service) refreshTrade(ctx context.Context, p domain.Payment) (domain.Payment, error) {
	if p.Status == domain.Pending {
		return s.submitTrade(ctx, p)
	}
	ch, err := s.channel(ctx, p)
	if err != nil {
		return p, err
	}
	t, err := ch.Query(ctx, p.ID())
	if err != nil {
		return p, providerFailure(p, "query", err)
	}
	if (t.Status == provider.TradeNotFound || t.Status == provider.TradeUnpaid) && !p.ExpiresAt.IsZero() &&
		s.now().After(p.ExpiresAt.Add(tradeGrace)) {
		return s.closeTrade(ctx, ch, p)
	}
	return s.applyTrade(ctx, p.ID(), t, false)
}

// closeTrade closes a payment's trade and records what became of it: paid
// meanwhile, or canceled.
func (s *Service) closeTrade(ctx context.Context, ch provider.Channel, p domain.Payment) (domain.Payment, error) {
	closeErr := ch.Close(ctx, p.ID())
	t, err := ch.Query(ctx, p.ID())
	if err != nil {
		return p, providerFailure(p, "cancel", cmp.Or(closeErr, err))
	}
	if t.Status == provider.TradeUnpaid || t.Status == provider.TradePaying {
		// Not closed: it may yet be paid.
		if p, err = s.applyTrade(ctx, p.ID(), t, false); err != nil {
			return p, err
		}
		return p, providerFailure(p, "cancel", cmp.Or(closeErr, errors.New("the trade is still open")))
	}
	return s.applyTrade(ctx, p.ID(), t, true)
}

// refreshTradeCheckout makes a trade again for a payment asked for again,
// so that the customer gets what to pay with afresh, such as WeChat Pay's
// H5 URL, which lasts minutes.
func (s *Service) refreshTradeCheckout(ctx context.Context, p domain.Payment) (domain.Payment, error) {
	if p.Status != domain.RequiresPayment || !p.ExpiresAt.IsZero() && !s.now().Before(p.ExpiresAt) {
		return p, nil
	}
	if err := s.notClosed(ctx, p.App, p.Customer); errors.Is(err, domain.ErrCustomerDeleted) {
		// It is being closed.
		return p, nil
	} else if err != nil {
		return p, err
	}
	ch, err := s.channel(ctx, p)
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
	return s.applyCheckout(ctx, ch, p.ID(), co)
}

// HandleNotification handles a provider's notification, which the channel
// verified: it reads the trade or refund it names from the provider and
// acts on that. A notification handled before, or about a payment till did
// not make, changes nothing; one about a refund made in the provider's
// console records it.
func (s *Service) HandleNotification(ctx context.Context, from domain.Provider, n provider.Notification) error {
	_, err := s.cmd.handleNotification.Handle(ctx, HandleNotification{Provider: from, Notification: n})
	return err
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
		return domain.Fail(domain.ErrNotFound, "", "payment %s is not of %s", p.ID(), from)
	}
	if p.Status != domain.Succeeded {
		ch, err := s.channel(ctx, p)
		if err != nil {
			return err
		}
		t, err := ch.Query(ctx, p.ID())
		if err != nil {
			return providerFailure(p, "query", err)
		}
		if p, err = s.applyTrade(ctx, p.ID(), t, false); err != nil {
			return err
		}
	}
	if n.RefundID != "" && p.Status == domain.Succeeded {
		return s.notifiedRefund(ctx, p, n.RefundID)
	}
	return nil
}

func refundOrder(rf domain.Refund, p domain.Payment) provider.RefundOrder {
	return provider.RefundOrder{ID: rf.RequestID(), OrderID: p.ID(), Amount: rf.Amount, Total: p.Amount, Currency: p.Currency, Reason: rf.Reason}
}

// submitTradeRefund asks the provider for a refund of a trade, under the
// refund's ID, so that asking again makes no second refund. One made in the
// provider's console is not asked for.
func (s *Service) submitTradeRefund(ctx context.Context, rf domain.Refund, p domain.Payment) (domain.Refund, error) {
	if rf.External {
		// Made by hand at the provider: till never asks for it.
		return rf, nil
	}
	ch, err := s.channel(ctx, p)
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
	return s.cmd.settleRefund.Handle(ctx, SettleRefund{Refund: rf.ID, Status: domain.RefundFailed, Reason: cmp.Or(e.Message, e.Code)})
}

// refreshTradeRefund reads a pending refund from the provider, and asks
// again for one the provider does not have, unless it was made in the
// provider's console.
func (s *Service) refreshTradeRefund(ctx context.Context, rf domain.Refund, p domain.Payment) error {
	ch, err := s.channel(ctx, p)
	if err != nil {
		return err
	}
	pr, err := ch.QueryRefund(ctx, refundOrder(rf, p))
	if err != nil {
		return providerFailure(p, "refund "+rf.ID, err)
	}
	if pr.Status == provider.RefundNotFound && !rf.External {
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
	var next domain.RefundStatus
	switch pr.Status {
	case provider.RefundSucceeded:
		next = domain.RefundSucceeded
	case provider.RefundFailed:
		next = domain.RefundFailed
	}
	return s.cmd.settleRefund.Handle(ctx, SettleRefund{Refund: id, Status: next, Reason: pr.FailureReason, Looked: true, ProviderRefund: pr.ProviderID})
}
