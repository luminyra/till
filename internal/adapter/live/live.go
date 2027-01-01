// Package live keeps the settings that operators make in memory, ready to work
// with. Payments, refunds, webhooks and the reconciliation read nothing else:
// not the database, and not what an operator is changing.
//
// Each replica asks once a second whether the settings have changed, and then
// reads them all. When it cannot, it goes on with those that it has. A provider
// whose settings cannot be used, because its secrets were sealed with a key that
// is gone or because they are no good to this version of till, keeps working as
// it did before, while the others move on.
package live

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/luminyra/conf/stored"
	"github.com/luminyra/hail"
	"github.com/luminyra/till/internal/adapter/appstore"
	"github.com/luminyra/till/internal/adapter/providers"
	"github.com/luminyra/till/internal/application/payments"
	"github.com/luminyra/till/internal/application/payments/provider"
	"github.com/luminyra/till/internal/application/settings"
	"github.com/luminyra/till/internal/domain"
)

// Source is where the settings are, as *store.Store.
type Source interface {
	SettingsRevision(ctx context.Context) (int64, error)
	Everything(ctx context.Context) (settings.Everything, error)
}

// Config is what a Settings needs.
type Config struct {
	Source    Source
	Secrets   stored.Sealer
	Providers *providers.Providers
	// ConsoleApp is the app that operators sign in to, which is never served.
	ConsoleApp string
	// Defaults are the rules of the configuration file.
	Defaults domain.Rules
	Logger   *slog.Logger
	Now      func() time.Time
}

// Settings are the settings in use. Its methods are safe for concurrent use.
type Settings struct {
	Config
	*stored.Follower[snapshot]
}

// snapshot is the settings as of a revision. It does not change.
type snapshot struct {
	use      payments.Settings
	apps     map[string]app
	ids      []string // of the apps that are on.
	keys     map[string]string
	channels map[domain.Provider]channel
	known    []string // the currencies that new payments were ever made in.
}

type app struct {
	settings.App
	secrets settings.AppSecrets
	// problem is why the settings or the secrets cannot be used.
	problem error
	// lost says that the settings cannot be read, and none are there from
	// before: the app is not served, and its events wait.
	lost bool
}

// channel is a provider that is set up.
type channel struct {
	version settings.Version // the one that opened is of.
	account settings.Account
	bundles []appstore.App
	opened  providers.Opened
	usable  bool
	// problem is why the live version is not in use.
	problem error
}

// New returns settings without a provider and an app. Call Refresh before
// anything is taken, and Run while till serves.
func New(cfg Config) *Settings {
	cfg.Logger = cmp.Or(cfg.Logger, slog.Default())
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	s := &Settings{Config: cfg}
	s.Follower = &stored.Follower[snapshot]{Revision: cfg.Source.SettingsRevision, Logger: cfg.Logger,
		Load: func(ctx context.Context, old *snapshot) (*snapshot, error) {
			all, err := cfg.Source.Everything(ctx)
			if err != nil {
				return nil, err
			}
			if old == nil {
				old = &snapshot{}
			}
			next := s.next(ctx, old, all)
			cfg.Logger.InfoContext(ctx, "settings in use", slog.Any("apps", next.ids), slog.Any("providers", slices.Sorted(maps.Keys(next.channels))))
			return next, nil
		}}
	return s
}

func (s *Settings) now() *snapshot {
	if now := s.Get(); now != nil {
		return now
	}
	return &snapshot{}
}

// next returns the snapshot of all, with what of old has not changed.
func (s *Settings) next(ctx context.Context, old *snapshot, all settings.Everything) *snapshot {
	next := &snapshot{apps: map[string]app{}, keys: map[string]string{}, channels: map[domain.Provider]channel{},
		use: payments.Settings{Apps: map[string]payments.App{}, Channels: map[domain.Provider]provider.Channel{}, Bills: map[domain.Provider]bool{},
			Closed: map[domain.Provider]bool{}, Unusable: map[domain.Provider]bool{}, Accounts: map[domain.Provider]domain.ProviderAccount{}, Versions: map[domain.Provider]int{}}}
	next.use.Rules, next.known = all.Rules.Over(s.Defaults), all.Rules.Known
	var bundles []appstore.App
	for _, a := range all.Apps {
		if a.ID == s.ConsoleApp {
			s.Config.Logger.ErrorContext(ctx, "an app is not served: operators sign in to it, and its backend could make its users operators", slog.String("app", a.ID))
			continue
		}
		before, had := old.apps[a.ID]
		had = had && !before.lost
		x := s.openApp(ctx, a, before, had)
		if a.Err != nil && had {
			// But for what can be read: whether it is on.
			x.App.Enabled, a = a.Enabled, before.App
		}
		next.apps[a.ID] = x
		var broken bool
		next.use.Apps[a.ID], broken = offers(a, all, old.use.Apps[a.ID])
		if broken {
			x.problem = cmp.Or(x.problem, settings.ErrUnreadable)
			next.apps[a.ID] = x
			s.Config.Logger.ErrorContext(ctx, "the products of a plan or a pack cannot be read; those from before stay in use", slog.String("app", a.ID))
		}
		if x.Enabled {
			next.ids = append(next.ids, a.ID)
		}
		if a.BundleID != "" {
			bundles = append(bundles, appstore.App{BundleID: a.BundleID, AppleID: a.AppleID})
		}
	}
	for _, k := range all.Keys {
		if a, ok := next.apps[k.App]; ok && a.Enabled && !a.lost {
			next.keys[k.Digest] = k.App
		}
	}
	for _, c := range all.Channels {
		before, had := old.channels[c.Provider]
		x := s.open(ctx, c, bundles, before, had)
		next.channels[c.Provider] = x
		next.use.Closed[c.Provider] = !c.Enabled
		if !x.usable {
			next.use.Unusable[c.Provider] = true
			continue
		}
		next.use.Accounts[c.Provider], next.use.Versions[c.Provider] = x.account.ProviderAccount, x.version.Number
		next.use.Bills[c.Provider] = x.opened.Bills
		switch {
		case x.opened.Stripe != nil:
			next.use.Stripe = x.opened.Stripe
		case x.opened.AppStore != nil:
			next.use.AppStore = x.opened.AppStore
		default:
			next.use.Channels[c.Provider] = x.opened.Channel
		}
	}
	return next
}

// offers returns an app as the use cases know it. Products of a plan or
// a pack that cannot be read are those in old, and broken says that there are some.
func offers(a settings.App, all settings.Everything, old payments.App) (out payments.App, broken bool) {
	out = payments.App{TopUpCurrencies: a.TopUpCurrencies, TopUpMin: a.TopUpMin, TopUpMax: a.TopUpMax, Providers: a.Providers}
	if a.BundleID != "" {
		out.AppStore = &payments.AppStoreApp{BundleID: a.BundleID, Group: a.SubscriptionGroup}
	}
	for _, p := range all.Plans {
		if p.App != a.ID || len(p.Prices) == 0 {
			continue
		}
		now := p.Prices[0]
		x := domain.Plan{ID: p.ID, Name: p.Name, StripePrice: now.StripePrice, AppStoreProducts: now.AppStoreProducts, TrialDays: p.TrialDays,
			UserSelectable: p.UserSelectable, Retired: !p.OnSale}
		if now.StripePrice == "" && now.Amount > 0 {
			x.Priced, x.Amount, x.Currency, x.Interval, x.IntervalCount = true, now.Amount, now.Currency, now.Interval, now.IntervalCount
		}
		for _, was := range p.Prices[1:] {
			if was.StripePrice != "" && was.StripePrice != now.StripePrice {
				x.OldPrices = append(x.OldPrices, was.StripePrice)
			}
			x.OldProducts = append(x.OldProducts, was.AppStoreProducts...)
		}
		if slices.ContainsFunc(p.Prices, func(x settings.PlanPrice) bool { return x.Err != nil }) {
			broken = true
			if i := slices.IndexFunc(old.Plans, func(o domain.Plan) bool { return o.ID == p.ID }); i >= 0 {
				was := old.Plans[i]
				if now.Err != nil {
					x.AppStoreProducts = was.AppStoreProducts
				}
				x.OldProducts = append(append(x.OldProducts, was.OldProducts...), was.AppStoreProducts...)
				slices.Sort(x.OldProducts)
				x.OldProducts = slices.Compact(x.OldProducts)
			}
		}
		out.Plans = append(out.Plans, x)
	}
	for _, p := range all.Packs {
		if p.App != a.ID || len(p.Prices) == 0 {
			continue
		}
		now := p.Prices[0]
		x := domain.Pack{ID: p.ID, Name: p.Name, Amount: now.Amount, Currency: now.Currency, Credit: now.Credit, CreditCurrency: now.CreditCurrency,
			UserSelectable: p.UserSelectable, AppStoreProducts: now.AppStoreProducts, Retired: !p.OnSale}
		for i, was := range p.Prices[1:] {
			x.Earlier = append(x.Earlier, domain.PackVersion{Until: p.Prices[i].CreateTime, Amount: was.Amount, Currency: was.Currency,
				Credit: was.Credit, CreditCurrency: was.CreditCurrency, AppStoreProducts: was.AppStoreProducts})
		}
		if slices.ContainsFunc(p.Prices, func(x settings.PackPrice) bool { return x.Err != nil }) {
			broken = true
			if i := slices.IndexFunc(old.Packs, func(o domain.Pack) bool { return o.ID == p.ID }); i >= 0 {
				was := old.Packs[i]
				if now.Err != nil {
					x.AppStoreProducts = was.AppStoreProducts
				}
				for j, e := range x.Earlier {
					if p.Prices[j+1].Err == nil {
						continue
					}
					x.Earlier[j].AppStoreProducts = was.AppStoreProducts
					for _, known := range was.Earlier {
						if known.Until.Equal(e.Until) {
							x.Earlier[j].AppStoreProducts = known.AppStoreProducts
						}
					}
				}
			}
		}
		out.Packs = append(out.Packs, x)
	}
	return out, broken
}

func (s *Settings) openApp(ctx context.Context, a settings.App, old app, had bool) app {
	if a.Err != nil {
		s.Config.Logger.ErrorContext(ctx, "the settings of an app cannot be read; those from before stay in use, and without any it is not served", slog.String("app", a.ID), slog.Bool("before", had))
		if had {
			old.problem = a.Err
			return old
		}
		a.Enabled = false
		return app{App: a, problem: a.Err, lost: true}
	}
	secrets, err := settings.OpenApp(s.Secrets, a)
	if err == nil {
		return app{App: a, secrets: secrets}
	}
	s.Config.Logger.ErrorContext(ctx, "the secrets of an app cannot be opened with the keys of [secrets]; those from before stay in use, if there are any", slog.String("app", a.ID))
	return app{App: a, secrets: old.secrets, problem: err}
}

// open opens the live settings of a provider, or returns before if they are the
// same, or if these cannot be used.
func (s *Settings) open(ctx context.Context, c settings.Configured, bundles []appstore.App, before channel, had bool) channel {
	if had && before.problem == nil && same(before.version, c.Version) && before.account.ProviderAccount == c.Account.ProviderAccount &&
		(c.Provider != domain.AppStore || slices.Equal(before.bundles, bundles)) {
		return before
	}
	values, err := map[string]string(nil), c.Err
	if err == nil {
		values, err = c.Version.Open(s.Secrets, c.Version.Binding())
	}
	var opened providers.Opened
	if err == nil {
		opened, err = s.Providers.Open(c.Provider, values, bundles)
	}
	if err == nil {
		return channel{version: c.Version, account: c.Account, bundles: bundles, opened: opened, usable: true}
	}
	log := s.Config.Logger.With(slog.String("provider", string(c.Provider)), slog.Int("version", c.Version.Number))
	if had && before.usable {
		log.ErrorContext(ctx, "the settings of a provider cannot be used; those from before stay in use", slog.Int("in_use", before.version.Number), slog.Any("error", err))
		before.problem = err
		return before
	}
	log.ErrorContext(ctx, "the settings of a provider cannot be used; what goes through it waits", slog.Any("error", err))
	return channel{version: c.Version, account: c.Account, bundles: bundles, problem: err}
}

func same(a, b settings.Version) bool {
	return a.Number == b.Number && a.CreateTime.Equal(b.CreateTime) && a.Sealed == b.Sealed && maps.Equal(a.Plain, b.Plain)
}

// Use returns the settings of the use cases, for payments.Deps.Settings.
func (s *Settings) Use() *payments.Settings { return &s.now().use }

// Loaded reports whether the settings were read once.
func (s *Settings) Loaded() bool { return s.Get() != nil }

// IDs lists the apps whose backends and users may call.
func (s *Settings) IDs() []string { return slices.Clone(s.now().ids) }

// Known lists all apps, also those that are turned off.
func (s *Settings) Known() []string { return slices.Sorted(maps.Keys(s.now().apps)) }

// Key returns the app whose key has the digest.
func (s *Settings) Key(digest string) (string, bool) {
	id, ok := s.now().keys[digest]
	return id, ok
}

// Opened returns a provider as it is called now, and false for one that is not
// set up or cannot be used.
func (s *Settings) Opened(p domain.Provider) (providers.Opened, bool) {
	c := s.now().channels[p]
	return c.opened, c.usable
}

// Configured reports whether a provider is set up, though perhaps with settings
// that cannot be used.
func (s *Settings) Configured(p domain.Provider) bool {
	_, ok := s.now().channels[p]
	return ok
}

// Problem says why the live version of a provider is not in use, and which one
// is in its place, 0 for none. It is nil for one in order.
func (s *Settings) Problem(p domain.Provider) (inUse int, err error) {
	c := s.now().channels[p]
	if c.usable {
		inUse = c.version.Number
	}
	return inUse, c.problem
}

// AppProblem says why the secrets of an app cannot be used.
func (s *Settings) AppProblem(id string) error { return s.now().apps[id].problem }

// Test lists the providers that take no real money.
func (s *Settings) Test() []domain.Provider {
	out := []domain.Provider{}
	for p, c := range s.now().channels {
		if !c.account.Live {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

// Currencies are those that the rules name, or once did, and the apps' top-ups and
// packs.
func (s *Settings) Currencies() []string {
	now := s.now()
	out := slices.Concat(now.use.Rules.Currencies, now.known)
	for _, a := range now.use.Apps {
		out = append(out, a.TopUpCurrencies...)
		for _, p := range a.Packs {
			out = append(out, p.Currency, p.CreditCurrency)
		}
	}
	for i, c := range out {
		out[i] = strings.ToUpper(c)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// ErrFullWardKey is that the key of an app at ward, which was set before till
// took only those that read, can change users. It is not used.
var ErrFullWardKey = errors.New("it can change users: replace it in the console with one that only reads, which starts with rk_")

// WardKey returns the key of an app at ward, empty for one that has none, or
// fails with ErrFullWardKey.
func (s *Settings) WardKey(id string) (string, error) {
	a := s.now().apps[id]
	if a.secrets.WardKey == "" {
		return "", a.problem
	}
	if !strings.HasPrefix(a.secrets.WardKey, settings.WardKeyPrefix) {
		return "", ErrFullWardKey
	}
	return a.secrets.WardKey, nil
}

// ErrUnusable is that the webhook of an app cannot be signed now: its events
// wait.
var ErrUnusable = errors.New("the signing secret of the webhook cannot be opened")

// Endpoint returns where the events of an app go. It is hail.ErrNoEndpoint for
// an app that has no webhook, whose events are dropped, and another error while
// there is one that cannot be used, for which they wait.
func (s *Settings) Endpoint(_ context.Context, id string) (hail.Endpoint, error) {
	a, ok := s.now().apps[id]
	switch {
	case ok && a.lost:
		return hail.Endpoint{}, ErrUnusable
	case !ok || !a.WebhookEnabled:
		return hail.Endpoint{}, hail.ErrNoEndpoint
	case a.secrets.WebhookSecret == "":
		return hail.Endpoint{}, ErrUnusable
	}
	return a.App.Endpoint(a.secrets, s.Now())
}

// Accepts reports whether the webhook of an app takes events of type t.
func (s *Settings) Accepts(id, t string) bool {
	a, ok := s.now().apps[id]
	return ok && a.lost || ok && a.WebhookEnabled && hail.Endpoint{URL: a.WebhookURL, Types: a.WebhookTypes}.Accepts(t)
}
