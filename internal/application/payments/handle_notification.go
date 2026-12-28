package payments

import (
	"context"
	"errors"
	"log/slog"

	"github.com/luminyra/till/internal/application/payments/provider"
	"github.com/luminyra/till/internal/domain"
)

// HandleNotification handles a notification of Alipay or WeChat Pay, which
// the channel verified, once: one with an ID is recorded first, under its
// provider's prefix, and marked handled once the changes it led to are
// done.
type HandleNotification struct {
	Provider     domain.Provider
	Notification provider.Notification
}

type handleNotification struct{ s *Service }

func (h handleNotification) Handle(ctx context.Context, in HandleNotification) (struct{}, error) {
	s, from, n := h.s, in.Provider, in.Notification
	id := ""
	if n.ID != "" {
		id = string(from) + ":" + n.ID
		handled, err := s.store.RecordEvent(ctx, id, string(from)+"."+n.Type, s.now())
		if err != nil {
			return struct{}{}, err
		}
		if handled {
			s.metrics.Notification(ctx, string(from), "duplicate")
			return struct{}{}, nil
		}
	}
	err := s.handleNotification(ctx, from, n)
	if errors.Is(err, domain.ErrNotFound) {
		s.log.DebugContext(ctx, "notification about a payment till did not make", slog.String("provider", string(from)),
			slog.String("order", n.OrderID), slog.String("refund", n.RefundID))
		err = nil
	}
	if err != nil {
		s.metrics.Notification(ctx, string(from), "failed")
		return struct{}{}, err
	}
	s.metrics.Notification(ctx, string(from), "handled")
	if id == "" {
		return struct{}{}, nil
	}
	return struct{}{}, s.store.EventHandled(ctx, id, s.now())
}
