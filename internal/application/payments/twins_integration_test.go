//go:build integration

package payments_test

import (
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/luminyra/till/internal/adapter/stripe"
	"github.com/luminyra/till/internal/adapter/stripe/stripetest"
	"github.com/luminyra/till/internal/domain"
)

// account records the account that till is set up with, as its settings do.
func (e *env) account() {
	e.t.Helper()
	if _, err := e.db.Exec(e.ctx, `INSERT INTO provider_accounts (provider, account, live, simulated, used, bound_at)
		VALUES ('stripe', '`+stripetest.AccountID+`', false, true, true, now())`); err != nil {
		e.t.Fatal(err)
	}
}

// lost makes a subscription whose answer is lost, and returns it as till has it,
// with its customer at Stripe.
func (o *operated) lost(flow domain.Flow) (domain.Subscription, string) {
	o.t.Helper()
	r := domain.SubscriptionRequest{Customer: "alice", Plan: "trial", Flow: flow, IdempotencyKey: "k"}
	path := "/v1/subscriptions"
	if flow == domain.CheckoutFlow {
		r.SuccessURL, r.CancelURL, path = "https://shop.example/ok", "https://shop.example/no", "/v1/checkout/sessions"
	}
	o.fake.Lose(path)
	_, err := o.svc.CreateSubscription(o.ctx, backend, r)
	wantErr(o.t, "without an answer", err, domain.ErrStripeUnavailable)
	o.fake.Recover()
	sub, err := o.store.SubscriptionByKey(o.ctx, "shop", "k")
	if err != nil {
		o.t.Fatal(err)
	}
	cus, err := o.store.StripeCustomer(o.ctx, "shop", "alice")
	if err != nil {
		o.t.Fatal(err)
	}
	return sub, cus
}

// twin makes another subscription at Stripe for one of till's, as a request that
// was sent again after a day did, and returns its ID.
func (o *operated) twin(sub domain.Subscription, cus, price string, trial int64) string {
	o.t.Helper()
	o.clock.Add(time.Second) // of two that are alike, the older one stays.
	p := stripe.NewParams().Set("customer", cus).Set("items[0][price]", price).Set("payment_behavior", "default_incomplete").
		Set("metadata[till_subscription]", sub.ID()).Set("metadata[till_app]", "shop")
	if trial > 0 {
		p.Int("trial_period_days", trial)
	}
	ss, err := o.fake.Client().CreateSubscription(o.ctx, p, "")
	if err != nil {
		o.t.Fatal(err)
	}
	return ss.ID
}

// charging lists what goes on charging a customer at Stripe.
func (o *operated) charging(cus string) []string {
	o.t.Helper()
	list, err := o.fake.Client().LiveSubscriptions(o.ctx, cus)
	if err != nil {
		o.t.Fatal(err)
	}
	var out []string
	for _, ss := range list {
		if !ss.CancelAtPeriodEnd {
			out = append(out, ss.ID)
		}
	}
	return out
}

// Canceling a subscription that was made twice cancels both, and says that it is
// done only when both are.
func TestCancelSubscriptionMadeTwice(t *testing.T) {
	for _, recorded := range []bool{false, true} {
		for _, atPeriodEnd := range []bool{false, true} {
			o := newOperated(t)
			sub, cus := o.lost(domain.IntentFlow)
			first := o.charging(cus)[0]
			if recorded {
				o.deliver("customer.subscription.created", first)
				want(t, "recorded", o.subscription(sub.ID()).StripeSubscription, first)
			}
			twin := o.twin(sub, cus, "price_trial", 14)
			for _, down := range []string{twin, first} {
				o.fake.Fail("/v1/subscriptions/"+down, http.StatusServiceUnavailable, "api_error", "", "down", 100)
				_, err := o.svc.CancelSubscription(o.ctx, backend, sub.ID(), atPeriodEnd)
				wantErr(t, "while one cannot be canceled", err, domain.ErrStripeUnavailable)
				want(t, "ended meanwhile", o.subscription(sub.ID()).Status.Final(), false)
				o.fake.Recover()
			}
			got, err := o.svc.CancelSubscription(o.ctx, backend, sub.ID(), atPeriodEnd)
			if err != nil {
				t.Fatal(err)
			}
			want(t, "goes on charging", len(o.charging(cus)), 0)
			want(t, "ended", got.Status.Final(), !atPeriodEnd)
			want(t, "ends", got.Status.Final() || got.CancelAtPeriodEnd, true)
		}
	}
}

// A request that is sent again finds that there are two: the one that the customer
// has paid stays, and the other is canceled, whatever Stripe tells of it and when.
func TestSubscriptionMadeTwiceIsOne(t *testing.T) {
	for _, early := range []bool{false, true} {
		o := newOperated(t)
		sub, cus := o.lost(domain.IntentFlow) // on trial.
		first := o.charging(cus)[0]
		unpaid := o.twin(sub, cus, "price_trial", 0)
		ended := o.twin(sub, cus, "price_trial", 0)
		o.fake.ExpireSubscription(ended)
		if early {
			// The end of one, before till knows of any.
			o.deliver("customer.subscription.deleted", ended)
		} else {
			o.fake.Fail("/v1/subscriptions/"+unpaid, http.StatusServiceUnavailable, "api_error", "", "down", 100)
			_, err := o.subscribeAgain()
			wantErr(t, "while one cannot be canceled", err, domain.ErrStripeUnavailable)
			want(t, "is asked for again", o.subscription(sub.ID()).Status, domain.SubPending)
			o.fake.Recover()
			if _, err := o.subscribeAgain(); err != nil {
				t.Fatal(err)
			}
		}
		if live := o.charging(cus); len(live) != 1 || live[0] != first {
			t.Fatalf("goes on: %v; want %s", live, first)
		}
		for _, id := range []string{unpaid, ended, first} {
			o.deliver("customer.subscription.deleted", id)
		}
		got := o.subscription(sub.ID())
		want(t, "kept", got.StripeSubscription, first)
		want(t, "status", got.Status, domain.SubTrialing)

		// One that turns up later is canceled when Stripe tells of it.
		late := o.twin(sub, cus, "price_trial", 14)
		o.deliver("customer.subscription.created", late)
		if live := o.charging(cus); len(live) != 1 || live[0] != first {
			t.Fatalf("goes on after a late one: %v; want %s", live, first)
		}
		want(t, "still kept", o.subscription(sub.ID()).StripeSubscription, first)
	}
}

func (o *operated) subscribeAgain() (domain.Subscription, error) {
	return o.svc.CreateSubscription(o.ctx, backend, domain.SubscriptionRequest{Customer: "alice", Plan: "trial", IdempotencyKey: "k"})
}

// What a second subscription charged is in the books, so that it can be refunded.
func TestPaymentOfSecondSubscription(t *testing.T) {
	o := newOperated(t)
	sub := o.active("s1", "pro")
	cus, err := o.store.StripeCustomer(o.ctx, "shop", "alice")
	if err != nil {
		t.Fatal(err)
	}
	before := o.balance("sales:USD")
	twin := o.twin(sub, cus, "price_pro", 0)
	inv, pi := o.fake.LatestInvoice(twin)
	o.fake.Pay(pi, stripetest.CardVisa)
	o.deliver("invoice.paid", inv)
	want(t, "sales", o.balance("sales:USD")-before, 1500)
	want(t, "kept", o.subscription(sub.ID()).StripeSubscription, sub.StripeSubscription)
	want(t, "status", o.subscription(sub.ID()).Status, domain.SubActive)
	if live := o.charging(cus); len(live) != 1 || live[0] != sub.StripeSubscription {
		t.Fatalf("goes on: %v", live)
	}
}

// Of two checkouts one stays open, and none once the subscription is canceled.
func TestCheckoutMadeTwice(t *testing.T) {
	o := newOperated(t)
	sub, cus := o.lost(domain.CheckoutFlow)
	if _, err := o.fake.Client().CreateCheckoutSession(o.ctx, stripe.NewParams().Set("mode", "subscription").Set("customer", cus).
		Set("line_items[0][price]", "price_trial").Int("line_items[0][quantity]", 1).Set("success_url", "https://shop.example/ok").
		Set("client_reference_id", sub.ID()).Set("metadata[till_subscription]", sub.ID()).
		Set("subscription_data[metadata][till_subscription]", sub.ID()), ""); err != nil {
		t.Fatal(err)
	}
	open := func() []stripe.CheckoutSession {
		t.Helper()
		list, err := o.fake.Client().OpenCheckoutSessions(o.ctx, cus)
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	all := open()
	want(t, "open at first", len(all), 2)
	o.clock.Add(time.Hour)
	o.check()
	got := o.subscription(sub.ID())
	if list := open(); len(list) != 1 || list[0].ID != got.StripeCheckoutSession {
		t.Fatalf("open %+v; till has %s", list, got.StripeCheckoutSession)
	}
	for _, cs := range all {
		if cs.ID != got.StripeCheckoutSession {
			o.deliver("checkout.session.expired", cs.ID)
		}
	}
	want(t, "waits for the customer", o.subscription(sub.ID()).Status, domain.SubIncomplete)
	if got, err := o.svc.CancelSubscription(o.ctx, backend, sub.ID(), false); err != nil || !got.Status.Final() {
		t.Fatalf("%+v, %v", got, err)
	}
	want(t, "open at last", len(open()), 0)
}

// That Stripe does not have the customer is no proof that nothing charges them,
// unless till's key is of the account that they were made at.
func TestNoSuchCustomerAtAnotherAccount(t *testing.T) {
	for _, flow := range []domain.Flow{domain.IntentFlow, domain.CheckoutFlow} {
		o := newOperated(t)
		sub, cus := o.lost(flow)
		path := map[domain.Flow]string{domain.IntentFlow: "/v1/subscriptions", domain.CheckoutFlow: "/v1/checkout/sessions"}[flow]
		made := o.posts(path)
		remember := o.fake.ForgetCustomers()
		refused := func(why string) {
			t.Helper()
			_, err := o.svc.CancelSubscription(o.ctx, backend, sub.ID(), false)
			wantErr(t, "cancel "+why, err, domain.ErrStripeUnavailable)
			_, _ = o.svc.Check(o.ctx, 100)
			want(t, "status "+why, o.subscription(sub.ID()).Status, domain.SubPending)
			want(t, "asked for again "+why, o.posts(path), made)
			o.clock.Add(time.Hour)
		}
		refused("while till does not know the account")
		o.account()
		o.fake.SetAccount("acct_other", false)
		refused("with another account")
		o.fake.SetAccount(stripetest.AccountID, false)
		o.fake.Fail("/v1/account", http.StatusServiceUnavailable, "api_error", "", "down", 100)
		refused("while Stripe does not say whose key it is")
		o.fake.Recover()
		if _, err := o.db.Exec(o.ctx, `UPDATE provider_accounts SET live = true, simulated = false`); err != nil {
			t.Fatal(err)
		}
		refused("with the test mode of a live account")
		if _, err := o.db.Exec(o.ctx, `UPDATE provider_accounts SET live = false, simulated = true`); err != nil {
			t.Fatal(err)
		}
		if flow == domain.IntentFlow {
			remember()
			if got, err := o.svc.CancelSubscription(o.ctx, backend, sub.ID(), false); err != nil || got.Status != domain.SubCanceled {
				t.Fatalf("with the right key: %+v, %v", got, err)
			}
			want(t, "goes on charging", len(o.charging(cus)), 0)
			continue
		}
		// Gone at its own account.
		if got, err := o.svc.CancelSubscription(o.ctx, backend, sub.ID(), false); err != nil || !got.Status.Final() {
			t.Fatalf("gone at the account: %+v, %v", got, err)
		}
	}
}

// A webhook that records the second subscription just as a look cancels it does not
// have both canceled.
func TestSecondSubscriptionToldOfWhileCanceled(t *testing.T) {
	o := newOperated(t)
	var twin atomic.Pointer[string]
	o.fake.OnRequest = func(path string) {
		if id := twin.Load(); id != nil && path == "/v1/subscriptions/"+*id && twin.CompareAndSwap(id, nil) {
			o.deliver("customer.subscription.updated", *id)
		}
	}
	sub, cus := o.lost(domain.IntentFlow)
	id := o.twin(sub, cus, "price_trial", 0)
	twin.Store(&id)
	if _, err := o.subscribeAgain(); err != nil {
		t.Fatal(err)
	}
	want(t, "told of meanwhile", twin.Load() == nil, true)
	got := o.subscription(sub.ID())
	if live := o.charging(cus); len(live) != 1 || live[0] != got.StripeSubscription {
		t.Fatalf("goes on: %v; till has %s", live, got.StripeSubscription)
	}
	want(t, "status", got.Status, domain.SubTrialing)
	want(t, "told of once", count(o.events("shop"), "subscription.created"), 1)
}

// However webhooks, requests that are sent again and the poller meet, one of two
// subscriptions stays, and it is the one that till has.
func TestOneOfTwoSubscriptionsStays(t *testing.T) {
	o := newOperated(t)
	for round := range 40 {
		key := "k" + strconv.Itoa(round)
		o.fake.Lose("/v1/subscriptions")
		_, _ = o.subscribe(key, "trial")
		o.fake.Recover()
		sub, err := o.store.SubscriptionByKey(o.ctx, "shop", key)
		if err != nil {
			t.Fatal(err)
		}
		cus, err := o.store.StripeCustomer(o.ctx, "shop", sub.Customer)
		if err != nil {
			t.Fatal(err)
		}
		first := o.charging(cus)[0]
		twin := o.twin(sub, cus, "price_trial", 14)
		again := func(do func() error) func() {
			return func() {
				for range 20 {
					if do() == nil {
						return
					}
				}
				t.Error("never went through")
			}
		}
		tell := func(id string) func() {
			ev, err := stripe.ParseEvent(o.fake.Event("customer.subscription.updated", id))
			if err != nil {
				t.Fatal(err)
			}
			return again(func() error { return o.svc.HandleEvent(o.ctx, ev) })
		}
		var wg sync.WaitGroup
		for _, do := range []func(){tell(first), tell(twin), tell(twin),
			again(func() error { _, err := o.subscribe(key, "trial"); return err }),
			again(func() error { _, err := o.subscribe(key, "trial"); return err })} {
			wg.Go(do)
		}
		wg.Wait()
		got := o.subscription(sub.ID())
		if live := o.charging(cus); len(live) != 1 || live[0] != got.StripeSubscription || got.Status != domain.SubTrialing {
			t.Fatalf("round %d: goes on %v; till has %s, %s", round, live, got.StripeSubscription, got.Status)
		}
	}
}
