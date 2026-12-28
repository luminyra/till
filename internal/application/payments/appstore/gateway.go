// Package appstore defines the payment operations and values used by till.
package appstore

import (
	"context"
	"time"
)

type Gateway interface {
	Environment() Environment
	VerifyTransaction(ctx context.Context, bundle, signed string) (Transaction, error)
	Transaction(ctx context.Context, bundle, id string) (Transaction, error)
	Subscription(ctx context.Context, bundle, original string) (Subscription, error)
	Transactions(ctx context.Context, bundle, group, original string, page func([]Transaction) (more bool, err error)) error
	MissedNotifications(ctx context.Context, bundle string, from, to time.Time, each func(Notification, error) error) error
}
