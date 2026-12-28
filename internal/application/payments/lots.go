package payments

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/luminyra/book"
	"github.com/luminyra/till/internal/domain"
)

// A customer's credit is kept in lots, one per top-up, pack or grant, in
// till's tables next to the ledger. What is left of the lots of an account
// adds up to what is available of it: spends and holds take from the lots
// in the order of domain.CompareLots, releases give back to them, and what
// is left of a lot when it expires is posted to expired:<CUR>. The ledger
// stays the truth of the balance and refuses an overdraft; the lots say
// which credit is used and when it goes.
//
// Every change of an account's lots runs in a transaction that first takes
// LockCredit on the account, then settles the holds that the ledger closed
// meanwhile and the lots that expired, and only then touches the ledger.

// lockLots locks an account's lots, in the transaction of ctx, brings them
// up to date and returns them in the order credit is taken from them.
func (s *Service) lockLots(ctx context.Context, account string) ([]domain.Lot, error) {
	if err := s.store.LockCredit(ctx, account); err != nil {
		return nil, err
	}
	if err := s.settleHolds(ctx, account); err != nil {
		return nil, err
	}
	lots, err := s.store.Lots(ctx, account, true)
	if err != nil {
		return nil, err
	}
	now := s.now()
	kept := lots[:0]
	for _, l := range lots {
		if l.Due(now) {
			if err := s.expireLot(ctx, l); err != nil {
				return nil, err
			}
			continue
		}
		kept = append(kept, l)
	}
	slices.SortFunc(kept, domain.CompareLots)
	return kept, nil
}

// settleHolds gives back to the lots what the holds of an account that the
// ledger closed did not take: all of a released or expired hold, and what a
// capture left of a captured one, from the lots taken last.
func (s *Service) settleHolds(ctx context.Context, account string) error {
	holds, err := s.store.ClosedHolds(ctx, TransfersTable, account)
	if err != nil {
		return err
	}
	for _, h := range holds {
		kept := h.Captured
		for _, t := range h.Takes {
			used := min(kept, t.Amount)
			kept -= used
			if back := t.Amount - used; back > 0 {
				if err := s.store.GiveBack(ctx, t.Lot, back); err != nil {
					return err
				}
			}
		}
		if err := s.store.DeleteHolds(ctx, h.Transfer); err != nil {
			return err
		}
	}
	return nil
}

// expireLot posts what is left of a lot that expired.
func (s *Service) expireLot(ctx context.Context, l domain.Lot) error {
	app, customer, currency, ok := creditOwner(l.Account)
	if !ok {
		return errors.New("till: lot of an account that is not credit: " + l.Account)
	}
	id := "expiry:" + l.ID + ":" + strconv.FormatInt(l.Expired, 10)
	_, err := s.ledger.Post(ctx, book.Transfer{ID: id, Debit: l.Account, Credit: domain.Account("expired", currency),
		Amount: l.Remaining, Code: domain.CodeExpiry,
		Metadata: map[string]string{"customer": customer, "lot": l.ID, "description": "expired"}})
	if err != nil {
		return err
	}
	l.Expired += l.Remaining
	l.Remaining = 0
	if err := s.store.UpdateLot(ctx, l); err != nil {
		return err
	}
	s.pushBalance(ctx, app, customer, currency, id)
	return nil
}

// addLot records a lot of credit that the transfer named credited.
func (s *Service) addLot(ctx context.Context, account, transfer string, kind domain.LotKind, amount int64, expires time.Time) error {
	if err := s.store.LockCredit(ctx, account); err != nil {
		return err
	}
	return s.store.InsertLot(ctx, domain.Lot{ID: transfer, Account: account, Kind: kind, Amount: amount,
		ExpiresAt: expires, CreatedAt: s.now()})
}

// takeLots takes amount from the locked lots and writes them, and records
// the takes of a hold. It fails with ErrInsufficientCredit when the lots
// have less.
func (s *Service) takeLots(ctx context.Context, account string, lots []domain.Lot, amount int64, hold string) error {
	takes, short := domain.Allocate(lots, amount)
	if short > 0 {
		return book.ErrInsufficientFunds
	}
	for _, t := range takes {
		i := slices.IndexFunc(lots, func(l domain.Lot) bool { return l.ID == t.Lot })
		if err := s.store.UpdateLot(ctx, lots[i]); err != nil {
			return err
		}
	}
	if hold == "" {
		return nil
	}
	return s.store.InsertHolds(ctx, hold, account, takes)
}

// ExpireCredit posts the credit of lots that expired, and settles the holds
// that the ledger closed on their accounts. It returns how many accounts it
// brought up to date.
func (s *Service) ExpireCredit(ctx context.Context) (int, error) {
	accounts, err := s.store.LotsDue(ctx, s.now(), 1000)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, a := range accounts {
		if err := s.refreshLots(ctx, a); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// refreshLots brings the lots of an account up to date in a transaction of
// their own.
func (s *Service) refreshLots(ctx context.Context, account string) error {
	return s.store.Tx(ctx, func(ctx context.Context) error {
		_, err := s.lockLots(ctx, account)
		return err
	})
}
