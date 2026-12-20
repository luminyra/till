package notify_test

import (
	"context"
	"encoding/json"
	"maps"
	"testing"
	"time"

	"github.com/luminyra/till/api/event"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/notify"
	"github.com/luminyra/writ"
	"github.com/luminyra/writ/writtest"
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

// TestMapper checks that each event becomes the message till published
// before it staged its events through writ: the subject, the key, the ID,
// till's headers and the body.
func TestMapper(t *testing.T) {
	m := notify.Mapper("till.events", true)
	for _, e := range events(t) {
		ev := e.(*domain.Event)
		msgs, err := m(e)
		if err != nil || len(msgs) != 1 {
			t.Fatalf("%s: %v %v", ev.Name, msgs, err)
		}
		msg := msgs[0]
		want := map[string]string{event.HeaderType: ev.Name, event.HeaderApp: "shop"}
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
	if msgs, err := notify.Mapper("p", false)(events(t)[0]); err != nil || msgs != nil {
		t.Fatalf("unpublished %v %v", msgs, err)
	}
	if msgs, err := m(&writ.EventMeta{Name: "other"}); err != nil || msgs != nil {
		t.Fatalf("not till's %v %v", msgs, err)
	}
}

// expected encodes an event's body as till encoded it before it staged events through writ.
func expected(t *testing.T, e *domain.Event) []byte {
	t.Helper()
	var data any
	switch e.Type() {
	case event.PaymentSucceeded:
		data = event.PaymentData{Payment: notify.Payment(*e.Payment)}
	case event.RefundSucceeded:
		data = event.RefundData{Refund: notify.Refund(*e.Refund), Payment: notify.Payment(*e.Payment)}
	case event.SubscriptionCreated, event.SubscriptionTrialEnding:
		data = event.SubscriptionData{Subscription: notify.Subscription(*e.Subscription)}
	case event.InvoicePaid:
		pay := notify.Payment(*e.Payment)
		data = event.InvoiceData{Invoice: notify.Invoice(*e.Invoice), Subscription: notify.Subscription(*e.Subscription), Payment: &pay}
	case event.InvoicePaymentFailed:
		data = event.InvoiceData{Invoice: notify.Invoice(*e.Invoice), Subscription: notify.Subscription(*e.Subscription)}
	default:
		t.Fatalf("event %s", e.Name)
	}
	body, err := json.Marshal(event.Message[any]{ID: e.ID, Type: e.Type(), App: e.App, Time: at.UTC(), Data: data})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestWebhooksPassesEventsOn(t *testing.T) {
	var rec writtest.Recorder
	all := events(t)
	cmd := writ.NewCommand("test.Tell", writ.Func[int, int](func(ctx context.Context, n int) (int, error) {
		writ.Raise(ctx, all...)
		return n, nil
	}), rec.Middleware(), notify.Webhooks(nil, nil))
	if _, err := cmd.Handle(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	if got := rec.Take(); len(got) != len(all) {
		t.Fatalf("passed on %d of %d", len(got), len(all))
	}
}
