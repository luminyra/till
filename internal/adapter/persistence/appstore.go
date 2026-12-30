package persistence

import (
	"context"
	"errors"
	"time"

	"github.com/luminyra/cask"
	"github.com/luminyra/errs"
	"github.com/luminyra/till/internal/application/payments"
	"github.com/luminyra/till/internal/domain"
)

// SaveAppStoreAccount gives a customer of an app the token, unless they have
// one, and returns the token they have.
func (s *Store) SaveAppStoreAccount(ctx context.Context, a payments.AppStoreAccountRecord, now time.Time) (string, error) {
	if _, err := s.db.Exec(ctx, `INSERT INTO app_store_accounts (token, app, customer, created_at)
		VALUES (@token, @app, @customer, @now) ON CONFLICT (app, customer) DO NOTHING`,
		cask.Args{"token": a.Token, "app": a.App, "customer": a.Customer, "now": now}); err != nil {
		return "", errs.Wrap(err, "till: record App Store account")
	}
	token, err := s.db.Get[string](ctx, `SELECT token FROM app_store_accounts WHERE app = @app AND customer = @customer`,
		cask.Args{"app": a.App, "customer": a.Customer})
	return token, errs.Wrap(err, "till: read App Store account")
}

// AppStoreAccountRecord returns the customer whom a token names, of whichever app.
func (s *Store) AppStoreAccount(ctx context.Context, token string) (payments.AppStoreAccountRecord, error) {
	a, err := s.db.Get[payments.AppStoreAccountRecord](ctx, `SELECT token, app, customer FROM app_store_accounts WHERE token = @token`, cask.Args{"token": token})
	if errors.Is(err, cask.ErrNotFound) {
		return a, domain.Fail(domain.ErrNotFound, "", "no customer has the App Store account token")
	}
	return a, errs.Wrap(err, "till: read App Store account")
}

// LockAppStore serializes what is done about a transaction of the App Store
// until the transaction of ctx ends.
func (s *Store) LockAppStore(ctx context.Context, transaction string) error {
	_, err := s.db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended(@id, 7413))`, cask.Args{"id": transaction})
	return errs.Wrap(err, "till: lock App Store transaction")
}

// LockSubscriber serializes the subscriptions started for a customer of an
// app until the transaction of ctx ends.
func (s *Store) LockSubscriber(ctx context.Context, app, customer string) error {
	_, err := s.db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended(@who, 7414))`, cask.Args{"who": app + ":" + customer})
	return errs.Wrap(err, "till: lock subscriber")
}

// PaymentByAppStore reads and locks the payment of a transaction.
func (s *Store) PaymentByAppStore(ctx context.Context, transaction string) (domain.Payment, error) {
	return s.onePayment(ctx, "provider = 'appstore' AND provider_trade = @id", cask.Args{"id": transaction}, true)
}

// OpenSubscriptions returns the subscriptions of a customer that have not
// ended, oldest first.
func (s *Store) OpenSubscriptions(ctx context.Context, app, customer string) ([]domain.Subscription, error) {
	return s.subscriptions(ctx, `SELECT `+subscriptionColumns+` FROM subscriptions WHERE app = @app AND customer = @customer
		AND status NOT IN ('canceled', 'incomplete_expired') ORDER BY created_at, id`, cask.Args{"app": app, "customer": customer})
}

// HadTrial reports whether a customer of an app had a free trial of any plan,
// with any provider, or has a subscription that may still start one. A period of
// the App Store that cost nothing counts: once it is over, only its invoice tells
// of it.
func (s *Store) HadTrial(ctx context.Context, app, customer string) (bool, error) {
	had, err := s.db.Get[bool](ctx, `SELECT EXISTS (SELECT 1 FROM subscriptions s WHERE s.app = @app AND s.customer = @customer
		AND (s.trial_end IS NOT NULL OR s.trial_days > 0 AND s.status NOT IN ('canceled', 'incomplete_expired')
			OR s.provider = 'appstore' AND EXISTS (SELECT 1 FROM invoices i WHERE i.subscription_id = s.id AND i.amount_due = 0)))`,
		cask.Args{"app": app, "customer": customer})
	return had, errs.Wrap(err, "till: read trials")
}

// SubscriptionByAppStore reads the latest subscription of an original
// transaction, and locks it when lock is set.
func (s *Store) SubscriptionByAppStore(ctx context.Context, original string, lock bool) (domain.Subscription, error) {
	return s.oneSubscription(ctx, `id = (SELECT id FROM subscriptions WHERE app_store_original = @original
		ORDER BY status IN ('canceled', 'incomplete_expired'), created_at DESC, id DESC LIMIT 1)`, cask.Args{"original": original}, lock)
}

// InvoiceByAppStore reads the invoice of a transaction.
func (s *Store) InvoiceByAppStore(ctx context.Context, transaction string) (domain.Invoice, error) {
	return s.oneInvoice(ctx, "app_store_transaction = @id", cask.Args{"id": transaction})
}

// AppStoreCursor returns how far the notifications of a bundle that Apple
// could not deliver were read, and when they were last looked for; zero
// times before the first.
func (s *Store) AppStoreCursor(ctx context.Context, bundle string) (readTo, checked time.Time, err error) {
	row, err := s.db.Get[struct {
		ReadTo    time.Time `db:"read_to"`
		CheckedAt time.Time `db:"checked_at"`
	}](ctx, `SELECT read_to, checked_at FROM app_store_cursors WHERE bundle = @bundle`, cask.Args{"bundle": bundle})
	if errors.Is(err, cask.ErrNotFound) {
		return time.Time{}, time.Time{}, nil
	}
	return row.ReadTo.UTC(), row.CheckedAt.UTC(), errs.Wrap(err, "till: read App Store cursor")
}

// SaveAppStoreCursor records how far a bundle's notifications were read.
func (s *Store) SaveAppStoreCursor(ctx context.Context, bundle string, readTo, checked time.Time) error {
	_, err := s.db.Exec(ctx, `INSERT INTO app_store_cursors (bundle, read_to, checked_at) VALUES (@bundle, @to, @at)
		ON CONFLICT (bundle) DO UPDATE SET read_to = GREATEST(app_store_cursors.read_to, EXCLUDED.read_to),
		checked_at = EXCLUDED.checked_at`, cask.Args{"bundle": bundle, "to": readTo, "at": checked})
	return errs.Wrap(err, "till: write App Store cursor")
}
