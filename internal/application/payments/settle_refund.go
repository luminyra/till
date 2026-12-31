package payments

import (
	"cmp"
	"context"

	"github.com/luminyra/till/internal/domain"
)

// SettleRefund closes a pending refund with Status: one that succeeded is
// posted and counted on its payment, one that failed gives back the credit
// it held. A refund that is final already is left as it is. Looked is set
// when the provider was read, which is recorded with the provider's ID of
// the refund; an empty Status then leaves the refund pending.
type SettleRefund struct {
	Refund         string
	Status         domain.RefundStatus
	Reason         string
	Looked         bool
	ProviderRefund string
}

type settleRefund struct{ s *Service }

func (h settleRefund) Handle(ctx context.Context, in SettleRefund) (domain.Refund, error) {
	s := h.s
	rf, err := s.store.Refund(ctx, in.Refund, false)
	if err != nil {
		return domain.Refund{}, err
	}
	p, err := s.store.Payment(ctx, rf.PaymentID, true)
	if err != nil {
		return domain.Refund{}, err
	}
	if rf, err = s.store.Refund(ctx, in.Refund, true); err != nil {
		return domain.Refund{}, err
	}
	if in.Looked {
		rf.ProviderRefund = cmp.Or(in.ProviderRefund, rf.ProviderRefund)
		rf.CheckedAt = s.now()
	}
	if rf.Status.Final() || in.Status == "" || in.Status == domain.RefundPending {
		if !in.Looked {
			return rf, nil
		}
		return rf, s.store.UpdateRefund(ctx, rf)
	}
	err = s.closeRefund(ctx, &rf, &p, in.Status, in.Reason)
	return rf, err
}
