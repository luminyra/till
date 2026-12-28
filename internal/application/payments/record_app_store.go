package payments

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/luminyra/book"
	"github.com/luminyra/till/internal/application/payments/appstore"
	"github.com/luminyra/till/internal/domain"
)

// RecordAppStorePurchase records the transaction of a consumable, as the App
// Store's API has it, as the payment of a pack of Customer's, once: it posts
// the payment and credits the pack for each one bought. A transaction
// recorded before keeps its customer and its credit; what Apple gave back of
// it since is recorded as a refund, and a refund that Apple reversed is
// taken back.
type RecordAppStorePurchase struct {
	App string
	// Customer is whom the transaction's token names; empty without one.
	Customer    string
	Transaction appstore.Transaction
	Purchase    domain.AppStorePurchase
	// Pack is what the product sells; nil for one the app has no pack of.
	Pack *domain.Pack
}

type recordAppStorePurchase struct{ s *Service }

func (h recordAppStorePurchase) Handle(ctx context.Context, in RecordAppStorePurchase) (domain.Payment, error) {
	s, t := h.s, in.Transaction
	if err := s.useAccount(ctx, domain.AppStore); err != nil {
		return domain.Payment{}, err
	}
	// The client and Apple's notification may come at once: one waits.
	if err := s.store.LockAppStore(ctx, t.ID); err != nil {
		return domain.Payment{}, err
	}
	p, err := s.store.PaymentByAppStore(ctx, t.ID)
	if errors.Is(err, domain.ErrNotFound) {
		p, err = h.record(ctx, in)
	}
	if err != nil {
		return domain.Payment{}, err
	}
	_, err = s.applyRevocation(ctx, &p, t)
	return p, err
}

func (h recordAppStorePurchase) record(ctx context.Context, in RecordAppStorePurchase) (domain.Payment, error) {
	s, t := h.s, in.Transaction
	switch {
	case in.Customer == "":
		return domain.Payment{}, unowned(t)
	case in.Pack == nil:
		return domain.Payment{}, domain.Fail(domain.ErrNotFound, "No pack of the app sells the product.", "product %s of %s", t.ProductID, in.App)
	case t.Quantity > maxQuantity:
		return domain.Payment{}, domain.Fail(domain.ErrUnsupported, "", "transaction %s buys %d packs", t.ID, t.Quantity)
	}
	p := domain.NewAppStorePayment(in.App, in.Customer, domain.TopUp, in.Purchase, s.now())
	p.Pack, p.Credit, p.CreditCurrency, p.Description = in.Pack.ID, in.Pack.Credit*t.Quantity, in.Pack.CreditCurrency, in.Pack.Name
	return p, s.recordAppStorePayment(ctx, &p)
}

// recordAppStorePayment writes and posts a new payment of the App Store, in
// the transaction of ctx.
func (s *Service) recordAppStorePayment(ctx context.Context, p *domain.Payment) error {
	p.PaidInAppStore()
	if err := s.store.SavePayment(ctx, p); err != nil {
		return err
	}
	if err := s.postPayment(ctx, *p); err != nil {
		return err
	}
	s.metrics.PaymentCreated(ctx, p.App, p.Purpose)
	s.metrics.PaymentSucceeded(ctx, p.App, p.Currency, p.Amount)
	s.pushPayment(ctx, *p)
	return nil
}

// applyRevocation brings the refunds of a payment of the App Store, locked
// in the transaction of ctx, to what its transaction says Apple gave back,
// saves it and reports whether that changed. Apple tells how much of the
// price is given back in all, not of single refunds: till records what is
// new since as one. A state signed before the one the payment has changes
// nothing.
func (s *Service) applyRevocation(ctx context.Context, p *domain.Payment, t appstore.Transaction) (bool, error) {
	if t.SignedAt.Before(p.AppStoreSignedAt) {
		return false, nil
	}
	p.AppStoreSignedAt, p.CheckedAt = t.SignedAt, s.now()
	back := givenBack(*p, t)
	if back == p.AmountRefunded {
		return false, s.store.SavePayment(ctx, p)
	}
	refunds, err := s.store.Refunds(ctx, p.ID())
	if err != nil {
		return false, err
	}
	if back < p.AmountRefunded {
		for i := range slices.Backward(refunds) {
			if refunds[i].Status == domain.RefundSucceeded && back < p.AmountRefunded {
				if err := s.reverseRefund(ctx, &refunds[i], p); err != nil {
					return false, err
				}
			}
		}
	}
	if back > p.AmountRefunded {
		now := s.now()
		rf := domain.Refund{ID: domain.NewID("re"), App: p.App, PaymentID: p.ID(), Amount: back - p.AmountRefunded, Currency: p.Currency,
			Status: domain.RefundPending, ProviderRefund: t.ID, IdempotencyKey: domain.AppStoreKey(p.ID() + "#" + strconv.Itoa(len(refunds)+1)),
			External: true, CreatedAt: now, UpdatedAt: now, CheckedAt: now}
		if err := s.store.InsertRefund(ctx, rf); err != nil {
			return false, err
		}
		return true, s.closeRefund(ctx, &rf, p, domain.RefundSucceeded, "")
	}
	return true, s.store.SavePayment(ctx, p)
}

// givenBack returns how much of a payment its transaction says Apple gave
// back.
func givenBack(p domain.Payment, t appstore.Transaction) int64 {
	if t.RevokedAt.IsZero() {
		return 0
	}
	return t.Refunded(p.Amount)
}

// reverseRefund undoes a refund that Apple reversed, in the transaction of
// ctx, with its payment locked, which the caller saves: the money counts as
// paid again, and the credit that the refund took is the customer's again.
func (s *Service) reverseRefund(ctx context.Context, rf *domain.Refund, p *domain.Payment) error {
	meta := map[string]string{"payment": p.ID(), "refund": rf.ID}
	if _, err := s.ledger.Post(ctx, book.Transfer{ID: "refund-reversal:" + rf.ID, Debit: domain.BalanceAccount(p.Provider, rf.Currency),
		Credit: domain.Account("refunds", rf.Currency), Amount: rf.Amount, Code: domain.CodeRefund, Metadata: meta}); err != nil {
		return err
	}
	if rf.Credit > 0 {
		account, err := s.ledger.Open(ctx, domain.CreditAccount(p.App, p.Customer, p.CreditCurrency))
		if err != nil {
			return err
		}
		id := "refund-credit-reversal:" + rf.ID
		if err := s.addLot(ctx, account.ID, id, domain.LotPurchased, rf.Credit, time.Time{}); err != nil {
			return err
		}
		if _, err := s.ledger.Post(ctx, book.Transfer{ID: id, Debit: domain.Account("packs", p.CreditCurrency), Credit: account.ID,
			Amount: rf.Credit, Code: domain.CodeRefund, Metadata: meta}); err != nil {
			return err
		}
		s.pushBalance(ctx, p.App, p.Customer, p.CreditCurrency, id)
	}
	p.ReverseRefund(rf, s.now())
	s.pushPayment(ctx, *p)
	return s.store.UpdateRefund(ctx, *rf)
}
