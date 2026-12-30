package payments

import (
	"context"
	"errors"
	"log/slog"

	"github.com/luminyra/till/internal/domain"
)

// ApplySession brings the payment of a Checkout Session up to what Stripe
// says of the session: one that expired unpaid cancels the payment.
type ApplySession struct {
	Session domain.SessionState
	// Payment is till's ID of the payment, which the metadata of till's own
	// sessions names: it finds a payment of the checkout flow that has not
	// recorded its session yet. The client_reference_id is not enough, as the
	// customer sets that of a payment link in its URL.
	Payment string
}

type applySession struct{ s *Service }

func (h applySession) Handle(ctx context.Context, in ApplySession) (domain.Payment, error) {
	s := h.s
	p, err := s.store.PaymentBySession(ctx, in.Session.ID, true)
	if errors.Is(err, domain.ErrNotFound) && in.Payment != "" {
		p, err = s.store.Payment(ctx, in.Payment, true)
		if err == nil && !takesSession(p, in.Session) {
			s.log.WarnContext(ctx, "checkout session names a payment that it is not of", slog.String("payment", p.ID()),
				slog.String("session", in.Session.ID), slog.String("payment_session", p.StripeCheckoutSession))
			return domain.Payment{}, domain.Fail(domain.ErrNotFound, "", "session %s for payment %s of session %q", in.Session.ID, p.ID(), p.StripeCheckoutSession)
		}
	}
	if err != nil {
		return domain.Payment{}, err
	}
	if err := s.settle(ctx, &p, p.ApplySession(in.Session, s.now())); err != nil {
		return domain.Payment{}, err
	}
	return p, nil
}

// takesSession reports whether a payment may record a Checkout Session as its
// own: it is of the checkout flow, and has no other session or intent.
func takesSession(p domain.Payment, cs domain.SessionState) bool {
	return p.Flow == domain.CheckoutFlow &&
		(p.StripeCheckoutSession == "" || p.StripeCheckoutSession == cs.ID) &&
		(p.StripePaymentIntent == "" || p.StripePaymentIntent == cs.PaymentIntent)
}
