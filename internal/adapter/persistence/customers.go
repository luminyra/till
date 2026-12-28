package persistence

import (
	"context"
	"time"

	"github.com/luminyra/cask"
	"github.com/luminyra/errs"
	"github.com/luminyra/till/internal/domain"
)

// customers are whom till has something of in an app: @credit starts the IDs
// of the app's credit accounts, which end in a currency.
const customers = `SELECT customer FROM subscriptions WHERE app = @app
	UNION SELECT customer FROM payments WHERE app = @app
	UNION SELECT customer FROM stripe_customers WHERE app = @app
	UNION SELECT customer FROM app_store_accounts WHERE app = @app
	UNION SELECT regexp_replace(substr(id, length(@credit) + 1), ':[^:]*$', '') FROM book_accounts WHERE no_overdraft AND starts_with(id, @credit)`

func creditPrefix(app string) string { return "credit:" + app + ":" }

// OpenCustomers returns the customers of an app who are not closed, by ID.
func (s *Store) OpenCustomers(ctx context.Context, app string) ([]string, error) {
	list, err := s.db.List[string](ctx, `SELECT customer FROM (`+customers+`
		EXCEPT SELECT customer FROM customer_closures WHERE app = @app) c ORDER BY customer`,
		cask.Args{"app": app, "credit": creditPrefix(app)})
	return list, errs.Wrap(err, "till: read customers")
}

// KnownCustomer reports whether till has something of a customer.
func (s *Store) KnownCustomer(ctx context.Context, app, customer string) (bool, error) {
	known, err := s.db.Get[bool](ctx, `SELECT EXISTS (SELECT 1 FROM subscriptions WHERE app = @app AND customer = @customer)
		OR EXISTS (SELECT 1 FROM payments WHERE app = @app AND customer = @customer)
		OR EXISTS (SELECT 1 FROM stripe_customers WHERE app = @app AND customer = @customer)
		OR EXISTS (SELECT 1 FROM app_store_accounts WHERE app = @app AND customer = @customer)
		OR EXISTS (SELECT 1 FROM customer_closures WHERE app = @app AND customer = @customer)
		OR EXISTS (SELECT 1 FROM book_accounts WHERE no_overdraft AND starts_with(id, @credit) AND id = @credit || currency)`,
		cask.Args{"app": app, "customer": customer, "credit": creditPrefix(app) + customer + ":"})
	return known, errs.Wrap(err, "till: read customer")
}

// Balance is what a customer has left of a currency.
type Balance struct {
	Currency string `db:"currency"`
	Amount   int64  `db:"amount"`
}

// Balances returns the credit a customer has, by currency, without what is
// zero.
func (s *Store) Balances(ctx context.Context, app, customer string) ([]Balance, error) {
	list, err := s.db.List[Balance](ctx, `SELECT currency, credits_posted - debits_posted AS amount FROM book_accounts
		WHERE no_overdraft AND id = @credit || currency AND starts_with(id, @credit) AND credits_posted <> debits_posted ORDER BY currency`,
		cask.Args{"credit": creditPrefix(app) + customer + ":"})
	return list, errs.Wrap(err, "till: read balances")
}

// LastPayment is the latest payment that a customer made.
type LastPayment struct {
	Amount   int64     `db:"amount"`
	Currency string    `db:"currency"`
	At       time.Time `db:"paid_at"`
}

// LastPayments returns the customer's latest payment that succeeded, if
// there is one, and how many are not paid.
func (s *Store) LastPayments(ctx context.Context, app, customer string) (last []LastPayment, unpaid int, err error) {
	args := cask.Args{"app": app, "customer": customer, "succeeded": domain.Succeeded, "canceled": domain.Canceled}
	last, err = s.db.List[LastPayment](ctx, `SELECT amount, currency, COALESCE(succeeded_at, created_at) AS paid_at FROM payments
		WHERE app = @app AND customer = @customer AND status = @succeeded ORDER BY paid_at DESC, id DESC LIMIT 1`, args)
	if err == nil {
		unpaid, err = s.db.Get[int](ctx, `SELECT count(*) FROM payments
			WHERE app = @app AND customer = @customer AND status NOT IN (@succeeded, @canceled)`, args)
	}
	return last, unpaid, errs.Wrap(err, "till: read payments of customer")
}
