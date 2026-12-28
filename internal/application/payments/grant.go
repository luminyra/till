package payments

import (
	"context"
	"errors"
	"time"

	"github.com/luminyra/book"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/wake"
)

// Grant adds credit nobody paid till for, once per idempotency key. Only
// the app's backend grants.
type Grant struct {
	Caller
	GrantRequest
	// audit is recorded with the grant, for one an operator makes.
	audit *audit
}

// Validate checks the request but for its expiry, which the handler checks
// against till's clock.
func (g Grant) Validate() error {
	if _, _, err := creditAccount(g.Caller, g.Customer, g.Currency); err != nil {
		return err
	}
	switch {
	case g.Amount <= 0:
		return domain.Fail(domain.ErrInvalid, "amount must be positive.", "grant of %d", g.Amount)
	case !domain.ValidKey(g.Key):
		return domain.Fail(domain.ErrInvalid, "idempotency_key is required: 1 to 128 letters, digits and ._:@/+=-", "grant key %q", g.Key)
	case len(g.Reason) > 500:
		return domain.Fail(domain.ErrInvalid, "reason must be at most 500 bytes.", "grant reason")
	}
	return nil
}

type grant struct{ s *Service }

func (h grant) Handle(ctx context.Context, in Grant) (Balance, error) {
	s, c, r := h.s, in.Caller, in.GrantRequest
	customer, currency, err := creditAccount(c, r.Customer, r.Currency)
	if err != nil {
		return Balance{}, err
	}
	now := s.now()
	switch {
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
	err = s.store.Tx(ctx, func(ctx context.Context) error {
		if err := s.store.LockSubscriber(ctx, c.App, customer); err != nil {
			return err
		}
		_, err := s.ledger.Transfer(ctx, transfer)
		if err != nil && !errors.Is(err, book.ErrNotFound) {
			return err
		}
		news := err != nil
		if news {
			// One made before is returned as it was.
			if err := s.notClosed(ctx, c.App, customer); err != nil {
				return err
			}
		}
		if err := s.addLot(ctx, account.ID, transfer, kind, r.Amount, expires); err != nil {
			return err
		}
		_, err = s.ledger.Post(ctx, book.Transfer{ID: transfer, Debit: domain.Account(from, currency),
			Credit: account.ID, Amount: r.Amount, Code: domain.CodeGrant, Metadata: meta})
		// An operator's grant made before under the key is recorded once.
		if err != nil || in.audit == nil || !news {
			return err
		}
		return s.record(ctx, in.audit, wake.Success, nil)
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
