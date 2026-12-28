package payments

import (
	"context"
	"time"

	"github.com/luminyra/book"
	"github.com/luminyra/till/internal/domain"
)

// RecordBilled notes that the provider's bill of Day has a payment, or a
// refund of it, and posts Fee: what the provider kept of the payment, or
// gave back with the refund. Both are done once, whichever bills say so.
type RecordBilled struct {
	Provider domain.Provider
	Day      time.Time
	Payment  string
	// Refund is empty for the payment itself.
	Refund string
	Fee    int64
}

// Billed is what till has of a line of a bill.
type Billed struct {
	// Day is of the bill that had it first.
	Day time.Time
	// Fee is the fee posted.
	Fee int64
	// Posted is true when the fee was posted now.
	Posted bool
}

type recordBilled struct{ s *Service }

func (h recordBilled) Handle(ctx context.Context, in RecordBilled) (Billed, error) {
	s := h.s
	// The payment's lock makes one of two runs of the same day wait.
	p, err := s.store.Payment(ctx, in.Payment, true)
	if err != nil {
		return Billed{}, err
	}
	object := in.Payment
	if in.Refund != "" {
		object = in.Refund
	}
	day, fee, first, err := s.store.RecordBillEntry(ctx, in.Provider, object, in.Payment, in.Day, in.Fee)
	if err != nil {
		return Billed{}, err
	}
	out := Billed{Day: day, Fee: fee}
	if in.Refund != "" {
		if !first || in.Fee == 0 {
			return out, nil
		}
		_, err := s.ledger.Post(ctx, book.Transfer{ID: "fee-refund:" + in.Refund, Debit: domain.BalanceAccount(p.Provider, p.Currency),
			Credit: domain.Account("fees", p.Currency), Amount: in.Fee, Code: domain.CodeFee,
			Metadata: map[string]string{"payment": p.ID(), "refund": in.Refund, "app": p.App}})
		out.Posted = err == nil
		return out, err
	}
	if !first || in.Fee == 0 || !p.RecordFee(in.Fee, s.now()) {
		out.Fee = p.Fee
		return out, nil
	}
	if err := s.postFee(ctx, p); err != nil {
		return Billed{}, err
	}
	s.pushPayment(ctx, p)
	out.Posted = true
	return out, s.store.SavePayment(ctx, &p)
}
