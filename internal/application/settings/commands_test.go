package settings

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/writ"
)

func TestCommandLayersAndValidation(t *testing.T) {
	var log bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelInfo}))
	var seen []string
	trace := writ.Middleware(func(ctx context.Context, call writ.Call, next func(context.Context) error) error {
		seen = append(seen, call.Operation)
		return next(ctx)
	})
	svc := &Service{
		Logger: logger,
		Layers: []writ.Layer{trace},
	}
	op := Operator{ID: "op-1", Name: "alice"}

	// Validation errors are refused by writ.Validate before hitting the store,
	// logged at INFO level (never ERROR), and traced by outer Layers.
	if err := svc.SetWardKey(t.Context(), op, "shop", "sk_live_forbidden"); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("SetWardKey err = %v, want ErrInvalid", err)
	}
	if _, err := svc.RotateWebhookSecret(t.Context(), op, "shop", 0, 8*24*time.Hour); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("RotateWebhookSecret err = %v, want ErrInvalid", err)
	}
	if _, _, err := svc.CreateKey(t.Context(), op, "shop", "   "); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("CreateKey err = %v, want ErrInvalid", err)
	}
	if err := svc.SaveChannel(t.Context(), op, SaveChannel{Provider: domain.Stripe, Overlap: -time.Hour}); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("SaveChannel err = %v, want ErrInvalid", err)
	}

	want := []string{"settings.SetWardKey", "settings.RotateWebhookSecret", "settings.CreateKey", "settings.SaveChannel"}
	if strings.Join(seen, ",") != strings.Join(want, ",") {
		t.Fatalf("traced commands = %v, want %v", seen, want)
	}
	if !strings.Contains(log.String(), "level=INFO") || strings.Contains(log.String(), "level=ERROR") {
		t.Fatalf("refusals should log at INFO only, got:\n%s", log.String())
	}
}

func TestRefusedClassification(t *testing.T) {
	if !refused(domain.ErrInvalid) || !refused(domain.ErrNotFound) || !refused(ErrImported) || !refused(ErrServing) {
		t.Fatal("expected domain/settings refusals to classify as refused")
	}
	if refused(domain.ErrProviderUnavailable) || refused(domain.ErrStripeUnavailable) || refused(domain.ErrWardUnavailable) || refused(errors.New("db down")) {
		t.Fatal("expected operational/unavailable errors NOT to classify as refused")
	}
}
