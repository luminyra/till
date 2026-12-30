//go:build integration

package payments_test

import (
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/luminyra/till/internal/adapter/appstore"
	"github.com/luminyra/till/internal/adapter/appstore/appstoretest"
	"github.com/luminyra/till/internal/adapter/stripe/stripetest"
	"github.com/luminyra/till/internal/application/payments"
	"github.com/luminyra/till/internal/domain"
)

func (a *apple) state(original string, st appstore.Status) {
	a.t.Helper()
	a.clock.Add(time.Minute)
	if _, err := a.store.SetStatus(original, st); err != nil {
		a.t.Fatal(err)
	}
}

func (a *apple) sub(id string) domain.Subscription {
	a.t.Helper()
	s, err := a.svc.Subscription(a.ctx, backend, id)
	if err != nil {
		a.t.Fatal(err)
	}
	return s
}

func (a *apple) check() {
	a.t.Helper()
	if _, err := a.svc.Check(a.ctx, 100); err != nil {
		a.t.Fatal(err)
	}
}

func TestAppStoreSubscriptionLifecycle(t *testing.T) {
	a := newApple(t)
	first := a.subscribe(alice, "pro.month", 9990)
	sub := *a.submitted(alice, first.ID).Subscription
	if sub.Status != domain.SubActive || sub.Plan != "pro" || sub.Provider != domain.AppStore || sub.AppStoreOriginal != first.ID ||
		sub.Customer != "alice" || !sub.CurrentPeriodEnd.Equal(first.Expires) || sub.LatestInvoice == "" || sub.ManageURL() != domain.AppStoreManageURL {
		t.Fatalf("subscribed: %+v", sub)
	}
	a.notified("SUBSCRIBED", first.ID)
	want(t, "sales", a.balance("sales:USD"), 999)
	want(t, "events", slices.Equal(a.events("shop"), []string{"subscription.created", "payment.succeeded", "invoice.paid"}) ||
		slices.Equal(a.events("shop"), []string{"subscription.created", "invoice.paid", "payment.succeeded"}), true)
	inv := a.invoices(sub.ID())
	if len(inv) != 1 || inv[0].AppStoreTransaction != first.ID || inv[0].Status != domain.InvoicePaid || inv[0].AmountPaid != 999 {
		t.Fatalf("invoices: %+v", inv)
	}
	p := a.payment(inv[0].PaymentID)
	if p.Purpose != domain.SubscriptionPurpose || p.Reference != sub.ID() || p.ProviderTrade != first.ID {
		t.Fatalf("payment: %+v", p)
	}
	acc, err := a.svc.AppStoreAccount(a.ctx, alice, "")
	if err != nil || acc.OpenSubscription != sub.ID() {
		t.Fatalf("open subscription: %+v, %v", acc, err)
	}

	// Renewed on time.
	a.clock.Set(first.Expires)
	second, err := a.store.Renew(first.ID)
	if err != nil {
		t.Fatal(err)
	}
	a.notified("DID_RENEW", second.ID)
	got := a.sub(sub.ID())
	want(t, "renewed until", got.CurrentPeriodEnd.Equal(second.Expires), true)
	want(t, "sales of two", a.balance("sales:USD"), 1998)

	// The renewal is turned off, and on.
	a.clock.Add(time.Minute)
	if _, err := a.store.SetRenews(first.ID, false); err != nil {
		t.Fatal(err)
	}
	a.notified("DID_CHANGE_RENEWAL_STATUS", second.ID)
	want(t, "ends with its period", a.sub(sub.ID()).CancelAtPeriodEnd, true)
	a.clock.Add(time.Minute)
	if _, err := a.store.SetRenews(first.ID, true); err != nil {
		t.Fatal(err)
	}
	a.notified("DID_CHANGE_RENEWAL_STATUS", second.ID)
	want(t, "goes on", a.sub(sub.ID()).CancelAtPeriodEnd, false)

	// Upgraded at once.
	a.clock.Add(time.Minute)
	up, err := a.store.Upgrade(first.ID, "max.month", 19_990)
	if err != nil {
		t.Fatal(err)
	}
	a.notified("DID_CHANGE_RENEWAL_PREF", up.ID)
	want(t, "upgraded", a.sub(sub.ID()).Plan, "max")
	want(t, "sales of three", a.balance("sales:USD"), 1998+1999)

	// A renewal fails: grace, then retries without service, then recovery.
	a.state(first.ID, appstore.GracePeriod)
	a.notified("DID_FAIL_TO_RENEW", up.ID)
	want(t, "in grace", a.sub(sub.ID()).Status, domain.SubPastDue)
	a.state(first.ID, appstore.BillingRetry)
	a.notified("GRACE_PERIOD_EXPIRED", up.ID)
	want(t, "retried", a.sub(sub.ID()).Status, domain.SubUnpaid)
	a.clock.Add(time.Hour)
	back, err := a.store.Renew(first.ID)
	if err != nil {
		t.Fatal(err)
	}
	a.notified("DID_RENEW", back.ID)
	want(t, "recovered", a.sub(sub.ID()).Status, domain.SubActive)

	// Only the customer changes it, at Apple's.
	for name, call := range map[string]func() error{
		"cancel": func() error { _, err := a.svc.CancelSubscription(a.ctx, alice, sub.ID(), true); return err },
		"resume": func() error { _, err := a.svc.ResumeSubscription(a.ctx, alice, sub.ID()); return err },
		"change": func() error { _, err := a.svc.ChangeSubscription(a.ctx, backend, sub.ID(), "pro", "c1"); return err },
	} {
		wantErr(t, name, call(), domain.ErrAppStoreManaged)
	}

	// It expires, and stays ended; subscribing again is another.
	a.state(first.ID, appstore.Expired)
	a.notified("EXPIRED", back.ID)
	got = a.sub(sub.ID())
	if got.Status != domain.SubCanceled || got.CanceledAt.IsZero() {
		t.Fatalf("expired: %+v", got)
	}
	a.clock.Add(24 * time.Hour)
	again := a.subscribe(alice, "pro.month", 9990)
	want(t, "Apple keeps the original", again.Original, first.ID)
	next := *a.submitted(alice, again.ID).Subscription
	if next.ID() == sub.ID() || next.Status != domain.SubActive || next.AppStoreOriginal != first.ID {
		t.Fatalf("subscribed again: %+v", next)
	}
	want(t, "the first stays ended", a.sub(sub.ID()).Status, domain.SubCanceled)
	want(t, "invoices of the second", len(a.invoices(next.ID())), 1)
	want(t, "sales in the end", a.balance("sales:USD"), 1998+1999+1999+999)
	want(t, "Apple's account", a.balance("appstore:USD"), a.balance("sales:USD"))
}

func TestAppStoreTrialAndRevocation(t *testing.T) {
	a := newApple(t)
	first := a.store.Subscribe(appstoretest.Purchase{Account: "alice", Product: "pro.month", Token: a.token(alice), Price: 9990, Currency: "USD", Trial: true})
	sub := *a.submitted(alice, first.ID).Subscription
	if sub.Status != domain.SubTrialing || !sub.TrialEnd.Equal(first.Expires) {
		t.Fatalf("trial: %+v", sub)
	}
	want(t, "a trial is no sale", a.balance("sales:USD"), 0)
	if inv := a.invoices(sub.ID()); len(inv) != 1 || inv[0].PaymentID != "" || inv[0].AmountPaid != 0 {
		t.Fatalf("invoice of the trial: %+v", inv)
	}
	a.clock.Set(first.Expires)
	paid, err := a.store.Renew(first.ID)
	if err != nil {
		t.Fatal(err)
	}
	a.notified("DID_RENEW", paid.ID)
	got := a.sub(sub.ID())
	want(t, "paid for", got.Status, domain.SubActive)
	want(t, "no trial end", got.TrialEnd.IsZero(), true)
	// It was her trial with Stripe too.
	for customer, had := range map[string]bool{"alice": true, "bob": false} {
		if got, err := a.env.store.HadTrial(a.ctx, "shop", customer); err != nil || got != had {
			t.Fatalf("%s had a trial: %v, %v", customer, got, err)
		}
	}
	a.clock.Add(time.Hour)
	if _, err := a.store.Refund(paid.ID, 100_000); err != nil {
		t.Fatal(err)
	}
	a.notified("REFUND", paid.ID)
	want(t, "revoked", a.sub(sub.ID()).Status, domain.SubCanceled)
	want(t, "refunds", a.balance("refunds:USD"), 999)
	want(t, "Apple's money", a.balance("appstore:USD"), 0)
}

// Renewals, a refund and an end that nobody told of.
func TestAppStoreSubscriptionPolled(t *testing.T) {
	a := newApple(t)
	a.store.PageSize = 2
	first := a.subscribe(alice, "pro.month", 9990)
	sub := *a.submitted(alice, first.ID).Subscription
	var last appstoretest.Transaction
	for range 5 {
		var err error
		if last, err = a.store.Renew(first.ID); err != nil {
			t.Fatal(err)
		}
	}
	a.clock.Set(last.Bought.Add(time.Hour))
	// Apple fails in the middle of the history: nothing is half recorded.
	a.store.Fail(200, 0, nil)
	_, _ = a.svc.Check(a.ctx, 100)
	a.clock.Add(11 * time.Minute)
	a.check()
	want(t, "every period", a.balance("sales:USD"), 6*999)
	want(t, "invoices", len(a.invoices(sub.ID())), 6)
	want(t, "period", a.sub(sub.ID()).CurrentPeriodEnd.Equal(last.Expires), true)

	// A refund of an earlier period, and turning it off, are seen in a day.
	if _, err := a.store.Refund(first.ID, 50_000); err != nil {
		t.Fatal(err)
	}
	if _, err := a.store.SetRenews(first.ID, false); err != nil {
		t.Fatal(err)
	}
	a.clock.Add(25 * time.Hour)
	a.check()
	want(t, "refunds", a.balance("refunds:USD"), 500)
	want(t, "ends with its period", a.sub(sub.ID()).CancelAtPeriodEnd, true)
	a.clock.Set(last.Expires.Add(time.Hour))
	a.state(first.ID, appstore.Expired)
	a.check()
	want(t, "ended", a.sub(sub.ID()).Status, domain.SubCanceled)
	want(t, "sales stay", a.balance("sales:USD"), 6*999)
}

func TestOneSubscriptionPerCustomer(t *testing.T) {
	a := newApple(t)
	stripeSub := func(c payments.Caller, key string) (domain.Subscription, error) {
		return a.svc.CreateSubscription(a.ctx, c, domain.SubscriptionRequest{Plan: "pro", IdempotencyKey: key})
	}
	// Paid at Stripe: the App Store's is refused, and Apple told to try again.
	paid, err := stripeSub(alice, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if again, err := stripeSub(alice, "s1"); err != nil || again.ID() != paid.ID() {
		t.Fatalf("the same key: %v", err)
	}
	_, err = stripeSub(alice, "s2")
	wantErr(t, "a second at Stripe", err, domain.ErrSubscriptionExists)
	invoice, pi := a.fake.LatestInvoice(paid.StripeSubscription)
	a.fake.Pay(pi, stripetest.CardVisa)
	a.deliver("invoice.paid", invoice)
	tx := a.subscribe(alice, "pro.month", 9990)
	_, err = a.submit(alice, tx.ID)
	wantErr(t, "beside Stripe's", err, domain.ErrSubscriptionExists)
	wantErr(t, "its notification", a.notify("SUBSCRIBED", tx.ID), domain.ErrSubscriptionExists)
	want(t, "Stripe's stays", a.sub(paid.ID()).Status, domain.SubActive)
	// Once Stripe's ends, the one she paid Apple for begins.
	if _, err := a.svc.CancelSubscription(a.ctx, alice, paid.ID(), false); err != nil {
		t.Fatal(err)
	}
	apples := a.submitted(alice, tx.ID).Subscription
	want(t, "Apple's", apples.Status, domain.SubActive)
	_, err = stripeSub(alice, "s3")
	wantErr(t, "Stripe's beside Apple's", err, domain.ErrSubscriptionExists)

	// One at Stripe that nobody paid gives way.
	open, err := stripeSub(bob, "b1")
	if err != nil || open.Status != domain.SubIncomplete {
		t.Fatalf("%+v, %v", open, err)
	}
	tx = a.subscribe(bob, "pro.month", 9990)
	want(t, "bob's at Apple", a.submitted(bob, tx.ID).Subscription.Status, domain.SubActive)
	want(t, "bob's at Stripe", a.sub(open.ID()).Status.Final(), true)

	// A plan of the App Store alone.
	_, err = a.svc.CreateSubscription(a.ctx, backend, domain.SubscriptionRequest{Customer: "carol", Plan: "max", IdempotencyKey: "c1"})
	wantErr(t, "no price at Stripe", err, domain.ErrUnsupported)
	plans, err := a.svc.Plans(a.ctx, backend)
	if err != nil || len(plans) != 1 || plans[0].ID != "pro" {
		t.Fatalf("plans: %+v, %v", plans, err)
	}
}

// Subscribing at Stripe and in the App Store at once leaves one.
func TestOneSubscriptionPerCustomerAtOnce(t *testing.T) {
	a := newApple(t)
	for _, name := range []string{"u1", "u2", "u3", "u4"} {
		c := payments.Caller{App: "shop", User: name}
		signed := a.store.Signed(a.subscribe(c, "pro.month", 9990).ID)
		var wg sync.WaitGroup
		for i := range 6 {
			wg.Go(func() {
				var err error
				if i%2 == 0 {
					_, err = a.svc.CreateSubscription(a.ctx, c, domain.SubscriptionRequest{Plan: "pro", IdempotencyKey: name + string(rune('a'+i))})
				} else {
					_, err = a.svc.SubmitAppStoreTransaction(a.ctx, c, "", signed)
				}
				if err != nil && !errors.Is(err, domain.ErrSubscriptionExists) && !errors.Is(err, domain.ErrStripeRejected) {
					t.Errorf("%s: %v", name, err)
				}
			})
		}
		wg.Wait()
		open := 0
		subs, err := a.svc.ListSubscriptions(a.ctx, c, payments.SubscriptionQuery{Limit: 50})
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range subs {
			if !s.Status.Final() {
				open++
			}
		}
		want(t, name+": open subscriptions", open, 1)
	}
}

// One Apple Account, two customers of the app: the subscription moves with
// the token that Apple has.
func TestAppStoreSubscriptionMoves(t *testing.T) {
	a := newApple(t)
	first := a.store.Subscribe(appstoretest.Purchase{Account: "family", Product: "pro.month", Token: a.token(alice), Price: 9990, Currency: "USD"})
	hers := *a.submitted(alice, first.ID).Subscription
	_, err := a.submit(bob, first.ID)
	wantErr(t, "bob with alice's", err, domain.ErrForbidden)
	want(t, "still hers", a.sub(hers.ID()).Status, domain.SubActive)

	a.clock.Add(time.Hour)
	moved := a.store.Subscribe(appstoretest.Purchase{Account: "family", Product: "max.month", Token: a.token(bob), Price: 19_990, Currency: "USD"})
	his := *a.submitted(bob, moved.ID).Subscription
	want(t, "his", his.Status, domain.SubActive)
	want(t, "his customer", his.Customer, "bob")
	want(t, "hers ended", a.sub(hers.ID()).Status, domain.SubCanceled)
	want(t, "his invoices", len(a.invoices(his.ID())), 1)
	want(t, "her invoices", len(a.invoices(hers.ID())), 1)
	want(t, "sales", a.balance("sales:USD"), 999+1999)
	// Her old transaction, handed in again, takes nothing back.
	_, err = a.submit(alice, first.ID)
	wantErr(t, "alice's old one", err, domain.ErrForbidden)
	want(t, "still his", a.sub(his.ID()).Status, domain.SubActive)

	// Renewed without a token, it stays whose it is.
	a.clock.Set(moved.Expires)
	renewed, err := a.store.Renew(first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.store.Change(renewed.ID, func(tx *appstoretest.Transaction) { tx.Token = "" }); err != nil {
		t.Fatal(err)
	}
	a.notified("DID_RENEW", renewed.ID)
	want(t, "his invoices", len(a.invoices(his.ID())), 2)
	want(t, "restored", a.submitted(bob, renewed.ID).Subscription.ID(), his.ID())
	_, err = a.submit(alice, renewed.ID)
	wantErr(t, "alice with his", err, domain.ErrForbidden)
}
