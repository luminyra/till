package till

import (
	"errors"
	"flag"
	"io"
	"net/netip"
	"os"
	"time"

	"github.com/luminyra/cask"
	"github.com/luminyra/codec/toml"
	"github.com/luminyra/conf"
	discovery "github.com/luminyra/disc/consul"
	dovenats "github.com/luminyra/dove/nats"
	"github.com/luminyra/obs/telemetry"
	"github.com/luminyra/seal"
	"github.com/luminyra/seal/workload"
	"github.com/luminyra/sl"
	"github.com/luminyra/srv"
)

// Config is till's configuration, read from a TOML file and TILL_
// variables.
type Config struct {
	// Apps are the apps whose backends and users till serves.
	Apps []App `toml:"apps"`
	// Auth checks the access tokens of the apps' users. Without an issuer,
	// only backends, with their till keys, may call.
	Auth Auth `toml:"auth" env:"AUTH"`
	// Ward says how till hears of the users and machines that ward deletes,
	// whom it stops charging.
	Ward Ward `toml:"ward" env:"WARD"`
	// Stripe is the one Stripe account that takes the payments of the
	// flows payment_intent and checkout, and bills the subscriptions. It
	// may be left out when another provider is configured.
	Stripe Stripe `toml:"stripe" env:"STRIPE"`
	// Alipay takes the payments of the flows alipay_page, alipay_wap and
	// alipay_app.
	Alipay Alipay `toml:"alipay" env:"ALIPAY"`
	// WeChatPay takes the payments of the flows wechat_native, wechat_h5,
	// wechat_jsapi, wechat_mini_program and wechat_app.
	WeChatPay WeChatPay `toml:"wechatpay" env:"WECHATPAY"`
	// AppStore reads what customers buy in apps from Apple's App Store.
	AppStore AppStore `toml:"appstore" env:"APPSTORE"`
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
	// AppStore is the app in the App Store, where its packs and plans with
	// appstore_products are sold.
	AppStore AppInStore `toml:"appstore"`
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
	// UserSelectable lets users buy it themselves, but in the App Store,
	// where its products are for sale to anyone.
	UserSelectable bool `toml:"user_selectable"`
	// AppStoreProducts are the consumables of App Store Connect that sell
	// it, at Apple's price instead of Amount.
	AppStoreProducts []string `toml:"appstore_products"`
}

// Plan is a plan an app offers. Its amount, currency and interval are its
// Stripe price's, which till reads at start and every hour. One without a
// Stripe price is sold in the App Store alone.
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
	// AppStoreProducts are the auto-renewable subscriptions of App Store
	// Connect that sell it, in the app's subscription group.
	AppStoreProducts []string `toml:"appstore_products"`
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

// Ward is how till hears of the users and machines that ward deletes. Turn on
// either way, or both: an event that comes twice is acted on once.
type Ward struct {
	// Events are ward's events over NATS JetStream.
	Events WardEvents `toml:"events" env:"EVENTS"`
	// Webhook receives ward's webhooks on the internal listener.
	Webhook WardWebhook `toml:"webhook" env:"WEBHOOK"`
	// Origin is ward's HTTP address, such as inside the cluster, where
	// "till customer close" asks who was deleted. Empty means auth.issuer.
	Origin string `toml:"origin" env:"ORIGIN"`
	// SecretKeys are the apps' sk_ secret keys at ward, by app ID, which it
	// asks with. The till that serves does not use them.
	SecretKeys map[string]string `toml:"secret_keys" secret:"true"`
}

// WardEvents reads user.deleted and machine.deleted from ward's stream.
type WardEvents struct {
	Enabled bool `toml:"enabled" env:"ENABLED"`
	// NATS is ward's NATS. till connects in the background, so that it
	// starts without it.
	NATS dovenats.Connection `toml:"nats" env:"NATS"`
	// Stream is ward's stream, and SubjectPrefix its nats.subject_prefix.
	Stream        string `toml:"stream" env:"STREAM" default:"WARD_EVENTS"`
	SubjectPrefix string `toml:"subject_prefix" env:"SUBJECT_PREFIX" default:"ward.events"`
	// Group names the durable consumer that till's replicas share.
	Group string `toml:"group" env:"GROUP" default:"till"`
}

// WardWebhook receives ward's webhooks, for a deployment where till does not
// reach ward's NATS.
type WardWebhook struct {
	// Path is where ward posts, on the internal listener.
	Path string `toml:"path" env:"PATH" default:"/hooks/ward"`
	// Secrets are the whsec_ secrets of webhooks that take the events of
	// every app till serves.
	Secrets []string `toml:"secrets" env:"SECRETS" secret:"true"`
	// AppSecrets are the whsec_ secrets of each app's own webhooks, by app
	// ID.
	AppSecrets map[string][]string `toml:"app_secrets" secret:"true"`
}

// Configured reports whether there is a secret.
func (w WardWebhook) Configured() bool { return len(w.Secrets)+len(w.AppSecrets) > 0 }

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

// Enabled reports whether a Stripe account is configured.
func (s Stripe) Enabled() bool { return s.SecretKey != "" || len(s.WebhookSecrets) > 0 }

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

// Internal serves /metrics, /livez, /readyz, /reconciliations and /closures,
// and takes ward's webhooks, for the cluster alone.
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
