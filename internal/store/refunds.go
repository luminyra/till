package store

import (
	"context"
	"errors"
	"time"

	"github.com/luminyra/cask"
	"github.com/luminyra/errs"
	"github.com/luminyra/till/internal/domain"
)

type refundRow struct {
	ID             string     `db:"id"`
	App            string     `db:"app"`
	PaymentID      string     `db:"payment_id"`
	Amount         int64      `db:"amount"`
	Currency       string     `db:"currency"`
	Status         string     `db:"status"`
	Reason         string     `db:"reason"`
	FailureReason  string     `db:"failure_reason"`
	StripeRefund   string     `db:"stripe_refund"`
	ProviderRefund string     `db:"provider_refund"`
	IdempotencyKey string     `db:"idempotency_key"`
	External       bool       `db:"external"`
	CreatedAt      time.Time  `db:"created_at"`
	UpdatedAt      time.Time  `db:"updated_at"`
	CheckedAt      *time.Time `db:"checked_at"`
	Credit         int64      `db:"credit"`
}

const refundColumns = `id, app, payment_id, amount, currency, status, reason, failure_reason, stripe_refund,
	idempotency_key, external, created_at, updated_at, checked_at, provider_refund, credit`

func (r refundRow) refund() domain.Refund {
	return domain.Refund{
		ID: r.ID, App: r.App, PaymentID: r.PaymentID, Amount: r.Amount, Currency: r.Currency,
		Status: domain.RefundStatus(r.Status), Reason: r.Reason, FailureReason: r.FailureReason,
		StripeRefund: r.StripeRefund, ProviderRefund: r.ProviderRefund, IdempotencyKey: r.IdempotencyKey, External: r.External,
		CreatedAt: r.CreatedAt.UTC(), UpdatedAt: r.UpdatedAt.UTC(), CheckedAt: deref(r.CheckedAt), Credit: r.Credit,
	}
}

func refundArgs(r domain.Refund) cask.Args {
	return cask.Args{
		"id": r.ID, "app": r.App, "payment_id": r.PaymentID, "amount": r.Amount, "currency": r.Currency,
		"status": string(r.Status), "reason": r.Reason, "failure_reason": r.FailureReason,
		"stripe_refund": r.StripeRefund, "idempotency_key": r.IdempotencyKey, "external": r.External,
		"created_at": r.CreatedAt, "updated_at": r.UpdatedAt, "checked_at": ptr(r.CheckedAt),
		"provider_refund": r.ProviderRefund, "credit": r.Credit,
	}
}

// InsertRefund records a new refund. One of the app under the same
// idempotency key fails with cask.ErrConflict.
func (s *Store) InsertRefund(ctx context.Context, r domain.Refund) error {
	_, err := s.db.Exec(ctx, `INSERT INTO refunds (`+refundColumns+`) VALUES (@id, @app, @payment_id, @amount,
		@currency, @status, @reason, @failure_reason, @stripe_refund, @idempotency_key, @external, @created_at,
		@updated_at, @checked_at, @provider_refund, @credit)`, refundArgs(r))
	return err
}

// UpdateRefund writes a refund's changes.
func (s *Store) UpdateRefund(ctx context.Context, r domain.Refund) error {
	_, err := s.db.Exec(ctx, `UPDATE refunds SET status = @status, failure_reason = @failure_reason,
		stripe_refund = @stripe_refund, provider_refund = @provider_refund, updated_at = @updated_at,
		checked_at = @checked_at, credit = @credit WHERE id = @id`, refundArgs(r))
	return err
}

func (s *Store) oneRefund(ctx context.Context, where string, args cask.Args, lock bool) (domain.Refund, error) {
	query := `SELECT ` + refundColumns + ` FROM refunds WHERE ` + where
	if lock {
		query += ` FOR UPDATE`
	}
	row, err := s.db.Get[refundRow](ctx, query, args)
	if errors.Is(err, cask.ErrNotFound) {
		return domain.Refund{}, domain.Fail(domain.ErrNotFound, "", "refund where %s %v", where, args)
	}
	if err != nil {
		return domain.Refund{}, errs.Wrap(err, "till: read refund")
	}
	return row.refund(), nil
}

// Refund reads a refund.
func (s *Store) Refund(ctx context.Context, id string, lock bool) (domain.Refund, error) {
	return s.oneRefund(ctx, "id = @id", cask.Args{"id": id}, lock)
}

// RefundByKey reads the refund of an app's idempotency key.
func (s *Store) RefundByKey(ctx context.Context, app, key string) (domain.Refund, error) {
	return s.oneRefund(ctx, "app = @app AND idempotency_key = @key", cask.Args{"app": app, "key": key}, false)
}

// RefundByStripe reads the refund of a Stripe refund.
func (s *Store) RefundByStripe(ctx context.Context, stripeID string, lock bool) (domain.Refund, error) {
	return s.oneRefund(ctx, "stripe_refund = @re", cask.Args{"re": stripeID}, lock)
}

func (s *Store) refunds(ctx context.Context, query string, args cask.Args) ([]domain.Refund, error) {
	rows, err := s.db.List[refundRow](ctx, query, args)
	if err != nil {
		return nil, errs.Wrap(err, "till: list refunds")
	}
	out := make([]domain.Refund, len(rows))
	for i, r := range rows {
		out[i] = r.refund()
	}
	return out, nil
}

// Refunds lists a payment's refunds, oldest first.
func (s *Store) Refunds(ctx context.Context, paymentID string) ([]domain.Refund, error) {
	return s.refunds(ctx, `SELECT `+refundColumns+` FROM refunds WHERE payment_id = @p ORDER BY created_at, id`, cask.Args{"p": paymentID})
}

// PendingRefund is a refund with the provider of its payment.
type PendingRefund struct {
	domain.Refund
	Provider domain.Provider
}

// RefundsToCheck returns pending refunds whose last look at their provider is
// older than checkedBefore, oldest look first.
func (s *Store) RefundsToCheck(ctx context.Context, checkedBefore time.Time, limit int) ([]PendingRefund, error) {
	rows, err := s.db.List[struct {
		refundRow
		Provider domain.Provider `db:"provider"`
	}](ctx, `SELECT `+refundColumns+`, (SELECT provider FROM payments p WHERE p.id = refunds.payment_id) AS provider
		FROM refunds WHERE status = 'pending'
		AND COALESCE(checked_at, created_at) < @checked ORDER BY COALESCE(checked_at, created_at) LIMIT @limit`,
		cask.Args{"checked": checkedBefore, "limit": limit})
	if err != nil {
		return nil, errs.Wrap(err, "till: list refunds")
	}
	out := make([]PendingRefund, len(rows))
	for i, r := range rows {
		out[i] = PendingRefund{Refund: r.refund(), Provider: r.Provider}
	}
	return out, nil
}

// RecordEvent notes a provider's event, or notification, as received and
// reports whether it was handled already. A Stripe event's ID is Stripe's,
// evt_; another provider's is prefixed with the provider, as alipay:.
func (s *Store) RecordEvent(ctx context.Context, id, typ string, now time.Time) (handled bool, err error) {
	if _, err := s.db.Exec(ctx, `INSERT INTO provider_events (id, type, received_at) VALUES (@id, @type, @now)
		ON CONFLICT (id) DO NOTHING`, cask.Args{"id": id, "type": typ, "now": now}); err != nil {
		return false, errs.Wrap(err, "till: record provider event")
	}
	done, err := s.db.Get[bool](ctx, `SELECT handled_at IS NOT NULL FROM provider_events WHERE id = @id`, cask.Args{"id": id})
	return done, errs.Wrap(err, "till: read provider event")
}

// EventHandled notes that a provider's event was handled.
func (s *Store) EventHandled(ctx context.Context, id string, now time.Time) error {
	_, err := s.db.Exec(ctx, `UPDATE provider_events SET handled_at = @now WHERE id = @id`, cask.Args{"id": id, "now": now})
	return errs.Wrap(err, "till: mark provider event")
}

// PruneEvents deletes the providers' events received before before.
func (s *Store) PruneEvents(ctx context.Context, before time.Time) (int64, error) {
	res, err := s.db.Exec(ctx, `DELETE FROM provider_events WHERE received_at < @before`, cask.Args{"before": before})
	if err != nil {
		return 0, errs.Wrap(err, "till: prune provider events")
	}
	return res.RowsAffected()
}

// Reconciliation is the outcome of reconciling one day of the Stripe
// balance with the ledger.
type Reconciliation struct {
	Day          time.Time
	Status       string
	Transactions int
	Matched      int
	Posted       int
	Problems     []Problem
	RanAt        time.Time
}

// Problem is something reconciliation could not match.
type Problem struct {
	Kind    string `json:"kind"`
	Object  string `json:"object"`
	Detail  string `json:"detail"`
	Payment string `json:"payment,omitempty"`
}

type reconciliationRow struct {
	Day          time.Time            `db:"day"`
	Status       string               `db:"status"`
	Transactions int                  `db:"transactions"`
	Matched      int                  `db:"matched"`
	Posted       int                  `db:"posted"`
	Problems     cask.JSON[[]Problem] `db:"problems"`
	RanAt        time.Time            `db:"ran_at"`
}

// SaveReconciliation records the outcome of a day, replacing an earlier one.
func (s *Store) SaveReconciliation(ctx context.Context, r Reconciliation) error {
	if r.Problems == nil {
		r.Problems = []Problem{}
	}
	_, err := s.db.Exec(ctx, `INSERT INTO reconciliations (day, status, transactions, matched, posted, problems, ran_at)
		VALUES (@day, @status, @transactions, @matched, @posted, @problems, @ran_at)
		ON CONFLICT (day) DO UPDATE SET status = EXCLUDED.status, transactions = EXCLUDED.transactions,
		matched = EXCLUDED.matched, posted = EXCLUDED.posted, problems = EXCLUDED.problems, ran_at = EXCLUDED.ran_at`,
		cask.Args{"day": r.Day, "status": r.Status, "transactions": r.Transactions, "matched": r.Matched,
			"posted": r.Posted, "problems": cask.JSON[[]Problem]{V: r.Problems}, "ran_at": r.RanAt})
	return errs.Wrap(err, "till: save reconciliation")
}

// Reconciliations lists the latest outcomes, newest day first.
func (s *Store) Reconciliations(ctx context.Context, limit int) ([]Reconciliation, error) {
	rows, err := s.db.List[reconciliationRow](ctx, `SELECT day, status, transactions, matched, posted, problems, ran_at
		FROM reconciliations ORDER BY day DESC LIMIT @limit`, cask.Args{"limit": limit})
	if err != nil {
		return nil, errs.Wrap(err, "till: list reconciliations")
	}
	out := make([]Reconciliation, len(rows))
	for i, r := range rows {
		out[i] = Reconciliation{Day: r.Day.UTC(), Status: r.Status, Transactions: r.Transactions, Matched: r.Matched,
			Posted: r.Posted, Problems: r.Problems.V, RanAt: r.RanAt.UTC()}
	}
	return out, nil
}
