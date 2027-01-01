package payments

import (
	"context"
	"log/slog"

	"github.com/luminyra/till/internal/application/payments/provider"
	"github.com/luminyra/till/internal/domain"
)

// ApplyTrade brings a payment up to what its provider says of its trade,
// read from the provider's API. Closed is set when till has just closed
// the trade, so that one that never existed cancels the payment. A trade
// paid for another amount or currency than the payment's is refused, and
// posts nothing.
type ApplyTrade struct {
	Payment string
	Trade   provider.Trade
	Closed  bool
}

type applyTrade struct{ s *Service }

func (h applyTrade) Handle(ctx context.Context, in ApplyTrade) (domain.Payment, error) {
	s, t := h.s, in.Trade
	p, err := s.store.Payment(ctx, in.Payment, true)
	if err != nil {
		return domain.Payment{}, err
	}
	next := statusOfTrade(t, in.Closed)
	if next == domain.Succeeded && (t.Amount != p.Amount || t.Currency != p.Currency) {
		// Never post what was not asked for: tell the operator.
		s.log.ErrorContext(ctx, "the provider's trade does not match the payment", slog.String("payment", p.ID()),
			slog.String("provider", string(p.Provider)), slog.Int64("trade_amount", t.Amount), slog.Int64("amount", p.Amount),
			slog.String("trade_currency", t.Currency))
		return domain.Payment{}, domain.Fail(domain.ErrProviderRejected, "", "trade %s of %d %s for payment %s of %d %s", t.ID, t.Amount, t.Currency, p.ID(), p.Amount, p.Currency)
	}
	o := p.ApplyTrade(domain.TradeState{ID: t.ID, Status: next, Failed: t.Status == provider.TradeFailed, State: t.State}, s.now())
	if err := s.settle(ctx, &p, o); err != nil {
		return domain.Payment{}, err
	}
	return p, s.settlePeriod(ctx, p)
}
