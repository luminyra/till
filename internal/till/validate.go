package till

import (
	"net"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/luminyra/hail"
	"github.com/luminyra/seal/box"
	"github.com/luminyra/seal/pass"
	"github.com/luminyra/till/event"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/rpc"
	"github.com/luminyra/veto"
)

var (
	appPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	hookPath   = regexp.MustCompile(`^(/[A-Za-z0-9._~-]+)+$`)
	atPattern  = regexp.MustCompile(`^([01][0-9]|2[0-3]):([0-5][0-9])$`)
)

// internalPaths are what the internal listener serves of its own.
var internalPaths = []string{"/metrics", "/livez", "/readyz", "/reconciliations", "/closures"}

// MinKeySize is the least length of a till key: the prefix and the 26
// characters of crypto/rand.Text, 128 bits, which till key prints.
const MinKeySize = len(rpc.KeyPrefix) + 26

func at(list string, i int) string { return list + "[" + strconv.Itoa(i) + "]" }

func address(p *veto.Collector, field, addr string) {
	if _, _, err := net.SplitHostPort(addr); err != nil {
		p.Addf(field, "must be host:port")
	}
}

func positive(p *veto.Collector, field string, d time.Duration) {
	if d <= 0 {
		p.Addf(field, "must be positive")
	}
}

func httpURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
}

// Validate reports every invalid setting at once, as a *veto.Error. The
// sections check themselves, in methods that conf does not call a second
// time; the rest relates one to another.
func (c *Config) Validate() error {
	var p veto.Collector
	c.validateApps(&p)
	p.Check("auth", c.Auth.validate())
	p.Check("ward", c.Ward.validate())
	for app := range c.Ward.Webhook.AppSecrets {
		if !slices.Contains(c.AppIDs(), app) {
			p.Addf("ward.webhook.app_secrets."+app, "names no app in apps")
		}
	}
	for app := range c.Ward.SecretKeys {
		if !slices.Contains(c.AppIDs(), app) {
			p.Addf("ward.secret_keys."+app, "names no app in apps")
		}
	}
	if o := c.Ward.Origin; o != "" {
		if u, err := url.Parse(o); err != nil || !httpURL(o) || strings.Trim(u.Path, "/") != "" {
			p.Addf("ward.origin", "must be an http or https origin, such as https://auth.example.com")
		} else if u.Scheme == "http" && !c.Auth.JWKS.AllowHTTP && !veto.Loopback(u.Hostname()) {
			p.Addf("ward.origin", "must be https, since the secret keys are sent there, or set auth.jwks.allow_http")
		}
	}
	if c.Ward.Webhook.Configured() && c.Internal.Disabled {
		p.Addf("ward.webhook", "is served on the internal listener, which is disabled")
	}
	p.Check("stripe", c.Stripe.validate())
	p.Check("alipay", c.Alipay.validate())
	p.Check("wechatpay", c.WeChatPay.validate())
	p.Check("appstore", c.AppStore.validate())
	c.validateAppStore(&p)
	c.validateProviders(&p)
	p.Check("payments", c.Payments.validate())
	p.Check("reconciliation", c.Reconciliation.validate())
	p.Check("database", c.Database.Validate())
	p.Check("events", c.Events.validate())
	p.Check("push", c.Push.validate())
	p.Check("webhooks", c.Webhooks.validate())
	address(&p, "http.addr", c.HTTP.Addr)
	address(&p, "grpc.addr", c.GRPC.Addr)
	p.Check("admin", c.Admin.validate())
	if c.Admin.Enabled() {
		if c.Auth.Issuer == "" {
			p.Addf("auth.issuer", "is required with admin.console_app")
		}
		if slices.Contains(c.AppIDs(), c.Admin.ConsoleApp) {
			p.Addf("admin.console_app", "must be an app of its own: the users of an app that till serves are customers")
		}
	}
	if !c.Internal.Disabled {
		address(&p, "internal.addr", c.Internal.Addr)
	}
	return p.Err()
}

// validateApps checks the apps, whose IDs and keys must differ.
func (c *Config) validateApps(p *veto.Collector) {
	if len(c.Apps) == 0 {
		p.Addf("apps", "must list at least one app")
	}
	seen, keys := map[string]bool{}, map[string]bool{}
	for i, a := range c.Apps {
		field := at("apps", i)
		p.Check(field, a.validate())
		if seen[a.ID] {
			p.Addf(field+".id", "is listed twice")
		}
		seen[a.ID] = true
		for j, k := range a.Keys {
			if keys[k] {
				p.Addf(at(field+".keys", j), "is used twice")
			}
			keys[k] = true
		}
	}
}

// validateProviders checks what the providers of payments need of the other
// sections and of one another.
func (c *Config) validateProviders(p *veto.Collector) {
	trades := c.Alipay.Enabled() || c.WeChatPay.Enabled()
	if !c.Stripe.Enabled() && !trades && !c.AppStore.Enabled() {
		p.Addf("stripe", "configure at least one provider: stripe, alipay, wechatpay or appstore")
	}
	if !c.Stripe.Enabled() && plansOf(*c, func(l Plan) bool { return l.StripePrice != "" }) {
		p.Addf("apps.plans", "plans with a stripe_price need stripe")
	}
	takesCNY := len(c.Payments.Currencies) == 0 || slices.ContainsFunc(c.Payments.Currencies, func(cur string) bool { return strings.EqualFold(cur, domain.CNY) })
	if trades && !takesCNY {
		p.Addf("payments.currencies", "must list CNY, which Alipay and WeChat Pay take")
	}
	paths := map[string]string{}
	for _, hook := range []struct {
		field, path string
		enabled     bool
	}{
		{"stripe.webhook_path", c.Stripe.WebhookPath, c.Stripe.Enabled()},
		{"alipay.notify_path", c.Alipay.NotifyPath, c.Alipay.Enabled()},
		{"wechatpay.notify_path", c.WeChatPay.NotifyPath, c.WeChatPay.Enabled()},
		{"appstore.notify_path", c.AppStore.NotifyPath, c.AppStore.Enabled()},
	} {
		if !hook.enabled || hook.path == "" {
			continue
		}
		if other, ok := paths[hook.path]; ok {
			p.Addf(hook.field, "must differ from %s", other)
		}
		paths[hook.path] = hook.field
	}
}

func (a App) validate() error {
	var p veto.Collector
	if !appPattern.MatchString(a.ID) {
		p.Addf("id", "must be 1 to 64 letters, digits and ._-")
	}
	for i, k := range a.Keys {
		if !strings.HasPrefix(k, rpc.KeyPrefix) || len(k) < MinKeySize {
			p.Addf(at("keys", i), "must be a till key, %s and at least 26 more characters; till key makes one", rpc.KeyPrefix)
		}
	}
	p.Check("webhook", a.Webhook.validate())
	p.Check("top_up", a.TopUp.validate())
	packs := map[string]bool{}
	for i, pack := range a.Packs {
		p.Check(at("packs", i), pack.validate())
		if packs[pack.ID] {
			p.Addf(at("packs", i)+".id", "is listed twice")
		}
		packs[pack.ID] = true
	}
	plans := map[string]bool{}
	for i, plan := range a.Plans {
		p.Check(at("plans", i), plan.validate())
		if plans[plan.ID] {
			p.Addf(at("plans", i)+".id", "is listed twice")
		}
		plans[plan.ID] = true
	}
	return p.Err()
}

func (w AppWebhook) validate() error {
	if !w.Enabled {
		return nil
	}
	var p veto.Collector
	if !httpURL(w.URL) {
		p.Addf("url", "must be an http or https URL")
	}
	if len(w.Secrets) == 0 {
		p.Addf("secrets", "must list at least one secret")
	}
	for i, s := range w.Secrets {
		if _, err := hail.ParseSecret(s); err != nil {
			p.Addf(at("secrets", i), "must be a webhook secret, whsec_ and base64 of at least 16 bytes")
		}
	}
	for i, pattern := range w.Types {
		if !slices.ContainsFunc(event.Types, func(t event.Type) bool { return t.Matches(pattern) }) {
			p.Addf(at("types", i), "matches no event type")
		}
	}
	return p.Err()
}

func (t TopUp) validate() error {
	var p veto.Collector
	validateCurrencies(&p, t.Currencies)
	if t.Min < 0 || t.Max < 0 || t.Max > 0 && t.Max < t.Min {
		p.Addf("", "min and max must not be negative, and max at least min")
	}
	return p.Err()
}

func validateCurrencies(p *veto.Collector, currencies []string) {
	for i, cur := range currencies {
		if !domain.ValidCurrency(strings.ToUpper(cur)) {
			p.Addf(at("currencies", i), "must be an ISO 4217 code")
		}
	}
}

func (k Pack) validate() error {
	var p veto.Collector
	if !domain.ValidPackID(k.ID) {
		p.Addf("id", "must be 1 to 64 letters, digits and ._-")
	}
	if len(k.Name) > 200 {
		p.Addf("name", "must be at most 200 bytes")
	}
	if k.Amount <= 0 || k.Amount > 99_999_999 {
		p.Addf("amount", "must be from 1 to 99999999")
	}
	if !domain.ValidCurrency(strings.ToUpper(k.Currency)) {
		p.Addf("currency", "must be an ISO 4217 code")
	}
	if k.Credit <= 0 || k.Credit > domain.MaxPackCredit {
		p.Addf("credit", "must be from 1 to 1000000000")
	}
	if k.CreditCurrency != "" && !domain.ValidCurrency(strings.ToUpper(k.CreditCurrency)) {
		p.Addf("credit_currency", "must be three letters")
	}
	return p.Err()
}

func (l Plan) validate() error {
	var p veto.Collector
	if !domain.ValidPlanID(l.ID) {
		p.Addf("id", "must be 1 to 64 letters, digits and ._-")
	}
	if !strings.HasPrefix(l.StripePrice, "price_") && (l.StripePrice != "" || len(l.AppStoreProducts) == 0) {
		p.Addf("stripe_price", "must be a Stripe price, price_; only a plan with appstore_products may leave it out")
	}
	if len(l.Name) > 200 {
		p.Addf("name", "must be at most 200 bytes")
	}
	if l.TrialDays < 0 || l.TrialDays > 730 {
		p.Addf("trial_days", "must be 0 to 730")
	}
	return p.Err()
}

func (a Auth) validate() error {
	var p veto.Collector
	if a.Issuer == "" {
		if len(a.GatewaySecrets) > 0 {
			p.Addf("issuer", "is required with gateway_secrets")
		}
		return p.Err()
	}
	if !httpURL(a.Issuer) {
		p.Addf("issuer", "must be ward's public URL, such as https://auth.example.com")
	}
	// ward's keys are read from the issuer unless jwks_url says otherwise.
	field, keys := "issuer", a.Issuer
	if a.JWKSURL != "" {
		field, keys = "jwks_url", a.JWKSURL
		if !httpURL(keys) {
			p.Addf(field, "must be an http or https URL")
		}
	}
	if u, err := url.Parse(keys); err == nil && u.Scheme == "http" && !a.JWKS.AllowHTTP && !veto.Loopback(u.Hostname()) {
		p.Addf(field, "must be https to read ward's keys, or set auth.jwks.allow_http")
	}
	p.Check("jwks", a.JWKS.Validate())
	if a.Leeway < 0 {
		p.Addf("leeway", "must not be negative")
	}
	for i, s := range a.GatewaySecrets {
		if b, err := box.DecodeBase64(s); err != nil || len(b) < pass.MinSecretSize {
			p.Addf(at("gateway_secrets", i), "must be base64 of at least %d bytes", pass.MinSecretSize)
		}
	}
	return p.Err()
}

func (w Ward) validate() error {
	var p veto.Collector
	if e := w.Events; e.Enabled {
		if e.NATS.URL == "" {
			p.Addf("events.nats.url", "is required with ward.events on")
		}
		if e.SubjectPrefix == "" || strings.ContainsAny(e.SubjectPrefix, " *>") {
			p.Addf("events.subject_prefix", "must be a NATS subject without wildcards")
		}
		if e.Stream == "" {
			p.Addf("events.stream", "is required with ward.events on")
		}
		if e.Group == "" || strings.ContainsAny(e.Group, " .*>") {
			p.Addf("events.group", "must be a name without spaces, dots and wildcards")
		}
	}
	for app, key := range w.SecretKeys {
		if !strings.HasPrefix(key, "sk_") {
			p.Addf("secret_keys."+app, "must be a secret key that ward issued, starting with sk_")
		}
	}
	h := w.Webhook
	if !h.Configured() {
		return p.Err()
	}
	if !hookPath.MatchString(h.Path) || slices.Contains(internalPaths, h.Path) {
		p.Addf("webhook.path", "must be a path of its own on the internal listener, such as /hooks/ward")
	}
	secrets := func(field string, list []string) {
		for i, s := range list {
			if _, err := hail.ParseSecret(s); err != nil {
				p.Addf(at(field, i), "must be a webhook secret, whsec_ and base64 of at least 16 bytes")
			}
		}
	}
	secrets("webhook.secrets", h.Secrets)
	for app, list := range h.AppSecrets {
		if len(list) == 0 {
			p.Addf("webhook.app_secrets."+app, "must list at least one secret")
		}
		secrets("webhook.app_secrets."+app, list)
	}
	return p.Err()
}

func (s Stripe) validate() error {
	if !s.Enabled() {
		return nil
	}
	var p veto.Collector
	if !strings.HasPrefix(s.SecretKey, "sk_") && !strings.HasPrefix(s.SecretKey, "rk_") {
		p.Addf("secret_key", "must be a Stripe secret key, sk_ or rk_")
	}
	if len(s.WebhookSecrets) == 0 {
		p.Addf("webhook_secrets", "must list the signing secret of the webhook endpoint")
	}
	for i, secret := range s.WebhookSecrets {
		if !strings.HasPrefix(secret, "whsec_") {
			p.Addf(at("webhook_secrets", i), "must be a signing secret, whsec_")
		}
	}
	if !strings.HasPrefix(s.WebhookPath, "/") {
		p.Addf("webhook_path", "must be a path")
	}
	if !httpURL(s.BaseURL) {
		p.Addf("base_url", "must be an http or https URL")
	}
	positive(&p, "webhook_tolerance", s.WebhookTolerance)
	positive(&p, "timeout", s.Timeout)
	return p.Err()
}

func (y Payments) validate() error {
	var p veto.Collector
	validateCurrencies(&p, y.Currencies)
	positive(&p, "trade_timeout", y.TradeTimeout)
	if y.TradeTimeout >= y.AbandonAfter {
		p.Addf("trade_timeout", "must be below abandon_after")
	}
	positive(&p, "poll_interval", y.PollInterval)
	positive(&p, "poll_after", y.PollAfter)
	positive(&p, "hold_timeout", y.HoldTimeout)
	positive(&p, "event_retention", y.EventRetention)
	if y.AbandonAfter <= y.PollAfter {
		p.Addf("abandon_after", "must be above poll_after")
	}
	return p.Err()
}

func (r Reconciliation) validate() error {
	if r.Disabled {
		return nil
	}
	var p veto.Collector
	if !atPattern.MatchString(r.At) {
		p.Addf("at", "must be hh:mm")
	}
	if r.Days < 1 || r.Days > 31 {
		p.Addf("days", "must be 1 to 31")
	}
	return p.Err()
}

func (e Events) validate() error {
	if !e.Enabled {
		return nil
	}
	var p veto.Collector
	if e.NATS.URL == "" {
		p.Addf("nats.url", "is required with events on")
	}
	if e.SubjectPrefix == "" || strings.ContainsAny(e.SubjectPrefix, " *>") {
		p.Addf("subject_prefix", "must be a NATS subject without wildcards")
	}
	if e.Stream == "" {
		p.Addf("stream", "is required with events on")
	}
	positive(&p, "interval", e.Interval)
	if e.Concurrency < 1 {
		p.Addf("concurrency", "must be positive")
	}
	return p.Err()
}

func (s Push) validate() error {
	if !s.Enabled {
		return nil
	}
	var p veto.Collector
	if s.NATS.URL == "" {
		p.Addf("nats.url", "is required with push on")
	}
	if s.Service < 1 || s.Service > 0xffff {
		p.Addf("service", "must be 1 to 65535")
	}
	if s.RoutesBucket == "" || strings.ContainsAny(s.RoutesBucket, " .*>") {
		p.Addf("routes_bucket", "must be a bucket name")
	}
	if s.Prefix == "" || strings.ContainsAny(s.Prefix, " *>") {
		p.Addf("prefix", "must be a NATS subject without wildcards")
	}
	if s.Queue < 1 {
		p.Addf("queue", "must be positive")
	}
	positive(&p, "timeout", s.Timeout)
	return p.Err()
}

func (w Webhooks) validate() error {
	var p veto.Collector
	positive(&p, "interval", w.Interval)
	positive(&p, "timeout", w.Timeout)
	positive(&p, "lifetime", w.Lifetime)
	return p.Err()
}

func (a Admin) validate() error {
	if !a.Enabled() {
		return nil
	}
	var p veto.Collector
	if len(a.AdminRoles) == 0 {
		p.Addf("admin_roles", "must name a role")
	}
	for field, roles := range map[string][]string{"admin_roles": a.AdminRoles, "viewer_roles": a.ViewerRoles} {
		for i, r := range roles {
			if strings.TrimSpace(r) == "" {
				p.Addf(at(field, i), "must not be empty")
			}
		}
	}
	address(&p, "addr", a.Addr)
	for i, o := range a.CORSOrigins {
		u, err := url.Parse(o)
		if err != nil || !httpURL(o) || strings.Contains(u.Host, "*") || u.Scheme+"://"+u.Host != o {
			p.Addf(at("cors_origins", i), "must be an origin, such as https://pay-console.example.com, without a path")
		}
	}
	return p.Err()
}
