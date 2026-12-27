package service

import (
	"context"
	"errors"
	"slices"

	"github.com/luminyra/cask"
	"github.com/luminyra/till/internal/domain"
)

// RefundPayment refunds all or part of a payment that succeeded, or returns
// the refund its idempotency key made: it records the refund, holding a
// top-up's credit, then asks the provider for it. Only the app's backend
// refunds.
type RefundPayment struct {
	Caller
	RefundRequest
	// audit is recorded with the refund, for one an operator asks for.
	audit *audit
}

// Validate checks the request.
func (r RefundPayment) Validate() error {
	switch {
	case !domain.ValidKey(r.IdempotencyKey):
		return domain.Fail(domain.ErrInvalid, "idempotency_key is required: 1 to 128 letters, digits and ._:@/+=-", "refund key %q", r.IdempotencyKey)
	case r.Amount < 0:
		return domain.Fail(domain.ErrInvalid, "amount must not be negative.", "refund of %d", r.Amount)
	case !slices.Contains(domain.RefundReasons, r.Reason):
		return domain.Fail(domain.ErrInvalid, "reason must be duplicate, fraudulent, requested_by_customer or empty.", "reason %q", r.Reason)
	}
	return nil
}

type refundPayment struct{ s *Service }

func (h refundPayment) Handle(ctx context.Context, in RefundPayment) (domain.Refund, error) {
	s, c, r := h.s, in.Caller, in.RefundRequest
	p, err := s.Payment(ctx, c, r.PaymentID)
	if err != nil {
		return domain.Refund{}, err
	}
	if p.Provider == domain.AppStore {
		return domain.Refund{}, domain.Fail(domain.ErrAppStoreManaged, "Apple refunds what was bought in the App Store: the customer asks in the app or at https://reportaproblem.apple.com.",
			"refund of App Store payment %s", p.ID())
	}
	if trades(p) {
		if _, err := s.channel(ctx, p); err != nil {
			return domain.Refund{}, err
		}
	} else if err := s.stripeOff(ctx, p); err != nil {
		return domain.Refund{}, err
	}
	if existing, err := h.existing(ctx, in); err == nil {
		if existing.Status == domain.RefundPending && existing.ProviderID() == "" {
			return s.submitRefund(ctx, existing, true)
		}
		return existing, nil
	} else if !errors.Is(err, domain.ErrNotFound) {
		return domain.Refund{}, err
	}
	if err := s.openCurrency(ctx, p.Currency); err != nil {
		return domain.Refund{}, err
	}
	rf, err := s.cmd.requestRefund.Handle(ctx, RequestRefund{RefundRequest: r, audit: in.audit})
	if errors.Is(err, cask.ErrConflict) {
		// The winning request submits the refund, even if it is still pending.
		return h.existing(ctx, in)
	}
	if err != nil {
		return domain.Refund{}, err
	}
	return s.submitRefund(ctx, rf, false)
}

func (h refundPayment) existing(ctx context.Context, in RefundPayment) (domain.Refund, error) {
	rf, err := h.s.store.RefundByKey(ctx, in.App, in.IdempotencyKey)
	if err != nil {
		return domain.Refund{}, err
	}
	if rf.PaymentID != in.PaymentID || in.Amount != 0 && in.Amount != rf.Amount || rf.Reason != in.Reason {
		return domain.Refund{}, domain.Fail(domain.ErrConflict, "", "refund %s under key %s", rf.ID, in.IdempotencyKey)
	}
	return rf, nil
}
