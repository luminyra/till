package stripe_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/luminyra/resil"
	"github.com/luminyra/till/internal/adapter/stripe"
	"github.com/luminyra/till/internal/adapter/stripe/stripetest"
)

func TestNew(t *testing.T) {
	if _, err := stripe.New(stripe.Config{}); err == nil {
		t.Fatal("New without a key: want an error")
	}
	if _, err := stripe.New(stripe.Config{SecretKey: "sk_test_x", BaseURL: "://bad"}); err == nil {
		t.Fatal("New with a bad URL: want an error")
	}
	if _, err := stripe.New(stripe.Config{SecretKey: "sk_test_x", Retry: resil.Retry{Attempts: -1}}); err == nil {
		t.Fatal("New with a bad retry: want an error")
	}
	if _, err := stripe.New(stripe.Config{SecretKey: "sk_test_x"}); err != nil {
		t.Fatal(err)
	}
}

func TestIntentLifecycle(t *testing.T) {
	fake := stripetest.New()
	defer fake.Close()
	c := fake.Client()
	ctx := t.Context()
	p := stripe.NewParams().Int("amount", 2000).Set("currency", "usd").Set("description", "").
		Set("automatic_payment_methods[enabled]", "true").Metadata("metadata", map[string]string{"order": "42"})
	pi, err := c.CreatePaymentIntent(ctx, p, "key-1")
	if err != nil {
		t.Fatal(err)
	}
	if pi.Status != stripe.RequiresPaymentMethod || pi.Amount != 2000 || pi.Metadata["order"] != "42" || !strings.HasPrefix(pi.ClientSecret, pi.ID+"_secret_") {
		t.Fatalf("created %+v", pi)
	}
	// The same key and parameters replay the answer.
	again, err := c.CreatePaymentIntent(ctx, p, "key-1")
	if err != nil || again.ID != pi.ID {
		t.Fatalf("replay = %s, %v; want %s", again.ID, err, pi.ID)
	}
	// Other parameters under the key are refused for good.
	_, err = c.CreatePaymentIntent(ctx, stripe.NewParams().Int("amount", 1).Set("currency", "usd"), "key-1")
	var se *stripe.Error
	if !errors.As(err, &se) || se.Type != "idempotency_error" || se.Temporary() {
		t.Fatalf("reused key: %v", err)
	}

	var confirmed stripe.PaymentIntent
	if err := c.Post(ctx, "/v1/payment_intents/"+pi.ID+"/confirm", stripe.NewParams().Set("payment_method", stripetest.CardVisa), "", &confirmed); err != nil {
		t.Fatal(err)
	}
	got, err := c.PaymentIntent(ctx, pi.ID)
	if err != nil {
		t.Fatal(err)
	}
	ch := got.LatestCharge
	if got.Status != stripe.Succeeded || ch == nil || ch.BalanceTransaction == nil || ch.BalanceTransaction.Fee != 2000*29/1000+30 {
		t.Fatalf("paid intent %+v, charge %+v", got, ch)
	}
	if bt := ch.BalanceTransaction; bt.Net != bt.Amount-bt.Fee || bt.Source != ch.ID || bt.Type != "charge" {
		t.Fatalf("balance transaction %+v", bt)
	}
	if _, err := c.CancelPaymentIntent(ctx, pi.ID, "cancel-1"); err == nil {
		t.Fatal("canceling a paid intent: want an error")
	}

	r, err := c.CreateRefund(ctx, stripe.NewParams().Set("payment_intent", pi.ID).Int("amount", 500).Set("reason", "requested_by_customer"), "refund-1")
	if err != nil || r.Status != "succeeded" || r.Amount != 500 || r.PaymentIntent != pi.ID || r.Charge != ch.ID {
		t.Fatalf("refund %+v, %v", r, err)
	}
	if read, err := c.Refund(ctx, r.ID); err != nil || read.ID != r.ID {
		t.Fatalf("read refund %+v, %v", read, err)
	}
	if _, err := c.CreateRefund(ctx, stripe.NewParams().Set("payment_intent", pi.ID).Int("amount", 5000), "refund-2"); err == nil {
		t.Fatal("refunding too much: want an error")
	}
	if _, err := c.Refund(ctx, "re_missing"); !stripe.IsNotFound(err) {
		t.Fatalf("missing refund: %v", err)
	}
}

func TestDeclined(t *testing.T) {
	fake := stripetest.New()
	defer fake.Close()
	c := fake.Client()
	ctx := t.Context()
	pi, err := c.CreatePaymentIntent(ctx, stripe.NewParams().Int("amount", 100).Set("currency", "usd"), "")
	if err != nil {
		t.Fatal(err)
	}
	err = c.Post(ctx, "/v1/payment_intents/"+pi.ID+"/confirm", stripe.NewParams().Set("payment_method", stripetest.CardDeclined), "", &pi)
	var se *stripe.Error
	if !errors.As(err, &se) || se.Status != http.StatusPaymentRequired || se.Code != "card_declined" || se.DeclineCode != "generic_decline" {
		t.Fatalf("declined: %v", err)
	}
	got, err := c.PaymentIntent(ctx, pi.ID)
	if err != nil || got.LastPaymentError == nil || got.LastPaymentError.Code != "card_declined" || got.Status != stripe.RequiresPaymentMethod {
		t.Fatalf("declined intent %+v, %v", got, err)
	}
	if got.LatestCharge == nil || got.LatestCharge.BalanceTransaction != nil {
		t.Fatalf("a declined charge moves no money: %+v", got.LatestCharge)
	}
	canceled, err := c.CancelPaymentIntent(ctx, pi.ID, "")
	if err != nil || canceled.Status != stripe.Canceled {
		t.Fatalf("cancel %+v, %v", canceled, err)
	}
	if _, err := c.PaymentIntent(ctx, "pi_missing"); !stripe.IsNotFound(err) {
		t.Fatalf("missing intent: %v", err)
	}
}

func TestCheckoutSession(t *testing.T) {
	fake := stripetest.New()
	defer fake.Close()
	c := fake.Client()
	ctx := t.Context()
	p := stripe.NewParams().Set("mode", "payment").Set("line_items[0][price_data][currency]", "usd").
		Int("line_items[0][price_data][unit_amount]", 1500).Int("line_items[0][quantity]", 1).
		Set("success_url", "https://shop.example/ok").Set("client_reference_id", "pay_1").
		Metadata("payment_intent_data[metadata]", map[string]string{"till_payment": "pay_1"})
	cs, err := c.CreateCheckoutSession(ctx, p, "cs-1")
	if err != nil || cs.Status != "open" || !strings.HasPrefix(cs.URL, "https://checkout.stripe.com/") || cs.PaymentIntent != "" {
		t.Fatalf("session %+v, %v", cs, err)
	}
	piID := fake.Complete(cs.ID, stripetest.CardVisa)
	got, err := c.CheckoutSession(ctx, cs.ID)
	if err != nil || got.Status != "complete" || got.PaymentStatus != "paid" || got.PaymentIntent != piID || got.ClientReferenceID != "pay_1" {
		t.Fatalf("completed %+v, %v", got, err)
	}
	if pi, _ := c.PaymentIntent(ctx, piID); pi.Metadata["till_payment"] != "pay_1" {
		t.Fatalf("intent metadata %v", pi.Metadata)
	}
	if _, err := c.ExpireCheckoutSession(ctx, cs.ID, ""); err == nil {
		t.Fatal("expiring a complete session: want an error")
	}
	open, err := c.CreateCheckoutSession(ctx, p, "cs-2")
	if err != nil {
		t.Fatal(err)
	}
	if expired, err := c.ExpireCheckoutSession(ctx, open.ID, ""); err != nil || expired.Status != "expired" || expired.URL != "" {
		t.Fatalf("expire %+v, %v", expired, err)
	}
	if _, err := c.CheckoutSession(ctx, "cs_missing"); !stripe.IsNotFound(err) {
		t.Fatalf("missing session: %v", err)
	}
}

func TestBalanceTransactionsPages(t *testing.T) {
	fake := stripetest.New()
	defer fake.Close()
	day := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	fake.Now = func() time.Time { return day }
	for range 230 {
		fake.Payout(100, "usd")
	}
	fake.Now = func() time.Time { return day.AddDate(0, 0, 1) }
	fake.Payout(1, "usd")
	from := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	txns, err := fake.Client().BalanceTransactions(t.Context(), from, from.AddDate(0, 0, 1))
	if err != nil || len(txns) != 230 {
		t.Fatalf("got %d, %v; want 230", len(txns), err)
	}
	seen := map[string]bool{}
	for _, bt := range txns {
		if seen[bt.ID] || bt.Net != -100 || bt.Type != "payout" {
			t.Fatalf("transaction %+v", bt)
		}
		seen[bt.ID] = true
	}
}

func TestRetries(t *testing.T) {
	fake := stripetest.New()
	defer fake.Close()
	c := fake.Client()
	ctx := t.Context()
	fake.Fail("/v1/payment_intents", http.StatusInternalServerError, "api_error", "", "boom", 2)
	pi, err := c.CreatePaymentIntent(ctx, stripe.NewParams().Int("amount", 100).Set("currency", "usd"), "retry-1")
	if err != nil {
		t.Fatalf("after two failures: %v", err)
	}
	reqs := fake.Requests()
	if len(reqs) != 3 || reqs[0].IdempotencyKey != "retry-1" || reqs[2].IdempotencyKey != "retry-1" {
		t.Fatalf("requests %+v", reqs)
	}
	fake.Fail("/v1/payment_intents", http.StatusTooManyRequests, "rate_limit_error", "rate_limit", "slow down", 5)
	_, err = c.PaymentIntent(ctx, pi.ID)
	var se *stripe.Error
	if !errors.As(err, &se) || !se.Temporary() || se.RequestID == "" || !strings.Contains(se.Error(), "rate_limit") {
		t.Fatalf("rate limited: %v", err)
	}
	// A refusal is not retried.
	fake.Fail("/v1/refunds", http.StatusBadRequest, "invalid_request_error", "charge_disputed", "disputed", 1)
	before := len(fake.Requests())
	if _, err := c.CreateRefund(ctx, stripe.NewParams().Set("payment_intent", pi.ID), ""); err == nil {
		t.Fatal("want an error")
	}
	if n := len(fake.Requests()) - before; n != 1 {
		t.Fatalf("a refusal was sent %d times", n)
	}
}

func TestTransportErrors(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.URL.Path {
		case "/v1/refunds/re_garbled":
			_, _ = w.Write([]byte("{"))
		case "/v1/refunds/re_plain":
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("bad gateway"))
		case "/v1/refunds/re_version":
			_, _ = fmt.Fprintf(w, `{"id":"re_version","status":%q}`, r.Header.Get("Stripe-Version"))
		}
	}))
	defer srv.Close()
	c, err := stripe.New(stripe.Config{SecretKey: "sk_test_x", BaseURL: srv.URL + "/", APIVersion: "2026-11-17.clover",
		Retry: resil.Retry{Attempts: 2, Delay: time.Millisecond}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if _, err := c.Refund(ctx, "re_garbled"); err == nil || calls.Load() != 1 {
		t.Fatalf("garbled body: %v after %d calls; want one call", err, calls.Load())
	}
	calls.Store(0)
	_, err = c.Refund(ctx, "re_plain")
	var se *stripe.Error
	if !errors.As(err, &se) || se.Status != http.StatusBadGateway || calls.Load() != 2 || se.Error() != "stripe: 502 error" {
		t.Fatalf("plain 502: %v after %d calls", err, calls.Load())
	}
	if r, err := c.Refund(ctx, "re_version"); err != nil || r.Status != "2026-11-17.clover" {
		t.Fatalf("Stripe-Version: %+v, %v", r, err)
	}
	srv.Close()
	if _, err := c.Refund(ctx, "re_x"); err == nil {
		t.Fatal("closed server: want an error")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := c.Refund(canceled, "re_x"); err == nil {
		t.Fatal("canceled context: want an error")
	}
	if _, err := c.Refund(ctx, "re\x7f"); err == nil {
		t.Fatal("bad ID: want an error")
	}
}

// sign computes a v1 signature as Stripe documents it, apart from the
// package's own code.
func sign(secret string, ts int64, payload string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(mac, "%d.%s", ts, payload)
	return hex.EncodeToString(mac.Sum(nil))
}

func TestVerify(t *testing.T) {
	const payload = `{"id":"evt_1","object":"event","type":"payment_intent.succeeded","data":{"object":{"id":"pi_1","object":"payment_intent"}}}`
	now := time.Unix(1_765_000_000, 0)
	ts := now.Unix()
	v := stripe.Verifier{Secrets: []string{"whsec_new", "whsec_old"}, Now: func() time.Time { return now }}
	ok := []string{
		fmt.Sprintf("t=%d,v1=%s", ts, sign("whsec_new", ts, payload)),
		// Signed with the old secret while it rolls.
		fmt.Sprintf("t=%d,v1=%s", ts, sign("whsec_old", ts, payload)),
		// Several signatures, one of them good, and a v0 to ignore.
		fmt.Sprintf("t=%d,v1=%s,v1=%s,v0=abc", ts, sign("whsec_other", ts, payload), sign("whsec_new", ts, payload)),
		// Four minutes old, within the tolerance.
		fmt.Sprintf("t=%d, v1=%s", ts-240, sign("whsec_new", ts-240, payload)),
		stripe.SignatureHeaderValue(now, []byte(payload), "whsec_old"),
	}
	for _, h := range ok {
		if err := v.Verify([]byte(payload), h); err != nil {
			t.Errorf("Verify(%q) = %v", h, err)
		}
	}
	bad := []string{
		"",
		"garbage",
		fmt.Sprintf("t=%d", ts),
		fmt.Sprintf("v1=%s", sign("whsec_new", ts, payload)),
		fmt.Sprintf("t=x,v1=%s", sign("whsec_new", ts, payload)),
		fmt.Sprintf("t=%d,v1=%s", ts, sign("whsec_other", ts, payload)),
		fmt.Sprintf("t=%d,v1=nothex", ts),
		// Six minutes old, or from the future.
		fmt.Sprintf("t=%d,v1=%s", ts-360, sign("whsec_new", ts-360, payload)),
		fmt.Sprintf("t=%d,v1=%s", ts+360, sign("whsec_new", ts+360, payload)),
		// The signature of another timestamp.
		fmt.Sprintf("t=%d,v1=%s", ts, sign("whsec_new", ts-1, payload)),
	}
	for _, h := range bad {
		if err := v.Verify([]byte(payload), h); !errors.Is(err, stripe.ErrSignature) {
			t.Errorf("Verify(%q) = %v; want ErrSignature", h, err)
		}
	}
	if err := v.Verify([]byte(payload+" "), ok[0]); !errors.Is(err, stripe.ErrSignature) {
		t.Errorf("altered payload: %v", err)
	}
	if err := (stripe.Verifier{}).Verify([]byte(payload), ok[0]); !errors.Is(err, stripe.ErrSignature) {
		t.Errorf("no secrets: %v", err)
	}
	long := stripe.Verifier{Secrets: []string{"whsec_new"}, Tolerance: time.Hour, Now: v.Now}
	if err := long.Verify([]byte(payload), fmt.Sprintf("t=%d,v1=%s", ts-1800, sign("whsec_new", ts-1800, payload))); err != nil {
		t.Errorf("within a longer tolerance: %v", err)
	}
	// The real clock.
	if err := (stripe.Verifier{Secrets: []string{"s"}}).Verify([]byte(payload), stripe.SignatureHeaderValue(time.Now(), []byte(payload), "s")); err != nil {
		t.Errorf("now: %v", err)
	}
}

func TestParseEvent(t *testing.T) {
	fake := stripetest.New()
	defer fake.Close()
	c := fake.Client()
	pi, err := c.CreatePaymentIntent(t.Context(), stripe.NewParams().Int("amount", 100).Set("currency", "usd").Metadata("metadata", map[string]string{"till_payment": "pay_1"}), "")
	if err != nil {
		t.Fatal(err)
	}
	fake.Pay(pi.ID, stripetest.CardVisa)
	e, err := stripe.ParseEvent(fake.Event("payment_intent.succeeded", pi.ID))
	if err != nil || e.Type != "payment_intent.succeeded" || e.Data.Object.ID != pi.ID || e.Data.Object.Object != "payment_intent" || e.Data.Object.Metadata["till_payment"] != "pay_1" {
		t.Fatalf("event %+v, %v", e, err)
	}
	charge := fake.Intent(pi.ID).LatestCharge.ID
	e, err = stripe.ParseEvent(fake.Event("charge.refunded", charge))
	if err != nil || e.Data.Object.PaymentIntent != pi.ID || e.Data.Object.Object != "charge" {
		t.Fatalf("charge event %+v, %v", e, err)
	}
	fake.Dispute(pi.ID)
	e, err = stripe.ParseEvent(fake.Event("charge.dispute.created", "du_"+charge[3:]))
	if err != nil || e.Data.Object.Charge != charge || e.Data.Object.Object != "dispute" {
		t.Fatalf("dispute event %+v, %v", e, err)
	}
	expanded := `{"id":"evt_2","type":"charge.dispute.created","data":{"object":{"id":"du_1","object":"dispute","charge":{"id":"ch_1"},"payment_intent":{"id":"pi_2"}}}}`
	if e, err := stripe.ParseEvent([]byte(expanded)); err != nil || e.Data.Object.Charge != "ch_1" || e.Data.Object.PaymentIntent != "pi_2" {
		t.Fatalf("expanded %+v, %v", e, err)
	}
	for _, bad := range []string{`{`, `{"id":"evt_1"}`, `{"id":"evt_1","type":"x","data":{"object":[]}}`} {
		if _, err := stripe.ParseEvent([]byte(bad)); err == nil {
			t.Errorf("ParseEvent(%s): want an error", bad)
		}
	}
}

func TestParams(t *testing.T) {
	p := stripe.NewParams().Set("a", "").Set("b", "x").Int("c", -3).Expand("d", "e").Metadata("metadata", map[string]string{"k": "v"})
	if got := p.Encode(); got != "b=x&c=-3&expand%5B%5D=d&expand%5B%5D=e&metadata%5Bk%5D=v" {
		t.Fatalf("Encode() = %s", got)
	}
	if !stripe.IsNotFound(&stripe.Error{Status: 404}) || stripe.IsNotFound(errors.New("x")) {
		t.Fatal("IsNotFound")
	}
	e := &stripe.Error{Status: 409, Type: "idempotency_error", Code: "idempotency_key_in_use", Message: "busy"}
	if !e.Temporary() || e.Error() != "stripe: 409 idempotency_error idempotency_key_in_use: busy" {
		t.Fatalf("%v temporary=%v", e, e.Temporary())
	}
}

type roundTrip func(*http.Request) *http.Response

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r), nil }

// A rate limit says when to try again: till waits as long, and gives up at
// once when that is longer than a call should last.
func TestRetryAfter(t *testing.T) {
	for name, c := range map[string]struct {
		header string
		calls  int
		waited time.Duration
	}{
		"longer than the backoff":  {"3", 2, 3 * time.Second},
		"shorter than the backoff": {"0", 2, 10 * time.Millisecond},
		"none":                     {"", 2, 10 * time.Millisecond},
		"too long":                 {"60", 1, 0},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				calls := 0
				hc := &http.Client{Transport: roundTrip(func(*http.Request) *http.Response {
					calls++
					if calls == 1 {
						return &http.Response{StatusCode: http.StatusTooManyRequests, Header: http.Header{"Retry-After": {c.header}}, Body: http.NoBody}
					}
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"id":"re_1"}`))}
				})}
				client, err := stripe.New(stripe.Config{SecretKey: "sk_test_x", HTTP: hc, Retry: resil.Retry{Attempts: 3, Delay: 10 * time.Millisecond}})
				if err != nil {
					t.Fatal(err)
				}
				start := time.Now()
				_, err = client.Refund(t.Context(), "re_1")
				if waited := time.Since(start); calls != c.calls || waited != c.waited || (err == nil) != (c.calls == 2) {
					t.Errorf("%d calls after %s: %v; want %d after %s", calls, waited, err, c.calls, c.waited)
				}
				if se, ok := errors.AsType[*stripe.Error](err); err != nil && (!ok || !se.Temporary()) {
					t.Errorf("%v is not temporary", err)
				}
			})
		})
	}
}
