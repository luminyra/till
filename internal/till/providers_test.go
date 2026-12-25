package till_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/luminyra/till/internal/alipay/alipaytest"
	"github.com/luminyra/till/internal/till"
	"github.com/luminyra/till/internal/wechatpay/wechatpaytest"
)

// china is a configuration with Alipay and WeChat Pay and no Stripe.
func china(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	key := filepath.Join(dir, "apiclient_key.pem")
	cert := filepath.Join(dir, "wechatpay_cert.pem")
	for file, content := range map[string]string{key: wechatpaytest.MerchantKeyPEM(), cert: wechatpaytest.PlatformCertPEM()} {
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return fmt.Sprintf(`apps = [{ id = "shop", keys = ["till_sk_0123456789abcdefghijklmnopqrstuv"] }]
database = { url = "postgres://till@localhost/till" }
payments = { currencies = ["cny"] }

[alipay]
app_id = "2021000000000001"
private_key = """%s"""
public_key = """%s"""
notify_url = "https://till.example.cn/alipay/notify"

[wechatpay]
mch_id = "1900000001"
app_id = "wx0000000000000001"
merchant_serial = "5157F09EFDC096DE15EBE81A47057A7232F1B8E1"
private_key_file = %q
apiv3_key = "0123456789abcdef0123456789ABCDEF"
platform_cert_file = %q
notify_url = "https://till.example.cn/wechatpay/notify"
`, alipaytest.AppPrivateKeyPEM(), alipaytest.AlipayPublicKeyPEM(), key, cert)
}

// without drops the line of a key from the section that starts at section.
func without(doc, section, key string) string {
	head, body, _ := strings.Cut(doc, section)
	var out []string
	skipping := false
	for line := range strings.SplitSeq(body, "\n") {
		switch {
		case strings.HasPrefix(line, key+" ="):
			// A multi-line string goes on to its closing quotes.
			skipping = strings.Count(line, `"""`) == 1
			continue
		case skipping:
			skipping = !strings.HasSuffix(line, `"""`)
			continue
		}
		out = append(out, line)
	}
	return head + section + strings.Join(out, "\n")
}

func TestChinaConfig(t *testing.T) {
	doc := china(t)
	cfg, err := load(t, doc, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Stripe.Enabled() || !cfg.Alipay.Enabled() || !cfg.WeChatPay.Enabled() || cfg.Alipay.NotifyPath != "/alipay/notify" ||
		cfg.WeChatPay.NotifyPath != "/wechatpay/notify" || cfg.Payments.TradeTimeout.Hours() != 2 {
		t.Fatalf("%+v", cfg)
	}
	// Alipay alone, with its public key from the environment.
	alipayOnly := doc[:strings.Index(doc, "[wechatpay]")]
	if _, err := load(t, alipayOnly, nil); err != nil {
		t.Fatalf("alipay only: %v", err)
	}
	// With Stripe too, as a till for both markets.
	both := strings.Replace(doc, `payments = { currencies = ["cny"] }`, `payments = { currencies = ["cny", "usd"] }
stripe = { secret_key = "sk_test_123", webhook_secrets = ["whsec_abc"] }`, 1)
	if _, err := load(t, both, nil); err != nil {
		t.Fatalf("both: %v", err)
	}

	// Apps' flows: Alipay's when listed, WeChat Pay's with their app IDs.
	if _, err := load(t, doc, map[string]string{"TILL_ALIPAY_FLOWS": "alipay_app", "TILL_WECHATPAY_FLOWS": "wechat_app,wechat_mini_program",
		"TILL_WECHATPAY_MOBILE_APP_ID": "wx0000000000000004", "TILL_WECHATPAY_MINI_PROGRAM_APP_ID": "wx0000000000000003"}); err != nil {
		t.Fatalf("apps: %v", err)
	}

	// Bills are read only when they are turned on.
	if cfg.Alipay.Bills.Enabled || cfg.WeChatPay.Bills.Enabled {
		t.Fatal("bills are on by default")
	}
	if cfg, err := load(t, doc, map[string]string{"TILL_ALIPAY_BILLS_ENABLED": "true"}); err != nil || !cfg.Alipay.Bills.Enabled || cfg.WeChatPay.Bills.Enabled {
		t.Fatalf("Alipay's bills: %v", err)
	}

	bad := map[string]struct {
		doc string
		env map[string]string
	}{
		"no provider":          {doc: `apps = [{ id = "a" }]` + "\ndatabase = { url = \"postgres://x/y\" }\n"},
		"plans without stripe": {doc: strings.Replace(doc, `keys = [`, `plans = [{ id = "p", stripe_price = "price_1" }], keys = [`, 1)},
		"currencies":           {doc: doc, env: map[string]string{"TILL_PAYMENTS_CURRENCIES": "usd"}},
		"alipay key":           {doc: doc, env: map[string]string{"TILL_ALIPAY_PRIVATE_KEY": "nope"}},
		"alipay both keys":     {doc: doc, env: map[string]string{"TILL_ALIPAY_PRIVATE_KEY_FILE": "/etc/key.pem"}},
		"alipay public":        {doc: without(doc, "[alipay]", "public_key")},
		"alipay modes":         {doc: doc, env: map[string]string{"TILL_ALIPAY_ROOT_CERT_FILE": "/nowhere.crt"}},
		"alipay cert mode":     {doc: without(doc, "[alipay]", "public_key"), env: map[string]string{"TILL_ALIPAY_ALIPAY_CERT_FILE": "/nowhere.crt"}},
		"alipay notify":        {doc: doc, env: map[string]string{"TILL_ALIPAY_NOTIFY_URL": "http://till.example.cn/n"}},
		"alipay flows":         {doc: doc, env: map[string]string{"TILL_ALIPAY_FLOWS": "alipay_face"}},
		"alipay return":        {doc: doc, env: map[string]string{"TILL_ALIPAY_RETURN_URL": "ftp://x"}},
		"alipay path":          {doc: doc, env: map[string]string{"TILL_ALIPAY_NOTIFY_PATH": "notify"}},
		"same path":            {doc: doc, env: map[string]string{"TILL_ALIPAY_NOTIFY_PATH": "/wechatpay/notify"}},
		"wechat app":           {doc: doc, env: map[string]string{"TILL_WECHATPAY_APP_ID": ""}},
		"wechat serial":        {doc: doc, env: map[string]string{"TILL_WECHATPAY_MERCHANT_SERIAL": "not hex"}},
		"wechat apiv3":         {doc: doc, env: map[string]string{"TILL_WECHATPAY_APIV3_KEY": "short"}},
		"wechat notify":        {doc: doc, env: map[string]string{"TILL_WECHATPAY_NOTIFY_URL": "https://till.example.cn/n?x=1"}},
		"wechat key id":        {doc: doc, env: map[string]string{"TILL_WECHATPAY_PUBLIC_KEY_ID": "123", "TILL_WECHATPAY_PUBLIC_KEY": wechatpaytest.PublicKeyPEM()}},
		"wechat public key":    {doc: doc, env: map[string]string{"TILL_WECHATPAY_PUBLIC_KEY_ID": wechatpaytest.PublicKeyID}},
		"wechat no verifier":   {doc: without(doc, "[wechatpay]", "platform_cert_file")},
		"wechat cert file":     {doc: doc, env: map[string]string{"TILL_WECHATPAY_PLATFORM_CERT_FILE": "/nowhere.pem"}},
		"wechat private":       {doc: doc, env: map[string]string{"TILL_WECHATPAY_PRIVATE_KEY_FILE": "/nowhere.pem"}},
		"wechat flows":         {doc: doc, env: map[string]string{"TILL_WECHATPAY_FLOWS": "wechat_code"}},
		"wechat mini program":  {doc: doc, env: map[string]string{"TILL_WECHATPAY_FLOWS": "wechat_mini_program"}},
		"wechat mobile app":    {doc: doc, env: map[string]string{"TILL_WECHATPAY_FLOWS": "wechat_app"}},
		"wechat base":          {doc: doc, env: map[string]string{"TILL_WECHATPAY_BASE_URL": "nowhere"}},
		"trade timeout":        {doc: doc, env: map[string]string{"TILL_PAYMENTS_TRADE_TIMEOUT": "100h"}},
		"partial stripe":       {doc: doc, env: map[string]string{"TILL_STRIPE_WEBHOOK_SECRETS": "whsec_abc"}},
	}
	for name, c := range bad {
		_, err := load(t, c.doc, c.env)
		if err == nil || strings.Contains(err.Error(), "unknown key") {
			t.Errorf("%s: %v; want a validation error", name, err)
		}
	}
	// WeChat Pay's public key, instead of the platform certificate.
	keyMode := without(doc, "[wechatpay]", "platform_cert_file")
	if _, err := load(t, keyMode, map[string]string{"TILL_WECHATPAY_PUBLIC_KEY_ID": wechatpaytest.PublicKeyID,
		"TILL_WECHATPAY_PUBLIC_KEY": wechatpaytest.PublicKeyPEM()}); err != nil {
		t.Fatalf("public key mode: %v", err)
	}
}

func TestTestProviders(t *testing.T) {
	cfg, err := load(t, china(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.TestProviders(); got == nil || len(got) != 0 {
		t.Fatalf("the providers' own: %v", got)
	}
	cfg.Stripe = till.Stripe{SecretKey: "sk_live_1", BaseURL: "https://api.stripe.com"}
	cfg.AppStore = till.AppStore{IssuerID: "i", KeyID: "k", Environment: "production"}
	if got := cfg.TestProviders(); len(got) != 0 {
		t.Fatalf("live ones: %v", got)
	}
	for _, address := range []string{"https://api.stripe.com:443", "HTTPS://API.Stripe.com/"} {
		cfg.Stripe.BaseURL = address
		if got := cfg.TestProviders(); len(got) != 0 {
			t.Errorf("%s: %v", address, got)
		}
	}
	for name, change := range map[string]func(*till.Config){
		"stripe   ":  func(c *till.Config) { c.Stripe.BaseURL = "https://api.stripe.com:8443" },
		"stripe":     func(c *till.Config) { c.Stripe.SecretKey = "sk_test_1" },
		"stripe ":    func(c *till.Config) { c.Stripe.SecretKey = "rk_test_1" },
		"stripe  ":   func(c *till.Config) { c.Stripe.BaseURL = "http://127.0.0.1:12111" },
		"alipay":     func(c *till.Config) { c.Alipay.Gateway = "https://openapi-sandbox.dl.alipaydev.com/gateway.do" },
		"wechatpay":  func(c *till.Config) { c.WeChatPay.BaseURL = "http://api.mch.weixin.qq.com" },
		"wechatpay ": func(c *till.Config) { c.WeChatPay.BaseURL = "https://fake.test" },
		"appstore":   func(c *till.Config) { c.AppStore.Environment = "sandbox" },
		"appstore ":  func(c *till.Config) { c.AppStore.BaseURL = "http://127.0.0.1:12113" },
	} {
		fake := cfg
		change(&fake)
		if got := fake.TestProviders(); len(got) != 1 || string(got[0]) != strings.TrimSpace(name) {
			t.Errorf("%q: %v", name, got)
		}
	}
	if got := (&till.Config{}).TestProviders(); len(got) != 0 {
		t.Errorf("no provider: %v", got)
	}
}
