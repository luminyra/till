package payments

import (
	"context"
	"errors"
	"github.com/luminyra/till/event"
	"github.com/luminyra/till/internal/domain"
	"time"
)

// ApplyAppStoreSubscription brings the subscription of an original
// transaction up to what the App Store says of it, with the transaction that
// charged its current period. It makes the subscription when the customer
// subscribed, or subscribed again after it ended. A customer may have one
// that has not ended, with any provider: another fails with
// ErrSubscriptionExists.
type ApplyAppStoreSubscription struct {
	App string
	// Customer is whom the latest transaction's token names; empty without
	// one, as the subscription is then still whose it was.
	Customer string
	State    domain.AppStoreState
	Charge   AppStoreCharge
}

// AppStoreApplied is what became of a state.
type AppStoreApplied struct {
	Subscription domain.Subscription
	// Moved is set when the subscription has just ended for one customer,
	// because the Apple Account subscribed for another: apply it again.
	Moved bool
}

type applyAppStoreSubscription struct{ s *Service }

func (h applyAppStoreSubscription) Handle(ctx context.Context, in ApplyAppStoreSubscription) (AppStoreApplied, error) {
	s, st := h.s, in.State
	if err := s.useAccount(ctx, domain.AppStore); err != nil {
		return AppStoreApplied{}, err
	}
	if err := s.store.LockAppStore(ctx, st.Original); err != nil {
		return AppStoreApplied{}, err
	}
	sub, err := s.store.SubscriptionByAppStore(ctx, st.Original, true)
	known := err == nil
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return AppStoreApplied{}, err
	}
	customer := in.Customer
	if customer == "" && known {
		customer = sub.Customer
	}
	newer := !known || st.SignedAt.After(sub.AppStoreSignedAt)
	switch {
	case customer == "":
		return AppStoreApplied{}, unowned(in.Charge.Transaction)
	case known && !newer && (sub.Status.Final() || sub.Customer != customer):
		// Read before what is recorded: nothing begins from it.
		return AppStoreApplied{Subscription: sub}, nil
	case known && sub.Customer != customer && !sub.Status.Final():
		sub.End(domain.SubCanceled, s.now())
		s.pushSubscription(ctx, sub)
		// Only the run ends here: for the next one the state must still be
		// news, and Apple signs by the millisecond.
		sub.AppStoreSignedAt = st.SignedAt.Add(-time.Millisecond)
		return AppStoreApplied{Subscription: sub, Moved: true}, s.store.SaveSubscription(ctx, &sub)
	case known && sub.Customer == customer && (!sub.Status.Final() || st.Status.Final()):
		// The run that till knows, or one that ended before till saw it.
	default:
		if sub, err = h.begin(ctx, customer, in); err != nil {
			return AppStoreApplied{}, err
		}
	}
	if st.Plan == "" {
		st.Plan = sub.Plan
	}
	renewed := sub.Version() > 0 && renews(sub)
	changed := sub.ApplyAppStore(st, s.now())
	if err := s.store.SaveSubscription(ctx, &sub); err != nil {
		return AppStoreApplied{}, err
	}
	inv, charged, err := s.chargeLocked(ctx, &sub, in.Charge)
	if err != nil {
		return AppStoreApplied{}, err
	}
	if charged && inv.SubscriptionID == sub.ID() {
		sub.LatestInvoice = inv.ID
	}
	if changed || charged {
		s.pushSubscription(ctx, sub)
	}
	if renews(sub) && (charged || !renewed) {
		// Only the customer can keep Apple from charging them again.
		closed, err := s.store.CustomerClosed(ctx, sub.App, sub.Customer)
		if err != nil {
			return AppStoreApplied{}, err
		}
		if closed {
			sub.Tell(event.SubscriptionCancellationNeeded, s.now())
		}
	}
	return AppStoreApplied{Subscription: sub}, s.store.SaveSubscription(ctx, &sub)
}

// begin returns a new subscription for the customer, who may not have
// another that has not ended.
func (h applyAppStoreSubscription) begin(ctx context.Context, customer string, in ApplyAppStoreSubscription) (domain.Subscription, error) {
	s := h.s
	if in.State.Plan == "" {
		return domain.Subscription{}, domain.Fail(domain.ErrNotFound, "No plan of the app sells the product.", "product %s of %s", in.Charge.Transaction.ProductID, in.App)
	}
	if !in.State.Status.Final() {
		if err := s.oneSubscription(ctx, in.App, customer, "", false); err != nil {
			return domain.Subscription{}, err
		}
	}
	return domain.NewAppStoreSubscription(in.App, customer, in.State, s.now()), nil
}

// oneSubscription fails when a customer of an app may not start another
// subscription, in the transaction of ctx that starts it: whoever starts one
// for the same customer meanwhile waits. Beside a subscription of the App
// Store there is no other; and an app that sells subscriptions in the App
// Store has one for each customer, with any provider. key is the idempotency
// key of the one to start: one under it already is a conflict. alone is set for
// one that is prepaid, beside which there is no other either.
func (s *Service) oneSubscription(ctx context.Context, app, customer, key string, alone bool) error {
	if err := s.store.LockSubscriber(ctx, app, customer); err != nil {
		return err
	}
	open, err := s.store.OpenSubscriptions(ctx, app, customer)
	if err != nil {
		return err
	}
	a := s.use(ctx).Apps[app].AppStore
	one := key == "" || alone || a != nil && a.Group != ""
	for _, sub := range open {
		if key != "" && sub.IdempotencyKey == key {
			return ErrDuplicate
		}
		one = one || sub.Provider == domain.AppStore || sub.Prepaid()
	}
	if !one || len(open) == 0 {
		return nil
	}
	sub, where := open[0], "It has to end first."
	if sub.Provider == domain.AppStore {
		where = "Apple bills it: the customer cancels it at " + domain.AppStoreManageURL + "."
	}
	return domain.Fail(domain.ErrSubscriptionExists, "The customer has the subscription "+sub.ID()+" already. "+where,
		"customer of %s has %s, %s of %s", app, sub.ID(), sub.Status, sub.Provider)
}
