//go:build integration

package payments_test

import (
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/luminyra/till/internal/adapter/stripe"
	"github.com/luminyra/till/internal/adapter/stripe/stripetest"
	"github.com/luminyra/till/internal/application/payments"
	"github.com/luminyra/till/internal/domain"
)

// operated is an env whose settings change while it works.
type operated struct {
	*env
	now atomic.Pointer[payments.Settings]
}

func newOperated(t *testing.T) *operated {
	o := &operated{}
	o.env = newEnvWith(t, func(fake *stripetest.Server) func() *payments.Settings {
		in := shopSettings(fake)
		o.now.Store(&in)
		return o.now.Load
	})
	return o
}

// change replaces the settings, as a change in the console does.
func (o *operated) change(f func(in *payments.Settings, shop *payments.App)) {
	in := *o.now.Load()
	in.Apps = maps.Clone(in.Apps)
	shop := in.Apps["shop"]
	shop.Plans, shop.Packs = slices.Clone(shop.Plans), slices.Clone(shop.Packs)
	f(&in, &shop)
	in.Apps["shop"] = shop
	o.now.Store(&in)
}

func (o *operated) subscribe(key, plan string) (domain.Subscription, error) {
	return o.svc.CreateSubscription(o.ctx, backend, domain.SubscriptionRequest{Customer: "c-" + key, Plan: plan, IdempotencyKey: key})
}

// A new price is for new subscriptions. Those there are keep theirs, and stay of
// the plan.
func TestNewPriceOfPlan(t *testing.T) {
	o := newOperated(t)
	o.fake.AddPrice("price_pro_2", 1900, "usd", "month", 1)
	first, err := o.subscribe("s1", "pro")
	if err != nil {
		t.Fatal(err)
	}
	o.change(func(_ *payments.Settings, shop *payments.App) {
		shop.Plans[0].StripePrice, shop.Plans[0].OldPrices = "price_pro_2", []string{"price_pro"}
	})
	again, err := o.subscribe("s1", "pro")
	if err != nil || again.ID() != first.ID() {
		t.Fatalf("asked for again after the change: %+v, %v", again, err)
	}
	second, err := o.subscribe("s2", "pro")
	if err != nil {
		t.Fatal(err)
	}
	for _, sub := range []domain.Subscription{first, second} {
		o.deliver("customer.subscription.updated", sub.StripeSubscription)
	}
	first, second = o.subscription(first.ID()), o.subscription(second.ID())
	want(t, "the price of the first", first.StripePrice, "price_pro")
	want(t, "the plan of the first", first.Plan, "pro")
	want(t, "the price of the second", second.StripePrice, "price_pro_2")
	plans, err := o.svc.Plans(o.ctx, backend)
	if err != nil {
		t.Fatal(err)
	}
	want(t, "what the plan costs now", plans[slices.IndexFunc(plans, func(p domain.Plan) bool { return p.ID == "pro" })].Amount, 1900)
}

// A subscription that Stripe did not answer for is asked for again as it was:
// with another price, Stripe would refuse the idempotency key.
func TestPriceChangesWhileStripeIsAway(t *testing.T) {
	o := newOperated(t)
	o.fake.AddPrice("price_pro_2", 1900, "usd", "month", 1)
	o.fake.Fail("/v1/subscriptions", 503, "api_error", "", "down", 3)
	_, err := o.subscribe("s1", "trial")
	wantErr(t, "Stripe down", err, domain.ErrStripeUnavailable)
	o.change(func(_ *payments.Settings, shop *payments.App) {
		shop.Plans = slices.DeleteFunc(shop.Plans, func(p domain.Plan) bool { return p.ID == "trial" })
	})
	sub, err := o.subscribe("s1", "trial")
	if err != nil {
		t.Fatal(err)
	}
	want(t, "price", sub.StripePrice, "price_trial")
	want(t, "status", sub.Status, domain.SubTrialing)
}

func TestRetired(t *testing.T) {
	o := newOperated(t)
	sub, err := o.subscribe("s1", "pro")
	if err != nil {
		t.Fatal(err)
	}
	buy := domain.PaymentRequest{Customer: "alice", Pack: "pts-100", IdempotencyKey: "p1"}
	bought, err := o.svc.CreatePayment(o.ctx, backend, buy)
	if err != nil {
		t.Fatal(err)
	}
	o.change(func(_ *payments.Settings, shop *payments.App) {
		shop.Plans[0].Retired, shop.Packs[0].Retired = true, true
	})

	_, err = o.subscribe("s2", "pro")
	wantErr(t, "a retired plan", err, domain.ErrInvalid)
	_, err = o.svc.CreatePayment(o.ctx, backend, domain.PaymentRequest{Customer: "alice", Pack: "pts-100", IdempotencyKey: "p2"})
	wantErr(t, "a retired pack", err, domain.ErrNotFound)
	plans, err := o.svc.Plans(o.ctx, backend)
	if err != nil || slices.ContainsFunc(plans, func(p domain.Plan) bool { return p.ID == "pro" }) {
		t.Fatalf("offered %+v, %v", plans, err)
	}
	if packs, _ := o.svc.Packs(o.ctx, backend); len(packs) != 1 {
		t.Fatalf("offered %+v", packs)
	}

	// What was begun goes on.
	if again, err := o.svc.CreatePayment(o.ctx, backend, buy); err != nil || again.ID() != bought.ID() {
		t.Fatalf("the purchase asked for again: %+v, %v", again, err)
	}
	o.fake.Pay(bought.StripePaymentIntent, stripetest.CardVisa)
	o.deliver("payment_intent.succeeded", bought.StripePaymentIntent)
	b, err := o.svc.Balance(o.ctx, backend, "alice", "PTS")
	if err != nil {
		t.Fatal(err)
	}
	want(t, "points", b.Available, 100)
	if sub, err = o.svc.CancelSubscription(o.ctx, backend, sub.ID(), false); err != nil || sub.Status != domain.SubCanceled {
		t.Fatalf("canceled %+v, %v", sub, err)
	}
}

// A provider that is closed takes nothing new; an app may leave one out.
func TestClosedProvider(t *testing.T) {
	for name, closed := range map[string]func(*payments.Settings, *payments.App){
		"for all": func(in *payments.Settings, _ *payments.App) {
			in.Closed = map[domain.Provider]bool{domain.Stripe: true}
		},
		"for the app": func(_ *payments.Settings, shop *payments.App) {
			shop.Providers = []domain.Provider{domain.Alipay}
		},
	} {
		t.Run(name, func(t *testing.T) {
			o := newOperated(t)
			paid := o.paid(backend, "paid", 2500)
			open := o.order(backend, "open", 900)
			sub, err := o.subscribe("s1", "pro")
			if err != nil {
				t.Fatal(err)
			}
			o.change(closed)
			_, err = o.svc.CreatePayment(o.ctx, backend, domain.PaymentRequest{Customer: "alice", Purpose: domain.Order, Amount: 1, Currency: "USD", IdempotencyKey: "new"})
			wantErr(t, "a payment", err, domain.ErrUnsupported)
			_, err = o.subscribe("s2", "pro")
			wantErr(t, "a subscription", err, domain.ErrUnsupported)
			if _, flows := o.svc.Packs(o.ctx, backend); len(flows) != 0 {
				t.Fatalf("flows %v", flows)
			}

			if rf, err := o.svc.RefundPayment(o.ctx, backend, payments.RefundRequest{PaymentID: paid.ID(), IdempotencyKey: "r"}); err != nil || rf.Status != domain.RefundSucceeded {
				t.Fatalf("refund %+v, %v", rf, err)
			}
			o.fake.Pay(open.StripePaymentIntent, stripetest.CardVisa)
			o.deliver("payment_intent.succeeded", open.StripePaymentIntent)
			want(t, "a payment begun before", o.payment(open.ID()).Status, domain.Succeeded)
			if _, err := o.svc.CancelSubscription(o.ctx, backend, sub.ID(), false); err != nil {
				t.Fatal(err)
			}
			if _, err := o.svc.Reconcile(o.ctx, o.clock.Now()); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// TestKeysChangeUnderWay rolls the key while payments, refunds and events are
// under way: Stripe takes the old key no more at a moment of its own, before
// till has the new one. All of it ends as asked for, once.
func TestKeysChangeUnderWay(t *testing.T) {
	const n = 24
	o := newOperated(t)
	paid := make([]domain.Payment, n)
	for i := range paid {
		paid[i] = o.paid(backend, "paid"+string(rune('a'+i)), 1000)
	}
	// Connections are kept: one for each request would use up the ports of the
	// machine that the tests run on.
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConnsPerHost = 4 * n
	t.Cleanup(transport.CloseIdleConnections)
	hc := &http.Client{Transport: transport, Timeout: 30 * time.Second}
	client := func(key string) *stripe.Client {
		c, err := stripe.New(stripe.Config{SecretKey: key, BaseURL: o.fake.URL, HTTP: hc})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	o.change(func(in *payments.Settings, _ *payments.App) { in.Stripe = client(stripetest.SecretKey) })
	var wg sync.WaitGroup
	start := make(chan struct{})
	wg.Go(func() {
		<-start
		for _, key := range []string{"sk_test_2", "sk_test_3", "sk_test_4"} {
			o.fake.SetKey(key)
			o.change(func(in *payments.Settings, _ *payments.App) { in.Stripe = client(key) })
		}
	})
	// A caller tries again what till could not do now.
	insist := func(do func() error) {
		for range 200 {
			if err := do(); err == nil {
				return
			} else if !errors.Is(err, domain.ErrStripeUnavailable) {
				t.Error(err)
				return
			}
		}
		t.Error("never went through")
	}
	for i := range n {
		key := string(rune('a' + i))
		wg.Go(func() {
			<-start
			insist(func() error {
				_, err := o.svc.CreatePayment(o.ctx, backend, domain.PaymentRequest{Customer: "alice", Purpose: domain.Order, Amount: 500, Currency: "USD", IdempotencyKey: "new" + key})
				return err
			})
		})
		wg.Go(func() {
			<-start
			insist(func() error {
				rf, err := o.svc.RefundPayment(o.ctx, backend, payments.RefundRequest{PaymentID: paid[i].ID(), IdempotencyKey: "r" + key})
				if err == nil && rf.Status == domain.RefundFailed {
					return errors.New("the refund was given up: " + rf.FailureReason)
				}
				if err == nil && rf.Status == domain.RefundPending {
					return domain.ErrStripeUnavailable
				}
				return err
			})
		})
		wg.Go(func() {
			<-start
			insist(func() error { _, err := o.subscribe("sub"+key, "pro"); return err })
		})
	}
	close(start)
	wg.Wait()

	intents, refunds, subs := map[string]int{}, map[string]int{}, map[string]int{}
	for i := range n {
		key := string(rune('a' + i))
		p, err := o.store.PaymentByKey(o.ctx, "shop", "new"+key, false)
		if err != nil || p.Status != domain.RequiresPayment {
			t.Errorf("payment %s: %s, %v", key, p.Status, err)
		}
		intents[p.StripePaymentIntent]++
		if got := o.payment(paid[i].ID()); got.AmountRefunded != 1000 {
			t.Errorf("payment %s refunded %d", key, got.AmountRefunded)
		}
		list, err := o.store.Refunds(o.ctx, paid[i].ID())
		if err != nil || len(list) != 1 {
			t.Errorf("refunds of %s: %d, %v", key, len(list), err)
		}
		for _, rf := range list {
			refunds[rf.StripeRefund]++
		}
		sub, err := o.store.SubscriptionByKey(o.ctx, "shop", "sub"+key)
		if err != nil || sub.Status != domain.SubIncomplete {
			t.Errorf("subscription %s: %s, %v", key, sub.Status, err)
		}
		subs[sub.StripeSubscription]++
	}
	for what, ids := range map[string]map[string]int{"intents": intents, "refunds": refunds, "subscriptions": subs} {
		if len(ids) != n || ids[""] != 0 {
			t.Errorf("%d %s for %d requests", len(ids), what, n)
		}
	}
	// No object was asked for under two idempotency keys.
	keys := map[string]bool{}
	for _, r := range o.fake.Requests() {
		if r.Method == "POST" && strings.HasSuffix(r.IdempotencyKey, ":create") {
			keys[r.Path+" "+r.IdempotencyKey] = true
		}
	}
	want(t, "objects at Stripe", len(keys), 4*n) // n paid before, then n of each kind.
	if r, err := o.svc.Reconcile(o.ctx, o.clock.Now()); err != nil || len(r.Problems) != 0 {
		t.Errorf("reconciled with %+v, %v", r.Problems, err)
	}
}
