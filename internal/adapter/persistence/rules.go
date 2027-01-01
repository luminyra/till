package persistence

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/luminyra/cask"
	"github.com/luminyra/errs"
	"github.com/luminyra/till/internal/application/settings"
)

type rulesRow struct {
	Currencies    *string   `db:"currencies"`
	Known         string    `db:"known"`
	ReconcileAt   *string   `db:"reconcile_at"`
	ReconcileDays *int      `db:"reconcile_days"`
	Revision      int64     `db:"revision"`
	UpdatedAt     time.Time `db:"updated_at"`
	UpdatedBy     string    `db:"updated_by"`
}

func commas(s string) []string {
	if s == "" {
		return []string{}
	}
	return strings.Split(s, ",")
}

// rules returns what operators set for the till as a whole, none before they did.
func (s *Store) rules(ctx context.Context) (settings.Rules, error) {
	r, err := s.db.Get[rulesRow](ctx, `SELECT currencies, known, reconcile_at, reconcile_days, revision, updated_at, updated_by FROM payment_rules`)
	if errors.Is(err, cask.ErrNotFound) {
		return settings.Rules{}, nil
	}
	if err != nil {
		return settings.Rules{}, err
	}
	out := settings.Rules{ReconcileAt: r.ReconcileAt, ReconcileDays: r.ReconcileDays, Known: commas(r.Known),
		Revision: r.Revision, UpdateTime: r.UpdatedAt.UTC(), UpdatedBy: r.UpdatedBy}
	if r.Currencies != nil {
		list := commas(*r.Currencies)
		out.Currencies = &list
	}
	return out, nil
}

// SaveRules stores what operators set for the till as a whole.
func (s *Store) SaveRules(ctx context.Context, r settings.Rules) error {
	var currencies *string
	if r.Currencies != nil {
		list := strings.Join(*r.Currencies, ",")
		currencies = &list
	}
	_, err := s.db.Exec(ctx, `INSERT INTO payment_rules (currencies, known, reconcile_at, reconcile_days, revision, updated_at, updated_by)
		VALUES (@currencies, @known, @at, @days, @revision, @updated, @by)
		ON CONFLICT (id) DO UPDATE SET currencies = EXCLUDED.currencies, known = EXCLUDED.known, reconcile_at = EXCLUDED.reconcile_at,
			reconcile_days = EXCLUDED.reconcile_days, revision = EXCLUDED.revision, updated_at = EXCLUDED.updated_at, updated_by = EXCLUDED.updated_by`,
		cask.Args{"currencies": currencies, "known": strings.Join(r.Known, ","), "at": r.ReconcileAt, "days": r.ReconcileDays,
			"revision": r.Revision, "updated": r.UpdateTime, "by": r.UpdatedBy})
	return errs.Wrap(err, "till: save rules")
}

// TakeReconcile takes on the daily reconciliation of a date, when it is due, and
// reports whether the caller is the one who has to run it: each date has one,
// whichever replica asks. Without a record, first is noted as the last date.
func (s *Store) TakeReconcile(ctx context.Context, day, first time.Time, due bool) (bool, error) {
	if _, err := s.db.Exec(ctx, `INSERT INTO reconcile_schedule (taken) VALUES (CAST(@first AS DATE)) ON CONFLICT (id) DO NOTHING`,
		cask.Args{"first": first.Format(time.DateOnly)}); err != nil {
		return false, errs.Wrap(err, "till: note the daily reconciliation")
	}
	if !due {
		return false, nil
	}
	// The row's lock lets one replica at a time look, and the next finds the date.
	res, err := s.db.Exec(ctx, `UPDATE reconcile_schedule SET taken = CAST(@day AS DATE) WHERE taken < CAST(@day AS DATE)`,
		cask.Args{"day": day.Format(time.DateOnly)})
	if err != nil {
		return false, errs.Wrap(err, "till: take the daily reconciliation")
	}
	n, err := res.RowsAffected()
	return n == 1, errs.Wrap(err, "till: take the daily reconciliation")
}

// ReconcileTaken returns the last date whose daily reconciliation was taken on,
// zero without a record.
func (s *Store) ReconcileTaken(ctx context.Context) (time.Time, error) {
	day, err := s.db.Get[time.Time](ctx, `SELECT taken FROM reconcile_schedule`)
	if errors.Is(err, cask.ErrNotFound) {
		return time.Time{}, nil
	}
	return day.UTC(), errs.Wrap(err, "till: read the daily reconciliation")
}
