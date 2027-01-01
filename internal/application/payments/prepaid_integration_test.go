//go:build integration

package payments_test

import (
	"errors"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/luminyra/till/internal/application/payments"
	"github.com/luminyra/till/internal/domain"
)

var ada = payments.Caller{App: "shop", User: "ada"}

// newPrepaid is China with plans that are paid period by period.
func newPrepaid(t *testing.T) *china {
	plan := func(id string, amount int64, trial int, users bool) domain.Plan {
		return domain.Plan{ID: id, Name: id, Priced: true, Amount: amount, Currency: "CNY", Interval: domain.Month, IntervalCount: 1, TrialDays: trial, UserSelectable: users}
	}
	return newChinaWith(t, []domain.Plan{plan("basic", 3000, 0, true), plan("pro", 9000, 0, true), plan("trial", 3000, 7, true), plan("staff", 100, 0, false)})
}

func (c *china) subscribes(plan string, flow domain.Flow, key string) domain.Subscription {
	c.t.Helper()
	sub, err := c.svc.CreateSubscription(c.ctx, ada, domain.SubscriptionRequest{Plan: plan, Flow: flow, IdempotencyKey: key})
	if err != nil {
		c.t.Fatalf("subscribe: %v", err)
	}
	return sub
}

func (c *china) pays(id string, r domain.PeriodRequest) domain.Subscription {
	c.t.Helper()
	sub, err := c.svc.PaySubscription(c.ctx, ada, id, r)
	if err != nil {
		c.t.Fatalf("pay: %v", err)
	}
	return sub
}

// settle pays the open payment of a subscription, and returns what it is then.
func (c *china) settle(sub domain.Subscription) domain.Subscription {
	c.t.Helper()
	p := sub.Payment
	if p == nil {
		c.t.Fatalf("no payment: %+v", sub)
	}
	if p.Provider == domain.Alipay {
		if _, err := c.alipay.Pay(p.RedirectURL); err != nil {
			c.t.Fatal(err)
		}
		c.notifyAlipay(p.ID())
	} else {
		if err := c.wechat.Pay(p.ID()); err != nil {
			c.t.Fatal(err)
		}
		c.notifyWeChat(p.ID())
	}
	return c.now(sub.ID())
}

func (c *china) now(id string) domain.Subscription {
	c.t.Helper()
	sub, err := c.svc.Subscription(c.ctx, ada, id)
	if err != nil {
		c.t.Fatal(err)
	}
	return sub
}

func (c *china) tick() {
	c.t.Helper()
	if _, err := c.svc.SettlePeriods(c.ctx); err != nil {
		c.t.Fatal(err)
	}
}

func TestPrepaidLifecycle(t *testing.T) {
	c := newPrepaid(t)
	start := c.clock.Now()
	sub := c.subscribes("basic", domain.AlipayPage, "s1")
	if sub.Status != domain.SubIncomplete || !sub.Prepaid() || sub.Payment == nil || sub.Payment.RedirectURL == "" || sub.Payment.Amount != 3000 ||
		sub.Payment.Purpose != domain.SubscriptionPurpose {
		t.Fatalf("created: %+v", sub)
	}
	if again := c.subscribes("basic", domain.AlipayPage, "s1"); again.ID() != sub.ID() || again.Payment == nil || again.Payment.ID() != sub.Payment.ID() {
		t.Fatalf("again: %+v", again)
	}
	if _, err := c.svc.CreateSubscription(c.ctx, ada, domain.SubscriptionRequest{Plan: "pro", Flow: domain.AlipayPage, IdempotencyKey: "s2"}); !errors.Is(err, domain.ErrSubscriptionExists) {
		t.Fatalf("a second one: %v", err)
	}
	// The customer pays with WeChat instead: the first trade is closed.
	first := sub.Payment.ID()
	sub = c.pays(sub.ID(), domain.PeriodRequest{Flow: domain.WeChatNative, IdempotencyKey: "p1"})
	if sub.Payment == nil || sub.Payment.CodeURL == "" || sub.Status != domain.SubIncomplete || c.payment(first).Status != domain.Canceled {
		t.Fatalf("with WeChat: %+v", sub)
	}
	if again := c.pays(sub.ID(), domain.PeriodRequest{Flow: domain.WeChatNative, IdempotencyKey: "p1"}); again.Payment.ID() != sub.Payment.ID() {
		t.Fatalf("again: %+v", again)
	}
	if _, err := c.svc.PaySubscription(c.ctx, ada, sub.ID(), domain.PeriodRequest{Flow: domain.AlipayPage, IdempotencyKey: "p1"}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("another request under the key: %v", err)
	}
	sub = c.settle(sub)
	end := domain.PeriodEnd(start, start, domain.Month, 1)
	if sub.Status != domain.SubActive || sub.Provider != domain.WeChatPay || !sub.CurrentPeriodStart.Equal(start) || !sub.CurrentPeriodEnd.Equal(end) ||
		sub.Payment != nil || !sub.CancelAtPeriodEnd {
		t.Fatalf("paid: %+v", sub)
	}
	if c.balance("wechatpay:CNY") != 3000 || c.balance("sales:CNY") != 3000 {
		t.Fatalf("ledger: %d %d", c.balance("wechatpay:CNY"), c.balance("sales:CNY"))
	}
	c.tick()
	if got := c.events("shop"); !slices.Equal(got, []string{"subscription.created", "payment.canceled", "payment.succeeded", "subscription.updated", "invoice.paid"}) {
		t.Fatalf("events %v", got)
	}
	// Two days before the end the app is told, once.
	c.clock.Add(end.Sub(c.clock.Now()) - 48*time.Hour)
	c.tick()
	c.tick()
	if got := c.events("shop"); got[len(got)-1] != "subscription.expiring" || len(got) != 6 {
		t.Fatalf("events %v", got)
	}
	// The next period begins where this one ends.
	sub = c.settle(c.pays(sub.ID(), domain.PeriodRequest{Flow: domain.AlipayPage, IdempotencyKey: "p2"}))
	next := domain.PeriodEnd(start, end, domain.Month, 1)
	if sub.Status != domain.SubActive || sub.Provider != domain.Alipay || !sub.CurrentPeriodStart.Equal(start) || !sub.CurrentPeriodEnd.Equal(next) {
		t.Fatalf("renewed: %+v", sub)
	}
	invoices, err := c.svc.ListInvoices(c.ctx, ada, payments.InvoiceQuery{Subscription: sub.ID(), Limit: 10})
	if err != nil || len(invoices) != 3 || invoices[0].Status != domain.InvoicePaid || !invoices[0].PeriodStart.Equal(end) || invoices[2].Status != domain.InvoiceVoid {
		t.Fatalf("invoices: %+v %v", invoices, err)
	}
	// Nothing is charged by itself: it ends, and stays so.
	c.clock.Add(next.Sub(c.clock.Now()))
	c.tick()
	if got := c.now(sub.ID()); got.Status != domain.SubCanceled {
		t.Fatalf("over: %+v", got)
	}
	if _, err := c.svc.PaySubscription(c.ctx, ada, sub.ID(), domain.PeriodRequest{Flow: domain.AlipayPage, IdempotencyKey: "p3"}); !errors.Is(err, domain.ErrSubscriptionEnded) {
		t.Fatalf("pay what ended: %v", err)
	}
	c.subscribes("basic", domain.AlipayPage, "s3")
}

func TestPrepaidChangesPlan(t *testing.T) {
	c := newPrepaid(t)
	sub := c.settle(c.subscribes("basic", domain.AlipayPage, "s1"))
	length := sub.CurrentPeriodEnd.Sub(sub.CurrentPeriodStart)
	c.clock.Add((length / 2).Truncate(time.Second))
	if _, err := c.svc.ChangeSubscription(c.ctx, ada, sub.ID(), "pro", "c1"); !errors.Is(err, domain.ErrUnsupported) {
		t.Fatalf("change: %v", err)
	}
	if _, err := c.svc.PaySubscription(c.ctx, ada, sub.ID(), domain.PeriodRequest{Plan: "staff", Flow: domain.AlipayPage, IdempotencyKey: "p"}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("a plan users may not choose: %v", err)
	}
	if _, err := c.svc.PaySubscription(c.ctx, backend, sub.ID(), domain.PeriodRequest{Plan: "staff", Flow: domain.AlipayPage, IdempotencyKey: "p"}); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("a plan worth less than what is left: %v", err)
	}
	if _, err := c.svc.PaySubscription(c.ctx, payments.Caller{App: "shop", User: "bob"}, sub.ID(), domain.PeriodRequest{Flow: domain.AlipayPage, IdempotencyKey: "p"}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("another customer's: %v", err)
	}
	// Half of 3000 is left.
	up := c.pays(sub.ID(), domain.PeriodRequest{Plan: "pro", Flow: domain.AlipayPage, IdempotencyKey: "p1"})
	if up.Plan != "basic" || up.Status != domain.SubActive || up.Payment.Amount != 7500 {
		t.Fatalf("asked: %+v, pays %d", up, up.Payment.Amount)
	}
	up = c.settle(up)
	if now := c.clock.Now(); up.Plan != "pro" || !up.CurrentPeriodStart.Equal(now) || !up.CurrentPeriodEnd.Equal(domain.PeriodEnd(now, now, domain.Month, 1)) {
		t.Fatalf("changed: %+v", up)
	}
}

func TestPrepaidUnpaid(t *testing.T) {
	c := newPrepaid(t)
	// The trade expires: the subscription never began.
	sub := c.subscribes("basic", domain.AlipayPage, "s1")
	c.clock.Add(48 * time.Hour)
	if _, err := c.svc.Check(c.ctx, 100); err != nil {
		t.Fatal(err)
	}
	if got := c.now(sub.ID()); got.Status != domain.SubIncompleteExpired || got.OpenPayment != "" {
		t.Fatalf("expired: %+v", got)
	}
	// Canceled before it is paid.
	sub = c.subscribes("basic", domain.WeChatNative, "s2")
	got, err := c.svc.CancelSubscription(c.ctx, ada, sub.ID(), true)
	if err != nil || !got.Status.Final() || c.payment(sub.Payment.ID()).Status != domain.Canceled {
		t.Fatalf("canceled: %+v %v", got, err)
	}
	// A renewal under way when the time is over keeps it, past due, until the
	// payment is decided.
	sub = c.settle(c.subscribes("basic", domain.AlipayPage, "s3"))
	c.clock.Add(sub.CurrentPeriodEnd.Sub(c.clock.Now()) - time.Minute)
	renewal := c.pays(sub.ID(), domain.PeriodRequest{Flow: domain.AlipayPage, IdempotencyKey: "p1"})
	c.clock.Add(2 * time.Minute)
	c.tick()
	if got := c.now(sub.ID()); got.Status != domain.SubPastDue {
		t.Fatalf("under way: %+v", got)
	}
	if got = c.settle(renewal); got.Status != domain.SubActive || !got.CurrentPeriodStart.Equal(sub.CurrentPeriodEnd) {
		t.Fatalf("renewed late: %+v", got)
	}
	// At the end of the period there is nothing to cancel; now ends it now.
	if got, err = c.svc.CancelSubscription(c.ctx, ada, sub.ID(), true); err != nil || got.Status != domain.SubActive {
		t.Fatalf("cancel at the end: %+v %v", got, err)
	}
	if _, err = c.svc.ResumeSubscription(c.ctx, ada, sub.ID()); !errors.Is(err, domain.ErrUnsupported) {
		t.Fatalf("resume: %v", err)
	}
	if got, err = c.svc.CancelSubscription(c.ctx, ada, sub.ID(), false); err != nil || got.Status != domain.SubCanceled {
		t.Fatalf("cancel: %+v %v", got, err)
	}
}

// The customer pays the first trade while they ask for another: that one is not
// made, and nobody pays twice.
func TestPrepaidPaidMeanwhile(t *testing.T) {
	c := newPrepaid(t)
	sub := c.subscribes("basic", domain.AlipayPage, "s1")
	if _, err := c.alipay.Pay(sub.Payment.RedirectURL); err != nil {
		t.Fatal(err)
	}
	got := c.pays(sub.ID(), domain.PeriodRequest{Flow: domain.WeChatNative, IdempotencyKey: "p1"})
	if got.Status != domain.SubActive || got.Payment != nil || got.Provider != domain.Alipay || len(c.wechat.Orders()) != 0 {
		t.Fatalf("%+v", got)
	}
	if want := domain.PeriodEnd(c.clock.Now(), c.clock.Now(), domain.Month, 1); !got.CurrentPeriodEnd.Equal(want) {
		t.Fatalf("one period: %s", got.CurrentPeriodEnd)
	}
}

func TestPrepaidTrial(t *testing.T) {
	c := newPrepaid(t)
	sub := c.subscribes("trial", domain.AlipayPage, "s1")
	if sub.Status != domain.SubTrialing || sub.Payment != nil || !sub.TrialEnd.Equal(c.clock.Now().AddDate(0, 0, 7)) {
		t.Fatalf("trial: %+v", sub)
	}
	paid := c.settle(c.pays(sub.ID(), domain.PeriodRequest{Flow: domain.AlipayPage, IdempotencyKey: "p1"}))
	if paid.Status != domain.SubActive || !paid.CurrentPeriodEnd.Equal(domain.PeriodEnd(sub.TrialEnd, sub.TrialEnd, domain.Month, 1)) {
		t.Fatalf("paid in the trial: %+v", paid)
	}
	c.clock.Add(60 * 24 * time.Hour)
	c.tick()
	// One trial for a customer.
	if again := c.subscribes("trial", domain.AlipayPage, "s2"); again.Status != domain.SubIncomplete || again.Payment == nil {
		t.Fatalf("a second trial: %+v", again)
	}
}

func TestPrepaidPlans(t *testing.T) {
	c := newPrepaid(t)
	plans, err := c.svc.Plans(c.ctx, ada)
	if err != nil || len(plans) != 3 || !plans[0].Prepaid() || !slices.Contains(plans[0].Flows, domain.AlipayPage) || !slices.Contains(plans[0].Flows, domain.WeChatNative) ||
		slices.Contains(plans[0].Flows, domain.CheckoutFlow) {
		t.Fatalf("plans: %+v %v", plans, err)
	}
	if _, err := c.svc.CreateSubscription(c.ctx, ada, domain.SubscriptionRequest{Plan: "basic", IdempotencyKey: "s"}); !errors.Is(err, domain.ErrUnsupported) {
		t.Fatalf("with Stripe: %v", err)
	}
}

// A customer who is deleted pays nothing more, and is charged nothing.
func TestPrepaidClosure(t *testing.T) {
	c := newPrepaid(t)
	sub := c.settle(c.subscribes("basic", domain.AlipayPage, "s1"))
	c.pays(sub.ID(), domain.PeriodRequest{Flow: domain.WeChatNative, IdempotencyKey: "p1"})
	c.deleted("shop", "ada")
	c.settles()
	got, err := c.store.Subscription(c.ctx, sub.ID(), false)
	if err != nil || got.Status != domain.SubActive || got.OpenPayment != "" {
		t.Fatalf("closed: %+v %v", got, err)
	}
	if _, err := c.svc.PaySubscription(c.ctx, backend, sub.ID(), domain.PeriodRequest{Flow: domain.AlipayPage, IdempotencyKey: "p2"}); !errors.Is(err, domain.ErrCustomerDeleted) {
		t.Fatalf("pay: %v", err)
	}
}

// Money that comes once the subscription has ended buys nothing: the console
// lists the payment, to be refunded.
func TestPrepaidPaidTooLate(t *testing.T) {
	c := newPrepaid(t)
	sub := c.subscribes("basic", domain.WeChatNative, "s1")
	if _, err := c.svc.CancelSubscription(c.ctx, ada, sub.ID(), false); err != nil {
		t.Fatal(err)
	}
	c.wechat.SetState(sub.Payment.ID(), "SUCCESS")
	c.notifyWeChat(sub.Payment.ID())
	p := c.payment(sub.Payment.ID())
	if p.Status != domain.Succeeded || p.Metadata[domain.SecondSubscription] != sub.ID() {
		t.Fatalf("payment: %+v", p)
	}
	if got := c.now(sub.ID()); got.Status != domain.SubIncompleteExpired {
		t.Fatalf("subscription: %+v", got)
	}
}

// Requests made at once leave one payment that can be paid.
func TestPrepaidConcurrent(t *testing.T) {
	c := newPrepaid(t)
	var wg sync.WaitGroup
	for i := range 6 {
		wg.Go(func() {
			r := domain.SubscriptionRequest{Plan: "basic", Flow: domain.WeChatNative, IdempotencyKey: "s" + strconv.Itoa(i)}
			if _, err := c.svc.CreateSubscription(c.ctx, ada, r); err != nil && !errors.Is(err, domain.ErrSubscriptionExists) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	subs, err := c.svc.ListSubscriptions(c.ctx, ada, payments.SubscriptionQuery{Limit: 10})
	if err != nil || len(subs) != 1 {
		t.Fatalf("%d subscriptions, %v", len(subs), err)
	}
	for i := range 6 {
		wg.Go(func() {
			if _, err := c.svc.PaySubscription(c.ctx, ada, subs[0].ID(), domain.PeriodRequest{Flow: domain.WeChatNative, IdempotencyKey: "p" + strconv.Itoa(i)}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	sub := c.now(subs[0].ID())
	open := 0
	for _, o := range c.wechat.Orders() {
		if o.State == "NOTPAY" {
			open++
		}
	}
	if sub.Status != domain.SubIncomplete || sub.Payment == nil || open != 1 {
		t.Fatalf("%d open orders, %+v", open, sub)
	}
	c.settle(sub)
}

// While the trade before cannot be closed, no other is made.
func TestPrepaidProviderAway(t *testing.T) {
	c := newPrepaid(t)
	sub := c.subscribes("basic", domain.AlipayPage, "s1")
	if _, err := c.alipay.Open(sub.Payment.RedirectURL); err != nil {
		t.Fatal(err)
	}
	c.alipay.Fail("alipay.trade.close", "aop.ACQ.SYSTEM_ERROR", 1)
	c.alipay.Fail("alipay.trade.query", "aop.ACQ.SYSTEM_ERROR", 1)
	r := domain.PeriodRequest{Flow: domain.WeChatNative, IdempotencyKey: "p1"}
	if _, err := c.svc.PaySubscription(c.ctx, ada, sub.ID(), r); err == nil || len(c.wechat.Orders()) != 0 {
		t.Fatalf("made another: %v", err)
	}
	if got := c.now(sub.ID()); got.Status != domain.SubIncomplete || got.OpenPayment != sub.OpenPayment {
		t.Fatalf("the first is not open any more: %+v", got)
	}
	r.IdempotencyKey = "p2"
	if got := c.settle(c.pays(sub.ID(), r)); got.Status != domain.SubActive || got.Provider != domain.WeChatPay {
		t.Fatalf("later: %+v", got)
	}
}
