package service

import (
	"cmp"
	"context"
	"errors"

	"github.com/luminyra/book"
	"github.com/luminyra/cask"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/wake"
)

// RequestRefund records a refund of a payment that succeeded, of what is
// left to refund when Amount is zero, before its provider is asked for it.
// A top-up's refund holds the credit it takes back until the provider
// returns the money, and is refused when the customer has spent it. A
// refund of the app under the same idempotency key fails with
// cask.ErrConflict.
type RequestRefund struct {
	RefundRequest
	audit *audit
}

type requestRefund struct{ s *Service }

func (h requestRefund) Handle(ctx context.Context, in RequestRefund) (domain.Refund, error) {
	s, r := h.s, in.RefundRequest
	p, err := s.store.Payment(ctx, r.PaymentID, true)
	if err != nil {
		return domain.Refund{}, err
	}
	refunds, err := s.store.Refunds(ctx, p.ID())
	if err != nil {
		return domain.Refund{}, err
	}
	// A concurrent request may have used up the refundable amount while
	// we waited for the payment lock. Check its key before holding credit.
	for _, existing := range refunds {
		if existing.IdempotencyKey == r.IdempotencyKey {
			return domain.Refund{}, cask.ErrConflict
		}
	}
	pending, taken := refundCredits(refunds, "")
	left := p.Refundable(pending)
	amount := cmp.Or(r.Amount, left)
	if amount <= 0 || amount > left {
		return domain.Refund{}, domain.Fail(domain.ErrNotRefundable, "", "refund of %d from %s, %d left", amount, p.ID(), left)
	}
	now := s.now()
	rf := domain.Refund{ID: domain.NewID("re"), App: p.App, PaymentID: p.ID(), Amount: amount, Currency: p.Currency,
		Status: domain.RefundPending, Reason: r.Reason, IdempotencyKey: r.IdempotencyKey, CreatedAt: now, UpdatedAt: now}
	if p.Purpose == domain.TopUp {
		// Hold the credit until the provider returns the money.
		credit, currency, to := amount, p.Currency, domain.BalanceAccount(p.Provider, p.Currency)
		if p.Pack != "" {
			credit, currency, to = domain.RefundCredit(p, amount, pending, taken), p.CreditCurrency, domain.Account("packs", p.CreditCurrency)
			rf.Credit = credit
		}
		if credit > 0 {
			err := s.holdRefundCredit(ctx, p, rf.ID, credit, currency, to)
			if errors.Is(err, book.ErrInsufficientFunds) {
				return domain.Refund{}, domain.Fail(domain.ErrInsufficientCredit, "The customer has spent the credit this top-up bought.", "refund of top-up %s: %v", p.ID(), err)
			}
			if err != nil {
				return domain.Refund{}, err
			}
			s.pushBalance(ctx, p.App, p.Customer, currency, "")
		}
	}
	if err := s.store.InsertRefund(ctx, rf); err != nil {
		return domain.Refund{}, err
	}
	if err := s.record(ctx, in.audit, wake.Success, map[string]any{"refund": rf.ID}); err != nil {
		return domain.Refund{}, err
	}
	return rf, nil
}
