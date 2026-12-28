package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/luminyra/till/internal/adapter/stripe"
	"github.com/luminyra/till/internal/adapter/stripe/stripetest"
)

const secret = "whsec_test_secret"

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestParse(t *testing.T) {
	cfg, err := parse(nil, env(nil), io.Discard)
	if err != nil || cfg.addr != ":12111" || cfg.key != stripetest.SecretKey || cfg.webhookURL != "" || len(cfg.prices) != 0 {
		t.Fatalf("defaults: %+v, %v", cfg, err)
	}
	cfg, err = parse([]string{"-price", "price_team=4900:EUR:year:2", "-public-url", "http://localhost:9"},
		env(map[string]string{"STRIPE_FAKE_PRICES": "price_pro=1500:usd:month, price_once=700:usd",
			"STRIPE_FAKE_WEBHOOK_URL": "http://till/stripe/webhook", "STRIPE_FAKE_WEBHOOK_SECRET": secret}), io.Discard)
	want := []price{{id: "price_pro", amount: 1500, currency: "usd", interval: "month", count: 1},
		{id: "price_once", amount: 700, currency: "usd", count: 1},
		{id: "price_team", amount: 4900, currency: "eur", interval: "year", count: 2}}
	if err != nil || !slices.Equal(cfg.prices, want) || cfg.webhookSecret != secret || cfg.publicURL != "http://localhost:9" {
		t.Fatalf("flags and variables: %+v, %v", cfg, err)
	}
	bad := map[string][]string{
		"live key":       {"-key", "sk_live_abc"},
		"real-like key":  {"-key", "sk_test_" + strings.Repeat("a", 100)},
		"no secret":      {"-webhook-url", "http://till"},
		"public url":     {"-public-url", "localhost"},
		"delay":          {"-webhook-delay", "-1s"},
		"argument":       {"extra"},
		"price name":     {"-price", "pro=1:usd"},
		"price amount":   {"-price", "price_a=0:usd"},
		"price currency": {"-price", "price_a=1:dollars"},
		"price interval": {"-price", "price_a=1:usd:fortnight"},
		"price count":    {"-price", "price_a=1:usd:month:0"},
		"price parts":    {"-price", "price_a=1"},
		"unknown flag":   {"-nope"},
	}
	for name, args := range bad {
		if _, err := parse(args, env(nil), io.Discard); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	if _, err := parse(nil, env(map[string]string{"STRIPE_FAKE_PRICES": "bad"}), io.Discard); err == nil {
		t.Error("bad STRIPE_FAKE_PRICES: want an error")
	}
	if _, err := parse(nil, env(map[string]string{"STRIPE_FAKE_WEBHOOK_DELAY": "soon"}), io.Discard); err == nil {
		t.Error("bad STRIPE_FAKE_WEBHOOK_DELAY: want an error")
	}
	var help bytes.Buffer
	if _, err := parse([]string{"-h"}, env(nil), &help); err == nil || !strings.Contains(help.String(), "NOT Stripe") {
		t.Errorf("help: %q, %v", help.String(), err)
	}
}

// receiver is the webhook endpoint of a test: it checks signatures and
// keeps the events' types and objects.
type receiver struct {
	mu     sync.Mutex
	events []string
	fail   int
}

func (rc *receiver) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	if err := (stripe.Verifier{Secrets: []string{secret}}).Verify(body, r.Header.Get("Stripe-Signature")); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	e, err := stripe.ParseEvent(body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	rc.mu.Lock()
	defer rc.mu.Unlock()
	if rc.fail > 0 {
		rc.fail--
		http.Error(w, "not now", http.StatusServiceUnavailable)
		return
	}
	rc.events = append(rc.events, e.Type+" "+e.Data.Object.Object)
}

// wait waits for the events, in order, and forgets them.
func (rc *receiver) wait(t *testing.T, want ...string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		rc.mu.Lock()
		got := slices.Clone(rc.events)
		if len(got) >= len(want) {
			rc.events = rc.events[len(want):]
		}
		rc.mu.Unlock()
		if len(got) >= len(want) {
			if !slices.Equal(got[:len(want)], want) {
				t.Fatalf("events %q, want %q", got, want)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("events %q, want %q", got, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type harness struct {
	fake   *fake
	srv    *httptest.Server
	rc     *receiver
	client *stripe.Client
	log    *lockedWriter
}

func start(t *testing.T) *harness {
	t.Helper()
	rc := &receiver{}
	hook := httptest.NewServer(rc)
	t.Cleanup(hook.Close)
	logs := &lockedWriter{w: &bytes.Buffer{}}
	f, err := newFake(config{key: stripetest.SecretKey, publicURL: "http://fake.test/", webhookURL: hook.URL, webhookSecret: secret,
		prices: []price{{id: "price_pro", amount: 1500, currency: "usd", interval: "month", count: 1}}},
		slog.New(slog.NewTextHandler(logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	f.retries = []time.Duration{time.Millisecond, time.Millisecond}
	srv := httptest.NewServer(f.handler())
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); f.deliver(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	c, err := stripe.New(stripe.Config{SecretKey: stripetest.SecretKey, BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	return &harness{fake: f, srv: srv, rc: rc, client: c, log: logs}
}

type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(b)
}

// noRedirect is a client that shows redirects.
var noRedirect = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (h *harness) post(t *testing.T, path string, form url.Values) (int, map[string]any) {
	t.Helper()
	resp, err := noRedirect.PostForm(h.srv.URL+path, form)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(body, &out)
	if out == nil {
		out = map[string]any{"body": string(body), "location": resp.Header.Get("Location")}
	}
	return resp.StatusCode, out
}

func (h *harness) get(t *testing.T, path string) (int, string) {
	t.Helper()
	resp, err := http.Get(h.srv.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func method1(m string) url.Values { return url.Values{"payment_method": {m}} }

func TestPaymentIntent(t *testing.T) {
	h := start(t)
	ctx := t.Context()
	pi, err := h.client.CreatePaymentIntent(ctx, stripe.NewParams().Int("amount", 2500).Set("currency", "usd"), "k1")
	if err != nil {
		t.Fatal(err)
	}
	// The payment page, by client secret.
	if code, body := h.get(t, "/pay/"+pi.ClientSecret); code != 200 || !strings.Contains(body, "25.00 USD") || !strings.Contains(body, "Not Stripe") {
		t.Fatalf("pay page: %d %s", code, body)
	}
	if code, body := h.post(t, "/pay/"+pi.ClientSecret, method1(stripetest.CardDeclined)); code != 200 || !strings.Contains(body["body"].(string), "declined") {
		t.Fatalf("decline: %d %v", code, body)
	}
	h.rc.wait(t, "payment_intent.payment_failed payment_intent")
	if code, _ := h.post(t, "/pay/"+pi.ClientSecret, method1(stripetest.CardThreeDS)); code != 200 {
		t.Fatalf("3DS: %d", code)
	}
	h.rc.wait(t, "payment_intent.requires_action payment_intent")
	if code, body := h.get(t, "/pay/"+pi.ClientSecret); code != 200 || !strings.Contains(body, "authenticate") {
		t.Fatalf("3DS page: %d %s", code, body)
	}
	if code, body := h.post(t, "/pay/"+pi.ClientSecret, method1(stripetest.CardVisa)); code != 200 || !strings.Contains(body["body"].(string), "Paid.") {
		t.Fatalf("pay: %d %v", code, body)
	}
	h.rc.wait(t, "payment_intent.succeeded payment_intent")
	if code, _ := h.post(t, "/pay/"+pi.ClientSecret, method1(stripetest.CardVisa)); code != http.StatusConflict {
		t.Fatalf("pay twice: %d", code)
	}
	if code, _ := h.post(t, "/pay/"+pi.ClientSecret, method1("pm_card_unknown")); code != http.StatusBadRequest {
		t.Fatalf("unknown method: %d", code)
	}
	if code, _ := h.get(t, "/pay/pi_missing_secret_x"); code != http.StatusNotFound {
		t.Fatalf("missing page: %d", code)
	}
	if code, _ := h.post(t, "/pay/pi_missing_secret_x", nil); code != http.StatusNotFound {
		t.Fatalf("missing pay: %d", code)
	}

	// Refunds that till makes.
	if _, err := h.client.CreateRefund(ctx, stripe.NewParams().Set("payment_intent", pi.ID).Int("amount", 500), "r1"); err != nil {
		t.Fatal(err)
	}
	h.rc.wait(t, "refund.created refund", "charge.refunded charge")
	// A replay posts nothing more.
	if _, err := h.client.CreateRefund(ctx, stripe.NewParams().Set("payment_intent", pi.ID).Int("amount", 500), "r1"); err != nil {
		t.Fatal(err)
	}

	// The control API, and cancellations that till makes.
	pi2, _ := h.client.CreatePaymentIntent(ctx, stripe.NewParams().Int("amount", 100).Set("currency", "usd"), "k2")
	if code, out := h.post(t, "/fake/payment_intents/"+pi2.ClientSecret+"/confirm", nil); code != 200 || out["status"] != stripe.Succeeded {
		t.Fatalf("confirm: %d %v", code, out)
	}
	h.rc.wait(t, "payment_intent.succeeded payment_intent")
	if code, _ := h.post(t, "/fake/payment_intents/"+pi2.ID+"/confirm", nil); code != http.StatusBadRequest {
		t.Fatalf("confirm twice: %d", code)
	}
	if code, _ := h.post(t, "/fake/payment_intents/pi_missing/confirm", nil); code != http.StatusNotFound {
		t.Fatalf("confirm missing: %d", code)
	}
	if code, _ := h.post(t, "/fake/payment_intents/"+pi2.ID+"/confirm", method1("pm_x")); code != http.StatusBadRequest {
		t.Fatalf("confirm with an unknown method: %d", code)
	}
	pi3, _ := h.client.CreatePaymentIntent(ctx, stripe.NewParams().Int("amount", 100).Set("currency", "usd"), "k3")
	if _, err := h.client.CancelPaymentIntent(ctx, pi3.ID, "c3"); err != nil {
		t.Fatal(err)
	}
	h.rc.wait(t, "payment_intent.canceled payment_intent")
	// till never confirms; a confirmation through the API posts its events
	// all the same.
	pi4, _ := h.client.CreatePaymentIntent(ctx, stripe.NewParams().Int("amount", 100).Set("currency", "usd"), "k4")
	var confirmed stripe.PaymentIntent
	if err := h.client.Post(ctx, "/v1/payment_intents/"+pi4.ID+"/confirm", stripe.NewParams().Set("payment_method", stripetest.CardVisa), "f4", &confirmed); err != nil {
		t.Fatal(err)
	}
	h.rc.wait(t, "payment_intent.succeeded payment_intent")
}

func TestCheckout(t *testing.T) {
	h := start(t)
	ctx := t.Context()
	cs, err := h.client.CreateCheckoutSession(ctx, stripe.NewParams().Set("mode", "payment").
		Int("line_items[0][price_data][unit_amount]", 1999).Set("line_items[0][price_data][currency]", "usd").
		Set("success_url", "http://shop.test/done?cs={CHECKOUT_SESSION_ID}").Set("cancel_url", "http://shop.test/cart"), "s1")
	if err != nil || cs.URL != "http://fake.test/checkout/"+cs.ID {
		t.Fatalf("session %+v, %v", cs, err)
	}
	if code, body := h.get(t, "/checkout/"+cs.ID); code != 200 || !strings.Contains(body, "19.99 USD") || !strings.Contains(body, "http://shop.test/cart") {
		t.Fatalf("checkout page: %d %s", code, body)
	}
	if code, out := h.post(t, "/checkout/"+cs.ID, method1(stripetest.CardDeclined)); code != http.StatusPaymentRequired {
		t.Fatalf("decline: %d %v", code, out)
	}
	h.rc.wait(t, "payment_intent.payment_failed payment_intent")
	code, out := h.post(t, "/checkout/"+cs.ID, method1(stripetest.CardVisa))
	if code != http.StatusSeeOther || out["location"] != "http://shop.test/done?cs="+cs.ID {
		t.Fatalf("pay: %d %v", code, out)
	}
	h.rc.wait(t, "checkout.session.completed checkout.session", "payment_intent.succeeded payment_intent")
	if code, body := h.get(t, "/checkout/"+cs.ID); code != 200 || !strings.Contains(body, "Continue") {
		t.Fatalf("paid page: %d %s", code, body)
	}
	if code, _ := h.post(t, "/checkout/"+cs.ID, method1(stripetest.CardVisa)); code != http.StatusConflict {
		t.Fatalf("pay twice: %d", code)
	}
	if code, _ := h.post(t, "/checkout/"+cs.ID, method1(stripetest.CardThreeDS)); code != http.StatusBadRequest {
		t.Fatalf("3DS on Checkout: %d", code)
	}
	if code, _ := h.get(t, "/checkout/cs_missing"); code != http.StatusNotFound {
		t.Fatalf("missing page: %d", code)
	}
	if code, _ := h.post(t, "/checkout/cs_missing", nil); code != http.StatusNotFound {
		t.Fatalf("missing pay: %d", code)
	}

	// The control API.
	cs2, _ := h.client.CreateCheckoutSession(ctx, stripe.NewParams().Set("mode", "payment").
		Int("line_items[0][price_data][unit_amount]", 500).Set("line_items[0][price_data][currency]", "usd").Set("success_url", "http://x"), "s2")
	if code, out := h.post(t, "/fake/checkout/sessions/"+cs2.ID+"/complete", nil); code != 200 || out["status"] != "complete" {
		t.Fatalf("complete: %d %v", code, out)
	}
	h.rc.wait(t, "checkout.session.completed checkout.session", "payment_intent.succeeded payment_intent")
	if code, _ := h.post(t, "/fake/checkout/sessions/"+cs2.ID+"/complete", nil); code != http.StatusBadRequest {
		t.Fatalf("complete twice: %d", code)
	}
	if code, _ := h.post(t, "/fake/checkout/sessions/"+cs2.ID+"/complete", method1("pm_x")); code != http.StatusBadRequest {
		t.Fatalf("complete with an unknown method: %d", code)
	}
	cs3, _ := h.client.CreateCheckoutSession(ctx, stripe.NewParams().Set("mode", "payment").
		Int("line_items[0][price_data][unit_amount]", 500).Set("line_items[0][price_data][currency]", "usd").Set("success_url", "http://x"), "s3")
	if code, out := h.post(t, "/fake/checkout/sessions/"+cs3.ID+"/expire", nil); code != 200 || out["status"] != "expired" {
		t.Fatalf("expire: %d %v", code, out)
	}
	h.rc.wait(t, "checkout.session.expired checkout.session")
	if code, _ := h.post(t, "/fake/checkout/sessions/"+cs3.ID+"/expire", nil); code != http.StatusBadRequest {
		t.Fatalf("expire twice: %d", code)
	}
	cs4, _ := h.client.CreateCheckoutSession(ctx, stripe.NewParams().Set("mode", "payment").
		Int("line_items[0][price_data][unit_amount]", 500).Set("line_items[0][price_data][currency]", "usd").Set("success_url", "http://x"), "s4")
	if _, err := h.client.ExpireCheckoutSession(ctx, cs4.ID, "e4"); err != nil {
		t.Fatal(err)
	}
	h.rc.wait(t, "checkout.session.expired checkout.session")
}

func TestSubscriptions(t *testing.T) {
	h := start(t)
	ctx := t.Context()
	cus, err := h.client.CreateCustomer(ctx, stripe.NewParams(), "c1")
	if err != nil {
		t.Fatal(err)
	}
	sub, err := h.client.CreateSubscription(ctx, stripe.NewParams().Set("customer", cus.ID).Set("items[0][price]", "price_pro").
		Set("payment_behavior", "default_incomplete").Expand("latest_invoice.confirmation_secret"), "sub1")
	if err != nil {
		t.Fatal(err)
	}
	h.rc.wait(t, "customer.subscription.created subscription", "invoice.finalized invoice")
	_, intent := h.fake.stripe.LatestInvoice(sub.ID)
	if code, out := h.post(t, "/fake/payment_intents/"+intent+"/confirm", nil); code != 200 || out["subscription"] != sub.ID {
		t.Fatalf("pay the first invoice: %d %v", code, out)
	}
	h.rc.wait(t, "payment_intent.succeeded payment_intent", "invoice.paid invoice", "customer.subscription.updated subscription")
	// The next period, charged to the card that paid.
	if code, out := h.post(t, "/fake/subscriptions/"+sub.ID+"/renew", nil); code != 200 || out["status"] != stripe.SubActive {
		t.Fatalf("renew: %d %v", code, out)
	}
	h.rc.wait(t, "invoice.created invoice", "invoice.finalized invoice", "payment_intent.succeeded payment_intent",
		"invoice.paid invoice", "customer.subscription.updated subscription")
	// A declined renewal.
	if code, out := h.post(t, "/fake/subscriptions/"+sub.ID+"/renew", method1(stripetest.CardDeclined)); code != 200 || out["status"] != stripe.SubPastDue {
		t.Fatalf("declined renewal: %d %v", code, out)
	}
	h.rc.wait(t, "invoice.created invoice", "invoice.finalized invoice", "payment_intent.payment_failed payment_intent",
		"invoice.payment_failed invoice", "customer.subscription.updated subscription")
	if code, _ := h.post(t, "/fake/subscriptions/"+sub.ID+"/renew", method1("pm_x")); code != http.StatusBadRequest {
		t.Fatalf("renew with an unknown method: %d", code)
	}
	// Canceled at the period's end, then renewed: it ends.
	if _, err := h.client.UpdateSubscription(ctx, sub.ID, stripe.NewParams().Set("cancel_at_period_end", "true"), "u1"); err != nil {
		t.Fatal(err)
	}
	h.rc.wait(t, "customer.subscription.updated subscription")
	if code, out := h.post(t, "/fake/subscriptions/"+sub.ID+"/renew", nil); code != 200 || out["status"] != stripe.SubCanceled {
		t.Fatalf("renew at the end: %d %v", code, out)
	}
	h.rc.wait(t, "customer.subscription.deleted subscription")
	if code, _ := h.post(t, "/fake/subscriptions/"+sub.ID+"/renew", nil); code != http.StatusBadRequest {
		t.Fatalf("renew an ended one: %d", code)
	}
	if code, _ := h.post(t, "/fake/subscriptions/sub_missing/renew", nil); code != http.StatusNotFound {
		t.Fatalf("renew a missing one: %d", code)
	}

	// A trial, with no card: its renewal is not charged.
	trial, _ := h.client.CreateSubscription(ctx, stripe.NewParams().Set("customer", cus.ID).Set("items[0][price]", "price_pro").
		Set("payment_behavior", "default_incomplete").Int("trial_period_days", 7), "sub2")
	h.rc.wait(t, "customer.subscription.created subscription", "invoice.paid invoice")
	if code, out := h.post(t, "/fake/subscriptions/"+trial.ID+"/renew", nil); code != 200 || out["status"] != stripe.SubTrialing {
		t.Fatalf("renew a trial: %d %v", code, out)
	}
	h.rc.wait(t, "invoice.created invoice", "invoice.finalized invoice", "customer.subscription.updated subscription")
	if code, out := h.post(t, "/fake/subscriptions/"+trial.ID+"/trial_will_end", nil); code != 200 || out["status"] != stripe.SubTrialing {
		t.Fatalf("trial will end: %d %v", code, out)
	}
	h.rc.wait(t, "customer.subscription.trial_will_end subscription")
	if code, _ := h.post(t, "/fake/subscriptions/"+sub.ID+"/trial_will_end", nil); code != 400 {
		t.Fatalf("trial will end, not trialing: %d", code)
	}
	if code, _ := h.post(t, "/fake/subscriptions/sub_nope/trial_will_end", nil); code != 404 {
		t.Fatalf("trial will end, no subscription: %d", code)
	}
	if _, err := h.client.CancelSubscription(ctx, trial.ID, "d2"); err != nil {
		t.Fatal(err)
	}
	h.rc.wait(t, "customer.subscription.deleted subscription")

	// Checkout in subscription mode.
	cs, _ := h.client.CreateCheckoutSession(ctx, stripe.NewParams().Set("mode", "subscription").Set("customer", cus.ID).
		Set("line_items[0][price]", "price_pro").Set("line_items[0][quantity]", "1").Set("success_url", "http://x"), "s1")
	if code, body := h.get(t, "/checkout/"+cs.ID); code != 200 || !strings.Contains(body, "per period") {
		t.Fatalf("subscription page: %d %s", code, body)
	}
	if code, out := h.post(t, "/fake/checkout/sessions/"+cs.ID+"/complete", nil); code != 200 || out["subscription"] == "" {
		t.Fatalf("subscribe: %d %v", code, out)
	}
	h.rc.wait(t, "checkout.session.completed checkout.session", "customer.subscription.created subscription",
		"payment_intent.succeeded payment_intent", "invoice.paid invoice", "customer.subscription.updated subscription")
	csTrial, _ := h.client.CreateCheckoutSession(ctx, stripe.NewParams().Set("mode", "subscription").Set("customer", cus.ID).
		Set("line_items[0][price]", "price_pro").Set("subscription_data[trial_period_days]", "3").Set("success_url", "http://x"), "s2")
	if code, _ := h.post(t, "/fake/checkout/sessions/"+csTrial.ID+"/complete", nil); code != 200 {
		t.Fatalf("subscribe with a trial: %d", code)
	}
	h.rc.wait(t, "checkout.session.completed checkout.session", "customer.subscription.created subscription", "invoice.paid invoice")
}

func TestDelivery(t *testing.T) {
	h := start(t)
	h.rc.mu.Lock()
	h.rc.fail = 2
	h.rc.mu.Unlock()
	pi, _ := h.client.CreatePaymentIntent(t.Context(), stripe.NewParams().Int("amount", 100).Set("currency", "usd"), "k1")
	h.post(t, "/fake/payment_intents/"+pi.ID+"/confirm", nil)
	h.rc.wait(t, "payment_intent.succeeded payment_intent")

	// An endpoint that never takes them: the event is dropped after the
	// retries.
	h.rc.mu.Lock()
	h.rc.fail = 10
	h.rc.mu.Unlock()
	pi2, _ := h.client.CreatePaymentIntent(t.Context(), stripe.NewParams().Int("amount", 100).Set("currency", "usd"), "k2")
	h.post(t, "/fake/payment_intents/"+pi2.ID+"/confirm", nil)
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(h.logString(), "event dropped") {
		if time.Now().After(deadline) {
			t.Fatalf("no event dropped: %s", h.logString())
		}
		time.Sleep(10 * time.Millisecond)
	}

	// A real-looking key is refused and logged.
	req, _ := http.NewRequest(http.MethodGet, h.srv.URL+"/v1/payment_intents/"+pi.ID, nil)
	req.Header.Set("Authorization", "Bearer sk_live_123")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(h.logString(), "real Stripe key") {
		t.Fatalf("live key: %d %s", resp.StatusCode, h.logString())
	}

	// Pages that are no API.
	if code, body := h.get(t, "/"); code != 200 || !strings.Contains(body, "stripe-fake") {
		t.Fatalf("home: %d", code)
	}
	if code, _ := h.get(t, "/healthz"); code != 200 {
		t.Fatalf("healthz: %d", code)
	}
}

func (h *harness) logString() string {
	h.log.mu.Lock()
	defer h.log.mu.Unlock()
	return h.log.w.(*bytes.Buffer).String()
}

func TestNoWebhook(t *testing.T) {
	f, err := newFake(config{key: stripetest.SecretKey, publicURL: "http://fake.test"}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	f.emit(event{typ: "payment_intent.succeeded", object: "pi_1"})
	if len(f.events) != 0 {
		t.Fatal("events queued without a webhook URL")
	}
	f.cfg.webhookURL = "http://127.0.0.1:1"
	f.events = make(chan event)
	f.emit(event{typ: "payment_intent.succeeded", object: "pi_1"}) // full: dropped
	if code, err := deliver(t.Context(), http.DefaultClient, "://bad", secret, nil); err == nil {
		t.Fatalf("bad URL: %d", code)
	}
	if objectID(json.RawMessage(`{"id":"in_1"}`)) != "in_1" || objectID(json.RawMessage(`"in_2"`)) != "in_2" {
		t.Fatal("objectID")
	}
}

func TestRun(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	ready := make(chan string, 1)
	done := make(chan error, 1)
	var stderr lockedWriter
	stderr.w = io.Discard
	go func() {
		done <- run(ctx, []string{"-addr", "127.0.0.1:0", "-price", "price_pro=1500:usd:month"}, env(nil), &stderr, ready)
	}()
	addr := <-ready
	c, err := stripe.New(stripe.Config{SecretKey: stripetest.SecretKey, BaseURL: "http://" + addr})
	if err != nil {
		t.Fatal(err)
	}
	if p, err := c.Price(t.Context(), "price_pro"); err != nil || p.UnitAmount != 1500 {
		t.Fatalf("price %+v, %v", p, err)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), []string{"-key", "sk_live_x"}, env(nil), io.Discard, nil); err == nil {
		t.Fatal("a live key: want an error")
	}
	if err := run(t.Context(), []string{"-addr", "bad:address:here"}, env(nil), io.Discard, nil); err == nil {
		t.Fatal("a bad address: want an error")
	}
}

func TestDisputesAndPayouts(t *testing.T) {
	h := start(t)
	open := h.fake.stripe.NewIntent(1000, "usd", nil)
	for path, want := range map[string]int{
		"/fake/payment_intents/pi_no/dispute":                    http.StatusNotFound,
		"/fake/payment_intents/" + open + "/dispute":             http.StatusBadRequest,
		"/fake/payment_intents/pi_no/dispute/close?status=won":   http.StatusNotFound,
		"/fake/payment_intents/pi_no/dispute/close?status=maybe": http.StatusBadRequest,
		"/fake/payouts?amount=0&currency=usd":                    http.StatusBadRequest,
		"/fake/payouts?amount=1&currency=dollars":                http.StatusBadRequest,
	} {
		if status, body := h.post(t, path, nil); status != want {
			t.Errorf("%s: %d %v, want %d", path, status, body, want)
		}
	}
	for _, outcome := range []string{"won", "lost"} {
		pi := h.fake.stripe.NewIntent(1000, "usd", nil)
		h.fake.stripe.Pay(pi, stripetest.CardVisa)
		status, d := h.post(t, "/fake/payment_intents/"+pi+"/dispute", nil)
		if status != http.StatusOK || d["status"] != "needs_response" || d["payment_intent"] != pi {
			t.Fatalf("dispute: %d %v", status, d)
		}
		h.rc.wait(t, "charge.dispute.created dispute")
		if status, _ := h.post(t, "/fake/payment_intents/"+pi+"/dispute", nil); status != http.StatusBadRequest {
			t.Errorf("disputed twice: %d", status)
		}
		closing := "/fake/payment_intents/" + pi + "/dispute/close"
		if status, d := h.post(t, closing, url.Values{"status": {outcome}}); status != http.StatusOK || d["status"] != outcome {
			t.Fatalf("close: %d %v", status, d)
		}
		h.rc.wait(t, "charge.dispute.closed dispute")
		if status, _ := h.post(t, closing, url.Values{"status": {outcome}}); status != http.StatusBadRequest {
			t.Errorf("closed twice: %d", status)
		}
	}
	if status, _ := h.post(t, "/fake/payouts", url.Values{"amount": {"500"}, "currency": {"USD"}}); status != http.StatusOK {
		t.Fatalf("payout: %d", status)
	}
	page, err := h.client.BalanceTransactions(t.Context(), time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, bt := range slices.Backward(page) {
		got = append(got, fmt.Sprintf("%s %d", bt.Type, bt.Net))
	}
	want := []string{"charge 941", "adjustment -2500", "adjustment 1000", "charge 941", "adjustment -2500", "payout -500"}
	if !slices.Equal(got, want) {
		t.Errorf("balance %q, want %q", got, want)
	}
}

// A payment outlives a restart, with -state.
func TestState(t *testing.T) {
	file := t.TempDir() + "/state.json"
	cfg := config{key: stripetest.SecretKey, publicURL: "http://fake.test", stateFile: file}
	f, err := newFake(cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	pi := f.stripe.NewIntent(1000, "usd", nil)
	rec := httptest.NewRecorder()
	f.handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/fake/payment_intents/"+pi+"/confirm", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("confirm: %d %s", rec.Code, rec.Body)
	}
	if f, err = newFake(cfg, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	if got, err := f.stripe.LookupIntent(pi); err != nil || got.Status != stripe.Succeeded {
		t.Fatalf("after a restart: %+v, %v", got, err)
	}
	if err := os.WriteFile(file, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), []string{"-addr", "127.0.0.1:0", "-state", file}, env(nil), io.Discard, nil); err == nil {
		t.Fatal("a broken state: want an error")
	}
}
