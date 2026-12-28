package stripe_test

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/luminyra/till/internal/adapter/stripe"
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

// TestLiveSubscription subscribes a new customer to a new monthly price in
// Stripe's test mode, as till does, pays the first invoice with a test
// card, and cancels the subscription.
func TestLiveSubscription(t *testing.T) {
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
	var created stripe.Price
	if err := c.Post(ctx, "/v1/prices", stripe.NewParams().Int("unit_amount", 1500).Set("currency", "usd").
		Set("recurring[interval]", "month").Set("product_data[name]", "till live "+run), "till-live-price:"+run, &created); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = c.Post(context.Background(), "/v1/prices/"+created.ID, stripe.NewParams().Set("active", "false"), "", &stripe.Price{})
	})
	price, err := c.Price(ctx, created.ID)
	if err != nil || price.Recurring == nil || price.Recurring.Interval != "month" || price.UnitAmount != 1500 || !price.Active {
		t.Fatalf("price %+v, %v", price, err)
	}
	cus, err := c.CreateCustomer(ctx, stripe.NewParams().Metadata("metadata", map[string]string{"till_customer": "live-" + run}), "till-live-customer:"+run)
	if err != nil {
		t.Fatal(err)
	}
	sub, err := c.CreateSubscription(ctx, stripe.NewParams().Set("customer", cus.ID).Set("items[0][price]", price.ID).
		Set("payment_behavior", "default_incomplete").Set("payment_settings[save_default_payment_method]", "on_subscription").
		Metadata("metadata", map[string]string{"till_subscription": "live-" + run}), "till-live-subscription:"+run)
	if err != nil {
		t.Fatal(err)
	}
	inv := sub.LatestInvoice
	if sub.Status != stripe.SubIncomplete || sub.Customer != cus.ID || sub.Item == "" || sub.Price != price.ID ||
		sub.CurrentPeriodEnd <= sub.CurrentPeriodStart || inv == nil || inv.ClientSecret == "" || inv.Subscription != sub.ID {
		t.Fatalf("subscription %+v, invoice %+v", sub, inv)
	}
	intent := inv.PaymentIntent
	if intent == "" {
		// The client secret is the intent's: pi_..._secret_...
		intent, _, _ = strings.Cut(inv.ClientSecret, "_secret_")
	}
	if err := c.Post(ctx, "/v1/payment_intents/"+intent+"/confirm", stripe.NewParams().Set("payment_method", "pm_card_visa"), "till-live-sub-confirm:"+run, &stripe.PaymentIntent{}); err != nil {
		t.Fatal(err)
	}
	paid, err := c.Invoice(ctx, inv.ID)
	if err != nil || paid.Status != stripe.InvoicePaid || paid.AmountPaid != 1500 || paid.PaymentIntent != intent || paid.PaidAt == 0 {
		t.Fatalf("invoice %+v, %v", paid, err)
	}
	invoices, err := c.InvoicesOfIntent(ctx, intent)
	if err != nil || len(invoices) != 1 || invoices[0] != inv.ID {
		t.Fatalf("invoices of the intent %v, %v", invoices, err)
	}
	active, err := c.Subscription(ctx, sub.ID)
	if err != nil || active.Status != stripe.SubActive || active.LatestInvoice == nil || active.LatestInvoice.ID != inv.ID {
		t.Fatalf("active %+v, %v", active, err)
	}
	ending, err := c.UpdateSubscription(ctx, sub.ID, stripe.NewParams().Set("cancel_at_period_end", "true"), "")
	if err != nil || !ending.CancelAtPeriodEnd {
		t.Fatalf("cancel at period end %+v, %v", ending, err)
	}
	ended, err := c.CancelSubscription(ctx, sub.ID, "")
	if err != nil || ended.Status != stripe.SubCanceled || ended.CanceledAt == 0 {
		t.Fatalf("canceled %+v, %v", ended, err)
	}
}
