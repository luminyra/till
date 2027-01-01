package payments

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/luminyra/till/internal/domain"
)

// ReconcileDaily runs the daily reconciliation when it is due: once for each
// date in UTC, by whichever replica comes first, at the time of day that the rules
// have at that moment. Call it every minute.
//
// The store keeps the last date that was taken on, not the next time. So a time
// that is moved ahead on a day that had its run is for the day after, one that is
// moved back past now has the run of a day that had none start at once, and a till
// that was down at the time catches up. A run that fails is not repeated that day;
// the next takes the days that it left out.
func (s *Service) ReconcileDaily(ctx context.Context) error {
	now := s.now()
	rules := s.use(ctx).Rules
	at, ok := rules.ReconcileTime(now)
	if !ok {
		return nil // the settings are not read yet.
	}
	today, due := domain.Date(now), !now.Before(at)
	// A till without a record starts with the next time that comes, as when the
	// time for today passed before it started.
	first := today
	if !due {
		first = today.AddDate(0, 0, -1)
	}
	taken, err := s.store.TakeReconcile(ctx, today, first, due)
	if err != nil || !taken {
		return err
	}
	// Days left out or whose bills were late or refused, then the latest, from
	// the oldest on, as a later bill settles an earlier.
	days, err := s.LateDays(ctx, today.AddDate(0, 0, -rules.ReconcileDays))
	failures := []error{err}
	for d := rules.ReconcileDays; d >= 1; d-- {
		days = append(days, today.AddDate(0, 0, -d))
	}
	for _, day := range days {
		r, err := s.Reconcile(ctx, day)
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", day.Format(time.DateOnly), err))
			continue
		}
		level := slog.LevelInfo
		if r.Status != ReconciledOK {
			level = slog.LevelWarn
		}
		s.log.Log(ctx, level, "reconciled", slog.String("day", day.Format(time.DateOnly)),
			slog.String("status", r.Status), slog.Int("transactions", r.Transactions), slog.Int("problems", len(r.Problems)))
	}
	return errors.Join(failures...)
}

// NextReconcile returns when the daily reconciliation runs next. It is in the
// past when it is about to.
func (s *Service) NextReconcile(ctx context.Context) (time.Time, error) {
	now := s.now()
	rules := s.use(ctx).Rules
	at, ok := rules.ReconcileTime(now)
	if !ok {
		return time.Time{}, nil
	}
	taken, err := s.store.ReconcileTaken(ctx)
	if err != nil {
		return time.Time{}, err
	}
	if !taken.Before(domain.Date(now)) || taken.IsZero() && !now.Before(at) {
		at = at.AddDate(0, 0, 1)
	}
	return at, nil
}
