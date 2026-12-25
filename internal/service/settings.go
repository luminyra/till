package service

import (
	"context"
	"slices"

	"github.com/luminyra/till/internal/appstore"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/provider"
	"github.com/luminyra/till/internal/stripe"
	"github.com/luminyra/writ"
)

// Settings are what operators set up: the providers and the apps. They do not
// change once the service has them; a change makes others. What is under way
// goes on with those that it began with, so that nothing sees half a change.
type Settings struct {
	Apps map[string]App
	// Stripe, when set, takes the payments of the Stripe flows and bills the
	// subscriptions.
	Stripe *stripe.Client
	// AppStore, when set, reads the purchases that customers make in the apps
	// that have an AppStore.
	AppStore *appstore.Client
	// Channels take the payments of the other providers' flows.
	Channels map[domain.Provider]provider.Channel
	// Bills are the providers whose daily bills the reconciliation reads.
	Bills map[domain.Provider]bool
	// Closed are the providers that take nothing new. What was begun with them
	// goes on: refunds, cancellations, renewals, notifications and the
	// reconciliation.
	Closed map[domain.Provider]bool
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

// takes reports whether an app may take new payments with a provider: one that
// is not closed, and that the app has not left out.
func (in *Settings) takes(app string, p domain.Provider) bool {
	allowed := in.Apps[app].Providers
	return !in.Closed[p] && (len(allowed) == 0 || slices.Contains(allowed, p))
}
