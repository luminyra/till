package service

import (
	"context"
	"log/slog"
	"time"

	"github.com/luminyra/till/event"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/store"
)

// CloseCustomer closes a customer of an app, whom ward deleted: from its
// commit on nothing is sold to them, and what could still charge them is
// ended at the providers, by SettleClosures. The app is told of each
// subscription that only the customer can cancel. Closing them again changes
// nothing.
type CloseCustomer struct {
	App, Customer string
	// DeletedAt is when ward deleted them.
	DeletedAt time.Time
}

type closeCustomer struct{ s *Service }

// Handle reports whether the customer was not closed before.
func (h closeCustomer) Handle(ctx context.Context, in CloseCustomer) (bool, error) {
	s, now := h.s, h.s.now()
	if err := s.store.LockSubscriber(ctx, in.App, in.Customer); err != nil {
		return false, err
	}
	news, err := s.store.CloseCustomer(ctx, in.App, in.Customer, in.DeletedAt, now)
	if err != nil || !news {
		return false, err
	}
	open, err := s.store.OpenSubscriptions(ctx, in.App, in.Customer)
	if err != nil {
		return false, err
	}
	for _, o := range open {
		if o.Provider != domain.AppStore {
			continue
		}
		sub, err := s.store.Subscription(ctx, o.ID(), true)
		if err != nil {
			return false, err
		}
		if !renews(sub) {
			continue
		}
		sub.Tell(event.SubscriptionCancellationNeeded, now)
		if err := s.store.SaveSubscription(ctx, &sub); err != nil {
			return false, err
		}
	}
	s.db.AfterCommit(ctx, func(context.Context) { s.wakeClosures() })
	return true, nil
}

// renews reports whether a subscription is charged again when its period
// ends.
func renews(sub domain.Subscription) bool { return !sub.Status.Final() && !sub.CancelAtPeriodEnd }

// CustomerDeleted closes a customer whom ward deleted, a user or a machine
// of an app. One of an app that till does not serve, or whose ID no customer
// can have, changes nothing.
func (s *Service) CustomerDeleted(ctx context.Context, app, customer string, at time.Time) error {
	ctx = s.pin(ctx)
	if _, ok := s.use(ctx).Apps[app]; !ok || !domain.ValidKey(customer) {
		return nil
	}
	_, err := s.cmd.closeCustomer.Handle(ctx, CloseCustomer{App: app, Customer: customer, DeletedAt: at})
	return err
}

// AppDeleted closes every customer of an app that ward deleted, as
// CustomerDeleted does each. It is safe to repeat.
func (s *Service) AppDeleted(ctx context.Context, app string, at time.Time) error {
	customers, err := s.store.OpenCustomers(ctx, app)
	if err != nil {
		return err
	}
	for _, customer := range customers {
		if err := s.CustomerDeleted(ctx, app, customer, at); err != nil {
			return err
		}
	}
	return nil
}

// CloseCustomer does what CustomerDeleted does, for an operator who found
// that till never heard of a deletion, and reports whether that was news. It
// fails for an app that till does not serve, and with domain.ErrNotFound for
// an ID that till has nothing of, such as a mistyped one. Nothing opens a
// closed customer again.
func (s *Service) CloseCustomer(ctx context.Context, app, customer string, at time.Time) (bool, error) {
	ctx = s.pin(ctx)
	if _, ok := s.use(ctx).Apps[app]; !ok {
		return false, domain.Fail(domain.ErrInvalid, "app must be one that till serves.", "close customer in app %q", app)
	}
	if !domain.ValidKey(customer) {
		return false, domain.Fail(domain.ErrInvalid, "customer must be the ID of a user or machine.", "close customer %q", customer)
	}
	known, err := s.store.KnownCustomer(ctx, app, customer)
	if err != nil {
		return false, err
	}
	if !known {
		return false, domain.Fail(domain.ErrNotFound, "till knows no such customer.", "close customer %q of %s", customer, app)
	}
	return s.cmd.closeCustomer.Handle(ctx, CloseCustomer{App: app, Customer: customer, DeletedAt: at})
}

// SettleCustomer settles a deleted customer who waits for a person, after
// one saw to it that nothing at Stripe charges them. It fails with
// domain.ErrNotFound for any other customer.
func (s *Service) SettleCustomer(ctx context.Context, app, customer string) error {
	ok, err := s.store.SettleReviewed(ctx, app, customer, s.now())
	if err != nil {
		return err
	}
	if !ok {
		return domain.Fail(domain.ErrNotFound, "The customer does not wait for a person.", "settle customer %q of %s", customer, app)
	}
	s.log.InfoContext(ctx, "deleted customer settled by an operator", slog.String("app", app), slog.String("customer", customer))
	return nil
}

// notClosed fails for a customer whom ward deleted. In a transaction that
// holds the customer's LockSubscriber the answer stands until it commits.
func (s *Service) notClosed(ctx context.Context, app, customer string) error {
	closed, err := s.store.CustomerClosed(ctx, app, customer)
	if err != nil {
		return err
	}
	if closed {
		return domain.Fail(domain.ErrCustomerDeleted, "", "customer of %s was deleted", app)
	}
	return nil
}

// Closures returns the deleted customers whom something may still charge,
// the oldest first.
func (s *Service) Closures(ctx context.Context, limit int) ([]store.Closure, error) {
	return s.store.OpenClosures(ctx, limit)
}
