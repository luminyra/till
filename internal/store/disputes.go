package store

import (
	"context"
	"time"

	"github.com/luminyra/cask"
	"github.com/luminyra/errs"
	"github.com/luminyra/till/internal/domain"
)

type disputeRow struct {
	ID        string     `db:"id"`
	App       string     `db:"app"`
	PaymentID string     `db:"payment_id"`
	Amount    int64      `db:"amount"`
	Currency  string     `db:"currency"`
	Reason    string     `db:"reason"`
	Status    string     `db:"status"`
	DueAt     *time.Time `db:"due_at"`
	CreatedAt time.Time  `db:"created_at"`
	CheckedAt time.Time  `db:"checked_at"`
}

const disputeColumns = `id, app, payment_id, amount, currency, reason, status, due_at, created_at, checked_at`

func (r disputeRow) dispute() domain.Dispute {
	return domain.Dispute{ID: r.ID, App: r.App, PaymentID: r.PaymentID, Amount: r.Amount, Currency: r.Currency, Reason: r.Reason,
		Status: r.Status, DueAt: deref(r.DueAt), CreatedAt: r.CreatedAt.UTC(), CheckedAt: r.CheckedAt.UTC()}
}

// SaveDispute records what Stripe says of a dispute, unless a later answer
// is recorded already.
func (s *Store) SaveDispute(ctx context.Context, d domain.Dispute) error {
	_, err := s.db.Exec(ctx, `INSERT INTO disputes (`+disputeColumns+`) VALUES (@id, @app, @payment, @amount, @currency,
		@reason, @status, @due_at, @created_at, @checked_at) ON CONFLICT (id) DO UPDATE SET amount = EXCLUDED.amount,
		reason = EXCLUDED.reason, status = EXCLUDED.status, due_at = EXCLUDED.due_at, checked_at = EXCLUDED.checked_at
		WHERE disputes.checked_at <= EXCLUDED.checked_at`,
		cask.Args{"id": d.ID, "app": d.App, "payment": d.PaymentID, "amount": d.Amount, "currency": d.Currency,
			"reason": d.Reason, "status": d.Status, "due_at": ptr(d.DueAt), "created_at": d.CreatedAt, "checked_at": d.CheckedAt})
	return errs.Wrap(err, "till: save dispute")
}

// DisputeChecked notes when Stripe was asked about a dispute.
func (s *Store) DisputeChecked(ctx context.Context, id string, at time.Time) error {
	_, err := s.db.Exec(ctx, `UPDATE disputes SET checked_at = GREATEST(checked_at, @at) WHERE id = @id`, cask.Args{"id": id, "at": at})
	return errs.Wrap(err, "till: note dispute checked")
}

// DisputeQuery selects disputes to list.
type DisputeQuery struct {
	// App and Payment narrow the list when set.
	App, Payment string
	// Open, when set, lists only the open disputes or only the decided.
	Open *bool
	Before
	Limit int
}

// Before continues a list, newest first, after the last item of the
// previous page.
type Before struct {
	Time time.Time
	ID   string
}

// ListDisputes lists disputes, newest first.
func (s *Store) ListDisputes(ctx context.Context, q DisputeQuery) ([]domain.Dispute, error) {
	var w where
	w.eq("app", q.App)
	w.eq("payment_id", q.Payment)
	if q.Open != nil {
		op := "NOT IN"
		if !*q.Open {
			op = "IN"
		}
		w.add(`status `+op+` ('won', 'lost', 'warning_closed', 'prevented')`, nil)
	}
	w.before(q.Before)
	return s.disputes(ctx, `SELECT `+disputeColumns+` FROM disputes`+w.sql()+` ORDER BY created_at DESC, id DESC`+w.limit(q.Limit), w.args)
}

// DisputesToCheck returns the open disputes that Stripe was last asked
// about before checkedBefore.
func (s *Store) DisputesToCheck(ctx context.Context, checkedBefore time.Time, limit int) ([]domain.Dispute, error) {
	return s.disputes(ctx, `SELECT `+disputeColumns+` FROM disputes
		WHERE status NOT IN ('won', 'lost', 'warning_closed', 'prevented') AND checked_at < @checked
		ORDER BY checked_at LIMIT @limit`, cask.Args{"checked": checkedBefore, "limit": limit})
}

func (s *Store) disputes(ctx context.Context, query string, args cask.Args) ([]domain.Dispute, error) {
	rows, err := s.db.List[disputeRow](ctx, query, args)
	if err != nil {
		return nil, errs.Wrap(err, "till: list disputes")
	}
	out := make([]domain.Dispute, len(rows))
	for i, r := range rows {
		out[i] = r.dispute()
	}
	return out, nil
}
