package providers

import (
	"encoding/pem"
	"errors"
	"maps"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"crypto/x509"

	"github.com/luminyra/conf/stored"
	"github.com/luminyra/resil"
	"github.com/luminyra/till/internal/adapter/alipay/alipaytest"
	"github.com/luminyra/till/internal/adapter/appstore"
	"github.com/luminyra/till/internal/adapter/appstore/appstoretest"
	"github.com/luminyra/till/internal/adapter/provider"
	"github.com/luminyra/till/internal/adapter/stripe"
	"github.com/luminyra/till/internal/adapter/stripe/stripetest"
	"github.com/luminyra/till/internal/adapter/wechatpay/wechatpaytest"
	"github.com/luminyra/till/internal/domain"
)

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func pemOf(kind string, der []byte) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}))
}

func local(t *testing.T) *Providers {
	t.Helper()
	p, err := New(Options{
		Allow: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}, PublicURL: "https://till.example/",
		Retry: func(string) resil.Retry { return resil.Retry{Attempts: 1} },
	})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func with(m map[string]string, pairs ...string) map[string]string {
	m = maps.Clone(m)
	for i := 0; i < len(pairs); i += 2 {
		m[pairs[i]] = pairs[i+1]
	}
	return m
}

func stripeValues(base string) map[string]string {
	return map[string]string{"secret_key": stripetest.SecretKey, "webhook_secret": "whsec_new", "base_url": base}
}

func alipayValues(gateway string) map[string]string {
	return map[string]string{
		"app_id": alipaytest.AppID, "seller_id": alipaytest.SellerID, "gateway": gateway,
		"private_key": pemOf("PRIVATE KEY", must(x509.MarshalPKCS8PrivateKey(alipaytest.AppPrivateKey()))),
		"public_key":  pemOf("PUBLIC KEY", must(x509.MarshalPKIXPublicKey(alipaytest.AlipayPublicKey()))),
	}
}

func wechatValues(base string) map[string]string {
	return map[string]string{
		"mch_id": wechatpaytest.MerchantID, "app_id": wechatpaytest.AppID, "merchant_serial": wechatpaytest.MerchantSerial,
		"apiv3_key": wechatpaytest.APIv3Key, "public_key_id": wechatpaytest.PublicKeyID, "base_url": base,
		"private_key": pemOf("PRIVATE KEY", must(x509.MarshalPKCS8PrivateKey(wechatpaytest.MerchantKey()))),
		"public_key":  pemOf("PUBLIC KEY", must(x509.MarshalPKIXPublicKey(wechatpaytest.PublicKey()))),
	}
}

func appStoreValues(s *appstoretest.Server) map[string]string {
	return map[string]string{
		"issuer_id": appstoretest.IssuerID, "key_id": appstoretest.KeyID, "environment": "sandbox", "base_url": s.URL,
		"private_key": string(appstoretest.KeyPEM(s.Key)), "root_cert": pemOf("CERTIFICATE", s.Root.Cert.Raw),
	}
}

func TestVerify(t *testing.T) {
	p, ctx := local(t), t.Context()
	fs, fa, fw, fp := stripetest.New(), alipaytest.New(), wechatpaytest.New(), appstoretest.New()
	for _, closer := range []func(){fs.Close, fa.Close, fw.Close, fp.Close} {
		t.Cleanup(closer)
	}
	apps := []appstore.App{{BundleID: appstoretest.BundleID, AppleID: appstoretest.AppleID}}
	for _, tt := range []struct {
		of     domain.Provider
		values map[string]string
		id     string
	}{
		{domain.Stripe, stripeValues(fs.URL), stripetest.AccountID},
		{domain.Alipay, alipayValues(fa.Gateway()), alipaytest.AppID},
		{domain.WeChatPay, wechatValues(fw.URL), wechatpaytest.MerchantID},
		{domain.AppStore, appStoreValues(fp), appstoretest.IssuerID},
	} {
		o, err := p.Open(tt.of, tt.values, apps)
		if err != nil {
			t.Fatalf("%s: %v", tt.of, err)
		}
		a, err := o.Verify(ctx)
		if err != nil || a.ID != tt.id || a.Live || !a.Simulated {
			t.Errorf("%s: account %+v, %v", tt.of, a, err)
		}
	}
	for _, r := range fs.Requests() {
		if r.Method != http.MethodGet {
			t.Errorf("the check changed something at Stripe: %s %s", r.Method, r.Path)
		}
	}
	if len(fw.Orders()) != 0 {
		t.Error("the check made an order")
	}

	// Keys that the providers do not take.
	o := must(p.Open(domain.Stripe, with(stripeValues(fs.URL), "secret_key", "sk_test_other"), nil))
	if _, err := o.Verify(ctx); err == nil || !func() bool { e, ok := errors.AsType[*stripe.Error](err); return ok && e.KeyRefused() }() {
		t.Errorf("another key of Stripe: %v", err)
	}
	fs.Live = true
	o = must(p.Open(domain.Stripe, stripeValues(fs.URL), nil))
	if _, err := o.Verify(ctx); !errors.Is(err, ErrKeyMode) {
		t.Errorf("a test key of live mode: %v", err)
	}
	fw.Fail("/v3/pay/transactions/out-trade-no/", http.StatusUnauthorized, "SIGN_ERROR", 1)
	o = must(p.Open(domain.WeChatPay, wechatValues(fw.URL), nil))
	if _, err := o.Verify(ctx); !provider.KeyRefused(err) {
		t.Errorf("a refused signature of WeChat Pay: %v", err)
	}
	o = must(p.Open(domain.AppStore, appStoreValues(fp), nil))
	if _, err := o.Verify(ctx); !errors.Is(err, ErrNoApp) {
		t.Errorf("the App Store without an app: %v", err)
	}
	fp.Fail(http.StatusUnauthorized, 0, nil)
	o = must(p.Open(domain.AppStore, appStoreValues(fp), apps))
	if _, err := o.Verify(ctx); !provider.KeyRefused(err) {
		t.Errorf("a refused key of the App Store: %v", err)
	}
}

// Without leave, no internal address is called, whatever an operator enters.
func TestInternalNetworks(t *testing.T) {
	fake := stripetest.New()
	t.Cleanup(fake.Close)
	p, err := New(Options{Retry: func(string) resil.Retry { return resil.Retry{Attempts: 1} }})
	if err != nil {
		t.Fatal(err)
	}
	o := must(p.Open(domain.Stripe, stripeValues(fake.URL), nil))
	if _, err := o.Verify(t.Context()); err == nil || len(fake.Requests()) != 0 {
		t.Errorf("called the loopback address: %v", err)
	}
}

// Whether real money moves is told from the address, before anybody is asked.
func TestLive(t *testing.T) {
	p := local(t)
	for _, tt := range []struct {
		of              domain.Provider
		values          map[string]string
		live, simulated bool
	}{
		{domain.Alipay, alipayValues(""), true, false},
		{domain.Alipay, alipayValues("https://openapi-sandbox.dl.alipaydev.com/gateway.do"), false, false},
		{domain.Alipay, alipayValues("http://openapi.alipay.com/gateway.do"), false, true},
		{domain.Alipay, alipayValues("https://openapi.alipay.com.example/gateway.do"), false, true},
		{domain.WeChatPay, wechatValues(""), true, false},
		{domain.WeChatPay, wechatValues("https://wechat.example"), false, true},
	} {
		o, err := p.Open(tt.of, tt.values, nil)
		if err != nil || o.account.Live != tt.live || o.account.Simulated != tt.simulated {
			t.Errorf("%s at %q: %+v, %v", tt.of, tt.values["gateway"]+tt.values["base_url"], o.account, err)
		}
	}
}

func TestRefused(t *testing.T) {
	p := local(t)
	fake := appstoretest.New()
	t.Cleanup(fake.Close)
	const secret = "hunter2hunter2"
	for _, tt := range []struct {
		name, field string
		of          domain.Provider
		values      map[string]string
	}{
		{"no key", "secret_key", domain.Stripe, with(stripeValues(""), "secret_key", secret)},
		{"no signing secret", "webhook_secret", domain.Stripe, with(stripeValues(""), "webhook_secret", secret)},
		{"old secret for good", "webhook_secret_old_until", domain.Stripe, with(stripeValues(""), "webhook_secret_old", "whsec_old")},
		{"bad old secret", "webhook_secret_old", domain.Stripe, with(stripeValues(""), "webhook_secret_old", secret, "webhook_secret_old_until", "2026-12-26T00:00:00Z")},
		{"live key elsewhere", "base_url", domain.Stripe, with(stripeValues("https://stripe.example"), "secret_key", "sk_live_x")},
		{"live key in the open", "base_url", domain.Stripe, with(stripeValues("http://api.stripe.com"), "secret_key", "rk_live_x")},
		{"address", "base_url", domain.Stripe, stripeValues("ftp://stripe.example")},
		{"unknown setting", "secret", domain.Stripe, with(stripeValues(""), "secret", secret)},
		{"no app", "app_id", domain.Alipay, with(alipayValues(""), "app_id", "")},
		{"gateway", "gateway", domain.Alipay, alipayValues("openapi.alipay.com")},
		{"return URL", "return_url", domain.Alipay, with(alipayValues(""), "return_url", "http://shop.example")},
		{"flows", "flows", domain.Alipay, with(alipayValues(""), "flows", "wechat_h5")},
		{"key", "private_key", domain.Alipay, with(alipayValues(""), "private_key", secret)},
		{"public key", "public_key", domain.Alipay, with(alipayValues(""), "public_key", secret)},
		{"both modes", "public_key", domain.Alipay, with(alipayValues(""), "app_cert", secret)},
		{"certificates", "app_cert", domain.Alipay, with(alipayValues(""), "public_key", "", "root_cert", secret)},
		{"no merchant", "mch_id", domain.WeChatPay, with(wechatValues(""), "mch_id", "")},
		{"no app ID", "app_id", domain.WeChatPay, with(wechatValues(""), "app_id", "")},
		{"serial", "merchant_serial", domain.WeChatPay, with(wechatValues(""), "merchant_serial", "xyz")},
		{"APIv3 key", "apiv3_key", domain.WeChatPay, with(wechatValues(""), "apiv3_key", secret)},
		{"base URL", "base_url", domain.WeChatPay, wechatValues("wechat")},
		{"Mini Program", "mini_program_app_id", domain.WeChatPay, with(wechatValues(""), "flows", "wechat_mini_program")},
		{"mobile app", "mobile_app_id", domain.WeChatPay, with(wechatValues(""), "flows", "wechat_app")},
		{"merchant's key", "private_key", domain.WeChatPay, with(wechatValues(""), "private_key", secret)},
		{"platform certificate", "platform_cert", domain.WeChatPay, with(wechatValues(""), "platform_cert", secret)},
		{"public key's ID", "public_key_id", domain.WeChatPay, with(wechatValues(""), "public_key_id", "PUB_KEY_ID_")},
		{"WeChat's key", "public_key", domain.WeChatPay, with(wechatValues(""), "public_key", secret)},
		{"nothing to verify with", "public_key", domain.WeChatPay, with(wechatValues(""), "public_key", "", "public_key_id", "")},
		{"issuer", "issuer_id", domain.AppStore, with(appStoreValues(fake), "issuer_id", "")},
		{"key ID", "key_id", domain.AppStore, with(appStoreValues(fake), "key_id", "")},
		{"environment", "environment", domain.AppStore, with(appStoreValues(fake), "environment", "xcode")},
		{"half a fake", "base_url", domain.AppStore, with(appStoreValues(fake), "root_cert", "")},
		{"own root for Apple", "root_cert", domain.AppStore, with(appStoreValues(fake), "base_url", "https://API.storekit.apple.com.")},
		{"App Store key", "private_key", domain.AppStore, with(appStoreValues(fake), "private_key", secret)},
		{"root", "root_cert", domain.AppStore, with(appStoreValues(fake), "root_cert", secret)},
	} {
		t.Run(string(tt.of)+" "+tt.name, func(t *testing.T) {
			_, err := p.Open(tt.of, tt.values, nil)
			if err == nil || !strings.Contains(err.Error(), tt.field) {
				t.Fatalf("Open() = %v, want an error of %s", err, tt.field)
			}
			if strings.Contains(err.Error(), "hunter2") {
				t.Errorf("the error shows a value: %v", err)
			}
		})
	}
	off, err := New(Options{})
	if err != nil {
		t.Fatal(err)
	}
	for of, values := range map[domain.Provider]map[string]string{domain.Alipay: alipayValues(""), domain.WeChatPay: wechatValues("")} {
		if _, err := off.Open(of, values, nil); err == nil || !strings.Contains(err.Error(), "http.public_url") {
			t.Errorf("%s without a public URL: %v", of, err)
		}
	}
	if _, err := p.Open("cash", nil, nil); err == nil {
		t.Error("opened a provider that there is not")
	}
	if _, err := p.Open(domain.AppStore, with(appStoreValues(fake), "environment", ""), []appstore.App{{BundleID: "com.example"}}); err == nil {
		t.Error("an app of production without its Apple ID")
	}
}

// The signing secret before a rotation is taken until its time is over.
func TestWebhookRotation(t *testing.T) {
	p := local(t)
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	p.Now = func() time.Time { return now }
	o := must(p.Open(domain.Stripe, with(stripeValues(""), "webhook_secret_old", "whsec_old", "webhook_secret_old_until", "2026-12-26T13:00:00Z"), nil))
	body := []byte(`{}`)
	check := func(secret string) error {
		return o.Webhook().Verify(body, stripe.SignatureHeaderValue(now, body, secret))
	}
	if err := errors.Join(check("whsec_new"), check("whsec_old")); err != nil {
		t.Errorf("during the rotation: %v", err)
	}
	now = now.Add(time.Hour)
	if err := check("whsec_new"); err != nil {
		t.Errorf("the new secret after it: %v", err)
	}
	if err := check("whsec_old"); err == nil {
		t.Error("the old secret is taken for good")
	}
}

// Every secret has a server that it is bound to, and every setting that names
// one is there.
func TestShapes(t *testing.T) {
	want := map[domain.Provider]string{
		domain.Stripe:    "secret_key webhook_secret webhook_secret_old",
		domain.Alipay:    "private_key",
		domain.WeChatPay: "apiv3_key private_key",
		domain.AppStore:  "private_key",
	}
	for _, of := range domain.Providers {
		shape := Shape(of)
		var secrets []string
		for s := range shape.All() {
			if s.Secret {
				secrets = append(secrets, s.Name)
			}
		}
		if got := strings.Join(secrets, " "); got != want[of] {
			t.Errorf("%s: secrets %q, want %q", of, got, want[of])
		}
		for _, name := range SentTo(of) {
			if x, ok := shape.Find(name); !ok || x.Secret {
				t.Errorf("%s: %s is no setting", of, name)
			}
		}
		if len(SentTo(of)) == 0 || CallbackPath(of) == "" {
			t.Errorf("%s: no server or no callback", of)
		}
	}
	if (stored.Shape{}).All() == nil || len(SentTo("cash")) != 0 {
		t.Error("a provider that there is not has settings")
	}
	if got := local(t).Callback(domain.Alipay); got != "https://till.example/alipay/notify" {
		t.Errorf("callback %q", got)
	}
}
