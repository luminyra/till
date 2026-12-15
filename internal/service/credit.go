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
}

// Entry is one change of a customer's credit.
type Entry struct {
	Seq       int64
	Kind      string
	Amount    int64
	Balance   int64
	Reference string
	CreatedAt time.Time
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
	a, err := s.ledger.Account(ctx, domain.CreditAccount(c.App, customer, currency).ID)
	if errors.Is(err, book.ErrNotFound) {
		return Balance{Customer: customer, Currency: currency}, nil
	}
	if err != nil {
		return Balance{}, err
	}
	return Balance{Customer: customer, Currency: currency, Balance: a.Balance(), Available: a.Available(), Held: a.Held()}, nil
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
	out := make([]Entry, len(entries))
	for i, e := range entries {
		// payment:<id>, refund:<id>, grant:<app>:<key>, spend:<app>:<id>
		// and spend-capture:<app>:<id>.
		_, ref, _ := strings.Cut(e.Transfer, ":")
		if e.Code == domain.CodeGrant || e.Code == domain.CodeSpend {
			ref = strings.TrimPrefix(ref, c.App+":")
		}
		out[i] = Entry{Seq: e.Seq, Kind: e.Code, Amount: e.Change(book.Credit), Balance: e.Balance, Reference: ref, CreatedAt: e.CreatedAt}
	}
	return out, nil
}

// Grant adds credit nobody paid for, once per idempotency key.
func (s *Service) Grant(ctx context.Context, c Caller, customer, currency string, amount int64, key, reason string) (Balance, error) {
	if err := c.backendOnly("grant credit"); err != nil {
		return Balance{}, err
	}
	customer, currency, err := s.creditAccount(c, customer, currency)
	if err != nil {
		return Balance{}, err
	}
	switch {
	case amount <= 0:
		return Balance{}, domain.Fail(domain.ErrInvalid, "amount must be positive.", "grant of %d", amount)
	case !domain.ValidKey(key):
		return Balance{}, domain.Fail(domain.ErrInvalid, "idempotency_key is required: 1 to 128 letters, digits and ._:@/+=-", "grant key %q", key)
	case len(reason) > 500:
		return Balance{}, domain.Fail(domain.ErrInvalid, "reason must be at most 500 bytes.", "grant reason")
	}
	if err := s.openCurrency(ctx, currency); err != nil {
		return Balance{}, err
	}
	account, err := s.ledger.Open(ctx, domain.CreditAccount(c.App, customer, currency))
	if err != nil {
		return Balance{}, err
	}
	meta := map[string]string{"customer": customer}
	if reason != "" {
		meta["reason"] = reason
	}
	_, err = s.ledger.Post(ctx, book.Transfer{ID: "grant:" + c.App + ":" + key, Debit: domain.Account("promotions", currency),
		Credit: account.ID, Amount: amount, Code: domain.CodeGrant, Metadata: meta})
	if errors.Is(err, book.ErrConflict) {
		return Balance{}, domain.Fail(domain.ErrConflict, "", "grant %s", key)
	}
	if err != nil {
		return Balance{}, err
	}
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
	out, err := s.ledger.Post(ctx, t)
	switch {
	case errors.Is(err, book.ErrInsufficientFunds):
		return domain.Spend{}, domain.Fail(domain.ErrInsufficientCredit, "", "spend %s of %d %s", r.ID, r.Amount, currency)
	case errors.Is(err, book.ErrConflict):
		return domain.Spend{}, domain.Fail(domain.ErrConflict, "", "spend %s", r.ID)
	case err != nil:
		return domain.Spend{}, err
	}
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
	if _, err := s.GetSpend(ctx, c, id); err != nil {
		return domain.Spend{}, err
	}
	_, err := s.ledger.Capture(ctx, book.Capture{ID: "spend-capture:" + c.App + ":" + id, HoldID: domain.SpendTransfer(c.App, id), Amount: amount})
	if err := spendError(id, err); err != nil {
		return domain.Spend{}, err
	}
	return s.GetSpend(ctx, c, id)
}

// ReleaseSpend returns a held spend.
func (s *Service) ReleaseSpend(ctx context.Context, c Caller, id string) (domain.Spend, error) {
	if _, err := s.GetSpend(ctx, c, id); err != nil {
		return domain.Spend{}, err
	}
	if _, err := s.ledger.Release(ctx, domain.SpendTransfer(c.App, id)); spendError(id, err) != nil {
		return domain.Spend{}, spendError(id, err)
	}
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

// ExpireHolds releases held spends whose timeout passed.
func (s *Service) ExpireHolds(ctx context.Context) (int, error) { return s.ledger.Expire(ctx, 0) }
