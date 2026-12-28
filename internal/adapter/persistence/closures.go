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

const closureColumns = `app, customer, deleted_at, closed_at, attempts, next_attempt_at, last_error, review_since`

// CloseCustomer records that a customer was deleted, and reports whether it
// was news.
func (s *Store) CloseCustomer(ctx context.Context, app, customer string, deletedAt, now time.Time) (bool, error) {
	res, err := s.db.Exec(ctx, `INSERT INTO customer_closures (app, customer, deleted_at, closed_at, next_attempt_at)
		VALUES (@app, @customer, @deleted, @now, @now) ON CONFLICT (app, customer) DO NOTHING`,
		cask.Args{"app": app, "customer": customer, "deleted": deletedAt, "now": now})
	if err != nil {
		return false, errs.Wrap(err, "till: close customer")
	}
	n, err := res.RowsAffected()
	return n > 0, errs.Wrap(err, "till: close customer")
}

// CustomerClosed reports whether a customer was deleted.
func (s *Store) CustomerClosed(ctx context.Context, app, customer string) (bool, error) {
	closed, err := s.db.Get[bool](ctx, `SELECT EXISTS (SELECT 1 FROM customer_closures WHERE app = @app AND customer = @customer)`,
		cask.Args{"app": app, "customer": customer})
	return closed, errs.Wrap(err, "till: read closed customer")
}

// ReopenClosure has the closure of a customer, if there is one, looked at
// again now, settled or not, and reports whether there is. An attempt under
// way does not settle it then.
func (s *Store) ReopenClosure(ctx context.Context, app, customer string, now time.Time) (bool, error) {
	res, err := s.db.Exec(ctx, `UPDATE customer_closures SET settled_at = NULL, attempts = CASE WHEN settled_at IS NULL THEN attempts ELSE 0 END, next_attempt_at = @now
		WHERE app = @app AND customer = @customer`, cask.Args{"app": app, "customer": customer, "now": now})
	if err != nil {
		return false, errs.Wrap(err, "till: reopen closure")
	}
	n, err := res.RowsAffected()
	return n > 0, errs.Wrap(err, "till: reopen closure")
}

// ClaimClosure takes the closure that has been due the longest until until;
// ok is false when none is due.
func (s *Store) ClaimClosure(ctx context.Context, now, until time.Time) (c payments.Closure, ok bool, err error) {
	c, err = s.db.Get[payments.Closure](ctx, `UPDATE customer_closures SET attempts = attempts + 1, next_attempt_at = @until
		WHERE (app, customer) = (SELECT app, customer FROM customer_closures WHERE settled_at IS NULL AND next_attempt_at <= @now
			ORDER BY next_attempt_at LIMIT 1 FOR UPDATE SKIP LOCKED)
		RETURNING `+closureColumns, cask.Args{"now": now, "until": until})
	if errors.Is(err, cask.ErrNotFound) {
		return payments.Closure{}, false, nil
	}
	return c, err == nil, errs.Wrap(err, "till: claim closure")
}

// FinishClosure records what became of the attempt that claimed c. One
// reopened meanwhile stays due.
func (s *Store) FinishClosure(ctx context.Context, c payments.Closure, o payments.ClosureOutcome, now time.Time) error {
	_, err := s.db.Exec(ctx, `UPDATE customer_closures SET settled_at = CASE WHEN @settled THEN @now::timestamptz END,
		next_attempt_at = @next, last_error = @error, review_since = CASE WHEN @review THEN COALESCE(review_since, @now) END
		WHERE app = @app AND customer = @customer AND settled_at IS NULL AND attempts = @attempts AND next_attempt_at = @claim`,
		cask.Args{"settled": o.Settled, "review": o.Review, "now": now, "next": o.Next, "error": o.Error, "app": c.App, "customer": c.Customer,
			"attempts": c.Attempts, "claim": c.NextAttemptAt})
	return errs.Wrap(err, "till: write closure")
}

// Review returns the closure of a customer that waits for a person, or
// domain.ErrNotFound.
func (s *Store) Review(ctx context.Context, app, customer string) (payments.Closure, error) {
	c, err := s.db.Get[payments.Closure](ctx, `SELECT `+closureColumns+` FROM customer_closures
		WHERE app = @app AND customer = @customer AND settled_at IS NULL AND review_since IS NOT NULL`, cask.Args{"app": app, "customer": customer})
	if errors.Is(err, cask.ErrNotFound) {
		return payments.Closure{}, domain.ErrNotFound
	}
	return c, errs.Wrap(err, "till: read closure")
}

// SettleReviewed settles the closure of a customer that waits for a person,
// and reports whether there was one. What it waited for stays in last_error.
func (s *Store) SettleReviewed(ctx context.Context, app, customer string, now time.Time) (bool, error) {
	res, err := s.db.Exec(ctx, `UPDATE customer_closures SET settled_at = @now, review_since = NULL
		WHERE app = @app AND customer = @customer AND settled_at IS NULL AND review_since IS NOT NULL`,
		cask.Args{"app": app, "customer": customer, "now": now})
	if err != nil {
		return false, errs.Wrap(err, "till: settle closure")
	}
	n, err := res.RowsAffected()
	return n > 0, errs.Wrap(err, "till: settle closure")
}

// WakeReviews has the closures that wait for a person looked at now. after is
// longer from now than any attempt under way holds a closure.
func (s *Store) WakeReviews(ctx context.Context, now, after time.Time) error {
	_, err := s.db.Exec(ctx, `UPDATE customer_closures SET next_attempt_at = @now
		WHERE settled_at IS NULL AND review_since IS NOT NULL AND next_attempt_at > @after`, cask.Args{"now": now, "after": after})
	return errs.Wrap(err, "till: wake closures")
}

// OpenClosures returns the closures that are not settled, the oldest first.
func (s *Store) OpenClosures(ctx context.Context, limit int) ([]payments.Closure, error) {
	list, err := s.db.List[payments.Closure](ctx, `SELECT `+closureColumns+` FROM customer_closures WHERE settled_at IS NULL
		ORDER BY closed_at, app, customer LIMIT @limit`, cask.Args{"limit": limit})
	return list, errs.Wrap(err, "till: read closures")
}

// Reviews returns the closures that wait for a person, of an app or of all, the
// oldest first.
func (s *Store) Reviews(ctx context.Context, app string, limit int) ([]payments.Closure, error) {
	list, err := s.db.List[payments.Closure](ctx, `SELECT `+closureColumns+` FROM customer_closures
		WHERE settled_at IS NULL AND review_since IS NOT NULL AND (@app = '' OR app = @app)
		ORDER BY review_since, app, customer LIMIT @limit`, cask.Args{"app": app, "limit": limit})
	return list, errs.Wrap(err, "till: read closures")
}

// PaymentsToStop returns the payments of a customer that are not final, and
// those canceled since, which their provider may not have heard of.
func (s *Store) PaymentsToStop(ctx context.Context, app, customer string, since time.Time) ([]domain.Payment, error) {
	return s.payments(ctx, `SELECT `+paymentColumns+` FROM payments WHERE app = @app AND customer = @customer
		AND (status NOT IN ('succeeded', 'canceled') OR status = 'canceled' AND updated_at >= @since) ORDER BY created_at, id`,
		cask.Args{"app": app, "customer": customer, "since": since})
}

// HeldSpends returns the holds that an app's spends have on credit accounts
// whose ID starts with account. transfers is the ledger's table of
// transfers; code is that of a spend.
func (s *Store) HeldSpends(ctx context.Context, transfers, account, code string) ([]payments.HeldCredit, error) {
	list, err := s.db.List[payments.HeldCredit](ctx, `SELECT id, debit_account FROM `+transfers+` WHERE state = 'pending' AND expires_at IS NOT NULL
		AND hold AND code = @code AND starts_with(debit_account, @account) ORDER BY seq`, cask.Args{"code": code, "account": account})
	return list, errs.Wrap(err, "till: read held spends")
}
