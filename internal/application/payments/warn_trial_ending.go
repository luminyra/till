package payments

import (
	"context"

	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/writ"
)

// WarnTrialEnding tells the app that a subscription's trial ends soon, as
// Stripe warns. It changes nothing of the subscription.
type WarnTrialEnding struct{ Subscription domain.Subscription }

type warnTrialEnding struct{ s *Service }

func (h warnTrialEnding) Handle(ctx context.Context, in WarnTrialEnding) (struct{}, error) {
	writ.Raise(ctx, in.Subscription.TrialEnding(h.s.now()))
	return struct{}{}, nil
}
