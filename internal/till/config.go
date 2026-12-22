package till

import (
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/luminyra/cask"
	"github.com/luminyra/codec/toml"
	"github.com/luminyra/conf"
	discovery "github.com/luminyra/disc/consul"
	dovenats "github.com/luminyra/dove/nats"
	"github.com/luminyra/hail"
	"github.com/luminyra/obs/telemetry"
	"github.com/luminyra/seal"
	"github.com/luminyra/seal/pass"
	"github.com/luminyra/seal/workload"
	"github.com/luminyra/sl"
	"github.com/luminyra/srv"
	"github.com/luminyra/till/api/event"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/rpc"
	"github.com/luminyra/veto"
)

// Config is till's configuration, read from a TOML file and TILL_
// variables.
type Config struct {
	// Apps are the apps whose backends and users till serves.
	Apps []App `toml:"apps"`
	// Auth checks the access tokens of the apps' users. Without an issuer,
	// only backends, with their till keys, may call.
	Auth Auth `toml:"auth" env:"AUTH"`
	// Stripe is the one Stripe account that takes the payments of the
	// flows payment_intent and checkout, and bills the subscriptions. It
	// may be left out when Alipay or WeChat Pay is configured.
	Stripe Stripe `toml:"stripe" env:"STRIPE"`
	// Alipay takes the payments of the flows alipay_page, alipay_wap and
	// alipay_app.
	Alipay Alipay `toml:"alipay" env:"ALIPAY"`
	// WeChatPay takes the payments of the flows wechat_native, wechat_h5,
	// wechat_jsapi, wechat_mini_program and wechat_app.
	WeChatPay WeChatPay `toml:"wechatpay" env:"WECHATPAY"`
	// Payments tunes the payments and the polling for what webhooks missed.
	Payments Payments `toml:"payments" env:"PAYMENTS"`
	// Reconciliation matches each day's balance transactions.
	Reconciliation Reconciliation `toml:"reconciliation" env:"RECONCILIATION"`
	// Database is PostgreSQL.
	Database cask.PoolConfig `toml:"database" env:"DATABASE"`
	// Events publishes events to NATS JetStream.
	Events Events `toml:"events" env:"EVENTS"`
	// Webhooks tunes the delivery of the apps' webhooks.
	Webhooks Webhooks `toml:"webhooks" env:"WEBHOOKS"`
	// Push tells customers' connected devices of changes, through pier.
	Push Push `toml:"push" env:"PUSH"`

	// Admin serves the API of the web console. Without a console app it is
	// off.
	Admin Admin `toml:"admin" env:"ADMIN"`

	HTTP      HTTP             `toml:"http" env:"HTTP"`
	GRPC      GRPC             `toml:"grpc" env:"GRPC"`
	Internal  Internal         `toml:"internal" env:"INTERNAL"`
	Log       sl.Config        `toml:"log" env:"LOG"`
	Telemetry telemetry.Config `toml:"telemetry" env:"TELEMETRY"`
	Lifecycle srv.Config       `toml:"lifecycle" env:"LIFECYCLE"`
	// Discovery registers till's gRPC address in Consul while it is ready,
	// so that its callers reach it as disc:///till.
	Discovery discovery.ServiceConfig `toml:"discovery" env:"DISCOVERY"`
	// Identity is till's identity among the platform's services: both
	// listeners serve mutual TLS with it, and till reads ward's keys with
	// it. A listener that Stripe reaches directly needs client_certs =
	// "optional".
	Identity workload.Config `toml:"identity" env:"IDENTITY"`
}

// App is an app that till takes payments for.
type App struct {
	// ID is the app's ID, as ward knows it: the audience of its users'
	// access tokens.
	ID string `toml:"id"`
	// Keys are the app's till keys, which its backend calls with, each
	// starting with till_sk_. Several allow rotation; till key makes one.
	Keys []string `toml:"keys" secret:"true"`
	// Webhook, when enabled, receives the app's events.
	Webhook AppWebhook `toml:"webhook"`
	// TopUp says what the app's users may top up themselves.
	TopUp TopUp `toml:"top_up"`
	// Plans are the plans the app's customers subscribe to.
	Plans []Plan `toml:"plans"`
	// Packs are the credit packs the app sells.
	Packs []Pack `toml:"packs"`
}

// Pack is a fixed amount of credit the app sells for a fixed price, bought
// with a top-up of any flow.
type Pack struct {
	// ID is the app's name for it, 1 to 64 letters, digits and ._-.
	ID   string `toml:"id"`
	Name string `toml:"name"`
	// Amount is the price, in Currency's smallest unit.
	Amount   int64  `toml:"amount"`
	Currency string `toml:"currency"`
	// Credit is what the pack credits, in CreditCurrency: Currency by
	// default, or a currency of the app's own, three letters, such as PTS.
	Credit         int64  `toml:"credit"`
	CreditCurrency string `toml:"credit_currency"`
	// UserSelectable lets users buy it themselves.
	UserSelectable bool `toml:"user_selectable"`
}

// Plan is a plan an app offers. Its amount, currency and interval are its
// Stripe price's, which till reads at start and every hour.
type Plan struct {
	// ID is the app's name for it, 1 to 64 letters, digits and ._-.
	ID   string `toml:"id"`
	Name string `toml:"name"`
	// StripePrice is a recurring Stripe Price, price_.
	StripePrice string `toml:"stripe_price"`
	// TrialDays is the free trial of a new subscription, up to 730.
	TrialDays int `toml:"trial_days"`
	// UserSelectable lets users subscribe themselves to it.
	UserSelectable bool `toml:"user_selectable"`
}

// AppWebhook is where an app's events are posted, signed as Standard
// Webhooks are.
type AppWebhook struct {
	// Enabled turns the webhook on. Off, nothing is sent to it and its
	// other fields are not checked, so a half-filled one never blocks start.
	Enabled bool   `toml:"enabled"`
	URL     string `toml:"url"`
	// Secrets sign the requests, whsec_ and base64 of at least 16 bytes;
	// the first signs, all are sent while a secret rotates.
	Secrets []string `toml:"secrets" secret:"true"`
	// Types, when not empty, are the event types sent: exact, or a prefix
	// ending in *, such as payment.*.
	Types []string `toml:"types"`
}

// TopUp limits the top-ups that users start themselves. Backends may top
// up any amount.
type TopUp struct {
	// Currencies users may top up in; empty lets users start none.
	Currencies []string `toml:"currencies"`
	// Min and Max bound the amount, in the currency's smallest unit; zero
	// sets no bound.
	Min int64 `toml:"min"`
	Max int64 `toml:"max"`
}

// Auth checks users' access tokens, as ward's VerifierConfig does.
type Auth struct {
	Issuer         string          `toml:"issuer" env:"ISSUER"`
	JWKSURL        string          `toml:"jwks_url" env:"JWKS_URL"`
	JWKS           seal.JWKSConfig `toml:"jwks" env:"JWKS"`
	Leeway         time.Duration   `toml:"leeway" env:"LEEWAY" default:"30s"`
	GatewaySecrets []string        `toml:"gateway_secrets" env:"GATEWAY_SECRETS" secret:"true"`
}

// Stripe is the Stripe account.
type Stripe struct {
	// SecretKey is the account's secret key, sk_live_ or sk_test_, or a
	// restricted key, rk_.
	SecretKey string `toml:"secret_key" env:"SECRET_KEY" secret:"true"`
	// WebhookSecrets are the signing secrets of the webhook endpoint,
	// whsec_; list both while one is rolled.
	WebhookSecrets []string `toml:"webhook_secrets" env:"WEBHOOK_SECRETS" secret:"true"`
	// WebhookPath is where Stripe posts events, on the HTTP listener.
	WebhookPath string `toml:"webhook_path" env:"WEBHOOK_PATH" default:"/stripe/webhook"`
	// WebhookTolerance bounds the age of a signature.
	WebhookTolerance time.Duration `toml:"webhook_tolerance" env:"WEBHOOK_TOLERANCE" default:"5m"`
	// BaseURL is Stripe's API, changed only for tests.
	BaseURL string `toml:"base_url" env:"BASE_URL" default:"https://api.stripe.com"`
	// APIVersion pins Stripe-Version; empty uses the account's.
	APIVersion string        `toml:"api_version" env:"API_VERSION"`
	Timeout    time.Duration `toml:"timeout" env:"TIMEOUT" default:"30s"`
}

// Payments tunes payments.
type Payments struct {
	// Currencies payments may be made in; empty takes any.
	Currencies []string `toml:"currencies" env:"CURRENCIES"`
	// PollInterval is how often till looks for payments and refunds that
	// no webhook settled within PollAfter, and asks Stripe.
	PollInterval time.Duration `toml:"poll_interval" env:"POLL_INTERVAL" default:"1m"`
	PollAfter    time.Duration `toml:"poll_after" env:"POLL_AFTER" default:"10m"`
	// AbandonAfter cancels payments not paid for so long.
	AbandonAfter time.Duration `toml:"abandon_after" env:"ABANDON_AFTER" default:"72h"`
	// HoldTimeout is how long a credit hold lasts when its spend names
	// none.
	HoldTimeout time.Duration `toml:"hold_timeout" env:"HOLD_TIMEOUT" default:"1h"`
	// TradeTimeout is how long a trade of Alipay or WeChat Pay may be paid,
	// its time_expire, from when the payment is created.
	TradeTimeout time.Duration `toml:"trade_timeout" env:"TRADE_TIMEOUT" default:"2h"`
	// EventRetention keeps the IDs of Stripe's events, to tell a
	// redelivery, for so long.
	EventRetention time.Duration `toml:"event_retention" env:"EVENT_RETENTION" default:"720h"`
}

// Reconciliation matches each day's balance transactions.
type Reconciliation struct {
	Disabled bool `toml:"disabled" env:"DISABLED"`
	// At is the time of day, UTC, hh:mm, when the previous days are
	// reconciled.
	At string `toml:"at" env:"AT" default:"03:00"`
	// Days are how many previous days each run reconciles again, so that
	// late transactions are caught.
	Days int `toml:"days" env:"DAYS" default:"3"`
}

// Events publishes till's events to NATS JetStream.
type Events struct {
	Enabled       bool                `toml:"enabled" env:"ENABLED"`
	NATS          dovenats.Connection `toml:"nats" env:"NATS"`
	SubjectPrefix string              `toml:"subject_prefix" env:"SUBJECT_PREFIX" default:"till.events"`
	// Stream is created over prefix.> unless it exists.
	Stream      string        `toml:"stream" env:"STREAM" default:"TILL_EVENTS"`
	MaxAge      time.Duration `toml:"max_age" env:"MAX_AGE" default:"168h"`
	Interval    time.Duration `toml:"interval" env:"INTERVAL" default:"1s"`
	Concurrency int           `toml:"concurrency" env:"CONCURRENCY" default:"2"`
	Retention   time.Duration `toml:"retention" env:"RETENTION" default:"1h"`
}

// Webhooks tunes the delivery of webhooks.
type Webhooks struct {
	Interval time.Duration `toml:"interval" env:"INTERVAL" default:"1s"`
	Timeout  time.Duration `toml:"timeout" env:"TIMEOUT" default:"15s"`
	// Lifetime is how long an event is retried before it is dropped.
	Lifetime time.Duration `toml:"lifetime" env:"LIFETIME" default:"72h"`
	// AllowPrivateNetworks lets webhooks reach private, loopback and
	// link-local addresses, which are refused otherwise.
	AllowPrivateNetworks bool `toml:"allow_private_networks" env:"ALLOW_PRIVATE_NETWORKS"`
}

// Push sends Push frames to customers' connected devices through pier,
// with a moor router over pier's route bucket and node inboxes.
type Push struct {
	Enabled bool `toml:"enabled" env:"ENABLED"`
	// Service is the high 16 bits of the commands, 1 to 65535, which pier
	// routes to no backend: the clients read pushes of this service.
	Service int `toml:"service" env:"SERVICE" default:"16"`
	// RoutesBucket is pier's routes.bucket.
	RoutesBucket string `toml:"routes_bucket" env:"ROUTES_BUCKET" default:"moor_routes"`
	// Prefix is pier's nats.push_prefix.
	Prefix string `toml:"prefix" env:"PREFIX" default:"im.push"`
	// NATS is pier's NATS. till connects in the background, so that it
	// starts without it.
	NATS dovenats.Connection `toml:"nats" env:"NATS"`
	// Queue bounds the pushes waiting; more are dropped.
	Queue int `toml:"queue" env:"QUEUE" default:"1024"`
	// Timeout bounds the delivery of one push.
	Timeout time.Duration `toml:"timeout" env:"TIMEOUT" default:"5s"`
}

type HTTP struct {
	Addr           string         `toml:"addr" env:"ADDR" default:":8080"`
	TrustedProxies []netip.Prefix `toml:"trusted_proxies" env:"TRUSTED_PROXIES"`
}

type GRPC struct {
	Addr string `toml:"addr" env:"ADDR" default:":9090"`
}

// Admin is the API of the web console, on a listener of its own.
type Admin struct {
	// ConsoleApp is the ward app that operators sign in to the console
	// with, not one of Apps; empty turns the API off.
	ConsoleApp string `toml:"console_app" env:"CONSOLE_APP"`
	// AdminRoles are the roles in that app that may change things, and
	// ViewerRoles those that may only read.
	AdminRoles  []string `toml:"admin_roles" env:"ADMIN_ROLES" default:"till.admin"`
	ViewerRoles []string `toml:"viewer_roles" env:"VIEWER_ROLES" default:"till.viewer"`
	Addr        string   `toml:"addr" env:"ADDR" default:":8081"`
	// CORSOrigins are the origins the console is served from, such as
	// https://pay-console.example.com.
	CORSOrigins []string `toml:"cors_origins" env:"CORS_ORIGINS"`
}

// Enabled reports whether the console may call.
func (a Admin) Enabled() bool { return a.ConsoleApp != "" }

// Internal serves /metrics, /livez, /readyz and /reconciliations, for the
// cluster alone.
type Internal struct {
	Addr     string `toml:"addr" env:"ADDR" default:":9100"`
	Disabled bool   `toml:"disabled" env:"DISABLED"`
}

// Decode decodes TOML strictly.
func Decode(data []byte, v any) error { return toml.Unmarshal(data, v) }

// Load reads and validates the configuration: the file that -config or
// TILL_CONFIG names, then TILL_ variables.
func Load(args []string, lookup func(string) (string, bool), out io.Writer) (Config, error) {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	program := conf.Program{Name: "till", Decode: Decode, Keys: "toml", Env: true, Lookup: lookup, Output: out}
	cfg, err := program.Load[Config](args)
	if err != nil && !errors.Is(err, flag.ErrHelp) {
		return cfg, srv.UsageError(err)
	}
	return cfg, err
}

// AppIDs returns the IDs of the apps.
func (c *Config) AppIDs() []string {
	ids := make([]string, len(c.Apps))
	for i, a := range c.Apps {
		ids[i] = a.ID
	}
	return ids
}

var (
	appPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	atPattern  = regexp.MustCompile(`^([01][0-9]|2[0-3]):([0-5][0-9])$`)
)

// MinKeySize is the least length of a till key: the prefix and the 26
// characters of crypto/rand.Text, 128 bits, which till key prints.
const MinKeySize = len(rpc.KeyPrefix) + 26

type problems struct{ list []veto.Violation }

func (p *problems) add(field, format string, args ...any) {
	p.list = append(p.list, veto.Violation{Field: field, Reason: "INVALID", Message: fmt.Sprintf(format, args...)})
}

func (p *problems) check(field string, err error) {
	if err != nil {
		p.add(field, "%s", err)
	}
}

func (p *problems) address(field, addr string) {
	if _, _, err := net.SplitHostPort(addr); err != nil {
		p.add(field, "must be host:port")
	}
}

func (p *problems) positive(field string, d time.Duration) {
	if d <= 0 {
		p.add(field, "must be positive")
	}
}

func at(list string, i int) string { return list + "[" + strconv.Itoa(i) + "]" }

// Validate reports every invalid setting at once, as a *veto.Error.
func (c *Config) Validate() error {
	var p problems
	if len(c.Apps) == 0 {
		p.add("apps", "must list at least one app")
	}
	seen, keys := map[string]bool{}, map[string]bool{}
	for i, a := range c.Apps {
		field := at("apps", i)
		switch {
		case !appPattern.MatchString(a.ID):
			p.add(field+".id", "must be 1 to 64 letters, digits and ._-")
		case seen[a.ID]:
			p.add(field+".id", "is listed twice")
		}
		seen[a.ID] = true
		for j, k := range a.Keys {
			switch {
			case !strings.HasPrefix(k, rpc.KeyPrefix) || len(k) < MinKeySize:
				p.add(at(field+".keys", j), "must be a till key, %s and at least 26 more characters; till key makes one", rpc.KeyPrefix)
			case keys[k]:
				p.add(at(field+".keys", j), "is used twice")
			}
			keys[k] = true
		}
		if a.Webhook.Enabled {
			if u, err := url.Parse(a.Webhook.URL); err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" {
				p.add(field+".webhook.url", "must be an http or https URL")
			}
			if len(a.Webhook.Secrets) == 0 {
				p.add(field+".webhook.secrets", "must list at least one secret")
			}
			for j, s := range a.Webhook.Secrets {
				if _, err := hail.ParseSecret(s); err != nil {
					p.add(at(field+".webhook.secrets", j), "must be a webhook secret, whsec_ and base64 of at least 16 bytes")
				}
			}
			for j, pattern := range a.Webhook.Types {
				if !slices.ContainsFunc(event.Types, func(t event.Type) bool { return t.Matches(pattern) }) {
					p.add(at(field+".webhook.types", j), "matches no event type")
				}
			}
		}
		for j, cur := range a.TopUp.Currencies {
			if !domain.ValidCurrency(strings.ToUpper(cur)) {
				p.add(at(field+".top_up.currencies", j), "must be an ISO 4217 code")
			}
		}
		if a.TopUp.Min < 0 || a.TopUp.Max < 0 || a.TopUp.Max > 0 && a.TopUp.Max < a.TopUp.Min {
			p.add(field+".top_up", "min and max must not be negative, and max at least min")
		}
		packs := map[string]bool{}
		for j, pack := range a.Packs {
			pf := at(field+".packs", j)
			switch {
			case !domain.ValidPackID(pack.ID):
				p.add(pf+".id", "must be 1 to 64 letters, digits and ._-")
			case packs[pack.ID]:
				p.add(pf+".id", "is listed twice")
			}
			packs[pack.ID] = true
			if len(pack.Name) > 200 {
				p.add(pf+".name", "must be at most 200 bytes")
			}
			if pack.Amount <= 0 || pack.Amount > 99_999_999 {
				p.add(pf+".amount", "must be from 1 to 99999999")
			}
			if !domain.ValidCurrency(strings.ToUpper(pack.Currency)) {
				p.add(pf+".currency", "must be an ISO 4217 code")
			}
			if pack.Credit <= 0 || pack.Credit > domain.MaxPackCredit {
				p.add(pf+".credit", "must be from 1 to 1000000000")
			}
			if pack.CreditCurrency != "" && !domain.ValidCurrency(strings.ToUpper(pack.CreditCurrency)) {
				p.add(pf+".credit_currency", "must be three letters")
			}
		}
		plans := map[string]bool{}
		for j, plan := range a.Plans {
			pf := at(field+".plans", j)
			switch {
			case !domain.ValidPlanID(plan.ID):
				p.add(pf+".id", "must be 1 to 64 letters, digits and ._-")
			case plans[plan.ID]:
				p.add(pf+".id", "is listed twice")
			}
			plans[plan.ID] = true
			if !strings.HasPrefix(plan.StripePrice, "price_") {
				p.add(pf+".stripe_price", "must be a Stripe price, price_")
			}
			if len(plan.Name) > 200 {
				p.add(pf+".name", "must be at most 200 bytes")
			}
			if plan.TrialDays < 0 || plan.TrialDays > 730 {
				p.add(pf+".trial_days", "must be 0 to 730")
			}
		}
	}
	c.validateAuth(&p)
	if c.Stripe.Enabled() {
		c.validateStripe(&p)
	}
	if c.Alipay.Enabled() {
		c.Alipay.validate(&p)
	}
	if c.WeChatPay.Enabled() {
		c.WeChatPay.validate(&p)
	}
	if !c.Stripe.Enabled() && !c.Alipay.Enabled() && !c.WeChatPay.Enabled() {
		p.add("stripe", "configure at least one provider: stripe, alipay or wechatpay")
	}
	if !c.Stripe.Enabled() && hasPlans(*c) {
		p.add("apps.plans", "plans need stripe: subscriptions are billed by Stripe alone")
	}
	paths := map[string]string{}
	for name, path := range map[string]string{"stripe.webhook_path": c.Stripe.WebhookPath, "alipay.notify_path": c.Alipay.NotifyPath,
		"wechatpay.notify_path": c.WeChatPay.NotifyPath} {
		if other, ok := paths[path]; ok && path != "" && c.enabled(name) && c.enabled(other) {
			p.add(name, "must differ from %s", other)
		}
		paths[path] = name
	}
	cny := len(c.Payments.Currencies) == 0
	for i, cur := range c.Payments.Currencies {
		if !domain.ValidCurrency(strings.ToUpper(cur)) {
			p.add(at("payments.currencies", i), "must be an ISO 4217 code")
		}
		cny = cny || strings.EqualFold(cur, domain.CNY)
	}
	if !cny && (c.Alipay.Enabled() || c.WeChatPay.Enabled()) {
		p.add("payments.currencies", "must list CNY, which Alipay and WeChat Pay take")
	}
	p.positive("payments.trade_timeout", c.Payments.TradeTimeout)
	if c.Payments.TradeTimeout >= c.Payments.AbandonAfter {
		p.add("payments.trade_timeout", "must be below abandon_after")
	}
	p.positive("payments.poll_interval", c.Payments.PollInterval)
	p.positive("payments.poll_after", c.Payments.PollAfter)
	p.positive("payments.hold_timeout", c.Payments.HoldTimeout)
	p.positive("payments.event_retention", c.Payments.EventRetention)
	if c.Payments.AbandonAfter <= c.Payments.PollAfter {
		p.add("payments.abandon_after", "must be above poll_after")
	}
	if !c.Reconciliation.Disabled {
		if !atPattern.MatchString(c.Reconciliation.At) {
			p.add("reconciliation.at", "must be hh:mm")
		}
		if c.Reconciliation.Days < 1 || c.Reconciliation.Days > 31 {
			p.add("reconciliation.days", "must be 1 to 31")
		}
	}
	p.check("database", c.Database.Validate())
	if c.Events.Enabled {
		if c.Events.NATS.URL == "" {
			p.add("events.nats.url", "is required with events on")
		}
		if c.Events.SubjectPrefix == "" || strings.ContainsAny(c.Events.SubjectPrefix, " *>") {
			p.add("events.subject_prefix", "must be a NATS subject without wildcards")
		}
		if c.Events.Stream == "" {
			p.add("events.stream", "is required with events on")
		}
		p.positive("events.interval", c.Events.Interval)
		if c.Events.Concurrency < 1 {
			p.add("events.concurrency", "must be positive")
		}
	}
	if c.Push.Enabled {
		if c.Push.NATS.URL == "" {
			p.add("push.nats.url", "is required with push on")
		}
		if c.Push.Service < 1 || c.Push.Service > 0xffff {
			p.add("push.service", "must be 1 to 65535")
		}
		if c.Push.RoutesBucket == "" || strings.ContainsAny(c.Push.RoutesBucket, " .*>") {
			p.add("push.routes_bucket", "must be a bucket name")
		}
		if c.Push.Prefix == "" || strings.ContainsAny(c.Push.Prefix, " *>") {
			p.add("push.prefix", "must be a NATS subject without wildcards")
		}
		if c.Push.Queue < 1 {
			p.add("push.queue", "must be positive")
		}
		p.positive("push.timeout", c.Push.Timeout)
	}
	p.positive("webhooks.interval", c.Webhooks.Interval)
	p.positive("webhooks.timeout", c.Webhooks.Timeout)
	p.positive("webhooks.lifetime", c.Webhooks.Lifetime)
	p.address("http.addr", c.HTTP.Addr)
	p.address("grpc.addr", c.GRPC.Addr)
	if c.Admin.Enabled() {
		c.validateAdmin(&p)
	}
	if !c.Internal.Disabled {
		p.address("internal.addr", c.Internal.Addr)
	}
	if len(p.list) == 0 {
		return nil
	}
	return &veto.Error{Violations: p.list}
}

// enabled reports whether the provider of a setting, such as
// alipay.notify_path, is configured.
func (c *Config) enabled(setting string) bool {
	switch strings.Split(setting, ".")[0] {
	case "stripe":
		return c.Stripe.Enabled()
	case "alipay":
		return c.Alipay.Enabled()
	case "wechatpay":
		return c.WeChatPay.Enabled()
	}
	return false
}

// Enabled reports whether a Stripe account is configured.
func (s Stripe) Enabled() bool { return s.SecretKey != "" || len(s.WebhookSecrets) > 0 }

func (c *Config) validateStripe(p *problems) {
	if !strings.HasPrefix(c.Stripe.SecretKey, "sk_") && !strings.HasPrefix(c.Stripe.SecretKey, "rk_") {
		p.add("stripe.secret_key", "must be a Stripe secret key, sk_ or rk_")
	}
	if len(c.Stripe.WebhookSecrets) == 0 {
		p.add("stripe.webhook_secrets", "must list the signing secret of the webhook endpoint")
	}
	for i, s := range c.Stripe.WebhookSecrets {
		if !strings.HasPrefix(s, "whsec_") {
			p.add(at("stripe.webhook_secrets", i), "must be a signing secret, whsec_")
		}
	}
	if !strings.HasPrefix(c.Stripe.WebhookPath, "/") {
		p.add("stripe.webhook_path", "must be a path")
	}
	if u, err := url.Parse(c.Stripe.BaseURL); err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" {
		p.add("stripe.base_url", "must be an http or https URL")
	}
	p.positive("stripe.webhook_tolerance", c.Stripe.WebhookTolerance)
	p.positive("stripe.timeout", c.Stripe.Timeout)
}

func (c *Config) validateAuth(p *problems) {
	if c.Auth.Issuer == "" {
		if len(c.Auth.GatewaySecrets) > 0 {
			p.add("auth.issuer", "is required with gateway_secrets")
		}
		return
	}
	if u, err := url.Parse(c.Auth.Issuer); err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" {
		p.add("auth.issuer", "must be ward's public URL, such as https://auth.example.com")
	}
	if c.Auth.JWKSURL != "" {
		if u, err := url.Parse(c.Auth.JWKSURL); err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" {
			p.add("auth.jwks_url", "must be an http or https URL")
		}
	}
	p.check("auth.jwks", c.Auth.JWKS.Validate())
	if c.Auth.Leeway < 0 {
		p.add("auth.leeway", "must not be negative")
	}
	for i, s := range c.Auth.GatewaySecrets {
		if b, err := decodeSecret(s); err != nil || len(b) < pass.MinSecretSize {
			p.add(at("auth.gateway_secrets", i), "must be base64 of at least %d bytes", pass.MinSecretSize)
		}
	}
}

func (c *Config) validateAdmin(p *problems) {
	if c.Auth.Issuer == "" {
		p.add("auth.issuer", "is required with admin.console_app")
	}
	if slices.Contains(c.AppIDs(), c.Admin.ConsoleApp) {
		p.add("admin.console_app", "must be an app of its own: the users of an app that till serves are customers")
	}
	for field, roles := range map[string][]string{"admin.admin_roles": c.Admin.AdminRoles, "admin.viewer_roles": c.Admin.ViewerRoles} {
		if field == "admin.admin_roles" && len(roles) == 0 {
			p.add(field, "must name a role")
		}
		for i, r := range roles {
			if strings.TrimSpace(r) == "" {
				p.add(at(field, i), "must not be empty")
			}
		}
	}
	p.address("admin.addr", c.Admin.Addr)
	for i, o := range c.Admin.CORSOrigins {
		u, err := url.Parse(o)
		if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || strings.Contains(u.Host, "*") || u.Scheme+"://"+u.Host != o {
			p.add(at("admin.cors_origins", i), "must be an origin, such as https://pay-console.example.com, without a path")
		}
	}
}

// decodeSecret decodes base64, standard or URL-safe, padded or not.
func decodeSecret(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil {
			return b, nil
		}
	}
	return nil, errors.New("not base64")
}
