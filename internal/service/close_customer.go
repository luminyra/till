package service

import (
	"context"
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

func (h closeCustomer) Handle(ctx context.Context, in CloseCustomer) (struct{}, error) {
	s, now := h.s, h.s.now()
	if err := s.store.LockSubscriber(ctx, in.App, in.Customer); err != nil {
		return struct{}{}, err
	}
	news, err := s.store.CloseCustomer(ctx, in.App, in.Customer, in.DeletedAt, now)
	if err != nil || !news {
		return struct{}{}, err
	}
	open, err := s.store.OpenSubscriptions(ctx, in.App, in.Customer)
	if err != nil {
		return struct{}{}, err
	}
	for _, o := range open {
		if o.Provider != domain.AppStore {
			continue
		}
		sub, err := s.store.Subscription(ctx, o.ID(), true)
		if err != nil {
			return struct{}{}, err
		}
		if !renews(sub) {
			continue
		}
		sub.Tell(event.SubscriptionCancellationNeeded, now)
		if err := s.store.SaveSubscription(ctx, &sub); err != nil {
			return struct{}{}, err
		}
	}
	s.db.AfterCommit(ctx, func(context.Context) { s.wakeClosures() })
	return struct{}{}, nil
}

// renews reports whether a subscription is charged again when its period
// ends.
func renews(sub domain.Subscription) bool { return !sub.Status.Final() && !sub.CancelAtPeriodEnd }

// CustomerDeleted closes a customer whom ward deleted, a user or a machine
// of an app. One of an app that till does not serve, or whose ID no customer
// can have, changes nothing.
func (s *Service) CustomerDeleted(ctx context.Context, app, customer string, at time.Time) error {
	if _, ok := s.cfg.Apps[app]; !ok || !domain.ValidKey(customer) {
		return nil
	}
	_, err := s.cmd.closeCustomer.Handle(ctx, CloseCustomer{App: app, Customer: customer, DeletedAt: at})
	return err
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
