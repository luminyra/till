package event_test

import (
	"testing"

	"github.com/luminyra/till/api/event"
)

func TestEvent(t *testing.T) {
	if event.Subject("", "shop", event.PaymentSucceeded) != "till.events.shop.payment.succeeded" || event.Subject("p", "a", event.RefundFailed) != "p.a.refund.failed" {
		t.Fatal("Subject")
	}
	if !event.PaymentFailed.Matches("payment.*") || !event.PaymentFailed.Matches("payment.failed") || event.RefundFailed.Matches("payment.*") {
		t.Fatal("Matches")
	}
	if !event.RefundSucceeded.MatchesAny([]string{"x", "refund.*"}) || !event.RefundSucceeded.MatchesAny(nil) || event.RefundSucceeded.MatchesAny([]string{"payment.*"}) {
		t.Fatal("MatchesAny")
	}
	if len(event.Types) != 11 || !event.InvoicePaid.Matches("invoice.*") || event.SubscriptionCanceled.Matches("invoice.*") {
		t.Fatal("Types")
	}
}
