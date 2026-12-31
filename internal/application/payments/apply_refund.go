package payments

import (
	"context"

	"github.com/luminyra/till/internal/domain"
)

// ApplyRefund brings a refund up to what Stripe says of it. A refund made
// in Stripe's dashboard, which till did not ask for, is recorded on its
// payment first: a second delivery of it fails with ErrDuplicate.
type ApplyRefund struct {
	// Refund is till's refund; empty for one made in Stripe's dashboard,
	// of Amount in Currency.
	Refund       string
	Amount       int64
	Currency     string
	Payment      string
	StripeRefund string
	Status       domain.RefundStatus
	Reason       string
}

type applyRefund struct{ s *Service }

func (h applyRefund) Handle(ctx context.Context, in ApplyRefund) (domain.Refund, error) {
	s := h.s
	p, err := s.store.Payment(ctx, in.Payment, true)
	if err != nil {
		return domain.Refund{}, err
	}
	var rf domain.Refund
	if in.Refund == "" {
		now := s.now()
		rf = domain.Refund{ID: domain.NewID("re"), App: p.App, PaymentID: p.ID(), Amount: in.Amount,
			Currency: in.Currency, Status: domain.RefundPending, StripeRefund: in.StripeRefund,
			IdempotencyKey: domain.StripeKey(in.StripeRefund), External: true, CreatedAt: now, UpdatedAt: now}
		if err := s.store.InsertRefund(ctx, rf); err != nil {
			return domain.Refund{}, err
		}
	} else if rf, err = s.store.Refund(ctx, in.Refund, true); err != nil {
		return domain.Refund{}, err
	}
	rf.StripeRefund = in.StripeRefund
	rf.CheckedAt = s.now()
	if rf.Status.Final() || in.Status == domain.RefundPending {
		return rf, s.store.UpdateRefund(ctx, rf)
	}
	err = s.closeRefund(ctx, &rf, &p, in.Status, in.Reason)
	return rf, err
}
