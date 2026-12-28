package payments

import (
	"context"
	"errors"
	"testing"

	"github.com/luminyra/till/internal/application/payments/stripe"
	"github.com/luminyra/till/internal/domain"
)

type priceStub struct {
	stripe.Gateway
	calls []string
	err   error
}

func (p *priceStub) Price(_ context.Context, id string) (stripe.Price, error) {
	p.calls = append(p.calls, id)
	return stripe.Price{}, p.err
}

func TestRefreshPricesPinsGateway(t *testing.T) {
	failure := errors.New("price unavailable")
	first := &priceStub{err: failure}
	next := &priceStub{err: errors.New("new gateway")}
	apps := map[string]App{"shop": {Plans: []domain.Plan{{StripePrice: "a"}, {StripePrice: "b"}, {StripePrice: "a"}}}}
	current := first
	s := &Service{settings: func() *Settings {
		selected := current
		current = next
		return &Settings{Apps: apps, Stripe: selected}
	}}
	if err := s.RefreshPrices(t.Context()); !errors.Is(err, failure) {
		t.Fatalf("refresh error = %v, want gateway failure", err)
	}
	if len(first.calls) != 2 || len(next.calls) != 0 {
		t.Fatalf("first gateway calls = %v, next = %v", first.calls, next.calls)
	}
	if err := s.RefreshPrices(t.Context()); !errors.Is(err, next.err) || len(next.calls) != 2 {
		t.Fatalf("next refresh calls = %v, error = %v", next.calls, err)
	}
}
