//go:build integration

package payments_test

import (
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/luminyra/till/internal/adapter/wechatpay/wechatpaytest"
	"github.com/luminyra/till/internal/application/payments"
	"github.com/luminyra/till/internal/domain"
)

// notifyWeChatRefund delivers WeChat Pay's notification of a refund.
func (c *china) notifyWeChatRefund(request string) error {
	c.t.Helper()
	h, body := c.wechat.RefundNotification(request)
	n, err := c.wch.ParseNotification(h, body)
	if err != nil {
		c.t.Fatal(err)
	}
	return c.svc.HandleNotification(c.ctx, domain.WeChatPay, n)
}

func (c *china) notifyAlipayRefund(payment, request string) error {
	c.t.Helper()
	n, err := c.ach.ParseNotification(nil, c.alipay.RefundNotification(payment, request))
	if err != nil {
		c.t.Fatal(err)
	}
	return c.svc.HandleNotification(c.ctx, domain.Alipay, n)
}

// refunds returns a payment's refunds, and fails unless there are n.
func (c *china) refunds(payment string, n int) []domain.Refund {
	c.t.Helper()
	list, err := c.store.Refunds(c.ctx, payment)
	if err != nil || len(list) != n {
		c.t.Fatalf("refunds of %s: %+v %v; want %d", payment, list, err, n)
	}
	return list
}

func count(list []string, v string) (n int) {
	for _, s := range list {
		if s == v {
			n++
		}
	}
	return n
}

// Refunds made in the consoles are recorded by the bills alone, each once,
// beside one made through till.
func TestExternalRefundsByBill(t *testing.T) {
	c, day := newBills(t)
	wx := c.pay(domain.WeChatNative, "wx", 10000, domain.Order)
	ali := c.pay(domain.AlipayPage, "ali", 10000, domain.Order)
	hidden := c.pay(domain.AlipayPage, "hidden", 1000, domain.Order)
	if _, err := c.svc.RefundPayment(c.ctx, backend, payments.RefundRequest{PaymentID: ali.ID(), Amount: 1000, IdempotencyKey: "own"}); err != nil {
		t.Fatal(err)
	}
	a := c.wechat.ConsoleRefund(wx.ID(), 2000, "SUCCESS")
	c.wechat.ConsoleRefund(wx.ID(), 2000, "SUCCESS")
	c.alipay.ConsoleRefund(ali.ID(), "console-1", 3000)
	// Alipay's query does not know this one, which has no number either, and
	// closes the trade it refunds in full.
	c.alipay.ConsoleRefund(hidden.ID(), "", 1000)
	c.clock.Add(24 * time.Hour)
	want := map[string]int64{
		"wechatpay:CNY": 10000 - 60 - 4000 + 24, "alipay:CNY": 11000 - 66 - 1000 + 6 - 3000 + 18 - 1000 + 6,
		"refunds:CNY": 4000 + 1000 + 3000 + 1000, "fees:CNY": 60 - 24 + 66 - 30, "sales:CNY": 21000,
	}
	for i := range 3 {
		r := c.reconcile(day)
		// The first run reads the closed trade before the bill tells why.
		if i == 0 {
			c.wantKinds(r, "status_mismatch")
		} else {
			c.wantKinds(r)
		}
		c.wantBalances(want)
	}
	var first domain.Refund
	for _, rf := range c.refunds(wx.ID(), 2) {
		if rf.Status != domain.RefundSucceeded || !rf.External || rf.Amount != 2000 || rf.ProviderRefund == "" {
			t.Fatalf("console refund: %+v", rf)
		}
		if rf.RequestID() == a.OutRefundNo {
			first = rf
		}
	}
	if first.ProviderRefund != a.RefundID {
		t.Fatalf("console refund: %+v", first)
	}
	c.refunds(ali.ID(), 2)
	if rf := c.refunds(hidden.ID(), 1)[0]; rf.RequestID() != hidden.ID() || rf.Status != domain.RefundSucceeded {
		t.Fatalf("refund without a number: %+v", rf)
	}
	for id, n := range map[string]int64{wx.ID(): 4000, ali.ID(): 4000, hidden.ID(): 1000} {
		if got := c.payment(id).AmountRefunded; got != n {
			t.Errorf("%s: refunded %d, want %d", id, got, n)
		}
	}
	if events := c.events("shop"); count(events, "refund.succeeded") != 5 {
		t.Fatalf("events: %v", events)
	}
	// A refund through till counts them: no more than what is left.
	if _, err := c.svc.RefundPayment(c.ctx, backend, payments.RefundRequest{PaymentID: wx.ID(), Amount: 6001, IdempotencyKey: "too-much"}); err == nil {
		t.Fatal("refunded more than is left")
	}
	// The notifications come late: they change nothing.
	if err := c.notifyWeChatRefund(a.OutRefundNo); err != nil {
		t.Fatal(err)
	}
	if err := c.notifyAlipayRefund(ali.ID(), "console-1"); err != nil {
		t.Fatal(err)
	}
	c.wantBalances(want)
	// till never asked the providers for any of them.
	if asked := count(c.wechat.Requests(), "POST /v3/refund/domestic/refunds"); asked != 0 {
		t.Fatalf("asked WeChat Pay for %d refunds", asked)
	}
	if asked := count(c.alipay.Requests(), "alipay.trade.refund"); asked != 1 {
		t.Fatalf("asked Alipay for %d refunds", asked)
	}
}

// Notifications record them too, with the bills off, and the bill of the day
// finds them recorded.
func TestExternalRefundsByNotification(t *testing.T) {
	c, day := newBills(t)
	p := c.pay(domain.WeChatNative, "wx", 10000, domain.Order)
	q := c.pay(domain.AlipayPage, "ali", 10000, domain.Order)
	a := c.wechat.ConsoleRefund(p.ID(), 3000, "SUCCESS")
	c.alipay.ConsoleRefund(q.ID(), "console-1", 3000)
	// The provider cannot be asked: the notification fails, to come again.
	c.wechat.Fail("/v3/refund/", http.StatusInternalServerError, "SYSTEM_ERROR", 1)
	if err := c.notifyWeChatRefund(a.OutRefundNo); err == nil {
		t.Fatal("a refund that could not be read was acknowledged")
	}
	c.refunds(p.ID(), 0)
	// Then it comes several times at once.
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if err := c.notifyWeChatRefund(a.OutRefundNo); err != nil {
				t.Error(err)
			}
			if err := c.notifyAlipayRefund(q.ID(), "console-1"); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	c.refunds(p.ID(), 1)
	c.refunds(q.ID(), 1)
	c.wantBalances(map[string]int64{"wechatpay:CNY": 7000, "alipay:CNY": 7000, "refunds:CNY": 6000})
	// One Alipay does not find is left to the bill.
	c.alipay.ConsoleRefund(q.ID(), "console-2", 500)
	c.alipay.ForgetRefund(q.ID(), "console-2")
	if err := c.notifyAlipayRefund(q.ID(), "console-2"); err != nil {
		t.Fatal(err)
	}
	c.refunds(q.ID(), 1)
	c.clock.Add(24 * time.Hour)
	for range 2 {
		c.wantKinds(c.reconcile(day))
		c.wantBalances(map[string]int64{"wechatpay:CNY": 7000 - 60 + 18, "alipay:CNY": 6500 - 60 + 18 + 3, "refunds:CNY": 6500})
	}
	c.refunds(q.ID(), 2)
}

// A notification and the bill at the same time record a refund once.
func TestExternalRefundRace(t *testing.T) {
	c, day := newBills(t)
	p := c.pay(domain.WeChatNative, "wx", 10000, domain.Order)
	a := c.wechat.ConsoleRefund(p.ID(), 10000, "SUCCESS")
	c.clock.Add(24 * time.Hour)
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			if _, err := c.svc.Reconcile(c.ctx, day); err != nil {
				t.Error(err)
			}
		})
		wg.Go(func() {
			if err := c.notifyWeChatRefund(a.OutRefundNo); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	c.refunds(p.ID(), 1)
	c.wantBalances(map[string]int64{"wechatpay:CNY": 0, "refunds:CNY": 10000, "fees:CNY": 0})
	if events := c.events("shop"); count(events, "refund.succeeded") != 1 {
		t.Fatalf("events: %v", events)
	}
}

// A console refund that has not settled is recorded pending and followed by
// its own number; one that is closed comes to nothing.
func TestExternalRefundPending(t *testing.T) {
	c, day := newBills(t)
	p := c.pay(domain.WeChatNative, "wx", 10000, domain.Order)
	a := c.wechat.ConsoleRefund(p.ID(), 1000, "PROCESSING")
	b := c.wechat.ConsoleRefund(p.ID(), 2000, "ABNORMAL")
	c.wechat.ConsoleRefund(p.ID(), 4000, "CLOSED")
	c.clock.Add(24 * time.Hour)
	c.wantKinds(c.reconcile(day), "refund_unsettled", "refund_unsettled")
	for _, rf := range c.refunds(p.ID(), 2) {
		if rf.Status != domain.RefundPending || !rf.External {
			t.Fatalf("pending: %+v", rf)
		}
	}
	c.wantBalances(map[string]int64{"wechatpay:CNY": 9940, "refunds:CNY": 0})
	c.wechat.SetRefundStatus(a.OutRefundNo, "SUCCESS")
	c.wechat.SetRefundStatus(b.OutRefundNo, "CLOSED")
	c.clock.Add(time.Hour)
	if _, err := c.svc.Check(c.ctx, 100); err != nil {
		t.Fatal(err)
	}
	c.wantKinds(c.reconcile(day))
	c.wantBalances(map[string]int64{"wechatpay:CNY": 9940 - 1000 + 6, "refunds:CNY": 1000, "fees:CNY": 54})
	if events := c.events("shop"); count(events, "refund.succeeded") != 1 || count(events, "refund.failed") != 1 {
		t.Fatalf("events: %v", events)
	}

	// WeChat Pay forgets a pending one: till does not ask for it again.
	d := c.wechat.ConsoleRefund(p.ID(), 500, "PROCESSING")
	if err := c.notifyWeChatRefund(d.OutRefundNo); err != nil {
		t.Fatal(err)
	}
	c.refunds(p.ID(), 3)
	c.wechat.ForgetRefund(d.OutRefundNo)
	c.clock.Add(time.Hour)
	if _, err := c.svc.Check(c.ctx, 100); err != nil {
		t.Fatal(err)
	}
	if asked := count(c.wechat.Requests(), "POST /v3/refund/domestic/refunds"); asked != 0 {
		t.Fatalf("asked for %d refunds", asked)
	}
}

// The credit of a top-up or a pack is taken back as for Stripe's dashboard
// refunds, and written off when it was spent.
func TestExternalRefundCredit(t *testing.T) {
	c, day := newBills(t)
	there := c.pay(domain.WeChatNative, "there", 1000, domain.TopUp)
	spent := c.pay(domain.AlipayPage, "spent", 2000, domain.TopUp)
	if _, err := c.svc.Spend(c.ctx, backend, payments.SpendRequest{ID: "s1", Customer: "alice", Currency: "CNY", Amount: 1500}); err != nil {
		t.Fatal(err)
	}
	pack, err := c.svc.CreatePayment(c.ctx, backend, domain.PaymentRequest{Customer: "alice", Purpose: domain.TopUp, Flow: domain.WeChatNative,
		Pack: "points", IdempotencyKey: "pack"})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.wechat.Pay(pack.ID()); err != nil {
		t.Fatal(err)
	}
	c.notifyWeChat(pack.ID())
	// The older top-up is spent, and written off. Of the other 1500 is left, which
	// is taken back.
	c.wechat.ConsoleRefund(there.ID(), 1000, "SUCCESS")
	c.alipay.ConsoleRefund(spent.ID(), "console-1", 2000)
	c.wechat.ConsoleRefund(pack.ID(), 500, "SUCCESS")
	c.clock.Add(24 * time.Hour)
	c.reconcile(day)
	want := map[string]int64{"credit:shop:alice:CNY": 0, "adjustments:CNY": 1500, "credit:shop:alice:PTS": 50, "alipay:CNY": 0}
	c.wantBalances(want)
	c.reconcile(day)
	c.wantBalances(want)
	if rf := c.refunds(pack.ID(), 1)[0]; rf.Credit != 50 {
		t.Fatalf("pack's refund: %+v", rf)
	}
}

// What cannot be recorded for sure is reported, and posts nothing.
func TestExternalRefundRefused(t *testing.T) {
	c, day := newBills(t)
	// Two refunds without a number of one payment cannot be told apart.
	two := c.pay(domain.AlipayPage, "two", 1000, domain.Order)
	c.alipay.ConsoleRefund(two.ID(), "", 100)
	c.alipay.ConsoleRefund(two.ID(), "", 200)
	// The bill and the provider disagree about the amount, or the end.
	amount := c.pay(domain.WeChatNative, "amount", 1000, domain.Order)
	c.wechat.ConsoleRefund(amount.ID(), 300, "SUCCESS")
	closed := c.pay(domain.WeChatNative, "closed", 1000, domain.Order)
	k := c.wechat.ConsoleRefund(closed.ID(), 444, "CLOSED")
	// More than is left.
	much := c.pay(domain.AlipayPage, "much", 1000, domain.Order)
	c.alipay.ConsoleRefund(much.ID(), "m1", 700)
	if err := c.notifyAlipayRefund(much.ID(), "m1"); err != nil {
		t.Fatal(err)
	}
	c.alipay.ConsoleRefund(much.ID(), "m2", 800)
	if err := c.notifyAlipayRefund(much.ID(), "m2"); err != nil {
		t.Fatalf("a refund that cannot be recorded must not be sent again: %v", err)
	}
	// One that a notification told of as n1, and the bill as n2.
	twin := c.pay(domain.AlipayPage, "twin", 1000, domain.Order)
	c.alipay.ConsoleRefund(twin.ID(), "n1", 250)
	if err := c.notifyAlipayRefund(twin.ID(), "n1"); err != nil {
		t.Fatal(err)
	}
	c.alipay.EditBill = func(_, file string) string { return strings.ReplaceAll(file, ",n1,", ",n2,") }
	c.wechat.EditBill = func(kind, file string) string {
		if kind != "tradebill" {
			return file
		}
		file = strings.ReplaceAll(file, "`3.00,`", "`3.01,`")
		file = strings.Replace(file, "`7.44,`", "`7.45,`", 1)
		file = strings.Replace(file, "`7.44\r\n", "`7.45\r\n", 1)
		i := strings.Index(file, k.OutRefundNo)
		return file[:i] + strings.Replace(file[i:], "`FAIL", "`SUCCESS", 1)
	}
	c.clock.Add(24 * time.Hour)
	r := c.reconcile(day)
	c.wantKinds(r, "amount_mismatch", "missing_in_bill", "refund_exceeds_payment", "refund_unsettled", "repeated_in_bill", "status_mismatch", "status_mismatch")
	c.wantBalances(map[string]int64{"refunds:CNY": 100 + 700 + 250})
	c.refunds(amount.ID(), 0)
	c.refunds(closed.ID(), 0)
	c.refunds(two.ID(), 1)
	c.refunds(much.ID(), 1)
	c.refunds(twin.ID(), 1)
}

// A refund that cannot be read when the bill is, is recorded when the bill is
// read again.
func TestExternalRefundReadLater(t *testing.T) {
	c, day := newBills(t)
	p := c.pay(domain.WeChatNative, "wx", 1000, domain.Order)
	c.wechat.ConsoleRefund(p.ID(), 300, "SUCCESS")
	c.clock.Add(24 * time.Hour)
	c.wechat.Fail("/v3/refund/", http.StatusInternalServerError, "SYSTEM_ERROR", 1)
	c.wantKinds(c.reconcile(day), "refund_unsettled")
	c.refunds(p.ID(), 0)
	days, err := c.svc.LateDays(c.ctx, day.AddDate(0, 0, 1))
	if err != nil || !slices.EqualFunc(days, []time.Time{day}, time.Time.Equal) {
		t.Fatalf("late days: %v %v", days, err)
	}
	// A refund on the day after, of the payment of the day before.
	c.wechat.ConsoleRefund(p.ID(), 200, "SUCCESS")
	c.wechat.Move(wechatpaytest.Movement{Name: "充值/提现", Type: "提现", Amount: -100})
	c.clock.Add(24 * time.Hour)
	for range 2 {
		for _, d := range []time.Time{day, day.AddDate(0, 0, 1)} {
			c.wantKinds(c.reconcile(d))
		}
		c.refunds(p.ID(), 2)
		c.wantBalances(map[string]int64{"refunds:CNY": 500, "fees:CNY": 6 - 2 - 1, "wechatpay:CNY": 1000 - 500 - 3 - 100, "bank:CNY": 100})
	}
}

// A payment whose notification was lost and that was refunded in the console
// the same day is settled first, and then refunded.
func TestExternalRefundOfLostPayment(t *testing.T) {
	c, day := newBills(t)
	lost := map[domain.Flow]string{}
	for _, flow := range []domain.Flow{domain.WeChatNative, domain.AlipayPage} {
		p, err := c.svc.CreatePayment(c.ctx, backend, domain.PaymentRequest{Customer: "alice", Amount: 1000, Currency: "CNY",
			Purpose: domain.Order, Flow: flow, IdempotencyKey: string(flow)})
		if err != nil {
			t.Fatal(err)
		}
		if flow == domain.WeChatNative {
			err = c.wechat.Pay(p.ID())
		} else {
			_, err = c.alipay.Pay(p.RedirectURL)
		}
		if err != nil {
			t.Fatal(err)
		}
		lost[flow] = p.ID()
	}
	c.wechat.ConsoleRefund(lost[domain.WeChatNative], 1000, "SUCCESS")
	c.alipay.ConsoleRefund(lost[domain.AlipayPage], "console-1", 1000)
	c.clock.Add(24 * time.Hour)
	for range 2 {
		c.reconcile(day)
		c.wantBalances(map[string]int64{"wechatpay:CNY": 0, "alipay:CNY": 0, "sales:CNY": 2000, "refunds:CNY": 2000, "fees:CNY": 0})
	}
	for flow, id := range lost {
		if p := c.payment(id); p.Status != domain.Succeeded || p.AmountRefunded != 1000 {
			t.Errorf("%s: %s, refunded %d", flow, p.Status, p.AmountRefunded)
		}
	}
	c.wantKinds(c.reconcile(day))
}
