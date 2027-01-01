package payments

import (
	"context"

	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/wake"
)

// Lapse ends a prepaid subscription whose time is over, or tells the app that it
// soon is.
type Lapse struct{ Subscription string }

type lapse struct{ s *Service }

func (h lapse) Handle(ctx context.Context, in Lapse) (struct{}, error) {
	s, now := h.s, h.s.now()
	sub, err := s.store.Subscription(ctx, in.Subscription, true)
	if err != nil || !sub.Prepaid() {
		return struct{}{}, err
	}
	lapsed := sub.Lapse(now)
	if !lapsed && (sub.CurrentPeriodEnd.After(now.Add(expiryNotice)) || !sub.WarnExpiring(now)) {
		return struct{}{}, nil
	}
	if err := s.store.SaveSubscription(ctx, &sub); err != nil {
		return struct{}{}, err
	}
	if lapsed {
		s.pushSubscription(ctx, sub)
	}
	return struct{}{}, nil
}

// EndPrepaid ends a prepaid subscription now, unless a payment of it is open,
// and returns it as it stands.
type EndPrepaid struct {
	Subscription string
	audit        *audit
}

type endPrepaid struct{ s *Service }

func (h endPrepaid) Handle(ctx context.Context, in EndPrepaid) (domain.Subscription, error) {
	s := h.s
	sub, err := s.store.Subscription(ctx, in.Subscription, true)
	if err != nil || sub.OpenPayment != "" || sub.Status.Final() {
		return sub, err
	}
	sub.End(domain.SubCanceled, s.now())
	if err := s.store.SaveSubscription(ctx, &sub); err != nil {
		return domain.Subscription{}, err
	}
	s.pushSubscription(ctx, sub)
	return sub, s.record(ctx, in.audit, wake.Success, nil)
}
