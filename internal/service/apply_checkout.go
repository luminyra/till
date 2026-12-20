package service

import (
	"context"

	"github.com/luminyra/till/internal/domain"
)

// ApplyCheckout records what the customer pays a payment's trade with: the
// page of Alipay's cashier or WeChat Pay's H5, the URL of WeChat Pay's QR
// code, or the parameters of its JSAPI. A payment that is final takes
// none.
type ApplyCheckout struct {
	Payment              string
	RedirectURL, CodeURL string
	JSAPI                *domain.JSAPIParams
}

type applyCheckout struct{ s *Service }

func (h applyCheckout) Handle(ctx context.Context, in ApplyCheckout) (domain.Payment, error) {
	s := h.s
	p, err := s.store.Payment(ctx, in.Payment, true)
	if err != nil {
		return domain.Payment{}, err
	}
	o, ok := p.ApplyCheckout(in.RedirectURL, in.CodeURL, in.JSAPI, s.now())
	if !ok {
		return p, nil
	}
	if err := s.settle(ctx, &p, o); err != nil {
		return domain.Payment{}, err
	}
	return p, nil
}
