package stripe_test

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/luminyra/till/internal/stripe"
)

// TestLive runs against Stripe's test mode when STRIPE_SECRET_KEY holds a
// sk_test_ key: it pays a PaymentIntent with a test card, refunds part of
// it, and reads the day's balance transactions.
func TestLive(t *testing.T) {
	key := os.Getenv("STRIPE_SECRET_KEY")
	if !strings.HasPrefix(key, "sk_test_") {
		t.Skip("set STRIPE_SECRET_KEY to a test-mode key to run")
	}
	c, err := stripe.New(stripe.Config{SecretKey: key})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	run := time.Now().Format("20060102150405.000000")
	pi, err := c.CreatePaymentIntent(ctx, stripe.NewParams().Int("amount", 1234).Set("currency", "usd").
		Set("automatic_payment_methods[enabled]", "true").Set("automatic_payment_methods[allow_redirects]", "never").
		Metadata("metadata", map[string]string{"till_payment": "live-" + run}), "till-live:"+run)
	if err != nil {
		t.Fatal(err)
	}
	var confirmed stripe.PaymentIntent
	if err := c.Post(ctx, "/v1/payment_intents/"+pi.ID+"/confirm", stripe.NewParams().Set("payment_method", "pm_card_visa"), "till-live-confirm:"+run, &confirmed); err != nil {
		t.Fatal(err)
	}
	got, err := c.PaymentIntent(ctx, pi.ID)
	if err != nil || got.Status != stripe.Succeeded || got.LatestCharge == nil || got.Metadata["till_payment"] != "live-"+run {
		t.Fatalf("paid %+v, %v", got, err)
	}
	r, err := c.CreateRefund(ctx, stripe.NewParams().Set("payment_intent", pi.ID).Int("amount", 234), "till-live-refund:"+run)
	if err != nil || r.Amount != 234 {
		t.Fatalf("refund %+v, %v", r, err)
	}
	from := time.Now().UTC().Truncate(24 * time.Hour)
	if _, err := c.BalanceTransactions(ctx, from, from.Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.PaymentIntent(ctx, "pi_does_not_exist"); !stripe.IsNotFound(err) {
		t.Fatalf("missing: %v", err)
	}
}
