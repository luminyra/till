package till

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/luminyra/resil"
	"github.com/luminyra/till/internal/service"
	"github.com/luminyra/till/internal/stripe"
)

// CheckPlans reads the price of every plan from Stripe and fails when one
// cannot be a plan's: missing, one-time, inactive or without a fixed
// amount. When Stripe cannot be reached, or does not answer, it says so on
// out and checks nothing, so that a configuration is checked offline too.
func CheckPlans(ctx context.Context, cfg Config, out io.Writer) error {
	var prices []string
	for _, a := range cfg.Apps {
		for _, p := range a.Plans {
			if p.StripePrice != "" && !slices.Contains(prices, p.StripePrice) {
				prices = append(prices, p.StripePrice)
			}
		}
	}
	if len(prices) == 0 || !cfg.Stripe.Enabled() {
		return nil
	}
	client, err := stripe.New(stripe.Config{
		SecretKey: cfg.Stripe.SecretKey, BaseURL: cfg.Stripe.BaseURL, APIVersion: cfg.Stripe.APIVersion,
		HTTP: &http.Client{Timeout: min(cfg.Stripe.Timeout, 10*time.Second)}, Retry: resil.Retry{Attempts: 1},
	})
	if err != nil {
		return err
	}
	var errs []error
	for _, id := range prices {
		p, err := client.Price(ctx, id)
		if se, ok := errors.AsType[*stripe.Error](err); err != nil && (!ok || se.Temporary()) {
			_, werr := fmt.Fprintf(out, "plans not checked: Stripe could not be reached: %v\n", err)
			return werr
		}
		if err == nil {
			err = service.CheckPrice(p)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("plan price %s: %w", id, err))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "plans ok: %d prices\n", len(prices))
	return err
}
