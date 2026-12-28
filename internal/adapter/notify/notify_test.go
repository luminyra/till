package notify_test

import (
	"encoding/json"
	"maps"
	"testing"
	"time"

	"github.com/luminyra/dove"
	"github.com/luminyra/till/event"
	"github.com/luminyra/till/internal/adapter/notify"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/writ"
)

var at = time.Date(2026, 12, 20, 9, 0, 0, 0, time.FixedZone("CST", 8*3600))

func payment() *domain.Payment {
	p := domain.NewPayment("shop", domain.PaymentRequest{Customer: "alice", Purpose: domain.Order, Flow: domain.IntentFlow,
		Amount: 1000, Currency: "USD", IdempotencyKey: "k1", Metadata: map[string]string{"order": "1"}}, at)
	p.Status = domain.Succeeded
	return &p
}

// events records an event of each kind, as the aggregates do.
func events(t *testing.T) []writ.Event {
	t.Helper()
	p := payment()
	p.Tell(event.PaymentSucceeded, at)
	p.TellRefund(event.RefundSucceeded, domain.Refund{ID: "re_1", PaymentID: p.ID(), Amount: 100, Currency: "USD", Status: domain.RefundSucceeded}, at)
	s := domain.NewSubscription("shop", domain.SubscriptionRequest{Customer: "alice", Plan: "pro", Flow: domain.IntentFlow, IdempotencyKey: "k2"}, at)
	s.Tell(event.SubscriptionCreated, at)
	s.TellInvoice(event.InvoicePaid, domain.Invoice{ID: "inv_1", SubscriptionID: s.ID(), Status: domain.InvoicePaid}, p, at)
	s.TellInvoice(event.InvoicePaymentFailed, domain.Invoice{ID: "inv_2", SubscriptionID: s.ID()}, nil, at)
	return append(append(p.PullEvents(), s.PullEvents()...), s.TrialEnding(at))
}

// TestMapper checks that each event becomes the message till publishes: the subject, the key, the ID,
// till's headers and the body.
func TestMapper(t *testing.T) {
	m := notify.Mapper("till.events", true)
	for _, e := range events(t) {
		ev := e.(*domain.Event)
		msgs, err := m(t.Context(), e)
		if err != nil || len(msgs) != 1 {
			t.Fatalf("%s: %v %v", ev.Name, msgs, err)
		}
		msg := msgs[0]
		want := map[string]string{dove.HeaderContentType: "application/json", event.HeaderType: ev.Name, event.HeaderApp: "shop"}
		var key string
		if ev.Subscription != nil {
			key = ev.Subscription.ID()
		} else {
			key = ev.Payment.ID()
		}
		if msg.ID != ev.ID || msg.Topic != "till.events.shop."+ev.Name || msg.Key != key || !maps.Equal(msg.Headers, want) || !msg.Time.Equal(at) {
			t.Fatalf("%s: message %+v", ev.Name, msg)
		}
		body := expected(t, ev)
		if string(msg.Payload) != string(body) {
			t.Fatalf("%s: body\n%s\nwant\n%s", ev.Name, msg.Payload, body)
		}
	}
	if msgs, err := notify.Mapper("p", false)(t.Context(), events(t)[0]); err != nil || msgs != nil {
		t.Fatalf("unpublished %v %v", msgs, err)
	}
	if msgs, err := m(t.Context(), &writ.EventMeta{Name: "other"}); err != nil || msgs != nil {
		t.Fatalf("not till's %v %v", msgs, err)
	}
}

// expected encodes the body of an event of alice, a customer of the shop.
func expected(t *testing.T, e *domain.Event) []byte {
	t.Helper()
	var data any
	switch e.Type() {
	case event.PaymentSucceeded:
		data = event.PaymentData{AppID: "shop", UserID: "alice", Payment: notify.Payment(*e.Payment)}
	case event.RefundSucceeded:
		data = event.RefundData{AppID: "shop", UserID: "alice", Refund: notify.Refund(*e.Refund), Payment: notify.Payment(*e.Payment)}
	case event.SubscriptionCreated, event.SubscriptionTrialEnding:
		data = event.SubscriptionData{AppID: "shop", UserID: "alice", Subscription: notify.Subscription(*e.Subscription)}
	case event.InvoicePaid:
		pay := notify.Payment(*e.Payment)
		data = event.InvoiceData{AppID: "shop", UserID: "alice", Invoice: notify.Invoice(*e.Invoice), Subscription: notify.Subscription(*e.Subscription), Payment: &pay}
	case event.InvoicePaymentFailed:
		data = event.InvoiceData{AppID: "shop", UserID: "alice", Invoice: notify.Invoice(*e.Invoice), Subscription: notify.Subscription(*e.Subscription)}
	default:
		t.Fatalf("event %s", e.Name)
	}
	body, err := json.Marshal(event.Message[any]{Type: e.Type(), Timestamp: at.UTC(), Data: data})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestWebhooksWithoutQueue(t *testing.T) {
	sink := notify.Webhooks(nil, func(string, event.Type) bool { return true })
	if err := sink(t.Context(), events(t)); err != nil {
		t.Fatal(err)
	}
}
