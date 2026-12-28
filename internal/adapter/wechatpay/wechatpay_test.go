package wechatpay_test

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/luminyra/till/internal/adapter/provider"
	"github.com/luminyra/till/internal/adapter/wechatpay"
	"github.com/luminyra/till/internal/adapter/wechatpay/wechatpaytest"
	"github.com/luminyra/till/internal/domain"
)

func read(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("../provider/testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// The vectors were made apart from the code under test: the signatures
// with openssl dgst -sha256 -sign, the ciphertext with Node's aes-256-gcm.
const (
	stamp              = 1797480000
	answer             = `{"code_url":"weixin://wxpay/bizpayurl?pr=abc"}`
	answerSignature    = "kiCTdMkGVzsoTYFS8LG/P2FvUAUefXWDjcCG7U/xRgZXq+xptnbWE3p1Uuj0WAKHe8xrMNfLIRatvgBYsarypilu/ivdVBvqi8AVfUTve2aXqPy3lwVPxRr4mlGKFHbnv5t+lWZgaCsrz40PwQpVWtdBzPxQMoQ8/KLhoigVSvZoQbX3K/Bc3bskj/ShDKgoAszQ9YPj0DkjGCXajgvGYP/wDCNW3ahz458+LlM6KyMR5eUL3vod41EbEN4cQX7REWOhUkvnj9b4sxIUyIAw1D6dU1jRVv7QwHGLvO/yRPdWZxVPb57uDWZIP/yz5V7/KPGvvsGw2oQuwRLVkBdqOg=="
	requestSignature   = "1iscZDX95gCkLnOvxTBCPoHKIs+M3732xHutDC9sAyf+yc5B1Rh+8/+moD1M1ok1z1Tc/QzwkeVJoT47ZLBEkU42WMqLdHaJg3+DyDXVwQPTm5A1rB15+ykgoL+2RnYfvF2zz3/WQd7cr/tf9LXp4FA+EqrIJ1B95xENVye8bUPzjqLJYOKLTw5N2qZziJgDRxq/6HY1xQPUQ2P85gQHhf34T5gkEgL7Ikrq5DZoioDQY3gO8l1A24xq86OpermeaToxmefH+Ww8kie4MeaHKaY7L3GwB74LMWvIskxuw6y8ednx6+R/4mn7mSbxN+WPcWLB1yxJpKzdOs8frBBfcA=="
	resourceCiphertext = "EdmPCL9uFKbB7M9ToNSFvwEbLLF/yjdvI7ycibxDE40YHSZEuDSluY8k/rBeRfG1fhuR5QvLwTH3yG0ReLZmRfql+1aKSaZXtNRaf8ZBOfq9Y9b12NrL6Yl2HaXxketuwgRuLJljpXJY8y+wlCUFJpdrqlfKfHrFfBFjSqZIccHN9iw1BUk1CInP/bowJzN17BvqtSrVbXDGS7WPrvtKOLFNbFPCHlsiQbIZemzH8QiiYlk90HKe"
	resourcePlain      = `{"appid":"wx0000000000000001","mchid":"1900000001","out_trade_no":"pay_01","transaction_id":"4200001","trade_state":"SUCCESS","amount":{"total":8888,"currency":"CNY"}}`
	publicKeyID        = "PUB_KEY_ID_0119000000012026121700000000000001"
)

func vectorChannel(t *testing.T) *wechatpay.Channel {
	t.Helper()
	priv, err := provider.ParsePrivateKey(read(t, "app_private.pem"))
	if err != nil {
		t.Fatal(err)
	}
	pub, err := provider.ParsePublicKey(read(t, "peer_public.pem"))
	if err != nil {
		t.Fatal(err)
	}
	certs, err := provider.ParseCertificates(read(t, "peer_cert.pem"))
	if err != nil {
		t.Fatal(err)
	}
	ch, err := wechatpay.New(wechatpay.Config{MerchantID: "1900000001", AppID: "wx0000000000000001", MerchantSerial: "ABC123",
		PrivateKey: priv, APIv3Key: "0123456789abcdef0123456789ABCDEF", PublicKeyID: publicKeyID, PublicKey: pub,
		PlatformCerts: certs, NotifyURL: "https://till.example/wechatpay/notify", Native: true,
		Now: func() time.Time { return time.Unix(stamp+60, 0) }})
	if err != nil {
		t.Fatal(err)
	}
	return ch
}

func signed(serial, signature string) http.Header {
	h := http.Header{}
	h.Set("Wechatpay-Serial", serial)
	h.Set("Wechatpay-Timestamp", "1797480000")
	h.Set("Wechatpay-Nonce", "nonce-1")
	h.Set("Wechatpay-Signature", signature)
	h.Set("Wechatpay-Signature-Type", wechatpay.SignatureType)
	return h
}

func TestAuthorizationVector(t *testing.T) {
	got, err := vectorChannel(t).Authorization("POST", "/v3/pay/transactions/native", "NONCE0000000000000000000000", stamp, []byte(`{"a":1}`))
	want := `WECHATPAY2-SHA256-RSA2048 mchid="1900000001",nonce_str="NONCE0000000000000000000000",timestamp="1797480000",serial_no="ABC123",signature="` + requestSignature + `"`
	if err != nil || got != want {
		t.Fatalf("Authorization:\n%s\nwant\n%s", got, want)
	}
}

func TestVerifyVector(t *testing.T) {
	ch := vectorChannel(t)
	// By the public key's ID, and by the platform certificate's serial
	// number, in any case.
	for _, serial := range []string{publicKeyID, "7DC9", "7dc9"} {
		if err := ch.Verify(signed(serial, answerSignature), []byte(answer)); err != nil {
			t.Errorf("%s: %v", serial, err)
		}
	}
	cases := map[string]func(http.Header) []byte{
		"body":      func(http.Header) []byte { return []byte(answer + " ") },
		"signature": func(h http.Header) []byte { h.Set("Wechatpay-Signature", "AAAA"); return []byte(answer) },
		"serial":    func(h http.Header) []byte { h.Set("Wechatpay-Serial", "PUB_KEY_ID_OTHER"); return []byte(answer) },
		"nonce":     func(h http.Header) []byte { h.Set("Wechatpay-Nonce", "nonce-2"); return []byte(answer) },
		"no nonce":  func(h http.Header) []byte { h.Del("Wechatpay-Nonce"); return []byte(answer) },
		"type":      func(h http.Header) []byte { h.Set("Wechatpay-Signature-Type", "WECHATPAY2-SM2"); return []byte(answer) },
		"stamp":     func(h http.Header) []byte { h.Set("Wechatpay-Timestamp", "1797480001"); return []byte(answer) },
	}
	for name, change := range cases {
		h := signed(publicKeyID, answerSignature)
		if err := ch.Verify(h, change(h)); err == nil {
			t.Errorf("%s: verified", name)
		}
	}
	// Too old a signature, even a good one, is refused.
	c := configOf(t)
	c.Now = func() time.Time { return time.Unix(stamp, 0).Add(wechatpay.MaxSkew + time.Second) }
	late, err := wechatpay.New(c)
	if err != nil {
		t.Fatal(err)
	}
	if err := late.Verify(signed(publicKeyID, answerSignature), []byte(answer)); err == nil {
		t.Error("a stale signature verified")
	}
}

func configOf(t *testing.T) wechatpay.Config {
	t.Helper()
	priv, _ := provider.ParsePrivateKey(read(t, "app_private.pem"))
	pub, _ := provider.ParsePublicKey(read(t, "peer_public.pem"))
	return wechatpay.Config{MerchantID: "1900000001", AppID: "wx0000000000000001", MerchantSerial: "ABC123", PrivateKey: priv,
		APIv3Key: "0123456789abcdef0123456789ABCDEF", PublicKeyID: publicKeyID, PublicKey: pub, NotifyURL: "https://till.example/n"}
}

func TestDecryptVector(t *testing.T) {
	ch := vectorChannel(t)
	r := wechatpay.Resource{Algorithm: "AEAD_AES_256_GCM", OriginalType: "transaction", Nonce: "fixednonce12",
		AssociatedData: "transaction", Ciphertext: resourceCiphertext}
	plain, err := ch.Decrypt(r)
	if err != nil || string(plain) != resourcePlain {
		t.Fatalf("Decrypt = %s, %v", plain, err)
	}
	for name, change := range map[string]func(*wechatpay.Resource){
		"associated data": func(r *wechatpay.Resource) { r.AssociatedData = "refund" },
		"nonce":           func(r *wechatpay.Resource) { r.Nonce = "fixednonce13" },
		"short nonce":     func(r *wechatpay.Resource) { r.Nonce = "short" },
		"algorithm":       func(r *wechatpay.Resource) { r.Algorithm = "AEAD_SM4_GCM" },
		"ciphertext":      func(r *wechatpay.Resource) { r.Ciphertext = "A" + r.Ciphertext[1:] },
		"base64":          func(r *wechatpay.Resource) { r.Ciphertext = "!" },
	} {
		bad := r
		change(&bad)
		if _, err := ch.Decrypt(bad); err == nil {
			t.Errorf("%s: decrypted", name)
		}
	}
	// A notification of that resource, signed as WeChat Pay signs it: the
	// fake's merchant and APIv3 key are the vector's.
	body, _ := json.Marshal(wechatpay.Notice{ID: "EV-1", EventType: "TRANSACTION.SUCCESS", ResourceType: "encrypt-resource", Resource: r})
	fake := wechatpaytest.New()
	t.Cleanup(fake.Close)
	n, err := fake.Channel().ParseNotification(fake.Sign(body), body)
	if err != nil || n.OrderID != "pay_01" || n.ID != "EV-1" {
		t.Fatalf("notification: %+v %v", n, err)
	}
}

// TestAppParamsVector signs the example of WeChat Pay's documentation, with
// the test key it publishes, and wants the signature it gives:
// https://pay.weixin.qq.com/doc/v3/merchant/4012365340
func TestAppParamsVector(t *testing.T) {
	priv, err := provider.ParsePrivateKey(read(t, "wechatpay_docs_private.pem"))
	if err != nil {
		t.Fatal(err)
	}
	c := configOf(t)
	c.PrivateKey, c.App, c.MobileAppID = priv, true, "wx2421b1c4370ec43b"
	c.Now = func() time.Time { return time.Unix(1554208460, 0) }
	c.Nonce = func() string { return "593BEC0C930BF1AFEB40B4A08C8FB242" }
	ch, err := wechatpay.New(c)
	if err != nil {
		t.Fatal(err)
	}
	p, err := ch.AppParams("wx2421b1c4370ec43b", "wx201410272009395522657a690389285100")
	const want = "gXx9KhTP6IooKV1SuG3OCGlBIgZbKtubCZvnau6khw1iffvNT28IzLbKmztq2xA/RCNbZa1XOsoiuVmAEeTZQicWfhv4P+O4oBRIrx0X9f3cnWFkMBU9alTWs0nyQ1N9fcILOTe0f4kxOhVh+/Xhn5hOiUK7Sz3XA1mcpa3R2NCWf/e+0ow/RDf15iTymOHgDrEkT/gedg/3E0iXfDX3mFicSZhrHESZDOTXcl9RzELREBUFznd/o2NQM99WcL86m23HY0cTy+QGWU4QDmNrbQ9ihmLW71qPb0Cx/d7EQvw/Kyx0A6s64ZQp3hHdcmiRcLnjVXrKCk7LShaCK+lS3Q=="
	if err != nil || p.Sign != want || p.TimeStamp != "1554208460" {
		t.Fatalf("AppParams = %+v, %v", p, err)
	}
	c.MobileAppID = ""
	if _, err := wechatpay.New(c); err == nil {
		t.Error("the app flow without its app ID")
	}
}

func TestOrders(t *testing.T) {
	fake := wechatpaytest.New()
	t.Cleanup(fake.Close)
	ch := fake.Channel()
	ctx := t.Context()
	expires := time.Now().Add(time.Hour)
	co, err := ch.Create(ctx, provider.Order{ID: "pay_n", Flow: domain.WeChatNative, Amount: 29900, Currency: "CNY", Description: "持续优化包", ExpiresAt: expires})
	if err != nil || !strings.HasPrefix(co.CodeURL, "weixin://wxpay/") {
		t.Fatalf("native: %+v %v", co, err)
	}
	co, err = ch.Create(ctx, provider.Order{ID: "pay_h", Flow: domain.WeChatH5, Amount: 100, Currency: "CNY", ClientIP: "::ffff:203.0.113.7"})
	if err != nil || co.RedirectURL == "" {
		t.Fatalf("h5: %+v %v", co, err)
	}
	co, err = ch.Create(ctx, provider.Order{ID: "pay_j", Flow: domain.WeChatJSAPI, Amount: 100, Currency: "CNY", OpenID: "o-1"})
	if err != nil || co.JSAPI == nil {
		t.Fatalf("jsapi: %+v %v", co, err)
	}
	j := co.JSAPI
	if j.AppID != wechatpaytest.JSAPIAppID || j.Package != "prepay_id=wxpay_j" || j.SignType != "RSA" ||
		!provider.Verify(&wechatpaytest.MerchantKey().PublicKey, []byte(j.AppID+"\n"+j.TimeStamp+"\n"+j.NonceStr+"\n"+j.Package+"\n"), j.PaySign) {
		t.Fatalf("jsapi params: %+v", j)
	}
	// A Mini Program's order is JSAPI's, under its own appid.
	co, err = ch.Create(ctx, provider.Order{ID: "pay_m", Flow: domain.WeChatMiniProgram, Amount: 100, Currency: "CNY", OpenID: "o-2"})
	if err != nil || co.JSAPI == nil || co.JSAPI.AppID != wechatpaytest.MiniProgramAppID {
		t.Fatalf("mini program: %+v %v", co, err)
	}
	if o, _ := fake.Order("pay_m"); o.Kind != "jsapi" || o.AppID != wechatpaytest.MiniProgramAppID || o.OpenID != "o-2" {
		t.Fatalf("mini program order: %+v", o)
	}
	co, err = ch.Create(ctx, provider.Order{ID: "pay_p", Flow: domain.WeChatApp, Amount: 100, Currency: "CNY"})
	if err != nil || co.WeChatApp == nil || co.JSAPI != nil {
		t.Fatalf("app: %+v %v", co, err)
	}
	a := co.WeChatApp
	if a.AppID != wechatpaytest.MobileAppID || a.PartnerID != wechatpaytest.MerchantID || a.PrepayID != "wxpay_p" || a.Package != "Sign=WXPay" ||
		!provider.Verify(&wechatpaytest.MerchantKey().PublicKey, []byte(a.AppID+"\n"+a.TimeStamp+"\n"+a.NonceStr+"\n"+a.PrepayID+"\n"), a.Sign) {
		t.Fatalf("app params: %+v", a)
	}
	// Their trades are till's, whichever appid placed them.
	for _, id := range []string{"pay_m", "pay_p"} {
		if err := fake.Pay(id); err != nil {
			t.Fatal(err)
		}
		if tr, err := ch.Query(ctx, id); err != nil || tr.Status != provider.TradePaid {
			t.Fatalf("query %s: %+v %v", id, tr, err)
		}
		h, body := fake.Notification(id)
		if n, err := ch.ParseNotification(h, body); err != nil || n.OrderID != id {
			t.Fatalf("notification %s: %+v %v", id, n, err)
		}
	}
	// Placed again, the same order answers alike.
	if again, err := ch.Create(ctx, provider.Order{ID: "pay_n", Flow: domain.WeChatNative, Amount: 29900, Currency: "CNY"}); err != nil || again.CodeURL == "" {
		t.Fatalf("again: %v", err)
	}
	// With another amount, WeChat Pay refuses.
	if _, err := ch.Create(ctx, provider.Order{ID: "pay_n", Flow: domain.WeChatNative, Amount: 1, Currency: "CNY"}); provider.Rejected(err) == nil {
		t.Fatalf("another amount: %v", err)
	}
	for name, o := range map[string]provider.Order{
		"h5 without ip":           {ID: "x", Flow: domain.WeChatH5, Amount: 1, Currency: "CNY"},
		"jsapi without id":        {ID: "x", Flow: domain.WeChatJSAPI, Amount: 1, Currency: "CNY"},
		"mini program without id": {ID: "x", Flow: domain.WeChatMiniProgram, Amount: 1, Currency: "CNY"},
		"usd":                     {ID: "x", Flow: domain.WeChatNative, Amount: 1, Currency: "USD"},
		"alipay":                  {ID: "x", Flow: domain.AlipayPage, Amount: 1, Currency: "CNY"},
	} {
		if _, err := ch.Create(ctx, o); provider.Rejected(err) == nil {
			t.Errorf("%s: %v", name, err)
		}
	}

	tr, err := ch.Query(ctx, "pay_n")
	if err != nil || tr.Status != provider.TradeUnpaid || tr.Amount != 29900 {
		t.Fatalf("query: %+v %v", tr, err)
	}
	if tr, err := ch.Query(ctx, "pay_none"); err != nil || tr.Status != provider.TradeNotFound {
		t.Fatalf("unknown: %+v %v", tr, err)
	}
	fake.SetState("pay_n", "USERPAYING")
	if tr, _ := ch.Query(ctx, "pay_n"); tr.Status != provider.TradePaying {
		t.Fatalf("paying: %+v", tr)
	}
	fake.SetState("pay_n", "NOTPAY")
	if err := fake.Pay("pay_n"); err != nil {
		t.Fatal(err)
	}
	if tr, err = ch.Query(ctx, "pay_n"); err != nil || tr.Status != provider.TradePaid || tr.ID == "" {
		t.Fatalf("paid: %+v %v", tr, err)
	}
	// Closing a paid order, or one that is not there, is left to Query.
	for _, id := range []string{"pay_n", "pay_none"} {
		if err := ch.Close(ctx, id); err != nil {
			t.Fatalf("close %s: %v", id, err)
		}
	}
	if err := ch.Close(ctx, "pay_h"); err != nil {
		t.Fatal(err)
	}
	if tr, _ := ch.Query(ctx, "pay_h"); tr.Status != provider.TradeClosed {
		t.Fatalf("closed: %+v", tr)
	}

	r := provider.RefundOrder{ID: "re_1", OrderID: "pay_n", Amount: 9900, Total: 29900, Currency: "CNY", Reason: "requested_by_customer"}
	if got, err := ch.QueryRefund(ctx, r); err != nil || got.Status != provider.RefundNotFound {
		t.Fatalf("before: %+v %v", got, err)
	}
	got, err := ch.Refund(ctx, r)
	if err != nil || got.Status != provider.RefundPending || got.ProviderID == "" {
		t.Fatalf("refund: %+v %v", got, err)
	}
	if again, err := ch.Refund(ctx, r); err != nil || again.ProviderID != got.ProviderID {
		t.Fatalf("again: %+v %v", again, err)
	}
	fake.SetRefundStatus("re_1", "SUCCESS")
	if got, err := ch.QueryRefund(ctx, r); err != nil || got.Status != provider.RefundSucceeded || got.Amount != 9900 {
		t.Fatalf("succeeded: %+v %v", got, err)
	}
	// A refunded order is still paid.
	if tr, _ := ch.Query(ctx, "pay_n"); tr.Status != provider.TradePaid || tr.State != "REFUND" {
		t.Fatalf("refunded: %+v", tr)
	}
	fake.SetRefundStatus("re_1", "CLOSED")
	if got, _ := ch.QueryRefund(ctx, r); got.Status != provider.RefundFailed || got.FailureReason == "" {
		t.Fatalf("closed: %+v", got)
	}
	if _, err := ch.Refund(ctx, provider.RefundOrder{ID: "re_2", OrderID: "pay_n", Amount: 30000, Total: 29900, Currency: "CNY"}); provider.Rejected(err) == nil {
		t.Fatalf("too much: %v", err)
	}
	if !slices.Contains(fake.Requests(), "POST /v3/pay/transactions/native") || !slices.Contains(fake.Requests(), "GET /v3/refund/domestic/refunds/re_1") {
		t.Fatalf("requests %v", fake.Requests())
	}
}

func TestAnswers(t *testing.T) {
	fake := wechatpaytest.New()
	t.Cleanup(fake.Close)
	ch := fake.Channel()
	ctx := t.Context()
	fake.Fail("/v3/pay/transactions/out-trade-no/", http.StatusInternalServerError, "SYSTEM_ERROR", 1)
	if _, err := ch.Query(ctx, "pay_1"); err == nil || provider.Rejected(err) != nil {
		t.Fatalf("500: %v", err)
	}
	fake.Fail("/v3/pay/transactions/native", http.StatusTooManyRequests, "FREQUENCY_LIMITED", 1)
	if _, err := ch.Create(ctx, provider.Order{ID: "p", Flow: domain.WeChatNative, Amount: 1, Currency: "CNY"}); err == nil || provider.Rejected(err) != nil {
		t.Fatalf("429: %v", err)
	}
	fake.Fail("/v3/pay/transactions/native", http.StatusBadRequest, "PARAM_ERROR", 1)
	if _, err := ch.Create(ctx, provider.Order{ID: "p", Flow: domain.WeChatNative, Amount: 1, Currency: "CNY"}); provider.Rejected(err) == nil {
		t.Fatalf("400: %v", err)
	}
	fake.Fail("/v3/pay/transactions/native", http.StatusUnauthorized, "SIGN_ERROR", 1)
	if _, err := ch.Create(ctx, provider.Order{ID: "p", Flow: domain.WeChatNative, Amount: 1, Currency: "CNY"}); !provider.KeyRefused(err) || provider.Rejected(err) != nil {
		t.Fatalf("401: %v", err)
	}
	fake.Fail("/v3/refund/domestic/refunds", http.StatusForbidden, "NOT_ENOUGH", 1)
	if _, err := ch.Refund(ctx, provider.RefundOrder{ID: "re", OrderID: "p", Amount: 1, Total: 1, Currency: "CNY"}); provider.Rejected(err) == nil {
		t.Fatalf("403: %v", err)
	}
	// Signed with the platform certificate.
	fake.Certificate = true
	if _, err := ch.Create(ctx, provider.Order{ID: "p", Flow: domain.WeChatNative, Amount: 1, Currency: "CNY"}); err != nil {
		t.Fatalf("certificate: %v", err)
	}
	fake.Certificate = false
	// A channel that trusts another key trusts no answer.
	cfg := fake.Config()
	cfg.PlatformCerts, cfg.PublicKey = nil, &wechatpaytest.MerchantKey().PublicKey
	other, _ := wechatpay.New(cfg)
	if _, err := other.Query(ctx, "p"); err == nil || provider.Rejected(err) != nil {
		t.Fatalf("another key: %v", err)
	}
	// Nor an answer about another merchant's order.
	liar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		body := []byte(`{"appid":"wx_other","mchid":"1900000999","out_trade_no":"p","trade_state":"SUCCESS","amount":{"total":1,"currency":"CNY"}}`)
		maps.Copy(w.Header(), fake.Sign(body))
		_, _ = w.Write(body)
	}))
	t.Cleanup(liar.Close)
	cfg = fake.Config()
	cfg.BaseURL = liar.URL
	lied, _ := wechatpay.New(cfg)
	if _, err := lied.Query(ctx, "p"); err == nil {
		t.Fatal("an answer about another merchant's order")
	}
}

func TestNotifications(t *testing.T) {
	fake := wechatpaytest.New()
	t.Cleanup(fake.Close)
	ch := fake.Channel()
	ctx := t.Context()
	_, _ = ch.Create(ctx, provider.Order{ID: "pay_1", Flow: domain.WeChatNative, Amount: 100, Currency: "CNY"})
	_ = fake.Pay("pay_1")
	h, body := fake.Notification("pay_1")
	n, err := ch.ParseNotification(h, body)
	if err != nil || n.OrderID != "pay_1" || n.Type != "TRANSACTION.SUCCESS" || n.ID == "" {
		t.Fatalf("%+v %v", n, err)
	}
	if _, err := ch.ParseNotification(h, append(body, ' ')); !errors.Is(err, provider.ErrInvalidNotification) {
		t.Fatalf("tampered: %v", err)
	}
	_, _ = ch.Refund(ctx, provider.RefundOrder{ID: "re_1", OrderID: "pay_1", Amount: 100, Total: 100, Currency: "CNY"})
	fake.SetRefundStatus("re_1", "SUCCESS")
	h, body = fake.RefundNotification("re_1")
	if n, err := ch.ParseNotification(h, body); err != nil || n.RefundID != "re_1" || n.OrderID != "pay_1" {
		t.Fatalf("refund: %+v %v", n, err)
	}
	// Another merchant's order, encrypted with the right key.
	plain := []byte(`{"appid":"wx0000000000000001","mchid":"1900000999","out_trade_no":"pay_1","trade_state":"SUCCESS","amount":{"total":100,"currency":"CNY"}}`)
	other, _ := json.Marshal(wechatpay.Notice{ID: "EV-x", EventType: "TRANSACTION.SUCCESS", Resource: wechatpaytest.Encrypt("transaction", plain)})
	if _, err := ch.ParseNotification(fake.Sign(other), other); !errors.Is(err, provider.ErrInvalidNotification) {
		t.Fatalf("another merchant: %v", err)
	}
	rec := httptest.NewRecorder()
	ch.Acknowledge(rec, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatal(rec.Code)
	}
	rec = httptest.NewRecorder()
	ch.Acknowledge(rec, errors.New("down"))
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), `"FAIL"`) {
		t.Fatal(rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	ch.Acknowledge(rec, provider.ErrInvalidNotification)
	if rec.Code != http.StatusUnauthorized {
		t.Fatal(rec.Code)
	}
}

func TestNew(t *testing.T) {
	fake := wechatpaytest.New()
	t.Cleanup(fake.Close)
	for name, change := range map[string]func(*wechatpay.Config){
		"merchant":   func(c *wechatpay.Config) { c.MerchantID = "" },
		"serial":     func(c *wechatpay.Config) { c.MerchantSerial = "" },
		"apiv3":      func(c *wechatpay.Config) { c.APIv3Key = "short" },
		"notify":     func(c *wechatpay.Config) { c.NotifyURL = "" },
		"key id":     func(c *wechatpay.Config) { c.PublicKeyID = "123" },
		"no trusted": func(c *wechatpay.Config) { c.PublicKeyID, c.PublicKey, c.PlatformCerts = "", nil, nil },
	} {
		c := fake.Config()
		change(&c)
		if _, err := wechatpay.New(c); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	c := fake.Config()
	c.Native, c.H5 = false, false
	ch, _ := wechatpay.New(c)
	if ch.Supports(domain.WeChatNative) || ch.Supports(domain.WeChatH5) || !ch.Supports(domain.WeChatJSAPI) || ch.Provider() != domain.WeChatPay {
		t.Fatal("Supports")
	}
}
