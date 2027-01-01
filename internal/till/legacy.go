package till

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/luminyra/cask"
	"github.com/luminyra/codec/toml"
	"github.com/luminyra/conf/stored"
	"github.com/luminyra/hail"
	"github.com/luminyra/srv"
	"github.com/luminyra/till/internal/adapter/persistence/migrations"
	"github.com/luminyra/till/internal/adapter/providers"
	"github.com/luminyra/till/internal/application/settings"
	"github.com/luminyra/till/internal/domain"
)

// What a configuration file held before the providers and the apps moved to the
// database. Only till import reads it.

type legacyConfig struct {
	Apps      []legacyApp       `toml:"apps"`
	Stripe    legacyStripe      `toml:"stripe"`
	Alipay    legacyAlipay      `toml:"alipay"`
	WeChatPay legacyWeChatPay   `toml:"wechatpay"`
	AppStore  legacyAppStore    `toml:"appstore"`
	WardKeys  map[string]string `toml:"ward_keys" secret:"true"`
}

type legacyApp struct {
	ID      string   `toml:"id"`
	Keys    []string `toml:"keys" secret:"true"`
	Webhook struct {
		Enabled bool     `toml:"enabled"`
		URL     string   `toml:"url"`
		Secrets []string `toml:"secrets" secret:"true"`
		Types   []string `toml:"types"`
	} `toml:"webhook"`
	TopUp struct {
		Currencies []string `toml:"currencies"`
		Min        int64    `toml:"min"`
		Max        int64    `toml:"max"`
	} `toml:"top_up"`
	Plans []struct {
		ID               string   `toml:"id"`
		Name             string   `toml:"name"`
		StripePrice      string   `toml:"stripe_price"`
		Amount           int64    `toml:"amount"`
		Currency         string   `toml:"currency"`
		Interval         string   `toml:"interval"`
		IntervalCount    int      `toml:"interval_count"`
		TrialDays        int      `toml:"trial_days"`
		UserSelectable   bool     `toml:"user_selectable"`
		AppStoreProducts []string `toml:"appstore_products"`
	} `toml:"plans"`
	Packs []struct {
		ID               string   `toml:"id"`
		Name             string   `toml:"name"`
		Amount           int64    `toml:"amount"`
		Currency         string   `toml:"currency"`
		Credit           int64    `toml:"credit"`
		CreditCurrency   string   `toml:"credit_currency"`
		UserSelectable   bool     `toml:"user_selectable"`
		AppStoreProducts []string `toml:"appstore_products"`
	} `toml:"packs"`
	AppStore struct {
		BundleID          string `toml:"bundle_id"`
		AppleID           int64  `toml:"apple_id"`
		SubscriptionGroup string `toml:"subscription_group"`
	} `toml:"appstore"`
}

type legacyStripe struct {
	SecretKey        string        `toml:"secret_key" secret:"true"`
	WebhookSecrets   []string      `toml:"webhook_secrets" secret:"true"`
	WebhookPath      string        `toml:"webhook_path"`
	WebhookTolerance time.Duration `toml:"webhook_tolerance"`
	BaseURL          string        `toml:"base_url"`
	APIVersion       string        `toml:"api_version"`
	Timeout          time.Duration `toml:"timeout"`
}

type legacyBills struct {
	Enabled bool `toml:"enabled"`
}

type legacyAlipay struct {
	Simulated      bool          `toml:"simulated"`
	AppID          string        `toml:"app_id"`
	SellerID       string        `toml:"seller_id"`
	PrivateKey     string        `toml:"private_key" secret:"true"`
	PrivateKeyFile string        `toml:"private_key_file"`
	PublicKey      string        `toml:"public_key"`
	PublicKeyFile  string        `toml:"public_key_file"`
	AppCertFile    string        `toml:"app_cert_file"`
	AlipayCertFile string        `toml:"alipay_cert_file"`
	RootCertFile   string        `toml:"root_cert_file"`
	Gateway        string        `toml:"gateway"`
	NotifyURL      string        `toml:"notify_url"`
	NotifyPath     string        `toml:"notify_path"`
	ReturnURL      string        `toml:"return_url"`
	Flows          []string      `toml:"flows"`
	Timeout        time.Duration `toml:"timeout"`
	Bills          legacyBills   `toml:"bills"`
}

type legacyWeChatPay struct {
	Simulated        bool          `toml:"simulated"`
	MchID            string        `toml:"mch_id"`
	AppID            string        `toml:"app_id"`
	JSAPIAppID       string        `toml:"jsapi_app_id"`
	MiniProgramAppID string        `toml:"mini_program_app_id"`
	MobileAppID      string        `toml:"mobile_app_id"`
	MerchantSerial   string        `toml:"merchant_serial"`
	PrivateKey       string        `toml:"private_key" secret:"true"`
	PrivateKeyFile   string        `toml:"private_key_file"`
	APIv3Key         string        `toml:"apiv3_key" secret:"true"`
	PlatformCertFile string        `toml:"platform_cert_file"`
	PublicKeyID      string        `toml:"public_key_id"`
	PublicKey        string        `toml:"public_key"`
	PublicKeyFile    string        `toml:"public_key_file"`
	BaseURL          string        `toml:"base_url"`
	NotifyURL        string        `toml:"notify_url"`
	NotifyPath       string        `toml:"notify_path"`
	Flows            []string      `toml:"flows"`
	Timeout          time.Duration `toml:"timeout"`
	Bills            legacyBills   `toml:"bills"`
}

type legacyAppStore struct {
	IssuerID       string        `toml:"issuer_id"`
	KeyID          string        `toml:"key_id"`
	PrivateKey     string        `toml:"private_key" secret:"true"`
	PrivateKeyFile string        `toml:"private_key_file"`
	Environment    string        `toml:"environment"`
	NotifyPath     string        `toml:"notify_path"`
	OCSPDisabled   bool          `toml:"ocsp_disabled"`
	BaseURL        string        `toml:"base_url"`
	RootCertFile   string        `toml:"root_cert_file"`
	Timeout        time.Duration `toml:"timeout"`
}

// movedKeys are the tables that till import reads.
var movedKeys = []string{"apps", "stripe", "alipay", "wechatpay", "appstore"}

// readLegacy reads what moved out of a configuration file, whose other settings
// are none of its business. The secrets that TILL_ variables gave are read from
// them, as till did.
func readLegacy(path string, lookup func(string) (string, bool)) (legacyConfig, error) {
	var cfg legacyConfig
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, err
	}
	var all map[string]any
	if err := toml.Unmarshal(data, &all); err != nil {
		return cfg, fmt.Errorf("%s: %w", path, err)
	}
	keys, _ := all["ward"].(map[string]any)
	maps.DeleteFunc(all, func(key string, _ any) bool { return !slices.Contains(movedKeys, key) })
	if keys["secret_keys"] != nil {
		all["ward_keys"] = keys["secret_keys"]
	}
	if data, err = toml.Marshal(all); err == nil {
		err = toml.Unmarshal(data, &cfg)
	}
	if err != nil {
		return cfg, fmt.Errorf("%s: %w", path, err)
	}
	for name, to := range map[string]*string{
		"TILL_STRIPE_SECRET_KEY": &cfg.Stripe.SecretKey, "TILL_STRIPE_BASE_URL": &cfg.Stripe.BaseURL,
		"TILL_ALIPAY_PRIVATE_KEY": &cfg.Alipay.PrivateKey, "TILL_WECHATPAY_PRIVATE_KEY": &cfg.WeChatPay.PrivateKey,
		"TILL_WECHATPAY_APIV3_KEY": &cfg.WeChatPay.APIv3Key, "TILL_APPSTORE_PRIVATE_KEY": &cfg.AppStore.PrivateKey,
	} {
		if v, ok := lookup(name); ok {
			*to = v
		}
	}
	if v, ok := lookup("TILL_STRIPE_WEBHOOK_SECRETS"); ok {
		cfg.Stripe.WebhookSecrets = strings.Split(v, ",")
	}
	if len(cfg.Apps) == 0 {
		return cfg, fmt.Errorf("%s has no [[apps]]: there is nothing to import", path)
	}
	return cfg, nil
}

// moved turns the old configuration into what the database holds. notes are
// what an operator has to do or know. Files are named as they are here, beside
// the configuration in dir when their names are relative.
func (c legacyConfig) moved(dir string, callback func(domain.Provider) string) (in settings.Import, notes []string, err error) {
	var problems []error
	problem := func(format string, args ...any) { problems = append(problems, fmt.Errorf(format, args...)) }
	note := func(format string, args ...any) { notes = append(notes, fmt.Sprintf(format, args...)) }
	file := func(setting, inline, path string) string {
		if path == "" {
			return inline
		}
		if inline != "" {
			problem("%s: is set, and its file is too", setting)
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			problem("%s_file: cannot read %s", setting, path)
		}
		return strings.TrimSpace(string(data))
	}
	// Two secrets are the one of now and the one before.
	two := func(setting string, list []string) (now, old string) {
		switch len(list) {
		case 0:
		case 1:
			now = strings.TrimSpace(list[0])
		case 2:
			now, old = strings.TrimSpace(list[0]), strings.TrimSpace(list[1])
		default:
			problem("%s: has more than two, the current one and the one before; remove those no longer used", setting)
		}
		return now, old
	}
	add := func(p domain.Provider, path string, cfg any) {
		if now := providers.CallbackPath(p); path != "" && path != now {
			note("%s posts to %s from now on, no longer to %s: change it there", settings.Names[p], cmp.Or(callback(p), now), path)
		}
		plain, secrets := stored.Flatten(cfg)
		in.Channels = append(in.Channels, settings.SaveChannel{Provider: p, Enabled: true, Plain: plain, Secrets: secrets})
	}
	posts := func(p domain.Provider, before string) {
		if now := callback(p); before != "" && now != "" && before != now {
			note("%s is told to post to %s from now on, no longer to %s", settings.Names[p], now, shown(before))
		}
	}
	if s := c.Stripe; s.SecretKey != "" {
		now, old := two("stripe.webhook_secrets", s.WebhookSecrets)
		x := providers.Stripe{SecretKey: s.SecretKey, WebhookSecret: now, APIVersion: s.APIVersion, BaseURL: other(s.BaseURL, "https://api.stripe.com")}
		add(domain.Stripe, s.WebhookPath, x)
		if old != "" {
			ch := &in.Channels[len(in.Channels)-1]
			ch.Earlier = old
			note("Stripe's earlier signing secret is taken for 7 more days")
		}
	}
	if a := c.Alipay; a.AppID != "" || a.Simulated {
		add(domain.Alipay, a.NotifyPath, providers.Alipay{Simulated: a.Simulated, AppID: a.AppID, SellerID: a.SellerID,
			PrivateKey: file("alipay.private_key", a.PrivateKey, a.PrivateKeyFile), PublicKey: file("alipay.public_key", a.PublicKey, a.PublicKeyFile),
			AppCert: file("alipay.app_cert", "", a.AppCertFile), AlipayCert: file("alipay.alipay_cert", "", a.AlipayCertFile), RootCert: file("alipay.root_cert", "", a.RootCertFile),
			Gateway: other(a.Gateway, "https://openapi.alipay.com/gateway.do"), ReturnURL: a.ReturnURL, Flows: a.Flows, Bills: a.Bills.Enabled})
		posts(domain.Alipay, a.NotifyURL)
	}
	if w := c.WeChatPay; w.MchID != "" || w.Simulated {
		add(domain.WeChatPay, w.NotifyPath, providers.WeChatPay{Simulated: w.Simulated, MchID: w.MchID, AppID: w.AppID, JSAPIAppID: w.JSAPIAppID, MiniProgramAppID: w.MiniProgramAppID,
			MobileAppID: w.MobileAppID, MerchantSerial: w.MerchantSerial, PrivateKey: file("wechatpay.private_key", w.PrivateKey, w.PrivateKeyFile), APIv3Key: w.APIv3Key,
			PlatformCert: file("wechatpay.platform_cert", "", w.PlatformCertFile), PublicKeyID: w.PublicKeyID, PublicKey: file("wechatpay.public_key", w.PublicKey, w.PublicKeyFile),
			BaseURL: other(w.BaseURL, "https://api.mch.weixin.qq.com"), Flows: w.Flows, Bills: w.Bills.Enabled})
		posts(domain.WeChatPay, w.NotifyURL)
	}
	if a := c.AppStore; a.IssuerID != "" {
		add(domain.AppStore, a.NotifyPath, providers.AppStore{IssuerID: a.IssuerID, KeyID: a.KeyID, PrivateKey: file("appstore.private_key", a.PrivateKey, a.PrivateKeyFile),
			Environment: a.Environment, OCSPDisabled: a.OCSPDisabled, BaseURL: a.BaseURL, RootCert: file("appstore.root_cert", "", a.RootCertFile)})
	}
	seen, used := map[string]bool{}, map[string]bool{}
	for i, a := range c.Apps {
		if seen[a.ID] {
			problem("%s.id: is listed twice", at("apps", i))
		}
		seen[a.ID] = true
		x := settings.ImportApp{ID: a.ID, Keys: a.Keys,
			TopUpCurrencies: a.TopUp.Currencies, TopUpMin: a.TopUp.Min, TopUpMax: a.TopUp.Max,
			BundleID: a.AppStore.BundleID, AppleID: a.AppStore.AppleID, SubscriptionGroup: a.AppStore.SubscriptionGroup}
		for j, k := range a.Keys {
			if !strings.HasPrefix(k, settings.KeyPrefix) || len(k) < settings.MinKeySize {
				problem("%s.%s: must be a till key, %s and at least 26 more characters", at("apps", i), at("keys", j), settings.KeyPrefix)
			}
			if used[k] {
				problem("%s.%s: is used twice", at("apps", i), at("keys", j))
			}
			used[k] = true
		}
		if len(a.Keys) > settings.MaxKeys {
			problem("%s.keys: has more than %d keys", at("apps", i), settings.MaxKeys)
		}
		// A webhook that is off may be half filled in.
		now, old := two(at("apps", i)+".webhook.secrets", a.Webhook.Secrets)
		whole := a.Webhook.URL != "" && now != ""
		for _, s := range []string{now, old} {
			if _, err := hail.ParseSecret(s); s != "" && err != nil {
				whole = false
			}
		}
		switch {
		case whole:
			x.WebhookEnabled, x.WebhookURL, x.WebhookTypes = a.Webhook.Enabled, a.Webhook.URL, a.Webhook.Types
			x.Secrets.WebhookSecret, x.Secrets.WebhookSecretOld = now, old
		case a.Webhook.Enabled:
			problem("%s.webhook: needs a url and secrets, whsec_ and base64 of at least 16 bytes", at("apps", i))
		case a.Webhook.URL != "" || now != "":
			note("app %s: its webhook was off and is incomplete, so it is left out", a.ID)
		}
		if key := c.WardKeys[a.ID]; strings.HasPrefix(key, "sk_") {
			note("app %s: its key at ward, sk_, is left out, since it can change users: enter one that only reads, rk_, in the console", a.ID)
		} else {
			x.Secrets.WardKey = key
		}
		offer := func(id, name string, selectable bool, products []string) settings.Offer {
			return settings.Offer{App: a.ID, ID: id, Name: name, UserSelectable: selectable, OnSale: true, AppStoreProducts: products}
		}
		for _, p := range a.Plans {
			x.Plans = append(x.Plans, settings.SavePlan{Offer: offer(p.ID, p.Name, p.UserSelectable, p.AppStoreProducts), StripePrice: p.StripePrice, TrialDays: p.TrialDays,
				Amount: p.Amount, Currency: p.Currency, Interval: domain.Interval(p.Interval), IntervalCount: p.IntervalCount})
		}
		for _, p := range a.Packs {
			x.Packs = append(x.Packs, settings.SavePack{Offer: offer(p.ID, p.Name, p.UserSelectable, p.AppStoreProducts),
				Amount: p.Amount, Currency: p.Currency, Credit: p.Credit, CreditCurrency: p.CreditCurrency})
		}
		in.Apps = append(in.Apps, x)
	}
	for app := range c.WardKeys {
		if !seen[app] {
			problem("ward.secret_keys.%s: names no app in apps", app)
		}
	}
	return in, notes, errors.Join(problems...)
}

// other returns an address unless it is the provider's own, which needs no
// setting.
func other(address, own string) string {
	if u, err := url.Parse(address); err == nil && u.String() == own {
		return ""
	}
	return address
}

// ReadOld reads what till import moves from an old configuration file, and what
// an operator has to know of it. callback returns where a provider is told to
// post from now on.
func ReadOld(path string, lookup func(string) (string, bool), callback func(domain.Provider) string) (settings.Import, []string, error) {
	old, err := readLegacy(path, lookup)
	if err != nil {
		return settings.Import{}, nil, err
	}
	return old.moved(filepath.Dir(path), callback)
}

// shown is an address without its password, to print.
func shown(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return "the address of before"
	}
	return u.Redacted()
}

const importUsage = "usage: till import OLD.toml [-yes] [-config till.toml]"

// Import moves the providers, the apps and what they sell of an old
// configuration file into the database that the new one names, once. It asks
// every provider whether it takes the keys. Without -yes it says what it would
// move and writes nothing. args are what follows "till import".
func Import(ctx context.Context, args []string, o Options, stdout io.Writer) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return srv.UsageError(errors.New(importUsage))
	}
	path, yes, rest := args[0], false, []string{}
	for _, a := range args[1:] {
		if a == "-yes" || a == "--yes" {
			yes = true
		} else {
			rest = append(rest, a)
		}
	}
	lookup := o.Lookup
	if lookup == nil {
		lookup = os.LookupEnv
	}
	cfg, err := Load(rest, lookup, stdout)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return fmt.Errorf("till import: the new configuration, without the providers and [[apps]] and with [secrets]: %w", err)
	}
	return withSettings(ctx, cfg, o.Now, func(ctx context.Context, db *cask.DB, s *settings.Service) error {
		in, notes, err := ReadOld(path, lookup, s.Providers.Callback)
		if err != nil {
			return srv.UsageError(fmt.Errorf("till import: %w", err))
		}
		if yes {
			if err := db.Migrate(ctx, migrations.FS); err != nil {
				return err
			}
		}
		accounts, err := s.Import(ctx, settings.Operator{Name: "import"}, in, yes)
		if err != nil {
			return fmt.Errorf("till import: nothing was written: %w", err)
		}
		for _, p := range slices.Sorted(maps.Keys(accounts)) {
			a := accounts[p]
			kind := "test"
			switch {
			case a.Live:
				kind = "LIVE"
			case a.Simulated:
				kind = "simulated"
			}
			_, _ = fmt.Fprintf(stdout, "%-10s account %s, %s\n", p, strings.TrimSpace(a.ID+" "+a.Name), kind)
		}
		for _, a := range in.Apps {
			hook := "no webhook"
			if a.WebhookURL != "" {
				hook = map[bool]string{true: "webhook on", false: "webhook off"}[a.WebhookEnabled]
			}
			_, _ = fmt.Fprintf(stdout, "app %-6s %d keys, %d plans, %d packs, %s\n", a.ID, len(a.Keys), len(a.Plans), len(a.Packs), hook)
		}
		for _, n := range notes {
			_, _ = fmt.Fprintln(stdout, "note: "+n)
		}
		if !yes {
			_, _ = fmt.Fprintln(stdout, "nothing was written; run this again with -yes to import")
			return nil
		}
		_, _ = fmt.Fprintf(stdout, "imported %d providers and %d apps\n", len(in.Channels), len(in.Apps))
		return nil
	})
}
