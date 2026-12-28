package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/luminyra/till/internal/adapter/alipay"
	"github.com/luminyra/till/internal/adapter/alipay/alipaytest"
	"github.com/luminyra/till/internal/adapter/provider"
	"github.com/luminyra/till/internal/adapter/providers"
	"github.com/luminyra/till/internal/adapter/wechatpay"
	"github.com/luminyra/till/internal/adapter/wechatpay/wechatpaytest"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/till"
)

// keysDir is the keys of every fake of the test process, whose keys are
// set once.
var keysDir string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "china-fake")
	if err != nil {
		panic(err)
	}
	keysDir = filepath.Join(dir, "keys")
	// The keys are the process's from the first fake that signs, so set
	// them before any test, in whatever order the tests run.
	ks, err := loadKeys(keysDir)
	if err == nil {
		err = useKeys(ks)
	}
	if err != nil {
		panic(err)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestParse(t *testing.T) {
	cfg, err := parse(nil, env(nil), io.Discard)
	if err != nil || cfg.addr != ":12112" || cfg.keysDir != "china-fake" || cfg.tillURL != "" || cfg.refundStatus != "SUCCESS" {
		t.Fatalf("defaults: %+v, %v", cfg, err)
	}
	cfg, err = parse([]string{"-public-url", "http://localhost:9"}, env(map[string]string{
		"CHINA_FAKE_TILL_URL": "http://till:8080", "CHINA_FAKE_NOTIFY_DELAY": "1s", "CHINA_FAKE_WECHATPAY_REFUND_STATUS": "PROCESSING",
	}), io.Discard)
	if err != nil || cfg.tillURL != "http://till:8080" || cfg.notifyDelay != time.Second || cfg.refundStatus != "PROCESSING" ||
		cfg.publicURL != "http://localhost:9" {
		t.Fatalf("flags and variables: %+v, %v", cfg, err)
	}
	bad := map[string][]string{
		"public url":    {"-public-url", "localhost"},
		"till url":      {"-till-url", "till:8080"},
		"keys dir":      {"-keys-dir", ""},
		"delay":         {"-notify-delay", "-1s"},
		"refund status": {"-wechatpay-refund-status", "CLOSED"},
		"argument":      {"extra"},
		"unknown flag":  {"-nope"},
	}
	for name, args := range bad {
		if _, err := parse(args, env(nil), io.Discard); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	if _, err := parse(nil, env(map[string]string{"CHINA_FAKE_NOTIFY_DELAY": "soon"}), io.Discard); err == nil {
		t.Error("bad CHINA_FAKE_NOTIFY_DELAY: want an error")
	}
	var help bytes.Buffer
	if _, err := parse([]string{"-h"}, env(nil), &help); err == nil || !strings.Contains(help.String(), "NOT Alipay") {
		t.Errorf("help: %q, %v", help.String(), err)
	}
}

// tillSide is till as the test plays it: the channels that call the fake,
// with the keys and configuration the fake wrote, and the notify
// endpoints.
type tillSide struct {
	t       *testing.T
	ali     *alipay.Channel
	wx      *wechatpay.Channel
	mu      sync.Mutex
	got     []provider.Notification
	failing int
}

func newTillSide(t *testing.T, fakeURL string) *tillSide {
	t.Helper()
	read := func(file string) []byte {
		data, err := os.ReadFile(filepath.Join(keysDir, file))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	appKey, err := provider.ParsePrivateKey(read(alipayAppKeyFile))
	if err != nil {
		t.Fatal(err)
	}
	aliPub, err := provider.ParsePublicKey(read(alipayPublicFile))
	if err != nil {
		t.Fatal(err)
	}
	merchant, err := provider.ParsePrivateKey(read(wechatpayMerchantFile))
	if err != nil {
		t.Fatal(err)
	}
	wxPub, err := provider.ParsePublicKey(read(wechatpayPublicFile))
	if err != nil {
		t.Fatal(err)
	}
	ali, err := alipay.New(alipay.Config{AppID: alipaytest.AppID, SellerID: alipaytest.SellerID, PrivateKey: appKey, PublicKey: aliPub,
		Gateway: fakeURL + "/gateway.do", NotifyURL: "https://till.localhost/alipay/notify", ReturnURL: "https://shop.example/paid",
		Page: true, Wap: true, App: true})
	if err != nil {
		t.Fatal(err)
	}
	wx, err := wechatpay.New(wechatpay.Config{MerchantID: wechatpaytest.MerchantID, AppID: wechatpaytest.AppID,
		JSAPIAppID: wechatpaytest.JSAPIAppID, MiniProgramAppID: wechatpaytest.MiniProgramAppID, MobileAppID: wechatpaytest.MobileAppID, MerchantSerial: wechatpaytest.MerchantSerial, PrivateKey: merchant,
		APIv3Key: wechatpaytest.APIv3Key, PublicKeyID: wechatpaytest.PublicKeyID, PublicKey: wxPub,
		NotifyURL: "https://till.localhost/wechatpay/notify", BaseURL: fakeURL, Native: true, H5: true, JSAPI: true,
		MiniProgram: true, App: true})
	if err != nil {
		t.Fatal(err)
	}
	return &tillSide{t: t, ali: ali, wx: wx}
}

func (s *tillSide) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	defer s.mu.Unlock()
	var ch provider.Channel
	switch r.URL.Path {
	case "/alipay/notify":
		ch = s.ali
	case "/wechatpay/notify":
		ch = s.wx
	default:
		http.NotFound(w, r)
		return
	}
	if s.failing > 0 {
		s.failing--
		ch.Acknowledge(w, io.ErrUnexpectedEOF)
		return
	}
	n, err := ch.ParseNotification(r.Header, body)
	if err == nil {
		s.got = append(s.got, n)
	} else {
		s.t.Errorf("%s: %v", r.URL.Path, err)
	}
	ch.Acknowledge(w, err)
}

// wait waits for a notification of order.
func (s *tillSide) wait(order, typ string) provider.Notification {
	s.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		for _, n := range s.got {
			if n.OrderID == order && n.Type == typ {
				s.mu.Unlock()
				return n
			}
		}
		s.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	s.t.Fatalf("no %s notification of %s", typ, order)
	return provider.Notification{}
}

// start runs the fake until the test ends, posting notifications to
// tillURL.
func start(t *testing.T, tillURL string, extra ...string) string {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	ready := make(chan string, 1)
	done := make(chan error, 1)
	args := append([]string{"-addr", "127.0.0.1:0", "-keys-dir", keysDir, "-till-url", tillURL, "-notify-delay", "0s"}, extra...)
	go func() { done <- run(ctx, args, env(nil), io.Discard, ready) }()
	var addr string
	select {
	case addr = <-ready:
	case err := <-done:
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return "http://" + addr
}

func post(t *testing.T, u string, form url.Values) (int, string) {
	t.Helper()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.PostForm(u, form)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func get(t *testing.T, u string) (int, string) {
	t.Helper()
	resp, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func TestChinaFake(t *testing.T) {
	side := &tillSide{t: t}
	tillServer := httptest.NewServer(side)
	t.Cleanup(tillServer.Close)
	base := start(t, tillServer.URL)
	*side = *newTillSide(t, base)
	ctx := t.Context()

	// Alipay: till signs the cashier's URL; the customer opens it and pays.
	co, err := side.ali.Create(ctx, provider.Order{ID: "pay_a1", Flow: domain.AlipayWap, Amount: 9900, Currency: "CNY", Description: "诊断包"})
	if err != nil {
		t.Fatal(err)
	}
	// Before the cashier opens, Alipay has no trade.
	if tr, err := side.ali.Query(ctx, "pay_a1"); err != nil || tr.Status != provider.TradeNotFound {
		t.Fatalf("before opening: %+v %v", tr, err)
	}
	status, body := get(t, co.RedirectURL)
	if status != http.StatusOK || !strings.Contains(body, "99.00") || !strings.Contains(body, `action="alipay/trades/pay_a1/pay"`) {
		t.Fatalf("cashier: %d %s", status, body)
	}
	if status, body := get(t, base+"/"); status != http.StatusOK || !strings.Contains(body, "pay_a1") {
		t.Fatalf("home: %d %s", status, body)
	}
	status, _ = post(t, base+"/alipay/trades/pay_a1/pay", nil)
	if status != http.StatusSeeOther {
		t.Fatalf("pay: %d", status)
	}
	side.wait("pay_a1", "TRADE_SUCCESS")
	tr, err := side.ali.Query(ctx, "pay_a1")
	if err != nil || tr.Status != provider.TradePaid || tr.Amount != 9900 {
		t.Fatalf("query: %+v %v", tr, err)
	}
	rf, err := side.ali.Refund(ctx, provider.RefundOrder{ID: "re_a1", OrderID: "pay_a1", Amount: 900, Total: 9900, Currency: "CNY"})
	if err != nil || rf.Status != provider.RefundSucceeded {
		t.Fatalf("refund: %+v %v", rf, err)
	}
	if rf, err := side.ali.QueryRefund(ctx, provider.RefundOrder{ID: "re_a1", OrderID: "pay_a1", Amount: 900, Total: 9900, Currency: "CNY"}); err != nil || rf.Status != provider.RefundSucceeded {
		t.Fatalf("refund query: %+v %v", rf, err)
	}
	// Paid again, from the page or the control API, it conflicts.
	if status, _ := post(t, base+"/alipay/trades/pay_a1/pay", nil); status != http.StatusConflict {
		t.Fatalf("paid twice: %d", status)
	}
	if status, _ := post(t, base+"/alipay/trades/nope/pay", nil); status != http.StatusNotFound {
		t.Fatalf("unknown trade: %d", status)
	}
	// A script pays by the redirect URL; till's own close of another trade.
	co2, _ := side.ali.Create(ctx, provider.Order{ID: "pay_a2", Flow: domain.AlipayPage, Amount: 100, Currency: "CNY"})
	if status, body := post(t, base+"/fake/alipay/pay", url.Values{"url": {co2.RedirectURL}}); status != http.StatusOK || !strings.Contains(body, "TRADE_SUCCESS") {
		t.Fatalf("control pay: %d %s", status, body)
	}
	side.wait("pay_a2", "TRADE_SUCCESS")
	if status, _ := post(t, base+"/fake/alipay/pay", url.Values{"url": {"http://x/gateway.do?app_id=1"}}); status != http.StatusBadRequest {
		t.Fatalf("control pay of a forged URL: %d", status)
	}
	if status, _ := post(t, base+"/fake/alipay/trades/pay_a2/pay", nil); status != http.StatusConflict {
		t.Fatalf("control pay twice: %d", status)
	}
	co3, _ := side.ali.Create(ctx, provider.Order{ID: "pay_a3", Flow: domain.AlipayPage, Amount: 100, Currency: "CNY"})
	if status, _ := get(t, co3.RedirectURL); status != http.StatusOK {
		t.Fatal("open a3")
	}
	if err := side.ali.Close(ctx, "pay_a3"); err != nil {
		t.Fatal(err)
	}
	if status, body := post(t, base+"/alipay/trades/pay_a3/pay", nil); status != http.StatusConflict || !strings.Contains(body, "TRADE_CLOSED") {
		t.Fatalf("pay a closed trade: %d %s", status, body)
	}
	if status, _ := get(t, base+"/gateway.do?app_id=x&sign=y"); status != http.StatusBadRequest {
		t.Fatalf("forged cashier: %d", status)
	}

	// An app's signed order, which a script hands over as Alipay's SDK does.
	app, err := side.ali.Create(ctx, provider.Order{ID: "pay_a4", Flow: domain.AlipayApp, Amount: 100, Currency: "CNY", Description: "a/b"})
	if err != nil || app.OrderString == "" {
		t.Fatalf("app: %+v %v", app, err)
	}
	if status, body := post(t, base+"/fake/alipay/pay", url.Values{"order_string": {app.OrderString}}); status != http.StatusOK || !strings.Contains(body, "TRADE_SUCCESS") {
		t.Fatalf("control pay of an app's order: %d %s", status, body)
	}
	side.wait("pay_a4", "TRADE_SUCCESS")
	if status, _ := post(t, base+"/fake/alipay/pay", url.Values{"order_string": {strings.Replace(app.OrderString, "pay_a4", "pay_a5", 1)}}); status != http.StatusBadRequest {
		t.Fatalf("control pay of a tampered order: %d", status)
	}

	// WeChat Pay: Native, H5, JSAPI, Mini Program and app orders.
	if mp, err := side.wx.Create(ctx, provider.Order{ID: "pay_w4", Flow: domain.WeChatMiniProgram, Amount: 100, Currency: "CNY", OpenID: "o2"}); err != nil || mp.JSAPI == nil {
		t.Fatalf("mini program: %+v %v", mp, err)
	}
	if a, err := side.wx.Create(ctx, provider.Order{ID: "pay_w5", Flow: domain.WeChatApp, Amount: 100, Currency: "CNY"}); err != nil || a.WeChatApp == nil {
		t.Fatalf("app: %+v %v", a, err)
	}
	if status, _ := post(t, base+"/fake/wechatpay/orders/pay_w5/pay", nil); status != http.StatusOK {
		t.Fatalf("app pay: %d", status)
	}
	side.wait("pay_w5", "TRANSACTION.SUCCESS")
	if _, err := side.wx.Create(ctx, provider.Order{ID: "pay_w1", Flow: domain.WeChatNative, Amount: 29900, Currency: "CNY"}); err != nil {
		t.Fatal(err)
	}
	h5, err := side.wx.Create(ctx, provider.Order{ID: "pay_w2", Flow: domain.WeChatH5, Amount: 100, Currency: "CNY", ClientIP: "203.0.113.7"})
	// The h5_url is under -public-url, the default here.
	if err != nil || h5.RedirectURL != "http://127.0.0.1:12112/wechatpay/h5/pay_w2" {
		t.Fatalf("h5: %+v %v", h5, err)
	}
	h5.RedirectURL = base + "/wechatpay/h5/pay_w2"
	if js, err := side.wx.Create(ctx, provider.Order{ID: "pay_w3", Flow: domain.WeChatJSAPI, Amount: 100, Currency: "CNY", OpenID: "o1"}); err != nil || js.JSAPI == nil {
		t.Fatalf("jsapi: %+v %v", js, err)
	}
	if status, body := get(t, h5.RedirectURL); status != http.StatusOK || !strings.Contains(body, `action="../orders/pay_w2/pay"`) {
		t.Fatalf("h5 page: %d %s", status, body)
	}
	if status, _ := get(t, base+"/wechatpay/h5/nope"); status != http.StatusNotFound {
		t.Fatal("unknown h5 order")
	}
	if status, body := post(t, base+"/wechatpay/orders/pay_w2/pay", nil); status != http.StatusOK || !strings.Contains(body, "Paid.") {
		t.Fatalf("h5 pay: %d %s", status, body)
	}
	side.wait("pay_w2", "TRANSACTION.SUCCESS")
	if status, _ := post(t, base+"/wechatpay/orders/pay_w2/pay", nil); status != http.StatusConflict {
		t.Fatal("h5 paid twice")
	}
	if status, _ := post(t, base+"/wechatpay/orders/nope/pay", nil); status != http.StatusNotFound {
		t.Fatal("unknown order")
	}
	// Till fails once; the fake retries.
	side.mu.Lock()
	side.failing = 1
	side.mu.Unlock()
	if status, body := post(t, base+"/fake/wechatpay/orders/pay_w1/pay", nil); status != http.StatusOK || !strings.Contains(body, "SUCCESS") {
		t.Fatalf("control pay: %d %s", status, body)
	}
	side.wait("pay_w1", "TRANSACTION.SUCCESS")
	if status, _ := post(t, base+"/fake/wechatpay/orders/nope/pay", nil); status != http.StatusConflict {
		t.Fatal("control pay of an unknown order")
	}
	if tr, err := side.wx.Query(ctx, "pay_w1"); err != nil || tr.Status != provider.TradePaid {
		t.Fatalf("query: %+v %v", tr, err)
	}
	if err := side.wx.Close(ctx, "pay_w3"); err != nil {
		t.Fatal(err)
	}
	rf, err = side.wx.Refund(ctx, provider.RefundOrder{ID: "re_w1", OrderID: "pay_w1", Amount: 100, Total: 29900, Currency: "CNY"})
	if err != nil || rf.Status != provider.RefundSucceeded {
		t.Fatalf("refund: %+v %v", rf, err)
	}
	if n := side.wait("pay_w1", "REFUND.SUCCESS"); n.RefundID != "re_w1" {
		t.Fatalf("refund notification: %+v", n)
	}
	if rf, err := side.wx.QueryRefund(ctx, provider.RefundOrder{ID: "re_w1", OrderID: "pay_w1"}); err != nil || rf.Status != provider.RefundSucceeded {
		t.Fatalf("refund query: %+v %v", rf, err)
	}
	// Refunds made in the consoles, which till did not ask for.
	for _, c := range []struct {
		path, order, typ string
		ch               provider.Channel
		left             string
	}{{"alipay/trades", "pay_a1", "TRADE_SUCCESS", side.ali, "9000"}, {"wechatpay/orders", "pay_w1", "REFUND.SUCCESS", side.wx, "29800"}} {
		u := base + "/fake/" + c.path + "/" + c.order + "/refund"
		for _, amount := range []string{"", "0", "-1", "1.5", "29801"} {
			if status, _ := post(t, u, url.Values{"amount": {amount}}); status != http.StatusConflict {
				t.Fatalf("%s: console refund of %q: %d", c.order, amount, status)
			}
		}
		if status, _ := post(t, base+"/fake/"+c.path+"/nope/refund", url.Values{"amount": {"1"}}); status != http.StatusConflict {
			t.Fatalf("%s: console refund of an unknown trade: %d", c.path, status)
		}
		side.mu.Lock()
		side.got = nil
		side.mu.Unlock()
		if status, body := post(t, u, url.Values{"amount": {"300"}}); status != http.StatusOK {
			t.Fatalf("%s: console refund: %d %s", c.order, status, body)
		}
		n := side.wait(c.order, c.typ)
		if rf, err := c.ch.QueryRefund(ctx, provider.RefundOrder{ID: n.RefundID, OrderID: c.order}); err != nil ||
			n.RefundID == "" || rf.Status != provider.RefundSucceeded || rf.Amount != 300 || rf.OrderID != c.order {
			t.Fatalf("%s: console refund %+v: %+v %v", c.order, n, rf, err)
		}
		if status, _ := post(t, u, url.Values{"amount": {c.left}}); status != http.StatusConflict {
			t.Fatalf("%s: console refund of more than is left: %d", c.order, status)
		}
	}
	if status, body := get(t, base+"/"); status != http.StatusOK || !strings.Contains(body, "pay_w3") || !strings.Contains(body, "CLOSED") {
		t.Fatalf("home: %d %s", status, body)
	}
	if status, body := get(t, base+"/healthz"); status != http.StatusOK || body != "ok\n" {
		t.Fatalf("healthz: %d %q", status, body)
	}
}

func TestKeysAndTillConfig(t *testing.T) {
	// A second start reads the keys the first made, and writes till.toml,
	// which till takes.
	start(t, "")
	start(t, "")
	data, err := os.ReadFile(filepath.Join(keysDir, tillConfigFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "NOT for production") {
		t.Fatalf("till.toml: %s", data)
	}
	file := filepath.Join(t.TempDir(), "till.toml")
	config := `apps = [{ id = "shop", keys = ["till_sk_0123456789abcdefghijklmnopqrstuv"] }]
database = { url = "postgres://till@localhost/till" }
payments = { currencies = ["cny"] }
` + string(data)
	if err := os.WriteFile(file, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	in, _, err := till.ReadOld(file, func(string) (string, bool) { return "", false }, providers.CallbackPath)
	if err != nil || len(in.Channels) != 2 {
		t.Fatalf("%+v, %v", in, err)
	}
	known, err := providers.New(providers.Options{PublicURL: "https://till.localhost"})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range in.Channels {
		values := maps.Clone(c.Plain)
		maps.Copy(values, c.Secrets)
		opened, err := known.Open(c.Provider, values, nil)
		if err != nil {
			t.Fatalf("%s: %v", c.Provider, err)
		}
		if !opened.Bills || !strings.HasPrefix(values["gateway"]+values["base_url"], "http://127.0.0.1:12112") ||
			!opened.Channel.Supports(domain.AlipayApp) && !opened.Channel.Supports(domain.WeChatMiniProgram) {
			t.Fatalf("%s: %+v", c.Provider, c.Plain)
		}
	}
	// Another set of keys is refused in the same process.
	other := filepath.Join(t.TempDir(), "other")
	if err := run(t.Context(), []string{"-addr", "127.0.0.1:0", "-keys-dir", other}, env(nil), io.Discard, nil); err == nil ||
		!strings.Contains(err.Error(), "other keys") {
		t.Fatalf("other keys: %v", err)
	}
	// A key file that is not a key.
	broken := filepath.Join(t.TempDir(), "broken")
	if err := os.MkdirAll(broken, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(broken, alipayKeyFile), []byte("nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), []string{"-keys-dir", broken}, env(nil), io.Discard, nil); err == nil {
		t.Fatal("broken key: want an error")
	}
	if err := run(t.Context(), []string{"-public-url", "x"}, env(nil), io.Discard, nil); err == nil {
		t.Fatal("bad flag: want an error")
	}
}

func TestTarget(t *testing.T) {
	f, err := newFake(config{refundStatus: "SUCCESS", publicURL: "http://fake"}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if got := f.target("https://till.localhost/alipay/notify?x=1"); got != "https://till.localhost/alipay/notify?x=1" {
		t.Fatalf("no till url: %s", got)
	}
	f.cfg.tillURL = "http://till:8080/"
	if got := f.target("https://till.localhost/alipay/notify?x=1"); got != "http://till:8080/alipay/notify?x=1" {
		t.Fatalf("till url: %s", got)
	}
	if got := f.target("%"); got != "%" {
		t.Fatalf("bad url: %s", got)
	}
	// A notification that is never taken is dropped once the retries end.
	f.retries = []time.Duration{time.Millisecond}
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode("fail")
	}))
	defer srv.Close()
	f.cfg.tillURL = ""
	f.post(t.Context(), notice{name: "n", url: srv.URL, alipay: true, make: func() (http.Header, []byte) { return http.Header{}, nil }})
	if calls != 2 {
		t.Fatalf("attempts: %d", calls)
	}
	f.post(t.Context(), notice{name: "n", url: "://bad", make: func() (http.Header, []byte) { return http.Header{}, nil }})
	// A full queue drops.
	f.notices = make(chan notice)
	f.emit(notice{name: "dropped"})
}
