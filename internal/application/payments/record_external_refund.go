package payments

import (
	"context"
	"errors"

	"github.com/luminyra/till/internal/domain"
)

// RecordExternalRefund records a refund that was made in the console of
// Alipay or WeChat Pay, which till did not ask for, on its payment, once per
// RequestID, and closes one that Succeeded as any other refund is closed. A
// refund of more than is left of the payment is refused.
type RecordExternalRefund struct {
	Payment string
	// RequestID is the out_request_no or out_refund_no, by which the
	// provider is asked about it.
	RequestID      string
	ProviderRefund string
	Amount         int64
	// Succeeded is false while the provider has not settled it.
	Succeeded bool
}

type recordExternalRefund struct{ s *Service }

func (h recordExternalRefund) Handle(ctx context.Context, in RecordExternalRefund) (domain.Refund, error) {
	s := h.s
	// The payment's lock makes a notification and a bill of the same refund
	// take turns.
	p, err := s.store.Payment(ctx, in.Payment, true)
	if err != nil {
		return domain.Refund{}, err
	}
	key := domain.ExternalRefundKey(p.Provider, p.ID(), in.RequestID)
	rf, err := s.store.RefundByKey(ctx, p.App, key)
	if err == nil {
		return rf, nil
	}
	if !errors.Is(err, domain.ErrNotFound) {
		return domain.Refund{}, err
	}
	if p.Status != domain.Succeeded || in.Amount <= 0 || in.Amount > p.Amount-p.AmountRefunded {
		return domain.Refund{}, domain.Fail(domain.ErrNotRefundable, "", "console refund %s of %d from %s payment %s of %d, %d refunded",
			in.RequestID, in.Amount, p.Status, p.ID(), p.Amount, p.AmountRefunded)
	}
	now := s.now()
	rf = domain.Refund{ID: domain.NewID("re"), App: p.App, PaymentID: p.ID(), Amount: in.Amount, Currency: p.Currency,
		Status: domain.RefundPending, ProviderRefund: in.ProviderRefund, IdempotencyKey: key, External: true,
		CreatedAt: now, UpdatedAt: now, CheckedAt: now}
	if err := s.store.InsertRefund(ctx, rf); err != nil || !in.Succeeded {
		return rf, err
	}
	err = s.closeRefund(ctx, &rf, &p, domain.RefundSucceeded, "")
	return rf, err
}
