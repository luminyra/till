package till

import (
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	dovenats "github.com/luminyra/dove/nats"
	"github.com/luminyra/hail"
	"github.com/luminyra/seal/box"
	"github.com/luminyra/seal/pass"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/veto"
)

var (
	hookPath = regexp.MustCompile(`^(/[A-Za-z0-9._~-]+)+$`)
)

// internalPaths are what the internal listener serves of its own.
var internalPaths = []string{"/metrics", "/livez", "/readyz", "/reconciliations", "/closures"}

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
	if _, err := c.Secrets.Keyring(); err != nil {
		field, message, _ := strings.Cut(err.Error(), ": ")
		p.Addf("secrets."+field, "%s", message)
	}
	for i, n := range c.Channels.AllowNetworks {
		if !n.IsValid() {
			p.Addf(at("channels.allow_networks", i), "must be a network, such as 10.1.2.3/32")
		}
	}
	p.Check("auth", c.Auth.validate())
	p.Check("ward", c.Ward.validate())
	if o := c.Ward.Origin; o != "" {
		if u, err := url.Parse(o); err != nil || !httpURL(o) || strings.Trim(u.Path, "/") != "" {
			p.Addf("ward.origin", "must be an http or https origin, such as https://auth.example.com")
		} else if u.Scheme == "http" && !c.Auth.JWKS.AllowHTTP && !veto.Loopback(u.Hostname()) {
			p.Addf("ward.origin", "must be https, since secret keys are sent there, or set auth.jwks.allow_http")
		}
	}
	if c.Ward.Webhook.Configured() && c.Internal.Disabled {
		p.Addf("ward.webhook", "is served on the internal listener, which is disabled")
	}
	p.Check("payments", c.Payments.validate())
	p.Check("reconciliation", c.Reconciliation.validate())
	p.Check("database", c.Database.Validate())
	p.Check("events", c.Events.validate())
	p.Check("push", c.Push.validate())
	p.Check("webhooks", c.Webhooks.validate())
	address(&p, "http.addr", c.HTTP.Addr)
	if o := c.HTTP.PublicURL; o != "" {
		// This computer's own address is for simulated payments: no provider
		// reaches it, and setting a real one up with it is refused.
		if u, err := url.Parse(o); err != nil || veto.HTTPS()(o) != nil && !loopback(u) || u.RawQuery != "" || u.Fragment != "" {
			p.Addf("http.public_url", "must be an https address, such as https://pay.example.com")
		}
	}
	address(&p, "grpc.addr", c.GRPC.Addr)
	p.Check("admin", c.Admin.validate())
	if c.Admin.Enabled() && c.Auth.Issuer == "" {
		p.Addf("auth.issuer", "is required with admin.console_app")
	}
	if !c.Internal.Disabled {
		address(&p, "internal.addr", c.Internal.Addr)
	}
	return p.Err()
}

// loopback reports whether an address is an http one of this computer.
func loopback(u *url.URL) bool {
	a, err := netip.ParseAddr(u.Hostname())
	return u.Scheme == "http" && u.User == nil && (u.Hostname() == "localhost" || err == nil && a.IsLoopback())
}

func validateCurrencies(p *veto.Collector, currencies []string) {
	for i, cur := range currencies {
		if !domain.ValidCurrency(strings.ToUpper(cur)) {
			p.Addf(at("currencies", i), "must be an ISO 4217 code")
		}
	}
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
		p.Check("events.nats.url", dovenats.CheckURL(e.NATS.URL))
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
	if !domain.ValidClock(r.At) {
		p.Addf("at", "must be hh:mm")
	}
	if r.Days < domain.MinReconcileDays || r.Days > domain.MaxReconcileDays {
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
	p.Check("nats.url", dovenats.CheckURL(e.NATS.URL))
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
	p.Check("nats.url", dovenats.CheckURL(s.NATS.URL))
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
	if len(a.SettingsRoles) == 0 {
		p.Addf("settings_roles", "must name a role, or nobody could set till up")
	}
	for field, roles := range map[string][]string{"admin_roles": a.AdminRoles, "settings_roles": a.SettingsRoles, "viewer_roles": a.ViewerRoles} {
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
