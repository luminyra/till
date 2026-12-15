package till

import (
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/luminyra/till/internal/service"
	"github.com/luminyra/till/internal/stripe"
)

// maxEventBytes bounds the body of a Stripe event.
const maxEventBytes = 1 << 20

// stripeWebhook receives Stripe's events: it checks their signature, and
// answers 2xx once the event is handled, so that Stripe retries the others.
type stripeWebhook struct {
	verifier stripe.Verifier
	service  *service.Service
	logger   *slog.Logger
}

func (h *stripeWebhook) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxEventBytes))
	if err != nil {
		http.Error(w, "body too large or unreadable", http.StatusRequestEntityTooLarge)
		return
	}
	if err := h.verifier.Verify(body, r.Header.Get("Stripe-Signature")); err != nil {
		h.logger.Warn("Stripe webhook refused", slog.Any("error", err))
		http.Error(w, "invalid signature", http.StatusBadRequest)
		return
	}
	e, err := stripe.ParseEvent(body)
	if err != nil {
		http.Error(w, "invalid event", http.StatusBadRequest)
		return
	}
	if err := h.service.HandleEvent(r.Context(), e); err != nil {
		level := slog.LevelError
		if errors.Is(err, r.Context().Err()) {
			level = slog.LevelWarn
		}
		h.logger.Log(r.Context(), level, "Stripe event not handled", slog.String("event", e.ID), slog.String("type", e.Type), slog.Any("error", err))
		http.Error(w, "event not handled", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"received":true}`)
}
