//go:build integration

package till_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/luminyra/cask/casktest"
	paymentv1 "github.com/luminyra/till/api/gen/go/till/payment/v1"
	"github.com/luminyra/till/internal/adapter/alipay/alipaytest"
	"github.com/luminyra/till/internal/adapter/wechatpay/wechatpaytest"
	"github.com/luminyra/till/internal/till"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
)

// TestChinaOnly runs till with Alipay and WeChat Pay and no Stripe, as a
// deployment for China is configured, and pays through both.
func TestChinaOnly(t *testing.T) {
	ali := alipaytest.New()
	t.Cleanup(ali.Close)
	wx := wechatpaytest.New()
	t.Cleanup(wx.Close)
	// The clock starts at noon in China, and moves on to read the day's bills.
	var ahead atomic.Int64
	now := func() time.Time { return time.Now().Add(time.Duration(ahead.Load())) }
	real := time.Now().UTC()
	noon := time.Date(real.Year(), real.Month(), real.Day()+1, 4, 0, 0, 0, time.UTC)
	ahead.Store(int64(noon.Sub(real)))
	ali.Now, wx.Now = now, now
	ali.FeeRate, wx.FeeRate = 60, 60
	dir := t.TempDir()
	write := func(name, content string) string {
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	merchantKey := write("apiclient_key.pem", wechatpaytest.MerchantKeyPEM())
	old := fmt.Sprintf(`apps = [{ id = "shop", keys = [%q], top_up = { currencies = ["cny"], min = 100, max = 100000 } }]

[alipay]
app_id = %q
seller_id = %q
public_key = """%s"""
gateway = %q
notify_url = "https://till.example.cn/alipay/notify"
return_url = "https://shop.example.cn/paid"
flows = ["alipay_page", "alipay_app"]
bills = { enabled = true }

[wechatpay]
mch_id = %q
app_id = %q
jsapi_app_id = %q
mini_program_app_id = %q
mobile_app_id = %q
merchant_serial = %q
private_key_file = %q
public_key_id = %q
public_key = """%s"""
base_url = %q
notify_url = "https://till.example.cn/wechatpay/notify"
flows = ["wechat_native", "wechat_h5", "wechat_mini_program", "wechat_app"]
bills = { enabled = true }
`, tillKey, alipaytest.AppID, alipaytest.SellerID, alipaytest.AlipayPublicKeyPEM(), ali.Gateway(),
		wechatpaytest.MerchantID, wechatpaytest.AppID, wechatpaytest.JSAPIAppID, wechatpaytest.MiniProgramAppID, wechatpaytest.MobileAppID, wechatpaytest.MerchantSerial, merchantKey,
		wechatpaytest.PublicKeyID, wechatpaytest.PublicKeyPEM(), wx.URL)
	env := map[string]string{
		"TILL_SECRETS_KEY":             masterKey,
		"TILL_CHANNELS_ALLOW_NETWORKS": "127.0.0.0/8",
		"TILL_HTTP_PUBLIC_URL":         "https://till.example.cn",
		"TILL_ALIPAY_PRIVATE_KEY":      alipaytest.AppPrivateKeyPEM(),
		"TILL_WECHATPAY_APIV3_KEY":     wechatpaytest.APIv3Key,
		"TILL_DATABASE_URL":            casktest.URL(t, "TILL_TEST_DATABASE_URL"),
		"TILL_HTTP_ADDR":               "127.0.0.1:0",
		"TILL_GRPC_ADDR":               "127.0.0.1:0",
		"TILL_INTERNAL_ADDR":           "127.0.0.1:0",
		"TILL_LIFECYCLE_DRAIN_DELAY":   "0s",
	}
	cfg := imported(t, old, `payments = { currencies = ["cny"] }`, env, now)
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan map[string]net.Addr, 1)
	done := make(chan error, 1)
	var logs bytes.Buffer
	go func() {
		done <- till.Serve(ctx, cfg, till.Options{Log: &logs, Now: now, Started: func(a map[string]net.Addr) { started <- a }})
	}()
	var addrs map[string]net.Addr
	select {
	case addrs = <-started:
	case err := <-done:
		t.Fatalf("till stopped: %v\n%s", err, logs.String())
	case <-time.After(30 * time.Second):
		t.Fatal("till did not start")
	}
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("till: %v", err)
		}
		if t.Failed() {
			t.Log(logs.String())
		}
	})
	conn, err := grpc.NewClient(addrs["grpc"].String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	payments := paymentv1.NewPaymentServiceClient(conn)
	subs := paymentv1.NewSubscriptionServiceClient(conn)
	base := "http://" + addrs["http"].String()
	call := backend(t.Context())
	post := func(path string, header http.Header, body []byte) (int, string) {
		req, _ := http.NewRequest(http.MethodPost, base+path, bytes.NewReader(body))
		maps.Copy(req.Header, header)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		got, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(got)
	}

	// WeChat Pay's Native QR code.
	p, err := payments.CreatePayment(call, &paymentv1.CreatePaymentRequest{CustomerId: "alice", Purpose: paymentv1.Purpose_PURPOSE_ORDER,
		Flow: paymentv1.Flow_FLOW_WECHAT_NATIVE, Amount: 29900, Currency: "CNY", IdempotencyKey: "order-1", Description: "持续优化包"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Provider != paymentv1.Provider_PROVIDER_WECHATPAY || !strings.HasPrefix(p.CodeUrl, "weixin://") || p.ExpireTime == nil ||
		p.Status != paymentv1.PaymentStatus_PAYMENT_STATUS_REQUIRES_PAYMENT {
		t.Fatalf("created %v", p)
	}
	if err := wx.Pay(p.Id); err != nil {
		t.Fatal(err)
	}
	h, body := wx.Notification(p.Id)
	forged := h.Clone()
	forged.Set("Wechatpay-Signature", "AAAA")
	if code, _ := post("/wechatpay/notify", forged, body); code != http.StatusUnauthorized {
		t.Fatalf("forged notification: %d", code)
	}
	if code, got := post("/wechatpay/notify", h, body); code != http.StatusNoContent {
		t.Fatalf("notification: %d %s", code, got)
	}
	got, err := payments.GetPayment(call, &paymentv1.GetPaymentRequest{Id: p.Id})
	if err != nil || got.Status != paymentv1.PaymentStatus_PAYMENT_STATUS_SUCCEEDED || got.ProviderTradeId == "" {
		t.Fatalf("paid: %v %v", got, err)
	}
	rf, err := payments.RefundPayment(call, &paymentv1.RefundPaymentRequest{PaymentId: p.Id, Amount: 100, IdempotencyKey: "r1"})
	if err != nil || rf.ProviderRefundId == "" || rf.Status != paymentv1.RefundStatus_REFUND_STATUS_PENDING {
		t.Fatalf("refund: %v %v", rf, err)
	}

	// JSAPI is turned off in this configuration.
	_, err = payments.CreatePayment(call, &paymentv1.CreatePaymentRequest{CustomerId: "alice", Purpose: paymentv1.Purpose_PURPOSE_ORDER,
		Flow: paymentv1.Flow_FLOW_WECHAT_JSAPI, Amount: 100, Currency: "CNY", IdempotencyKey: "js", PayerOpenid: "o1"})
	wantCode(t, err, codes.FailedPrecondition, "TILL_UNSUPPORTED")

	// Payments in a Mini Program and in mobile apps.
	mini, err := payments.CreatePayment(call, &paymentv1.CreatePaymentRequest{CustomerId: "alice", Purpose: paymentv1.Purpose_PURPOSE_ORDER,
		Flow: paymentv1.Flow_FLOW_WECHAT_MINI_PROGRAM, Amount: 100, Currency: "CNY", IdempotencyKey: "mini", PayerOpenid: "o1"})
	if err != nil || mini.Jsapi.GetAppId() != wechatpaytest.MiniProgramAppID || mini.Jsapi.GetPaySign() == "" {
		t.Fatalf("mini program: %v %v", mini, err)
	}
	app, err := payments.CreatePayment(call, &paymentv1.CreatePaymentRequest{CustomerId: "alice", Purpose: paymentv1.Purpose_PURPOSE_ORDER,
		Flow: paymentv1.Flow_FLOW_WECHAT_APP, Amount: 100, Currency: "CNY", IdempotencyKey: "app"})
	if a := app.GetWechatApp(); err != nil || a.GetAppId() != wechatpaytest.MobileAppID || a.GetPartnerId() != wechatpaytest.MerchantID ||
		a.GetPrepayId() == "" || a.GetPackage() != "Sign=WXPay" || a.GetNonceStr() == "" || a.GetTimeStamp() == "" || a.GetSign() == "" {
		t.Fatalf("app: %v %v", app, err)
	}
	aliApp, err := payments.CreatePayment(call, &paymentv1.CreatePaymentRequest{CustomerId: "alice", Purpose: paymentv1.Purpose_PURPOSE_ORDER,
		Flow: paymentv1.Flow_FLOW_ALIPAY_APP, Amount: 100, Currency: "CNY", IdempotencyKey: "ali-app"})
	if err != nil || aliApp.Flow != paymentv1.Flow_FLOW_ALIPAY_APP {
		t.Fatalf("alipay app: %v %v", aliApp, err)
	}
	if _, err := ali.OpenOrder(aliApp.OrderString); err != nil {
		t.Fatal(err)
	}

	// Alipay's cashier for computers.
	p, err = payments.CreatePayment(call, &paymentv1.CreatePaymentRequest{CustomerId: "alice", Purpose: paymentv1.Purpose_PURPOSE_ORDER,
		Flow: paymentv1.Flow_FLOW_ALIPAY_PAGE, Amount: 8888, Currency: "CNY", IdempotencyKey: "order-2"})
	if err != nil || !strings.HasPrefix(p.RedirectUrl, ali.Gateway()+"?") || p.Provider != paymentv1.Provider_PROVIDER_ALIPAY {
		t.Fatalf("alipay: %v %v", p, err)
	}
	if _, err := ali.Pay(p.RedirectUrl); err != nil {
		t.Fatal(err)
	}
	if code, got := post("/alipay/notify", http.Header{"Content-Type": {"application/x-www-form-urlencoded"}}, []byte("sign_type=RSA2&out_trade_no="+p.Id)); code != http.StatusBadRequest || got != "fail" {
		t.Fatalf("unsigned notification: %d %s", code, got)
	}
	if code, got := post("/alipay/notify", http.Header{"Content-Type": {"application/x-www-form-urlencoded"}}, ali.Notification(p.Id)); code != http.StatusOK || got != "success" {
		t.Fatalf("notification: %d %s", code, got)
	}
	if got, _ := payments.GetPayment(call, &paymentv1.GetPaymentRequest{Id: p.Id}); got.GetStatus() != paymentv1.PaymentStatus_PAYMENT_STATUS_SUCCEEDED {
		t.Fatalf("alipay paid: %v", got)
	}

	// The day after, its bills tell the fees.
	day := noon.Format(time.DateOnly)
	reconcile := func() (r struct {
		Status   string
		Posted   int
		Problems []struct{ Kind, Object string }
	}) {
		resp, err := http.Post("http://"+addrs["internal"].String()+"/reconciliations?day="+day, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		if err := json.NewDecoder(resp.Body).Decode(&r); err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("reconcile: %d %v", resp.StatusCode, err)
		}
		return r
	}
	if r := reconcile(); len(r.Problems) != 2 || r.Problems[0].Kind != "bill_unavailable" {
		t.Fatalf("a day that is not over: %+v", r)
	}
	wx.SetRefundStatus(rf.Id, "SUCCESS")
	ahead.Add(int64(24 * time.Hour))
	if r := reconcile(); r.Status != "ok" || r.Posted != 3 {
		t.Fatalf("bills: %+v", r)
	}
	for id, fee := range map[string]int64{got.Id: 179, p.Id: 53} {
		if q, err := payments.GetPayment(call, &paymentv1.GetPaymentRequest{Id: id}); err != nil || q.Fee != fee {
			t.Fatalf("fee of %s: %d, want %d: %v", id, q.GetFee(), fee, err)
		}
	}

	// No Stripe: its flows, its webhook and subscriptions are not served.
	_, err = payments.CreatePayment(call, &paymentv1.CreatePaymentRequest{CustomerId: "alice", Purpose: paymentv1.Purpose_PURPOSE_ORDER,
		Amount: 100, Currency: "CNY", IdempotencyKey: "stripe"})
	wantCode(t, err, codes.FailedPrecondition, "TILL_UNSUPPORTED")
	_, err = subs.CreateSubscription(call, &paymentv1.CreateSubscriptionRequest{CustomerId: "alice", PlanId: "pro", IdempotencyKey: "s1"})
	wantCode(t, err, codes.FailedPrecondition, "TILL_UNSUPPORTED")
	_, err = subs.ListPlans(call, &paymentv1.ListPlansRequest{})
	wantCode(t, err, codes.FailedPrecondition, "TILL_UNSUPPORTED")
	if code, _ := post("/stripe/webhook", nil, []byte("{}")); code == http.StatusOK {
		t.Fatalf("stripe webhook served: %d", code)
	}
}
