package payments

import (
	"context"
	"slices"

	"github.com/luminyra/till/internal/application/payments/appstore"
	"github.com/luminyra/till/internal/application/payments/provider"
	"github.com/luminyra/till/internal/application/payments/stripe"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/writ"
)

// Settings are what operators set up: the providers and the apps. They do not
// change once the service has them; a change makes others. What is under way
// goes on with those that it began with, so that nothing sees half a change.
type Settings struct {
	Apps map[string]App
	// Stripe, when set, takes the payments of the Stripe flows and bills the
	// subscriptions.
	Stripe stripe.Gateway
	// AppStore, when set, reads the purchases that customers make in the apps
	// that have an AppStore.
	AppStore appstore.Gateway
	// Channels take the payments of the other providers' flows.
	Channels map[domain.Provider]provider.Channel
	// Bills are the providers whose daily bills the reconciliation reads.
	Bills map[domain.Provider]bool
	// Closed are the providers that take nothing new. What was begun with them
	// goes on: refunds, cancellations, renewals, notifications and the
	// reconciliation.
	Closed map[domain.Provider]bool
	// Unusable are the providers that are set up with settings that cannot be
	// used now. What needs them waits.
	Unusable map[domain.Provider]bool
	// Accounts are the merchant's accounts that the providers are called with.
	// What is recorded at one keeps the provider from moving to another.
	Accounts map[domain.Provider]domain.ProviderAccount
	// Versions are those of the settings that the providers are called with.
	Versions map[domain.Provider]int
	// Rules hold for the till as a whole.
	Rules domain.Rules
}

// Fixed returns settings that never change, for Deps.Settings.
func Fixed(s Settings) func() *Settings { return func() *Settings { return &s } }

var noSettings = &Settings{}

type settingsKey struct{}

// pin has all that is done with the context it returns use the settings of
// now, or those pinned before.
func (s *Service) pin(ctx context.Context) context.Context {
	if _, ok := ctx.Value(settingsKey{}).(*Settings); ok {
		return ctx
	}
	return context.WithValue(ctx, settingsKey{}, s.use(ctx))
}

// use returns the settings that ctx is pinned to, or those of now.
func (s *Service) use(ctx context.Context) *Settings {
	if in, ok := ctx.Value(settingsKey{}).(*Settings); ok {
		return in
	}
	if s.settings != nil {
		if now := s.settings(); now != nil {
			return now
		}
	}
	return noSettings
}

// pinned is the layer that pins a command to the settings of its start.
func (s *Service) pinned() writ.Layer {
	return writ.Middleware(func(ctx context.Context, _ writ.Call, next func(context.Context) error) error {
		return next(s.pin(ctx))
	})
}

// absent is why a provider cannot be called: it is not set up, as public and
// the rest say, or it is with settings that cannot be used now.
func (in *Settings) absent(p domain.Provider, public, format string, args ...any) error {
	if !in.Unusable[p] {
		return domain.Fail(domain.ErrUnsupported, public, format, args...)
	}
	kind := domain.ErrProviderUnavailable
	if p == domain.Stripe {
		kind = domain.ErrStripeUnavailable
	}
	return domain.Fail(kind, "", "the settings of %s cannot be used", p)
}

// takes reports whether an app may take new payments with a provider: one that
// is not closed, and that the app has not left out.
func (in *Settings) takes(app string, p domain.Provider) bool {
	allowed := in.Apps[app].Providers
	return !in.Closed[p] && (len(allowed) == 0 || slices.Contains(allowed, p))
}

// useAccount notes, in the transaction of ctx, that something is recorded at
// the account of a provider. It fails, for the caller to try again, when the
// provider was moved to another account since the caller began.
func (s *Service) useAccount(ctx context.Context, p domain.Provider) error {
	in := s.use(ctx)
	if in.Accounts == nil {
		return nil // settings of a test, without accounts.
	}
	return s.store.UseAccount(ctx, p, in.Accounts[p])
}
