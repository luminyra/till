package payments

import (
	"cmp"
	"context"
	"errors"
	"log/slog"

	"github.com/luminyra/till/internal/application/payments/provider"
	"github.com/luminyra/till/internal/domain"
)

// Refunds made in the consoles of Alipay and WeChat Pay reach till by a
// notification, when the provider sends one, and by the daily bill. Either
// way the provider's API is asked about the refund by its number, which is
// also what it is recorded under, once.

// askExternal asks the provider about a refund of p that till did not make.
func (s *Service) askExternal(ctx context.Context, p domain.Payment, request string, amount int64) (provider.Refund, error) {
	ch, err := s.channel(ctx, p)
	if err != nil {
		return provider.Refund{}, err
	}
	pr, err := ch.QueryRefund(ctx, provider.RefundOrder{ID: request, OrderID: p.ID(), Amount: amount, Total: p.Amount, Currency: p.Currency})
	if err != nil {
		return pr, providerFailure(p, "refund "+request, err)
	}
	if pr.Status != provider.RefundNotFound && (pr.Amount <= 0 || pr.OrderID != p.ID()) {
		return pr, domain.Fail(domain.ErrProviderUnavailable, "", "refund %s of %d is of order %s, not %s", request, pr.Amount, pr.OrderID, p.ID())
	}
	return pr, nil
}

// recordExternal records a refund the provider told of.
func (s *Service) recordExternal(ctx context.Context, p domain.Payment, request, providerID string, amount int64, succeeded bool) (domain.Refund, error) {
	if err := s.openCurrency(ctx, p.Currency); err != nil {
		return domain.Refund{}, err
	}
	return s.cmd.recordExternal.Handle(ctx, RecordExternalRefund{Payment: p.ID(), RequestID: request, ProviderRefund: providerID,
		Amount: amount, Succeeded: succeeded})
}

// notifiedRefund records or refreshes the refund of p that a notification
// named and till did not make. One that the provider does not find, or
// closed, is left to the bills.
func (s *Service) notifiedRefund(ctx context.Context, p domain.Payment, request string) error {
	rf, err := s.store.RefundByKey(ctx, p.App, domain.ExternalRefundKey(p.Provider, p.ID(), request))
	if err == nil {
		if rf.Status == domain.RefundPending {
			return s.refreshRefund(ctx, rf)
		}
		return nil
	}
	if !errors.Is(err, domain.ErrNotFound) {
		return err
	}
	pr, err := s.askExternal(ctx, p, request, 0)
	if err != nil || pr.Status == provider.RefundNotFound || pr.Status == provider.RefundFailed {
		return err
	}
	_, err = s.recordExternal(ctx, p, request, pr.ProviderID, pr.Amount, pr.Status == provider.RefundSucceeded)
	if errors.Is(err, domain.ErrNotRefundable) {
		// Asked again, it is as much: tell the operator, not the provider.
		s.log.ErrorContext(ctx, "console refund not recorded", slog.String("payment", p.ID()), slog.String("request", request), slog.Any("error", err))
		return nil
	}
	return err
}

// billedRefund finds the refund of a line of a bill, brought up to date with
// its provider, and records one made in the provider's console. It reports
// what cannot be recorded, and found is false.
func (b *billRun) billedRefund(ctx context.Context, p domain.Payment, line provider.BillRefund) (rf domain.Refund, found bool, err error) {
	s, object := b.s, cmp.Or(line.ProviderID, line.RequestID)
	rf, err = s.store.Refund(ctx, line.RequestID, false)
	if err == nil && rf.PaymentID != p.ID() {
		b.report("status_mismatch", object, p.ID(), "%s refunded it as %s, a refund of payment %s", b.from, rf.ID, rf.PaymentID)
		return rf, false, nil
	}
	if errors.Is(err, domain.ErrNotFound) {
		rf, err = s.store.RefundByKey(ctx, p.App, domain.ExternalRefundKey(p.Provider, p.ID(), line.RequestID))
	}
	if err == nil {
		return s.lookAgain(ctx, rf)
	}
	if !errors.Is(err, domain.ErrNotFound) {
		return rf, false, err
	}
	pr, err := s.askExternal(ctx, p, line.RequestID, line.Amount)
	switch {
	case ctx.Err() != nil:
		return rf, false, ctx.Err()
	case err != nil:
		s.log.WarnContext(ctx, "console refund not read", slog.String("payment", p.ID()), slog.String("request", line.RequestID), slog.Any("error", err))
		b.report(refundUnsettled, object, p.ID(), "a refund made in the console could not be read from %s; the bill is read again", b.from)
		return rf, false, nil
	case pr.Status == provider.RefundNotFound && line.Status != provider.RefundSucceeded:
		b.report(refundUnsettled, object, p.ID(), "%s does not know the refund yet; the bill is read again", b.from)
		return rf, false, nil
	case pr.Status == provider.RefundNotFound:
		// The refund query is for refunds asked for by the API: of one made
		// in the console the bill may be all there is. Should a notification
		// have told of it under another number, it must not count twice.
		twin, terr := s.store.UnbilledExternalRefund(ctx, p.ID(), line.Amount)
		if terr != nil {
			return rf, false, terr
		}
		if twin != "" {
			b.report(refundUnsettled, object, p.ID(), "it may be refund %s, of the same amount, that no bill has yet; the bill is read again", twin)
			return rf, false, nil
		}
		pr = provider.Refund{ProviderID: cmp.Or(line.ProviderID, line.TradeID), Status: provider.RefundSucceeded, Amount: line.Amount}
	case pr.Status == provider.RefundFailed && line.Status == provider.RefundSucceeded:
		b.report("status_mismatch", object, p.ID(), "the bill says it was refunded, %s that the refund was closed", b.from)
		return rf, false, nil
	case pr.Status == provider.RefundFailed:
		// It came to nothing, and there is nothing to record.
		b.r.Matched++
		return rf, false, nil
	case pr.Amount != line.Amount:
		b.report("amount_mismatch", object, p.ID(), "%s refunded %d fen, the bill says %d", b.from, pr.Amount, line.Amount)
		return rf, false, nil
	}
	rf, err = s.recordExternal(ctx, p, line.RequestID, pr.ProviderID, pr.Amount, pr.Status == provider.RefundSucceeded)
	if errors.Is(err, domain.ErrNotRefundable) {
		b.report("refund_exceeds_payment", object, p.ID(), "a refund of %d fen made in the console is more than is left of the payment; it is not recorded", line.Amount)
		return rf, false, nil
	}
	if err != nil {
		return rf, false, err
	}
	b.r.Posted++
	return rf, true, nil
}
