package providers

import (
	"context"
	"errors"
	"fmt"

	"github.com/luminyra/conf/stored"
	"github.com/luminyra/till/internal/adapter/alipay"
	"github.com/luminyra/till/internal/adapter/appstore"
	"github.com/luminyra/till/internal/adapter/provider"
	"github.com/luminyra/till/internal/adapter/stripe"
	"github.com/luminyra/till/internal/application/settings"
	"github.com/luminyra/till/internal/domain"
)

// Settings returns a settings.Providers adapter backed by p.
func (p *Providers) Settings() settings.Providers { return settingsProviders{p} }

type settingsProviders struct{ *Providers }

var _ settings.Providers = settingsProviders{}

func (settingsProviders) Shape(p domain.Provider) stored.Shape  { return Shape(p) }
func (settingsProviders) SentTo(p domain.Provider) []string     { return SentTo(p) }
func (settingsProviders) CallbackPath(p domain.Provider) string { return CallbackPath(p) }
func (p settingsProviders) Open(of domain.Provider, values map[string]string, apps []settings.AppStoreApp) (settings.OpenedProvider, error) {
	as := make([]appstore.App, len(apps))
	for i, a := range apps {
		as[i] = appstore.App{BundleID: a.BundleID, AppleID: a.AppleID}
	}
	o, err := p.Providers.Open(of, values, as)
	if err != nil {
		return nil, err
	}
	return settingsOpened{o}, nil
}

type settingsOpened struct{ Opened }

func (o settingsOpened) Provider() domain.Provider { return o.Opened.Provider }

func (o settingsOpened) Verify(ctx context.Context) (domain.ProviderAccount, error) {
	a, err := o.Opened.Verify(ctx)
	if err == nil {
		return a, nil
	}
	return a, classifyVerifyError(err)
}

func (o settingsOpened) StripePrice(ctx context.Context, id string) (settings.StripePrice, error) {
	if o.Stripe == nil {
		return settings.StripePrice{}, errors.New("provider is not Stripe")
	}
	p, err := o.Stripe.Price(ctx, id)
	if stripe.IsNotFound(err) {
		return settings.StripePrice{}, fmt.Errorf("%w: %w", settings.ErrPriceNotFound, err)
	}
	if err != nil {
		return settings.StripePrice{}, err
	}
	out := settings.StripePrice{UnitAmount: p.UnitAmount, Currency: p.Currency, Active: p.Active}
	if p.Recurring != nil {
		out.Recurring = true
		out.Interval = domain.Interval(p.Recurring.Interval)
		out.IntervalCount = p.Recurring.IntervalCount
	}
	return out, nil
}

func classifyVerifyError(err error) error {
	refused := provider.KeyRefused(err)
	final := provider.Rejected(err) != nil
	if e, ok := errors.AsType[*stripe.Error](err); ok {
		refused, final = e.KeyRefused(), e.Final()
	}
	switch {
	case errors.Is(err, ErrNoApp):
		return fmt.Errorf("%w: %w", settings.ErrProviderNoApp, err)
	case errors.Is(err, ErrKeyMode):
		return fmt.Errorf("%w: %w", settings.ErrProviderKeyMode, err)
	case errors.Is(err, alipay.ErrUnsigned):
		return fmt.Errorf("%w: %w", settings.ErrProviderUnsigned, err)
	case refused:
		return fmt.Errorf("%w: %w", settings.ErrProviderKeyRefused, err)
	case final:
		return fmt.Errorf("%w: %w", settings.ErrProviderRejected, err)
	default:
		return err
	}
}
