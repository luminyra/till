package persistence

import (
	"context"
	"time"

	"github.com/luminyra/cask"
	"github.com/luminyra/errs"
	"github.com/luminyra/till/internal/domain"
)

const openPrepaid = `provider IN ('alipay', 'wechatpay') AND status NOT IN ('canceled', 'incomplete_expired')`

// InvoiceByPayment reads the invoice that a payment is for.
func (s *Store) InvoiceByPayment(ctx context.Context, payment string) (domain.Invoice, error) {
	return s.oneInvoice(ctx, "payment_id = @payment", cask.Args{"payment": payment})
}

// OpenInvoices lists the invoices of a subscription that wait to be paid, newest
// first.
func (s *Store) OpenInvoices(ctx context.Context, subscription string) ([]domain.Invoice, error) {
	return s.invoices(ctx, `SELECT `+invoiceColumns+` FROM invoices WHERE subscription_id = @sub AND status = 'open'
		ORDER BY created_at DESC, id DESC`, cask.Args{"sub": subscription})
}

// PrepaidOver returns the prepaid subscriptions whose time is over at now, and
// that nothing was done about.
func (s *Store) PrepaidOver(ctx context.Context, now time.Time, limit int) ([]string, error) {
	ids, err := s.db.List[string](ctx, `SELECT id FROM subscriptions WHERE `+openPrepaid+` AND current_period_end <= @now
		AND status <> 'incomplete' AND (status <> 'past_due' OR open_payment = '') ORDER BY current_period_end LIMIT @limit`,
		cask.Args{"now": now, "limit": limit})
	return ids, errs.Wrap(err, "till: read subscriptions that are over")
}

// PrepaidExpiring returns the prepaid subscriptions whose time is over by until,
// and whose app was not told.
func (s *Store) PrepaidExpiring(ctx context.Context, now, until time.Time, limit int) ([]string, error) {
	ids, err := s.db.List[string](ctx, `SELECT id FROM subscriptions WHERE `+openPrepaid+` AND status IN ('trialing', 'active')
		AND current_period_end > @now AND current_period_end <= @until AND expiry_told IS DISTINCT FROM current_period_end
		ORDER BY current_period_end LIMIT @limit`, cask.Args{"now": now, "until": until, "limit": limit})
	return ids, errs.Wrap(err, "till: read subscriptions that expire")
}

// FlagSecond marks a payment that bought nothing, since its subscription had
// ended, for the console to list until it is refunded.
func (s *Store) FlagSecond(ctx context.Context, payment, subscription string) error {
	_, err := s.db.Exec(ctx, `UPDATE payments SET metadata = metadata || jsonb_build_object(@key::text, @sub::text) WHERE id = @id`,
		cask.Args{"id": payment, "key": domain.SecondSubscription, "sub": subscription})
	return errs.Wrap(err, "till: mark payment")
}
