// Package persistence keeps till's payments, refunds, the providers' events and
// reconciliations in PostgreSQL, through cask. Every method joins the
// transaction its context carries.
package persistence

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/luminyra/cask"
	"github.com/luminyra/errs"
	"github.com/luminyra/till/internal/application/payments"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/writ"
)

var _ payments.Store = (*Store)(nil)

// Store reads and writes till's tables.
type Store struct {
	db     *cask.DB
	strict bool
}

// New returns a store on db.
func New(db *cask.DB) *Store { return &Store{db: db} }

// AfterCommit runs fn after the transaction of ctx commits, or immediately when
// ctx carries no transaction.
func (s *Store) AfterCommit(ctx context.Context, fn func(context.Context)) {
	s.db.AfterCommit(ctx, fn)
}

func duplicate(err error) error {
	if errors.Is(err, cask.ErrConflict) {
		return fmt.Errorf("%w: %w", payments.ErrDuplicate, err)
	}
	return err
}

// Strict makes the store refuse to save a payment or a subscription
// outside a command that collects its events, whose events writ.Track
// would otherwise drop. Tests use it to catch a change that saves outside
// the commands' layers.
func (s *Store) Strict() *Store {
	s.strict = true
	return s
}

// collecting fails a save outside a command that collects events, for a
// strict store.
func (s *Store) collecting(ctx context.Context, what string) error {
	if s.strict && !writ.Collecting(ctx) {
		return errors.New("till: " + what + " saved outside a command that collects its events")
	}
	return nil
}

// DB returns the database.
func (s *Store) DB() *cask.DB { return s.db }

type paymentRow struct {
	ID                    string                             `db:"id"`
	App                   string                             `db:"app"`
	Customer              string                             `db:"customer"`
	Purpose               string                             `db:"purpose"`
	Flow                  string                             `db:"flow"`
	Amount                int64                              `db:"amount"`
	Currency              string                             `db:"currency"`
	Status                string                             `db:"status"`
	Description           string                             `db:"description"`
	Reference             string                             `db:"reference"`
	Metadata              cask.JSON[map[string]string]       `db:"metadata"`
	IdempotencyKey        string                             `db:"idempotency_key"`
	RequestHash           string                             `db:"request_hash"`
	SuccessURL            string                             `db:"success_url"`
	CancelURL             string                             `db:"cancel_url"`
	ReceiptEmail          string                             `db:"receipt_email"`
	ClientSecret          string                             `db:"client_secret"`
	CheckoutURL           string                             `db:"checkout_url"`
	StripePaymentIntent   string                             `db:"stripe_payment_intent"`
	StripeCheckoutSession string                             `db:"stripe_checkout_session"`
	StripeCharge          string                             `db:"stripe_charge"`
	Provider              string                             `db:"provider"`
	ProviderTrade         string                             `db:"provider_trade"`
	RedirectURL           string                             `db:"redirect_url"`
	CodeURL               string                             `db:"code_url"`
	JSAPI                 cask.JSON[*domain.JSAPIParams]     `db:"jsapi"`
	OrderString           string                             `db:"order_string"`
	WeChatApp             cask.JSON[*domain.WeChatAppParams] `db:"wechat_app"`
	ClientIP              string                             `db:"client_ip"`
	PayerOpenID           string                             `db:"payer_openid"`
	ExpiresAt             *time.Time                         `db:"expires_at"`
	Pack                  string                             `db:"pack"`
	Credit                int64                              `db:"credit"`
	CreditCurrency        string                             `db:"credit_currency"`
	AmountRefunded        int64                              `db:"amount_refunded"`
	Fee                   int64                              `db:"fee"`
	FailureCode           string                             `db:"failure_code"`
	FailureMessage        string                             `db:"failure_message"`
	Disputed              bool                               `db:"disputed"`
	CreatedAt             time.Time                          `db:"created_at"`
	UpdatedAt             time.Time                          `db:"updated_at"`
	SucceededAt           *time.Time                         `db:"succeeded_at"`
	CheckedAt             *time.Time                         `db:"checked_at"`
	Version               int64                              `db:"version"`
	AppStoreSignedAt      *time.Time                         `db:"app_store_signed_at"`
}

const paymentColumns = `id, app, customer, purpose, flow, amount, currency, status, description, reference, metadata,
	idempotency_key, request_hash, success_url, cancel_url, receipt_email, client_secret, checkout_url,
	stripe_payment_intent, stripe_checkout_session, stripe_charge, amount_refunded, fee, failure_code,
	failure_message, disputed, created_at, updated_at, succeeded_at, checked_at, provider, provider_trade,
	redirect_url, code_url, jsapi, client_ip, payer_openid, expires_at, pack, credit, credit_currency, version,
	order_string, wechat_app, app_store_signed_at`

func (r paymentRow) payment() domain.Payment {
	return domain.Payment{
		Root: writ.LoadRoot(r.ID, r.Version), App: r.App, Customer: r.Customer, Purpose: domain.Purpose(r.Purpose), Flow: domain.Flow(r.Flow),
		Amount: r.Amount, Currency: r.Currency, Status: domain.Status(r.Status), Description: r.Description,
		Reference: r.Reference, Metadata: r.Metadata.V, IdempotencyKey: r.IdempotencyKey, RequestHash: r.RequestHash,
		SuccessURL: r.SuccessURL, CancelURL: r.CancelURL, ReceiptEmail: r.ReceiptEmail, ClientSecret: r.ClientSecret,
		CheckoutURL: r.CheckoutURL, StripePaymentIntent: r.StripePaymentIntent, StripeCheckoutSession: r.StripeCheckoutSession,
		StripeCharge: r.StripeCharge, AmountRefunded: r.AmountRefunded, Fee: r.Fee, FailureCode: r.FailureCode,
		FailureMessage: r.FailureMessage, Disputed: r.Disputed, CreatedAt: r.CreatedAt.UTC(), UpdatedAt: r.UpdatedAt.UTC(),
		SucceededAt: deref(r.SucceededAt), CheckedAt: deref(r.CheckedAt),
		Provider: domain.Provider(r.Provider), ProviderTrade: r.ProviderTrade, RedirectURL: r.RedirectURL,
		CodeURL: r.CodeURL, JSAPI: r.JSAPI.V, ClientIP: r.ClientIP, PayerOpenID: r.PayerOpenID, ExpiresAt: deref(r.ExpiresAt),
		Pack: r.Pack, Credit: r.Credit, CreditCurrency: r.CreditCurrency, OrderString: r.OrderString, WeChatApp: r.WeChatApp.V,
		AppStoreSignedAt: deref(r.AppStoreSignedAt),
	}
}

func paymentArgs(p domain.Payment) cask.Args {
	return cask.Args{
		"id": p.ID(), "app": p.App, "customer": p.Customer, "purpose": string(p.Purpose), "flow": string(p.Flow),
		"amount": p.Amount, "currency": p.Currency, "status": string(p.Status), "description": p.Description,
		"reference": p.Reference, "metadata": cask.JSON[map[string]string]{V: orEmpty(p.Metadata)},
		"idempotency_key": p.IdempotencyKey, "request_hash": p.RequestHash, "success_url": p.SuccessURL,
		"cancel_url": p.CancelURL, "receipt_email": p.ReceiptEmail, "client_secret": p.ClientSecret,
		"checkout_url": p.CheckoutURL, "stripe_payment_intent": p.StripePaymentIntent,
		"stripe_checkout_session": p.StripeCheckoutSession, "stripe_charge": p.StripeCharge,
		"amount_refunded": p.AmountRefunded, "fee": p.Fee, "failure_code": p.FailureCode,
		"failure_message": p.FailureMessage, "disputed": p.Disputed, "created_at": p.CreatedAt, "updated_at": p.UpdatedAt,
		"succeeded_at": ptr(p.SucceededAt), "checked_at": ptr(p.CheckedAt),
		"provider": string(cmp.Or(p.Provider, domain.Stripe)), "provider_trade": p.ProviderTrade,
		"redirect_url": p.RedirectURL, "code_url": p.CodeURL, "jsapi": cask.JSON[*domain.JSAPIParams]{V: p.JSAPI},
		"client_ip": p.ClientIP, "payer_openid": p.PayerOpenID, "expires_at": ptr(p.ExpiresAt),
		"pack": p.Pack, "credit": p.Credit, "credit_currency": p.CreditCurrency,
		"order_string": p.OrderString, "wechat_app": cask.JSON[*domain.WeChatAppParams]{V: p.WeChatApp},
		"app_store_signed_at": ptr(p.AppStoreSignedAt),
		"version":             p.Version(), "next": p.Next(),
	}
}

func orEmpty(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

func deref(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return t.UTC()
}

func ptr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// SavePayment writes a payment in the transaction of ctx: a new one,
// whose version is zero, is inserted at version 1; one loaded is updated
// only where it still has the version it was loaded at, and moves to the
// next. A new payment of the app under the same idempotency key fails with
// cask.ErrConflict, and one changed since it was loaded with
// writ.ErrConflict. Once written, the payment's version moves on and the
// events it recorded go to the command of ctx, with writ.Track.
func (s *Store) SavePayment(ctx context.Context, p *domain.Payment) error {
	if err := s.collecting(ctx, "payment "+p.ID()); err != nil {
		return err
	}
	if p.Version() == 0 {
		if _, err := s.db.Exec(ctx, `INSERT INTO payments (`+paymentColumns+`) VALUES (@id, @app, @customer, @purpose, @flow,
			@amount, @currency, @status, @description, @reference, @metadata, @idempotency_key, @request_hash, @success_url,
			@cancel_url, @receipt_email, @client_secret, @checkout_url, @stripe_payment_intent, @stripe_checkout_session,
			@stripe_charge, @amount_refunded, @fee, @failure_code, @failure_message, @disputed, @created_at, @updated_at,
			@succeeded_at, @checked_at, @provider, @provider_trade, @redirect_url, @code_url, @jsapi, @client_ip,
			@payer_openid, @expires_at, @pack, @credit, @credit_currency, @next,
			@order_string, @wechat_app, @app_store_signed_at)`, paymentArgs(*p)); err != nil {
			return duplicate(err)
		}
		writ.Track(ctx, p)
		return nil
	}
	res, err := s.db.Exec(ctx, `UPDATE payments SET status = @status, client_secret = @client_secret,
		checkout_url = @checkout_url, stripe_payment_intent = @stripe_payment_intent,
		stripe_checkout_session = @stripe_checkout_session, stripe_charge = @stripe_charge,
		amount_refunded = @amount_refunded, fee = @fee, failure_code = @failure_code,
		failure_message = @failure_message, disputed = @disputed, updated_at = @updated_at,
		succeeded_at = @succeeded_at, checked_at = @checked_at, provider_trade = @provider_trade,
		redirect_url = @redirect_url, code_url = @code_url, jsapi = @jsapi,
		order_string = @order_string, wechat_app = @wechat_app, expires_at = @expires_at,
		app_store_signed_at = @app_store_signed_at, version = @next
		WHERE id = @id AND version = @version`, paymentArgs(*p))
	if err != nil {
		return errs.Wrap(err, "till: write payment")
	}
	n, err := res.RowsAffected()
	if err != nil {
		return errs.Wrap(err, "till: write payment")
	}
	if n == 0 {
		return writ.Conflict("payment", p.ID(), p.Version())
	}
	writ.Track(ctx, p)
	return nil
}

func (s *Store) onePayment(ctx context.Context, where string, args cask.Args, lock bool) (domain.Payment, error) {
	query := `SELECT ` + paymentColumns + ` FROM payments WHERE ` + where
	if lock {
		query += ` FOR UPDATE`
	}
	row, err := s.db.Get[paymentRow](ctx, query, args)
	if errors.Is(err, cask.ErrNotFound) {
		return domain.Payment{}, domain.Fail(domain.ErrNotFound, "", "payment where %s %v", where, args)
	}
	if err != nil {
		return domain.Payment{}, errs.Wrap(err, "till: read payment")
	}
	return row.payment(), nil
}

// Payment reads a payment, and locks it until the transaction ends when lock
// is set.
func (s *Store) Payment(ctx context.Context, id string, lock bool) (domain.Payment, error) {
	return s.onePayment(ctx, "id = @id", cask.Args{"id": id}, lock)
}

// PaymentByKey reads the payment of an app's idempotency key.
func (s *Store) PaymentByKey(ctx context.Context, app, key string, lock bool) (domain.Payment, error) {
	return s.onePayment(ctx, "app = @app AND idempotency_key = @key", cask.Args{"app": app, "key": key}, lock)
}

// PaymentByIntent reads the payment of a PaymentIntent.
func (s *Store) PaymentByIntent(ctx context.Context, intent string, lock bool) (domain.Payment, error) {
	return s.onePayment(ctx, "stripe_payment_intent = @pi", cask.Args{"pi": intent}, lock)
}

// PaymentBySession reads the payment of a Checkout Session.
func (s *Store) PaymentBySession(ctx context.Context, session string, lock bool) (domain.Payment, error) {
	return s.onePayment(ctx, "stripe_checkout_session = @cs", cask.Args{"cs": session}, lock)
}

// PaymentByCharge reads the payment of a charge.
func (s *Store) PaymentByCharge(ctx context.Context, charge string) (domain.Payment, error) {
	return s.onePayment(ctx, "stripe_charge = @ch", cask.Args{"ch": charge}, false)
}

// ListPayments lists payments, newest first.
func (s *Store) ListPayments(ctx context.Context, q payments.PaymentQuery) ([]domain.Payment, error) {
	query := `SELECT ` + paymentColumns + ` FROM payments WHERE app = @app`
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
	return s.payments(ctx, query+` ORDER BY created_at DESC, id DESC LIMIT @limit`, args)
}

func (s *Store) payments(ctx context.Context, query string, args cask.Args) ([]domain.Payment, error) {
	rows, err := s.db.List[paymentRow](ctx, query, args)
	if err != nil {
		return nil, errs.Wrap(err, "till: list payments")
	}
	out := make([]domain.Payment, len(rows))
	for i, r := range rows {
		out[i] = r.payment()
	}
	return out, nil
}

// PaymentsToCheck returns payments that are not final and were created
// after createdAfter, whose last look at Stripe is older than checkedBefore,
// oldest look first.
func (s *Store) PaymentsToCheck(ctx context.Context, checkedBefore, createdAfter time.Time, limit int) ([]domain.Payment, error) {
	return s.payments(ctx, `SELECT `+paymentColumns+` FROM payments
		WHERE status NOT IN ('succeeded', 'canceled') AND created_at > @created
		AND COALESCE(checked_at, created_at) < @checked
		ORDER BY COALESCE(checked_at, created_at) LIMIT @limit`,
		cask.Args{"created": createdAfter, "checked": checkedBefore, "limit": limit})
}

// PaymentsAbandoned returns payments that are not final and were created at
// or before createdBefore, whose last look is older than checkedBefore, oldest
// look first.
func (s *Store) PaymentsAbandoned(ctx context.Context, createdBefore, checkedBefore time.Time, limit int) ([]domain.Payment, error) {
	return s.payments(ctx, `SELECT `+paymentColumns+` FROM payments
		WHERE status NOT IN ('succeeded', 'canceled') AND created_at <= @created AND COALESCE(checked_at, created_at) < @checked
		ORDER BY COALESCE(checked_at, created_at) LIMIT @limit`,
		cask.Args{"created": createdBefore, "checked": checkedBefore, "limit": limit})
}

// PaymentsCreated returns the payments of a provider created in [from,
// to), oldest first.
func (s *Store) PaymentsCreated(ctx context.Context, provider domain.Provider, from, to time.Time) ([]domain.Payment, error) {
	return s.payments(ctx, `SELECT `+paymentColumns+` FROM payments
		WHERE provider = @provider AND created_at >= @from AND created_at < @to ORDER BY created_at, id`,
		cask.Args{"provider": string(provider), "from": from, "to": to})
}

// PaymentsSucceeded returns the payments that succeeded in [from, to).
func (s *Store) PaymentsSucceeded(ctx context.Context, from, to time.Time) ([]domain.Payment, error) {
	return s.payments(ctx, `SELECT `+paymentColumns+` FROM payments
		WHERE succeeded_at >= @from AND succeeded_at < @to ORDER BY succeeded_at`, cask.Args{"from": from, "to": to})
}
