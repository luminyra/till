//go:build integration

package payments_test

import (
	"testing"
	"time"

	"github.com/luminyra/till/internal/adapter/stripe"
	"github.com/luminyra/till/internal/application/payments"
	"github.com/luminyra/till/internal/domain"
)

// Those that wait for one provider do not keep the others from their turn, however
// many they are.
func TestPollerGoesRound(t *testing.T) {
	o := newOperated(t)
	paid := o.paid(backend, "paid", 1000)
	for _, k := range []string{"a", "b", "c"} {
		o.order(backend, k, 1000)
	}
	sub, err := o.subscribe("s", "pro")
	if err != nil {
		t.Fatal(err)
	}
	o.fake.SetKey("sk_test_new")
	for _, k := range []string{"r1", "r2", "r3"} {
		if _, err := o.svc.RefundPayment(o.ctx, backend, payments.RefundRequest{PaymentID: paid.ID(), Amount: 100, IdempotencyKey: k}); err != nil {
			t.Fatal(err)
		}
	}
	// Later than all of these, and not at a provider: it can be canceled.
	o.clock.Add(time.Minute)
	_, _ = o.svc.CreatePayment(o.ctx, backend, domain.PaymentRequest{Customer: "alice", Purpose: domain.Order, Amount: 500, Currency: "USD", IdempotencyKey: "last"})
	last, err := o.store.PaymentByKey(o.ctx, "shop", "last", false)
	if err != nil {
		t.Fatal(err)
	}
	unseen := func(table string) int64 {
		n, err := o.db.Get[int64](o.ctx, `SELECT count(*) FROM `+table+` WHERE checked_at IS NULL`)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	o.clock.Add(time.Hour)
	for range 2 { // of 2 each: enough for all of them.
		if _, err := o.svc.Check(o.ctx, 2); err != nil {
			t.Fatal(err)
		}
	}
	want(t, "payments never looked at", unseen("payments"), 0)
	want(t, "refunds never looked at", unseen("refunds"), 0)
	want(t, "subscription looked at", o.subscription(sub.ID()).CheckedAt.Equal(o.clock.Now()), true)
	o.clock.Add(80 * time.Hour)
	for range 2 {
		if _, err := o.svc.Check(o.ctx, 2); err != nil {
			t.Fatal(err)
		}
	}
	want(t, "abandoned behind those that Stripe refuses the key for", o.payment(last.ID()).Status, domain.Canceled)
}

// Until its settings can be used again, a day without a provider is no day in
// order, and a deleted customer is not settled.
func TestUnusableProviderIsNotPassedOver(t *testing.T) {
	o := newOperated(t)
	o.paid(backend, "p", 1000)
	unusable := func(is bool) {
		o.change(func(in *payments.Settings, _ *payments.App) {
			in.Stripe, in.Unusable = o.fake.Client(), nil
			if is {
				in.Stripe, in.Unusable = nil, map[domain.Provider]bool{domain.Stripe: true}
			}
		})
	}
	// Subscribed at Stripe, of which till knows the customer alone.
	cus, err := o.fake.Client().CreateCustomer(o.ctx, stripe.NewParams(), "")
	if err != nil {
		t.Fatal(err)
	}
	ss, err := o.fake.Client().CreateSubscription(o.ctx, stripe.NewParams().Set("customer", cus.ID).Set("items[0][price]", "price_trial").Set("payment_behavior", "default_incomplete").Int("trial_period_days", 14), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.store.SaveStripeCustomer(o.ctx, "shop", "zoe", cus.ID, o.clock.Now()); err != nil {
		t.Fatal(err)
	}
	unusable(true)
	day := o.clock.Now()
	r, err := o.svc.Reconcile(o.ctx, day)
	if err != nil {
		t.Fatal(err)
	}
	want(t, "the day", r.Status, payments.ReconciledProblems)
	if len(r.Problems) != 1 || r.Problems[0].Kind != "provider_unusable" || r.Problems[0].Object != "stripe" {
		t.Fatalf("problems %+v", r.Problems)
	}
	tomorrow := day.AddDate(0, 0, 1)
	if days, err := o.svc.LateDays(o.ctx, tomorrow); err != nil || len(days) != 1 {
		t.Fatalf("days to run again %v, %v", days, err)
	}
	o.deleted("shop", "zoe")
	for range 5 {
		o.pass()
		o.clock.Add(2 * time.Hour)
	}
	if open := o.open(); len(open) != 1 || open[0].LastError == "" {
		t.Fatalf("closures %+v", open)
	}

	unusable(false)
	if r, err = o.svc.Reconcile(o.ctx, day); err != nil || r.Status != payments.ReconciledOK || r.Matched == 0 {
		t.Fatalf("with usable settings: %+v, %v", r, err)
	}
	if days, err := o.svc.LateDays(o.ctx, tomorrow); err != nil || len(days) != 0 {
		t.Fatalf("days to run again %v, %v", days, err)
	}
	o.clock.Add(time.Hour)
	o.settles()
	now, err := o.fake.Client().Subscription(o.ctx, ss.ID)
	if err != nil {
		t.Fatal(err)
	}
	want(t, "the subscription ends", now.CancelAtPeriodEnd, true)
}

// What waits for a person is counted for the console and the metrics.
func TestAttention(t *testing.T) {
	o := newOperated(t)
	o.active("s1", "pro")
	p := o.paid(backend, "p", 1000)
	o.fake.ForgetCustomers()
	o.deleted("shop", "alice")
	o.pass()
	save := func(id, status string, due time.Duration) {
		if err := o.store.SaveDispute(o.ctx, domain.Dispute{ID: id, App: "shop", PaymentID: p.ID(), Amount: 1000, Currency: "USD", Status: status,
			DueAt: o.clock.Now().Add(due), CreatedAt: o.clock.Now(), CheckedAt: o.clock.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	save("du_soon", "needs_response", 48*time.Hour)
	save("du_later", "needs_response", 10*24*time.Hour)
	save("du_given", "under_review", 48*time.Hour)
	save("du_over", "lost", 48*time.Hour)
	for app, n := range map[string]int64{"": 1, "shop": 1, "mall": 0} {
		v, err := o.svc.Overview(o.ctx, app, 7)
		if err != nil {
			t.Fatal(err)
		}
		if v.Attention.DisputesDue != n || v.Attention.Closures != n || int64(len(v.Closures)) != n {
			t.Errorf("of %q: %+v, %+v", app, v.Attention, v.Closures)
		}
	}
	for status, unpaid := range map[string]int64{"past_due": 0, "unpaid": 1} {
		if _, err := o.db.Exec(o.ctx, `UPDATE subscriptions SET status = '`+status+`'`); err != nil {
			t.Fatal(err)
		}
		if a, err := o.svc.Attention(o.ctx); err != nil || a.PastDue != 1 || a.Unpaid != unpaid {
			t.Errorf("%s: %+v, %v", status, a, err)
		}
	}
}

// That a provider refuses the key is known while it does, with what waits, and
// over with another key.
func TestRefusedKeyIsKnown(t *testing.T) {
	o := newOperated(t)
	version := func(n int) {
		o.change(func(in *payments.Settings, _ *payments.App) {
			in.Stripe, in.Versions = o.fake.Client(), map[domain.Provider]int{domain.Stripe: n}
		})
	}
	version(1)
	for _, q := range []string{
		`INSERT INTO channels (provider, enabled, live, latest, created_at, updated_at) VALUES ('stripe', true, 1, 1, now(), now())`,
		`INSERT INTO provider_accounts (provider, account, live, simulated, bound_at) VALUES ('stripe', 'acct_1', false, true, now())`,
	} {
		if _, err := o.db.Exec(o.ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	paid := o.paid(backend, "paid", 1000)
	o.order(backend, "open", 1000)
	refusals := func() []payments.Refusal {
		t.Helper()
		list, err := o.svc.Refusals(o.ctx)
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	want(t, "refusals at first", len(refusals()), 0)
	o.fake.SetKey("sk_test_new")
	since := o.clock.Now()
	want(t, "refund", o.refund(paid, 400).Status, domain.RefundPending)
	for range 12 {
		o.clock.Add(11 * time.Minute)
		o.check()
	}
	list := refusals()
	if len(list) != 1 || !list[0].Since.Equal(since) || list[0].Payments != 1 || list[0].Refunds != 1 {
		t.Fatalf("after two hours: %+v; since %v", list, since)
	}

	// A late answer to the key before does not count against the one of now.
	if _, err := o.db.Exec(o.ctx, `UPDATE channels SET live = 2, latest = 2`); err != nil {
		t.Fatal(err)
	}
	want(t, "refusals of the new key", len(refusals()), 0)
	o.clock.Add(11 * time.Minute)
	o.check()
	want(t, "refusals by a replica that has the old key", len(refusals()), 0)
	version(2)
	o.clock.Add(11 * time.Minute)
	o.check()
	want(t, "refund", o.refundOf(paid).Status, domain.RefundSucceeded)
	want(t, "refusals with a valid key", len(refusals()), 0)
}
