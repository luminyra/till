package alipay_test

import (
	"bytes"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/luminyra/till/internal/adapter/alipay"
	"github.com/luminyra/till/internal/adapter/alipay/alipaytest"
	"github.com/luminyra/till/internal/adapter/provider"
	"github.com/luminyra/till/internal/domain"
)

var billDay = time.Date(2026, 12, 20, 0, 0, 0, 0, alipay.China)

// billed is a fake with a day of business, seen the day after at noon.
func billed(t *testing.T) (*alipaytest.Server, *alipay.Channel) {
	t.Helper()
	now := billDay.Add(9 * time.Hour)
	fake := alipaytest.New()
	t.Cleanup(fake.Close)
	fake.Now = func() time.Time { return now }
	fake.FeeRate = 60
	cfg := fake.Config()
	cfg.Now = fake.Now
	ch, err := alipay.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	co, err := ch.Create(t.Context(), provider.Order{ID: "pay_1", Flow: domain.AlipayPage, Amount: 10000, Currency: "CNY", Description: "持续优化包"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fake.Pay(co.RedirectURL); err != nil {
		t.Fatal(err)
	}
	if _, err := ch.Refund(t.Context(), provider.RefundOrder{ID: "re_1", OrderID: "pay_1", Amount: 2500, Total: 10000, Currency: "CNY"}); err != nil {
		t.Fatal(err)
	}
	fake.ConsoleRefund("pay_1", "", 500)
	fake.Move(alipaytest.Movement{ID: "w1", Type: "提现", Amount: -7000})
	fake.Move(alipaytest.Movement{ID: "w2", Type: "收费", Amount: -7})
	now = billDay.Add(36 * time.Hour)
	return fake, ch
}

func TestBill(t *testing.T) {
	fake, ch := billed(t)
	b, err := ch.Bill(t.Context(), billDay)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Payments) != 1 || len(b.Refunds) != 2 {
		t.Fatalf("bill: %+v", b)
	}
	if p := b.Payments[0]; p.OrderID != "pay_1" || p.TradeID == "" || p.Amount != 10000 || p.Settled != 10000 || p.Fee != 60 {
		t.Fatalf("payment: %+v", p)
	}
	if r := b.Refunds[0]; r.OrderID != "pay_1" || r.RequestID != "re_1" || r.Amount != 2500 || r.Settled != 2500 || r.Fee != 15 || r.Status != provider.RefundSucceeded {
		t.Fatalf("refund: %+v", r)
	}
	// Without a number of its own, a refund has its order's.
	if r := b.Refunds[1]; r.RequestID != "pay_1" || r.Amount != 500 || r.Fee != 3 {
		t.Fatalf("console refund: %+v", r)
	}
	var kinds []provider.FlowKind
	var balance int64
	for _, f := range b.Flows {
		kinds, balance = append(kinds, f.Kind), balance+f.Amount
	}
	if len(kinds) != 8 || slices.Contains(kinds[:6], provider.FlowOther) || kinds[6] != provider.FlowBank || kinds[7] != provider.FlowOther ||
		balance != 10000-60-2500+15-500+3-7000-7 {
		t.Fatalf("flows: %+v", b.Flows)
	}
	if b, err := ch.Bill(t.Context(), billDay.AddDate(0, 0, -1)); err != nil || len(b.Payments)+len(b.Flows) != 0 {
		t.Fatalf("empty day: %+v %v", b, err)
	}
	if _, err := ch.Bill(t.Context(), billDay.AddDate(0, 0, 1)); err == nil || errors.Is(err, provider.ErrInvalidBill) {
		t.Fatalf("today: %v", err)
	}
	// The merchant chose fewer columns: those that are needed are enough.
	fake.EditBill = func(kind, file string) string {
		if kind != "trade" {
			return file
		}
		return "#支付宝业务明细查询\n#账号：[" + alipaytest.SellerID + "0156]\n#---业务明细列表---\n" +
			"支付宝交易号,商户订单号,业务类型,订单金额（元）,商家实收（元）,退款批次号,服务费（元）,\n" +
			"2026\t,pay_1\t,交易,100.00,99.00,,-0.60,\n#---业务明细列表结束---\n"
	}
	if b, err := ch.Bill(t.Context(), billDay); err != nil || len(b.Payments) != 1 || b.Payments[0].Settled != 9900 || b.Payments[0].OrderID != "pay_1" {
		t.Fatalf("fewer columns: %+v %v", b, err)
	}
}

// TestAccountBillSample reads the details of an account bill as Alipay's
// documentation shows them: https://opendocs.alipay.com/open/03axls.md
func TestAccountBillSample(t *testing.T) {
	fake, ch := billed(t)
	fake.EditBill = func(kind, file string) string {
		if kind == "trade" {
			return file
		}
		return "#支付宝账务明细查询\r\n#账号：[" + alipaytest.SellerID + "0156]\r\n#起始日期：[2026年12月20日 00:00:00]   终止日期：[2026年12月21日 00:00:00]\r\n" +
			"#-----------------------------------------账务明细列表----------------------------------------\r\n" +
			"账务流水号,业务流水号,商户订单号,商品名称,发生时间,对方账号,收入金额（+元）,支出金额（-元）,账户余额（元）,交易渠道,业务类型,备注\r\n" +
			"1001\t,2026\t,pay_1\t,x,2026-12-20 10:00:00,a,0.88,0.00,0.88,支付宝,在线支付,\r\n" +
			"1002\t,2026\t,pay_1\t,x,2026-12-20 10:00:00,a,0.00,-0.01,0.87,支付宝,收费,\r\n" +
			"#-----------------------------------------账务明细列表结束------------------------------------\r\n" +
			"#支出合计：1笔，共-0.01元\r\n#收入合计：1笔，共0.88元\r\n#导出时间：[2026年12月21日 09:00:00]\r\n"
	}
	b, err := ch.Bill(t.Context(), billDay)
	if err != nil || len(b.Flows) != 2 || b.Flows[0].Amount != 88 || b.Flows[1].Amount != -1 || b.Flows[1].ID != "1002" ||
		b.Flows[0].Kind != provider.FlowTrade || b.Flows[1].Kind != provider.FlowFee {
		t.Fatalf("sample: %+v %v", b.Flows, err)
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
	const trade, account = "trade", "signcustomer"
	for name, edit := range map[string]func(string, string) string{
		"half a fen":          replace(trade, "-0.60", "-0.605"),
		"a payment's fee":     replace(trade, "-0.60", "0.60"),
		"a refund's sign":     replace(trade, "-25.00,-25.00", "25.00,25.00"),
		"an amount":           replace(trade, "100.00", "1OO.00"),
		"a kind":              replace(trade, "交易,持续", "其他,持续"),
		"an order":            replace(trade, "pay_1", ""),
		"another account":     replace(trade, alipaytest.SellerID, "2088999999999999"),
		"a column":            replace(trade, "服务费（元）", "费用（元）"),
		"the number":          replace(trade, "交易合计：1笔", "交易合计：2笔"),
		"no end":              replace(trade, "列表结束", "列表"),
		"a row after the end": replace(trade, "#交易合计", "x\n#交易合计"),
		"a field missing":     replace(trade, ",*明(138****0000)", ""),
		"another file":        replace(trade, "业务明细查询", "账务明细查询"),
		"only totals":         replace(trade, "业务明细查询", "业务明细汇总查询"),
		"account: a column":   replace(account, "账务流水号", "流水号"),
		"account: an amount":  replace(account, "-70.00", "-70.01"),
		"account: a sign":     replace(account, "-70.00", "70.00"),
		"account: no ID":      replace(account, "w1", ""),
		"account: no total":   replace(account, "#收入合计", "#合计"),
		"account: the number": replace(account, "收入合计：3笔", "收入合计：4笔"),
	} {
		fake.EditBill = edit
		if b, err := ch.Bill(t.Context(), billDay); !errors.Is(err, provider.ErrInvalidBill) || len(b.Payments)+len(b.Flows) != 0 {
			t.Errorf("%s: %v; want ErrInvalidBill", name, err)
		}
	}
	fake.EditBill = nil
	detail := "#支付宝业务明细查询\n"
	for name, edit := range map[string]func([]byte) []byte{
		"not a zip":     func([]byte) []byte { return []byte("<html>") },
		"cut short":     func(z []byte) []byte { return z[:len(z)/2] },
		"changed":       func(z []byte) []byte { z = bytes.Clone(z); z[len(z)/2] ^= 0xff; return z },
		"empty":         func([]byte) []byte { return alipaytest.Zip(nil) },
		"two of a kind": func([]byte) []byte { return alipaytest.Zip(map[string]string{"a.csv": detail, "b.csv": detail}) },
	} {
		fake.EditFile = edit
		if _, err := ch.Bill(t.Context(), billDay); !errors.Is(err, provider.ErrInvalidBill) {
			t.Errorf("%s: %v; want ErrInvalidBill", name, err)
		}
	}
	fake.EditFile = nil
	for _, base := range []string{"https://evil.example", "https://alipay.com.evil.example", "ftp://dwbillcenter.alipay.com", "http://dwbillcenter.alipay.com:81", "http://a@dwbillcenter.alipay.com", "%"} {
		fake.DownloadBase = base
		if _, err := ch.Bill(t.Context(), billDay); err == nil || !strings.Contains(err.Error(), "UNTRUSTED") {
			t.Errorf("file at %s: %v", base, err)
		}
	}
	// Alipay's http URLs are fetched over https.
	fake.DownloadBase = "http://dwbillcenter.alipay.com"
	cfg := fake.Config()
	var hosts []string
	cfg.HTTP = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodGet {
			hosts = append(hosts, r.URL.Scheme+"://"+r.URL.Host)
			r = r.Clone(r.Context())
			r.URL.Scheme, r.URL.Host = "http", fake.Listener.Addr().String()
		}
		return http.DefaultTransport.RoundTrip(r)
	})}
	ch, err := alipay.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := ch.Bill(t.Context(), billDay); err != nil || len(b.Payments) != 1 ||
		!slices.Equal(hosts, []string{"https://dwbillcenter.alipay.com", "https://dwbillcenter.alipay.com"}) {
		t.Fatalf("at Alipay's host: %+v %v %v", b, hosts, err)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
