package persistence

import (
	"cmp"
	"context"
	"errors"
	"time"

	"github.com/luminyra/cask"
	"github.com/luminyra/errs"
	"github.com/luminyra/till/internal/application/payments"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/writ"
)

// StripeCustomer returns the Stripe customer of an app's customer, or
// domain.ErrNotFound.
func (s *Store) StripeCustomer(ctx context.Context, app, customer string) (string, error) {
	id, err := s.db.Get[string](ctx, `SELECT stripe_customer FROM stripe_customers WHERE app = @app AND customer = @customer`,
		cask.Args{"app": app, "customer": customer})
	if errors.Is(err, cask.ErrNotFound) {
		return "", domain.Fail(domain.ErrNotFound, "", "Stripe customer of %s/%s", app, customer)
	}
	return id, errs.Wrap(err, "till: read Stripe customer")
}

// SaveStripeCustomer records the Stripe customer of an app's customer
// unless one is recorded, and returns the one recorded.
func (s *Store) SaveStripeCustomer(ctx context.Context, app, customer, stripeID string, now time.Time) (string, error) {
	if _, err := s.db.Exec(ctx, `INSERT INTO stripe_customers (app, customer, stripe_customer, created_at)
		VALUES (@app, @customer, @stripe, @now) ON CONFLICT (app, customer) DO NOTHING`,
		cask.Args{"app": app, "customer": customer, "stripe": stripeID, "now": now}); err != nil {
		return "", errs.Wrap(err, "till: save Stripe customer")
	}
	return s.StripeCustomer(ctx, app, customer)
}

type subscriptionRow struct {
	ID                    string                       `db:"id"`
	App                   string                       `db:"app"`
	Customer              string                       `db:"customer"`
	Plan                  string                       `db:"plan"`
	Flow                  string                       `db:"flow"`
	Status                string                       `db:"status"`
	Reference             string                       `db:"reference"`
	Metadata              cask.JSON[map[string]string] `db:"metadata"`
	IdempotencyKey        string                       `db:"idempotency_key"`
	RequestHash           string                       `db:"request_hash"`
	SuccessURL            string                       `db:"success_url"`
	CancelURL             string                       `db:"cancel_url"`
	TrialDays             int                          `db:"trial_days"`
	StripeCustomer        string                       `db:"stripe_customer"`
	StripeSubscription    string                       `db:"stripe_subscription"`
	StripeItem            string                       `db:"stripe_item"`
	StripePrice           string                       `db:"stripe_price"`
	StripeCheckoutSession string                       `db:"stripe_checkout_session"`
	CheckoutURL           string                       `db:"checkout_url"`
	ClientSecret          string                       `db:"client_secret"`
	LatestInvoice         string                       `db:"latest_invoice"`
	CurrentPeriodStart    *time.Time                   `db:"current_period_start"`
	CurrentPeriodEnd      *time.Time                   `db:"current_period_end"`
	TrialEnd              *time.Time                   `db:"trial_end"`
	CancelAtPeriodEnd     bool                         `db:"cancel_at_period_end"`
	CanceledAt            *time.Time                   `db:"canceled_at"`
	CreatedAt             time.Time                    `db:"created_at"`
	UpdatedAt             time.Time                    `db:"updated_at"`
	CheckedAt             *time.Time                   `db:"checked_at"`
	Version               int64                        `db:"version"`
	Provider              string                       `db:"provider"`
	AppStoreOriginal      string                       `db:"app_store_original"`
	AppStoreSignedAt      *time.Time                   `db:"app_store_signed_at"`
	OpenPayment           string                       `db:"open_payment"`
	PeriodAnchor          *time.Time                   `db:"period_anchor"`
	ExpiryTold            *time.Time                   `db:"expiry_told"`
}

const subscriptionColumns = `id, app, customer, plan, flow, status, reference, metadata, idempotency_key, request_hash,
	success_url, cancel_url, trial_days, stripe_customer, stripe_subscription, stripe_item, stripe_price,
	stripe_checkout_session, checkout_url, client_secret, latest_invoice, current_period_start, current_period_end,
	trial_end, cancel_at_period_end, canceled_at, created_at, updated_at, checked_at, version, provider,
	app_store_original, app_store_signed_at, open_payment, period_anchor, expiry_told`

func (r subscriptionRow) subscription() domain.Subscription {
	return domain.Subscription{
		Root: writ.LoadRoot(r.ID, r.Version), App: r.App, Customer: r.Customer, Plan: r.Plan, Flow: domain.Flow(r.Flow),
		Status: domain.SubscriptionStatus(r.Status), Reference: r.Reference, Metadata: r.Metadata.V,
		IdempotencyKey: r.IdempotencyKey, RequestHash: r.RequestHash, SuccessURL: r.SuccessURL, CancelURL: r.CancelURL,
		TrialDays: r.TrialDays, StripeCustomer: r.StripeCustomer, StripeSubscription: r.StripeSubscription,
		StripeItem: r.StripeItem, StripePrice: r.StripePrice, StripeCheckoutSession: r.StripeCheckoutSession,
		CheckoutURL: r.CheckoutURL, ClientSecret: r.ClientSecret, LatestInvoice: r.LatestInvoice,
		CurrentPeriodStart: deref(r.CurrentPeriodStart), CurrentPeriodEnd: deref(r.CurrentPeriodEnd),
		TrialEnd: deref(r.TrialEnd), CancelAtPeriodEnd: r.CancelAtPeriodEnd, CanceledAt: deref(r.CanceledAt),
		CreatedAt: r.CreatedAt.UTC(), UpdatedAt: r.UpdatedAt.UTC(), CheckedAt: deref(r.CheckedAt),
		Provider: domain.Provider(r.Provider), AppStoreOriginal: r.AppStoreOriginal, AppStoreSignedAt: deref(r.AppStoreSignedAt),
		OpenPayment: r.OpenPayment, PeriodAnchor: deref(r.PeriodAnchor), ExpiryTold: deref(r.ExpiryTold),
	}
}

func subscriptionArgs(s domain.Subscription) cask.Args {
	return cask.Args{
		"id": s.ID(), "app": s.App, "customer": s.Customer, "plan": s.Plan, "flow": string(s.Flow),
		"status": string(s.Status), "reference": s.Reference, "metadata": cask.JSON[map[string]string]{V: orEmpty(s.Metadata)},
		"idempotency_key": s.IdempotencyKey, "request_hash": s.RequestHash, "success_url": s.SuccessURL,
		"cancel_url": s.CancelURL, "trial_days": s.TrialDays, "stripe_customer": s.StripeCustomer,
		"stripe_subscription": s.StripeSubscription, "stripe_item": s.StripeItem, "stripe_price": s.StripePrice,
		"stripe_checkout_session": s.StripeCheckoutSession, "checkout_url": s.CheckoutURL,
		"client_secret": s.ClientSecret, "latest_invoice": s.LatestInvoice,
		"current_period_start": ptr(s.CurrentPeriodStart), "current_period_end": ptr(s.CurrentPeriodEnd),
		"trial_end": ptr(s.TrialEnd), "cancel_at_period_end": s.CancelAtPeriodEnd, "canceled_at": ptr(s.CanceledAt),
		"created_at": s.CreatedAt, "updated_at": s.UpdatedAt, "checked_at": ptr(s.CheckedAt),
		"version": s.Version(), "next": s.Next(), "provider": string(cmp.Or(s.Provider, domain.Stripe)),
		"app_store_original": s.AppStoreOriginal, "app_store_signed_at": ptr(s.AppStoreSignedAt),
		"open_payment": s.OpenPayment, "period_anchor": ptr(s.PeriodAnchor), "expiry_told": ptr(s.ExpiryTold),
	}
}

// SaveSubscription writes a subscription in the transaction of ctx, as
// SavePayment writes a payment: a new one is inserted, one loaded is
// updated only at the version it was loaded at, and its events go to the
// command of ctx.
func (s *Store) SaveSubscription(ctx context.Context, sub *domain.Subscription) error {
	if err := s.collecting(ctx, "subscription "+sub.ID()); err != nil {
		return err
	}
	if sub.Version() == 0 {
		if _, err := s.db.Exec(ctx, `INSERT INTO subscriptions (`+subscriptionColumns+`) VALUES (@id, @app, @customer, @plan,
			@flow, @status, @reference, @metadata, @idempotency_key, @request_hash, @success_url, @cancel_url, @trial_days,
			@stripe_customer, @stripe_subscription, @stripe_item, @stripe_price, @stripe_checkout_session, @checkout_url,
			@client_secret, @latest_invoice, @current_period_start, @current_period_end, @trial_end, @cancel_at_period_end,
			@canceled_at, @created_at, @updated_at, @checked_at, @next, @provider, @app_store_original,
			@app_store_signed_at, @open_payment, @period_anchor, @expiry_told)`, subscriptionArgs(*sub)); err != nil {
			return duplicate(err)
		}
		writ.Track(ctx, sub)
		return nil
	}
	res, err := s.db.Exec(ctx, `UPDATE subscriptions SET plan = @plan, status = @status, provider = @provider, open_payment = @open_payment,
		period_anchor = @period_anchor, expiry_told = @expiry_told, stripe_customer = @stripe_customer,
		stripe_subscription = @stripe_subscription, stripe_item = @stripe_item, stripe_price = @stripe_price,
		stripe_checkout_session = @stripe_checkout_session, checkout_url = @checkout_url, client_secret = @client_secret,
		latest_invoice = @latest_invoice, current_period_start = @current_period_start,
		current_period_end = @current_period_end, trial_end = @trial_end, cancel_at_period_end = @cancel_at_period_end,
		canceled_at = @canceled_at, updated_at = @updated_at, checked_at = @checked_at,
		app_store_original = @app_store_original, app_store_signed_at = @app_store_signed_at, version = @next
		WHERE id = @id AND version = @version`, subscriptionArgs(*sub))
	if err != nil {
		return errs.Wrap(err, "till: write subscription")
	}
	n, err := res.RowsAffected()
	if err != nil {
		return errs.Wrap(err, "till: write subscription")
	}
	if n == 0 {
		return writ.Conflict("subscription", sub.ID(), sub.Version())
	}
	writ.Track(ctx, sub)
	return nil
}

func (s *Store) oneSubscription(ctx context.Context, where string, args cask.Args, lock bool) (domain.Subscription, error) {
	query := `SELECT ` + subscriptionColumns + ` FROM subscriptions WHERE ` + where
	if lock {
		query += ` FOR UPDATE`
	}
	row, err := s.db.Get[subscriptionRow](ctx, query, args)
	if errors.Is(err, cask.ErrNotFound) {
		return domain.Subscription{}, domain.Fail(domain.ErrNotFound, "", "subscription where %s %v", where, args)
	}
	if err != nil {
		return domain.Subscription{}, errs.Wrap(err, "till: read subscription")
	}
	return row.subscription(), nil
}

// Subscription reads a subscription, and locks it until the transaction
// ends when lock is set.
func (s *Store) Subscription(ctx context.Context, id string, lock bool) (domain.Subscription, error) {
	return s.oneSubscription(ctx, "id = @id", cask.Args{"id": id}, lock)
}

// SubscriptionByKey reads the subscription of an app's idempotency key.
func (s *Store) SubscriptionByKey(ctx context.Context, app, key string) (domain.Subscription, error) {
	return s.oneSubscription(ctx, "app = @app AND idempotency_key = @key", cask.Args{"app": app, "key": key}, false)
}

// SubscriptionByStripe reads the subscription of a Stripe subscription.
func (s *Store) SubscriptionByStripe(ctx context.Context, stripeID string, lock bool) (domain.Subscription, error) {
	return s.oneSubscription(ctx, "stripe_subscription = @sub", cask.Args{"sub": stripeID}, lock)
}

// SubscriptionBySession reads the subscription of a Checkout Session.
func (s *Store) SubscriptionBySession(ctx context.Context, session string, lock bool) (domain.Subscription, error) {
	return s.oneSubscription(ctx, "stripe_checkout_session = @cs", cask.Args{"cs": session}, lock)
}

// ListSubscriptions lists subscriptions, newest first.
func (s *Store) ListSubscriptions(ctx context.Context, q payments.SubscriptionQuery) ([]domain.Subscription, error) {
	query := `SELECT ` + subscriptionColumns + ` FROM subscriptions WHERE app = @app`
	args := cask.Args{"app": q.App, "limit": q.Limit}
	if q.Customer != "" {
		query += ` AND customer = @customer`
		args["customer"] = q.Customer
	}
	if q.Status != "" {
		query += ` AND status = @status`
		args["status"] = string(q.Status)
	}
	if q.BeforeID != "" {
		query += ` AND (created_at, id) < (@before_time, @before_id)`
		args["before_time"], args["before_id"] = q.BeforeTime, q.BeforeID
	}
	return s.subscriptions(ctx, query+` ORDER BY created_at DESC, id DESC LIMIT @limit`, args)
}

func (s *Store) subscriptions(ctx context.Context, query string, args cask.Args) ([]domain.Subscription, error) {
	rows, err := s.db.List[subscriptionRow](ctx, query, args)
	if err != nil {
		return nil, errs.Wrap(err, "till: list subscriptions")
	}
	out := make([]domain.Subscription, len(rows))
	for i, r := range rows {
		out[i] = r.subscription()
	}
	return out, nil
}

// SubscriptionsToCheck returns subscriptions that have not ended, whose
// last look at their provider is older than checkedBefore, and that wait for
// something: to reach Stripe, a first payment, a retried one, or the end
// of their period at now. Those of the App Store, where the customer changes
// them without till, are looked at once a day besides. Oldest look first.
func (s *Store) SubscriptionsToCheck(ctx context.Context, checkedBefore, now time.Time, limit int) ([]domain.Subscription, error) {
	return s.subscriptions(ctx, `SELECT `+subscriptionColumns+` FROM subscriptions
		WHERE status NOT IN ('canceled', 'incomplete_expired') AND provider IN ('stripe', 'appstore') AND COALESCE(checked_at, created_at) < @checked
		AND (status IN ('pending', 'incomplete', 'past_due') OR current_period_end <= @now
			OR provider = 'appstore' AND COALESCE(checked_at, created_at) < @yesterday)
		ORDER BY COALESCE(checked_at, created_at) LIMIT @limit`,
		cask.Args{"checked": checkedBefore, "now": now, "yesterday": now.Add(-24 * time.Hour), "limit": limit})
}

// Look notes that something was looked at to no avail.
func (s *Store) Look(ctx context.Context, what payments.Looked, id string, now time.Time) error {
	_, err := s.db.Exec(ctx, `UPDATE `+string(what)+` SET checked_at = GREATEST(checked_at, @now) WHERE id = @id`, cask.Args{"id": id, "now": now})
	return errs.Wrap(err, "till: note a look")
}

// SubscriptionsAbandoned returns subscriptions that never reached Stripe
// and were created at or before createdBefore, whose last look is older than
// checkedBefore, oldest look first.
func (s *Store) SubscriptionsAbandoned(ctx context.Context, createdBefore, checkedBefore time.Time, limit int) ([]domain.Subscription, error) {
	return s.subscriptions(ctx, `SELECT `+subscriptionColumns+` FROM subscriptions
		WHERE status = 'pending' AND created_at <= @created AND COALESCE(checked_at, created_at) < @checked
		ORDER BY COALESCE(checked_at, created_at) LIMIT @limit`,
		cask.Args{"created": createdBefore, "checked": checkedBefore, "limit": limit})
}

// ClaimSubscription records which subscription at Stripe is till's, unless one is
// recorded, and returns the one that is. The row decides among all that ask at
// once, and what it says never changes.
func (s *Store) ClaimSubscription(ctx context.Context, id, stripeID string) (string, error) {
	if _, err := s.db.Exec(ctx, `UPDATE subscriptions SET stripe_subscription = @stripe, version = version + 1
		WHERE id = @id AND stripe_subscription = ''`, cask.Args{"id": id, "stripe": stripeID}); err != nil {
		return "", errs.Wrap(err, "till: claim subscription")
	}
	claimed, err := s.db.Get[string](ctx, `SELECT stripe_subscription FROM subscriptions WHERE id = @id`, cask.Args{"id": id})
	return claimed, errs.Wrap(err, "till: read claimed subscription")
}

// RecordChange records a change of plan under an app's idempotency key, and
// returns the change recorded under it, which may be an earlier one.
func (s *Store) RecordChange(ctx context.Context, app, key, subscriptionID, plan string, now time.Time) (string, string, error) {
	if _, err := s.db.Exec(ctx, `INSERT INTO subscription_changes (app, idempotency_key, subscription_id, plan, created_at)
		VALUES (@app, @key, @sub, @plan, @now) ON CONFLICT (app, idempotency_key) DO NOTHING`,
		cask.Args{"app": app, "key": key, "sub": subscriptionID, "plan": plan, "now": now}); err != nil {
		return "", "", errs.Wrap(err, "till: record change")
	}
	row, err := s.db.Get[struct {
		Subscription string `db:"subscription_id"`
		Plan         string `db:"plan"`
	}](ctx, `SELECT subscription_id, plan FROM subscription_changes WHERE app = @app AND idempotency_key = @key`,
		cask.Args{"app": app, "key": key})
	if err != nil {
		return "", "", errs.Wrap(err, "till: read change")
	}
	return row.Subscription, row.Plan, nil
}

// Change returns the change recorded under an app's idempotency key, or
// domain.ErrNotFound.
func (s *Store) Change(ctx context.Context, app, key string) (payments.Change, error) {
	c, err := s.db.Get[payments.Change](ctx, `SELECT subscription_id, plan, applied_at IS NOT NULL AS applied FROM subscription_changes
		WHERE app = @app AND idempotency_key = @key`, cask.Args{"app": app, "key": key})
	if errors.Is(err, cask.ErrNotFound) {
		return c, domain.ErrNotFound
	}
	return c, errs.Wrap(err, "till: read change")
}

// ChangeApplied notes that Stripe made a change. The earlier ones of the
// subscription are over with it: asked for again, they do not undo it.
func (s *Store) ChangeApplied(ctx context.Context, app, key string, now time.Time) error {
	_, err := s.db.Exec(ctx, `UPDATE subscription_changes c SET applied_at = @now FROM subscription_changes made
		WHERE made.app = @app AND made.idempotency_key = @key AND c.subscription_id = made.subscription_id
			AND c.created_at <= made.created_at AND c.applied_at IS NULL`, cask.Args{"app": app, "key": key, "now": now})
	return errs.Wrap(err, "till: note change")
}

type invoiceRow struct {
	ID                  string     `db:"id"`
	App                 string     `db:"app"`
	SubscriptionID      string     `db:"subscription_id"`
	PaymentID           string     `db:"payment_id"`
	StripeInvoice       string     `db:"stripe_invoice"`
	StripePaymentIntent string     `db:"stripe_payment_intent"`
	AmountDue           int64      `db:"amount_due"`
	AmountPaid          int64      `db:"amount_paid"`
	Currency            string     `db:"currency"`
	Status              string     `db:"status"`
	PeriodStart         *time.Time `db:"period_start"`
	PeriodEnd           *time.Time `db:"period_end"`
	HostedURL           string     `db:"hosted_url"`
	AttemptCount        int        `db:"attempt_count"`
	FailedAttempts      int        `db:"failed_attempts"`
	NextAttemptAt       *time.Time `db:"next_attempt_at"`
	CreatedAt           time.Time  `db:"created_at"`
	UpdatedAt           time.Time  `db:"updated_at"`
	PaidAt              *time.Time `db:"paid_at"`
	CheckedAt           *time.Time `db:"checked_at"`
	AppStoreTransaction string     `db:"app_store_transaction"`
	Plan                string     `db:"plan"`
	Interval            string     `db:"bill_interval"`
	IntervalCount       int        `db:"interval_count"`
	Value               int64      `db:"value"`
	Replaces            bool       `db:"replaces"`
}

const invoiceColumns = `id, app, subscription_id, payment_id, stripe_invoice, stripe_payment_intent, amount_due,
	amount_paid, currency, status, period_start, period_end, hosted_url, attempt_count, failed_attempts,
	next_attempt_at, created_at, updated_at, paid_at, checked_at, app_store_transaction, plan,
	bill_interval, interval_count, value, replaces`

func (r invoiceRow) invoice() domain.Invoice {
	return domain.Invoice{
		ID: r.ID, App: r.App, SubscriptionID: r.SubscriptionID, PaymentID: r.PaymentID, StripeInvoice: r.StripeInvoice,
		StripePaymentIntent: r.StripePaymentIntent, AmountDue: r.AmountDue, AmountPaid: r.AmountPaid,
		Currency: r.Currency, Status: domain.InvoiceStatus(r.Status), PeriodStart: deref(r.PeriodStart),
		PeriodEnd: deref(r.PeriodEnd), HostedURL: r.HostedURL, AttemptCount: r.AttemptCount,
		FailedAttempts: r.FailedAttempts, NextAttemptAt: deref(r.NextAttemptAt), CreatedAt: r.CreatedAt.UTC(),
		UpdatedAt: r.UpdatedAt.UTC(), PaidAt: deref(r.PaidAt), CheckedAt: deref(r.CheckedAt),
		AppStoreTransaction: r.AppStoreTransaction, Plan: r.Plan, Interval: domain.Interval(r.Interval),
		IntervalCount: r.IntervalCount, Value: r.Value, Replaces: r.Replaces,
	}
}

func invoiceArgs(i domain.Invoice) cask.Args {
	return cask.Args{
		"id": i.ID, "app": i.App, "subscription_id": i.SubscriptionID, "payment_id": i.PaymentID,
		"stripe_invoice": i.StripeInvoice, "stripe_payment_intent": i.StripePaymentIntent, "amount_due": i.AmountDue,
		"amount_paid": i.AmountPaid, "currency": i.Currency, "status": string(i.Status),
		"period_start": ptr(i.PeriodStart), "period_end": ptr(i.PeriodEnd), "hosted_url": i.HostedURL,
		"attempt_count": i.AttemptCount, "failed_attempts": i.FailedAttempts, "next_attempt_at": ptr(i.NextAttemptAt),
		"created_at": i.CreatedAt, "updated_at": i.UpdatedAt, "paid_at": ptr(i.PaidAt), "checked_at": ptr(i.CheckedAt),
		"app_store_transaction": i.AppStoreTransaction, "plan": i.Plan, "interval": string(i.Interval),
		"interval_count": i.IntervalCount, "value": i.Value, "replaces": i.Replaces,
	}
}

// InsertInvoice records a new invoice.
func (s *Store) InsertInvoice(ctx context.Context, i domain.Invoice) error {
	_, err := s.db.Exec(ctx, `INSERT INTO invoices (`+invoiceColumns+`) VALUES (@id, @app, @subscription_id, @payment_id,
		@stripe_invoice, @stripe_payment_intent, @amount_due, @amount_paid, @currency, @status, @period_start,
		@period_end, @hosted_url, @attempt_count, @failed_attempts, @next_attempt_at, @created_at, @updated_at,
		@paid_at, @checked_at, @app_store_transaction, @plan, @interval, @interval_count, @value, @replaces)`, invoiceArgs(i))
	return duplicate(err)
}

// UpdateInvoice writes an invoice's changes.
func (s *Store) UpdateInvoice(ctx context.Context, i domain.Invoice) error {
	_, err := s.db.Exec(ctx, `UPDATE invoices SET payment_id = @payment_id, stripe_payment_intent = @stripe_payment_intent,
		amount_due = @amount_due, amount_paid = @amount_paid, status = @status, period_start = @period_start,
		period_end = @period_end, hosted_url = @hosted_url, attempt_count = @attempt_count,
		failed_attempts = @failed_attempts, next_attempt_at = @next_attempt_at, updated_at = @updated_at,
		paid_at = @paid_at, checked_at = @checked_at WHERE id = @id`, invoiceArgs(i))
	return err
}

func (s *Store) oneInvoice(ctx context.Context, where string, args cask.Args) (domain.Invoice, error) {
	row, err := s.db.Get[invoiceRow](ctx, `SELECT `+invoiceColumns+` FROM invoices WHERE `+where, args)
	if errors.Is(err, cask.ErrNotFound) {
		return domain.Invoice{}, domain.Fail(domain.ErrNotFound, "", "invoice where %s %v", where, args)
	}
	if err != nil {
		return domain.Invoice{}, errs.Wrap(err, "till: read invoice")
	}
	return row.invoice(), nil
}

// Invoice reads an invoice.
func (s *Store) Invoice(ctx context.Context, id string) (domain.Invoice, error) {
	return s.oneInvoice(ctx, "id = @id", cask.Args{"id": id})
}

// InvoiceByStripe reads the invoice of a Stripe invoice.
func (s *Store) InvoiceByStripe(ctx context.Context, stripeID string) (domain.Invoice, error) {
	return s.oneInvoice(ctx, "stripe_invoice = @in", cask.Args{"in": stripeID})
}

func (s *Store) invoices(ctx context.Context, query string, args cask.Args) ([]domain.Invoice, error) {
	rows, err := s.db.List[invoiceRow](ctx, query, args)
	if err != nil {
		return nil, errs.Wrap(err, "till: list invoices")
	}
	out := make([]domain.Invoice, len(rows))
	for i, r := range rows {
		out[i] = r.invoice()
	}
	return out, nil
}

// ListInvoices lists a subscription's invoices, newest first.
func (s *Store) ListInvoices(ctx context.Context, q payments.InvoiceQuery) ([]domain.Invoice, error) {
	query := `SELECT ` + invoiceColumns + ` FROM invoices WHERE subscription_id = @sub`
	args := cask.Args{"sub": q.Subscription, "limit": q.Limit}
	if q.BeforeID != "" {
		query += ` AND (created_at, id) < (@before_time, @before_id)`
		args["before_time"], args["before_id"] = q.BeforeTime, q.BeforeID
	}
	return s.invoices(ctx, query+` ORDER BY created_at DESC, id DESC LIMIT @limit`, args)
}

// InvoicesToCheck returns open invoices whose last look at Stripe is older
// than checkedBefore.
func (s *Store) InvoicesToCheck(ctx context.Context, checkedBefore time.Time, limit int) ([]domain.Invoice, error) {
	return s.invoices(ctx, `SELECT `+invoiceColumns+` FROM invoices WHERE status = 'open' AND stripe_invoice <> ''
		AND COALESCE(checked_at, created_at) < @checked ORDER BY COALESCE(checked_at, created_at) LIMIT @limit`,
		cask.Args{"checked": checkedBefore, "limit": limit})
}

// ExpiringCredit returns the credit accounts of customers that have holds
// whose timeout passed by now, which the ledger is about to release.
func (s *Store) ExpiringCredit(ctx context.Context, transfers string, now time.Time, limit int) ([]string, error) {
	accounts, err := s.db.List[string](ctx, `SELECT DISTINCT debit_account FROM `+transfers+` WHERE state = 'pending'
		AND expires_at IS NOT NULL AND expires_at <= @now AND debit_account LIKE 'credit:%' LIMIT @limit`,
		cask.Args{"now": now, "limit": limit})
	return accounts, errs.Wrap(err, "till: read expiring holds")
}
