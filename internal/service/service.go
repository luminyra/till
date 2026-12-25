// Package service is what till does: it takes payments and refunds through
// Stripe, Alipay and WeChat Pay, records those made in the App Store, bills subscriptions through Stripe
// Billing, follows them to the end by webhook, notification and polling,
// posts every movement of money to the ledger, keeps customers' prepaid
// credit, reconciles the providers with the ledger each day, and tells
// customers' devices of changes.
package service

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/luminyra/book"
	"github.com/luminyra/cask"
	"github.com/luminyra/dove/outbox"
	"github.com/luminyra/hail"
	"github.com/luminyra/till/event"
	"github.com/luminyra/till/internal/appstore"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/provider"
	"github.com/luminyra/till/internal/store"
	"github.com/luminyra/till/internal/stripe"
	"github.com/luminyra/wake"
	"github.com/luminyra/writ"
)

// App is what till allows an app.
type App struct {
	// TopUpCurrencies are the currencies a signed-in user may top up their
	// credit in; empty turns user top-ups off.
	TopUpCurrencies []string
	// TopUpMin and TopUpMax bound a user's top-up; zero is no bound.
	TopUpMin, TopUpMax int64
	// Plans are the plans the app offers, unpriced: the service reads their
	// prices from Stripe.
	Plans []domain.Plan
	// Packs are the credit packs the app sells.
	Packs []domain.Pack
	// AppStore is the app in the App Store; nil for an app without one.
	AppStore *AppStoreApp
}

// Config configures the service.
type Config struct {
	Apps map[string]App
	// Currencies are the currencies payments may be made in; empty takes
	// any that Stripe takes.
	Currencies []string
	// PollAfter is how long a payment or refund that is not final goes
	// unheard of before till asks Stripe about it.
	PollAfter time.Duration
	// AbandonAfter is how old a payment that is not final gets before till
	// cancels it, and stops asking Stripe about it.
	AbandonAfter time.Duration
	// HoldTimeout is how long a held spend lasts when its request says
	// nothing.
	HoldTimeout time.Duration
	// TradeTimeout is how long a trade of Alipay or WeChat Pay may be paid,
	// its time_expire; till closes it after.
	TradeTimeout time.Duration
	// Bills are the providers whose daily bills the reconciliation reads.
	Bills []domain.Provider
}

// Metrics observes the service. Every method is called with the outcome,
// and a nil Metrics observes nothing.
type Metrics interface {
	PaymentCreated(ctx context.Context, app string, p domain.Purpose)
	PaymentSucceeded(ctx context.Context, app, currency string, amount int64)
	RefundSucceeded(ctx context.Context, app, currency string, amount int64)
	StripeEvent(ctx context.Context, typ, outcome string)
	// Notification observes a notification of Alipay, WeChat Pay or the App
	// Store.
	Notification(ctx context.Context, provider, outcome string)
	Reconciled(ctx context.Context, status string, problems int)
	// Closure observes a pass over what could still charge a deleted
	// customer.
	Closure(ctx context.Context, outcome string)
}

// Service is till's use cases. It is safe for concurrent use.
type Service struct {
	db     *cask.DB
	store  *store.Store
	ledger *book.Ledger
	// stripe is nil without a Stripe account.
	stripe *stripe.Client
	// appstore is nil without the App Store.
	appstore *appstore.Client
	channels map[domain.Provider]provider.Channel
	bills    map[domain.Provider]bool
	cfg      Config
	now      func() time.Time
	log      *slog.Logger
	metrics  Metrics
	push     Pusher
	audit    *wake.Recorder

	// reconciles are the days that operators asked to reconcile.
	reconciles chan reconcileRun
	// closures wakes RunClosures.
	closures chan struct{}

	cmd commands

	opened sync.Map // currencies whose merchant accounts are open
	prices sync.Map // Stripe prices of the plans, by ID
}

// Events says how the changes tell apps of them: each change stages its
// events, in its transaction, in the outbox and the webhooks' queue.
type Events struct {
	// Outbox stages the events that its relay publishes to NATS; nil
	// stages none, and runs the changes in a transaction of the database.
	Outbox *outbox.Outbox
	// Publish says whether the events go to NATS, on Prefix, the app and
	// the type.
	Publish bool
	Prefix  string
	// Webhooks queues the events of the apps whose webhook takes them, as
	// HasWebhook says; nil queues none.
	Webhooks   *hail.Queue
	HasWebhook func(app string, t event.Type) bool
}

// Deps are what the service uses.
type Deps struct {
	Store  *store.Store
	Ledger *book.Ledger
	// Stripe, when set, takes the payments of the Stripe flows and bills
	// the subscriptions.
	Stripe *stripe.Client
	// AppStore, when set, reads the purchases that customers make in the
	// apps that have an AppStore.
	AppStore *appstore.Client
	// Channels take the payments of the other providers' flows, one per
	// provider.
	Channels []provider.Channel
	Events   Events
	// Layers are the outermost layers of every command, such as otelwrit's
	// middleware.
	Layers  []writ.Layer
	Now     func() time.Time
	Logger  *slog.Logger
	Metrics Metrics
	// Push, when set, tells customers' devices of changes.
	Push Pusher
	// Audit keeps the audit trail of operators, on the database of Store.
	// Without one, only apps make changes.
	Audit *wake.Recorder
}

// New returns the service.
func New(d Deps, cfg Config) *Service {
	cfg.PollAfter = cmp.Or(cfg.PollAfter, 10*time.Minute)
	cfg.AbandonAfter = cmp.Or(cfg.AbandonAfter, 72*time.Hour)
	cfg.HoldTimeout = cmp.Or(cfg.HoldTimeout, time.Hour)
	cfg.TradeTimeout = cmp.Or(cfg.TradeTimeout, 2*time.Hour)
	now := d.Now
	if now == nil {
		now = time.Now
	}
	logger := d.Logger
	if logger == nil {
		logger = slog.Default()
	}
	metrics := d.Metrics
	if metrics == nil {
		metrics = noMetrics{}
	}
	channels := map[domain.Provider]provider.Channel{}
	for _, ch := range d.Channels {
		channels[ch.Provider()] = ch
	}
	s := &Service{db: d.Store.DB(), store: d.Store, ledger: d.Ledger, stripe: d.Stripe, appstore: d.AppStore, channels: channels, cfg: cfg,
		now: func() time.Time { return now().UTC().Truncate(time.Microsecond) }, log: logger, metrics: metrics, push: d.Push,
		audit: d.Audit, reconciles: make(chan reconcileRun, maxReconcileRuns), closures: make(chan struct{}, 1)}
	s.bills = map[domain.Provider]bool{}
	for _, p := range cfg.Bills {
		if channels[p] != nil {
			s.bills[p] = true
		}
	}
	s.buildCommands(d)
	return s
}

type noMetrics struct{}

func (noMetrics) PaymentCreated(context.Context, string, domain.Purpose)  {}
func (noMetrics) PaymentSucceeded(context.Context, string, string, int64) {}
func (noMetrics) RefundSucceeded(context.Context, string, string, int64)  {}
func (noMetrics) StripeEvent(context.Context, string, string)             {}
func (noMetrics) Notification(context.Context, string, string)            {}
func (noMetrics) Reconciled(context.Context, string, int)                 {}
func (noMetrics) Closure(context.Context, string)                         {}

// Caller is who calls: an app's backend, or one of its signed-in users.
type Caller struct {
	App string
	// User is the signed-in user's ID; empty for a backend.
	User string
	// Backend is true for a call with one of the app's till keys.
	Backend bool
	// ClientIP is a user's address as the gateway in front reported it in
	// the identity that it signed; empty for a backend and for a user who
	// calls with an access token. It replaces the client_ip that a user's
	// request names, which the user could choose.
	ClientIP string
}

func (c Caller) caller() Caller { return c }

// customer returns the customer a call acts for: any the backend names,
// or the user themselves.
func (c Caller) customer(named string) (string, error) {
	if c.Backend {
		if !domain.ValidKey(named) {
			return "", domain.Fail(domain.ErrInvalid, "customer_id is required: 1 to 128 letters, digits and ._:@/+=-", "customer %q", named)
		}
		return named, nil
	}
	if named != "" && named != c.User {
		return "", domain.Fail(domain.ErrForbidden, "A user acts for themselves alone.", "user %s named customer %s", c.User, named)
	}
	return c.User, nil
}

func (c Caller) backendOnly(what string) error {
	if !c.Backend {
		return domain.Fail(domain.ErrForbidden, "Only the app's backend may "+what+".", "user %s tried to %s", c.User, what)
	}
	return nil
}

// owns reports whether the caller may see a payment.
func (c Caller) owns(p domain.Payment) bool {
	return p.App == c.App && (c.Backend || p.Customer == c.User)
}

// openCurrency opens the merchant accounts of a currency, once per process.
// It runs outside any transaction, so that the accounts stay open whatever
// becomes of the caller's.
func (s *Service) openCurrency(ctx context.Context, currency string) error {
	if _, ok := s.opened.Load(currency); ok {
		return nil
	}
	for _, a := range domain.Accounts(currency) {
		if _, err := s.ledger.Open(ctx, a); err != nil {
			return err
		}
	}
	s.opened.Store(currency, true)
	return nil
}

// CreatePayment starts a payment, or returns the one the idempotency key
// started.
func (s *Service) CreatePayment(ctx context.Context, c Caller, r domain.PaymentRequest) (domain.Payment, error) {
	return s.cmd.createPayment.Handle(ctx, CreatePayment{Caller: c, Request: r})
}

func (s *Service) checkTopUp(app string, r domain.PaymentRequest) error {
	policy := s.cfg.Apps[app]
	switch {
	case r.Purpose != domain.TopUp:
		return domain.Fail(domain.ErrForbidden, "A user may only top up their credit; orders are created by the app's backend.", "user payment for %s", r.Purpose)
	case r.Pack != "":
		// applyPack let the user buy it.
	case !slices.Contains(policy.TopUpCurrencies, r.Currency):
		return domain.Fail(domain.ErrForbidden, "Top-ups in "+r.Currency+" are not open to users of this app.", "top-up in %s", r.Currency)
	case policy.TopUpMin > 0 && r.Amount < policy.TopUpMin, policy.TopUpMax > 0 && r.Amount > policy.TopUpMax:
		return domain.Fail(domain.ErrInvalid, "The top-up amount is outside what the app allows.", "top-up of %d", r.Amount)
	}
	return nil
}

// stripeKey is the Idempotency-Key of a request to Stripe about one of
// till's objects, so that a retry, from any replica, never makes another.
func stripeKey(parts ...string) string { return "till:" + strings.Join(parts, ":") }

// metadata returns the Stripe metadata of a payment: the app's, and till's
// own keys, by which webhooks find the payment.
func metadata(p domain.Payment) map[string]string {
	m := map[string]string{"till_payment": p.ID(), "till_app": p.App, "till_customer": p.Customer, "till_purpose": string(p.Purpose)}
	maps.Copy(m, p.Metadata)
	if p.Reference != "" {
		m["till_reference"] = p.Reference
	}
	return m
}

// submit creates the payment's PaymentIntent or Checkout Session at Stripe
// and records what the customer pays with.
func (s *Service) submit(ctx context.Context, p domain.Payment) (domain.Payment, error) {
	if trades(p) {
		return s.submitTrade(ctx, p)
	}
	if err := s.stripeOff(p); err != nil {
		return p, err
	}
	if p, err := s.refuseClosed(ctx, p); err != nil {
		return p, err
	}
	currency := strings.ToLower(p.Currency)
	switch p.Flow {
	case domain.CheckoutFlow:
		params := stripe.NewParams().Set("mode", "payment").
			Set("line_items[0][price_data][currency]", currency).
			Int("line_items[0][price_data][unit_amount]", p.Amount).
			Set("line_items[0][price_data][product_data][name]", cmp.Or(p.Description, "Payment")).
			Int("line_items[0][quantity]", 1).
			Set("success_url", p.SuccessURL).Set("cancel_url", p.CancelURL).
			Set("client_reference_id", p.ID()).Set("customer_email", p.ReceiptEmail).
			Set("payment_intent_data[description]", p.Description).
			Set("payment_intent_data[receipt_email]", p.ReceiptEmail).
			// The intent must collect the payment's own amount and
			// currency, which till checks, not a converted one.
			Set("adaptive_pricing[enabled]", "false").
			Metadata("metadata", metadata(p)).Metadata("payment_intent_data[metadata]", metadata(p))
		session, err := s.stripe.CreateCheckoutSession(ctx, params, stripeKey(p.ID(), "create"))
		if err != nil {
			return s.submitFailed(ctx, p, err)
		}
		return s.applySession(ctx, session)
	default:
		params := stripe.NewParams().Int("amount", p.Amount).Set("currency", currency).
			Set("automatic_payment_methods[enabled]", "true").
			Set("description", p.Description).Set("receipt_email", p.ReceiptEmail).
			Metadata("metadata", metadata(p))
		pi, err := s.stripe.CreatePaymentIntent(ctx, params, stripeKey(p.ID(), "create"))
		if err != nil {
			return s.submitFailed(ctx, p, err)
		}
		return s.applyIntent(ctx, pi)
	}
}

// refuseClosed fails for a payment of a deleted customer that has not reached
// its provider, and cancels it.
func (s *Service) refuseClosed(ctx context.Context, p domain.Payment) (domain.Payment, error) {
	closed := s.notClosed(ctx, p.App, p.Customer)
	if !errors.Is(closed, domain.ErrCustomerDeleted) {
		return p, closed
	}
	canceled, err := s.cmd.cancelPending.Handle(ctx, CancelPending{Payment: p.ID()})
	if err != nil {
		return p, err
	}
	return canceled, closed
}

// submitFailed handles a payment that Stripe did not take: one it refused
// is canceled; for one it may take later, the caller tries again with the
// same key, or the poller does.
func (s *Service) submitFailed(ctx context.Context, p domain.Payment, err error) (domain.Payment, error) {
	var se *stripe.Error
	if !errors.As(err, &se) || se.Temporary() {
		s.log.WarnContext(ctx, "Stripe did not answer", slog.String("payment", p.ID()), slog.Any("error", err))
		return p, domain.Fail(domain.ErrStripeUnavailable, "", "payment %s: %v", p.ID(), err)
	}
	rejected, err := s.cmd.rejectPayment.Handle(ctx, RejectPayment{Payment: p.ID(), Code: cmp.Or(se.Code, se.Type), Message: se.Message})
	if err != nil {
		return p, err
	}
	p = rejected
	return p, domain.Fail(domain.ErrStripeRejected, "Stripe refused the payment: "+se.Message, "payment %s: %v", p.ID(), se)
}

// Payment returns a payment the caller may see.
func (s *Service) Payment(ctx context.Context, c Caller, id string) (domain.Payment, error) {
	p, err := s.store.Payment(ctx, id, false)
	if err != nil {
		return domain.Payment{}, err
	}
	if !c.owns(p) {
		return domain.Payment{}, domain.Fail(domain.ErrNotFound, "", "payment %s of another caller", id)
	}
	return p, nil
}

// ListPayments lists the payments a caller may see, newest first.
func (s *Service) ListPayments(ctx context.Context, c Caller, q store.PaymentQuery) ([]domain.Payment, error) {
	q.App = c.App
	if !c.Backend {
		if q.Customer != "" && q.Customer != c.User {
			return nil, domain.Fail(domain.ErrForbidden, "A user sees their own payments alone.", "user %s listed %s", c.User, q.Customer)
		}
		q.Customer = c.User
	}
	return s.store.ListPayments(ctx, q)
}

// CancelPayment cancels a payment that has not succeeded.
func (s *Service) CancelPayment(ctx context.Context, c Caller, id string) (domain.Payment, error) {
	return s.cmd.cancelPayment.Handle(ctx, CancelPayment{Caller: c, Payment: id})
}

func (s *Service) cancel(ctx context.Context, p domain.Payment) (domain.Payment, error) {
	switch {
	case p.Status == domain.Canceled:
		return p, nil
	case p.Status == domain.Succeeded:
		return p, domain.Fail(domain.ErrNotCancelable, "", "payment %s succeeded", p.ID())
	case trades(p) && p.Status != domain.Pending:
		ch, err := s.channel(p)
		if err != nil {
			return p, err
		}
		return s.cancelOutcome(s.closeTrade(ctx, ch, p))
	case (p.StripePaymentIntent != "" || p.StripeCheckoutSession != "") && s.stripe == nil:
		return p, s.stripeOff(p)
	case p.StripePaymentIntent != "" && p.Flow == domain.IntentFlow:
		// Canceling is idempotent, so a retry needs no key; a key would
		// replay a failure of Stripe's for a day.
		pi, err := s.stripe.CancelPaymentIntent(ctx, p.StripePaymentIntent, "")
		if err != nil {
			// The intent may have moved on, as when the customer just paid:
			// what Stripe says now decides.
			if pi, err = s.stripe.PaymentIntent(ctx, p.StripePaymentIntent); err != nil {
				return p, domain.Fail(domain.ErrStripeUnavailable, "", "cancel %s: %v", p.ID(), err)
			}
		}
		return s.cancelOutcome(s.applyIntent(ctx, pi))
	case p.StripeCheckoutSession != "":
		session, err := s.stripe.ExpireCheckoutSession(ctx, p.StripeCheckoutSession, "")
		if err != nil {
			if session, err = s.stripe.CheckoutSession(ctx, p.StripeCheckoutSession); err != nil {
				return p, domain.Fail(domain.ErrStripeUnavailable, "", "cancel %s: %v", p.ID(), err)
			}
		}
		return s.cancelOutcome(s.applySession(ctx, session))
	}
	// Not at the provider yet: cancel it here. A submit that races this
	// one finds it canceled and cancels what it made.
	canceled, err := s.cmd.cancelPending.Handle(ctx, CancelPending{Payment: p.ID()})
	if err != nil {
		return p, err
	}
	p = canceled
	if !p.Status.Final() {
		// Submitted meanwhile: cancel it at the provider.
		return s.cancel(ctx, p)
	}
	return s.cancelOutcome(p, nil)
}

func (s *Service) cancelOutcome(p domain.Payment, err error) (domain.Payment, error) {
	if err == nil && p.Status == domain.Succeeded {
		return p, domain.Fail(domain.ErrNotCancelable, "", "payment %s succeeded", p.ID())
	}
	return p, err
}
