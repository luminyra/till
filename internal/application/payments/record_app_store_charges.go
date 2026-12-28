package payments

import "context"

// RecordAppStoreCharges records transactions that charged periods of a
// subscription, such as renewals that no notification told of, and what
// Apple gave back of those recorded before. It reports whether any was new.
type RecordAppStoreCharges struct {
	Subscription string
	// Original is its original transaction.
	Original string
	Charges  []AppStoreCharge
}

type recordAppStoreCharges struct{ s *Service }

func (h recordAppStoreCharges) Handle(ctx context.Context, in RecordAppStoreCharges) (bool, error) {
	s := h.s
	// As ApplyAppStoreSubscription locks: first the original transaction.
	if err := s.store.LockAppStore(ctx, in.Original); err != nil {
		return false, err
	}
	sub, err := s.store.Subscription(ctx, in.Subscription, true)
	if err != nil {
		return false, err
	}
	anything := false
	for _, c := range in.Charges {
		_, changed, err := s.chargeLocked(ctx, &sub, c)
		if err != nil {
			return false, err
		}
		anything = anything || changed
	}
	if !anything {
		return false, nil
	}
	return true, s.store.SaveSubscription(ctx, &sub)
}
