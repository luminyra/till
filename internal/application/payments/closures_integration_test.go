//go:build integration

package payments_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/luminyra/till/internal/adapter/stripe"
	"github.com/luminyra/till/internal/adapter/stripe/stripetest"
	"github.com/luminyra/till/internal/application/payments"
	"github.com/luminyra/till/internal/domain"
)

var mall = payments.Caller{App: "mall", User: "alice"}

// deleted tells till that ward deleted a user of an app.
func (e *env) deleted(app, user string) {
	e.t.Helper()
	if err := e.svc.CustomerDeleted(e.ctx, app, user, e.clock.Now()); err != nil {
		e.t.Fatalf("%s of %s deleted: %v", user, app, err)
	}
}

// pass makes a pass over each closure that is due, and returns how many.
func (e *env) pass() int {
	e.t.Helper()
	n, err := e.svc.SettleClosures(e.ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	return n
}

// open returns the closures that are not settled.
func (e *env) open() []payments.Closure {
	e.t.Helper()
	list, err := e.svc.Closures(e.ctx, 100)
	if err != nil {
		e.t.Fatal(err)
	}
	return list
}

// settles makes the passes that settle every closure.
func (e *env) settles() {
	e.t.Helper()
	for range 10 {
		e.pass()
		if len(e.open()) == 0 {
			return
		}
		e.clock.Add(16 * time.Minute)
	}
	e.t.Fatalf("not settled: %+v", e.open())
}

// waits checks that the only closure waits, or failed, for want.
func (e *env) waitsFor(want string) {
	e.t.Helper()
	if list := e.open(); len(list) != 1 || !strings.Contains(list[0].LastError, want) {
		e.t.Fatalf("closures %+v; want one that says %q", list, want)
	}
}

func (e *env) stripeStatus(sub domain.Subscription) (string, bool) {
	return e.fake.SubscriptionStatus(sub.StripeSubscription)
}

func TestDeletedCustomerSubscription(t *testing.T) {
	e := newEnv(t)
	sub := e.active("s1", "pro")
	bobs := e.subscribe(bob, domain.SubscriptionRequest{Plan: "pro", IdempotencyKey: "s2"})
	sales, balance := e.balance("sales:USD"), e.balance("stripe:USD")

	e.deleted("shop", "alice")
	want(t, "passes", e.pass(), 1)
	got := e.subscription(sub.ID())
	want(t, "keeps the period that was paid", got.Status, domain.SubActive)
	want(t, "ends with it", got.CancelAtPeriodEnd, true)
	want(t, "until", got.CurrentPeriodEnd.Equal(sub.CurrentPeriodEnd), true)
	status, ends := e.stripeStatus(sub)
	want(t, "at Stripe", status, stripe.SubActive)
	want(t, "ends at Stripe", ends, true)
	want(t, "told", slices.Contains(e.events("shop"), "subscription.updated"), true)

	// Not settled before what was under way when she was deleted is over.
	want(t, "open", len(e.open()), 1)
	want(t, "not due", e.pass(), 0)
	e.clock.Add(10 * time.Minute)
	want(t, "passes", e.pass(), 1)
	want(t, "open", len(e.open()), 0)

	// The event again, and late ones, change nothing.
	e.deleted("shop", "alice")
	want(t, "passes", e.pass(), 0)
	want(t, "open", len(e.open()), 0)

	// The period ends, and nothing is charged. What she paid stays.
	e.clock.Set(sub.CurrentPeriodEnd)
	want(t, "last invoice", e.fake.Renew(sub.StripeSubscription, ""), "")
	e.deliver("customer.subscription.deleted", sub.StripeSubscription)
	want(t, "ended", e.subscription(sub.ID()).Status, domain.SubCanceled)
	want(t, "sales", e.balance("sales:USD"), sales)
	want(t, "Stripe's balance", e.balance("stripe:USD"), balance)
	want(t, "invoices", len(e.invoices(sub.ID())), 1)
	for _, r := range e.fake.Requests() {
		if strings.HasPrefix(r.Path, "/v1/refunds") {
			t.Fatalf("refunded: %+v", r)
		}
	}
	// Bob is not concerned.
	want(t, "bob's", e.subscription(bobs.ID()).Status, domain.SubIncomplete)
}

func TestDeletedCustomerTrial(t *testing.T) {
	e := newEnv(t)
	sub := e.subscribe(alice, domain.SubscriptionRequest{Plan: "trial", IdempotencyKey: "s1"})
	want(t, "status", sub.Status, domain.SubTrialing)
	e.deleted("shop", "alice")
	e.settles()
	got := e.subscription(sub.ID())
	want(t, "status", got.Status, domain.SubTrialing)
	want(t, "ends with the trial", got.CancelAtPeriodEnd, true)
	e.clock.Set(sub.TrialEnd)
	want(t, "charged", e.fake.Renew(sub.StripeSubscription, stripetest.CardVisa), "")
}

func TestDeletedCustomerIsSoldNothing(t *testing.T) {
	e := newEnv(t)
	sub := e.active("s1", "pro")
	e.grant(payments.GrantRequest{Amount: 100, Key: "g1"})
	before := e.order(backend, "before", 700)
	if _, err := e.svc.Spend(e.ctx, backend, payments.SpendRequest{Customer: "alice", Currency: "PTS", ID: "done", Amount: 10}); err != nil {
		t.Fatal(err)
	}
	e.deleted("shop", "alice")
	e.settles()

	for name, call := range map[string]func() error{
		"subscribe": func() error {
			_, err := e.svc.CreateSubscription(e.ctx, alice, domain.SubscriptionRequest{Plan: "pro", IdempotencyKey: "new"})
			return err
		},
		"the backend subscribes": func() error {
			_, err := e.svc.CreateSubscription(e.ctx, backend, domain.SubscriptionRequest{Customer: "alice", Plan: "team", IdempotencyKey: "new2"})
			return err
		},
		"checkout": func() error {
			_, err := e.svc.CreateSubscription(e.ctx, alice, domain.SubscriptionRequest{Plan: "pro", Flow: domain.CheckoutFlow, IdempotencyKey: "new3",
				SuccessURL: "https://shop.example/ok", CancelURL: "https://shop.example/no"})
			return err
		},
		"resume": func() error { _, err := e.svc.ResumeSubscription(e.ctx, alice, sub.ID()); return err },
		"change": func() error { _, err := e.svc.ChangeSubscription(e.ctx, backend, sub.ID(), "team", "c1"); return err },
		"order": func() error {
			_, err := e.svc.CreatePayment(e.ctx, backend, domain.PaymentRequest{Customer: "alice", Purpose: domain.Order, Amount: 100, Currency: "USD", IdempotencyKey: "o9"})
			return err
		},
		"top up": func() error {
			_, err := e.svc.CreatePayment(e.ctx, alice, domain.PaymentRequest{Purpose: domain.TopUp, Amount: 1000, Currency: "USD", IdempotencyKey: "t9"})
			return err
		},
		"spend": func() error {
			_, err := e.svc.Spend(e.ctx, backend, payments.SpendRequest{Customer: "alice", Currency: "PTS", ID: "new", Amount: 1})
			return err
		},
		"hold": func() error {
			_, err := e.svc.Spend(e.ctx, backend, payments.SpendRequest{Customer: "alice", Currency: "PTS", ID: "new2", Amount: 1, Hold: true})
			return err
		},
		"grant": func() error {
			_, err := e.svc.Grant(e.ctx, backend, payments.GrantRequest{Customer: "alice", Currency: "PTS", Amount: 1, Key: "g9"})
			return err
		},
		"an operator grants": func() error {
			_, err := e.svc.GrantCredit(e.ctx, payments.Operator{ID: "op"}, payments.OperatorGrant{App: "shop", Customer: "alice", Currency: "PTS", Amount: 1, Reason: "sorry", Key: "0123456789abcdef"})
			return err
		},
	} {
		wantErr(t, name, call(), domain.ErrCustomerDeleted)
	}
	want(t, "still ends", e.subscription(sub.ID()).CancelAtPeriodEnd, true)
	// What was done before is read and repeated as it was.
	want(t, "earlier order", e.order(backend, "before", 700).ID(), before.ID())
	want(t, "canceled", e.payment(before.ID()).Status, domain.Canceled)
	if _, err := e.svc.Spend(e.ctx, backend, payments.SpendRequest{Customer: "alice", Currency: "PTS", ID: "done", Amount: 10}); err != nil {
		t.Fatalf("a spend repeated: %v", err)
	}
	if _, err := e.svc.Grant(e.ctx, backend, payments.GrantRequest{Customer: "alice", Currency: "PTS", Amount: 100, Key: "g1"}); err != nil {
		t.Fatalf("a grant repeated: %v", err)
	}
	// Money can still go back.
	inv := e.invoices(sub.ID())[0]
	if _, err := e.svc.RefundPayment(e.ctx, backend, payments.RefundRequest{PaymentID: inv.PaymentID, IdempotencyKey: "r1"}); err != nil {
		t.Fatalf("refund: %v", err)
	}
	// The other customers buy as before.
	if _, err := e.svc.CreateSubscription(e.ctx, bob, domain.SubscriptionRequest{Plan: "pro", IdempotencyKey: "b1"}); err != nil {
		t.Fatal(err)
	}
}

func TestDeletedCustomerHolds(t *testing.T) {
	e := newEnv(t)
	hold := func(customer, id string) {
		t.Helper()
		if _, err := e.svc.Grant(e.ctx, backend, payments.GrantRequest{Customer: customer, Currency: "PTS", Amount: 100, Key: "g-" + id}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.Spend(e.ctx, backend, payments.SpendRequest{Customer: customer, Currency: "PTS", ID: id, Amount: 60, Hold: true}); err != nil {
			t.Fatal(err)
		}
	}
	hold("alice", "job:1")
	hold("alice", "job:2")
	// The account of another customer whose ID begins as hers does.
	hold("alice:2", "job:3")
	e.deleted("shop", "alice")
	e.pass()
	for id, status := range map[string]domain.SpendStatus{"job:1": domain.SpendReleased, "job:2": domain.SpendReleased, "job:3": domain.SpendHeld} {
		sp, err := e.svc.GetSpend(e.ctx, backend, id)
		if err != nil {
			t.Fatal(err)
		}
		want(t, id, sp.Status, status)
	}
	b, err := e.svc.Balance(e.ctx, backend, "alice", "PTS")
	if err != nil {
		t.Fatal(err)
	}
	want(t, "credit kept", b.Available, 200)
	want(t, "held", b.Held, 0)
	e.lotsAddUp()
	_, err = e.svc.CaptureSpend(e.ctx, backend, "job:1", 0)
	wantErr(t, "capture what was released", err, domain.ErrSpendClosed)
	e.settles()
}

func TestDeletedWhilePaying(t *testing.T) {
	e := newEnv(t)
	waiting := e.order(backend, "waiting", 1000)
	bank := e.order(backend, "bank", 2000)
	e.fake.Pay(bank.StripePaymentIntent, stripetest.BankDebit)
	e.deliver("payment_intent.processing", bank.StripePaymentIntent)
	paid := e.order(backend, "paid", 3000)
	e.fake.Pay(paid.StripePaymentIntent, stripetest.CardVisa)
	checkout, err := e.svc.CreatePayment(e.ctx, backend, domain.PaymentRequest{Customer: "alice", Purpose: domain.Order, Flow: domain.CheckoutFlow, Amount: 500,
		Currency: "USD", IdempotencyKey: "page", SuccessURL: "https://shop.example/ok", CancelURL: "https://shop.example/no"})
	if err != nil {
		t.Fatal(err)
	}

	e.deleted("shop", "alice")
	e.pass()
	want(t, "waiting", e.payment(waiting.ID()).Status, domain.Canceled)
	want(t, "waiting at Stripe", e.fake.Intent(waiting.StripePaymentIntent).Status, stripe.Canceled)
	want(t, "checkout", e.payment(checkout.ID()).Status, domain.Canceled)
	want(t, "checkout at Stripe", e.fake.SessionStatus(checkout.StripeCheckoutSession), "expired")
	// Paid before anything could be stopped, though no webhook said so yet.
	want(t, "paid", e.payment(paid.ID()).Status, domain.Succeeded)
	want(t, "at the bank", e.payment(bank.ID()).Status, domain.Processing)
	e.waitsFor(bank.ID())

	// The bank takes days. Until it answers the customer is not settled.
	e.clock.Add(24 * time.Hour)
	e.pass()
	want(t, "open", len(e.open()), 1)
	e.fake.Settle(bank.StripePaymentIntent, true)
	e.clock.Add(time.Hour)
	e.pass()
	want(t, "the bank paid", e.payment(bank.ID()).Status, domain.Succeeded)
	want(t, "open", len(e.open()), 0)
	want(t, "sales", e.balance("sales:USD"), 5000)
}

func TestDeletedWhileSubscribing(t *testing.T) {
	e := newEnv(t)
	unpaid := e.subscribe(alice, domain.SubscriptionRequest{Plan: "pro", IdempotencyKey: "s1"})
	page := e.subscribe(alice, domain.SubscriptionRequest{Plan: "pro", Flow: domain.CheckoutFlow, IdempotencyKey: "s2",
		SuccessURL: "https://shop.example/ok", CancelURL: "https://shop.example/no"})
	done := e.subscribe(alice, domain.SubscriptionRequest{Plan: "pro", Flow: domain.CheckoutFlow, IdempotencyKey: "s3",
		SuccessURL: "https://shop.example/ok", CancelURL: "https://shop.example/no"})
	// Paid on Stripe's page, and no webhook came yet.
	made := e.fake.Complete(done.StripeCheckoutSession, stripetest.CardVisa)
	e.deleted("shop", "alice")
	e.settles()
	want(t, "unpaid", e.subscription(unpaid.ID()).Status.Final(), true)
	status, _ := e.stripeStatus(unpaid)
	want(t, "unpaid at Stripe", status, stripe.SubCanceled)
	want(t, "page", e.subscription(page.ID()).Status, domain.SubIncompleteExpired)
	want(t, "page at Stripe", e.fake.SessionStatus(page.StripeCheckoutSession), "expired")
	got := e.subscription(done.ID())
	want(t, "paid", got.Status, domain.SubActive)
	want(t, "ends", got.CancelAtPeriodEnd, true)
	want(t, "Stripe's", got.StripeSubscription, made)
	want(t, "its payment is kept", e.balance("sales:USD"), 1500)
}

// TestDeletedWhileBeingMade deletes the customer while Stripe makes what they
// asked for: whichever comes first, nothing is left that charges them.
func TestDeletedWhileBeingMade(t *testing.T) {
	for _, path := range []string{"/v1/customers", "/v1/subscriptions", "/v1/payment_intents", "/v1/checkout/sessions"} {
		t.Run(path, func(t *testing.T) {
			e := newEnv(t)
			var begun atomic.Bool
			e.fake.OnRequest = func(p string) {
				if p == path && begun.CompareAndSwap(false, true) {
					e.deleted("shop", "alice")
					e.pass()
				}
			}
			urls := func(r domain.SubscriptionRequest) domain.SubscriptionRequest {
				if path == "/v1/checkout/sessions" {
					r.Flow, r.SuccessURL, r.CancelURL = domain.CheckoutFlow, "https://shop.example/ok", "https://shop.example/no"
				}
				return r
			}
			var err error
			if path == "/v1/payment_intents" {
				_, err = e.svc.CreatePayment(e.ctx, backend, domain.PaymentRequest{Customer: "alice", Purpose: domain.Order, Amount: 1000, Currency: "USD", IdempotencyKey: "o1"})
			} else {
				_, err = e.svc.CreateSubscription(e.ctx, alice, urls(domain.SubscriptionRequest{Plan: "trial", IdempotencyKey: "s1"}))
			}
			if err != nil && !errors.Is(err, domain.ErrCustomerDeleted) {
				t.Fatal(err)
			}
			e.settles()
			subs, err := e.svc.ListSubscriptions(e.ctx, backend, payments.SubscriptionQuery{Customer: "alice", Limit: 10})
			if err != nil {
				t.Fatal(err)
			}
			for _, sub := range subs {
				want(t, "recorded "+string(sub.Status), sub.Status.Final() || sub.CancelAtPeriodEnd, true)
				if sub.StripeSubscription != "" {
					status, ends := e.stripeStatus(sub)
					want(t, "at Stripe "+status, status == stripe.SubCanceled || ends, true)
				}
				if sub.StripeCheckoutSession != "" {
					want(t, "session", e.fake.SessionStatus(sub.StripeCheckoutSession), "expired")
				}
			}
			payments, err := e.svc.ListPayments(e.ctx, backend, payments.PaymentQuery{Customer: "alice", Limit: 10})
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range payments {
				want(t, "payment", p.Status, domain.Canceled)
				if p.StripePaymentIntent != "" {
					want(t, "intent", e.fake.Intent(p.StripePaymentIntent).Status, stripe.Canceled)
				}
			}
		})
	}
}

func TestDeletedCustomerOfManyApps(t *testing.T) {
	e := newEnv(t)
	inShop := e.active("s1", "pro")
	inMall := e.subscribe(mall, domain.SubscriptionRequest{Plan: "pro", IdempotencyKey: "s1"})
	inv, pi := e.fake.LatestInvoice(inMall.StripeSubscription)
	e.fake.Pay(pi, stripetest.CardVisa)
	e.deliver("invoice.paid", inv)

	// ward sends an event for each app, in any order. That of one app does
	// not touch the other.
	e.deleted("mall", "alice")
	e.settles()
	want(t, "mall", e.subscription(inMall.ID()).CancelAtPeriodEnd, true)
	want(t, "shop", e.subscription(inShop.ID()).CancelAtPeriodEnd, false)
	if _, err := e.svc.CreatePayment(e.ctx, alice, domain.PaymentRequest{Purpose: domain.TopUp, Amount: 1000, Currency: "USD", IdempotencyKey: "t1"}); err != nil {
		t.Fatalf("shop still sells: %v", err)
	}
	e.deleted("shop", "alice")
	e.deleted("mall", "alice")
	e.settles()
	want(t, "shop", e.subscription(inShop.ID()).CancelAtPeriodEnd, true)

	// Apps that till does not serve, and IDs that no customer has.
	e.deleted("elsewhere", "alice")
	e.deleted("shop", "")
	want(t, "open", len(e.open()), 0)
}

// TestDeletedBeforeAnything has the event come before the customer's first
// request, as when their token outlives them.
func TestDeletedBeforeAnything(t *testing.T) {
	e := newEnv(t)
	e.deleted("shop", "alice")
	_, err := e.svc.CreateSubscription(e.ctx, alice, domain.SubscriptionRequest{Plan: "pro", IdempotencyKey: "s1"})
	wantErr(t, "subscribe", err, domain.ErrCustomerDeleted)
	e.settles()
	want(t, "Stripe was asked nothing", len(e.fake.Requests()), 0)
}

func TestDeletedCustomerRetried(t *testing.T) {
	e := newEnv(t)
	sub := e.active("s1", "pro")
	order := e.order(backend, "o1", 1000)
	e.deleted("shop", "alice")
	e.fake.Fail("/v1/", http.StatusInternalServerError, "api_error", "", "down", 10_000)
	for range 5 {
		want(t, "passes", e.pass(), 1)
		e.waitsFor("down")
		want(t, "backs off", e.pass(), 0)
		e.clock.Add(16 * time.Minute)
	}
	want(t, "attempts", e.open()[0].Attempts, 5)
	_, ends := e.stripeStatus(sub)
	want(t, "not ended yet", ends, false)
	e.fake.Recover()
	want(t, "passes", e.pass(), 1)
	want(t, "open", len(e.open()), 0)
	_, ends = e.stripeStatus(sub)
	want(t, "ended", ends, true)
	want(t, "order", e.payment(order.ID()).Status, domain.Canceled)

	// One step that fails does not keep the others.
	inMall := e.subscribe(mall, domain.SubscriptionRequest{Plan: "pro", IdempotencyKey: "s1"})
	e.deleted("mall", "alice")
	e.fake.Fail("/v1/checkout/sessions", http.StatusBadRequest, "invalid_request_error", "", "no", 1)
	e.pass()
	e.waitsFor("no")
	want(t, "ended all the same", e.subscription(inMall.ID()).Status, domain.SubCanceled)
	e.settles()
}

// TestDeletedAfterChange has a change of plan leave an amount for the next
// invoice, which Stripe would charge when the subscription ends.
func TestDeletedAfterChange(t *testing.T) {
	e := newEnv(t)
	sub := e.active("s1", "pro")
	e.clock.Add(10 * 24 * time.Hour)
	// As in Stripe's dashboard, where it need not be paid at once.
	if _, err := e.fake.Client().UpdateSubscription(e.ctx, sub.StripeSubscription, stripe.NewParams().
		Set("items[0][id]", sub.StripeItem).Set("items[0][price]", "price_team"), ""); err != nil {
		t.Fatal(err)
	}
	want(t, "pending", e.fake.PendingItems(), 1)
	e.deleted("shop", "alice")
	e.settles()
	want(t, "pending", e.fake.PendingItems(), 0)
	e.clock.Set(sub.CurrentPeriodEnd)
	want(t, "charged at the end", e.fake.Renew(sub.StripeSubscription, ""), "")
}

func TestDeletedAtRenewal(t *testing.T) {
	t.Run("draft", func(t *testing.T) {
		// Stripe charges a renewal's invoice about an hour after it makes it.
		e := newEnv(t)
		sub := e.active("s1", "pro")
		e.clock.Set(sub.CurrentPeriodEnd)
		draft := e.fake.StartPeriod(sub.StripeSubscription)
		e.deleted("shop", "alice")
		e.settles()
		want(t, "charged", e.fake.FinalizeDraft(draft), false)
		want(t, "ended", e.subscription(sub.ID()).Status, domain.SubCanceled)
		want(t, "sales", e.balance("sales:USD"), 1500)
	})
	t.Run("declined", func(t *testing.T) {
		// The period was never paid: Stripe is not to try again.
		e := newEnv(t)
		sub := e.active("s1", "pro")
		e.clock.Set(sub.CurrentPeriodEnd)
		inv := e.fake.Renew(sub.StripeSubscription, stripetest.CardDeclined)
		e.deliver("invoice.payment_failed", inv)
		want(t, "status", e.subscription(sub.ID()).Status, domain.SubPastDue)
		e.deleted("shop", "alice")
		e.settles()
		want(t, "ended", e.subscription(sub.ID()).Status, domain.SubCanceled)
		want(t, "invoice", e.fake.InvoiceStatus(inv), stripe.InvoiceVoid)
		list := e.invoices(sub.ID())
		want(t, "recorded", list[0].Status, domain.InvoiceVoid)
	})
	for _, paid := range []bool{true, false} {
		name := map[bool]string{true: "bank pays", false: "bank refuses"}[paid]
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			sub := e.active("s1", "pro")
			e.clock.Set(sub.CurrentPeriodEnd)
			inv := e.fake.Renew(sub.StripeSubscription, stripetest.BankDebit)
			e.deleted("shop", "alice")
			e.pass()
			e.waitsFor("under way")
			_, ends := e.stripeStatus(sub)
			want(t, "ends whatever the bank says", ends, true)
			_, pi := e.fake.LatestInvoice(sub.StripeSubscription)
			e.fake.Settle(pi, paid)
			e.clock.Add(time.Hour)
			e.settles()
			got := e.subscription(sub.ID())
			if paid {
				want(t, "keeps the period", got.Status == domain.SubActive && got.CancelAtPeriodEnd, true)
				want(t, "sales", e.balance("sales:USD"), 3000)
			} else {
				want(t, "ended", got.Status, domain.SubCanceled)
				want(t, "invoice", e.fake.InvoiceStatus(inv), stripe.InvoiceVoid)
			}
		})
	}
}

// TestDeletedAndResumed has the subscription go on again after the customer
// was settled, as in Stripe's dashboard, or by a request that overtook the
// deletion.
func TestDeletedAndResumed(t *testing.T) {
	e := newEnv(t)
	sub := e.active("s1", "pro")
	e.deleted("shop", "alice")
	e.settles()
	e.fake.SetCancelAtPeriodEnd(sub.StripeSubscription, false)
	e.deliver("customer.subscription.updated", sub.StripeSubscription)
	want(t, "open again", len(e.open()), 1)
	e.settles()
	want(t, "ends", e.subscription(sub.ID()).CancelAtPeriodEnd, true)

	// Nor does it settle while that happens.
	e.deleted("mall", "alice")
	want(t, "open", len(e.open()), 1)
	c, ok, err := e.store.ClaimClosure(e.ctx, e.clock.Now(), e.clock.Now().Add(time.Minute))
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if _, err := e.store.ReopenClosure(e.ctx, "mall", "alice", e.clock.Now()); err != nil {
		t.Fatal(err)
	}
	if err := e.store.FinishClosure(e.ctx, c, payments.ClosureOutcome{Settled: true, Next: e.clock.Now()}, e.clock.Now()); err != nil {
		t.Fatal(err)
	}
	want(t, "still open", len(e.open()), 1)
}

// TestDeletedWithUnknownSubscription has Stripe charge the customer for a
// subscription that till has not heard of.
func TestDeletedWithUnknownSubscription(t *testing.T) {
	e := newEnv(t)
	e.active("s1", "pro")
	customer, err := e.store.StripeCustomer(e.ctx, "shop", "alice")
	if err != nil {
		t.Fatal(err)
	}
	ss, err := e.fake.Client().CreateSubscription(e.ctx, stripe.NewParams().Set("customer", customer).Set("items[0][price]", "price_trial").
		Set("payment_behavior", "default_incomplete").Int("trial_period_days", 7), "by hand")
	if err != nil {
		t.Fatal(err)
	}
	e.deleted("shop", "alice")
	e.settles()
	_, ends := e.fake.SubscriptionStatus(ss.ID)
	want(t, "ends", ends, true)
}

// TestDeletedPaidPeriodWithOpenInvoice has an invoice made within a period
// that is paid, as in Stripe's dashboard, stay unpaid: it is voided, and the
// period runs to its end all the same.
func TestDeletedPaidPeriodWithOpenInvoice(t *testing.T) {
	for _, renewed := range []bool{false, true} {
		e := newEnv(t)
		sub := e.active("s1", "pro")
		if renewed {
			e.clock.Set(sub.CurrentPeriodEnd)
			e.deliver("invoice.paid", e.fake.Renew(sub.StripeSubscription, ""))
		}
		e.clock.Add(24 * time.Hour)
		extra := e.fake.InvoiceNow(sub.StripeSubscription, 700, stripetest.CardDeclined)
		status, _ := e.stripeStatus(sub)
		want(t, "before", status, stripe.SubPastDue)
		e.deleted("shop", "alice")
		e.settles()
		want(t, "the extra invoice", e.fake.InvoiceStatus(extra), stripe.InvoiceVoid)
		status, ends := e.stripeStatus(sub)
		want(t, "keeps the period", status == stripe.SubActive && ends, true)
	}

	// One that is paid does not pay for a period that is not.
	e := newEnv(t)
	sub := e.active("s1", "pro")
	e.clock.Set(sub.CurrentPeriodEnd)
	e.fake.Renew(sub.StripeSubscription, stripetest.CardDeclined)
	e.clock.Add(time.Hour)
	e.fake.InvoiceNow(sub.StripeSubscription, 700, stripetest.CardVisa)
	e.deleted("shop", "alice")
	e.settles()
	status, _ := e.stripeStatus(sub)
	want(t, "the period was not paid", status, stripe.SubCanceled)
}

// TestDeletedCustomerUnknownToStripe has till's Stripe account be another one
// than the customer was made in, until its key is right again.
func TestDeletedCustomerUnknownToStripe(t *testing.T) {
	e := newEnv(t)
	sub := e.active("s1", "pro")
	order := e.order(backend, "o1", 1000)
	remember := e.fake.ForgetCustomers()
	e.deleted("shop", "alice")
	want(t, "passes", e.pass(), 1)
	e.waitsFor(sub.StripeSubscription)
	found := e.open()[0].ReviewSince
	if found == nil {
		t.Fatalf("waits for nobody: %+v", e.open())
	}
	want(t, "the rest is done", e.payment(order.ID()).Status, domain.Canceled)
	e.clock.Add(23 * time.Hour)
	want(t, "passes within a day", e.pass(), 0)
	e.clock.Add(2 * time.Hour)
	want(t, "passes after a day", e.pass(), 1)
	if again := e.open()[0].ReviewSince; again == nil || !again.Equal(*found) {
		t.Fatalf("waits since %v, then %v", found, again)
	}

	// The key is right again, which a start of till finds at once.
	remember()
	ctx, cancel := context.WithCancel(e.ctx)
	done := make(chan error, 1)
	go func() { done <- e.svc.RunClosures(ctx) }()
	deadline := time.Now().Add(10 * time.Second)
	// The customer is settled after the subscription ends, which a canceled
	// pass would leave for later.
	for len(e.open()) > 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	status, ends := e.stripeStatus(sub)
	want(t, "at Stripe", status, stripe.SubActive)
	want(t, "ends", ends, true)
	want(t, "open", len(e.open()), 0)
}

// TestSettleCustomer has a person settle a customer whom Stripe does not have.
func TestSettleCustomer(t *testing.T) {
	e := newEnv(t)
	sub := e.active("s1", "pro")
	wantErr(t, "not deleted", e.svc.SettleCustomer(e.ctx, "shop", "alice"), domain.ErrNotFound)
	remember := e.fake.ForgetCustomers()
	e.deleted("shop", "alice")
	wantErr(t, "not looked at yet", e.svc.SettleCustomer(e.ctx, "shop", "alice"), domain.ErrNotFound)
	e.pass()
	wantErr(t, "of another app", e.svc.SettleCustomer(e.ctx, "mall", "alice"), domain.ErrNotFound)
	if err := e.svc.SettleCustomer(e.ctx, "shop", "alice"); err != nil {
		t.Fatal(err)
	}
	want(t, "open", len(e.open()), 0)
	e.clock.Add(48 * time.Hour)
	want(t, "passes", e.pass(), 0)
	wantErr(t, "again", e.svc.SettleCustomer(e.ctx, "shop", "alice"), domain.ErrNotFound)

	// Should Stripe tell of the subscription after all, it is ended.
	remember()
	e.clock.Set(sub.CurrentPeriodEnd)
	e.deliver("invoice.paid", e.fake.Renew(sub.StripeSubscription, ""))
	e.settles()
	_, ends := e.stripeStatus(sub)
	want(t, "ends", ends, true)
}

// TestDeletedCustomerWithoutAnythingAtStripe has till know a customer of
// Stripe's who is gone there, with nothing open.
func TestDeletedCustomerWithoutAnythingAtStripe(t *testing.T) {
	e := newEnv(t)
	sub := e.active("s1", "pro")
	e.fake.ExpireSubscription(sub.StripeSubscription)
	e.deliver("customer.subscription.deleted", sub.StripeSubscription)
	want(t, "ended", e.subscription(sub.ID()).Status.Final(), true)
	e.account()
	e.fake.ForgetCustomers()
	// At another account, there may be one that charges them.
	e.fake.SetAccount("acct_other", false)
	e.deleted("shop", "alice")
	for range 3 {
		e.pass()
		e.clock.Add(time.Hour)
	}
	want(t, "open with the key of another account", len(e.open()), 1)
	e.fake.SetAccount(stripetest.AccountID, false)
	e.settles()
}

// TestDeletedCustomerPutInTrial has a paid subscription be given a trial that
// no invoice tells of.
func TestDeletedCustomerPutInTrial(t *testing.T) {
	e := newEnv(t)
	sub := e.active("s1", "pro")
	e.clock.Add(24 * time.Hour)
	e.fake.PutInTrial(sub.StripeSubscription, e.clock.Now().Add(60*24*time.Hour).Unix())
	e.deleted("shop", "alice")
	e.settles()
	status, ends := e.stripeStatus(sub)
	want(t, "at Stripe", status, stripe.SubTrialing)
	want(t, "ends", ends, true)
}

// TestClosureErrorText has Stripe answer with more text than is kept, cut
// within a character.
func TestClosureErrorText(t *testing.T) {
	for pad := range 3 {
		e := newEnv(t)
		e.active("s1", "pro")
		e.deleted("shop", "alice")
		e.fake.Fail("/v1/", http.StatusInternalServerError, "api_error", "", strings.Repeat("x", pad)+"\x00"+strings.Repeat("支付渠道暂时不可用", 300), 10_000)
		want(t, "passes", e.pass(), 1)
		e.waitsFor("支付渠道")
		e.fake.Recover()
		e.clock.Add(16 * time.Minute)
		e.settles()
	}
}

// TestClosuresGoOnAfterOneThatCannotBeWritten has the database refuse the
// outcome of the first of two.
func TestClosuresGoOnAfterOneThatCannotBeWritten(t *testing.T) {
	e := newEnv(t)
	e.deleted("mall", "alice")
	e.clock.Add(time.Second)
	e.deleted("shop", "alice")
	exec := func(query string) {
		t.Helper()
		if _, err := e.db.Pool().ExecContext(e.ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`ALTER TABLE customer_closures ADD CONSTRAINT refuses CHECK (app <> 'mall' OR last_error <> '' OR attempts = 0 OR next_attempt_at <> closed_at + interval '10 minutes')`)
	n, err := e.svc.SettleClosures(e.ctx)
	if n != 2 || err == nil || !strings.Contains(err.Error(), "alice of mall") {
		t.Fatalf("%d passes, %v", n, err)
	}
	exec(`ALTER TABLE customer_closures DROP CONSTRAINT refuses`)
	want(t, "not due before its lease ran out", e.pass(), 0)
	e.settles()
}

// TestDeletionWaitsForSubscriber has a deletion come while a subscription of
// the customer is recorded: it comes after, and sees it.
func TestDeletionWaitsForSubscriber(t *testing.T) {
	e := newEnv(t)
	done, early := make(chan error, 1), false
	err := e.db.Tx(e.ctx, func(ctx context.Context) error {
		if err := e.store.LockSubscriber(ctx, "shop", "alice"); err != nil {
			return err
		}
		go func() { done <- e.svc.CustomerDeleted(e.ctx, "shop", "alice", e.clock.Now()) }()
		time.Sleep(300 * time.Millisecond)
		early = len(done) > 0
		return nil
	})
	want(t, "came before the lock was given back", early, false)
	if err := errors.Join(err, <-done); err != nil {
		t.Fatal(err)
	}
}

func TestCloseCustomer(t *testing.T) {
	e := newEnv(t)
	sub := e.active("s1", "pro")
	for _, news := range []bool{true, false} {
		got, err := e.svc.CloseCustomer(e.ctx, "shop", "alice", e.clock.Now())
		if err != nil {
			t.Fatal(err)
		}
		want(t, "news", got, news)
	}
	e.settles()
	want(t, "ends", e.subscription(sub.ID()).CancelAtPeriodEnd, true)
	_, err := e.svc.CloseCustomer(e.ctx, "elsewhere", "alice", e.clock.Now())
	wantErr(t, "app", err, domain.ErrInvalid)
	_, err = e.svc.CloseCustomer(e.ctx, "shop", "", e.clock.Now())
	wantErr(t, "customer", err, domain.ErrInvalid)
	for app, customer := range map[string]string{"shop": "alicf", "mall": "alice"} {
		_, err = e.svc.CloseCustomer(e.ctx, app, customer, e.clock.Now())
		wantErr(t, "unknown "+customer, err, domain.ErrNotFound)
	}
	want(t, "nothing was written of them", len(e.open()), 0)
}

func TestRunClosures(t *testing.T) {
	e := newEnv(t)
	sub := e.active("s1", "pro")
	ctx, cancel := context.WithCancel(e.ctx)
	done := make(chan error, 1)
	go func() { done <- e.svc.RunClosures(ctx) }()
	e.deleted("shop", "alice")
	deadline := time.Now().Add(10 * time.Second)
	for !e.subscription(sub.ID()).CancelAtPeriodEnd {
		if time.Now().After(deadline) {
			t.Fatal("not ended by the worker")
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestDeletedCustomerChina(t *testing.T) {
	c := newChina(t)
	wx := c.create(backend, domain.WeChatNative, "w1", 1000, domain.Order)
	paid := c.create(backend, domain.WeChatNative, "w2", 2000, domain.Order)
	ali := c.create(backend, domain.AlipayPage, "a1", 3000, domain.Order)
	if err := c.wechat.Pay(paid.ID()); err != nil {
		t.Fatal(err)
	}
	c.deleted("shop", "alice")
	// Asked for again before the pass, it is not made again.
	again := c.create(backend, domain.WeChatNative, "w1", 1000, domain.Order)
	want(t, "asked again", again.ID(), wx.ID())
	c.settles()
	want(t, "WeChat Pay", c.payment(wx.ID()).Status, domain.Canceled)
	want(t, "Alipay", c.payment(ali.ID()).Status, domain.Canceled)
	want(t, "paid meanwhile", c.payment(paid.ID()).Status, domain.Succeeded)
	if err := c.wechat.Pay(wx.ID()); err == nil {
		t.Fatal("the closed trade was paid")
	}
}

func TestDeletedCustomerAppStore(t *testing.T) {
	const needed = "subscription.cancellation_needed"
	a := newApple(t)
	count := func() int {
		n := 0
		for _, typ := range a.events("shop") {
			if typ == needed {
				n++
			}
		}
		return n
	}
	first := a.subscribe(alice, "pro.month", 9990)
	sub := *a.submitted(alice, first.ID).Subscription
	token := a.token(alice)
	a.deleted("shop", "alice")
	a.deleted("shop", "alice")
	want(t, "told to ask her", count(), 1)
	a.settles()
	want(t, "goes on", a.sub(sub.ID()).Status, domain.SubActive)
	want(t, "at Apple's", a.sub(sub.ID()).ManageURL(), domain.AppStoreManageURL)
	_, err := a.svc.AppStoreAccount(a.ctx, alice, "")
	wantErr(t, "sell more", err, domain.ErrCustomerDeleted)

	// Apple charges her again: it is recorded, and the app told again.
	a.clock.Set(first.Expires)
	second, err := a.store.Renew(first.ID)
	if err != nil {
		t.Fatal(err)
	}
	a.notified("DID_RENEW", second.ID)
	a.notified("DID_RENEW", second.ID)
	want(t, "sales", a.balance("sales:USD"), 1998)
	want(t, "told again", count(), 2)

	// She cancels it: nothing is left to ask. On again, there is.
	a.clock.Add(time.Minute)
	if _, err := a.store.SetRenews(first.ID, false); err != nil {
		t.Fatal(err)
	}
	a.notified("DID_CHANGE_RENEWAL_STATUS", second.ID)
	want(t, "ends", a.sub(sub.ID()).CancelAtPeriodEnd, true)
	want(t, "told", count(), 2)
	a.clock.Add(time.Minute)
	if _, err := a.store.SetRenews(first.ID, true); err != nil {
		t.Fatal(err)
	}
	a.notified("DID_CHANGE_RENEWAL_STATUS", second.ID)
	want(t, "told", count(), 3)

	// One bought before the deletion, of which till hears after it.
	bobs := a.subscribe(bob, "pro.month", 9990)
	a.deleted("shop", "bob")
	a.notified("SUBSCRIBED", bobs.ID)
	want(t, "told of bob's", count(), 4)
	if token == "" {
		t.Fatal("no token")
	}
}
