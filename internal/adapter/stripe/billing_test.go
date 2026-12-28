package stripe_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/luminyra/till/internal/adapter/stripe"
)

// Stripe's API versions before basil (2025-03-31) put the period on the
// subscription, and the subscription and intent on the invoice.
func TestLegacyShapes(t *testing.T) {
	var sub stripe.Subscription
	err := json.Unmarshal([]byte(`{"id":"sub_1","status":"active","customer":{"id":"cus_1","object":"customer"},
		"current_period_start":100,"current_period_end":200,
		"items":{"data":[{"id":"si_1","price":"price_1"}]},
		"latest_invoice":{"id":"in_1","status":"paid","subscription":"sub_1","payment_intent":{"id":"pi_1"},
			"period_start":100,"period_end":200,"amount_paid":1500}}`), &sub)
	if err != nil {
		t.Fatal(err)
	}
	if sub.Customer != "cus_1" || sub.CurrentPeriodStart != 100 || sub.CurrentPeriodEnd != 200 || sub.Item != "si_1" || sub.Price != "price_1" {
		t.Fatalf("subscription %+v", sub)
	}
	inv := sub.LatestInvoice
	if inv == nil || inv.Subscription != "sub_1" || inv.PaymentIntent != "pi_1" || inv.PeriodEnd != 200 {
		t.Fatalf("invoice %+v", inv)
	}
	// An unexpanded latest invoice is its ID alone.
	var bare stripe.Subscription
	if err := json.Unmarshal([]byte(`{"id":"sub_2","latest_invoice":"in_2"}`), &bare); err != nil ||
		bare.LatestInvoice == nil || bare.LatestInvoice.ID != "in_2" || bare.LatestInvoice.Status != "" {
		t.Fatalf("unexpanded invoice %+v, %v", bare.LatestInvoice, err)
	}
	if err := json.Unmarshal([]byte(`{"id":"sub_2","latest_invoice":null}`), &bare); err != nil || bare.LatestInvoice != nil {
		t.Fatalf("null invoice %+v, %v", bare.LatestInvoice, err)
	}
}

func TestInvoicePayments(t *testing.T) {
	var inv stripe.Invoice
	err := json.Unmarshal([]byte(`{"id":"in_1","status":"paid",
		"parent":{"type":"subscription_details","subscription_details":{"subscription":"sub_1"}},
		"status_transitions":{"paid_at":300},"confirmation_secret":{"client_secret":"pi_2_secret"},
		"payments":{"data":[
			{"status":"canceled","payment":{"type":"payment_intent","payment_intent":"pi_1"}},
			{"status":"paid","payment":{"type":"payment_intent","payment_intent":"pi_2"}}]}}`), &inv)
	if err != nil {
		t.Fatal(err)
	}
	if inv.Subscription != "sub_1" || inv.PaidAt != 300 || inv.ClientSecret != "pi_2_secret" || inv.PaymentIntent != "pi_2" {
		t.Fatalf("invoice %+v", inv)
	}
	var open stripe.Invoice
	if err := json.Unmarshal([]byte(`{"id":"in_2","payments":{"data":[{"status":"open","payment":{"type":"payment_intent","payment_intent":"pi_3"}}]}}`), &open); err != nil || open.PaymentIntent != "pi_3" {
		t.Fatalf("open invoice %+v, %v", open, err)
	}
}

// An invoice says whether it is for a period, or for a change within it.
func TestInvoiceBills(t *testing.T) {
	for name, c := range map[string]struct {
		doc  string
		want bool
	}{
		"the period":                      {`{"lines":{"data":[{"period":{"start":100,"end":200}}]}}`, true},
		"after what a change added":       {`{"lines":{"data":[{"period":{"start":50,"end":100},"parent":{"subscription_item_details":{"proration":true}}},{"period":{"start":100,"end":200}}]}}`, true},
		"a change at the period's start":  {`{"billing_reason":"subscription_update","created":100,"lines":{"data":[{"period":{"start":100,"end":200},"parent":{"subscription_item_details":{"proration":true}}}]}}`, false},
		"the same as an invoice item":     {`{"lines":{"data":[{"period":{"start":100,"end":200},"parent":{"invoice_item_details":{"proration":true}}}]}}`, false},
		"the same in the older shape":     {`{"lines":{"data":[{"period":{"start":100,"end":200},"proration":true}]}}`, false},
		"the period before":               {`{"billing_reason":"subscription_cycle","created":10,"lines":{"data":[{"period":{"start":10,"end":100}}]}}`, false},
		"a renewal whose line is further": {`{"billing_reason":"subscription_cycle","created":101,"lines":{"data":[{"period":{"start":50,"end":100},"proration":true}]}}`, true},
		"by hand":                         {`{"billing_reason":"manual","created":150,"lines":{"data":[]}}`, false},
	} {
		var inv stripe.Invoice
		if err := json.Unmarshal([]byte(c.doc), &inv); err != nil || inv.Bills(100, 200) != c.want {
			t.Errorf("%s: %v, %v", name, inv.Bills(100, 200), err)
		}
	}
}

// TestCustomerPages reads what a customer has at Stripe over several pages.
func TestCustomerPages(t *testing.T) {
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		asked = append(asked, r.URL.Path+" "+q.Get("starting_after"))
		if q.Get("customer") != "cus_1" || q.Get("limit") != "100" {
			t.Errorf("query %v", q)
		}
		if q.Get("starting_after") == "" {
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"x_1"},{"id":"x_2"}],"has_more":true}`))
			return
		}
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"x_3"}],"has_more":false}`))
	}))
	defer srv.Close()
	c, err := stripe.New(stripe.Config{SecretKey: "sk_test_x", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	items, err := c.PendingInvoiceItems(t.Context(), "cus_1")
	if err != nil || !slices.Equal(items, []string{"x_1", "x_2", "x_3"}) {
		t.Fatalf("items %v, %v", items, err)
	}
	if subs, err := c.LiveSubscriptions(t.Context(), "cus_1"); err != nil || len(subs) != 3 || subs[2].ID != "x_3" {
		t.Fatalf("subscriptions %v, %v", subs, err)
	}
	if sessions, err := c.OpenCheckoutSessions(t.Context(), "cus_1"); err != nil || len(sessions) != 3 {
		t.Fatalf("sessions %v, %v", sessions, err)
	}
	if invoices, err := c.OpenInvoices(t.Context(), "cus_1"); err != nil || len(invoices) != 3 {
		t.Fatalf("invoices %v, %v", invoices, err)
	}
	if want := "/v1/invoiceitems x_2"; len(asked) != 8 || asked[1] != want {
		t.Fatalf("asked %q; want %s second", asked, want)
	}
}
