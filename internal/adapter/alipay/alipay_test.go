package alipay_test

import (
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/luminyra/till/internal/adapter/alipay"
	"github.com/luminyra/till/internal/adapter/alipay/alipaytest"
	"github.com/luminyra/till/internal/adapter/provider"
	"github.com/luminyra/till/internal/domain"
)

func key(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("../provider/testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// Signed with openssl dgst -sha256 -sign, apart from the code under test.
const (
	requestSignature      = "Uh3z2+O1Ib1OBnzPr14oKilwRq16eLzUYIYtlFZqhCNaj8YKDdW/XMTZclntbxAr7pfS7ySaFEdSoECj/8pkWJkZ/OixW4n5dRtdzX8PlXy+XCulgsN/OMZb9kShpFHusWj9mHPuqcfLPSmdOCHQwsPq11M/Af0Y2tuB7YC1K6MQji7fhuzeeCVSsCyBSb9jLBzC0n8ggUPhooJ696HUXALwG6UzOfqCMmQeIssa/Xr46fwVlV0+G/uaIwZ87Yj8gSnGpGHCB9rLenKxJYsypXQdLllABPon/B7SCg2PnP4npjgUwkxEYkRA+7LB/qYAjZ32sgqHEExyP6Nf4X4ovA=="
	notificationSignature = "oRsjIRu18cFL8rFwWNIPwp9KLXU80zlIoKyqMY1Q4Qyekvx1WXiV/oClUUYvF70Wv26OkRVth88tCohS7FYy+8cQpgt7TFgE05HpsyiXV3aU+QSdxj2NgCS277wMIXmRV0djXBLNvN8pE2uW1cZ0eeViQa9C/CQHq1LhBcxgFEbytXeAU1+TkNi8lWkvCadG4PqQtqRHK1RyJWdZtBYkVRReNHsG1Ya5TUCICPHG5+KRE0iHyVr3+avDRWl4AQDS+o6Njp+Zbr2p6eZK4dRLcqce5qHrEzfMqkLHSz3o4alpHwfeKtcXKlL5ffe8dEE6auGFaaXLlsbvoFfz1F6KJg=="
)

func TestSignContentVector(t *testing.T) {
	v := url.Values{
		"app_id": {"2021000000000001"}, "method": {"alipay.trade.query"}, "charset": {"utf-8"}, "sign_type": {"RSA2"},
		"timestamp": {"2026-12-17 10:00:00"}, "version": {"1.0"}, "biz_content": {`{"out_trade_no":"pay_01","total_amount":"88.88"}`},
		"empty": {""}, "sign": {"ignored"},
	}
	want := `app_id=2021000000000001&biz_content={"out_trade_no":"pay_01","total_amount":"88.88"}&charset=utf-8&method=alipay.trade.query&sign_type=RSA2&timestamp=2026-12-17 10:00:00&version=1.0`
	if got := string(alipay.SignContent(v, false)); got != want {
		t.Fatalf("SignContent:\n%s\nwant\n%s", got, want)
	}
	priv, err := provider.ParsePrivateKey(key(t, "app_private.pem"))
	if err != nil {
		t.Fatal(err)
	}
	if sig, err := provider.Sign(priv, alipay.SignContent(v, false)); err != nil || sig != requestSignature {
		t.Fatalf("RSA2 signature differs from openssl's: %v", err)
	}
	// A notification's sign_type is not signed.
	if strings.Contains(string(alipay.SignContent(v, true)), "sign_type") {
		t.Fatal("notification content has sign_type")
	}
}

func vectorChannel(t *testing.T, public string) *alipay.Channel {
	t.Helper()
	priv, err := provider.ParsePrivateKey(key(t, "app_private.pem"))
	if err != nil {
		t.Fatal(err)
	}
	pub, err := provider.ParsePublicKey(key(t, public))
	if err != nil {
		t.Fatal(err)
	}
	ch, err := alipay.New(alipay.Config{AppID: "2021000000000001", SellerID: "2088000000000001", PrivateKey: priv, PublicKey: pub,
		NotifyURL: "https://till.example/alipay/notify", Page: true})
	if err != nil {
		t.Fatal(err)
	}
	return ch
}

func TestNotificationVector(t *testing.T) {
	ch := vectorChannel(t, "peer_public.pem")
	form := url.Values{
		"app_id": {"2021000000000001"}, "notify_id": {"n1"}, "out_trade_no": {"pay_01"}, "seller_id": {"2088000000000001"},
		"total_amount": {"88.88"}, "trade_no": {"2026121722001"}, "trade_status": {"TRADE_SUCCESS"}, "sign_type": {"RSA2"},
		"sign": {notificationSignature},
	}
	n, err := ch.ParseNotification(nil, []byte(form.Encode()))
	if err != nil || n.OrderID != "pay_01" || n.ID != "n1" || n.Type != "TRADE_SUCCESS" {
		t.Fatalf("ParseNotification = %+v, %v", n, err)
	}
	// The certificate of the same key verifies alike.
	if _, err := vectorChannel(t, "peer_cert.pem").ParseNotification(nil, []byte(form.Encode())); err != nil {
		t.Fatalf("certificate mode: %v", err)
	}
	tampered := map[string]func(url.Values){
		"amount":    func(v url.Values) { v.Set("total_amount", "0.01") },
		"signature": func(v url.Values) { v.Set("sign", "AAAA") },
		"sign type": func(v url.Values) { v.Set("sign_type", "RSA") },
		"twice":     func(v url.Values) { v.Add("out_trade_no", "pay_02") },
	}
	for name, change := range tampered {
		v := url.Values{}
		for k, vs := range form {
			v[k] = slices.Clone(vs)
		}
		change(v)
		if _, err := ch.ParseNotification(nil, []byte(v.Encode())); !errors.Is(err, provider.ErrInvalidNotification) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Signed by the application's key, not Alipay's.
	if _, err := vectorChannel(t, "app_public.pem").ParseNotification(nil, []byte(form.Encode())); !errors.Is(err, provider.ErrInvalidNotification) {
		t.Errorf("another key: %v", err)
	}
}

func TestAppOrder(t *testing.T) {
	fake := alipaytest.New()
	t.Cleanup(fake.Close)
	ch := fake.Channel()
	co, err := ch.Create(t.Context(), provider.Order{ID: "pay_app", Flow: domain.AlipayApp, Amount: 29900, Currency: "CNY",
		Description: "A/B = C&D 包", ReturnURL: "https://shop.example/x", ExpiresAt: time.Now().Add(time.Hour)})
	if err != nil || co.RedirectURL != "" {
		t.Fatalf("app: %+v %v", co, err)
	}
	q, err := url.ParseQuery(co.OrderString)
	if err != nil {
		t.Fatal(err)
	}
	var biz map[string]string
	_ = json.Unmarshal([]byte(q.Get("biz_content")), &biz)
	if q.Get("method") != "alipay.trade.app.pay" || biz["product_code"] != "QUICK_MSECURITY_PAY" || biz["subject"] != "A B   C D 包" ||
		biz["total_amount"] != "299.00" || q.Has("return_url") || q.Get("notify_url") == "" {
		t.Fatalf("order: %v %v", q, biz)
	}
	// Alipay takes the order as it is, and no other.
	if _, err := fake.OpenOrder(strings.Replace(co.OrderString, "299.00", "0.01", 1)); err == nil {
		t.Error("a tampered order was taken")
	}
	if tr, err := fake.OpenOrder(co.OrderString); err != nil || tr.Amount != 29900 {
		t.Fatalf("open: %+v %v", tr, err)
	}
	page, err := ch.Create(t.Context(), provider.Order{ID: "pay_page", Flow: domain.AlipayPage, Amount: 1, Currency: "CNY"})
	if err != nil {
		t.Fatal(err)
	}
	_, query, _ := strings.Cut(page.RedirectURL, "?")
	if _, err := fake.OpenOrder(query); err == nil {
		t.Error("a cashier's URL was taken as an app's order")
	}
	// Turned off, the flow is refused.
	cfg := fake.Config()
	cfg.App = false
	off, err := alipay.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := off.Create(t.Context(), provider.Order{ID: "x", Flow: domain.AlipayApp, Amount: 1, Currency: "CNY"}); provider.Rejected(err) == nil {
		t.Errorf("turned off: %v", err)
	}
}

func TestCashier(t *testing.T) {
	fake := alipaytest.New()
	t.Cleanup(fake.Close)
	fake.Now = func() time.Time { return time.Date(2026, 12, 17, 2, 0, 0, 0, time.UTC) }
	ch := fake.Channel()
	if ch.Provider() != domain.Alipay || !ch.Supports(domain.AlipayPage) || !ch.Supports(domain.AlipayWap) || ch.Supports(domain.WeChatH5) {
		t.Fatal("Supports")
	}
	expires := time.Date(2026, 12, 17, 4, 0, 0, 0, time.UTC)
	for flow, method := range map[domain.Flow]string{domain.AlipayPage: "alipay.trade.page.pay", domain.AlipayWap: "alipay.trade.wap.pay"} {
		co, err := ch.Create(t.Context(), provider.Order{ID: "pay_" + string(flow), Flow: flow, Amount: 29900, Currency: "CNY",
			Description: "持续优化包", CancelURL: "https://shop.example/quit", ExpiresAt: expires})
		if err != nil {
			t.Fatal(err)
		}
		u, _ := url.Parse(co.RedirectURL)
		q := u.Query()
		var biz map[string]string
		_ = json.Unmarshal([]byte(q.Get("biz_content")), &biz)
		if q.Get("method") != method || q.Get("notify_url") != "https://till.example/alipay/notify" || q.Get("return_url") != "https://shop.example/paid" ||
			biz["total_amount"] != "299.00" || biz["time_expire"] != "2026-12-17 12:00:00" || biz["subject"] != "持续优化包" ||
			!provider.Verify(&alipaytest.AppPrivateKey().PublicKey, alipay.SignContent(q, false), q.Get("sign")) {
			t.Fatalf("%s: %v %v", flow, q, biz)
		}
		if (biz["quit_url"] == "https://shop.example/quit") != (flow == domain.AlipayWap) {
			t.Fatalf("%s: quit_url %q", flow, biz["quit_url"])
		}
	}
	if _, err := ch.Create(t.Context(), provider.Order{ID: "x", Flow: domain.AlipayPage, Amount: 100, Currency: "USD"}); provider.Rejected(err) == nil {
		t.Fatalf("USD: %v", err)
	}
	off := fake.Config()
	off.Wap = false
	offCh, _ := alipay.New(off)
	if _, err := offCh.Create(t.Context(), provider.Order{ID: "x", Flow: domain.AlipayWap, Amount: 100, Currency: "CNY"}); provider.Rejected(err) == nil {
		t.Fatalf("wap off: %v", err)
	}
}

func TestTradeLifecycle(t *testing.T) {
	fake := alipaytest.New()
	t.Cleanup(fake.Close)
	ch := fake.Channel()
	ctx := t.Context()
	tr, err := ch.Query(ctx, "pay_1")
	if err != nil || tr.Status != provider.TradeNotFound {
		t.Fatalf("before the cashier: %+v %v", tr, err)
	}
	co, _ := ch.Create(ctx, provider.Order{ID: "pay_1", Flow: domain.AlipayPage, Amount: 8888, Currency: "CNY"})
	if _, err := fake.Open(co.RedirectURL); err != nil {
		t.Fatal(err)
	}
	if tr, err = ch.Query(ctx, "pay_1"); err != nil || tr.Status != provider.TradeUnpaid || tr.Amount != 8888 {
		t.Fatalf("opened: %+v %v", tr, err)
	}
	if _, err := fake.Pay(co.RedirectURL); err != nil {
		t.Fatal(err)
	}
	if tr, err = ch.Query(ctx, "pay_1"); err != nil || tr.Status != provider.TradePaid || tr.ID == "" || tr.Currency != "CNY" {
		t.Fatalf("paid: %+v %v", tr, err)
	}
	// Closing a paid trade is left to Query.
	if err := ch.Close(ctx, "pay_1"); err != nil {
		t.Fatal(err)
	}
	if err := ch.Close(ctx, "pay_none"); err != nil {
		t.Fatal(err)
	}
	r := provider.RefundOrder{ID: "re_1", OrderID: "pay_1", Amount: 1000, Total: 8888, Currency: "CNY", Reason: "requested_by_customer"}
	if got, err := ch.QueryRefund(ctx, r); err != nil || got.Status != provider.RefundNotFound {
		t.Fatalf("refund before: %+v %v", got, err)
	}
	got, err := ch.Refund(ctx, r)
	if err != nil || got.Status != provider.RefundSucceeded || got.ProviderID != tr.ID {
		t.Fatalf("refund: %+v %v", got, err)
	}
	// Asked again under the same out_request_no, it refunds nothing more.
	if again, err := ch.Refund(ctx, r); err != nil || again.Status != provider.RefundPending {
		t.Fatalf("refund again: %+v %v", again, err)
	}
	if got, err := ch.QueryRefund(ctx, r); err != nil || got.Status != provider.RefundSucceeded || got.Amount != 1000 {
		t.Fatalf("refund query: %+v %v", got, err)
	}
	if _, err := ch.Refund(ctx, provider.RefundOrder{ID: "re_2", OrderID: "pay_1", Amount: 8000, Currency: "CNY"}); provider.Rejected(err) == nil {
		t.Fatalf("too much: %v", err)
	}
	if want := []string{"alipay.trade.query", "alipay.trade.query", "alipay.trade.query", "alipay.trade.close", "alipay.trade.close",
		"alipay.trade.fastpay.refund.query", "alipay.trade.refund", "alipay.trade.refund", "alipay.trade.fastpay.refund.query", "alipay.trade.refund"}; !slices.Equal(fake.Requests(), want) {
		t.Fatalf("requests %v", fake.Requests())
	}
	// A trade not paid is closed.
	co, _ = ch.Create(ctx, provider.Order{ID: "pay_2", Flow: domain.AlipayWap, Amount: 100, Currency: "CNY"})
	_, _ = fake.Open(co.RedirectURL)
	if err := ch.Close(ctx, "pay_2"); err != nil {
		t.Fatal(err)
	}
	if tr, _ := ch.Query(ctx, "pay_2"); tr.Status != provider.TradeClosed {
		t.Fatalf("closed: %+v", tr)
	}
}

func TestAnswers(t *testing.T) {
	fake := alipaytest.New()
	t.Cleanup(fake.Close)
	ch := fake.Channel()
	ctx := t.Context()
	fake.Fail("alipay.trade.query", "", 1)
	if _, err := ch.Query(ctx, "pay_1"); err == nil || provider.Rejected(err) != nil {
		t.Fatalf("503: %v", err)
	}
	fake.Fail("alipay.trade.query", "ACQ.SYSTEM_ERROR", 1)
	if _, err := ch.Query(ctx, "pay_1"); err == nil || provider.Rejected(err) != nil {
		t.Fatalf("system error: %v", err)
	}
	fake.Fail("alipay.trade.refund", "ACQ.TRADE_HAS_CLOSE", 1)
	if _, err := ch.Refund(ctx, provider.RefundOrder{ID: "re", OrderID: "pay_1", Amount: 1}); provider.Rejected(err) == nil ||
		provider.Rejected(err).Code != "ACQ.TRADE_HAS_CLOSE" {
		t.Fatalf("business error: %v", err)
	}
	// An answer Alipay did not sign is not trusted.
	fake.Unsigned = true
	if _, err := ch.Query(ctx, "pay_1"); err == nil || provider.Rejected(err) != nil {
		t.Fatalf("unsigned: %v", err)
	}
	fake.Unsigned = false
	// Nor one signed by another key.
	cfg := fake.Config()
	cfg.PublicKey = &alipaytest.AppPrivateKey().PublicKey
	other, _ := alipay.New(cfg)
	if _, err := other.Query(ctx, "pay_1"); err == nil || provider.Rejected(err) != nil {
		t.Fatalf("another key: %v", err)
	}
	// Nor an answer about another order or seller.
	liar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		raw := `{"code":"10000","msg":"Success","out_trade_no":"pay_other","trade_no":"1","trade_status":"TRADE_SUCCESS","total_amount":"1.00"}`
		sig, _ := provider.Sign(alipaytest.AlipayPrivateKey(), []byte(raw))
		_, _ = w.Write([]byte(`{"alipay_trade_query_response":` + raw + `,"sign":"` + sig + `"}`))
	}))
	t.Cleanup(liar.Close)
	cfg = fake.Config()
	cfg.Gateway = liar.URL
	lied, _ := alipay.New(cfg)
	if _, err := lied.Query(ctx, "pay_1"); err == nil {
		t.Fatal("an answer about another order")
	}
}

// Only REFUND_SUCCESS is a refund that was made.
func TestQueryRefundStatus(t *testing.T) {
	fake := alipaytest.New()
	t.Cleanup(fake.Close)
	for answer, want := range map[string]provider.RefundStatus{
		`"out_request_no":"re_1","refund_amount":"1.00","refund_status":"REFUND_SUCCESS"`: provider.RefundSucceeded,
		`"out_request_no":"re_1","refund_amount":"1.00"`:                                  provider.RefundNotFound,
		`"out_request_no":"re_2","refund_amount":"1.00","refund_status":"REFUND_SUCCESS"`: provider.RefundNotFound,
		`"trade_no":"1"`: provider.RefundNotFound,
	} {
		gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			raw := `{"code":"10000","msg":"Success","out_trade_no":"pay_1",` + answer + `}`
			sig, _ := provider.Sign(alipaytest.AlipayPrivateKey(), []byte(raw))
			_, _ = w.Write([]byte(`{"alipay_trade_fastpay_refund_query_response":` + raw + `,"sign":"` + sig + `"}`))
		}))
		cfg := fake.Config()
		cfg.Gateway = gateway.URL
		ch, err := alipay.New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		got, err := ch.QueryRefund(t.Context(), provider.RefundOrder{ID: "re_1", OrderID: "pay_1"})
		if err != nil || got.Status != want {
			t.Errorf("%s: %+v %v; want %v", answer, got, err, want)
		}
		if want == provider.RefundSucceeded && (got.Amount != 100 || got.OrderID != "pay_1") {
			t.Errorf("%s: %+v", answer, got)
		}
		gateway.Close()
	}
}

func TestNotification(t *testing.T) {
	fake := alipaytest.New()
	t.Cleanup(fake.Close)
	ch := fake.Channel()
	co, _ := ch.Create(t.Context(), provider.Order{ID: "pay_1", Flow: domain.AlipayPage, Amount: 100, Currency: "CNY"})
	_, _ = fake.Pay(co.RedirectURL)
	body := fake.Notification("pay_1")
	n, err := ch.ParseNotification(nil, body)
	if err != nil || n.OrderID != "pay_1" || n.Type != "TRADE_SUCCESS" || n.ID == "" {
		t.Fatalf("%+v %v", n, err)
	}
	// Of another application or seller.
	for k, v := range map[string]string{"app_id": "2021999", "seller_id": "2088999"} {
		form, _ := url.ParseQuery(string(body))
		form.Set(k, v)
		if _, err := ch.ParseNotification(nil, []byte(alipaytest.Sign(form).Encode())); !errors.Is(err, provider.ErrInvalidNotification) {
			t.Errorf("%s: %v", k, err)
		}
	}
	rec := httptest.NewRecorder()
	ch.Acknowledge(rec, nil)
	if rec.Body.String() != "success" {
		t.Fatal(rec.Body.String())
	}
	rec = httptest.NewRecorder()
	ch.Acknowledge(rec, provider.ErrInvalidNotification)
	if rec.Body.String() != "fail" || rec.Code != http.StatusBadRequest {
		t.Fatal(rec.Body.String())
	}
	rec = httptest.NewRecorder()
	ch.Acknowledge(rec, errors.New("database down"))
	if rec.Code != http.StatusInternalServerError {
		t.Fatal(rec.Code)
	}
}

func TestNew(t *testing.T) {
	cfg := alipaytest.New().Config()
	for name, change := range map[string]func(*alipay.Config){
		"app":       func(c *alipay.Config) { c.AppID = "" },
		"keys":      func(c *alipay.Config) { c.PublicKey = nil },
		"cert mode": func(c *alipay.Config) { c.AppCertSN = "x" },
		"notify":    func(c *alipay.Config) { c.NotifyURL = "" },
		"gateway":   func(c *alipay.Config) { c.Gateway = "::" },
	} {
		c := cfg
		change(&c)
		if _, err := alipay.New(c); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestCertSN(t *testing.T) {
	cert := &x509.Certificate{Issuer: pkix.Name{CommonName: "Ant Financial Certification Authority Class 2 R1", Organization: []string{"Ant Financial"}, Country: []string{"CN"}},
		SerialNumber: big.NewInt(4049), SignatureAlgorithm: x509.SHA256WithRSA}
	// md5("CN=Ant Financial Certification Authority Class 2 R1,O=Ant Financial,C=CN4049")
	if got := alipay.CertSN(cert); got != "84b396657d7274430db57512da95904d" {
		t.Fatalf("CertSN = %q", got)
	}
	ec := &x509.Certificate{Issuer: cert.Issuer, SerialNumber: big.NewInt(1), SignatureAlgorithm: x509.ECDSAWithSHA256}
	if got := alipay.RootCertSN([]*x509.Certificate{cert, ec, cert}); got != alipay.CertSN(cert)+"_"+alipay.CertSN(cert) {
		t.Fatalf("RootCertSN = %q", got)
	}
}
