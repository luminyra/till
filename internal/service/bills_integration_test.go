//go:build integration

package service_test

import (
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/luminyra/till/internal/alipay/alipaytest"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/service"
	"github.com/luminyra/till/internal/store"
	"github.com/luminyra/till/internal/wechatpay/wechatpaytest"
)

// newBills is till for China with both providers' bills read, at noon in
// China, and the date of that day.
func newBills(t *testing.T) (*china, time.Time) {
	t.Helper()
	c := newChina(t, domain.Alipay, domain.WeChatPay)
	c.alipay.FeeRate, c.wechat.FeeRate = 60, 60
	now := c.clock.Now()
	noon := time.Date(now.Year(), now.Month(), now.Day()+1, 4, 0, 0, 0, time.UTC)
	c.clock.Add(noon.Sub(now))
	return c, time.Date(noon.Year(), noon.Month(), noon.Day(), 0, 0, 0, 0, time.UTC)
}

// pay makes a payment and pays it, with its notification.
func (c *china) pay(flow domain.Flow, key string, amount int64, purpose domain.Purpose) domain.Payment {
	c.t.Helper()
	p := c.create(backend, flow, key, amount, purpose)
	if flow.Provider() == domain.WeChatPay {
		if err := c.wechat.Pay(p.ID()); err != nil {
			c.t.Fatal(err)
		}
		c.notifyWeChat(p.ID())
	} else {
		if _, err := c.alipay.Pay(p.RedirectURL); err != nil {
			c.t.Fatal(err)
		}
		c.notifyAlipay(p.ID())
	}
	return c.payment(p.ID())
}

func (c *china) reconcile(day time.Time) store.Reconciliation {
	c.t.Helper()
	r, err := c.svc.Reconcile(c.ctx, day)
	if err != nil {
		c.t.Fatal(err)
	}
	return r
}

// kinds returns the kinds of a day's problems, sorted.
func kinds(r store.Reconciliation) []string {
	out := []string{}
	for _, p := range r.Problems {
		out = append(out, p.Kind)
	}
	slices.Sort(out)
	return out
}

func (c *china) wantKinds(r store.Reconciliation, want ...string) {
	c.t.Helper()
	if want == nil {
		want = []string{}
	}
	if got := kinds(r); !slices.Equal(got, want) {
		c.t.Fatalf("problems %v, want %v: %+v", got, want, r.Problems)
	}
}

func (c *china) wantBalances(want map[string]int64) {
	c.t.Helper()
	for account, n := range want {
		if got := c.balance(account); got != n {
			c.t.Errorf("%s: %d, want %d", account, got, n)
		}
	}
	if c.t.Failed() {
		c.t.FailNow()
	}
}

func TestBillsPostFeesAndSettlements(t *testing.T) {
	c, day := newBills(t)
	wx := c.pay(domain.WeChatNative, "wx", 10000, domain.Order)
	ali := c.pay(domain.AlipayPage, "ali", 20000, domain.Order)
	// A tiny payment costs nothing.
	c.pay(domain.WeChatNative, "tiny", 10, domain.Order)
	// Part of each is refunded through till; the providers give back their
	// share of the fee.
	for _, p := range []domain.Payment{wx, ali} {
		if _, err := c.svc.RefundPayment(c.ctx, backend, service.RefundRequest{PaymentID: p.ID(), Amount: 5000, IdempotencyKey: "r-" + p.ID()}); err != nil {
			t.Fatal(err)
		}
	}
	refunds, _ := c.store.Refunds(c.ctx, wx.ID())
	c.wechat.SetRefundStatus(refunds[0].ID, "SUCCESS")
	// The balance of the day leaves for the bank, and something else moves.
	c.wechat.Move(wechatpaytest.Movement{Name: "充值/提现", Type: "提现", Amount: -4000})
	c.alipay.Move(alipaytest.Movement{Type: "提现", Amount: -9000})
	c.alipay.Move(alipaytest.Movement{Type: "提现", Amount: 9000})
	c.wechat.Move(wechatpaytest.Movement{Name: "企业付款", Type: "企业付款", Amount: -300})
	c.alipay.Move(alipaytest.Movement{Type: "收费", Amount: -200})

	// The day is not over: nothing is asked, and nothing posted.
	asked := len(c.wechat.Requests())
	r := c.reconcile(day.AddDate(0, 0, 1))
	c.wantKinds(r, "bill_unavailable", "bill_unavailable")
	if len(c.wechat.Requests()) != asked {
		t.Fatal("asked for the bill of a day that is not over")
	}
	c.clock.Add(24 * time.Hour)

	want := map[string]int64{
		// 10000 + 10 - 5000, less the fee of 60 less 30, the withdrawal and
		// the transfer.
		"wechatpay:CNY": 5010 - 30 - 4000 - 300,
		"alipay:CNY":    15000 - 90 - 200,
		"bank:CNY":      4000, "fees:CNY": 30 + 90, "adjustments:CNY": 500, "sales:CNY": 30010, "refunds:CNY": 10000,
	}
	for range 2 {
		// The second time posts nothing.
		r = c.reconcile(day)
		c.wantKinds(r, "adjustment", "adjustment")
		c.wantBalances(want)
	}
	if c.payment(wx.ID()).Fee != 60 || c.payment(ali.ID()).Fee != 120 {
		t.Fatalf("fees: %d %d", c.payment(wx.ID()).Fee, c.payment(ali.ID()).Fee)
	}
	// The day after has no bill, and no problem.
	c.clock.Add(24 * time.Hour)
	c.wantKinds(c.reconcile(day.AddDate(0, 0, 1)))
	c.wantBalances(want)

	// A bill whose fee changed after it was posted is told of, not posted.
	c.wechat.FeeRate = 100
	r = c.reconcile(day)
	c.wantKinds(r, "adjustment", "adjustment", "fee_mismatch", "fee_mismatch")
	c.wantBalances(want)
}

// Two runs of a day at once, as of two replicas, post what one does.
func TestBillsConcurrent(t *testing.T) {
	c, day := newBills(t)
	for _, key := range []string{"a", "b", "c"} {
		c.pay(domain.WeChatNative, key, 10000, domain.Order)
		c.pay(domain.AlipayPage, "ali-"+key, 10000, domain.Order)
	}
	c.wechat.Move(wechatpaytest.Movement{Name: "充值/提现", Type: "提现", Amount: -5000})
	c.clock.Add(24 * time.Hour)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if r, err := c.svc.Reconcile(c.ctx, day); err != nil || len(r.Problems) != 0 {
				t.Errorf("reconcile: %+v %v", r.Problems, err)
			}
		})
	}
	wg.Wait()
	c.wantBalances(map[string]int64{"wechatpay:CNY": 30000 - 180 - 5000, "alipay:CNY": 30000 - 180, "fees:CNY": 360, "bank:CNY": 5000})
}

// A bill that is late, cannot be trusted or cannot be read posts nothing,
// and its day is kept for later.
func TestBillsLateAndInvalid(t *testing.T) {
	c, day := newBills(t)
	c.pay(domain.WeChatNative, "wx", 10000, domain.Order)
	c.pay(domain.AlipayPage, "ali", 10000, domain.Order)
	paid := map[string]int64{"wechatpay:CNY": 10000, "alipay:CNY": 10000, "fees:CNY": 0}
	// 00:30 in China: over, but the bills are not made yet.
	c.clock.Add(12*time.Hour + 30*time.Minute)
	c.wantKinds(c.reconcile(day), "bill_unavailable", "bill_unavailable")
	c.wantBalances(paid)
	c.clock.Add(11*time.Hour + 30*time.Minute)

	// A bill with one bad line posts none of its lines.
	c.wechat.EditBill = func(kind, file string) string {
		if kind == "fundflowbill" {
			return strings.Replace(file, "`支出,`0.60", "`支出,`0.61", 1)
		}
		return file
	}
	c.alipay.Fail("alipay.data.dataservice.bill.downloadurl.query", "", 1)
	c.wantKinds(c.reconcile(day), "bill_invalid", "bill_unavailable")
	c.wantBalances(paid)

	before := day.AddDate(0, 0, 1)
	days, err := c.svc.LateDays(c.ctx, before)
	if err != nil || !slices.EqualFunc(days, []time.Time{day}, time.Time.Equal) {
		t.Fatalf("late days: %v %v", days, err)
	}
	c.wechat.EditBill = nil
	c.wantKinds(c.reconcile(days[0]))
	c.wantBalances(map[string]int64{"wechatpay:CNY": 9940, "alipay:CNY": 9940, "fees:CNY": 120})
	if days, err = c.svc.LateDays(c.ctx, before); err != nil || len(days) != 0 {
		t.Fatalf("late days once read: %v %v", days, err)
	}
	// WeChat Pay out of reach, or a till without bills, has nothing to add.
	c.wechat.Fail("/v3/bill/", http.StatusInternalServerError, "SYSTEM_ERROR", 1)
	c.wantKinds(c.reconcile(day), "bill_unavailable")
	if days, err := newChina(t).svc.LateDays(c.ctx, before); err != nil || len(days) != 0 {
		t.Fatalf("without bills: %v %v", days, err)
	}
}

func TestBillsReportMismatches(t *testing.T) {
	c, day := newBills(t)
	// Paid and refunded in full in Alipay's console with no notification
	// heard: the trade is closed, but the bill proves the payment.
	lost := c.create(backend, domain.AlipayPage, "lost", 1000, domain.Order)
	if _, err := c.alipay.Pay(lost.RedirectURL); err != nil {
		t.Fatal(err)
	}
	c.alipay.SetStatus(lost.ID(), "TRADE_CLOSED")
	// Orders of another system, more than a day lists.
	for i := range 52 {
		c.wechat.PlaceOrder("other-"+string(rune('A'+i)), 100)
	}
	c.wechat.ConsoleRefund("other-A", 50, "SUCCESS")
	c.alipay.PlaceTrade("their-order", 700)
	// A payment that no bill has, and one the bill has of another amount.
	gone := c.pay(domain.WeChatNative, "gone", 2000, domain.Order)
	other := c.pay(domain.AlipayPage, "other", 3000, domain.Order)
	c.wechat.EditBill = func(_, file string) string { return strings.ReplaceAll(file, gone.ID(), "not-tills") }
	c.alipay.EditBill = func(kind, file string) string {
		if kind == "trade" {
			return strings.Replace(file, "30.00,30.00", "31.00,31.00", 1)
		}
		return file
	}
	// A movement of till's order of a kind till does not know.
	c.alipay.Move(alipaytest.Movement{Type: "交易分账", Reference: other.ID(), Amount: -100})
	// A fee that names an order the trade bill does not have.
	c.alipay.Move(alipaytest.Movement{Type: "收费", Reference: "a-contract", Amount: -300})
	c.clock.Add(24 * time.Hour)
	r := c.reconcile(day)
	counts := map[string]int{}
	for _, p := range r.Problems {
		counts[p.Kind]++
	}
	want := map[string]int{"unknown_trade": 50 + 1 + 1, "unknown_refund": 1, "amount_mismatch": 1, "unknown_movement": 2, "missing_in_bill": 2}
	for kind, n := range want {
		if counts[kind] != n {
			t.Errorf("%s: %d, want %d", kind, counts[kind], n)
		}
	}
	if len(counts) != len(want) {
		t.Errorf("problems %v", counts)
	}
	if got := c.payment(lost.ID()); got.Status != domain.Succeeded || got.Fee != 6 || got.ProviderTrade == "" {
		t.Fatalf("lost: %+v", got)
	}
	// Nothing of the strangers, nor of what does not match, is posted.
	c.wantBalances(map[string]int64{"wechatpay:CNY": 2000, "alipay:CNY": 4000 - 6, "fees:CNY": 6, "adjustments:CNY": 0, "sales:CNY": 6000})
	if events := c.events("shop"); len(events) != 3 {
		t.Fatalf("events: %v", events)
	}
}

// A refund that is not settled when its bill is read gets its fee back later,
// once; one that fails does not.
func TestBillsRefundSettlesLater(t *testing.T) {
	c, day := newBills(t)
	p := c.pay(domain.WeChatNative, "wx", 10000, domain.Order)
	var ids []string
	for _, key := range []string{"r1", "r2"} {
		rf, err := c.svc.RefundPayment(c.ctx, backend, service.RefundRequest{PaymentID: p.ID(), Amount: 5000, IdempotencyKey: key})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, rf.ID)
	}
	c.clock.Add(24 * time.Hour)
	c.wantKinds(c.reconcile(day), "refund_unsettled", "refund_unsettled")
	c.wantBalances(map[string]int64{"wechatpay:CNY": 9940, "fees:CNY": 60, "refunds:CNY": 0})
	c.wechat.SetRefundStatus(ids[0], "SUCCESS")
	c.wechat.SetRefundStatus(ids[1], "CLOSED")
	c.clock.Add(24 * time.Hour)
	days, err := c.svc.LateDays(c.ctx, day.AddDate(0, 0, 2))
	// The day after was not reconciled at all: it is to be, too.
	if err != nil || !slices.EqualFunc(days, []time.Time{day, day.AddDate(0, 0, 1)}, time.Time.Equal) {
		t.Fatalf("late days: %v %v", days, err)
	}
	for range 2 {
		c.wantKinds(c.reconcile(day))
		c.wantBalances(map[string]int64{"wechatpay:CNY": 4970, "fees:CNY": 30, "refunds:CNY": 5000})
	}
	// Settled on the second day, whose own bill does not have it: the first
	// day's did.
	c.clock.Add(24 * time.Hour)
	c.wantKinds(c.reconcile(day.AddDate(0, 0, 1)))
}

// The same lines in the bills of two days, or twice in one, count once.
func TestBillsRepeated(t *testing.T) {
	c, day := newBills(t)
	p := c.pay(domain.WeChatNative, "wx", 10000, domain.Order)
	c.wechat.Move(wechatpaytest.Movement{ID: "m1", Name: "充值/提现", Type: "提现", Amount: -1000})
	c.clock.Add(24 * time.Hour)
	c.wantKinds(c.reconcile(day))
	want := map[string]int64{"wechatpay:CNY": 10000 - 60 - 1000, "bank:CNY": 1000, "fees:CNY": 60}
	c.wantBalances(want)

	// The next day's bill has the order again, and the movement with another
	// amount.
	q := c.pay(domain.WeChatNative, "next", 10000, domain.Order)
	tx := c.payment(q.ID()).ProviderTrade
	c.wechat.Move(wechatpaytest.Movement{ID: "m1", Name: "充值/提现", Type: "提现", Amount: -2000})
	c.wechat.EditBill = func(_, file string) string {
		return strings.ReplaceAll(strings.ReplaceAll(file, q.ID(), p.ID()), tx, p.ProviderTrade)
	}
	c.clock.Add(24 * time.Hour)
	c.wantKinds(c.reconcile(day.AddDate(0, 0, 1)), "missing_in_bill", "movement_conflict", "repeated_in_bill")
	c.wantBalances(map[string]int64{"wechatpay:CNY": want["wechatpay:CNY"] + 10000, "bank:CNY": 1000, "fees:CNY": 60})
}

// A credited top-up settled by its bill credits the customer once.
func TestBillsSettleTopUp(t *testing.T) {
	c, day := newBills(t)
	p := c.create(alice, domain.WeChatNative, "top", 5000, domain.TopUp)
	if err := c.wechat.Pay(p.ID()); err != nil {
		t.Fatal(err)
	}
	c.clock.Add(24 * time.Hour)
	for range 2 {
		c.wantKinds(c.reconcile(day))
		c.wantBalances(map[string]int64{"wechatpay:CNY": 4970, "credit:shop:alice:CNY": 5000, "fees:CNY": 30})
	}
	if events := c.events("shop"); !slices.Contains(events, "payment.succeeded") {
		t.Fatalf("events: %v", events)
	}
}

// A provider that says a day has no bill, though till took payments that day,
// is asked again: the fees are not given up.
func TestBillsSaidToBeEmpty(t *testing.T) {
	c, day := newBills(t)
	c.pay(domain.WeChatNative, "wx", 10000, domain.Order)
	c.clock.Add(24 * time.Hour)
	c.wechat.Fail("/v3/bill/", http.StatusBadRequest, "NO_STATEMENT_EXIST", 2)
	c.wantKinds(c.reconcile(day), "bill_unavailable", "missing_in_bill")
	days, err := c.svc.LateDays(c.ctx, day.AddDate(0, 0, 1))
	if err != nil || !slices.EqualFunc(days, []time.Time{day}, time.Time.Equal) {
		t.Fatalf("late days: %v %v", days, err)
	}
	c.wantKinds(c.reconcile(day))
	c.wantBalances(map[string]int64{"wechatpay:CNY": 9940, "fees:CNY": 60})
}

// Days that were never reconciled are made up for, from the first that was.
func TestBillsDaysLeftOut(t *testing.T) {
	c, day := newBills(t)
	before := day.AddDate(0, 0, 4)
	c.clock.Add(5 * 24 * time.Hour)
	if days, err := c.svc.LateDays(c.ctx, before); err != nil || len(days) != 0 {
		t.Fatalf("a new till: %v %v", days, err)
	}
	c.reconcile(day)
	c.reconcile(day.AddDate(0, 0, 2))
	days, err := c.svc.LateDays(c.ctx, before)
	if err != nil || !slices.EqualFunc(days, []time.Time{day.AddDate(0, 0, 1), day.AddDate(0, 0, 3)}, time.Time.Equal) {
		t.Fatalf("days left out: %v %v", days, err)
	}
	// Not beyond what the providers keep.
	c.clock.Add(100 * 24 * time.Hour)
	if days, err := c.svc.LateDays(c.ctx, before); err != nil || len(days) != 0 {
		t.Fatalf("days too old: %v %v", days, err)
	}
}
