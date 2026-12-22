package store

import (
	"context"
	"time"

	"github.com/luminyra/cask"
	"github.com/luminyra/errs"
	"github.com/luminyra/till/internal/domain"
)

type billEntryRow struct {
	Day time.Time `db:"day"`
	Fee int64     `db:"fee"`
}

// RecordBillEntry notes that the provider's bill of day has object, a
// payment's or refund's ID, with fee. One noted before stays as it is: the
// day and fee returned are the first's, and first is false.
func (s *Store) RecordBillEntry(ctx context.Context, provider domain.Provider, object, payment string, day time.Time, fee int64) (time.Time, int64, bool, error) {
	args := cask.Args{"provider": string(provider), "object": object, "payment": payment, "day": day, "fee": fee}
	res, err := s.db.Exec(ctx, `INSERT INTO bill_entries (provider, object, payment_id, day, fee)
		VALUES (@provider, @object, @payment, @day, @fee) ON CONFLICT (provider, object) DO NOTHING`, args)
	if err != nil {
		return time.Time{}, 0, false, errs.Wrap(err, "till: record bill entry")
	}
	n, err := res.RowsAffected()
	if err != nil {
		return time.Time{}, 0, false, err
	}
	row, err := s.db.Get[billEntryRow](ctx, `SELECT day, fee FROM bill_entries WHERE provider = @provider AND object = @object`, args)
	return row.Day.UTC(), row.Fee, n == 1, errs.Wrap(err, "till: read bill entry")
}

// Unbilled is a payment, or a refund of it, that no bill has.
type Unbilled struct {
	Object  string `db:"object"`
	Payment string `db:"payment"`
}

// Unbilled returns the provider's payments and refunds that succeeded in
// [from, to) and that no bill read so far has.
func (s *Store) Unbilled(ctx context.Context, provider domain.Provider, from, to time.Time) ([]Unbilled, error) {
	rows, err := s.db.List[Unbilled](ctx, `SELECT p.id AS object, p.id AS payment FROM payments p
		WHERE p.provider = @provider AND p.succeeded_at >= @from AND p.succeeded_at < @to
		AND NOT EXISTS (SELECT 1 FROM bill_entries b WHERE b.provider = p.provider AND b.object = p.id)
		UNION ALL
		SELECT r.id, p.id FROM refunds r JOIN payments p ON p.id = r.payment_id
		WHERE p.provider = @provider AND r.status = 'succeeded' AND r.updated_at >= @from AND r.updated_at < @to
		AND NOT EXISTS (SELECT 1 FROM bill_entries b WHERE b.provider = p.provider AND b.object = r.id)
		ORDER BY object`, cask.Args{"provider": string(provider), "from": from, "to": to})
	return rows, errs.Wrap(err, "till: list unbilled payments")
}

// UnbilledExternalRefund returns the ID of a refund of a payment that was
// made in the provider's console, did not fail, is of amount and is in no bill; empty when
// there is none.
func (s *Store) UnbilledExternalRefund(ctx context.Context, payment string, amount int64) (string, error) {
	ids, err := s.db.List[string](ctx, `SELECT r.id FROM refunds r WHERE r.payment_id = @p AND r.external AND r.amount = @amount
		AND r.status <> 'failed' AND NOT EXISTS (SELECT 1 FROM bill_entries b WHERE b.payment_id = r.payment_id AND b.object = r.id)
		ORDER BY r.created_at LIMIT 1`, cask.Args{"p": payment, "amount": amount})
	if err != nil || len(ids) == 0 {
		return "", errs.Wrap(err, "till: find external refund")
	}
	return ids[0], nil
}

// DaysToRepeat returns the days in [from, to), the oldest first, that were
// reconciled with a problem of one of kinds, or that were left out since the
// first day that was reconciled.
func (s *Store) DaysToRepeat(ctx context.Context, from, to time.Time, kinds ...string) ([]time.Time, error) {
	days, err := s.db.List[time.Time](ctx, `SELECT day FROM (
			SELECT CAST(generate_series(GREATEST(CAST(@from AS DATE), MIN(day)), CAST(@to AS DATE) - 1, INTERVAL '1 day') AS DATE) AS day
			FROM reconciliations HAVING COUNT(*) > 0) AS days LEFT JOIN reconciliations r USING (day)
		WHERE r.day IS NULL OR EXISTS (
			SELECT 1 FROM jsonb_array_elements(r.problems) AS e WHERE e->>'kind' IN (@kinds)) ORDER BY day`,
		cask.Args{"from": from.Format(time.DateOnly), "to": to.Format(time.DateOnly), "kinds": kinds})
	if err != nil {
		return nil, errs.Wrap(err, "till: list days to reconcile again")
	}
	for i := range days {
		days[i] = days[i].UTC()
	}
	return days, nil
}
