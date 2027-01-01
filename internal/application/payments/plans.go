package payments

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/luminyra/till/internal/application/payments/stripe"
	"github.com/luminyra/till/internal/domain"
)

// CheckPrice reports why a Stripe price cannot be a plan's: it must be
// recurring, active and of a fixed amount.
func CheckPrice(p stripe.Price) error {
	switch {
	case p.Recurring == nil:
		return fmt.Errorf("price %s is not recurring", p.ID)
	case !p.Active:
		return fmt.Errorf("price %s is not active", p.ID)
	case p.UnitAmount <= 0:
		return fmt.Errorf("price %s has no fixed amount", p.ID)
	}
	return nil
}

// RefreshPrices reads the prices of every app's plans from Stripe, which
// say what the plans cost and how often they bill. A price Stripe cannot
// give, or that cannot be a plan's, leaves its plan as it was: unpriced
// until a refresh reads it.
func (s *Service) RefreshPrices(ctx context.Context) error {
	ctx = s.pin(ctx)
	if s.use(ctx).Stripe == nil {
		return nil
	}
	seen := map[string]bool{}
	var errs []error
	for _, app := range s.use(ctx).Apps {
		for _, plan := range app.Plans {
			if plan.StripePrice == "" || seen[plan.StripePrice] {
				continue
			}
			seen[plan.StripePrice] = true
			if _, err := s.loadPrice(ctx, plan.StripePrice); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// loadPrice reads a price from Stripe and keeps it.
func (s *Service) loadPrice(ctx context.Context, id string) (stripe.Price, error) {
	p, err := s.use(ctx).Stripe.Price(ctx, id)
	if err != nil {
		return stripe.Price{}, fmt.Errorf("price %s: %w", id, err)
	}
	if err := CheckPrice(p); err != nil {
		return stripe.Price{}, err
	}
	s.prices.Store(id, p)
	return p, nil
}

// price returns a price, read from Stripe unless it is kept.
func (s *Service) price(ctx context.Context, id string) (stripe.Price, error) {
	if v, ok := s.prices.Load(id); ok {
		return v.(stripe.Price), nil
	}
	return s.loadPrice(ctx, id)
}

// priced fills in what Stripe's price says of a plan, when it is known.
func (s *Service) priced(ctx context.Context, p domain.Plan) domain.Plan {
	v, ok := s.prices.Load(p.StripePrice)
	if !ok {
		return p
	}
	price := v.(stripe.Price)
	p.Priced, p.Amount, p.Currency = true, price.UnitAmount, strings.ToUpper(price.Currency)
	p.Interval, p.IntervalCount = domain.Interval(price.Recurring.Interval), price.Recurring.IntervalCount
	return p
}

// plan returns a plan of an app.
func (s *Service) plan(ctx context.Context, app, id string) (domain.Plan, bool) {
	for _, p := range s.use(ctx).Apps[app].Plans {
		if p.ID == id {
			return s.priced(ctx, p), true
		}
	}
	return domain.Plan{}, false
}

// planOfPrice returns the ID of the first plan of an app that bills a
// price, or once did, or "" when none does.
func (s *Service) planOfPrice(ctx context.Context, app, price string) string {
	for _, p := range s.use(ctx).Apps[app].Plans {
		if p.Bills(price) {
			return p.ID
		}
	}
	return ""
}

// Plans lists the plans of the caller's app that Stripe priced or that are
// prepaid, not those that only the App Store sells, whose prices StoreKit has:
// all of them for a backend, those users may choose for a user. When prices are
// missing it asks Stripe again first.
func (s *Service) Plans(ctx context.Context, c Caller) ([]domain.Plan, error) {
	ctx = s.pin(ctx)
	stripeOn := s.use(ctx).Stripe != nil
	plans := slices.DeleteFunc(slices.Clone(s.use(ctx).Apps[c.App].Plans), func(p domain.Plan) bool {
		return p.Retired || !p.Prepaid() && (p.StripePrice == "" || !stripeOn)
	})
	if !stripeOn && len(plans) == 0 {
		if s.use(ctx).AppStore != nil {
			return nil, nil
		}
		return nil, s.billing(ctx)
	}
	for _, p := range plans {
		if _, ok := s.prices.Load(p.StripePrice); !ok && !p.Prepaid() {
			if err := s.RefreshPrices(ctx); err != nil {
				s.log.WarnContext(ctx, "plans not priced", "error", err)
			}
			break
		}
	}
	out := make([]domain.Plan, 0, len(plans))
	priced := 0
	for _, p := range plans {
		p = s.priced(ctx, p)
		if !p.Priced {
			continue
		}
		priced++
		if c.Backend || p.UserSelectable {
			p.Flows = s.planFlows(ctx, c.App, p)
			out = append(out, p)
		}
	}
	if priced == 0 && len(plans) > 0 {
		return nil, domain.Fail(domain.ErrStripeUnavailable, "", "no plan of %s is priced", c.App)
	}
	return out, nil
}

// planFlows returns the flows that a plan can be paid with now.
func (s *Service) planFlows(ctx context.Context, app string, p domain.Plan) []domain.Flow {
	return slices.DeleteFunc(slices.Clone(domain.Flows), func(f domain.Flow) bool {
		if p.Prepaid() {
			return f.Provider() == domain.Stripe || s.takesPeriods(ctx, app, p, f) != nil
		}
		return f.Provider() != domain.Stripe || s.available(ctx, app, f) != nil
	})
}
