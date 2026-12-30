package till_test

import (
	"context"
	"errors"
	"testing"

	"github.com/luminyra/dove"
	"github.com/luminyra/resil"
	"github.com/luminyra/till/event"
	till "github.com/luminyra/till/sdk/go"
)

// A receiver that names its app is told of that app's events alone, and a
// consumer gives up on another's.
func TestEventsOfOneApp(t *testing.T) {
	told := 0
	e := till.Events{
		PaymentSucceeded:               func(context.Context, event.Message[event.PaymentData]) error { told++; return nil },
		SubscriptionCancellationNeeded: func(context.Context, event.Message[event.SubscriptionData]) error { told++; return nil },
	}
	for _, c := range []struct {
		app, body string
		ok        bool
	}{
		{"shop", `{"type":"payment.succeeded","data":{"appId":"shop"}}`, true},
		{"", `{"type":"payment.succeeded","data":{"appId":"shop"}}`, true},
		{"blog", `{"type":"payment.succeeded","data":{"appId":"shop"}}`, false},
		{"shop", `{"type":"payment.succeeded","data":{}}`, false},
		{"shop", `{"type":"subscription.cancellation_needed","data":{"appId":"shop"}}`, true},
		{"blog", `{"type":"subscription.cancellation_needed","data":{"appId":"shop"}}`, false},
		{"shop", `{"type":"subscription.cancellation_needed","data":{}}`, false},
	} {
		told, e.AppID = 0, c.app
		err := e.Handle(t.Context(), "e1", []byte(c.body))
		if (err == nil) != c.ok || (told == 1) != c.ok {
			t.Errorf("app %q, %s: told %d times, %v", c.app, c.body, told, err)
		}
	}
	e.AppID = "blog"
	if err := e.Dove()(t.Context(), dove.Message{ID: "e1", Payload: []byte(`{"type":"payment.succeeded","data":{"appId":"shop"}}`)}); !resil.IsStop(err) {
		t.Errorf("another app's event is tried again: %v", err)
	}
}

// An event of a till that has the other body, without data.appId, is neither
// handled nor acknowledged: it would come without its customer and plan.
func TestEventsWithoutAnApp(t *testing.T) {
	old := []byte(`{"id":"e1","type":"subscription.updated","app_id":"shop","created_at":"2026-12-24T08:00:00Z","data":{"subscription":{"id":"sub_1","customer_id":"u1","plan_id":"pro"}}}`)
	e := till.Events{SubscriptionUpdated: func(context.Context, event.Message[event.SubscriptionData]) error {
		t.Error("told of it")
		return nil
	}}
	if err := e.Handle(t.Context(), "e1", old); err == nil || errors.Is(err, event.ErrMalformed) {
		t.Errorf("handled: %v", err)
	}
	if err := e.Dove()(t.Context(), dove.Message{ID: "e1", Payload: old}); err == nil || resil.IsStop(err) {
		t.Errorf("a consumer acknowledges it: %v", err)
	}
}
