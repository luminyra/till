package payments

import (
	"context"

	"github.com/luminyra/book"
	"github.com/luminyra/till/internal/domain"
)

// CaptureSpend takes all or part of a held spend, all of it when Amount
// is zero. Only the app's backend captures.
type CaptureSpend struct {
	Caller
	Spend  string
	Amount int64
}

type captureSpend struct{ s *Service }

func (h captureSpend) Handle(ctx context.Context, in CaptureSpend) (domain.Spend, error) {
	s, c, id := h.s, in.Caller, in.Spend
	if in.Amount < 0 {
		return domain.Spend{}, domain.Fail(domain.ErrInvalid, "amount must not be negative.", "amount %d", in.Amount)
	}
	sp, err := s.GetSpend(ctx, c, id)
	if err != nil {
		return domain.Spend{}, err
	}
	capture := "spend-capture:" + c.App + ":" + id
	account := domain.CreditAccount(c.App, sp.Customer, sp.Currency).ID
	err = s.store.Tx(ctx, func(ctx context.Context) error {
		if err := s.store.LockCredit(ctx, account); err != nil {
			return err
		}
		if _, err := s.ledger.Capture(ctx, book.Capture{ID: capture, HoldID: domain.SpendTransfer(c.App, id), Amount: in.Amount}); err != nil {
			return err
		}
		return s.settleHolds(ctx, account)
	})
	if err := spendError(id, err); err != nil {
		return domain.Spend{}, err
	}
	s.pushBalance(ctx, c.App, sp.Customer, sp.Currency, capture)
	return s.GetSpend(ctx, c, id)
}
