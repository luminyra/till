package providers

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/luminyra/till/internal/adapter/alipay"
	"github.com/luminyra/till/internal/adapter/appstore"
	"github.com/luminyra/till/internal/adapter/provider"
	"github.com/luminyra/till/internal/adapter/simulated"
	"github.com/luminyra/till/internal/adapter/stripe"
	"github.com/luminyra/till/internal/adapter/wechatpay"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/veto"
)

// Stripe is the settings of a Stripe account.
type Stripe struct {
	// SecretKey is the account's secret key, sk_, or a restricted key, rk_.
	SecretKey string `toml:"secret_key" secret:"true"`
	// WebhookSecret signs Stripe's events, whsec_. WebhookSecretOld does too,
	// until WebhookSecretOldUntil, while Stripe rolls it.
	WebhookSecret         string    `toml:"webhook_secret" secret:"true"`
	WebhookSecretOld      string    `toml:"webhook_secret_old" secret:"true"`
	WebhookSecretOldUntil time.Time `toml:"webhook_secret_old_until"`
	// BaseURL is Stripe's API, another only for a fake.
	BaseURL string `toml:"base_url"`
	// APIVersion pins Stripe-Version; empty uses the account's.
	APIVersion string `toml:"api_version"`
}

func (p *Providers) stripe(s Stripe) (Opened, error) {
	var c veto.Collector
	if !strings.HasPrefix(s.SecretKey, "sk_") && !strings.HasPrefix(s.SecretKey, "rk_") {
		c.Addf("secret_key", "must be a Stripe secret key, sk_ or rk_")
	}
	if !strings.HasPrefix(s.WebhookSecret, "whsec_") {
		c.Addf("webhook_secret", "must be the signing secret of the webhook endpoint, whsec_")
	}
	if s.WebhookSecretOld != "" && !strings.HasPrefix(s.WebhookSecretOld, "whsec_") {
		c.Addf("webhook_secret_old", "must be a signing secret, whsec_")
	}
	if (s.WebhookSecretOld == "") != s.WebhookSecretOldUntil.IsZero() {
		c.Addf("webhook_secret_old_until", "goes with webhook_secret_old: until when it is taken")
	}
	base := cmp.Or(s.BaseURL, stripe.DefaultBaseURL)
	simulated := !own(base, "api.stripe.com")
	if !httpURL(base) {
		c.Addf("base_url", "must be an http or https URL")
	} else if simulated && !strings.Contains(s.SecretKey, "k_test_") {
		c.Addf("base_url", "is not Stripe's: a live key is sent to Stripe alone")
	}
	if err := c.Err(); err != nil {
		return Opened{}, err
	}
	sc, err := stripe.New(stripe.Config{SecretKey: s.SecretKey, BaseURL: base, APIVersion: s.APIVersion, HTTP: p.http, Retry: p.Retry("stripe")})
	if err != nil {
		return Opened{}, err
	}
	return Opened{Provider: domain.Stripe, Stripe: sc, account: Account{Simulated: simulated}, stripe: s, now: p.Now}, nil
}

// Alipay is the settings of an application on Alipay's open platform. Keys and
// certificates are PEM, or Alipay's bare base64.
type Alipay struct {
	// Simulated takes no money: the customer pays on a page of till's, and
	// nothing else here is needed but ReturnURL.
	Simulated bool   `toml:"simulated"`
	AppID     string `toml:"app_id"`
	// SellerID, when set, is the merchant's PID, 2088...: notifications and
	// trades of another seller are refused.
	SellerID string `toml:"seller_id"`
	// PrivateKey is the application's RSA2 private key.
	PrivateKey string `toml:"private_key" secret:"true"`
	// PublicKey is Alipay's public key, in public-key mode.
	PublicKey string `toml:"public_key"`
	// AppCert, AlipayCert and RootCert are, in certificate mode, the
	// application's certificate, Alipay's and its root certificates.
	AppCert    string `toml:"app_cert"`
	AlipayCert string `toml:"alipay_cert"`
	RootCert   string `toml:"root_cert"`
	// Gateway is Alipay's gateway, or its sandbox's.
	Gateway string `toml:"gateway"`
	// ReturnURL is where the customer goes back once paid, unless the payment
	// names its own.
	ReturnURL string `toml:"return_url"`
	// Flows are the flows turned on; empty turns alipay_page and alipay_wap on.
	Flows []string `toml:"flows"`
	// Bills reads the daily bills.
	Bills bool `toml:"bills"`
}

func (p *Providers) alipay(s Alipay) (Opened, error) {
	if s.Simulated {
		if s.ReturnURL != "" && veto.HTTPS()(s.ReturnURL) != nil {
			return Opened{}, bad("return_url", "must be an https URL")
		}
		return p.simulated(domain.Alipay, s.ReturnURL)
	}
	gateway := cmp.Or(s.Gateway, alipay.Gateway)
	cfg := alipay.Config{AppID: s.AppID, SellerID: s.SellerID, Gateway: gateway, ReturnURL: s.ReturnURL, HTTP: p.http, Now: p.Now}
	switch {
	case s.AppID == "":
		return Opened{}, bad("app_id", "is required")
	case !httpURL(gateway):
		return Opened{}, bad("gateway", "must be an http or https URL")
	case s.ReturnURL != "" && veto.HTTPS()(s.ReturnURL) != nil:
		return Opened{}, bad("return_url", "must be an https URL")
	}
	flows, err := flowsOf(s.Flows, []domain.Flow{domain.AlipayPage, domain.AlipayWap}, []domain.Flow{domain.AlipayPage, domain.AlipayWap, domain.AlipayApp})
	if err != nil {
		return Opened{}, err
	}
	cfg.Page, cfg.Wap, cfg.App = slices.Contains(flows, domain.AlipayPage), slices.Contains(flows, domain.AlipayWap), slices.Contains(flows, domain.AlipayApp)
	if cfg.PrivateKey, err = provider.ParsePrivateKey([]byte(s.PrivateKey)); err != nil {
		return Opened{}, bad("private_key", "must be the application's RSA2 private key")
	}
	certs := s.AppCert != "" || s.AlipayCert != "" || s.RootCert != ""
	switch {
	case certs && s.PublicKey != "":
		return Opened{}, bad("public_key", "set Alipay's public key or its certificates, not both")
	case certs:
		app, err := provider.ParseCertificates([]byte(s.AppCert))
		if err != nil {
			return Opened{}, bad("app_cert", "must be the application's certificate, in certificate mode")
		}
		roots, err := provider.ParseCertificates([]byte(s.RootCert))
		if err != nil {
			return Opened{}, bad("root_cert", "must be Alipay's root certificates, in certificate mode")
		}
		if cfg.PublicKey, err = provider.ParsePublicKey([]byte(s.AlipayCert)); err != nil {
			return Opened{}, bad("alipay_cert", "must be Alipay's certificate, in certificate mode")
		}
		cfg.AppCertSN, cfg.RootCertSN = alipay.CertSN(app[0]), alipay.RootCertSN(roots)
		if cfg.RootCertSN == "" {
			return Opened{}, bad("root_cert", "holds no root certificate signed with RSA")
		}
	default:
		if cfg.PublicKey, err = provider.ParsePublicKey([]byte(s.PublicKey)); err != nil {
			return Opened{}, bad("public_key", "must be Alipay's public key, or set its certificates")
		}
	}
	if cfg.NotifyURL, err = p.callback(domain.Alipay); err != nil {
		return Opened{}, bad("", "%s", err)
	}
	ch, err := alipay.New(cfg)
	if err != nil {
		return Opened{}, err
	}
	live := own(gateway, "openapi.alipay.com")
	return Opened{Provider: domain.Alipay, Channel: ch, Bills: s.Bills, account: Account{ID: s.AppID, Name: s.SellerID, Live: live,
		Simulated: !live && !own(gateway, "openapi-sandbox.dl.alipaydev.com", "openapi.alipaydev.com")}}, nil
}

// WeChatPay is the settings of a merchant of WeChat Pay's API v3. Keys and
// certificates are PEM.
type WeChatPay struct {
	// Simulated takes no money, as Alipay's: nothing else here is needed.
	Simulated bool   `toml:"simulated"`
	MchID     string `toml:"mch_id"`
	// AppID is the appid of Native and H5 orders, and of JSAPI's unless
	// JSAPIAppID is set. The Mini Program and the mobile app have their own.
	AppID            string `toml:"app_id"`
	JSAPIAppID       string `toml:"jsapi_app_id"`
	MiniProgramAppID string `toml:"mini_program_app_id"`
	MobileAppID      string `toml:"mobile_app_id"`
	// MerchantSerial is the serial number of the merchant's API certificate,
	// and PrivateKey its key.
	MerchantSerial string `toml:"merchant_serial"`
	PrivateKey     string `toml:"private_key" secret:"true"`
	APIv3Key       string `toml:"apiv3_key" secret:"true"`
	// PlatformCert holds WeChat Pay's platform certificates; PublicKeyID and
	// PublicKey are its public key. Both may be set while moving to the other.
	PlatformCert string `toml:"platform_cert"`
	PublicKeyID  string `toml:"public_key_id"`
	PublicKey    string `toml:"public_key"`
	// BaseURL is WeChat Pay's API, another only for a fake.
	BaseURL string `toml:"base_url"`
	// Flows are the flows turned on; empty turns on wechat_native, wechat_h5
	// and wechat_jsapi, and the others whose app ID is set.
	Flows []string `toml:"flows"`
	// Bills reads the daily bills.
	Bills bool `toml:"bills"`
}

// simulated opens a provider that takes no money.
func (p *Providers) simulated(of domain.Provider, returnURL string) (Opened, error) {
	switch {
	case p.Simulated == nil:
		return Opened{}, bad("simulated", "is not possible here")
	case p.PublicURL == "":
		return Opened{}, bad("", "set http.public_url in till's configuration to its address first: the customer pays on a page there")
	}
	ch := &simulated.Channel{Of: of, Store: p.Simulated, URL: p.PublicURL, ReturnURL: returnURL, Now: p.Now}
	return Opened{Provider: of, Channel: ch, account: Account{ID: simulated.Account, Simulated: true}}, nil
}

func (p *Providers) wechatpay(s WeChatPay) (Opened, error) {
	if s.Simulated {
		return p.simulated(domain.WeChatPay, "")
	}
	base := cmp.Or(s.BaseURL, wechatpay.BaseURL)
	cfg := wechatpay.Config{MerchantID: s.MchID, AppID: s.AppID, JSAPIAppID: s.JSAPIAppID, MiniProgramAppID: s.MiniProgramAppID,
		MobileAppID: s.MobileAppID, MerchantSerial: s.MerchantSerial, APIv3Key: s.APIv3Key, PublicKeyID: s.PublicKeyID,
		BaseURL: base, HTTP: p.http, Now: p.Now}
	switch {
	case s.MchID == "":
		return Opened{}, bad("mch_id", "is required")
	case s.AppID == "":
		return Opened{}, bad("app_id", "is required")
	case s.MerchantSerial == "" || strings.Trim(s.MerchantSerial, "0123456789abcdefABCDEF") != "" || len(s.MerchantSerial) > 64:
		return Opened{}, bad("merchant_serial", "must be the serial number of the merchant's API certificate, in hex")
	case len(s.APIv3Key) != 32:
		return Opened{}, bad("apiv3_key", "must be the merchant's APIv3 key, 32 bytes")
	case !httpURL(base):
		return Opened{}, bad("base_url", "must be an http or https URL")
	}
	defaults := []domain.Flow{domain.WeChatNative, domain.WeChatH5, domain.WeChatJSAPI}
	all := append(slices.Clone(defaults), domain.WeChatMiniProgram, domain.WeChatApp)
	if s.MiniProgramAppID != "" {
		defaults = append(defaults, domain.WeChatMiniProgram)
	}
	if s.MobileAppID != "" {
		defaults = append(defaults, domain.WeChatApp)
	}
	flows, err := flowsOf(s.Flows, defaults, all)
	if err != nil {
		return Opened{}, err
	}
	on := func(f domain.Flow) bool { return slices.Contains(flows, f) }
	cfg.Native, cfg.H5, cfg.JSAPI, cfg.MiniProgram, cfg.App = on(domain.WeChatNative), on(domain.WeChatH5), on(domain.WeChatJSAPI), on(domain.WeChatMiniProgram), on(domain.WeChatApp)
	if cfg.MiniProgram && s.MiniProgramAppID == "" {
		return Opened{}, bad("mini_program_app_id", "is required with the flow wechat_mini_program")
	}
	if cfg.App && s.MobileAppID == "" {
		return Opened{}, bad("mobile_app_id", "is required with the flow wechat_app")
	}
	if cfg.PrivateKey, err = provider.ParsePrivateKey([]byte(s.PrivateKey)); err != nil {
		return Opened{}, bad("private_key", "must be the private key of the merchant's API certificate")
	}
	if s.PlatformCert != "" {
		if cfg.PlatformCerts, err = provider.ParseCertificates([]byte(s.PlatformCert)); err != nil {
			return Opened{}, bad("platform_cert", "must be WeChat Pay's platform certificates")
		}
	}
	if s.PublicKeyID != "" || s.PublicKey != "" {
		if !strings.HasPrefix(s.PublicKeyID, wechatpay.PublicKeyPrefix) || len(s.PublicKeyID) == len(wechatpay.PublicKeyPrefix) {
			return Opened{}, bad("public_key_id", "must be the ID of WeChat Pay's public key, PUB_KEY_ID_")
		}
		if cfg.PublicKey, err = provider.ParsePublicKey([]byte(s.PublicKey)); err != nil {
			return Opened{}, bad("public_key", "must be WeChat Pay's public key")
		}
	}
	if cfg.PublicKey == nil && len(cfg.PlatformCerts) == 0 {
		return Opened{}, bad("public_key", "set WeChat Pay's public key, or its platform certificates")
	}
	if cfg.NotifyURL, err = p.callback(domain.WeChatPay); err != nil {
		return Opened{}, bad("", "%s", err)
	}
	ch, err := wechatpay.New(cfg)
	if err != nil {
		return Opened{}, err
	}
	live := own(base, "api.mch.weixin.qq.com", "api2.mch.weixin.qq.com")
	return Opened{Provider: domain.WeChatPay, Channel: ch, Bills: s.Bills, account: Account{ID: s.MchID, Live: live, Simulated: !live}}, nil
}

// AppStore is the settings of an In-App Purchase key of App Store Connect.
type AppStore struct {
	IssuerID string `toml:"issuer_id"`
	KeyID    string `toml:"key_id"`
	// PrivateKey is the .p8 file that App Store Connect gives once.
	PrivateKey string `toml:"private_key" secret:"true"`
	// Environment is production or sandbox, production when empty.
	Environment string `toml:"environment"`
	// OCSPDisabled leaves out asking Apple whether it revoked the certificates
	// it signs with.
	OCSPDisabled bool `toml:"ocsp_disabled"`
	// BaseURL and RootCert replace Apple's API and root certificates, both at
	// once, for a fake.
	BaseURL  string `toml:"base_url"`
	RootCert string `toml:"root_cert"`
}

func (p *Providers) appstore(s AppStore, apps []appstore.App) (Opened, error) {
	cfg := appstore.Config{IssuerID: s.IssuerID, KeyID: s.KeyID, BaseURL: s.BaseURL, SkipOCSP: s.OCSPDisabled, HTTP: p.http,
		Apps: apps, Retry: p.Retry("appstore"), Now: p.Now}
	switch s.Environment {
	case "", "production":
		cfg.Environment = appstore.Production
	case "sandbox":
		cfg.Environment = appstore.Sandbox
	default:
		return Opened{}, bad("environment", "must be production or sandbox")
	}
	simulated := s.BaseURL != ""
	switch {
	case s.IssuerID == "":
		return Opened{}, bad("issuer_id", "is required")
	case s.KeyID == "":
		return Opened{}, bad("key_id", "is required")
	case simulated != (s.RootCert != ""):
		return Opened{}, bad("base_url", "goes with root_cert: both replace Apple, for a fake")
	case simulated && !httpURL(s.BaseURL):
		return Opened{}, bad("base_url", "must be an http or https URL")
	case simulated && ofApple(s.BaseURL):
		// Whoever has such a root can make purchases up.
		return Opened{}, bad("root_cert", "is for a fake: Apple's API is read with Apple's own roots")
	}
	var err error
	if cfg.PrivateKey, err = appstore.ParseKey([]byte(s.PrivateKey)); err != nil {
		return Opened{}, bad("private_key", "must be the .p8 file of an In-App Purchase key")
	}
	if simulated {
		if cfg.Roots, err = provider.ParseCertificates([]byte(s.RootCert)); err != nil {
			return Opened{}, bad("root_cert", "must be certificates in PEM")
		}
	}
	ac, err := appstore.New(cfg)
	if err != nil {
		return Opened{}, bad("", "%s", strings.TrimPrefix(err.Error(), "appstore: "))
	}
	o := Opened{Provider: domain.AppStore, AppStore: ac, account: Account{ID: s.IssuerID, Live: cfg.Environment == appstore.Production && !simulated, Simulated: simulated}}
	for _, a := range apps {
		o.bundles = append(o.bundles, a.BundleID)
	}
	return o, nil
}
