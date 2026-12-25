package service

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/provider"
	"github.com/luminyra/till/internal/store"
	"github.com/luminyra/till/internal/stripe"
)

// refusedLate is how long a provider refuses till's key before the log has it as
// an error, rather than a warning.
const refusedLate = time.Hour

// keyRefused reports whether a provider refused till's key, not the request.
func keyRefused(err error) bool {
	if e, ok := errors.AsType[*stripe.Error](err); ok {
		return e.KeyRefused()
	}
	return provider.KeyRefused(err)
}

// heard notes when err is that a provider refused till's key, for operators to
// see it, and reports whether it is.
func (s *Service) heard(ctx context.Context, p domain.Provider, err error) bool {
	if !keyRefused(err) {
		return false
	}
	now := s.now()
	if err := s.store.KeyRefused(ctx, p, s.use(ctx).Versions[p], now, s.refusalsSince(now)); err != nil {
		s.log.WarnContext(ctx, "a refused key is not noted", slog.String("provider", string(p)), slog.Any("error", err))
	}
	return true
}

// refusalsSince is from when on a refusal counts as one of now. What waits is
// asked for again every PollAfter, so that one that is older is over.
func (s *Service) refusalsSince(now time.Time) time.Time { return now.Add(-2 * s.cfg.PollAfter) }

// Refusals lists the providers that refuse the key till has now, with what waits
// for another.
func (s *Service) Refusals(ctx context.Context) ([]store.Refusal, error) {
	return s.store.Refusals(ctx, s.refusalsSince(s.now()))
}

// reportRefusals logs the providers that refuse till's key: as errors once they
// have for refusedLate.
func (s *Service) reportRefusals(ctx context.Context) error {
	list, err := s.Refusals(ctx)
	for _, r := range list {
		level := slog.LevelWarn
		if s.now().Sub(r.Since) >= refusedLate {
			level = slog.LevelError
		}
		s.log.Log(ctx, level, "a provider refuses till's key; what waits goes on once the console has another", slog.String("provider", string(r.Provider)),
			slog.Time("since", r.Since), slog.Int64("payments", r.Payments), slog.Int64("refunds", r.Refunds), slog.Int64("subscriptions", r.Subscriptions))
	}
	return err
}
