// Package settings is the use cases of what operators set up in till's web
// console: the payment providers, which apps of ward till serves, the keys of
// their backends, and the plans and packs they sell. All of it is in the
// database, and a change holds for every replica within about a second.
//
// The settings of a provider are names and values, such as secret_key, whose
// meaning belongs to the [Providers]. Those that are secret are sealed before
// they are stored and can be used and replaced, but not read back. Every save
// is a version that can be made live again.
//
// What was paid is recorded at one merchant's account, and only that account
// can refund, cancel or reconcile it. A provider therefore stays with the
// account it was first used with; its keys may change.
package settings

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/luminyra/conf/stored"
	"github.com/luminyra/till/internal/domain"
)

const (
	// KeepVersions is how many versions of a provider's settings are kept.
	KeepVersions = 10
	// MaxKeys bounds the keys of an app.
	MaxKeys = 20
	// maxValues bounds the settings of a provider, in bytes: certificates are
	// among them.
	maxValues = 64 << 10
)

// Provider error sentinels returned by [OpenedProvider] implementations so the
// settings use cases can classify provider rejections without importing concrete
// provider adapters.
var (
	ErrProviderNoApp      = errors.New("no app has a bundle ID, with which the key is checked")
	ErrProviderKeyMode    = errors.New("the key is of another mode than Stripe says")
	ErrProviderKeyRefused = errors.New("provider refused the key")
	ErrProviderRejected   = errors.New("provider rejected the settings")
	ErrProviderUnsigned   = errors.New("provider answer is not signed with the configured key")
	ErrPriceNotFound      = errors.New("stripe price not found")
)

// AppStoreApp identifies an app in App Store Connect for key verification.
type AppStoreApp struct {
	BundleID string
	AppleID  int64
}

// StripePrice is the billing attributes of a Stripe price needed to validate
// and compare subscription plans.
type StripePrice struct {
	UnitAmount    int64
	Currency      string
	Active        bool
	Recurring     bool
	Interval      domain.Interval
	IntervalCount int
}

// Providers knows what the settings of each payment provider mean and opens
// provider clients to verify credentials, samples and prices.
type Providers interface {
	Shape(p domain.Provider) stored.Shape
	SentTo(p domain.Provider) []string
	Callback(p domain.Provider) string
	CallbackPath(p domain.Provider) string
	Open(of domain.Provider, values map[string]string, apps []AppStoreApp) (OpenedProvider, error)
}

// OpenedProvider is a provider configured with candidate or live settings.
type OpenedProvider interface {
	Provider() domain.Provider
	Verify(ctx context.Context) (domain.ProviderAccount, error)
	HasPayment(ctx context.Context, bundle, id string) (bool, error)
	HasSubscription(ctx context.Context, id string) (bool, error)
	HasCustomer(ctx context.Context, id string) (bool, error)
	StripePrice(ctx context.Context, id string) (StripePrice, error)
}

// Channel is a payment provider that is set up.
type Channel struct {
	Provider domain.Provider
	// Enabled says that new payments are taken. What was begun goes on without.
	Enabled bool
	// Live is the version in use, and Latest the last one saved.
	Live, Latest int
	// Revision counts the changes, from 1.
	Revision               int64
	CreateTime, UpdateTime time.Time
}

// Version is the settings of a provider as they were saved once.
type Version struct {
	Provider domain.Provider
	Number   int
	stored.Values
	CreateTime time.Time
	CreatedBy  string
}

// Binding is what the secrets of v are sealed with, so that they open nowhere
// else.
func (v Version) Binding() string {
	return stored.Binding("channel", string(v.Provider), strconv.Itoa(v.Number))
}

// Configured is a provider with its live version and its account.
type Configured struct {
	Channel
	Version Version
	Account Account
	// Err is ErrUnreadable for one whose stored settings cannot be read, which
	// has none here.
	Err error
}

// Account is the merchant's account that a provider is set up with.
type Account struct {
	Provider domain.Provider
	domain.ProviderAccount
	// Used says that something was recorded that only this account can refund,
	// cancel or reconcile.
	Used    bool
	BoundAt time.Time
}

// App is an app of ward that till serves.
type App struct {
	// ID is the app's ID at ward, the aud of its access tokens.
	ID string
	// Enabled says that its backend and its users may call. Subscriptions are
	// charged, and events sent, all the same.
	Enabled bool
	AppSettings
	// Values has the secrets, by the names of AppSecrets.
	Secrets stored.Values
	// Revision counts the changes, from 1.
	Revision               int64
	CreateTime, UpdateTime time.Time
	// Err is ErrUnreadable for one whose stored settings cannot be read, which
	// has none here.
	Err error
}

// AppBinding is what the secrets of an app are sealed with.
func AppBinding(app string) string { return stored.Binding("app", app) }

// AppSettings are what is no secret of an app.
type AppSettings struct {
	// Providers are those the app takes new payments with; empty is all.
	Providers []domain.Provider `json:"providers,omitempty"`
	// TopUpCurrencies are those its users may top up in, from TopUpMin to
	// TopUpMax; zero is no bound.
	TopUpCurrencies []string `json:"top_up_currencies,omitempty"`
	TopUpMin        int64    `json:"top_up_min,omitempty"`
	TopUpMax        int64    `json:"top_up_max,omitempty"`
	// BundleID, AppleID and SubscriptionGroup are its app in the App Store.
	BundleID          string `json:"bundle_id,omitempty"`
	AppleID           int64  `json:"apple_id,omitempty"`
	SubscriptionGroup string `json:"subscription_group,omitempty"`
	// WebhookEnabled turns on posting its events, of WebhookTypes or of all,
	// to WebhookURL.
	WebhookEnabled bool     `json:"webhook_enabled,omitempty"`
	WebhookURL     string   `json:"webhook_url,omitempty"`
	WebhookTypes   []string `json:"webhook_types,omitempty"`
	// WebhookOldUntil is until when the secret before the last rotation signs
	// too.
	WebhookOldUntil time.Time `json:"webhook_old_until,omitzero"`
}

// AppSecrets are the secrets of an app, none of which is shown again.
type AppSecrets struct {
	// WardKey is one of the app's keys at ward that only read, rk_, with which
	// till asks who was deleted.
	WardKey string `toml:"ward_key" secret:"true"`
	// WebhookSecret signs the webhooks, and WebhookSecretOld too until
	// WebhookOldUntil.
	WebhookSecret    string `toml:"webhook_secret" secret:"true"`
	WebhookSecretOld string `toml:"webhook_secret_old" secret:"true"`
}

// Key is a till_sk_ key of an app's backends.
type Key struct {
	ID, App, Name string
	// Digest is the SHA-256 of the key, in hex, and Hint its end.
	Digest, Hint string
	CreateTime   time.Time
	CreatedBy    string
}

// Plan is a plan of an app with all it has been sold as.
type Plan struct {
	App, ID, Name  string
	TrialDays      int
	UserSelectable bool
	// OnSale says that new subscriptions are taken.
	OnSale                 bool
	Revision               int64
	CreateTime, UpdateTime time.Time
	// Prices are what it has been sold as, the latest, which is in force,
	// first.
	Prices []PlanPrice
}

// PlanPrice is what a plan was sold as from CreateTime on. It never changes.
type PlanPrice struct {
	Version int
	// StripePrice is the price at Stripe, and the rest what it said when it was
	// taken. Without one, a plan with an Amount is prepaid, at that price of its
	// own, and one with neither is of the App Store alone.
	StripePrice      string
	Amount           int64
	Currency         string
	Interval         domain.Interval
	IntervalCount    int
	AppStoreProducts []string
	CreateTime       time.Time
	CreatedBy        string
	// Err is ErrUnreadable when the products in the App Store cannot be read,
	// and are left out here.
	Err error
}

// Pack is a credit pack of an app with all it has been sold as.
type Pack struct {
	App, ID, Name          string
	UserSelectable         bool
	OnSale                 bool
	Revision               int64
	CreateTime, UpdateTime time.Time
	Prices                 []PackPrice // the latest first.
}

// PackPrice is what a pack cost and credited from CreateTime on. It never
// changes.
type PackPrice struct {
	Version          int
	Amount           int64
	Currency         string
	Credit           int64
	CreditCurrency   string
	AppStoreProducts []string
	CreateTime       time.Time
	CreatedBy        string
	Err              error // as a PlanPrice's.
}

// Everything is all that till works with.
type Everything struct {
	Channels []Configured
	Apps     []App
	Keys     []Key
	Plans    []Plan
	Packs    []Pack
	Rules    Rules
}

// Store keeps the settings. All of its writes happen in a transaction that
// called Touch first. What it does not find is domain.ErrNotFound.
type Store interface {
	Tx(ctx context.Context, fn func(ctx context.Context) error) error
	// Touch counts up the revision of all settings, and keeps others from
	// changing any until the transaction of ctx ends.
	Touch(ctx context.Context) error
	SettingsRevision(ctx context.Context) (int64, error)
	// Everything reads all settings as of one moment.
	Everything(ctx context.Context) (Everything, error)

	// SaveRules stores what is set for the till as a whole.
	SaveRules(ctx context.Context, r Rules) error

	SaveChannel(ctx context.Context, c Channel) error
	// DeleteChannel deletes a provider with its versions and its account.
	DeleteChannel(ctx context.Context, p domain.Provider) error
	AddChannelVersion(ctx context.Context, v Version) error
	ChannelVersion(ctx context.Context, p domain.Provider, number int) (Version, error)
	// ChannelVersions lists the versions that are kept, the newest first.
	ChannelVersions(ctx context.Context, p domain.Provider) ([]Version, error)
	// PruneChannelVersions deletes all but the newest versions and the live one.
	PruneChannelVersions(ctx context.Context, p domain.Provider, keep int) error

	// LockAccounts keeps payments from being recorded, and waits for those that
	// are, until the transaction of ctx ends.
	LockAccounts(ctx context.Context) error
	Accounts(ctx context.Context) ([]Account, error)
	SaveAccount(ctx context.Context, a Account) error
	// Open counts what has not ended, of a provider or of all, and of an app or
	// of all, and Billed the subscriptions of an app that have not, by price.
	Open(ctx context.Context, p domain.Provider, app string) (Open, error)
	Billed(ctx context.Context, app string) (map[string]int64, error)
	// ProvidersUsed lists the providers that something is recorded with.
	ProvidersUsed(ctx context.Context) ([]domain.Provider, error)
	// Samples returns a few things that are recorded with a provider.
	Samples(ctx context.Context, p domain.Provider) ([]Sample, error)

	SaveApp(ctx context.Context, a App) error
	// TurnOffApp turns an app off, whatever its settings are.
	TurnOffApp(ctx context.Context, id string, at time.Time) error
	// DeleteApp deletes an app with its keys, plans and packs.
	DeleteApp(ctx context.Context, id string) error
	// AppUsed reports whether anything of the app's customers is kept, and
	// AppStoreUsed whether a purchase in the App Store is.
	AppUsed(ctx context.Context, id string) (bool, error)
	AppStoreUsed(ctx context.Context, id string) (bool, error)
	AddKey(ctx context.Context, k Key) error
	DeleteKey(ctx context.Context, app, id string) error

	SavePlan(ctx context.Context, p Plan) error
	AddPlanPrice(ctx context.Context, app, plan string, p PlanPrice) error
	DeletePlan(ctx context.Context, app, id string) error
	SavePack(ctx context.Context, p Pack) error
	AddPackPrice(ctx context.Context, app, pack string, p PackPrice) error
	DeletePack(ctx context.Context, app, id string) error
	// PlanUsed and PackUsed report whether anybody bought it.
	PlanUsed(ctx context.Context, app, id string) (bool, error)
	PackUsed(ctx context.Context, app, id string) (bool, error)
}

// ErrUnreadable is that the settings of a provider or an app are not in the
// database as till writes them. They have to be entered again. Those of the
// others are not affected.
var ErrUnreadable = errors.New("what is stored cannot be read")

// Sample is a payment, a subscription or a customer that is recorded with a
// provider.
type Sample struct {
	// ID is till's, the app's of a customer, and Trade the App Store's
	// transaction.
	ID                  string `db:"id"`
	App                 string `db:"app"`
	StripePaymentIntent string `db:"stripe_payment_intent"`
	StripeSubscription  string `db:"stripe_subscription"`
	StripeCustomer      string `db:"stripe_customer"`
	Trade               string `db:"provider_trade"`
}

// Open is how much goes on that a change of the settings concerns.
type Open struct {
	Payments      int64 `db:"payments"`
	Refunds       int64 `db:"refunds"`
	Subscriptions int64 `db:"subscriptions"`
}

// Find returns a provider that is set up.
func (e Everything) Find(p domain.Provider) (Configured, bool) {
	for _, c := range e.Channels {
		if c.Provider == p {
			return c, true
		}
	}
	return Configured{}, false
}

// App returns an app.
func (e Everything) App(id string) (App, error) {
	for _, a := range e.Apps {
		if a.ID == id {
			return a, nil
		}
	}
	return App{}, missing("app", id)
}

// Plan returns a plan of an app.
func (e Everything) Plan(app, id string) (Plan, error) {
	for _, p := range e.Plans {
		if p.App == app && p.ID == id {
			return p, nil
		}
	}
	return Plan{}, missing("plan", id)
}

// Pack returns a pack of an app.
func (e Everything) Pack(app, id string) (Pack, error) {
	for _, p := range e.Packs {
		if p.App == app && p.ID == id {
			return p, nil
		}
	}
	return Pack{}, missing("pack", id)
}

func missing(what, id string) error {
	return domain.Fail(domain.ErrNotFound, "There is no such "+what+".", "%s %q", what, id)
}
