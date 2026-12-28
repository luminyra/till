package payments

import (
	"context"
)

// RecordFee records and posts the provider's fee of a payment that has
// none yet, as the reconciliation learned it.
type RecordFee struct {
	Payment string
	Fee     int64
}

type recordFee struct{ s *Service }

func (h recordFee) Handle(ctx context.Context, in RecordFee) (struct{}, error) {
	s := h.s
	p, err := s.store.Payment(ctx, in.Payment, true)
	if err != nil || !p.RecordFee(in.Fee, s.now()) {
		return struct{}{}, err
	}
	if err := s.postFee(ctx, p); err != nil {
		return struct{}{}, err
	}
	s.pushPayment(ctx, p)
	return struct{}{}, s.store.SavePayment(ctx, &p)
}
