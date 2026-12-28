//go:build integration

package payments_test

import (
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/luminyra/till/internal/adapter/stripe"
	"github.com/luminyra/till/internal/application/payments"
	"github.com/luminyra/till/internal/domain"
)

// roll has Stripe take another key alone, for two days in which till has the old
// one, and forget the idempotency keys. Then till gets the new key.
func (o *operated) roll() {
	o.t.Helper()
	o.fake.Recover()
	o.fake.SetKey("sk_test_new")
	for range 4 {
		o.clock.Add(12 * time.Hour)
		if _, err := o.svc.Check(o.ctx, 100); err != nil {
			o.t.Fatalf("a poll while the key is refused: %v", err)
		}
	}
	o.fake.ForgetKeys()
	o.rekey()
	o.clock.Add(time.Hour)
}

// rekey gives till the key that Stripe takes now.
func (o *operated) rekey() {
	o.change(func(in *payments.Settings, _ *payments.App) { in.Stripe = o.fake.Client() })
}

func (o *operated) check() {
	o.t.Helper()
	if _, err := o.svc.Check(o.ctx, 100); err != nil {
		o.t.Fatal(err)
	}
}

func (o *operated) posts(path string) (n int) {
	for _, r := range o.fake.Requests() {
		if r.Method == http.MethodPost && r.Path == path {
			n++
		}
	}
	return n
}

func (o *operated) refund(p domain.Payment, amount int64) domain.Refund {
	o.t.Helper()
	rf, err := o.svc.RefundPayment(o.ctx, backend, payments.RefundRequest{PaymentID: p.ID(), Amount: amount, IdempotencyKey: "r"})
	if err != nil {
		o.t.Fatal(err)
	}
	return rf
}

func (o *operated) refundOf(p domain.Payment) domain.Refund {
	o.t.Helper()
	list, err := o.store.Refunds(o.ctx, p.ID())
	if err != nil || len(list) != 1 {
		o.t.Fatalf("refunds %+v, %v", list, err)
	}
	return list[0]
}

// A refund whose answer was lost is made once, also when Stripe has forgotten the
// idempotency key by the time that till can ask again.
func TestRefundMadeOnceAfterDays(t *testing.T) {
	for _, amount := range []int64{400, 1000} {
		for _, asks := range []string{"the poller", "the backend"} {
			o := newOperated(t)
			p := o.paid(backend, "p", 1000)
			o.fake.Lose("/v1/refunds")
			want(t, "without an answer", o.refund(p, amount).Status, domain.RefundPending)
			o.roll()
			if asks == "the poller" {
				o.check()
			} else {
				o.refund(p, amount)
			}
			rf := o.refundOf(p)
			want(t, "refund", rf.Status, domain.RefundSucceeded)
			want(t, "refunded at Stripe, asked by "+asks, o.fake.Intent(p.StripePaymentIntent).LatestCharge.AmountRefunded, amount)
			want(t, "refunds in the ledger", o.balance("refunds:USD"), amount)
		}
	}
}

// One that failed at Stripe is that refund too: it is not made again, and the
// credit goes back.
func TestRefundThatFailedIsFound(t *testing.T) {
	for status, wanted := range map[string]domain.RefundStatus{"failed": domain.RefundFailed, "canceled": domain.RefundCanceled} {
		o := newOperated(t)
		p := o.paid(backend, "p", 1000)
		o.fake.SetRefundStatus(status)
		o.fake.Lose("/v1/refunds")
		o.refund(p, 400)
		o.fake.SetRefundStatus("")
		o.roll()
		before := o.posts("/v1/refunds")
		o.check()
		want(t, "refund that "+status, o.refundOf(p).Status, wanted)
		want(t, "asked for again", o.posts("/v1/refunds"), before)
		want(t, "refunded at Stripe", o.fake.Intent(p.StripePaymentIntent).LatestCharge.AmountRefunded, 0)
	}
}

// While Stripe does not say what it has, or not all of it, till asks for nothing.
func TestRefundWaitsForAWholeLook(t *testing.T) {
	o := newOperated(t)
	p := o.paid(backend, "p", 90_000_000)
	o.fake.Lose("/v1/refunds")
	o.refund(p, 400)
	o.fake.Recover()
	list, err := o.fake.Client().Refunds(o.ctx, p.StripePaymentIntent)
	if err != nil || len(list) != 1 {
		t.Fatalf("%+v, %v", list, err)
	}
	// It is not among those on the first page, which has 100 at most.
	for before := 0; before < 100; {
		if o.fake.RefundDashboard(p.StripePaymentIntent, 1) < list[0].ID {
			before++
		}
	}
	refunded := o.fake.Intent(p.StripePaymentIntent).LatestCharge.AmountRefunded
	o.roll()
	made := o.posts("/v1/refunds")
	for _, status := range []int{http.StatusInternalServerError, http.StatusBadRequest, http.StatusForbidden} {
		o.fake.Fail("/v1/refunds", status, "api_error", "", "no list", 3)
		_, _ = o.svc.Check(o.ctx, 100)
		o.fake.Recover()
		want(t, "asked for without a look", o.posts("/v1/refunds"), made)
		if rf, err := o.store.RefundByKey(o.ctx, "shop", "r"); err != nil || rf.Status != domain.RefundPending {
			t.Fatalf("after %d: %+v, %v", status, rf, err)
		}
		o.clock.Add(time.Hour)
	}
	o.check()
	want(t, "asked for again", o.posts("/v1/refunds"), made)
	want(t, "refunded at Stripe", o.fake.Intent(p.StripePaymentIntent).LatestCharge.AmountRefunded, refunded)
}

// One that Stripe never got is asked for.
func TestRefundThatNeverArrived(t *testing.T) {
	o := newOperated(t)
	p := o.paid(backend, "p", 1000)
	o.fake.SetKey("sk_test_new")
	o.refund(p, 400)
	o.roll()
	o.check()
	want(t, "refund", o.refundOf(p).Status, domain.RefundSucceeded)
	want(t, "refunded at Stripe", o.fake.Intent(p.StripePaymentIntent).LatestCharge.AmountRefunded, 400)
}

// A subscription whose answer was lost is made once, by itself or in the
// checkout, and is not given up while Stripe has it.
func TestSubscriptionMadeOnceAfterDays(t *testing.T) {
	for _, flow := range []domain.Flow{domain.IntentFlow, domain.CheckoutFlow} {
		path := map[domain.Flow]string{domain.IntentFlow: "/v1/subscriptions", domain.CheckoutFlow: "/v1/checkout/sessions"}[flow]
		o := newOperated(t)
		r := domain.SubscriptionRequest{Customer: "alice", Plan: "trial", Flow: flow, IdempotencyKey: "k"}
		if flow == domain.CheckoutFlow {
			r.SuccessURL, r.CancelURL = "https://shop.example/ok", "https://shop.example/no"
		}
		o.fake.Lose(path)
		_, err := o.svc.CreateSubscription(o.ctx, backend, r)
		wantErr(t, "without an answer", err, domain.ErrStripeUnavailable)
		made := o.posts(path)
		o.roll()
		o.check()
		want(t, "asked for again on "+path, o.posts(path), made)
		sub, err := o.svc.CreateSubscription(o.ctx, backend, r)
		if err != nil {
			t.Fatal(err)
		}
		cus, err := o.store.StripeCustomer(o.ctx, "shop", "alice")
		if err != nil {
			t.Fatal(err)
		}
		if flow == domain.CheckoutFlow {
			sessions, err := o.fake.Client().CheckoutSessions(o.ctx, cus)
			if err != nil || len(sessions) != 1 || sessions[0].ID != sub.StripeCheckoutSession {
				t.Fatalf("sessions %+v, %v; till has %s", sessions, err, sub.StripeCheckoutSession)
			}
			continue
		}
		live, err := o.fake.Client().Subscriptions(o.ctx, cus)
		if err != nil || len(live) != 1 || live[0].ID != sub.StripeSubscription {
			t.Fatalf("subscriptions %+v, %v; till has %s", live, err, sub.StripeSubscription)
		}
		want(t, "status", sub.Status, domain.SubTrialing)
	}
}

// One that ended at Stripe meanwhile is found as well.
func TestSubscriptionThatEndedIsFound(t *testing.T) {
	o := newOperated(t)
	o.fake.Lose("/v1/subscriptions")
	_, _ = o.subscribe("k", "trial")
	cus, err := o.store.StripeCustomer(o.ctx, "shop", "c-k")
	if err != nil {
		t.Fatal(err)
	}
	list, err := o.fake.Client().Subscriptions(o.ctx, cus)
	if err != nil || len(list) != 1 {
		t.Fatalf("%+v, %v", list, err)
	}
	o.fake.ExpireSubscription(list[0].ID)
	made := o.posts("/v1/subscriptions")
	o.roll()
	o.check()
	sub, err := o.store.SubscriptionByKey(o.ctx, "shop", "k")
	if err != nil {
		t.Fatal(err)
	}
	want(t, "ended", sub.Status.Final(), true)
	want(t, "asked for again", o.posts("/v1/subscriptions"), made)
}

// One that waited for too long is given up only when Stripe does not have it.
func TestAbandonedSubscriptionIsLookedFor(t *testing.T) {
	o := newOperated(t)
	o.fake.Lose("/v1/subscriptions")
	_, _ = o.subscribe("k", "trial")
	o.fake.Recover()
	o.fake.SetKey("sk_test_new")
	o.clock.Add(80 * time.Hour)
	o.check()
	sub, _ := o.store.SubscriptionByKey(o.ctx, "shop", "k")
	want(t, "while the key is refused", sub.Status, domain.SubPending)
	o.rekey()
	o.clock.Add(time.Hour)
	o.check()
	sub, _ = o.store.SubscriptionByKey(o.ctx, "shop", "k")
	want(t, "found", sub.Status, domain.SubTrialing)
}

// A change of plan whose answer was lost is not refused when the plan is no longer
// on sale, nor made again after a later one.
func TestChangeAskedForAgain(t *testing.T) {
	o := newOperated(t)
	sub, err := o.subscribe("s", "trial")
	if err != nil {
		t.Fatal(err)
	}
	change := func(plan, key string) (domain.Subscription, error) {
		return o.svc.ChangeSubscription(o.ctx, backend, sub.ID(), plan, key)
	}
	o.fake.Lose("/v1/subscriptions/")
	_, err = change("pro", "c1")
	wantErr(t, "without an answer", err, domain.ErrStripeUnavailable)
	o.fake.Recover()
	o.change(func(_ *payments.Settings, shop *payments.App) {
		shop.Plans[slices.IndexFunc(shop.Plans, func(p domain.Plan) bool { return p.ID == "pro" })].Retired = true
	})
	made := o.posts("/v1/subscriptions/" + sub.StripeSubscription)
	got, err := change("pro", "c1")
	if err != nil || got.Plan != "pro" {
		t.Fatalf("asked for again: %+v, %v", got, err)
	}
	want(t, "changed again", o.posts("/v1/subscriptions/"+sub.StripeSubscription), made)
	_, err = change("pro", "c2")
	wantErr(t, "a new change to a plan off sale", err, domain.ErrInvalid)

	if got, err = change("team", "c3"); err != nil || got.Plan != "team" {
		t.Fatalf("a later change: %+v, %v", got, err)
	}
	if got, err = change("pro", "c1"); err != nil || got.Plan != "team" {
		t.Fatalf("the first once more: %+v, %v", got, err)
	}
	ss, err := o.fake.Client().Subscription(o.ctx, sub.StripeSubscription)
	if err != nil {
		t.Fatal(err)
	}
	want(t, "price at Stripe", ss.Price, "price_team")

	// One that Stripe never made goes on too, though the plan was taken off sale.
	o.fake.Fail("/v1/subscriptions/", http.StatusServiceUnavailable, "api_error", "", "down", 3)
	_, err = change("trial", "c4")
	wantErr(t, "Stripe down", err, domain.ErrStripeUnavailable)
	o.change(func(_ *payments.Settings, shop *payments.App) {
		shop.Plans[slices.IndexFunc(shop.Plans, func(p domain.Plan) bool { return p.ID == "trial" })].Retired = true
	})
	if got, err = change("trial", "c4"); err != nil || got.Plan != "trial" {
		t.Fatalf("begun before the plan was off sale: %+v, %v", got, err)
	}
}

// Canceling a subscription whose answer was lost cancels it at Stripe too, without
// waiting for a webhook, and never only here.
func TestCancelSubscriptionWithoutAnswer(t *testing.T) {
	for _, flow := range []domain.Flow{domain.IntentFlow, domain.CheckoutFlow} {
		for _, atPeriodEnd := range []bool{false, true} {
			o := newOperated(t)
			r := domain.SubscriptionRequest{Customer: "alice", Plan: "trial", Flow: flow, IdempotencyKey: "k"}
			path := "/v1/subscriptions"
			if flow == domain.CheckoutFlow {
				r.SuccessURL, r.CancelURL, path = "https://shop.example/ok", "https://shop.example/no", "/v1/checkout/sessions"
			}
			o.fake.Lose(path)
			_, err := o.svc.CreateSubscription(o.ctx, backend, r)
			wantErr(t, "without an answer", err, domain.ErrStripeUnavailable)
			o.fake.Recover()
			sub, err := o.store.SubscriptionByKey(o.ctx, "shop", "k")
			if err != nil {
				t.Fatal(err)
			}

			// While Stripe does not say whether it has it, it is not ended here.
			o.fake.Fail(path, http.StatusServiceUnavailable, "api_error", "", "down", 100)
			_, err = o.svc.CancelSubscription(o.ctx, backend, sub.ID(), atPeriodEnd)
			wantErr(t, "Stripe down", err, domain.ErrStripeUnavailable)
			want(t, "status meanwhile", o.subscription(sub.ID()).Status, domain.SubPending)
			o.fake.Recover()

			got, err := o.svc.CancelSubscription(o.ctx, backend, sub.ID(), atPeriodEnd)
			if err != nil {
				t.Fatal(err)
			}
			if flow == domain.CheckoutFlow {
				want(t, "ended", got.Status.Final(), true)
				want(t, "session", o.fake.SessionStatus(got.StripeCheckoutSession), "expired")
				continue
			}
			ss, err := o.fake.Client().Subscription(o.ctx, got.StripeSubscription)
			if err != nil {
				t.Fatal(err)
			}
			if atPeriodEnd {
				want(t, "goes on to its end", got.Status, domain.SubTrialing)
				want(t, "ends here", got.CancelAtPeriodEnd, true)
				want(t, "ends at Stripe", ss.CancelAtPeriodEnd, true)
			} else {
				want(t, "ended", got.Status, domain.SubCanceled)
				want(t, "at Stripe", ss.Status, stripe.SubCanceled)
			}
		}
	}
}

// One that Stripe never got is ended here.
func TestCancelSubscriptionThatNeverArrived(t *testing.T) {
	o := newOperated(t)
	o.fake.Fail("/v1/subscriptions", http.StatusServiceUnavailable, "api_error", "", "down", 100)
	_, _ = o.subscribe("k", "trial")
	o.fake.Recover()
	asked := o.posts("/v1/subscriptions")
	sub, err := o.store.SubscriptionByKey(o.ctx, "shop", "k")
	if err != nil {
		t.Fatal(err)
	}
	if sub, err = o.svc.CancelSubscription(o.ctx, backend, sub.ID(), false); err != nil {
		t.Fatal(err)
	}
	want(t, "status", sub.Status, domain.SubCanceled)
	o.clock.Add(time.Hour)
	o.check()
	want(t, "asked for again", o.posts("/v1/subscriptions"), asked)
}
