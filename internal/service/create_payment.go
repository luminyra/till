package service

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/luminyra/cask"
	"github.com/luminyra/till/internal/domain"
)

// CreatePayment starts a payment, or returns the one its idempotency key
// started: it records the payment, then asks the provider for it.
type CreatePayment struct {
	Caller
	Request domain.PaymentRequest
}

type createPayment struct{ s *Service }

func (h createPayment) Handle(ctx context.Context, in CreatePayment) (domain.Payment, error) {
	s, c, r := h.s, in.Caller, in.Request
	r.Normalize()
	customer, err := c.customer(r.Customer)
	if err != nil {
		return domain.Payment{}, err
	}
	r.Customer = customer
	if !c.Backend && r.Flow == domain.WeChatH5 && c.ClientIP != "" {
		// Only H5 needs the address, and a user's own word for it is not
		// taken when the gateway signed one.
		r.ClientIP = c.ClientIP
	}
	if !domain.ValidKey(r.IdempotencyKey) {
		// Not a key to look for.
		if err := h.allowed(ctx, c, &r); err != nil {
			return domain.Payment{}, err
		}
	}
	p, err := s.store.PaymentByKey(ctx, c.App, r.IdempotencyKey, false)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		if err := h.allowed(ctx, c, &r); err != nil {
			return domain.Payment{}, err
		}
		p = domain.NewPayment(c.App, r, s.now())
		if trades(p) {
			// Whole seconds, as the providers take them, so that the trade
			// asked for again is the same.
			p.ExpiresAt = p.CreatedAt.Add(s.cfg.TradeTimeout).Truncate(time.Second)
		}
		if p, err = s.cmd.recordPayment.Handle(ctx, RecordPayment{Payment: p}); errors.Is(err, cask.ErrConflict) {
			// Another request with the key won the race.
			p, err = s.store.PaymentByKey(ctx, c.App, r.IdempotencyKey, false)
		} else if err == nil {
			s.metrics.PaymentCreated(ctx, c.App, p.Purpose)
		}
		if err != nil {
			return domain.Payment{}, err
		}
	case err != nil:
		return domain.Payment{}, err
	}
	if r.Pack != "" && r.Pack == p.Pack {
		samePack(&r, p)
	}
	if p.RequestHash != r.Hash() {
		return domain.Payment{}, domain.Fail(domain.ErrConflict, "", "payment %s under key %s", p.ID(), r.IdempotencyKey)
	}
	if p.Status == domain.Pending {
		return s.submit(ctx, p)
	}
	if trades(p) {
		return s.refreshTradeCheckout(ctx, p)
	}
	return p, nil
}

// allowed fills in a new request and checks it against what the app may take
// now. One that was made before is not checked again: a retry gets the payment
// that it made, whatever was changed since.
func (h createPayment) allowed(ctx context.Context, c Caller, r *domain.PaymentRequest) error {
	s := h.s
	if r.Pack != "" {
		if err := s.applyPack(ctx, c, r); err != nil {
			return err
		}
	}
	if err := r.Validate(); err != nil {
		return err
	}
	if len(s.cfg.Currencies) > 0 && !slices.Contains(s.cfg.Currencies, r.Currency) {
		return domain.Fail(domain.ErrInvalid, "till does not take payments in "+r.Currency+".", "currency %s", r.Currency)
	}
	if err := s.available(ctx, c.App, r.Flow); err != nil {
		return err
	}
	if !c.Backend {
		return s.checkTopUp(ctx, c.App, *r)
	}
	return nil
}
