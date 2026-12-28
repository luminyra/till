package payments

import (
	"context"
	"errors"

	"github.com/luminyra/till/internal/application/payments/appstore"
	"github.com/luminyra/till/internal/domain"
)

// SubmitAppStoreTransaction takes the signed transaction of a purchase that
// a customer made in the app: it checks that Apple signed it for the app and
// that it is the customer's, then records it as Apple's API has it. A
// transaction handed in again returns what it bought.
type SubmitAppStoreTransaction struct {
	Caller
	Customer string
	// Signed is the JWS that StoreKit gave the app.
	Signed string
}

type submitAppStoreTransaction struct{ s *Service }

func (h submitAppStoreTransaction) Handle(ctx context.Context, in SubmitAppStoreTransaction) (AppStoreResult, error) {
	s, app := h.s, in.App
	a, err := s.appStoreApp(ctx, app)
	if err != nil {
		return AppStoreResult{}, err
	}
	customer, err := in.customer(in.Customer)
	if err != nil {
		return AppStoreResult{}, err
	}
	t, err := s.use(ctx).AppStore.VerifyTransaction(ctx, a.BundleID, in.Signed)
	if err != nil {
		return AppStoreResult{}, appStoreFailure("submitted transaction", err)
	}
	if err := takes(t); err != nil {
		return AppStoreResult{}, err
	}
	// The transaction names its customer: whoever hands it in gets nothing
	// that is another's, not even whose it is.
	notTheirs := domain.Fail(domain.ErrForbidden, "The purchase was made for another account.", "transaction %s of another customer than %s", t.ID, customer)
	owner, err := s.appStoreOwner(ctx, app, t)
	switch {
	case err != nil:
		return AppStoreResult{}, err
	case owner == "" && t.Type == appstore.AutoRenewable:
		// Renewed or resumed at Apple's: it is whose the subscription is.
		sub, err := s.store.SubscriptionByAppStore(ctx, t.OriginalID, false)
		if errors.Is(err, domain.ErrNotFound) {
			return AppStoreResult{}, unowned(t)
		}
		if err != nil {
			return AppStoreResult{}, err
		}
		if sub.App != app || sub.Customer != customer {
			return AppStoreResult{}, notTheirs
		}
	case owner == "":
		return AppStoreResult{}, unowned(t)
	case owner != customer:
		return AppStoreResult{}, notTheirs
	}
	if t.Type == appstore.AutoRenewable {
		sub, err := s.syncAppStoreSubscription(ctx, app, t.OriginalID, nil)
		if err != nil {
			return AppStoreResult{}, err
		}
		if sub.Customer != customer {
			// The same Apple Account subscribed for another customer since.
			return AppStoreResult{}, notTheirs
		}
		return AppStoreResult{Subscription: &sub}, nil
	}
	p, err := s.syncPurchase(ctx, app, t.ID, nil)
	if err != nil {
		return AppStoreResult{}, err
	}
	if p.App != app || p.Customer != customer {
		return AppStoreResult{}, notTheirs
	}
	return AppStoreResult{Payment: &p}, nil
}
