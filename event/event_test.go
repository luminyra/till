package event_test

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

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
	if len(event.Types) != 13 || !event.InvoicePaid.Matches("invoice.*") || event.SubscriptionCanceled.Matches("invoice.*") {
		t.Fatal("Types")
	}
}

func TestDecode(t *testing.T) {
	body := []byte(`{"type":"payment.succeeded","timestamp":"2026-12-25T08:00:00Z","data":{"appId":"shop","userId":"ada","payment":{"id":"pay_1"}}}`)
	if typ, err := event.TypeOf(body); err != nil || typ != event.PaymentSucceeded {
		t.Errorf("TypeOf: %q, %v", typ, err)
	}
	if m, err := event.Decode[event.PaymentData]("evt_1", body); err != nil || m.ID != "evt_1" || m.Data.AppID != "shop" || m.Data.UserID != "ada" || m.Data.Payment.ID != "pay_1" {
		t.Errorf("Decode: %+v, %v", m, err)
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

// The body of an event, as every service of Luminyra has it.
func TestMessageJSON(t *testing.T) {
	at := time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		m    event.Message[any]
		want string
	}{
		{event.Message[any]{ID: "evt_1", Type: event.PaymentSucceeded, Timestamp: at, Data: event.PaymentData{AppID: "shop", UserID: "ada",
			Payment: event.Payment{ID: "pay_1", CustomerID: "ada", Amount: 5, Currency: "USD", StripePaymentIntentID: "pi_1", CreateTime: at, SucceedTime: at}}},
			`{"type":"payment.succeeded","timestamp":"2026-12-25T08:00:00Z","data":{"appId":"shop","userId":"ada","payment":{"id":"pay_1","customerId":"ada","purpose":"","amount":5,"currency":"USD","status":"","amountRefunded":0,"fee":0,"disputed":false,"stripePaymentIntentId":"pi_1","createTime":"2026-12-25T08:00:00Z","succeedTime":"2026-12-25T08:00:00Z"}}}`},
		{event.Message[any]{Type: event.InvoicePaymentFailed, Timestamp: at, Data: event.InvoiceData{AppID: "shop", UserID: "ada",
			Invoice:      event.Invoice{ID: "inv_1", SubscriptionID: "sub_1", HostedInvoiceURL: "https://x", NextAttemptTime: at, CreateTime: at},
			Subscription: event.Subscription{ID: "sub_1", CustomerID: "ada", PlanID: "pro", CurrentPeriodEnd: at, CreateTime: at, ManageURL: "https://y"}}},
			`{"type":"invoice.payment_failed","timestamp":"2026-12-25T08:00:00Z","data":{"appId":"shop","userId":"ada","invoice":{"id":"inv_1","subscriptionId":"sub_1","amountDue":0,"amountPaid":0,"currency":"","status":"","hostedInvoiceUrl":"https://x","attemptCount":0,"nextAttemptTime":"2026-12-25T08:00:00Z","createTime":"2026-12-25T08:00:00Z"},"subscription":{"id":"sub_1","customerId":"ada","planId":"pro","status":"","currentPeriodEnd":"2026-12-25T08:00:00Z","cancelAtPeriodEnd":false,"createTime":"2026-12-25T08:00:00Z","manageUrl":"https://y"}}}`},
	} {
		if body, err := json.Marshal(c.m); err != nil || string(body) != c.want {
			t.Errorf("body:\n%s\nwant\n%s\n%v", body, c.want, err)
		}
	}
}
