package till

import (
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/luminyra/till/internal/adapter/appstore"
	"github.com/luminyra/till/internal/adapter/live"
	"github.com/luminyra/till/internal/application/payments"
	"github.com/luminyra/till/internal/domain"
)

// appStoreNotifications receives the App Store Server Notifications: the
// client verifies them, and the service reads what they are about. Apple
// sends one again, five times over six and a half days, unless the answer is
// from 200 to 206:
// https://developer.apple.com/documentation/appstoreservernotifications/responding-to-app-store-server-notifications.
type appStoreNotifications struct {
	settings *live.Settings
	service  *payments.Service
	logger   *slog.Logger
}

func (h *appStoreNotifications) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxEventBytes))
	if err != nil {
		http.Error(w, "body too large or unreadable", http.StatusRequestEntityTooLarge)
		return
	}
	opened, ok := h.settings.Opened(domain.AppStore)
	if !ok {
		absent(w, h.settings, domain.AppStore)
		return
	}
	n, err := opened.AppStore.ParseNotification(ctx, body)
	if e, ok := errors.AsType[*appstore.EnvironmentError](err); ok {
		// Signed by Apple, for the till of the other environment.
		h.logger.WarnContext(ctx, "App Store notification of another environment ignored", slog.String("environment", string(e.Got)))
		w.WriteHeader(http.StatusOK)
		return
	}
	if errors.Is(err, appstore.ErrUntrusted) {
		h.logger.WarnContext(ctx, "App Store notification refused", slog.Any("error", err))
		http.Error(w, "invalid notification", http.StatusBadRequest)
		return
	}
	if err == nil {
		err = h.service.HandleAppStoreNotification(ctx, n)
	}
	if err != nil {
		level := slog.LevelError
		if errors.Is(err, ctx.Err()) || errors.Is(err, domain.ErrProviderUnavailable) {
			level = slog.LevelWarn
		}
		h.logger.Log(ctx, level, "App Store notification not handled", slog.String("notification", n.ID), slog.String("type", n.Type), slog.Any("error", err))
		http.Error(w, "notification not handled", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
}
