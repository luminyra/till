package payments

import (
	"context"

	"github.com/luminyra/till/internal/domain"
)

// ReleaseSpend gives a held spend back to the customer. Only the app's
// backend releases.
type ReleaseSpend struct {
	Caller
	Spend string
}

type releaseSpend struct{ s *Service }

func (h releaseSpend) Handle(ctx context.Context, in ReleaseSpend) (domain.Spend, error) {
	s, c, id := h.s, in.Caller, in.Spend
	sp, err := s.GetSpend(ctx, c, id)
	if err != nil {
		return domain.Spend{}, err
	}
	account := domain.CreditAccount(c.App, sp.Customer, sp.Currency).ID
	err = s.store.Tx(ctx, func(ctx context.Context) error {
		if err := s.store.LockCredit(ctx, account); err != nil {
			return err
		}
		if _, err := s.ledger.Release(ctx, domain.SpendTransfer(c.App, id)); err != nil {
			return err
		}
		_, err := s.lockLots(ctx, account)
		return err
	})
	if err := spendError(id, err); err != nil {
		return domain.Spend{}, err
	}
	s.pushBalance(ctx, c.App, sp.Customer, sp.Currency, "")
	return s.GetSpend(ctx, c, id)
}
