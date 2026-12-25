package service

import (
	"context"
	"fmt"
	"time"

	"github.com/luminyra/till/internal/appstore"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/store"
)

// ApplyAppStoreRevocation brings the refunds of a payment of the App Store
// to what its transaction, as Apple's API has it, says was given back, and
// reports whether that was news.
type ApplyAppStoreRevocation struct {
	Payment     string
	Transaction appstore.Transaction
}

type applyAppStoreRevocation struct{ s *Service }

func (h applyAppStoreRevocation) Handle(ctx context.Context, in ApplyAppStoreRevocation) (bool, error) {
	p, err := h.s.store.Payment(ctx, in.Payment, true)
	if err != nil {
		return false, err
	}
	return h.s.applyRevocation(ctx, &p, in.Transaction)
}

// reconcileAppStore reads back the transactions of the App Store's payments
// recorded in [start, end): a refund that no notification told of is
// recorded, and a payment that Apple tells otherwise of is reported.
func (s *Service) reconcileAppStore(ctx context.Context, start, end time.Time, r *store.Reconciliation) error {
	if s.use(ctx).AppStore == nil {
		return nil
	}
	payments, err := s.store.PaymentsCreated(ctx, domain.AppStore, start, end)
	if err != nil {
		return err
	}
	for _, p := range payments {
		app, err := s.appStoreApp(ctx, p.App)
		if err != nil {
			// The app sells there no more: nothing to ask with.
			continue
		}
		r.Transactions++
		report := func(kind, format string, args ...any) {
			r.Problems = append(r.Problems, store.Problem{Kind: kind, Object: p.ProviderTrade, Payment: p.ID(), Detail: fmt.Sprintf(format, args...)})
		}
		t, err := s.use(ctx).AppStore.Transaction(ctx, app.BundleID, p.ProviderTrade)
		if appstore.IsNotFound(err) {
			report("status_mismatch", "the payment succeeded, but the App Store does not know the transaction")
			continue
		}
		if err != nil {
			return fmt.Errorf("payment %s: %w", p.ID(), err)
		}
		if amount, err := appstore.Minor(t.Price, t.Currency); err != nil || t.Priced && (amount != p.Amount || t.Currency != p.Currency) {
			report("amount_mismatch", "the App Store charged %d thousandths of %s, the payment is of %d %s", t.Price, t.Currency, p.Amount, p.Currency)
			continue
		}
		if err := s.openCurrency(ctx, p.Currency); err != nil {
			return err
		}
		changed, err := s.cmd.revokeAppStore.Handle(ctx, ApplyAppStoreRevocation{Payment: p.ID(), Transaction: t})
		if err != nil {
			return fmt.Errorf("payment %s: %w", p.ID(), err)
		}
		if changed {
			r.Posted++
		}
		r.Matched++
	}
	return nil
}
