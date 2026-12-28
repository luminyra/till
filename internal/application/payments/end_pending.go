package payments

import (
	"context"

	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/wake"
)

// EndPending ends a subscription that has not reached Stripe, and returns
// it as it stands: one that has, or that ended, is left as it is.
type EndPending struct {
	Subscription string
	audit        *audit
}

type endPending struct{ s *Service }

func (h endPending) Handle(ctx context.Context, in EndPending) (domain.Subscription, error) {
	s := h.s
	sub, err := s.store.Subscription(ctx, in.Subscription, true)
	if err != nil {
		return domain.Subscription{}, err
	}
	if !sub.EndPending(s.now()) {
		return sub, nil
	}
	if err := s.store.SaveSubscription(ctx, &sub); err != nil {
		return domain.Subscription{}, err
	}
	s.pushSubscription(ctx, sub)
	return sub, s.record(ctx, in.audit, wake.Success, nil)
}
