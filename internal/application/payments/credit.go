package payments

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
	return creditAccount(c, customer, currency)
}

// creditAccount returns the customer and the currency of the credit a
// call is about.
func creditAccount(c Caller, customer, currency string) (string, string, error) {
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
	return s.cmd.grant.Handle(ctx, Grant{Caller: c, GrantRequest: r})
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
	return s.cmd.spend.Handle(ctx, Spend{Caller: c, SpendRequest: r})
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

// SettleSpend takes amount of a held spend, or releases it when that is 0.
func (s *Service) SettleSpend(ctx context.Context, c Caller, id string, amount int64) (domain.Spend, error) {
	if amount == 0 {
		return s.ReleaseSpend(ctx, c, id)
	}
	return s.CaptureSpend(ctx, c, id, amount)
}

// CaptureSpend takes all or part of a held spend, all of it when amount
// is 0.
func (s *Service) CaptureSpend(ctx context.Context, c Caller, id string, amount int64) (domain.Spend, error) {
	return s.cmd.captureSpend.Handle(ctx, CaptureSpend{Caller: c, Spend: id, Amount: amount})
}

// ReleaseSpend returns a held spend.
func (s *Service) ReleaseSpend(ctx context.Context, c Caller, id string) (domain.Spend, error) {
	return s.cmd.releaseSpend.Handle(ctx, ReleaseSpend{Caller: c, Spend: id})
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
