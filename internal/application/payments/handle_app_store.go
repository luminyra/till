package payments

import (
	"context"
	"log/slog"

	"github.com/luminyra/till/internal/application/payments/appstore"
	"github.com/luminyra/till/internal/domain"
)

// HandleAppStoreNotification handles a notification of the App Store, which
// the client verified, once: it is recorded first, under its UUID, and
// marked handled once the changes it led to are done. One about a purchase
// of no customer of till's, or of a kind it does not take, is logged and
// counts as handled. One about a product that the configuration does not
// have fails, so that Apple sends it again once it does.
type HandleAppStoreNotification struct{ Notification appstore.Notification }

type handleAppStoreNotification struct{ s *Service }

func (h handleAppStoreNotification) Handle(ctx context.Context, in HandleAppStoreNotification) (struct{}, error) {
	s, n, from := h.s, in.Notification, string(domain.AppStore)
	id := from + ":" + n.ID
	handled, err := s.store.RecordEvent(ctx, id, from+"."+n.Type, s.now())
	if err != nil {
		return struct{}{}, err
	}
	if handled {
		s.metrics.Notification(ctx, from, "duplicate")
		return struct{}{}, nil
	}
	err = s.handleAppStoreNotification(ctx, n)
	outcome := "handled"
	if err != nil && settled(err) {
		s.log.WarnContext(ctx, "App Store notification about a purchase that till does not take", slog.String("notification", n.ID),
			slog.String("type", n.Type), slog.Any("error", err))
		outcome, err = "ignored", nil
	}
	if err != nil {
		s.metrics.Notification(ctx, from, "failed")
		return struct{}{}, err
	}
	s.metrics.Notification(ctx, from, outcome)
	return struct{}{}, s.store.EventHandled(ctx, id, s.now())
}
