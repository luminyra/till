//go:build integration

package payments_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/luminyra/resil"
	"github.com/luminyra/till/internal/adapter/stripe"
	"github.com/luminyra/till/internal/adapter/stripe/stripetest"
	"github.com/luminyra/till/internal/application/payments"
	"github.com/luminyra/till/internal/domain"
)

// These tests go through the tables in resubmit.go: every state that a
// subscription may be left in while Stripe has several for it, with every news
// that may come next.

// several is a subscription of till's with two at Stripe.
type several struct {
	*operated
	flow        domain.Flow
	id, cus     string
	key         string
	stay, other string // what is to stay, and the other.
}

func (v *several) row() domain.Subscription { return v.subscription(v.id) }

func (v *several) state() string {
	switch sub := v.row(); {
	case sub.Status.Final():
		return "ended"
	case sub.Settled():
		return "settled"
	case sub.StripeSubscription != "":
		return "claimed"
	}
	return "empty"
}

// request sends the request for the subscription again.
func (v *several) request(ctx context.Context) error {
	r := domain.SubscriptionRequest{Customer: "alice", Plan: "trial", Flow: v.flow, IdempotencyKey: "k"}
	if v.flow == domain.CheckoutFlow {
		r.SuccessURL, r.CancelURL = "https://shop.example/ok", "https://shop.example/no"
	}
	_, err := v.svc.CreateSubscription(ctx, backend, r)
	return err
}

func (v *several) tell(kind, id string) error {
	ev, err := stripe.ParseEvent(v.fake.Event(kind, id))
	if err != nil {
		v.t.Fatal(err)
	}
	return v.svc.HandleEvent(v.ctx, ev)
}

func (v *several) poll() error {
	v.clock.Add(11 * time.Minute)
	_, err := v.svc.Check(v.ctx, 100)
	return err
}

// down has Stripe fail for what is about one subscription.
func (v *several) down(id string) {
	v.fake.Fail("/v1/subscriptions/"+id, http.StatusServiceUnavailable, "api_error", "", "down", 1000)
}

// newSeveral makes both, of which till knows neither.
func newSeveral(t *testing.T, flow domain.Flow) *several {
	t.Helper()
	v := &several{operated: newOperated(t), flow: flow}
	var sub domain.Subscription
	if flow == domain.IntentFlow {
		sub, v.cus = v.lost(flow)
		v.stay = v.charging(v.cus)[0]
	} else {
		if err := v.request(v.ctx); err != nil {
			t.Fatal(err)
		}
		var err error
		if sub, err = v.store.SubscriptionByKey(v.ctx, "shop", "k"); err != nil {
			t.Fatal(err)
		}
		if v.cus, err = v.store.StripeCustomer(v.ctx, "shop", "alice"); err != nil {
			t.Fatal(err)
		}
		v.stay = v.fake.Complete(sub.StripeCheckoutSession, stripetest.CardVisa)
	}
	v.id = sub.ID()
	v.other = v.twin(sub, v.cus, "price_trial", 14)
	want(t, "at first", v.state(), "empty")
	want(t, "going on at first", len(v.charging(v.cus)), 2)
	return v
}

// left are the ways in which a look is stopped, and the state that it leaves.
var left = []struct {
	name, state string
	stop        func(v *several)
}{
	{"nobody looked", "empty", func(*several) {}},
	{"listing fails", "empty", func(v *several) {
		v.fake.Fail("/v1/subscriptions", http.StatusServiceUnavailable, "api_error", "", "down", 1000)
		_ = v.tell("customer.subscription.updated", v.stay)
		_ = v.poll()
		v.fake.Recover()
	}},
	{"exit while listing", "empty", func(v *several) { v.exitAt("/v1/subscriptions") }},
	{"exit after claiming", "claimed", func(v *several) { v.claim(v.stay) }},
	{"exit after claiming the later one", "claimed", func(v *several) {
		v.stay, v.other = v.other, v.stay
		v.claim(v.stay)
	}},
	{"exit while canceling", "claimed", func(v *several) { v.exitAt("/v1/subscriptions/" + v.other) }},
	{"canceling fails", "claimed", func(v *several) {
		v.down(v.other)
		_ = v.tell("customer.subscription.updated", v.stay)
		v.fake.Recover()
	}},
	{"one of two others is canceled", "claimed", func(v *several) {
		second := v.twin(v.row(), v.cus, "price_trial", 14)
		v.down(second)
		_ = v.tell("customer.subscription.updated", v.stay)
		v.fake.Recover()
		want(v.t, "going on", len(v.charging(v.cus)), 2)
		v.other = second
	}},
	{"reading the one that stays fails", "claimed", func(v *several) {
		v.down(v.stay)
		_ = v.tell("customer.subscription.updated", v.other)
		v.fake.Recover()
		want(v.t, "going on", len(v.charging(v.cus)), 1)
	}},
}

func (v *several) claim(id string) {
	v.t.Helper()
	if got, err := v.store.ClaimSubscription(v.ctx, v.id, id); err != nil || got != id {
		v.t.Fatalf("claimed %s, %v", got, err)
	}
}

// exitAt has the process that looks be gone when it asks Stripe for a path.
func (v *several) exitAt(path string) {
	v.t.Helper()
	ctx, exit := context.WithCancel(v.ctx)
	defer exit()
	asked := make(chan struct{})
	gone := false
	v.fake.OnRequest = func(p string) {
		if p == path && !gone {
			gone = true
			exit()
			close(asked)
			panic(http.ErrAbortHandler) // Stripe never got it.
		}
	}
	ev, err := stripe.ParseEvent(v.fake.Event("customer.subscription.updated", v.stay))
	if err != nil {
		v.t.Fatal(err)
	}
	if err := v.svc.HandleEvent(ctx, ev); err == nil {
		v.t.Fatal("went through though the process was gone")
	}
	<-asked
	v.fake.OnRequest = nil
}

// news is what may come next, and how many go on charging after it.
var news = []struct {
	name  string
	stays int
	come  func(v *several) error
}{
	{"webhook of the one that stays", 1, func(v *several) error { return v.tell("customer.subscription.updated", v.stay) }},
	{"webhook of the other", 1, func(v *several) error { return v.tell("customer.subscription.updated", v.other) }},
	{"invoice of the one that stays", 1, func(v *several) error { return v.invoice(v.stay) }},
	{"invoice of the other", 1, func(v *several) error { return v.invoice(v.other) }},
	{"warning of the end of the trial", 1, func(v *several) error { return v.tell("customer.subscription.trial_will_end", v.stay) }},
	{"poller", 1, func(v *several) error { return v.poll() }},
	{"poller after days", 1, func(v *several) error { v.clock.Add(80 * time.Hour); return v.poll() }},
	{"request sent again", 1, func(v *several) error {
		err := v.request(v.ctx)
		if v.flow == domain.CheckoutFlow && err == nil {
			err = v.poll() // the request returns what there is.
		}
		return err
	}},
	{"cancel at once", 0, func(v *several) error {
		_, err := v.svc.CancelSubscription(v.ctx, backend, v.id, false)
		return err
	}},
	{"cancel with the period", 0, func(v *several) error {
		_, err := v.svc.CancelSubscription(v.ctx, backend, v.id, true)
		return err
	}},
	{"customer deleted", 0, func(v *several) error {
		if _, err := v.svc.CloseCustomer(v.ctx, "shop", "alice", v.clock.Now()); err != nil {
			return err
		}
		v.clock.Add(time.Hour)
		_, err := v.svc.SettleClosures(v.ctx)
		if open := v.open(); err == nil && len(open) > 0 && open[0].LastError != "" {
			return context.DeadlineExceeded // it is tried again.
		}
		return err
	}},
}

func (v *several) invoice(id string) error {
	inv, _ := v.fake.LatestInvoice(id)
	return v.tell("invoice.updated", inv)
}

// Whatever stopped a look, and whatever comes next, at most one goes on, and it is
// the one that till has. News that cannot be dealt with fails, and changes nothing
// that would hide the others.
func TestOneSubscriptionWhateverComesNext(t *testing.T) {
	for _, flow := range []domain.Flow{domain.IntentFlow, domain.CheckoutFlow} {
		for _, l := range left {
			for _, n := range news {
				t.Run(string(flow)+"/"+l.name+"/"+n.name, func(t *testing.T) {
					t.Parallel()
					v := newSeveral(t, flow)
					l.stop(v)
					want(t, "left", v.state(), l.state)
					if slices.Contains(v.charging(v.cus), v.other) {
						// It comes while the other cannot be canceled, more than once.
						v.down(v.other)
						for range 2 {
							err := n.come(v)
							if v.row().Settled() {
								t.Fatalf("settled while the other goes on (%v): %+v", err, v.row())
							}
							if err == nil && n.name != "poller" {
								t.Fatal("went through while the other goes on")
							}
						}
						v.fake.Recover()
						v.clock.Add(time.Hour)
					}
					if err := n.come(v); err != nil {
						t.Fatal(err)
					}
					v.ends(n.stays)
				})
			}
		}
	}
}

// ends checks what goes on now, after three more days, and whatever Stripe tells
// again.
func (v *several) ends(stays int) {
	v.t.Helper()
	check := func(when string) {
		v.t.Helper()
		live, sub := v.charging(v.cus), v.row()
		if len(live) != stays || stays == 1 && live[0] != sub.StripeSubscription {
			v.t.Fatalf("%s: goes on %v; till has %s, %s", when, live, sub.StripeSubscription, sub.Status)
		}
		if stays == 1 {
			want(v.t, when+": status", sub.Status, domain.SubTrialing)
		}
	}
	check("at once")
	for _, id := range []string{v.other, v.stay} {
		if err := v.tell("customer.subscription.updated", id); err != nil {
			v.t.Fatal(err)
		}
	}
	for range 3 {
		v.clock.Add(24 * time.Hour)
		if err := v.poll(); err != nil {
			v.t.Fatal(err)
		}
	}
	check("after three days")
	if n := count(v.events("shop"), "subscription.created"); n > 1 {
		v.t.Fatalf("told of %d times that it was made", n)
	}
}

// A customer who is deleted in Stripe while a subscription is not settled has it end
// here too, by whatever comes next, and whether Stripe still lists their
// subscriptions or not.
func TestCustomerDeletedAtStripe(t *testing.T) {
	for _, flow := range []domain.Flow{domain.IntentFlow, domain.CheckoutFlow} {
		for state, claimed := range map[string]bool{"empty": false, "claimed": true} {
			for answer, listed := range map[string]bool{"no such customer": false, "listed": true} {
				for _, n := range news {
					t.Run(string(flow)+"/"+state+"/"+answer+"/"+n.name, func(t *testing.T) {
						t.Parallel()
						v := newSeveral(t, flow)
						v.account()
						if claimed {
							v.claim(v.stay)
						}
						want(t, "left", v.state(), state)
						v.fake.DeleteCustomer(v.cus, listed)
						if claimed && !listed {
							// With the key of another account, that says nothing.
							v.fake.SetAccount("acct_other", false)
							if err := n.come(v); err == nil && n.name != "poller" {
								t.Fatal("went through with the key of another account")
							}
							want(t, "with the key of another account", v.state(), "claimed")
							v.fake.SetAccount(stripetest.AccountID, false)
							v.clock.Add(time.Hour)
						}
						// Asked for again, one that Stripe never told of is refused.
						if err := n.come(v); err != nil && (claimed || listed || !errors.Is(err, domain.ErrStripeRejected)) {
							t.Fatal(err)
						}
						want(t, "at once", v.row().Status.Final(), true)
						for _, id := range []string{v.other, v.stay} {
							if err := v.tell("customer.subscription.deleted", id); err != nil {
								t.Fatal(err)
							}
						}
						for range 3 {
							v.clock.Add(24 * time.Hour)
							if err := v.poll(); err != nil {
								t.Fatal(err)
							}
						}
						want(t, "after three days", v.row().Status.Final(), true)
					})
				}
			}
		}
	}
}

// The reconciliation of what one of two charged deals with both.
func TestOneSubscriptionByReconciliation(t *testing.T) {
	for _, claimed := range []bool{false, true} {
		o := newOperated(t)
		sub, cus := o.lost(domain.IntentFlow)
		first := o.charging(cus)[0]
		twin := o.twin(sub, cus, "price_pro", 0)
		_, pi := o.fake.LatestInvoice(twin)
		o.fake.Pay(pi, stripetest.CardVisa)
		if claimed {
			if _, err := o.store.ClaimSubscription(o.ctx, sub.ID(), first); err != nil {
				t.Fatal(err)
			}
		}
		o.fake.Fail("/v1/subscriptions/"+twin, http.StatusServiceUnavailable, "api_error", "", "down", 1000)
		if _, err := o.svc.Reconcile(o.ctx, o.clock.Now()); err == nil {
			t.Fatal("reconciled while the other goes on")
		}
		want(t, "settled meanwhile", o.subscription(sub.ID()).Settled(), false)
		o.fake.Recover()
		if _, err := o.svc.Reconcile(o.ctx, o.clock.Now()); err != nil {
			t.Fatal(err)
		}
		if live := o.charging(cus); len(live) != 1 || live[0] != o.subscription(sub.ID()).StripeSubscription {
			t.Fatalf("goes on: %v", live)
		}
		want(t, "due to be refunded", len(o.due("")), 1)
	}
}

// One that is made after till settled on another is ended by its own webhook, or by
// what it charges, however often the first one is told of.
func TestSubscriptionMadeAfterAnotherSettled(t *testing.T) {
	for _, by := range []string{"webhook", "invoice", "reconciliation", "deletion"} {
		o := newOperated(t)
		sub := o.active("s1", "pro")
		cus, err := o.store.StripeCustomer(o.ctx, "shop", "alice")
		if err != nil {
			t.Fatal(err)
		}
		late := o.twin(sub, cus, "price_pro", 0)
		inv, pi := o.fake.LatestInvoice(late)
		o.fake.Pay(pi, stripetest.CardVisa)
		o.deliver("customer.subscription.updated", sub.StripeSubscription)
		want(t, "only the first is told of", len(o.charging(cus)), 2)
		switch by {
		case "webhook":
			o.deliver("customer.subscription.created", late)
		case "invoice":
			o.deliver("invoice.paid", inv)
		case "deletion":
			o.deleted("shop", "alice")
			o.settles()
			want(t, "goes on for a deleted customer", len(o.charging(cus)), 0)
			continue
		default:
			if _, err := o.svc.Reconcile(o.ctx, o.clock.Now()); err != nil {
				t.Fatal(err)
			}
		}
		if live := o.charging(cus); len(live) != 1 || live[0] != sub.StripeSubscription {
			t.Fatalf("by %s goes on: %v", by, live)
		}
		want(t, "due to be refunded", len(o.due("")), 1)
	}
}

// wire is between till and Stripe.
type wire struct {
	// refuse has a request not reach Stripe, and answered is called once Stripe
	// has answered one, before till hears of it.
	refuse   func(r *http.Request) bool
	answered func(r *http.Request)
}

func (w *wire) RoundTrip(r *http.Request) (*http.Response, error) {
	if w.refuse != nil && w.refuse(r) {
		return nil, errors.New("connection refused")
	}
	resp, err := http.DefaultTransport.RoundTrip(r)
	if err == nil && w.answered != nil {
		w.answered(r)
	}
	return resp, err
}

func (o *operated) over(w *wire) {
	o.t.Helper()
	c, err := stripe.New(stripe.Config{SecretKey: stripetest.SecretKey, BaseURL: o.fake.URL, HTTP: &http.Client{Transport: w}, Retry: resil.Retry{Attempts: 1}})
	if err != nil {
		o.t.Fatal(err)
	}
	o.change(func(in *payments.Settings, _ *payments.App) { in.Stripe = c })
}

// A subscription that was ended here while Stripe made two for it has none go on,
// and the webhook that tells of one is not done before.
func TestEndedWhileSeveralAreMade(t *testing.T) {
	v := newSeveral(t, domain.IntentFlow)
	if _, err := v.db.Exec(v.ctx, `UPDATE subscriptions SET status = 'canceled', canceled_at = now()`); err != nil {
		t.Fatal(err)
	}
	w := &wire{}
	v.over(w)
	for _, id := range []string{v.other, v.stay} {
		w.refuse = func(r *http.Request) bool {
			return r.Method == http.MethodDelete && r.URL.Path == "/v1/subscriptions/"+id
		}
		for range 2 {
			if err := v.tell("customer.subscription.updated", v.stay); err == nil {
				t.Fatalf("done while %s goes on", id)
			}
		}
	}
	want(t, "goes on meanwhile", len(v.charging(v.cus)), 1)
	w.refuse = nil
	if err := v.tell("customer.subscription.updated", v.stay); err != nil {
		t.Fatal(err)
	}
	want(t, "goes on", len(v.charging(v.cus)), 0)
	want(t, "status", v.row().Status, domain.SubCanceled)
}

// The answer to a request looks for others when one was claimed meanwhile, be it
// the one that the request made or another.
func TestAnswerAfterAClaim(t *testing.T) {
	for _, own := range []bool{true, false} {
		o := newOperated(t)
		w, made := &wire{}, false
		o.over(w)
		w.answered = func(r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/v1/subscriptions" || made {
				return
			}
			made = true
			sub, err := o.store.SubscriptionByKey(o.ctx, "shop", "k")
			if err != nil {
				t.Error(err)
				return
			}
			cus, err := o.store.StripeCustomer(o.ctx, "shop", "alice")
			if err != nil {
				t.Error(err)
				return
			}
			claimed := o.charging(cus)[0]
			if other := o.twin(sub, cus, "price_trial", 14); !own {
				claimed = other
			}
			if _, err := o.store.ClaimSubscription(o.ctx, sub.ID(), claimed); err != nil {
				t.Error(err)
			}
		}
		got, err := o.svc.CreateSubscription(o.ctx, backend, domain.SubscriptionRequest{Customer: "alice", Plan: "trial", IdempotencyKey: "k"})
		if err != nil {
			t.Fatal(err)
		}
		if live := o.charging(got.StripeCustomer); !made || len(live) != 1 || live[0] != o.subscription(got.ID()).StripeSubscription {
			t.Fatalf("own %v: goes on: %v; till has %+v", own, live, got)
		}
	}
}

// A checkout that expired does not end a subscription that another may start, when
// till knew of neither.
func TestExpiredCheckoutOfTwo(t *testing.T) {
	o := newOperated(t)
	sub, cus := o.lost(domain.CheckoutFlow)
	client := o.fake.Client()
	list, err := client.OpenCheckoutSessions(o.ctx, cus)
	if err != nil || len(list) != 1 {
		t.Fatalf("%+v, %v", list, err)
	}
	if _, err := client.CreateCheckoutSession(o.ctx, stripe.NewParams().Set("mode", "subscription").Set("customer", cus).
		Set("line_items[0][price]", "price_trial").Int("line_items[0][quantity]", 1).Set("success_url", "https://shop.example/ok").
		Set("client_reference_id", sub.ID()).Set("metadata[till_subscription]", sub.ID()).
		Set("subscription_data[metadata][till_subscription]", sub.ID()), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := client.ExpireCheckoutSession(o.ctx, list[0].ID, ""); err != nil {
		t.Fatal(err)
	}
	o.deliver("checkout.session.expired", list[0].ID)
	got := o.subscription(sub.ID())
	want(t, "status", got.Status, domain.SubIncomplete)
	want(t, "the open one is kept", got.StripeCheckoutSession != "" && got.StripeCheckoutSession != list[0].ID, true)
}
