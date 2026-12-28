package settings

import (
	"context"
	"errors"
	"strings"

	"github.com/luminyra/till/internal/domain"
)

// Queries provides the pure read-only queries for control-plane settings.
// Reads never mutate state and never go through writ.
type Queries struct {
	s *Service
}

// Queries returns the pure read-only query view over s.
func (s *Service) Queries() Queries { return Queries{s: s} }

// Everything returns all settings. Their secrets are sealed.
func (q Queries) Everything(ctx context.Context) (Everything, error) {
	return q.s.Store.Everything(ctx)
}

// Open counts what has not ended, of a provider or, when it is empty, of all,
// and so of an app.
func (q Queries) Open(ctx context.Context, p domain.Provider, app string) (Open, error) {
	return q.s.Store.Open(ctx, p, app)
}

// Billed counts the subscriptions of an app that have not ended, by the price at
// Stripe.
func (q Queries) Billed(ctx context.Context, app string) (map[string]int64, error) {
	return q.s.Store.Billed(ctx, app)
}

// ChannelVersions lists the versions of a provider's settings that are kept, the
// newest first.
func (q Queries) ChannelVersions(ctx context.Context, p domain.Provider) ([]Version, error) {
	return q.s.Store.ChannelVersions(ctx, p)
}

// CheckWardKey has ward say that key is the app's and only reads. That ward does
// not answer is an error of its own, which says nothing of the key.
func (q Queries) CheckWardKey(ctx context.Context, app, key string) error {
	if err := ValidateWardKey(key); err != nil {
		return err
	}
	if q.s.Ward == nil {
		return domain.InvalidField("key", "till has no address of ward to check the key with. Set auth.issuer or ward.origin in its configuration first.")
	}
	switch ok, err := q.s.Ward.CheckReader(ctx, app, key); {
	case err != nil:
		return domain.Fail(domain.ErrWardUnavailable, "", "key of %s: %v", app, err)
	case !ok:
		return domain.InvalidField("key", "ward does not take this as a secret key of the app that only reads.")
	}
	return nil
}

// CheckPrices asks Stripe about the price in force of each plan of an app.
func (q Queries) CheckPrices(ctx context.Context, app string) ([]PriceCheck, error) {
	all, err := q.s.Store.Everything(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := all.App(app); err != nil {
		return nil, err
	}
	stripeProvider, err := q.s.stripeProvider(all)
	if err != nil {
		return nil, err
	}
	out := []PriceCheck{}
	for _, p := range all.Plans {
		if p.App != app || p.Prices[0].StripePrice == "" {
			continue
		}
		now := p.Prices[0]
		x := PriceCheck{Plan: p.ID, StripePrice: now.StripePrice, State: PriceUnknown}
		price, err := stripeProvider.StripePrice(ctx, now.StripePrice)
		switch {
		case errors.Is(err, ErrPriceNotFound):
			x.State = PriceMissing
		case err != nil:
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			q.s.logger().WarnContext(ctx, "price not compared with Stripe", "plan", p.ID, "error", err)
		default:
			x.Amount, x.Currency = price.UnitAmount, strings.ToUpper(price.Currency)
			if price.Recurring {
				x.Interval, x.IntervalCount = price.Interval, price.IntervalCount
			}
			switch {
			case x.Amount != now.Amount || x.Currency != now.Currency || x.Interval != now.Interval || x.IntervalCount != now.IntervalCount:
				x.State = PriceDiffers
			case !price.Active:
				x.State = PriceArchived
			default:
				x.State = PriceOK
			}
		}
		out = append(out, x)
	}
	return out, nil
}

// Everything returns all settings. Their secrets are sealed.
func (s *Service) Everything(ctx context.Context) (Everything, error) {
	return s.Queries().Everything(ctx)
}

// Open counts what has not ended, of a provider or, when it is empty, of all,
// and so of an app.
func (s *Service) Open(ctx context.Context, p domain.Provider, app string) (Open, error) {
	return s.Queries().Open(ctx, p, app)
}

// Billed counts the subscriptions of an app that have not ended, by the price at
// Stripe.
func (s *Service) Billed(ctx context.Context, app string) (map[string]int64, error) {
	return s.Queries().Billed(ctx, app)
}

// ChannelVersions lists the versions of a provider's settings that are kept, the
// newest first.
func (s *Service) ChannelVersions(ctx context.Context, p domain.Provider) ([]Version, error) {
	return s.Queries().ChannelVersions(ctx, p)
}

// CheckWardKey has ward say that key is the app's and only reads.
func (s *Service) CheckWardKey(ctx context.Context, app, key string) error {
	return s.Queries().CheckWardKey(ctx, app, key)
}

// CheckPrices asks Stripe about the price in force of each plan of an app.
func (s *Service) CheckPrices(ctx context.Context, app string) ([]PriceCheck, error) {
	return s.Queries().CheckPrices(ctx, app)
}
