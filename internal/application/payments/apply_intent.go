package payments

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/luminyra/till/internal/domain"
)

// ApplyIntent brings the payment of a PaymentIntent up to what Stripe says
// of it: a payment that succeeds is posted to the ledger, with its fee once
// Stripe tells it. An intent that succeeded for another amount or currency
// than the payment's is refused, and posts nothing.
type ApplyIntent struct {
	Intent domain.IntentState
	// Payment is till's ID of the payment, from the intent's metadata: it
	// finds a payment that has not recorded its intent yet, or has recorded
	// this one. A payment bound to another intent is not found.
	Payment string
}

type applyIntent struct{ s *Service }

func (h applyIntent) Handle(ctx context.Context, in ApplyIntent) (domain.Payment, error) {
	s := h.s
	i := in.Intent
	p, err := s.store.PaymentByIntent(ctx, i.ID, true)
	if errors.Is(err, domain.ErrNotFound) && in.Payment != "" {
		p, err = s.store.Payment(ctx, in.Payment, true)
		if err == nil && p.StripePaymentIntent != "" && p.StripePaymentIntent != i.ID {
			// Metadata is not proof: an intent claiming a payment that has
			// another must not take it over.
			s.log.WarnContext(ctx, "intent names a payment that has another intent", slog.String("payment", p.ID()),
				slog.String("intent", i.ID), slog.String("payment_intent", p.StripePaymentIntent))
			return domain.Payment{}, domain.Fail(domain.ErrNotFound, "", "intent %s for payment %s of intent %s", i.ID, p.ID(), p.StripePaymentIntent)
		}
	}
	if err != nil {
		return domain.Payment{}, err
	}
	if i.Status == domain.Succeeded && p.Status != domain.Succeeded &&
		(i.AmountReceived != p.Amount || !strings.EqualFold(i.Currency, p.Currency)) {
		// Never post what was not paid: tell the operator.
		s.log.ErrorContext(ctx, "the PaymentIntent does not match the payment", slog.String("payment", p.ID()),
			slog.String("intent", i.ID), slog.Int64("amount_received", i.AmountReceived), slog.Int64("amount", p.Amount),
			slog.String("intent_currency", i.Currency))
		return domain.Payment{}, domain.Fail(domain.ErrProviderRejected, "", "intent %s received %d %s for payment %s of %d %s",
			i.ID, i.AmountReceived, i.Currency, p.ID(), p.Amount, p.Currency)
	}
	if err := s.settle(ctx, &p, p.ApplyIntent(i, s.now())); err != nil {
		return domain.Payment{}, err
	}
	return p, nil
}
