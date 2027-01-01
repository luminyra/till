package till

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/netip"
	"os"
	"strings"
	"time"

	"github.com/luminyra/cask"
	"github.com/luminyra/codec/toml"
	"github.com/luminyra/conf"
	discovery "github.com/luminyra/disc/consul"
	dovenats "github.com/luminyra/dove/nats"
	"github.com/luminyra/obs/telemetry"
	"github.com/luminyra/seal"
	"github.com/luminyra/seal/safe"
	"github.com/luminyra/seal/workload"
	"github.com/luminyra/sl"
	"github.com/luminyra/srv"
	"github.com/luminyra/till/internal/domain"
)

// Config is till's configuration, read from a TOML file and TILL_
// variables.
//
// The payment providers, the apps, and the plans and packs they sell are in the
// database, where operators change them in the console.
type Config struct {
	// Secrets are the keys that seal the secrets of the providers and the apps
	// in the database. till keygen makes one.
	Secrets safe.Config `toml:"secrets" env:"SECRETS"`
	// Channels is what holds for the providers, whose settings are in the
	// database.
	Channels Channels `toml:"channels" env:"CHANNELS"`
	// Auth checks the access tokens of the apps' users. Without an issuer,
	// only backends, with their till keys, may call.
	Auth Auth `toml:"auth" env:"AUTH"`
	// Ward says how till hears of the users and machines that ward deletes,
	// whom it stops charging.
	Ward Ward `toml:"ward" env:"WARD"`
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
	// Origin is ward's HTTP address, such as inside the cluster, where till asks
	// what its apps are and who was deleted. Empty means auth.issuer.
	Origin string `toml:"origin" env:"ORIGIN"`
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

// Channels is what holds for all payment providers.
type Channels struct {
	// AllowNetworks are the internal networks that the providers and the apps'
	// webhooks may be reached in, such as that of the fakes. till refuses every
	// other address that is not public, since they are entered in the console:
	// who may do that could otherwise have till call what only till can reach.
	AllowNetworks []netip.Prefix `toml:"allow_networks" env:"ALLOW_NETWORKS"`
}

// Scheme starts what till seals in its database.
const Scheme = "tenc1"

// keyring returns the keys that seal the secrets in the database.
func (c *Config) keyring() (*safe.Keyring, error) {
	ring, err := c.Secrets.Keyring()
	if err != nil {
		return nil, fmt.Errorf("secrets.%w", err)
	}
	return ring.WithScheme(Scheme), nil
}

// ward returns where ward is asked, empty without it.
func (c *Config) ward() string { return cmp.Or(c.Ward.Origin, c.Auth.Issuer) }

// currencies returns those of payments in upper case.
func (c *Config) currencies() []string {
	out := make([]string, len(c.Payments.Currencies))
	for i, x := range c.Payments.Currencies {
		out[i] = strings.ToUpper(x)
	}
	return out
}

// rules returns those that hold where operators set none.
func (c *Config) rules() domain.Rules {
	return domain.Rules{Currencies: c.currencies(), ReconcileAt: c.Reconciliation.At, ReconcileDays: c.Reconciliation.Days}
}

// Payments tunes payments.
type Payments struct {
	// Currencies payments may be made in until operators set others in the
	// console; empty takes any.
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
	// reconciled, and Days how many, until operators set others in the console.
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
	// PublicURL is till's https address on the internet, which the providers
	// post their notifications to, such as https://pay.example.com. Alipay and
	// WeChat Pay cannot be set up without it. For simulated payments it may be
	// an http address of this computer.
	PublicURL      string         `toml:"public_url" env:"PUBLIC_URL"`
	Addr           string         `toml:"addr" env:"ADDR" default:":8080"`
	TrustedProxies []netip.Prefix `toml:"trusted_proxies" env:"TRUSTED_PROXIES"`
}

type GRPC struct {
	Addr string `toml:"addr" env:"ADDR" default:":9090"`
}

// Admin is the API of the web console, on a listener of its own.
type Admin struct {
	// ConsoleApp is the ward app that operators sign in to the console
	// with, not one that till serves; empty turns the API off.
	ConsoleApp string `toml:"console_app" env:"CONSOLE_APP"`
	// AdminRoles are the roles in that app that may refund, grant credit and
	// cancel, and SettingsRoles those that may change the providers, the apps
	// and what they sell. Neither includes the other. ViewerRoles may only read.
	AdminRoles    []string `toml:"admin_roles" env:"ADMIN_ROLES" default:"till.admin"`
	SettingsRoles []string `toml:"settings_roles" env:"SETTINGS_ROLES" default:"till.settings"`
	ViewerRoles   []string `toml:"viewer_roles" env:"VIEWER_ROLES" default:"till.viewer"`
	Addr          string   `toml:"addr" env:"ADDR" default:":8081"`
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
