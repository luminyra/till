//go:build integration

package payments_test

import (
	"net/http"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/luminyra/till/internal/adapter/stripe"
	"github.com/luminyra/till/internal/adapter/stripe/stripetest"
	"github.com/luminyra/till/internal/application/payments"
	"github.com/luminyra/till/internal/domain"
)

func (e *env) subscribe(c payments.Caller, r domain.SubscriptionRequest) domain.Subscription {
	e.t.Helper()
	sub, err := e.svc.CreateSubscription(e.ctx, c, r)
	if err != nil {
		e.t.Fatalf("subscribe %s: %v", r.IdempotencyKey, err)
	}
	return sub
}

func (e *env) subscription(id string) domain.Subscription {
	e.t.Helper()
	sub, err := e.store.Subscription(e.ctx, id, false)
	if err != nil {
		e.t.Fatal(err)
	}
	return sub
}

func (e *env) invoices(subID string) []domain.Invoice {
	e.t.Helper()
	list, err := e.svc.ListInvoices(e.ctx, backend, payments.InvoiceQuery{Subscription: subID, Limit: 100})
	if err != nil {
		e.t.Fatal(err)
	}
	return list
}

// active subscribes alice to a plan and pays the first invoice, with its
// webhook.
func (e *env) active(key, plan string) domain.Subscription {
	e.t.Helper()
	sub := e.subscribe(alice, domain.SubscriptionRequest{Plan: plan, IdempotencyKey: key})
	inv, pi := e.fake.LatestInvoice(sub.StripeSubscription)
	e.fake.Pay(pi, stripetest.CardVisa)
	e.deliver("invoice.paid", inv)
	sub = e.subscription(sub.ID())
	if sub.Status != domain.SubActive {
		e.t.Fatalf("subscription %+v", sub)
	}
	return sub
}

func fee(amount int64) int64 { return amount*29/1000 + 30 }

func TestPlans(t *testing.T) {
	e := newEnv(t)
	plans, err := e.svc.Plans(e.ctx, alice)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, p := range plans {
		ids = append(ids, p.ID)
	}
	want(t, "user's plans", slices.Equal(ids, []string{"pro", "euro", "trial"}), true)
	want(t, "priced", plans[0].Amount, int64(1500))
	want(t, "currency", plans[1].Currency, "EUR")
	want(t, "interval", plans[0].Interval, domain.Month)
	want(t, "trial", plans[2].TrialDays, 14)
	all, err := e.svc.Plans(e.ctx, backend)
	if err != nil || len(all) != 4 {
		t.Fatalf("backend's plans %+v, %v", all, err)
	}
	if none, err := e.svc.Plans(e.ctx, other); err != nil || len(none) != 0 {
		t.Fatalf("other app's plans %+v, %v", none, err)
	}
	if err := payments.CheckPrice(stripe.Price{ID: "price_x", Active: true, UnitAmount: 100, Currency: "usd"}); err == nil {
		t.Fatal("a one-time price passed")
	}
}

func TestSubscriptionPaid(t *testing.T) {
	e := newEnv(t)
	sub := e.subscribe(alice, domain.SubscriptionRequest{Plan: "pro", IdempotencyKey: "s1", Reference: "acct-7",
		Metadata: map[string]string{"seat": "1"}})
	want(t, "status", sub.Status, domain.SubIncomplete)
	want(t, "customer", sub.Customer, "alice")
	if sub.ClientSecret == "" || sub.StripeSubscription == "" || sub.LatestInvoice == "" || sub.CurrentPeriodEnd.IsZero() {
		t.Fatalf("created %+v", sub)
	}
	// A retry returns the subscription; another request under the key is
	// refused.
	again := e.subscribe(alice, domain.SubscriptionRequest{Plan: "pro", IdempotencyKey: "s1", Reference: "acct-7",
		Metadata: map[string]string{"seat": "1"}})
	want(t, "retried", again.ID(), sub.ID())
	_, err := e.svc.CreateSubscription(e.ctx, alice, domain.SubscriptionRequest{Plan: "euro", IdempotencyKey: "s1"})
	wantErr(t, "other request under the key", err, domain.ErrConflict)
	want(t, "Stripe customers", e.fake.Customers(), 1)
	want(t, "pushed", slices.Contains(e.push.take(), "subscription "+sub.ID()+" incomplete"), true)

	inv, pi := e.fake.LatestInvoice(sub.StripeSubscription)
	e.fake.Pay(pi, stripetest.CardVisa)
	e.clock.Add(time.Second)
	e.deliver("invoice.paid", inv)
	got := e.subscription(sub.ID())
	want(t, "status", got.Status, domain.SubActive)
	want(t, "client secret", got.ClientSecret, "")
	invoices := e.invoices(sub.ID())
	if len(invoices) != 1 || invoices[0].Status != domain.InvoicePaid || invoices[0].PaymentID == "" || invoices[0].AmountPaid != 1500 {
		t.Fatalf("invoices %+v", invoices)
	}
	p := e.payment(invoices[0].PaymentID)
	want(t, "purpose", p.Purpose, domain.SubscriptionPurpose)
	want(t, "reference", p.Reference, sub.ID())
	want(t, "payment status", p.Status, domain.Succeeded)
	want(t, "intent", p.StripePaymentIntent, pi)
	want(t, "fee", p.Fee, fee(1500))
	want(t, "sales", e.balance("sales:USD"), 1500)
	want(t, "fees", e.balance("fees:USD"), fee(1500))
	want(t, "stripe", e.balance("stripe:USD"), 1500-fee(1500))
	pushed := e.push.take()
	want(t, "subscription pushed", slices.Contains(pushed, "subscription "+sub.ID()+" active"), true)
	want(t, "payment pushed", slices.Contains(pushed, "payment "+p.ID()+" succeeded"), true)
	events := []string{"subscription.created", "subscription.updated", "invoice.paid"}
	want(t, "events", slices.Equal(e.events("shop"), events), true)

	// Replayed and other events about the same objects change nothing.
	e.deliver("invoice.paid", inv)
	e.deliver("invoice.finalized", inv)
	e.deliver("customer.subscription.updated", sub.StripeSubscription)
	e.deliver("payment_intent.succeeded", pi)
	e.deliver("charge.succeeded", p.StripeCharge)
	want(t, "sales after replays", e.balance("sales:USD"), 1500)
	want(t, "events after replays", slices.Equal(e.events("shop"), events), true)
	want(t, "pushes after replays", len(e.push.take()), 0)

	// The next period's charge is declined: past due.
	e.clock.Add(31 * 24 * time.Hour)
	inv2 := e.fake.Renew(sub.StripeSubscription, stripetest.CardDeclined)
	e.deliver("invoice.payment_failed", inv2)
	got = e.subscription(sub.ID())
	want(t, "status", got.Status, domain.SubPastDue)
	if got.ClientSecret == "" {
		t.Fatal("no client secret to pay the past due invoice")
	}
	invoices = e.invoices(sub.ID())
	want(t, "invoices", len(invoices), 2)
	want(t, "failed invoice", invoices[0].Status, domain.InvoiceOpen)
	want(t, "attempts", invoices[0].AttemptCount, 1)
	if invoices[0].NextAttemptAt.IsZero() {
		t.Fatal("no next attempt")
	}
	e.deliver("invoice.payment_failed", inv2)
	events = append(events, "subscription.updated", "invoice.payment_failed")
	want(t, "events", slices.Equal(e.events("shop"), events), true)

	// Paid after all.
	_, pi2 := e.fake.LatestInvoice(sub.StripeSubscription)
	e.fake.Pay(pi2, stripetest.CardVisa)
	e.deliver("invoice.paid", inv2)
	// A failure that comes late moves nothing back.
	e.deliver("invoice.payment_failed", inv2)
	got = e.subscription(sub.ID())
	want(t, "status", got.Status, domain.SubActive)
	want(t, "client secret", got.ClientSecret, "")
	invoices = e.invoices(sub.ID())
	want(t, "paid", invoices[0].Status, domain.InvoicePaid)
	want(t, "sales", e.balance("sales:USD"), 3000)
	events = append(events, "subscription.updated", "invoice.paid")
	want(t, "events", slices.Equal(e.events("shop"), events), true)

	// A subscription's payment refunds as an order's.
	r, err := e.svc.RefundPayment(e.ctx, backend, payments.RefundRequest{PaymentID: invoices[0].PaymentID, Amount: 500, IdempotencyKey: "r1"})
	if err != nil || r.Status != domain.RefundSucceeded {
		t.Fatalf("refund %+v, %v", r, err)
	}
	want(t, "refunds", e.balance("refunds:USD"), 500)
	want(t, "credit", e.balance("credit:shop:alice:USD"), 0)

	list, err := e.svc.ListSubscriptions(e.ctx, alice, payments.SubscriptionQuery{Limit: 10})
	if err != nil || len(list) != 1 || list[0].ID() != sub.ID() {
		t.Fatalf("list %+v, %v", list, err)
	}
	if list, err := e.svc.ListSubscriptions(e.ctx, backend, payments.SubscriptionQuery{Status: domain.SubCanceled, Limit: 10}); err != nil || len(list) != 0 {
		t.Fatalf("canceled %+v, %v", list, err)
	}
}

func TestSubscriptionAccess(t *testing.T) {
	e := newEnv(t)
	_, err := e.svc.CreateSubscription(e.ctx, alice, domain.SubscriptionRequest{Plan: "team", IdempotencyKey: "a"})
	wantErr(t, "plan users may not choose", err, domain.ErrForbidden)
	_, err = e.svc.CreateSubscription(e.ctx, alice, domain.SubscriptionRequest{Plan: "pro", IdempotencyKey: "a", TrialDays: 30})
	wantErr(t, "user's trial", err, domain.ErrForbidden)
	_, err = e.svc.CreateSubscription(e.ctx, alice, domain.SubscriptionRequest{Customer: "bob", Plan: "pro", IdempotencyKey: "a"})
	wantErr(t, "for another user", err, domain.ErrForbidden)
	_, err = e.svc.CreateSubscription(e.ctx, alice, domain.SubscriptionRequest{Plan: "gold", IdempotencyKey: "a"})
	wantErr(t, "unknown plan", err, domain.ErrInvalid)
	_, err = e.svc.CreateSubscription(e.ctx, backend, domain.SubscriptionRequest{Customer: "alice", Plan: "pro", IdempotencyKey: "a",
		Flow: domain.CheckoutFlow})
	wantErr(t, "checkout without success URL", err, domain.ErrInvalid)

	sub := e.active("s1", "pro")
	if _, err := e.svc.Subscription(e.ctx, alice, sub.ID()); err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.Subscription(e.ctx, bob, sub.ID())
	wantErr(t, "bob reads alice's", err, domain.ErrNotFound)
	_, err = e.svc.Subscription(e.ctx, other, sub.ID())
	wantErr(t, "another app reads it", err, domain.ErrNotFound)
	_, err = e.svc.CancelSubscription(e.ctx, bob, sub.ID(), false)
	wantErr(t, "bob cancels alice's", err, domain.ErrNotFound)
	_, err = e.svc.ChangeSubscription(e.ctx, bob, sub.ID(), "trial", "c")
	wantErr(t, "bob changes alice's", err, domain.ErrNotFound)
	_, err = e.svc.ListInvoices(e.ctx, bob, payments.InvoiceQuery{Subscription: sub.ID(), Limit: 10})
	wantErr(t, "bob lists alice's invoices", err, domain.ErrNotFound)
	_, err = e.svc.ListSubscriptions(e.ctx, bob, payments.SubscriptionQuery{Customer: "alice", Limit: 10})
	wantErr(t, "bob lists alice's", err, domain.ErrForbidden)
	if list, err := e.svc.ListSubscriptions(e.ctx, bob, payments.SubscriptionQuery{Limit: 10}); err != nil || len(list) != 0 {
		t.Fatalf("bob's %+v, %v", list, err)
	}
	_, err = e.svc.ChangeSubscription(e.ctx, alice, sub.ID(), "team", "c")
	wantErr(t, "user moves to a backend plan", err, domain.ErrForbidden)
	_, err = e.svc.ChangeSubscription(e.ctx, alice, sub.ID(), "pro", "")
	wantErr(t, "change without a key", err, domain.ErrInvalid)
}

func TestSubscriptionTrial(t *testing.T) {
	e := newEnv(t)
	sub := e.subscribe(alice, domain.SubscriptionRequest{Plan: "trial", IdempotencyKey: "t1"})
	want(t, "status", sub.Status, domain.SubTrialing)
	want(t, "client secret", sub.ClientSecret, "")
	want(t, "trial end", sub.TrialEnd.Equal(e.clock.Now().Add(14*24*time.Hour)), true)
	invoices := e.invoices(sub.ID())
	if len(invoices) != 1 || invoices[0].Status != domain.InvoicePaid || invoices[0].PaymentID != "" {
		t.Fatalf("trial invoice %+v", invoices)
	}
	want(t, "events", slices.Equal(e.events("shop"), []string{"subscription.created", "invoice.paid"}), true)

	// The backend sets a trial of its own, or none.
	long := e.subscribe(backend, domain.SubscriptionRequest{Customer: "bob", Plan: "pro", IdempotencyKey: "t2", TrialDays: 30})
	want(t, "backend's trial", long.TrialEnd.Equal(e.clock.Now().Add(30*24*time.Hour)), true)
	none := e.subscribe(backend, domain.SubscriptionRequest{Customer: "carol", Plan: "trial", IdempotencyKey: "t3", TrialDays: -1})
	want(t, "no trial", none.Status, domain.SubIncomplete)

	// Stripe warns that the trial ends soon: the app is told once.
	e.clock.Add(11 * 24 * time.Hour)
	e.deliver("customer.subscription.trial_will_end", sub.StripeSubscription)
	want(t, "trial ending", e.events("shop")[len(e.events("shop"))-1], "subscription.trial_ending")
	// A warning about a subscription that is not trialing tells nothing.
	told := len(e.events("shop"))
	e.deliver("customer.subscription.trial_will_end", none.StripeSubscription)
	want(t, "not trialing", len(e.events("shop")), told)

	// The trial ends: the first charge.
	e.clock.Add(4 * 24 * time.Hour)
	inv := e.fake.Renew(sub.StripeSubscription, stripetest.CardVisa)
	e.deliver("invoice.paid", inv)
	got := e.subscription(sub.ID())
	want(t, "status", got.Status, domain.SubActive)
	want(t, "sales", e.balance("sales:USD"), 900)
}

// The trial of a plan is for a customer's first one in the app.
func TestOneTrial(t *testing.T) {
	e := newEnv(t)
	r := func(key string) domain.SubscriptionRequest {
		return domain.SubscriptionRequest{Customer: "alice", Plan: "trial", IdempotencyKey: key}
	}
	checkout := func(key string) domain.SubscriptionRequest {
		out := r(key)
		out.Flow, out.SuccessURL = domain.CheckoutFlow, "https://shop.example/ok"
		return out
	}
	// A checkout that never became a subscription was no trial, but while it is
	// open there is no second one.
	open := e.subscribe(alice, checkout("c1"))
	want(t, "trial asked for", open.TrialDays, 14)
	want(t, "beside an open checkout", e.subscribe(alice, checkout("c2")).TrialDays, -1)
	for _, key := range []string{"c1", "c2"} {
		sub, err := e.store.SubscriptionByKey(e.ctx, "shop", key)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.CancelSubscription(e.ctx, alice, sub.ID(), false); err != nil {
			t.Fatal(err)
		}
	}
	first := e.subscribe(alice, r("t1"))
	want(t, "first", first.Status, domain.SubTrialing)
	want(t, "asked again", e.subscribe(alice, r("t1")).Status, domain.SubTrialing)
	want(t, "beside the first", e.subscribe(alice, r("t2")).Status, domain.SubIncomplete)
	if _, err := e.svc.CancelSubscription(e.ctx, alice, first.ID(), false); err != nil {
		t.Fatal(err)
	}
	want(t, "after the first", e.subscribe(alice, r("t3")).Status, domain.SubIncomplete)
	want(t, "by the backend", e.subscribe(backend, r("t4")).Status, domain.SubIncomplete)
	// The backend may give another, and another customer has one of their own.
	again := r("t5")
	again.TrialDays = 7
	want(t, "given by the backend", e.subscribe(backend, again).Status, domain.SubTrialing)
	want(t, "bob's", e.subscribe(bob, domain.SubscriptionRequest{Plan: "trial", IdempotencyKey: "b1"}).Status, domain.SubTrialing)
}

// A session or a payment link of another integration does not take a
// subscription over.
func TestForeignSubscriptionSession(t *testing.T) {
	e := newEnv(t)
	sub := e.subscribe(alice, domain.SubscriptionRequest{Plan: "pro", IdempotencyKey: "s1"})
	client := e.fake.Client()
	cus, err := client.CreateCustomer(e.ctx, stripe.NewParams(), "")
	if err != nil {
		t.Fatal(err)
	}
	cs, err := client.CreateCheckoutSession(e.ctx, stripe.NewParams().Set("mode", "subscription").Set("customer", cus.ID).
		Set("line_items[0][price]", "price_pro").Int("line_items[0][quantity]", 1).Set("success_url", "https://elsewhere.example/ok").
		Set("client_reference_id", sub.ID()), "")
	if err != nil {
		t.Fatal(err)
	}
	e.fake.Complete(cs.ID, stripetest.CardVisa)
	e.deliver("checkout.session.completed", cs.ID)
	got := e.subscription(sub.ID())
	want(t, "session", got.StripeCheckoutSession, "")
	want(t, "status", got.Status, domain.SubIncomplete)
}

// A plan that costs more is had once the difference is paid.
func TestUpgradeIsPaidFirst(t *testing.T) {
	e := newEnv(t)
	sub := e.active("s1", "pro")
	change := func(plan, key string) domain.Subscription {
		t.Helper()
		got, err := e.svc.ChangeSubscription(e.ctx, backend, sub.ID(), plan, key)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	// One that is not paid in time comes to nothing.
	e.fake.SetMethod(sub.StripeSubscription, stripetest.CardThreeDS)
	want(t, "waits for the bank", change("team", "k0").Plan, "pro")
	inv, _ := e.fake.LatestInvoice(sub.StripeSubscription)
	e.fake.ExpireUpdate(sub.StripeSubscription)
	e.deliver("invoice.voided", inv)
	got := e.subscription(sub.ID())
	want(t, "plan", got.Plan, "pro")
	want(t, "client secret", got.ClientSecret, "")

	// The card is declined: the plan stays, and the client secret pays.
	e.fake.SetMethod(sub.StripeSubscription, stripetest.CardDeclined)
	got = change("team", "k1")
	want(t, "plan", got.Plan, "pro")
	want(t, "status", got.Status, domain.SubActive)
	want(t, "asks to be paid", got.ClientSecret != "", true)
	want(t, "asked again", change("team", "k1").Plan, "pro")
	inv, pi := e.fake.LatestInvoice(sub.StripeSubscription)
	e.fake.Pay(pi, stripetest.CardVisa)
	e.deliver("invoice.paid", inv)
	got = e.subscription(sub.ID())
	want(t, "plan once paid", got.Plan, "team")
	want(t, "client secret", got.ClientSecret, "")
	want(t, "sales", e.balance("sales:USD"), 4000)

	// It is still paid for when the subscription is canceled right after.
	if _, err := e.svc.CancelSubscription(e.ctx, alice, sub.ID(), false); err != nil {
		t.Fatal(err)
	}
	want(t, "sales", e.balance("sales:USD"), 4000)
}

// The difference between two plans is charged once in a period, however often a
// customer goes from one to the other, and what they saved stays theirs.
func TestChangeBackAndForth(t *testing.T) {
	e := newEnv(t)
	sub := e.active("s1", "pro")
	for i, c := range []struct {
		plan   string
		credit int64
	}{{"team", 0}, {"pro", 2500}, {"team", 0}, {"pro", 2500}} {
		// Asked twice, it is done once.
		for range 2 {
			got, err := e.svc.ChangeSubscription(e.ctx, backend, sub.ID(), c.plan, "k"+strconv.Itoa(i))
			if err != nil {
				t.Fatal(err)
			}
			want(t, "plan", got.Plan, c.plan)
			want(t, "status", got.Status, domain.SubActive)
			want(t, "client secret", got.ClientSecret, "")
		}
		want(t, "sales", e.balance("sales:USD"), 4000)
		want(t, "credit", e.fake.Credit(sub.StripeCustomer, "usd"), c.credit)
		want(t, "waits for the next invoice", e.fake.PendingItems(), 0)
	}

	// The credit outlives the subscription, and pays for the next one.
	if _, err := e.svc.CancelSubscription(e.ctx, alice, sub.ID(), false); err != nil {
		t.Fatal(err)
	}
	next := e.subscribe(alice, domain.SubscriptionRequest{Plan: "pro", IdempotencyKey: "s2"})
	want(t, "sales", e.balance("sales:USD"), 4000)
	want(t, "credit", e.fake.Credit(sub.StripeCustomer, "usd"), 1000)
	want(t, "status", next.Status, domain.SubActive)
	e.clock.Add(31 * 24 * time.Hour)
	e.deliver("invoice.paid", e.fake.Renew(next.StripeSubscription, stripetest.CardVisa))
	want(t, "sales", e.balance("sales:USD"), 4500)
}

// What a cheaper plan saves of a period that is not paid is no credit to spend
// elsewhere: the next invoice of the subscription takes it off.
func TestUnpaidPeriodIsNotCredited(t *testing.T) {
	for name, renew := range map[string]func(*env, string) string{
		"not charged yet": func(e *env, id string) string { return e.fake.StartPeriod(id) },
		"declined":        func(e *env, id string) string { return e.fake.Renew(id, stripetest.CardDeclined) },
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			sub := e.active("s1", "pro")
			change := func(plan, key string) {
				t.Helper()
				got, err := e.svc.ChangeSubscription(e.ctx, backend, sub.ID(), plan, key)
				if err != nil {
					t.Fatal(err)
				}
				want(t, "plan", got.Plan, plan)
				want(t, "credit", e.fake.Credit(sub.StripeCustomer, "usd"), 0)
			}
			change("team", "k0")
			e.clock.Add(31 * 24 * time.Hour)
			inv := renew(e, sub.StripeSubscription)
			change("pro", "k1")
			want(t, "waits for the next invoice", e.fake.PendingItems(), 1)

			// Once it is paid, another change waits with the first.
			if !e.fake.FinalizeDraft(inv) {
				_, pi := e.fake.LatestInvoice(sub.StripeSubscription)
				e.fake.Pay(pi, stripetest.CardVisa)
			}
			e.deliver("invoice.paid", inv)
			want(t, "sales", e.balance("sales:USD"), 8000)
			change("trial", "k2")
			want(t, "waits for the next invoice", e.fake.PendingItems(), 2)
		})
	}
}

// What a user names a payment does not stand in the way of an invoice's.
func TestInvoiceKeyIsTills(t *testing.T) {
	e := newEnv(t)
	sub := e.subscribe(alice, domain.SubscriptionRequest{Plan: "pro", IdempotencyKey: "s1"})
	inv, pi := e.fake.LatestInvoice(sub.StripeSubscription)
	mine, err := e.svc.CreatePayment(e.ctx, alice, domain.PaymentRequest{Purpose: domain.TopUp, Amount: 500, Currency: "USD", IdempotencyKey: "stripe:" + inv})
	if err != nil {
		t.Fatal(err)
	}
	e.fake.Pay(pi, stripetest.CardVisa)
	e.deliver("invoice.paid", inv)
	invoices := e.invoices(sub.ID())
	if len(invoices) != 1 || invoices[0].PaymentID == "" || invoices[0].PaymentID == mine.ID() {
		t.Fatalf("invoices %+v", invoices)
	}
	want(t, "payment", e.payment(invoices[0].PaymentID).StripePaymentIntent, pi)
	want(t, "sales", e.balance("sales:USD"), 1500)
}

func TestSubscriptionCheckout(t *testing.T) {
	e := newEnv(t)
	r := domain.SubscriptionRequest{Customer: "alice", Plan: "pro", Flow: domain.CheckoutFlow, IdempotencyKey: "c1",
		SuccessURL: "https://shop.example/ok", CancelURL: "https://shop.example/no"}
	sub := e.subscribe(backend, r)
	want(t, "status", sub.Status, domain.SubIncomplete)
	if sub.CheckoutURL == "" || sub.StripeCheckoutSession == "" || sub.StripeSubscription != "" {
		t.Fatalf("checkout %+v", sub)
	}
	want(t, "retried", e.subscribe(backend, r).ID(), sub.ID())
	// A declined card leaves the session open.
	want(t, "declined", e.fake.Complete(sub.StripeCheckoutSession, stripetest.CardDeclined), "")
	e.deliver("checkout.session.completed", sub.StripeCheckoutSession)
	want(t, "still open", e.subscription(sub.ID()).Status, domain.SubIncomplete)

	subID := e.fake.Complete(sub.StripeCheckoutSession, stripetest.CardVisa)
	e.deliver("checkout.session.completed", sub.StripeCheckoutSession)
	got := e.subscription(sub.ID())
	want(t, "status", got.Status, domain.SubActive)
	want(t, "Stripe subscription", got.StripeSubscription, subID)
	want(t, "checkout URL", got.CheckoutURL, "")
	want(t, "sales", e.balance("sales:USD"), 1500)
	// The subscription's own events change nothing more.
	inv, _ := e.fake.LatestInvoice(subID)
	e.deliver("customer.subscription.created", subID)
	e.deliver("invoice.paid", inv)
	want(t, "sales after", e.balance("sales:USD"), 1500)
	want(t, "events", slices.Equal(e.events("shop"), []string{"subscription.created", "invoice.paid"}), true)

	// Completed with the webhook lost: the poller finds it.
	lost := e.subscribe(backend, domain.SubscriptionRequest{Customer: "bob", Plan: "pro", Flow: domain.CheckoutFlow, IdempotencyKey: "c2",
		SuccessURL: "https://shop.example/ok"})
	e.fake.Complete(lost.StripeCheckoutSession, stripetest.CardVisa)
	// Expired: the subscription ends.
	expired := e.subscribe(backend, domain.SubscriptionRequest{Customer: "carol", Plan: "pro", Flow: domain.CheckoutFlow, IdempotencyKey: "c3",
		SuccessURL: "https://shop.example/ok"})
	e.fake.Expire(expired.StripeCheckoutSession)
	e.clock.Add(11 * time.Minute)
	if _, err := e.svc.Check(e.ctx, 100); err != nil {
		t.Fatal(err)
	}
	want(t, "polled", e.subscription(lost.ID()).Status, domain.SubActive)
	want(t, "expired", e.subscription(expired.ID()).Status, domain.SubIncompleteExpired)
	want(t, "sales", e.balance("sales:USD"), 3000)

	// Canceled before it is paid: the session expires.
	open := e.subscribe(backend, domain.SubscriptionRequest{Customer: "dave", Plan: "pro", Flow: domain.CheckoutFlow, IdempotencyKey: "c4",
		SuccessURL: "https://shop.example/ok"})
	canceled, err := e.svc.CancelSubscription(e.ctx, backend, open.ID(), false)
	if err != nil || canceled.Status != domain.SubCanceled || canceled.CheckoutURL != "" {
		t.Fatalf("canceled checkout %+v, %v", canceled, err)
	}
	e.deliver("checkout.session.expired", open.StripeCheckoutSession)
	want(t, "stays canceled", e.subscription(open.ID()).Status, domain.SubCanceled)
}

func TestSubscriptionCancelResumeChange(t *testing.T) {
	e := newEnv(t)
	sub := e.active("s1", "pro")
	start := len(e.events("shop"))

	got, err := e.svc.CancelSubscription(e.ctx, alice, sub.ID(), true)
	if err != nil || got.Status != domain.SubActive || !got.CancelAtPeriodEnd {
		t.Fatalf("canceled at period end %+v, %v", got, err)
	}
	if _, atEnd := e.fake.SubscriptionStatus(sub.StripeSubscription); !atEnd {
		t.Fatal("not canceled at Stripe")
	}
	if got, err = e.svc.CancelSubscription(e.ctx, alice, sub.ID(), true); err != nil || !got.CancelAtPeriodEnd {
		t.Fatalf("again %+v, %v", got, err)
	}
	got, err = e.svc.ResumeSubscription(e.ctx, alice, sub.ID())
	if err != nil || got.CancelAtPeriodEnd {
		t.Fatalf("resumed %+v, %v", got, err)
	}
	if got, err = e.svc.ResumeSubscription(e.ctx, alice, sub.ID()); err != nil || got.CancelAtPeriodEnd {
		t.Fatalf("resumed again %+v, %v", got, err)
	}

	// Changes go between plans of one currency, once per key.
	_, err = e.svc.ChangeSubscription(e.ctx, alice, sub.ID(), "euro", "k1")
	wantErr(t, "another currency", err, domain.ErrInvalid)
	got, err = e.svc.ChangeSubscription(e.ctx, backend, sub.ID(), "team", "k2")
	if err != nil || got.Plan != "team" || got.StripePrice != "price_team" {
		t.Fatalf("changed %+v, %v", got, err)
	}
	if got, err = e.svc.ChangeSubscription(e.ctx, backend, sub.ID(), "team", "k2"); err != nil || got.Plan != "team" {
		t.Fatalf("changed again %+v, %v", got, err)
	}
	_, err = e.svc.ChangeSubscription(e.ctx, backend, sub.ID(), "trial", "k2")
	wantErr(t, "another change under the key", err, domain.ErrConflict)
	changes := 0
	for _, r := range e.fake.Requests() {
		if r.Method == http.MethodPost && r.Path == "/v1/subscriptions/"+sub.StripeSubscription && r.IdempotencyKey != "" {
			changes++
		}
	}
	want(t, "changes at Stripe", changes, 1)
	// The webhook of the change agrees.
	e.deliver("customer.subscription.updated", sub.StripeSubscription)
	want(t, "plan", e.subscription(sub.ID()).Plan, "team")
	want(t, "events", slices.Equal(e.events("shop")[start:],
		[]string{"subscription.updated", "subscription.updated", "subscription.updated", "invoice.paid"}), true)
	want(t, "the difference is paid", e.balance("sales:USD"), 4000)

	// Canceled at the period's end, and the period ends.
	if _, err := e.svc.CancelSubscription(e.ctx, backend, sub.ID(), true); err != nil {
		t.Fatal(err)
	}
	e.clock.Add(31 * 24 * time.Hour)
	e.fake.Renew(sub.StripeSubscription, "")
	e.deliver("customer.subscription.deleted", sub.StripeSubscription)
	got = e.subscription(sub.ID())
	want(t, "status", got.Status, domain.SubCanceled)
	want(t, "cancel at period end", got.CancelAtPeriodEnd, false)
	last := e.events("shop")
	want(t, "last event", last[len(last)-1], "subscription.canceled")
	want(t, "nothing more is charged", e.balance("sales:USD"), 4000)
	_, err = e.svc.ResumeSubscription(e.ctx, alice, sub.ID())
	wantErr(t, "resume an ended one", err, domain.ErrSubscriptionEnded)
	_, err = e.svc.ChangeSubscription(e.ctx, alice, sub.ID(), "pro", "k3")
	wantErr(t, "change an ended one", err, domain.ErrSubscriptionEnded)
	if again, err := e.svc.CancelSubscription(e.ctx, alice, sub.ID(), false); err != nil || again.Status != domain.SubCanceled {
		t.Fatalf("cancel an ended one %+v, %v", again, err)
	}
	// A late update of the old state moves nothing back.
	e.deliver("customer.subscription.updated", sub.StripeSubscription)
	want(t, "still canceled", e.subscription(sub.ID()).Status, domain.SubCanceled)

	// Canceled at once.
	now := e.active("s2", "pro")
	got, err = e.svc.CancelSubscription(e.ctx, alice, now.ID(), false)
	if err != nil || got.Status != domain.SubCanceled || got.CanceledAt.IsZero() {
		t.Fatalf("canceled now %+v, %v", got, err)
	}
	if status, _ := e.fake.SubscriptionStatus(now.StripeSubscription); status != stripe.SubCanceled {
		t.Fatalf("Stripe says %s", status)
	}

	// An incomplete one that is never paid expires.
	unpaid := e.subscribe(alice, domain.SubscriptionRequest{Plan: "pro", IdempotencyKey: "s3"})
	e.fake.ExpireSubscription(unpaid.StripeSubscription)
	e.deliver("customer.subscription.deleted", unpaid.StripeSubscription)
	got = e.subscription(unpaid.ID())
	want(t, "expired", got.Status, domain.SubIncompleteExpired)
	want(t, "client secret", got.ClientSecret, "")
	want(t, "void invoice", e.invoices(unpaid.ID())[0].Status, domain.InvoiceVoid)
}

func TestSubscriptionOutage(t *testing.T) {
	e := newEnv(t)
	e.fake.Fail("/v1/subscriptions", http.StatusServiceUnavailable, "api_error", "", "down", 3)
	_, err := e.svc.CreateSubscription(e.ctx, alice, domain.SubscriptionRequest{Plan: "pro", IdempotencyKey: "s1"})
	wantErr(t, "Stripe down", err, domain.ErrStripeUnavailable)
	sub, err := e.store.SubscriptionByKey(e.ctx, "shop", "s1")
	if err != nil || sub.Status != domain.SubPending {
		t.Fatalf("pending %+v, %v", sub, err)
	}
	_, err = e.svc.ChangeSubscription(e.ctx, backend, sub.ID(), "team", "k")
	wantErr(t, "change a pending one", err, domain.ErrStripeUnavailable)
	// The poller submits it once Stripe answers, under the same key.
	e.clock.Add(11 * time.Minute)
	if _, err := e.svc.Check(e.ctx, 100); err != nil {
		t.Fatal(err)
	}
	sub = e.subscription(sub.ID())
	want(t, "status", sub.Status, domain.SubIncomplete)
	keys := map[string]bool{}
	for _, r := range e.fake.Requests() {
		if r.Method == http.MethodPost && r.Path == "/v1/subscriptions" {
			keys[r.IdempotencyKey] = true
		}
	}
	want(t, "keys", len(keys), 1)
	want(t, "customers", e.fake.Customers(), 1)
	want(t, "events", slices.Equal(e.events("shop"), []string{"subscription.created"}), true)

	// A refusal ends the subscription.
	e.fake.Fail("/v1/subscriptions", http.StatusBadRequest, "invalid_request_error", "resource_missing", "No such price", 1)
	_, err = e.svc.CreateSubscription(e.ctx, alice, domain.SubscriptionRequest{Plan: "pro", IdempotencyKey: "s2"})
	wantErr(t, "refused", err, domain.ErrStripeRejected)
	refused, _ := e.store.SubscriptionByKey(e.ctx, "shop", "s2")
	want(t, "status", refused.Status, domain.SubCanceled)

	// One never submitted is abandoned.
	e.fake.Fail("/v1/subscriptions", http.StatusServiceUnavailable, "api_error", "", "down", 100)
	_, err = e.svc.CreateSubscription(e.ctx, alice, domain.SubscriptionRequest{Plan: "pro", IdempotencyKey: "s3"})
	wantErr(t, "Stripe down", err, domain.ErrStripeUnavailable)
	e.clock.Add(73 * time.Hour)
	e.svc.Check(e.ctx, 100)
	gone, _ := e.store.SubscriptionByKey(e.ctx, "shop", "s3")
	want(t, "while Stripe does not say whether it has it", gone.Status, domain.SubPending)
	e.fake.Recover()
	e.clock.Add(time.Hour)
	e.svc.Check(e.ctx, 100)
	gone, _ = e.store.SubscriptionByKey(e.ctx, "shop", "s3")
	want(t, "abandoned", gone.Status, domain.SubCanceled)
}

func TestSubscriptionPoller(t *testing.T) {
	e := newEnv(t)
	sub := e.subscribe(alice, domain.SubscriptionRequest{Plan: "pro", IdempotencyKey: "s1"})
	// Paid, with every webhook lost.
	_, pi := e.fake.LatestInvoice(sub.StripeSubscription)
	e.fake.Pay(pi, stripetest.CardVisa)
	e.clock.Add(11 * time.Minute)
	if _, err := e.svc.Check(e.ctx, 100); err != nil {
		t.Fatal(err)
	}
	want(t, "polled", e.subscription(sub.ID()).Status, domain.SubActive)
	want(t, "sales", e.balance("sales:USD"), 1500)

	// Renewed and declined, unheard: the poller looks once the period
	// ended.
	e.clock.Add(31 * 24 * time.Hour)
	e.fake.Renew(sub.StripeSubscription, stripetest.CardDeclined)
	if _, err := e.svc.Check(e.ctx, 100); err != nil {
		t.Fatal(err)
	}
	want(t, "past due", e.subscription(sub.ID()).Status, domain.SubPastDue)
	// Paid later, unheard: the open invoice is polled.
	_, pi2 := e.fake.LatestInvoice(sub.StripeSubscription)
	e.fake.Pay(pi2, stripetest.CardVisa)
	e.clock.Add(11 * time.Minute)
	if _, err := e.svc.Check(e.ctx, 100); err != nil {
		t.Fatal(err)
	}
	want(t, "active", e.subscription(sub.ID()).Status, domain.SubActive)
	want(t, "sales", e.balance("sales:USD"), 3000)
	want(t, "events", slices.Equal(e.events("shop"), []string{"subscription.created", "subscription.updated", "invoice.paid",
		"subscription.updated", "invoice.payment_failed", "subscription.updated", "invoice.paid"}), true)
}

func TestSubscriptionReconcile(t *testing.T) {
	e := newEnv(t)
	day := e.clock.Now()
	heard := e.active("s1", "pro")
	// Paid, with the webhook lost and the poller not run.
	lost := e.subscribe(backend, domain.SubscriptionRequest{Customer: "bob", Plan: "team", IdempotencyKey: "s2"})
	_, pi := e.fake.LatestInvoice(lost.StripeSubscription)
	e.fake.Pay(pi, stripetest.CardVisa)

	r, err := e.svc.Reconcile(e.ctx, day)
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != payments.ReconciledOK || len(r.Problems) != 0 || r.Transactions != 2 {
		t.Fatalf("reconciled %+v", r)
	}
	want(t, "lost one", e.subscription(lost.ID()).Status, domain.SubActive)
	want(t, "heard one", e.subscription(heard.ID()).Status, domain.SubActive)
	want(t, "sales", e.balance("sales:USD"), 1500+4000)
	want(t, "fees", e.balance("fees:USD"), fee(1500)+fee(4000))
	if r, err = e.svc.Reconcile(e.ctx, day); err != nil || len(r.Problems) != 0 {
		t.Fatalf("again %+v, %v", r, err)
	}
	want(t, "sales again", e.balance("sales:USD"), 1500+4000)
}

func TestCreditPushes(t *testing.T) {
	e := newEnv(t)
	if _, err := e.svc.Grant(e.ctx, backend, payments.GrantRequest{Customer: "bob", Currency: "USD", Amount: 1000, Key: "g", Reason: ""}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Spend(e.ctx, backend, payments.SpendRequest{ID: "s1", Customer: "bob", Currency: "USD", Amount: 100}); err != nil {
		t.Fatal(err)
	}
	got := e.push.take()
	want(t, "pushes", slices.Equal(got, []string{"balance shop:bob USD", "balance shop:bob USD"}), true)
	b, entry, err := e.svc.CreditChange(e.ctx, "shop", "bob", "USD", "spend:shop:s1")
	if err != nil || b.Balance != 900 {
		t.Fatalf("change %+v, %v", b, err)
	}
	if entry == nil || entry.Amount != -100 {
		t.Fatalf("entry %+v", entry)
	}
	p := e.paid(backend, "o1", 2000)
	want(t, "payment pushed", slices.Contains(e.push.take(), "payment "+p.ID()+" succeeded"), true)
}
