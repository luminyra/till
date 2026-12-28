package wechatpay_test

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/luminyra/till/internal/adapter/provider"
	"github.com/luminyra/till/internal/adapter/wechatpay"
	"github.com/luminyra/till/internal/adapter/wechatpay/wechatpaytest"
	"github.com/luminyra/till/internal/domain"
)

var billDay = time.Date(2026, 12, 20, 0, 0, 0, 0, wechatpay.China)

// billed is a fake with a day of business, seen the day after at noon.
func billed(t *testing.T) (*wechatpaytest.Server, *wechatpay.Channel) {
	t.Helper()
	now := billDay.Add(9 * time.Hour)
	fake := wechatpaytest.New()
	t.Cleanup(fake.Close)
	fake.Now = func() time.Time { return now }
	fake.FeeRate, fake.RefundStatus = 60, "SUCCESS"
	cfg := fake.Config()
	cfg.Now = fake.Now
	ch, err := wechatpay.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ch.Create(t.Context(), provider.Order{ID: "pay_1", Flow: domain.WeChatNative, Amount: 10000, Currency: "CNY", Description: "a, `b`"}); err != nil {
		t.Fatal(err)
	}
	if err := fake.Pay("pay_1"); err != nil {
		t.Fatal(err)
	}
	if _, err := ch.Refund(t.Context(), provider.RefundOrder{ID: "re_1", OrderID: "pay_1", Amount: 2500, Total: 10000, Currency: "CNY"}); err != nil {
		t.Fatal(err)
	}
	fake.Move(wechatpaytest.Movement{ID: "w1", Name: "充值/提现", Type: "提现", Amount: -7000})
	fake.Move(wechatpaytest.Movement{ID: "w2", Name: "充值/提现", Type: "提现手续费", Amount: -7})
	now = billDay.Add(36 * time.Hour)
	return fake, ch
}

func TestBill(t *testing.T) {
	_, ch := billed(t)
	b, err := ch.Bill(t.Context(), billDay)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Payments) != 1 || b.Payments[0].TradeID == "" {
		t.Fatalf("payments: %+v", b.Payments)
	}
	if p := b.Payments[0]; p.OrderID != "pay_1" || p.Amount != 10000 || p.Settled != 10000 || p.Fee != 60 {
		t.Fatalf("payment: %+v", p)
	}
	if len(b.Refunds) != 1 || b.Refunds[0].ProviderID == "" {
		t.Fatalf("refunds: %+v", b.Refunds)
	}
	if r := b.Refunds[0]; r.OrderID != "pay_1" || r.RequestID != "re_1" || r.Amount != 2500 || r.Settled != 2500 || r.Fee != 15 || r.Status != provider.RefundSucceeded {
		t.Fatalf("refund: %+v", r)
	}
	var kinds []provider.FlowKind
	var balance int64
	for _, f := range b.Flows {
		kinds, balance = append(kinds, f.Kind), balance+f.Amount
	}
	if !slices.Equal(kinds, []provider.FlowKind{provider.FlowTrade, provider.FlowTrade, provider.FlowTrade, provider.FlowTrade, provider.FlowBank, provider.FlowOther}) ||
		balance != 10000-60-2500+15-7000-7 {
		t.Fatalf("flows: %+v", b.Flows)
	}
	// A day without business has no bill.
	if b, err := ch.Bill(t.Context(), billDay.AddDate(0, 0, -1)); err != nil || len(b.Payments)+len(b.Refunds)+len(b.Flows) != 0 {
		t.Fatalf("empty day: %+v %v", b, err)
	}
	// The bill of today is not made yet: an error, but not of its content.
	if _, err := ch.Bill(t.Context(), billDay.AddDate(0, 0, 1)); err == nil || errors.Is(err, provider.ErrInvalidBill) {
		t.Fatalf("today: %v", err)
	}
}

func TestBillInvalid(t *testing.T) {
	fake, ch := billed(t)
	replace := func(kind, old, with string) func(string, string) string {
		return func(k, file string) string {
			if k != kind {
				return file
			}
			if !strings.Contains(file, old) {
				t.Errorf("%s has no %q", kind, old)
			}
			return strings.Replace(file, old, with, 1)
		}
	}
	for name, edit := range map[string]func(string, string) string{
		"half a fen":        replace("tradebill", "`0.60000", "`0.60400"),
		"fee and total":     replace("tradebill", "`0.60000", "`0.61000"),
		"an amount":         replace("tradebill", "`100.00", "`1OO.00"),
		"amount and total":  replace("tradebill", "`0.60%,`100.00", "`0.60%,`100.01"),
		"another merchant":  replace("tradebill", wechatpaytest.MerchantID, "1900009999"),
		"a sub-merchant":    replace("tradebill", wechatpaytest.MerchantID+",`0", wechatpaytest.MerchantID+",`1900008888"),
		"a currency":        replace("tradebill", "`CNY", "`USD"),
		"a state":           replace("tradebill", "`SUCCESS", "`MAYBE"),
		"a refund's status": replace("tradebill", "`ORIGINAL,`SUCCESS", "`ORIGINAL,`MAYBE"),
		"a refund's number": replace("tradebill", "`re_1", "`"),
		"an order's number": replace("tradebill", "`pay_1", "`"),
		"a refund's sign":   replace("tradebill", "`-0.15000", "`0.15000"),
		"a column renamed":  replace("tradebill", "申请退款金额", "总金额"),
		"a column twice":    replace("tradebill", "设备号", "商户号"),
		"a field missing":   replace("tradebill", ",`0.60%", ""),
		"the number":        replace("tradebill", "\r\n`2,", "\r\n`3,"),
		"a total":           replace("tradebill", "`100.00,`25.00,`0.00,`0.45", "`100.00,`25.01,`0.00,`0.45"),
		"a row's start":     replace("tradebill", "\r\n`2026", "\r\n2026"),
		"not UTF-8":         replace("tradebill", "OTHERS", "\xff"),
		"cut short": func(k, file string) string {
			if k == "tradebill" {
				return file[:strings.Index(file, "总交易单数")]
			}
			return file
		},
		"empty":            func(string, string) string { return "" },
		"flow: direction":  replace("fundflowbill", "`收入", "`进"),
		"flow: total":      replace("fundflowbill", "`支出,`70.00", "`支出,`70.01"),
		"flow: number":     replace("fundflowbill", "\r\n`6,", "\r\n`5,"),
		"flow: negative":   replace("fundflowbill", "`支出,`70.00", "`支出,`-70.00"),
		"flow: no ID":      replace("fundflowbill", "`w1", "`"),
		"flow: the column": replace("fundflowbill", "业务凭证号", "凭证"),
	} {
		fake.EditBill = edit
		if b, err := ch.Bill(t.Context(), billDay); !errors.Is(err, provider.ErrInvalidBill) || len(b.Payments)+len(b.Flows) != 0 {
			t.Errorf("%s: %v; want ErrInvalidBill", name, err)
		}
	}
	fake.EditBill = nil
	// A file that is not the one whose hash was signed.
	fake.EditFile = func(_, file string) string { return strings.Replace(file, "pay_1", "pay_2", 1) }
	if _, err := ch.Bill(t.Context(), billDay); !errors.Is(err, provider.ErrInvalidBill) {
		t.Errorf("tampered: %v", err)
	}
	fake.EditFile = nil
	// The signed request goes to WeChat Pay alone.
	for _, base := range []string{"https://evil.example", "http://api.mch.weixin.qq.com", "https://api.mch.weixin.qq.com.evil.example", "https://a@api.mch.weixin.qq.com", "://"} {
		fake.DownloadBase = base
		if _, err := ch.Bill(t.Context(), billDay); err == nil || !strings.Contains(err.Error(), "UNTRUSTED") {
			t.Errorf("file at %s: %v", base, err)
		}
	}
	fake.DownloadBase = ""
	fake.Fail("/v3/bill/fundflowbill", http.StatusTooManyRequests, "FREQUENCY_LIMITED", 1)
	if b, err := ch.Bill(t.Context(), billDay); err == nil || errors.Is(err, provider.ErrInvalidBill) || len(b.Payments) != 0 {
		t.Errorf("limited: %+v %v", b, err)
	}
	fake.Fail("/v3/billdownload/", http.StatusForbidden, "NO_AUTH", 1)
	if _, err := ch.Bill(t.Context(), billDay); err == nil || errors.Is(err, provider.ErrInvalidBill) {
		t.Errorf("download refused: %v", err)
	}
	if _, err := ch.Bill(t.Context(), billDay); err != nil {
		t.Errorf("afterwards: %v", err)
	}
}

// TestBillSample reads rows of the samples that WeChat Pay publishes with
// the bills' documentation, their totals made for these rows.
func TestBillSample(t *testing.T) {
	fake, _ := billed(t)
	fake.EditBill = func(kind, _ string) string {
		if kind == "tradebill" {
			return "\ufeff交易时间,公众账号ID,商户号,特约商户号,设备号,微信订单号,商户订单号,用户标识,交易类型,交易状态,付款银行,货币种类,应结订单金额,代金券金额,微信退款单号,商户退款单号,退款金额,充值券退款金额,退款类型,退款状态,商品名称,商户数据包,手续费,费率,订单金额,申请退款金额,费率备注\n" +
				"`2019-02-19 05:01:46,`wxab8acd895ab1638a,`1921000401,`0,`harryma007,`4200000263201902167700134212,`autotest_20190216081946_82335,`oHkLxtx0vUqe-18p_AXTZ1innxkCY,`JSAPI,`REFUND,`OTHERS,`CNY,`0.00,`0.00,`50000709672019011908420787722,`REF4200000263201902167700963919,`0.01,`0.00,`ORIGINAL,`SUCCESS,`系统拨测-cheeryin-test_micropay_succ,`,`0.00000,`39.00%,`0.00,`0.01,`\n" +
				"`2019-02-19 01:52:32,`wxab8acd895ab1638a,`1921000401,`0,`,`4200000263201902167700134902,`autotest_20190219015232_89201,`wxab8acb865bb1637e,`NATIVE,`SUCCESS,`OTHERS,`CNY,`0.03,`0.00,`0,`0,`0.00,`0.00,`,`,`autotest,`,`0.01000,`39.00%,`0.03,`0.00,`\n" +
				"总交易单数,应结订单总金额,退款总金额,充值券退款总金额,手续费总金额,订单总金额,申请退款总金额\n`2,`0.03,`0.01,`0.00,`0.01000,`0.03,`0.01\n"
		}
		return "记账时间,微信支付业务单号,资金流水单号,业务名称,业务类型,收支类型,收支金额(元),账户结余(元),资金变更提交申请人,备注,业务凭证号\n" +
			"`2019-02-19 01:52:01,`4200000263201902167700134212,`1900009301190219001019884779094940,`交易,`交易,`收入,`0.03,`51.39,`system,`,`autotest_20190219015157_13391\n" +
			"`2019-02-19 01:52:01,`4200000263201902167700134202,`1900009301190219001009884779994940,`交易,`扣除交易手续费,`支出,`0.01,`51.38,`system,`,`autotest_20190219015157_13391\n" +
			"`2019-02-19 05:01:47,`4200000263201902167700134206,`4200000264201902164505348587,`退款,`退款,`支出,`0.01,`51.40,`,`,`REF4200000264201902164505328587\n" +
			"资金流水总笔数,收入笔数,收入金额,支出笔数,支出金额\n`3,`1,`0.03,`2,`0.02\n"
	}
	cfg := fake.Config()
	// The sample's merchant, which the fake does not check in a bill.
	cfg.Now = fake.Now
	cfg.HTTP = &http.Client{Transport: asMerchant{fake.Client().Transport, cfg}}
	cfg.MerchantID = "1921000401"
	ch, err := wechatpay.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	b, err := ch.Bill(t.Context(), billDay)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Payments) != 1 || b.Payments[0].Fee != 1 || b.Payments[0].Amount != 3 || len(b.Refunds) != 1 ||
		b.Refunds[0].RequestID != "REF4200000263201902167700963919" || b.Refunds[0].Amount != 1 || b.Refunds[0].Fee != 0 || len(b.Flows) != 3 {
		t.Fatalf("sample: %+v", b)
	}
}

// asMerchant signs the requests again as the fake's own merchant.
type asMerchant struct {
	next http.RoundTripper
	cfg  wechatpay.Config
}

func (a asMerchant) RoundTrip(r *http.Request) (*http.Response, error) {
	ch, err := wechatpay.New(a.cfg)
	if err != nil {
		return nil, err
	}
	auth, err := ch.Authorization(r.Method, r.URL.RequestURI(), "nonce", a.cfg.Now().Unix(), nil)
	if err != nil {
		return nil, err
	}
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", auth)
	return a.next.RoundTrip(r)
}
