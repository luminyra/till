package payments

import (
	"context"
	"errors"
	"strings"

	"github.com/luminyra/book"
	"github.com/luminyra/till/internal/domain"
)

// Pusher tells a customer's connected devices of changes, at most once and
// best effort. Its methods must not block or fail: the service calls them
// once a change commits, and a push that cannot be made is dropped.
type Pusher interface {
	// Balance tells that a customer's credit in a currency changed, by the
	// ledger transfer named, or by a hold or release when it names none
	// with an entry.
	Balance(app, customer, currency, transfer string)
	// Payment tells that a payment changed.
	Payment(p domain.Payment)
	// Subscription tells that a subscription changed.
	Subscription(s domain.Subscription)
}

// afterCommit runs fn with the pusher once the transaction of ctx commits,
// or at once outside a transaction, when there is a pusher.
func (s *Service) afterCommit(ctx context.Context, fn func(Pusher)) {
	if s.push == nil {
		return
	}
	s.store.AfterCommit(ctx, func(context.Context) { fn(s.push) })
}

func (s *Service) pushBalance(ctx context.Context, app, customer, currency, transfer string) {
	s.afterCommit(ctx, func(p Pusher) { p.Balance(app, customer, currency, transfer) })
}

func (s *Service) pushPayment(ctx context.Context, payment domain.Payment) {
	s.afterCommit(ctx, func(p Pusher) { p.Payment(payment) })
}

func (s *Service) pushSubscription(ctx context.Context, sub domain.Subscription) {
	s.afterCommit(ctx, func(p Pusher) { p.Subscription(sub) })
}

// CreditChange returns a customer's credit, as a push tells of it, and the
// entry that the transfer named posted to it, when it is among the latest.
func (s *Service) CreditChange(ctx context.Context, app, customer, currency, transfer string) (Balance, *Entry, error) {
	c := Caller{App: app, Backend: true}
	b, err := s.Balance(ctx, c, customer, currency)
	if err != nil || transfer == "" {
		return b, nil, err
	}
	entries, err := s.ledger.Entries(ctx, domain.CreditAccount(app, customer, b.Currency).ID, book.Page{Limit: 20, Newest: true})
	if errors.Is(err, book.ErrNotFound) {
		return b, nil, nil
	}
	if err != nil {
		return b, nil, err
	}
	for _, e := range entries {
		if e.Transfer == transfer {
			entry := entryOf(app, e)
			return b, &entry, nil
		}
	}
	return b, nil, nil
}

// creditOwner returns the app, customer and currency of a credit account,
// credit:<app>:<customer>:<CUR>. App IDs hold no ':'; customers may.
func creditOwner(account string) (app, customer, currency string, ok bool) {
	rest, ok := strings.CutPrefix(account, "credit:")
	if !ok {
		return "", "", "", false
	}
	app, rest, ok = strings.Cut(rest, ":")
	i := strings.LastIndexByte(rest, ':')
	if !ok || i <= 0 {
		return "", "", "", false
	}
	return app, rest[:i], rest[i+1:], true
}
