package till

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/luminyra/till/internal/alipay"
	"github.com/luminyra/till/internal/appstore"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/provider"
	"github.com/luminyra/till/internal/wechatpay"
	"github.com/luminyra/veto"
)

// Alipay is an application on Alipay's open platform. It is configured
// once app_id is set. Keys are PEM, or Alipay's bare base64, inline or in
// a file.
type Alipay struct {
	// AppID is the application's ID.
	AppID string `toml:"app_id" env:"APP_ID"`
	// SellerID, when set, is the merchant's PID, 2088...: notifications
	// and trades of another seller are refused.
	SellerID string `toml:"seller_id" env:"SELLER_ID"`
	// PrivateKey or PrivateKeyFile is the application's RSA2 private key.
	PrivateKey     string `toml:"private_key" env:"PRIVATE_KEY" secret:"true"`
	PrivateKeyFile string `toml:"private_key_file" env:"PRIVATE_KEY_FILE"`
	// PublicKey or PublicKeyFile is Alipay's public key, in public-key mode.
	PublicKey     string `toml:"public_key" env:"PUBLIC_KEY"`
	PublicKeyFile string `toml:"public_key_file" env:"PUBLIC_KEY_FILE"`
	// AppCertFile, AlipayCertFile and RootCertFile are, in certificate
	// mode, the application's certificate, Alipay's public key certificate
	// and Alipay's root certificates.
	AppCertFile    string `toml:"app_cert_file" env:"APP_CERT_FILE"`
	AlipayCertFile string `toml:"alipay_cert_file" env:"ALIPAY_CERT_FILE"`
	RootCertFile   string `toml:"root_cert_file" env:"ROOT_CERT_FILE"`
	// Gateway is Alipay's gateway, or its sandbox's.
	Gateway string `toml:"gateway" env:"GATEWAY" default:"https://openapi.alipay.com/gateway.do"`
	// NotifyURL is the public URL of NotifyPath, where Alipay posts.
	NotifyURL  string `toml:"notify_url" env:"NOTIFY_URL"`
	NotifyPath string `toml:"notify_path" env:"NOTIFY_PATH" default:"/alipay/notify"`
	// ReturnURL is where the customer goes back once paid, unless the
	// payment names its own success_url.
	ReturnURL string `toml:"return_url" env:"RETURN_URL"`
	// Flows are the flows turned on, alipay_page, alipay_wap and
	// alipay_app; empty turns the first two on.
	Flows   []string      `toml:"flows" env:"FLOWS"`
	Timeout time.Duration `toml:"timeout" env:"TIMEOUT" default:"30s"`
	// Bills are Alipay's trade and account bills.
	Bills Bills `toml:"bills" env:"BILLS"`
}

// Bills turns on reading a provider's daily bills.
type Bills struct {
	// Enabled makes the reconciliation download the provider's bills of each
	// day, post the fees, withdrawals and other movements they tell of, and
	// report what does not match.
	Enabled bool `toml:"enabled" env:"ENABLED"`
}

// Enabled reports whether Alipay is configured.
func (a Alipay) Enabled() bool { return a.AppID != "" }

// WeChatPay is a merchant of WeChat Pay's API v3. It is configured once
// mch_id is set. Keys and certificates are PEM, inline or in a file.
type WeChatPay struct {
	// MchID is the merchant's ID.
	MchID string `toml:"mch_id" env:"MCH_ID"`
	// AppID is the appid of Native and H5 orders; JSAPIAppID that of the
	// official account whose pages pay with JSAPI, AppID when empty.
	AppID      string `toml:"app_id" env:"APP_ID"`
	JSAPIAppID string `toml:"jsapi_app_id" env:"JSAPI_APP_ID"`
	// MiniProgramAppID is the appid of the Mini Program that pays with
	// wx.requestPayment, and MobileAppID that of the mobile app that pays
	// with WeChat's OpenSDK. Their flows need them.
	MiniProgramAppID string `toml:"mini_program_app_id" env:"MINI_PROGRAM_APP_ID"`
	MobileAppID      string `toml:"mobile_app_id" env:"MOBILE_APP_ID"`
	// MerchantSerial is the serial number of the merchant's API
	// certificate; PrivateKey or PrivateKeyFile its key.
	MerchantSerial string `toml:"merchant_serial" env:"MERCHANT_SERIAL"`
	PrivateKey     string `toml:"private_key" env:"PRIVATE_KEY" secret:"true"`
	PrivateKeyFile string `toml:"private_key_file" env:"PRIVATE_KEY_FILE"`
	// APIv3Key is the merchant's APIv3 key, 32 bytes.
	APIv3Key string `toml:"apiv3_key" env:"APIV3_KEY" secret:"true"`
	// PlatformCertFile holds WeChat Pay's platform certificates, in
	// platform-certificate mode.
	PlatformCertFile string `toml:"platform_cert_file" env:"PLATFORM_CERT_FILE"`
	// PublicKeyID and PublicKey or PublicKeyFile are WeChat Pay's public
	// key, in public-key mode. Both modes may be set while moving from one
	// to the other.
	PublicKeyID   string `toml:"public_key_id" env:"PUBLIC_KEY_ID"`
	PublicKey     string `toml:"public_key" env:"PUBLIC_KEY"`
	PublicKeyFile string `toml:"public_key_file" env:"PUBLIC_KEY_FILE"`
	// BaseURL is WeChat Pay's API, changed only for tests.
	BaseURL string `toml:"base_url" env:"BASE_URL" default:"https://api.mch.weixin.qq.com"`
	// NotifyURL is the public URL of NotifyPath, where WeChat Pay posts.
	NotifyURL  string `toml:"notify_url" env:"NOTIFY_URL"`
	NotifyPath string `toml:"notify_path" env:"NOTIFY_PATH" default:"/wechatpay/notify"`
	// Flows are the flows turned on, wechat_native, wechat_h5,
	// wechat_jsapi, wechat_mini_program and wechat_app; empty turns on the
	// first three, and the others whose app ID is set.
	Flows   []string      `toml:"flows" env:"FLOWS"`
	Timeout time.Duration `toml:"timeout" env:"TIMEOUT" default:"30s"`
	// Bills are WeChat Pay's trade bill and the fund flow bill of the
	// merchant's basic account.
	Bills Bills `toml:"bills" env:"BILLS"`
}

// Enabled reports whether WeChat Pay is configured.
func (w WeChatPay) Enabled() bool { return w.MchID != "" }

// pemOf returns inline PEM, or the content of a file.
func pemOf(inline, file string) ([]byte, error) {
	switch {
	case inline != "" && file != "":
		return nil, errors.New("set the key inline or its file, not both")
	case inline != "":
		return []byte(inline), nil
	case file != "":
		data, err := os.ReadFile(file)
		if err != nil {
			return nil, errors.New("cannot read " + file)
		}
		return data, nil
	}
	return nil, errors.New("is required")
}

// flowsOf returns the flows that names turn on, out of all; without names,
// the defaults.
func flowsOf(names []string, defaults, all []domain.Flow) ([]domain.Flow, error) {
	if len(names) == 0 {
		return defaults, nil
	}
	var out []domain.Flow
	for _, n := range names {
		f := domain.Flow(strings.ToLower(n))
		if !slices.Contains(all, f) {
			return nil, fmt.Errorf("%s is not one of %v", n, all)
		}
		out = append(out, f)
	}
	return out, nil
}

// httpsURL reports whether s is an https URL that a provider or a customer
// can be given.
func httpsURL(s string) bool { return veto.HTTPS()(s) == nil && !strings.Contains(s, "#") }

func (a Alipay) validate() error {
	if !a.Enabled() {
		return nil
	}
	var p veto.Collector
	_, err := a.config(nil)
	p.Check("", err)
	if !strings.HasPrefix(a.NotifyPath, "/") {
		p.Addf("notify_path", "must be a path")
	}
	if a.ReturnURL != "" && !httpsURL(a.ReturnURL) {
		p.Addf("return_url", "must be an https URL")
	}
	positive(&p, "timeout", a.Timeout)
	return p.Err()
}

// bad reports an invalid setting of a provider.
func bad(field, format string, args ...any) error {
	var p veto.Collector
	p.Addf(field, format, args...)
	return p.Err()
}

// config reads Alipay's keys and certificates.
func (a Alipay) config(hc *http.Client) (alipay.Config, error) {
	cfg := alipay.Config{AppID: a.AppID, SellerID: a.SellerID, Gateway: a.Gateway, NotifyURL: a.NotifyURL, ReturnURL: a.ReturnURL, HTTP: hc}
	if !httpsURL(a.NotifyURL) {
		return cfg, bad("notify_url", "must be the https URL that reaches notify_path")
	}
	if !httpURL(a.Gateway) {
		return cfg, bad("gateway", "must be an http or https URL")
	}
	flows, err := flowsOf(a.Flows, []domain.Flow{domain.AlipayPage, domain.AlipayWap},
		[]domain.Flow{domain.AlipayPage, domain.AlipayWap, domain.AlipayApp})
	if err != nil {
		return cfg, bad("flows", "%s", err)
	}
	cfg.Page, cfg.Wap, cfg.App = slices.Contains(flows, domain.AlipayPage), slices.Contains(flows, domain.AlipayWap), slices.Contains(flows, domain.AlipayApp)
	data, err := pemOf(a.PrivateKey, a.PrivateKeyFile)
	if err != nil {
		return cfg, bad("private_key", "%s", err)
	}
	if cfg.PrivateKey, err = provider.ParsePrivateKey(data); err != nil {
		return cfg, bad("private_key", "%s", err)
	}
	certMode := a.AppCertFile != "" || a.AlipayCertFile != "" || a.RootCertFile != ""
	keyMode := a.PublicKey != "" || a.PublicKeyFile != ""
	switch {
	case certMode && keyMode:
		return cfg, bad("public_key", "set Alipay's public key or its certificates, not both")
	case keyMode:
		data, err := pemOf(a.PublicKey, a.PublicKeyFile)
		if err != nil {
			return cfg, bad("public_key", "%s", err)
		}
		if cfg.PublicKey, err = provider.ParsePublicKey(data); err != nil {
			return cfg, bad("public_key", "%s", err)
		}
	case certMode:
		for field, file := range map[string]string{"app_cert_file": a.AppCertFile, "alipay_cert_file": a.AlipayCertFile, "root_cert_file": a.RootCertFile} {
			if file == "" {
				return cfg, bad(field, "is required in certificate mode")
			}
		}
		certs := map[string][]byte{}
		for _, file := range []string{a.AppCertFile, a.AlipayCertFile, a.RootCertFile} {
			if certs[file], err = os.ReadFile(file); err != nil {
				return cfg, bad("alipay_cert_file", "cannot read %s", file)
			}
		}
		app, err := provider.ParseCertificates(certs[a.AppCertFile])
		if err != nil {
			return cfg, bad("app_cert_file", "%s", err)
		}
		roots, err := provider.ParseCertificates(certs[a.RootCertFile])
		if err != nil {
			return cfg, bad("root_cert_file", "%s", err)
		}
		if cfg.PublicKey, err = provider.ParsePublicKey(certs[a.AlipayCertFile]); err != nil {
			return cfg, bad("alipay_cert_file", "%s", err)
		}
		cfg.AppCertSN, cfg.RootCertSN = alipay.CertSN(app[0]), alipay.RootCertSN(roots)
		if cfg.RootCertSN == "" {
			return cfg, bad("root_cert_file", "holds no root certificate signed with RSA")
		}
	default:
		return cfg, bad("public_key", "set Alipay's public key, or its certificates in certificate mode")
	}
	return cfg, nil
}

func (w WeChatPay) validate() error {
	if !w.Enabled() {
		return nil
	}
	var p veto.Collector
	_, err := w.config(nil)
	p.Check("", err)
	if !strings.HasPrefix(w.NotifyPath, "/") {
		p.Addf("notify_path", "must be a path")
	}
	positive(&p, "timeout", w.Timeout)
	return p.Err()
}

// config reads WeChat Pay's keys and certificates.
func (w WeChatPay) config(hc *http.Client) (wechatpay.Config, error) {
	cfg := wechatpay.Config{MerchantID: w.MchID, AppID: w.AppID, JSAPIAppID: w.JSAPIAppID, MiniProgramAppID: w.MiniProgramAppID,
		MobileAppID: w.MobileAppID, MerchantSerial: w.MerchantSerial,
		APIv3Key: w.APIv3Key, PublicKeyID: w.PublicKeyID, NotifyURL: w.NotifyURL, BaseURL: w.BaseURL, HTTP: hc}
	switch {
	case w.AppID == "":
		return cfg, bad("app_id", "is required")
	case w.MerchantSerial == "" || strings.Trim(w.MerchantSerial, "0123456789abcdefABCDEF") != "" || len(w.MerchantSerial) > 64:
		return cfg, bad("merchant_serial", "must be the serial number of the merchant's API certificate, in hex")
	case len(w.APIv3Key) != 32:
		return cfg, bad("apiv3_key", "must be the merchant's APIv3 key, 32 bytes")
	case !httpsURL(w.NotifyURL) || strings.Contains(w.NotifyURL, "?"):
		return cfg, bad("notify_url", "must be the https URL, without a query, that reaches notify_path")
	}
	if !httpURL(w.BaseURL) {
		return cfg, bad("base_url", "must be an http or https URL")
	}
	defaults := []domain.Flow{domain.WeChatNative, domain.WeChatH5, domain.WeChatJSAPI}
	all := append(slices.Clone(defaults), domain.WeChatMiniProgram, domain.WeChatApp)
	if w.MiniProgramAppID != "" {
		defaults = append(defaults, domain.WeChatMiniProgram)
	}
	if w.MobileAppID != "" {
		defaults = append(defaults, domain.WeChatApp)
	}
	flows, err := flowsOf(w.Flows, defaults, all)
	if err != nil {
		return cfg, bad("flows", "%s", err)
	}
	cfg.MiniProgram, cfg.App = slices.Contains(flows, domain.WeChatMiniProgram), slices.Contains(flows, domain.WeChatApp)
	if cfg.MiniProgram && w.MiniProgramAppID == "" {
		return cfg, bad("mini_program_app_id", "is required with the flow wechat_mini_program")
	}
	if cfg.App && w.MobileAppID == "" {
		return cfg, bad("mobile_app_id", "is required with the flow wechat_app")
	}
	cfg.Native, cfg.H5, cfg.JSAPI = slices.Contains(flows, domain.WeChatNative), slices.Contains(flows, domain.WeChatH5), slices.Contains(flows, domain.WeChatJSAPI)
	data, err := pemOf(w.PrivateKey, w.PrivateKeyFile)
	if err != nil {
		return cfg, bad("private_key", "%s", err)
	}
	if cfg.PrivateKey, err = provider.ParsePrivateKey(data); err != nil {
		return cfg, bad("private_key", "%s", err)
	}
	if w.PlatformCertFile != "" {
		data, err := os.ReadFile(w.PlatformCertFile)
		if err != nil {
			return cfg, bad("platform_cert_file", "cannot read %s", w.PlatformCertFile)
		}
		if cfg.PlatformCerts, err = provider.ParseCertificates(data); err != nil {
			return cfg, bad("platform_cert_file", "%s", err)
		}
	}
	if w.PublicKeyID != "" || w.PublicKey != "" || w.PublicKeyFile != "" {
		if !strings.HasPrefix(w.PublicKeyID, wechatpay.PublicKeyPrefix) || len(w.PublicKeyID) == len(wechatpay.PublicKeyPrefix) {
			return cfg, bad("public_key_id", "must be the ID of WeChat Pay's public key, PUB_KEY_ID_")
		}
		data, err := pemOf(w.PublicKey, w.PublicKeyFile)
		if err != nil {
			return cfg, bad("public_key", "%s", err)
		}
		if cfg.PublicKey, err = provider.ParsePublicKey(data); err != nil {
			return cfg, bad("public_key", "%s", err)
		}
	}
	if cfg.PublicKey == nil && len(cfg.PlatformCerts) == 0 {
		return cfg, bad("public_key", "set WeChat Pay's public key, or platform_cert_file")
	}
	return cfg, nil
}

// channels returns the channels of the configured providers of trades.
func channels(cfg Config, transport http.RoundTripper, now func() time.Time) ([]provider.Channel, error) {
	var out []provider.Channel
	client := func(timeout time.Duration) *http.Client {
		return &http.Client{Timeout: timeout, Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	if cfg.Alipay.Enabled() {
		ac, err := cfg.Alipay.config(client(cfg.Alipay.Timeout))
		if err != nil {
			return nil, fmt.Errorf("alipay: %w", err)
		}
		ac.Now = now
		ch, err := alipay.New(ac)
		if err != nil {
			return nil, err
		}
		out = append(out, ch)
	}
	if cfg.WeChatPay.Enabled() {
		wc, err := cfg.WeChatPay.config(client(cfg.WeChatPay.Timeout))
		if err != nil {
			return nil, fmt.Errorf("wechatpay: %w", err)
		}
		wc.Now = now
		ch, err := wechatpay.New(wc)
		if err != nil {
			return nil, err
		}
		out = append(out, ch)
	}
	return out, nil
}

// The hosts of the providers' own APIs where money moves: anywhere else is a
// sandbox or a fake.
var (
	stripeHosts    = []string{"api.stripe.com"}
	alipayHosts    = []string{"openapi.alipay.com"}
	wechatPayHosts = []string{"api.mch.weixin.qq.com", "api2.mch.weixin.qq.com"}
)

// TestProviders returns the configured providers that take no real money:
// those with a test key or a sandbox, or whose API is not the provider's own,
// such as cmd/stripe-fake. The console says so on every page.
func (c *Config) TestProviders() []domain.Provider {
	elsewhere := func(address string, hosts []string) bool {
		u, err := url.Parse(address)
		return err != nil || u.Scheme != "https" || (u.Port() != "" && u.Port() != "443") || !slices.Contains(hosts, strings.ToLower(u.Hostname()))
	}
	out := []domain.Provider{}
	if s := c.Stripe; s.Enabled() && (strings.Contains(s.SecretKey, "k_test_") || elsewhere(s.BaseURL, stripeHosts)) {
		out = append(out, domain.Stripe)
	}
	if a := c.Alipay; a.Enabled() && elsewhere(a.Gateway, alipayHosts) {
		out = append(out, domain.Alipay)
	}
	if w := c.WeChatPay; w.Enabled() && elsewhere(w.BaseURL, wechatPayHosts) {
		out = append(out, domain.WeChatPay)
	}
	if a := c.AppStore; a.Enabled() && (a.environment() == appstore.Sandbox || a.BaseURL != "") {
		out = append(out, domain.AppStore)
	}
	return out
}
