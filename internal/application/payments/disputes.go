package payments

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/luminyra/till/internal/application/payments/stripe"
	"github.com/luminyra/till/internal/domain"
)

// disputeRecheck is how long an open dispute goes unheard of before till
// asks Stripe about it.
const disputeRecheck = 24 * time.Hour

// refreshDispute reads a dispute of a payment from Stripe and records what
// it says. A key that may not read disputes, as a restricted one may not,
// leaves the payment marked disputed without the dispute's details.
func (s *Service) refreshDispute(ctx context.Context, id string, p domain.Payment) error {
	asked := s.now()
	d, err := s.use(ctx).Stripe.Dispute(ctx, id)
	if skipped, err := s.disputeSkipped(ctx, id, err); skipped || err != nil {
		return err
	}
	return s.saveDispute(ctx, d, p, asked)
}

// disputeSkipped reports whether Stripe refused, for good, to say what it
// knows of a dispute. A key that Stripe does not take at all is no such
// refusal: the dispute is read once there is another.
func (s *Service) disputeSkipped(ctx context.Context, id string, err error) (bool, error) {
	var se *stripe.Error
	if errors.As(err, &se) && !se.Temporary() && se.Status != http.StatusUnauthorized {
		s.log.WarnContext(ctx, "dispute not read; does the Stripe key have the permission to read disputes?",
			slog.String("dispute", id), slog.Any("error", err))
		return true, nil
	}
	return false, err
}

func (s *Service) saveDispute(ctx context.Context, d stripe.Dispute, p domain.Payment, asked time.Time) error {
	return s.store.SaveDispute(ctx, domain.Dispute{ID: d.ID, App: p.App, PaymentID: p.ID(), Amount: d.Amount,
		Currency: strings.ToUpper(d.Currency), Reason: d.Reason, Status: d.Status, DueAt: unix(d.DueBy),
		CreatedAt: unix(d.Created), CheckedAt: asked})
}

// findDispute records a dispute that the balance tells of, when it is of
// one of till's payments.
func (s *Service) findDispute(ctx context.Context, id string) error {
	asked := s.now()
	d, err := s.use(ctx).Stripe.Dispute(ctx, id)
	if skipped, err := s.disputeSkipped(ctx, id, err); skipped || err != nil {
		return err
	}
	p, err := s.store.PaymentByCharge(ctx, d.Charge)
	if errors.Is(err, domain.ErrNotFound) && d.PaymentIntent != "" {
		p, err = s.store.PaymentByIntent(ctx, d.PaymentIntent, false)
	}
	if errors.Is(err, domain.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if !p.Disputed && p.StripePaymentIntent != "" {
		pi, err := s.use(ctx).Stripe.PaymentIntent(ctx, p.StripePaymentIntent)
		if err != nil {
			return err
		}
		if p, err = s.applyIntent(ctx, pi); err != nil {
			return err
		}
	}
	return s.saveDispute(ctx, d, p, asked)
}

// checkDisputes asks Stripe about the open disputes that nothing was heard
// of for a day, and returns how many it asked about.
func (s *Service) checkDisputes(ctx context.Context, now time.Time, limit int) (int, error) {
	due, err := s.store.DisputesToCheck(ctx, now.Add(-disputeRecheck), limit)
	if err != nil {
		return 0, err
	}
	var errs []error
	for _, d := range due {
		p, err := s.store.Payment(ctx, d.PaymentID, false)
		if err == nil {
			err = s.refreshDispute(ctx, d.ID, p)
		}
		if err == nil {
			// Also when Stripe refused to say, not to ask at every poll.
			err = s.store.DisputeChecked(ctx, d.ID, now)
		}
		errs = append(errs, err)
	}
	return len(due), errors.Join(errs...)
}
