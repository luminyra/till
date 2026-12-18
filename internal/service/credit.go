package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/luminyra/book"
	"github.com/luminyra/till/internal/domain"
)

// Balance is a customer's prepaid credit in a currency.
type Balance struct {
	Customer, Currency       string
	Balance, Available, Held int64
	// Split divides what is available into granted and purchased credit,
	// and says what expires first.
	domain.CreditSplit
}

// Entry is one change of a customer's credit.
type Entry struct {
	Seq       int64
	Kind      string
	Amount    int64
	Balance   int64
	Reference string
	// Description is the spend's description, the grant's reason or the
	// pack's name.
	Description string
	CreatedAt   time.Time
}

func (s *Service) creditAccount(c Caller, customer, currency string) (string, string, error) {
	customer, err := c.customer(customer)
	if err != nil {
		return "", "", err
	}
	currency = strings.ToUpper(currency)
	if !domain.ValidCurrency(currency) {
		return "", "", domain.Fail(domain.ErrInvalid, "currency must be an ISO 4217 code such as USD.", "currency %q", currency)
	}
	return customer, currency, nil
}

// Balance returns a customer's credit. A customer who never had any has
// none.
func (s *Service) Balance(ctx context.Context, c Caller, customer, currency string) (Balance, error) {
	customer, currency, err := s.creditAccount(c, customer, currency)
	if err != nil {
		return Balance{}, err
	}
	id := domain.CreditAccount(c.App, customer, currency).ID
	a, err := s.ledger.Account(ctx, id)
	if errors.Is(err, book.ErrNotFound) {
		return Balance{Customer: customer, Currency: currency}, nil
	}
	if err != nil {
		return Balance{}, err
	}
	lots, err := s.store.Lots(ctx, id, false)
	if err != nil {
		return Balance{}, err
	}
	return Balance{Customer: customer, Currency: currency, Balance: a.Balance(), Available: a.Available(), Held: a.Held(),
		CreditSplit: domain.Split(lots)}, nil
}

// Entries returns the changes of a customer's credit, newest first, before
// the entry with Seq before, when it is positive.
func (s *Service) Entries(ctx context.Context, c Caller, customer, currency string, before int64, limit int) ([]Entry, error) {
	customer, currency, err := s.creditAccount(c, customer, currency)
	if err != nil {
		return nil, err
	}
	entries, err := s.ledger.Entries(ctx, domain.CreditAccount(c.App, customer, currency).ID, book.Page{After: before, Limit: limit, Newest: true})
	if errors.Is(err, book.ErrNotFound) {
		return []Entry{}, nil
	}
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(entries))
	for i, e := range entries {
		ids[i] = e.Transfer
	}
	notes, err := s.store.TransferNotes(ctx, TransfersTable, ids)
	if err != nil {
		return nil, err
	}
	out := make([]Entry, len(entries))
	for i, e := range entries {
		out[i] = entryOf(c.App, e)
		out[i].Description = notes[e.Transfer]
	}
	return out, nil
}

// entryOf returns an entry of an app's customer's credit account.
func entryOf(app string, e book.Entry) Entry {
	// payment:<id>, pack:<payment>, refund:<id>, refund-credit:<id>,
	// grant:<app>:<key>, spend:<app>:<id>, spend-capture:<app>:<id> and
	// expiry:<lot>:<n>, whose lot is grant:<app>:<key>, payment:<id> or
	// pack:<id>.
	_, ref, _ := strings.Cut(e.Transfer, ":")
	if e.Code == domain.CodeExpiry {
		lot := ref[:strings.LastIndexByte(ref, ':')]
		_, ref, _ = strings.Cut(lot, ":")
		if strings.HasPrefix(lot, "grant:") {
			ref = strings.TrimPrefix(ref, app+":")
		}
	}
	if e.Code == domain.CodeGrant || e.Code == domain.CodeSpend {
		ref = strings.TrimPrefix(ref, app+":")
	}
	return Entry{Seq: e.Seq, Kind: e.Code, Amount: e.Change(book.Credit), Balance: e.Balance, Reference: ref, CreatedAt: e.CreatedAt}
}

// GrantRequest asks to add credit nobody paid till for.
type GrantRequest struct {
	Customer, Currency string
	Amount             int64
	Key, Reason        string
	// ExpiresAt, when set, is when what is left of the grant expires.
	ExpiresAt time.Time
	// Purchased marks credit bought outside till, such as an opening
	// balance: used after granted credit, never expiring, and posted from
	// opening instead of promotions.
	Purchased bool
}

// maxExpiry bounds how far ahead a grant may expire.
const maxExpiry = 10 * 366 * 24 * time.Hour

// Grant adds credit nobody paid for, once per idempotency key.
func (s *Service) Grant(ctx context.Context, c Caller, r GrantRequest) (Balance, error) {
	if err := c.backendOnly("grant credit"); err != nil {
		return Balance{}, err
	}
	customer, currency, err := s.creditAccount(c, r.Customer, r.Currency)
	if err != nil {
		return Balance{}, err
	}
	now := s.now()
	switch {
	case r.Amount <= 0:
		return Balance{}, domain.Fail(domain.ErrInvalid, "amount must be positive.", "grant of %d", r.Amount)
	case !domain.ValidKey(r.Key):
		return Balance{}, domain.Fail(domain.ErrInvalid, "idempotency_key is required: 1 to 128 letters, digits and ._:@/+=-", "grant key %q", r.Key)
	case len(r.Reason) > 500:
		return Balance{}, domain.Fail(domain.ErrInvalid, "reason must be at most 500 bytes.", "grant reason")
	case !r.ExpiresAt.IsZero() && (!r.ExpiresAt.After(now) || r.ExpiresAt.Sub(now) > maxExpiry):
		return Balance{}, domain.Fail(domain.ErrInvalid, "expire_time must be in the future, within ten years.", "grant expiring %s", r.ExpiresAt)
	case !r.ExpiresAt.IsZero() && r.Purchased:
		return Balance{}, domain.Fail(domain.ErrInvalid, "Purchased credit does not expire.", "purchased grant expiring %s", r.ExpiresAt)
	}
	if err := s.openCurrency(ctx, currency); err != nil {
		return Balance{}, err
	}
	account, err := s.ledger.Open(ctx, domain.CreditAccount(c.App, customer, currency))
	if err != nil {
		return Balance{}, err
	}
	meta := map[string]string{"customer": customer}
	if r.Reason != "" {
		meta["reason"] = r.Reason
	}
	from, kind := "promotions", domain.LotGranted
	if r.Purchased {
		from, kind = "opening", domain.LotPurchased
		meta["purchased"] = "true"
	}
	expires := r.ExpiresAt.UTC().Truncate(time.Second)
	if !expires.IsZero() {
		meta["expires"] = expires.Format(time.RFC3339)
	}
	transfer := "grant:" + c.App + ":" + r.Key
	err = s.db.Tx(ctx, func(ctx context.Context) error {
		if err := s.addLot(ctx, account.ID, transfer, kind, r.Amount, expires); err != nil {
			return err
		}
		_, err := s.ledger.Post(ctx, book.Transfer{ID: transfer, Debit: domain.Account(from, currency),
			Credit: account.ID, Amount: r.Amount, Code: domain.CodeGrant, Metadata: meta})
		return err
	})
	if errors.Is(err, book.ErrConflict) {
		return Balance{}, domain.Fail(domain.ErrConflict, "", "grant %s", r.Key)
	}
	if err != nil {
		return Balance{}, err
	}
	s.pushBalance(ctx, c.App, customer, currency, transfer)
	return s.Balance(ctx, c, customer, currency)
}

// SpendRequest asks to take a customer's credit.
type SpendRequest struct {
	ID, Customer, Currency string
	Amount                 int64
	Hold                   bool
	HoldTimeout            time.Duration
	Description            string
}

// Spend takes credit, or holds it, once per spend ID.
func (s *Service) Spend(ctx context.Context, c Caller, r SpendRequest) (domain.Spend, error) {
	if err := c.backendOnly("spend credit"); err != nil {
		return domain.Spend{}, err
	}
	customer, currency, err := s.creditAccount(c, r.Customer, r.Currency)
	if err != nil {
		return domain.Spend{}, err
	}
	switch {
	case !domain.ValidKey(r.ID):
		return domain.Spend{}, domain.Fail(domain.ErrInvalid, "id is required: 1 to 128 letters, digits and ._:@/+=-", "spend %q", r.ID)
	case r.Amount <= 0:
		return domain.Spend{}, domain.Fail(domain.ErrInvalid, "amount must be positive.", "spend of %d", r.Amount)
	case r.HoldTimeout < 0 || r.HoldTimeout > 30*24*time.Hour || r.HoldTimeout != 0 && !r.Hold:
		return domain.Spend{}, domain.Fail(domain.ErrInvalid, "hold_timeout is up to 30 days, for a hold.", "hold timeout %s", r.HoldTimeout)
	case len(r.Description) > 500:
		return domain.Spend{}, domain.Fail(domain.ErrInvalid, "description must be at most 500 bytes.", "spend description")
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
	err = s.db.Tx(ctx, func(ctx context.Context) error {
		lots, err := s.lockLots(ctx, account.ID)
		if err != nil {
			return err
		}
		if _, err := s.ledger.Transfer(ctx, t.ID); errors.Is(err, book.ErrNotFound) {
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

// GetSpend returns a spend of the caller's app.
func (s *Service) GetSpend(ctx context.Context, c Caller, id string) (domain.Spend, error) {
	if err := c.backendOnly("read spends"); err != nil {
		return domain.Spend{}, err
	}
	t, err := s.ledger.Transfer(ctx, domain.SpendTransfer(c.App, id))
	if errors.Is(err, book.ErrNotFound) {
		return domain.Spend{}, domain.Fail(domain.ErrNotFound, "", "spend %s", id)
	}
	if err != nil {
		return domain.Spend{}, err
	}
	return domain.SpendOf(c.App, id, t), nil
}

// CaptureSpend takes all or part of a held spend.
func (s *Service) CaptureSpend(ctx context.Context, c Caller, id string, amount int64) (domain.Spend, error) {
	sp, err := s.GetSpend(ctx, c, id)
	if err != nil {
		return domain.Spend{}, err
	}
	capture := "spend-capture:" + c.App + ":" + id
	account := domain.CreditAccount(c.App, sp.Customer, sp.Currency).ID
	err = s.db.Tx(ctx, func(ctx context.Context) error {
		if err := s.store.LockCredit(ctx, account); err != nil {
			return err
		}
		if _, err := s.ledger.Capture(ctx, book.Capture{ID: capture, HoldID: domain.SpendTransfer(c.App, id), Amount: amount}); err != nil {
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

// ReleaseSpend returns a held spend.
func (s *Service) ReleaseSpend(ctx context.Context, c Caller, id string) (domain.Spend, error) {
	sp, err := s.GetSpend(ctx, c, id)
	if err != nil {
		return domain.Spend{}, err
	}
	account := domain.CreditAccount(c.App, sp.Customer, sp.Currency).ID
	err = s.db.Tx(ctx, func(ctx context.Context) error {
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

func spendError(id string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, book.ErrHoldClosed):
		return domain.Fail(domain.ErrSpendClosed, "", "spend %s: %v", id, err)
	case errors.Is(err, book.ErrConflict):
		return domain.Fail(domain.ErrConflict, "", "spend %s: %v", id, err)
	case errors.Is(err, book.ErrInvalid):
		return domain.Fail(domain.ErrInvalid, "The amount is more than the spend held, or the spend was not a hold.", "spend %s: %v", id, err)
	}
	return err
}

// TransfersTable is the ledger's table of transfers, as 0001_init.sql
// creates it.
const TransfersTable = "book_transfers"

// ExpireHolds releases held spends whose timeout passed, gives their
// credit back to its lots and tells their customers' devices.
func (s *Service) ExpireHolds(ctx context.Context) (int, error) {
	accounts, err := s.store.ExpiringCredit(ctx, TransfersTable, s.now(), 1000)
	if err != nil {
		s.log.WarnContext(ctx, "holds about to expire not read", "error", err)
	}
	n, err := s.ledger.Expire(ctx, 0)
	for _, a := range accounts {
		if rerr := s.refreshLots(ctx, a); rerr != nil {
			// The next change of the account, or the next run, settles them.
			s.log.WarnContext(ctx, "lots of expired holds not settled", "account", a, "error", rerr)
		}
		if app, customer, currency, ok := creditOwner(a); ok {
			s.pushBalance(ctx, app, customer, currency, "")
		}
	}
	return n, err
}
