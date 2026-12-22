package event_test

import (
	"errors"
	"testing"

	"github.com/luminyra/till/event"
)

func TestEvent(t *testing.T) {
	if event.Subject("", "shop", event.PaymentSucceeded) != "till.events.shop.payment.succeeded" || event.Subject("p", "a", event.RefundFailed) != "p.a.refund.failed" {
		t.Fatal("Subject")
	}
	if event.Subjects("", "") != "till.events.>" || event.Subjects("p", "shop") != "p.shop.>" {
		t.Fatal("Subjects")
	}
	if !event.PaymentFailed.Matches("payment.*") || !event.PaymentFailed.Matches("payment.failed") || event.RefundFailed.Matches("payment.*") {
		t.Fatal("Matches")
	}
	if !event.RefundSucceeded.MatchesAny([]string{"x", "refund.*"}) || !event.RefundSucceeded.MatchesAny(nil) || event.RefundSucceeded.MatchesAny([]string{"payment.*"}) {
		t.Fatal("MatchesAny")
	}
	if len(event.Types) != 12 || !event.InvoicePaid.Matches("invoice.*") || event.SubscriptionCanceled.Matches("invoice.*") {
		t.Fatal("Types")
	}
}

func TestDecode(t *testing.T) {
	body := []byte(`{"id":"evt_1","type":"payment.succeeded","app":"shop","data":{"payment":{"id":"pay_1"}}}`)
	if typ, err := event.TypeOf(body); err != nil || typ != event.PaymentSucceeded {
		t.Errorf("TypeOf: %q, %v", typ, err)
	}
	for id, want := range map[string]string{"": "evt_1", "wh_1": "wh_1"} {
		if m, err := event.Decode[event.PaymentData](id, body); err != nil || m.ID != want || m.App != "shop" || m.Data.Payment.ID != "pay_1" {
			t.Errorf("Decode as %q: %+v, %v", id, m, err)
		}
	}
	for _, bad := range []string{`nope`, `{"type":5}`, `[]`} {
		if _, err := event.TypeOf([]byte(bad)); !errors.Is(err, event.ErrMalformed) {
			t.Errorf("TypeOf %s: %v", bad, err)
		}
	}
	if _, err := event.Decode[event.PaymentData]("e", []byte(`{"type":"payment.succeeded","data":[]}`)); !errors.Is(err, event.ErrMalformed) {
		t.Errorf("data of another type: %v", err)
	}
}
