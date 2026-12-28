package till

import (
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/luminyra/till/internal/adapter/live"
	"github.com/luminyra/till/internal/adapter/stripe"
	"github.com/luminyra/till/internal/application/payments"
	"github.com/luminyra/till/internal/domain"
)

// maxEventBytes bounds the body of a Stripe event.
const maxEventBytes = 1 << 20

// stripeWebhook receives Stripe's events: it checks their signature, and
// answers 2xx once the event is handled, so that Stripe retries the others.
type stripeWebhook struct {
	settings *live.Settings
	service  *payments.Service
	logger   *slog.Logger
}

func (h *stripeWebhook) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxEventBytes))
	if err != nil {
		http.Error(w, "body too large or unreadable", http.StatusRequestEntityTooLarge)
		return
	}
	opened, ok := h.settings.Opened(domain.Stripe)
	if !ok {
		absent(w, h.settings, domain.Stripe)
		return
	}
	if err := opened.Webhook().Verify(body, r.Header.Get("Stripe-Signature")); err != nil {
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

// notifications receives the notifications of Alipay or WeChat Pay: the
// channel verifies them, the service reads what they are about from the
// provider and acts, and the channel answers so that the provider retries
// those not handled.
type notifications struct {
	from     domain.Provider
	settings *live.Settings
	service  *payments.Service
	logger   *slog.Logger
}

// absent answers a provider that till cannot tell the signature of: to post
// again later while its settings cannot be used, and that there is nothing here
// when it is not set up.
func absent(w http.ResponseWriter, s *live.Settings, p domain.Provider) {
	if s.Configured(p) {
		http.Error(w, "not ready", http.StatusServiceUnavailable)
		return
	}
	http.Error(w, "not found", http.StatusNotFound)
}

func (h *notifications) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	from := h.from
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxEventBytes))
	if err != nil {
		http.Error(w, "body too large or unreadable", http.StatusRequestEntityTooLarge)
		return
	}
	opened, ok := h.settings.Opened(from)
	if !ok {
		absent(w, h.settings, from)
		return
	}
	channel := opened.Channel
	n, err := channel.ParseNotification(r.Header, body)
	if err != nil {
		h.logger.Warn("notification refused", slog.String("provider", string(from)), slog.Any("error", err))
		channel.Acknowledge(w, err)
		return
	}
	if err := h.service.HandleNotification(r.Context(), from, n); err != nil {
		level := slog.LevelError
		if errors.Is(err, r.Context().Err()) {
			level = slog.LevelWarn
		}
		h.logger.Log(r.Context(), level, "notification not handled", slog.String("provider", string(from)),
			slog.String("notification", n.ID), slog.String("type", n.Type), slog.Any("error", err))
		channel.Acknowledge(w, err)
		return
	}
	channel.Acknowledge(w, nil)
}
