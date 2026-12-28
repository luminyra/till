package payments

import (
	"context"
	"errors"
	"time"

	"github.com/luminyra/book"
	"github.com/luminyra/till/internal/domain"
)

// Spend takes a customer's credit, or holds it, once per spend ID. Only
// the app's backend spends.
type Spend struct {
	Caller
	SpendRequest
}

// Validate checks the request.
func (sp Spend) Validate() error {
	if _, _, err := creditAccount(sp.Caller, sp.Customer, sp.Currency); err != nil {
		return err
	}
	switch {
	case !domain.ValidKey(sp.ID):
		return domain.Fail(domain.ErrInvalid, "id is required: 1 to 128 letters, digits and ._:@/+=-", "spend %q", sp.ID)
	case sp.Amount <= 0:
		return domain.Fail(domain.ErrInvalid, "amount must be positive.", "spend of %d", sp.Amount)
	case sp.HoldTimeout < 0 || sp.HoldTimeout > 30*24*time.Hour || sp.HoldTimeout != 0 && !sp.Hold:
		return domain.Fail(domain.ErrInvalid, "hold_timeout is up to 30 days, for a hold.", "hold timeout %s", sp.HoldTimeout)
	case len(sp.Description) > 500:
		return domain.Fail(domain.ErrInvalid, "description must be at most 500 bytes.", "spend description")
	}
	return nil
}

type spend struct{ s *Service }

func (h spend) Handle(ctx context.Context, in Spend) (domain.Spend, error) {
	s, c, r := h.s, in.Caller, in.SpendRequest
	customer, currency, err := creditAccount(c, r.Customer, r.Currency)
	if err != nil {
		return domain.Spend{}, err
	}
	if err := s.openCurrency(ctx, currency); err != nil {
		return domain.Spend{}, err
	}
	account, err := s.ledger.Open(ctx, domain.CreditAccount(c.App, customer, currency))
	if err != nil {
		return domain.Spend{}, err
	}
	t := book.Transfer{ID: domain.SpendTransfer(c.App, r.ID), Debit: account.ID, Credit: domain.Account("usage", currency),
		Amount: r.Amount, Hold: r.Hold, Code: domain.CodeSpend, Metadata: map[string]string{"customer": customer}}
	if r.Description != "" {
		t.Metadata["description"] = r.Description
	}
	if r.Hold {
		t.Timeout = r.HoldTimeout
		if t.Timeout == 0 {
			t.Timeout = s.cfg.HoldTimeout
		}
	}
	var out []book.Transfer
	err = s.store.Tx(ctx, func(ctx context.Context) error {
		lots, err := s.lockLots(ctx, account.ID)
		if err != nil {
			return err
		}
		if _, err := s.ledger.Transfer(ctx, t.ID); errors.Is(err, book.ErrNotFound) {
			if err := s.notClosed(ctx, c.App, customer); err != nil {
				return err
			}
			hold := ""
			if r.Hold {
				hold = t.ID
			}
			if err := s.takeLots(ctx, account.ID, lots, r.Amount, hold); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		// A spend recorded under the ID is returned, or conflicts.
		out, err = s.ledger.Post(ctx, t)
		return err
	})
	switch {
	case errors.Is(err, book.ErrInsufficientFunds):
		return domain.Spend{}, domain.Fail(domain.ErrInsufficientCredit, "", "spend %s of %d %s", r.ID, r.Amount, currency)
	case errors.Is(err, book.ErrConflict):
		return domain.Spend{}, domain.Fail(domain.ErrConflict, "", "spend %s", r.ID)
	case err != nil:
		return domain.Spend{}, err
	}
	s.pushBalance(ctx, c.App, customer, currency, t.ID)
	return domain.SpendOf(c.App, r.ID, out[0]), nil
}
