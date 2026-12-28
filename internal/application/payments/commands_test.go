package payments

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/writ"
)

func TestLayers(t *testing.T) {
	var log bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelInfo}))
	var fail error
	cmd := writ.NewCommand("test.Refund", writ.Func[RefundPayment, string](func(context.Context, RefundPayment) (string, error) {
		return "re_1", fail
	}), writ.Log(logger, writ.RefusedWhen(refused)), backendOnly("refund"), writ.Validate())
	ctx := t.Context()
	valid := RefundRequest{PaymentID: "pay_1", IdempotencyKey: "k1"}

	// A user is refused before the input is checked.
	_, err := cmd.Handle(ctx, RefundPayment{App: "shop", User: "alice", RefundRequest: RefundRequest{}})
	if !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("user %v", err)
	}
	_, err = cmd.Handle(ctx, RefundPayment{App: "shop", Backend: true, PaymentID: "pay_1"})
	if !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("invalid %v", err)
	}
	if !strings.Contains(log.String(), "level=INFO") || strings.Contains(log.String(), "level=ERROR") {
		t.Fatalf("refusals logged as %s", log.String())
	}
	if got, err := cmd.Handle(ctx, RefundPayment{App: "shop", Backend: true, RefundRequest: valid}); err != nil || got != "re_1" {
		t.Fatalf("refund %q %v", got, err)
	}

	// A provider that cannot be reached, or another failure, is an error.
	log.Reset()
	fail = domain.Fail(domain.ErrStripeUnavailable, "", "down")
	if _, err := cmd.Handle(ctx, RefundPayment{App: "shop", Backend: true, RefundRequest: valid}); err != fail {
		t.Fatalf("unavailable %v", err)
	}
	fail = errors.New("boom")
	if _, err := cmd.Handle(ctx, RefundPayment{App: "shop", Backend: true, RefundRequest: valid}); err != fail {
		t.Fatalf("failure %v", err)
	}
	if strings.Count(log.String(), "level=ERROR") != 2 {
		t.Fatalf("failures logged as %s", log.String())
	}
}

// A backend-only command whose input names no caller fails closed.
func TestBackendOnlyWithoutCaller(t *testing.T) {
	ran := false
	cmd := writ.NewCommand("test.NoCaller", writ.Func[RefundRequest, string](func(context.Context, RefundRequest) (string, error) {
		ran = true
		return "", nil
	}), backendOnly("refund"))
	if _, err := cmd.Handle(t.Context(), RefundRequest{}); !errors.Is(err, domain.ErrForbidden) || ran {
		t.Fatalf("ran %v, err %v; want ErrForbidden before running", ran, err)
	}
}

func TestInputs(t *testing.T) {
	backend := Caller{App: "shop", Backend: true}
	for name, v := range map[string]interface{ Validate() error }{
		"refund amount":  RefundPayment{Caller: backend, RefundRequest: RefundRequest{IdempotencyKey: "k", Amount: -1}},
		"refund reason":  RefundPayment{Caller: backend, RefundRequest: RefundRequest{IdempotencyKey: "k", Reason: "bored"}},
		"grant customer": Grant{Caller: backend, GrantRequest: GrantRequest{Customer: "a b", Currency: "USD", Amount: 1, Key: "k"}},
		"grant currency": Grant{Caller: backend, GrantRequest: GrantRequest{Customer: "alice", Currency: "US", Amount: 1, Key: "k"}},
		"grant amount":   Grant{Caller: backend, GrantRequest: GrantRequest{Customer: "alice", Currency: "USD", Key: "k"}},
		"grant key":      Grant{Caller: backend, GrantRequest: GrantRequest{Customer: "alice", Currency: "USD", Amount: 1}},
		"grant reason":   Grant{Caller: backend, GrantRequest: GrantRequest{Customer: "alice", Currency: "USD", Amount: 1, Key: "k", Reason: strings.Repeat("x", 501)}},
		"spend customer": Spend{Caller: backend, SpendRequest: SpendRequest{ID: "s", Currency: "USD", Amount: 1}},
		"spend id":       Spend{Caller: backend, SpendRequest: SpendRequest{Customer: "alice", Currency: "USD", Amount: 1}},
		"spend amount":   Spend{Caller: backend, SpendRequest: SpendRequest{ID: "s", Customer: "alice", Currency: "USD"}},
		"spend timeout":  Spend{Caller: backend, SpendRequest: SpendRequest{ID: "s", Customer: "alice", Currency: "USD", Amount: 1, HoldTimeout: 1}},
		"spend text":     Spend{Caller: backend, SpendRequest: SpendRequest{ID: "s", Customer: "alice", Currency: "USD", Amount: 1, Description: strings.Repeat("x", 501)}},
		"change key":     ChangeSubscription{Caller: backend, Plan: "pro"},
		"change plan":    ChangeSubscription{Caller: backend, Plan: "a b", IdempotencyKey: "k"},
	} {
		if err := v.Validate(); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, v := range map[string]interface{ Validate() error }{
		"grant":  Grant{Caller: backend, GrantRequest: GrantRequest{Customer: "alice", Currency: "usd", Amount: 1, Key: "k"}},
		"spend":  Spend{Caller: backend, SpendRequest: SpendRequest{ID: "s", Customer: "alice", Currency: "USD", Amount: 1, Hold: true, HoldTimeout: 1}},
		"change": ChangeSubscription{Caller: backend, Plan: "pro", IdempotencyKey: "k"},
	} {
		if err := v.Validate(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
