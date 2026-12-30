//go:build integration

package payments_test

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/luminyra/book"
	"github.com/luminyra/cask"
	"github.com/luminyra/cask/casktest"
	"github.com/luminyra/dove/outbox"
	"github.com/luminyra/hail"
	"github.com/luminyra/till/event"
	"github.com/luminyra/till/internal/adapter/notify"
	"github.com/luminyra/till/internal/adapter/persistence"
	"github.com/luminyra/till/internal/adapter/persistence/migrations"
	"github.com/luminyra/till/internal/adapter/stripe"
	"github.com/luminyra/till/internal/adapter/stripe/stripetest"
	"github.com/luminyra/till/internal/application/payments"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/wake"
	"github.com/luminyra/writ"
)

// clock is a settable clock, shared by till and the fake Stripe.
type clock struct{ ns atomic.Int64 }

func (c *clock) Now() time.Time      { return time.Unix(0, c.ns.Load()).UTC() }
func (c *clock) Add(d time.Duration) { c.ns.Add(int64(d)) }
func (c *clock) Set(t time.Time)     { c.ns.Store(t.UnixNano()) }
func newClock(t time.Time) *clock    { c := &clock{}; c.Set(t); return c }

var (
	backend = payments.Caller{App: "shop", Backend: true}
	alice   = payments.Caller{App: "shop", User: "alice"}
	bob     = payments.Caller{App: "shop", User: "bob"}
	other   = payments.Caller{App: "other", Backend: true}
)

type env struct {
	t      *testing.T
	ctx    context.Context
	db     *cask.DB
	fake   *stripetest.Server
	svc    *payments.Service
	ledger *book.Ledger
	store  *persistence.Store
	clock  *clock
	push   *pushes
}

// pushes records what the service pushes.
type pushes struct {
	mu  sync.Mutex
	got []string
}

func (p *pushes) add(s string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.got = append(p.got, s)
}

func (p *pushes) Balance(app, customer, currency, transfer string) {
	p.add("balance " + app + ":" + customer + " " + currency)
}
func (p *pushes) Payment(pay domain.Payment) { p.add("payment " + pay.ID() + " " + string(pay.Status)) }
func (p *pushes) Subscription(s domain.Subscription) {
	p.add("subscription " + s.ID() + " " + string(s.Status))
}

// take returns the pushes since the last take.
func (p *pushes) take() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := p.got
	p.got = nil
	return out
}

func shopSettings(fake *stripetest.Server) payments.Settings {
	return payments.Settings{Stripe: fake.Client(), Apps: map[string]payments.App{"shop": {TopUpCurrencies: []string{"USD"}, TopUpMin: 500, TopUpMax: 50_000, Plans: []domain.Plan{
		{ID: "pro", Name: "Pro", StripePrice: "price_pro", UserSelectable: true},
		{ID: "team", Name: "Team", StripePrice: "price_team"},
		{ID: "euro", Name: "Euro", StripePrice: "price_euro", UserSelectable: true},
		{ID: "trial", Name: "Trial", StripePrice: "price_trial", TrialDays: 14, UserSelectable: true},
	}, Packs: []domain.Pack{
		{ID: "pts-100", Name: "100 points", Amount: 990, Currency: "USD", Credit: 100, CreditCurrency: "PTS", UserSelectable: true},
		{ID: "pts-staff", Name: "Staff points", Amount: 100, Currency: "USD", Credit: 1000, CreditCurrency: "PTS"},
	}}, "mall": {Plans: []domain.Plan{{ID: "pro", Name: "Pro", StripePrice: "price_pro", UserSelectable: true}}}, "other": {}}}
}

func newEnv(t *testing.T, layers ...writ.Layer) *env {
	t.Helper()
	return newEnvWith(t, func(fake *stripetest.Server) func() *payments.Settings { return payments.Fixed(shopSettings(fake)) }, layers...)
}

func newEnvWith(t *testing.T, settings func(*stripetest.Server) func() *payments.Settings, layers ...writ.Layer) *env {
	t.Helper()
	db := casktest.Open(t, "TILL_TEST_DATABASE_URL", migrations.FS)
	clk := newClock(time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC))
	fake := stripetest.New()
	t.Cleanup(fake.Close)
	fake.Now = clk.Now
	ledger, err := book.New(db, book.Config{Prefix: "book", Now: clk.Now})
	if err != nil {
		t.Fatal(err)
	}
	box, err := outbox.New(db.Pool(), outbox.Config{Table: "till_events", Dialect: outbox.Postgres})
	if err != nil {
		t.Fatal(err)
	}
	queue, err := hail.NewQueue(db.Pool(), hail.QueueConfig{Table: "till_webhooks", TxOf: db.TxOf})
	if err != nil {
		t.Fatal(err)
	}
	st := persistence.New(db).Strict()
	events := notify.Events{Outbox: box, Publish: true, Prefix: event.DefaultSubjectPrefix,
		Webhooks: queue, HasWebhook: func(app string, _ event.Type) bool { return app == "shop" }}
	fake.AddPrice("price_pro", 1500, "usd", "month", 1)
	fake.AddPrice("price_team", 4000, "usd", "month", 1)
	fake.AddPrice("price_euro", 1400, "eur", "month", 1)
	fake.AddPrice("price_trial", 900, "usd", "month", 1)
	push := &pushes{}
	trail, err := wake.NewSQL(db, wake.SQLConfig{})
	if err != nil {
		t.Fatal(err)
	}
	auditor, err := wake.New(trail, wake.Options{Now: clk.Now})
	if err != nil {
		t.Fatal(err)
	}
	svc := payments.New(payments.Deps{Store: st, Ledger: ledger, Settings: settings(fake), Commit: notify.Commit(db, events), Now: clk.Now,
		Logger: slog.New(slog.DiscardHandler), Push: push, Audit: auditor, Layers: layers}, payments.Config{})
	return &env{t: t, ctx: t.Context(), db: db, fake: fake, svc: svc, ledger: ledger, store: st, clock: clk, push: push}
}

func (e *env) order(c payments.Caller, key string, amount int64) domain.Payment {
	e.t.Helper()
	p, err := e.svc.CreatePayment(e.ctx, c, domain.PaymentRequest{Customer: "alice", Purpose: domain.Order, Amount: amount,
		Currency: "usd", IdempotencyKey: key, Description: "Order " + key, Metadata: map[string]string{"order": key}})
	if err != nil {
		e.t.Fatalf("create %s: %v", key, err)
	}
	return p
}

// deliver hands Stripe's event about id to till, as the webhook does.
func (e *env) deliver(eventType, id string) {
	e.t.Helper()
	ev, err := stripe.ParseEvent(e.fake.Event(eventType, id))
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.svc.HandleEvent(e.ctx, ev); err != nil {
		e.t.Fatalf("event %s about %s: %v", eventType, id, err)
	}
}

func (e *env) paid(c payments.Caller, key string, amount int64) domain.Payment {
	e.t.Helper()
	p := e.order(c, key, amount)
	e.fake.Pay(p.StripePaymentIntent, stripetest.CardVisa)
	e.deliver("payment_intent.succeeded", p.StripePaymentIntent)
	return e.payment(p.ID())
}

func (e *env) payment(id string) domain.Payment {
	e.t.Helper()
	p, err := e.store.Payment(e.ctx, id, false)
	if err != nil {
		e.t.Fatal(err)
	}
	return p
}

func (e *env) balance(account string) int64 {
	e.t.Helper()
	a, err := e.ledger.Account(e.ctx, account)
	if errors.Is(err, book.ErrNotFound) {
		return 0
	}
	if err != nil {
		e.t.Fatal(err)
	}
	return a.Balance()
}

// events returns the types of the events queued for the app's webhook.
func (e *env) events(app string) []string {
	e.t.Helper()
	var out []string
	rows, err := e.db.Pool().QueryContext(e.ctx, `SELECT event_type FROM till_webhooks WHERE tenant = $1 ORDER BY seq`, app)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

func (e *env) outboxCount() int {
	e.t.Helper()
	var n int
	if err := e.db.Pool().QueryRowContext(e.ctx, `SELECT count(*) FROM till_events`).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func want[T comparable](t *testing.T, what string, got, wanted T) {
	t.Helper()
	if got != wanted {
		t.Fatalf("%s = %v; want %v", what, got, wanted)
	}
}

func wantErr(t *testing.T, what string, err, kind error) {
	t.Helper()
	if !errors.Is(err, kind) {
		t.Fatalf("%s: %v; want %v", what, err, kind)
	}
}

func TestOrderPaid(t *testing.T) {
	e := newEnv(t)
	p := e.order(backend, "order-1", 2000)
	want(t, "status", p.Status, domain.RequiresPayment)
	if p.ClientSecret == "" || p.StripePaymentIntent == "" {
		t.Fatalf("created %+v", p)
	}
	intent := e.fake.Intent(p.StripePaymentIntent)
	want(t, "intent's till_payment", intent.Metadata["till_payment"], p.ID())
	want(t, "intent's order", intent.Metadata["order"], "order-1")
	// A retry returns the payment, without another intent.
	again := e.order(backend, "order-1", 2000)
	want(t, "retried ID", again.ID(), p.ID())
	want(t, "retried intent", again.StripePaymentIntent, p.StripePaymentIntent)
	// Another request under the key is refused.
	_, err := e.svc.CreatePayment(e.ctx, backend, domain.PaymentRequest{Customer: "alice", Purpose: domain.Order, Amount: 1,
		Currency: "USD", IdempotencyKey: "order-1"})
	wantErr(t, "other request under the key", err, domain.ErrConflict)

	e.fake.Pay(p.StripePaymentIntent, stripetest.CardVisa)
	e.clock.Add(time.Second)
	e.deliver("payment_intent.succeeded", p.StripePaymentIntent)
	got := e.payment(p.ID())
	fee := int64(2000*29/1000 + 30)
	want(t, "status", got.Status, domain.Succeeded)
	want(t, "fee", got.Fee, fee)
	want(t, "succeeded at", got.SucceededAt.Equal(e.clock.Now()), true)
	if got.StripeCharge == "" {
		t.Fatal("no charge")
	}
	want(t, "stripe balance", e.balance("stripe:USD"), 2000-fee)
	want(t, "sales", e.balance("sales:USD"), 2000)
	want(t, "fees", e.balance("fees:USD"), fee)
	// The same event again, or another about the intent, changes nothing.
	ev, _ := stripe.ParseEvent(e.fake.Event("payment_intent.succeeded", p.StripePaymentIntent))
	if err := e.svc.HandleEvent(e.ctx, ev); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.HandleEvent(e.ctx, ev); err != nil {
		t.Fatal(err)
	}
	e.deliver("charge.succeeded", got.StripeCharge)
	want(t, "sales after redelivery", e.balance("sales:USD"), 2000)
	want(t, "events", slices.Equal(e.events("shop"), []string{"payment.succeeded"}), true)
	want(t, "outbox", e.outboxCount(), 1)
	_, err = e.svc.CancelPayment(e.ctx, backend, p.ID())
	wantErr(t, "cancel a paid payment", err, domain.ErrNotCancelable)
}

// TestVersions checks that a payment is written only at the version it
// was read at, and that its events commit with it: a write that loses the
// race stages nothing.
func TestVersions(t *testing.T) {
	e := newEnv(t)
	p := e.order(backend, "order-1", 2000)
	if p.Version() != 2 {
		t.Fatalf("version %d after create and submit", p.Version())
	}
	// The env's store is strict; this one saves outside a command.
	loose := persistence.New(e.db)
	err := e.db.Tx(e.ctx, func(ctx context.Context) error { return e.store.SavePayment(ctx, new(e.payment(p.ID()))) })
	want(t, "strict save outside a command", err != nil, true)
	stale, fresh := e.payment(p.ID()), e.payment(p.ID())
	fresh.Tell(event.PaymentFailed, e.clock.Now())
	if err := e.db.Tx(e.ctx, func(ctx context.Context) error { return loose.SavePayment(ctx, &fresh) }); err != nil {
		t.Fatal(err)
	}
	stale.Status = domain.Canceled
	stale.Tell(event.PaymentCanceled, e.clock.Now())
	err = e.db.Tx(e.ctx, func(ctx context.Context) error { return loose.SavePayment(ctx, &stale) })
	if !errors.Is(err, writ.ErrConflict) {
		t.Fatalf("stale write %v", err)
	}
	if got := e.payment(p.ID()); got.Version() != 3 || got.Status != domain.RequiresPayment {
		t.Fatalf("payment %+v", got)
	}
	// Saved outside a command, events go nowhere; inside one, they go to
	// the outbox and the webhook with the change.
	want(t, "outbox", e.outboxCount(), 0)
	e.fake.Pay(p.StripePaymentIntent, stripetest.CardVisa)
	e.deliver("payment_intent.succeeded", p.StripePaymentIntent)
	want(t, "events", slices.Equal(e.events("shop"), []string{"payment.succeeded"}), true)
	want(t, "outbox", e.outboxCount(), 1)
	want(t, "version", e.payment(p.ID()).Version(), int64(4))
}

func TestAccess(t *testing.T) {
	e := newEnv(t)
	p := e.order(backend, "order-1", 2000)
	if _, err := e.svc.Payment(e.ctx, alice, p.ID()); err != nil {
		t.Fatalf("the customer reads her payment: %v", err)
	}
	_, err := e.svc.Payment(e.ctx, bob, p.ID())
	wantErr(t, "another user", err, domain.ErrNotFound)
	_, err = e.svc.Payment(e.ctx, other, p.ID())
	wantErr(t, "another app", err, domain.ErrNotFound)
	_, err = e.svc.CreatePayment(e.ctx, alice, domain.PaymentRequest{Purpose: domain.Order, Amount: 100, Currency: "USD", IdempotencyKey: "k"})
	wantErr(t, "a user's order", err, domain.ErrForbidden)
	_, err = e.svc.CreatePayment(e.ctx, alice, domain.PaymentRequest{Customer: "bob", Purpose: domain.TopUp, Amount: 1000, Currency: "USD", IdempotencyKey: "k"})
	wantErr(t, "a top-up for another", err, domain.ErrForbidden)
	_, err = e.svc.CreatePayment(e.ctx, alice, domain.PaymentRequest{Purpose: domain.TopUp, Amount: 1000, Currency: "EUR", IdempotencyKey: "k"})
	wantErr(t, "a top-up in a closed currency", err, domain.ErrForbidden)
	_, err = e.svc.CreatePayment(e.ctx, alice, domain.PaymentRequest{Purpose: domain.TopUp, Amount: 100, Currency: "USD", IdempotencyKey: "k"})
	wantErr(t, "a top-up below the minimum", err, domain.ErrInvalid)
	_, err = e.svc.RefundPayment(e.ctx, alice, payments.RefundRequest{PaymentID: p.ID(), IdempotencyKey: "r"})
	wantErr(t, "a user's refund", err, domain.ErrForbidden)
	_, err = e.svc.Spend(e.ctx, alice, payments.SpendRequest{ID: "s", Currency: "USD", Amount: 1})
	wantErr(t, "a user's spend", err, domain.ErrForbidden)
	_, err = e.svc.Grant(e.ctx, alice, payments.GrantRequest{Customer: "", Currency: "USD", Amount: 1, Key: "g", Reason: ""})
	wantErr(t, "a user's grant", err, domain.ErrForbidden)
	_, err = e.svc.Balance(e.ctx, alice, "bob", "USD")
	wantErr(t, "another's balance", err, domain.ErrForbidden)
	_, err = e.svc.Balance(e.ctx, backend, "", "USD")
	wantErr(t, "a balance without a customer", err, domain.ErrInvalid)
	_, err = e.svc.Balance(e.ctx, alice, "", "dollars")
	wantErr(t, "a balance in no currency", err, domain.ErrInvalid)

	for i := range 5 {
		e.clock.Add(time.Second)
		e.order(backend, "more-"+string(rune('a'+i)), 100)
	}
	page, err := e.svc.ListPayments(e.ctx, backend, payments.PaymentQuery{Limit: 4})
	if err != nil || len(page) != 4 || page[0].IdempotencyKey != "more-e" {
		t.Fatalf("first page %v, %v", len(page), err)
	}
	last := page[3]
	rest, err := e.svc.ListPayments(e.ctx, backend, payments.PaymentQuery{Limit: 4, BeforeTime: last.CreatedAt, BeforeID: last.ID()})
	if err != nil || len(rest) != 2 || rest[1].ID() != p.ID() {
		t.Fatalf("second page %v, %v", len(rest), err)
	}
	mine, err := e.svc.ListPayments(e.ctx, alice, payments.PaymentQuery{Limit: 50, Status: domain.RequiresPayment})
	if err != nil || len(mine) != 6 {
		t.Fatalf("alice's %d, %v", len(mine), err)
	}
	none, err := e.svc.ListPayments(e.ctx, bob, payments.PaymentQuery{Limit: 50})
	if err != nil || len(none) != 0 {
		t.Fatalf("bob's %d, %v", len(none), err)
	}
	_, err = e.svc.ListPayments(e.ctx, bob, payments.PaymentQuery{Customer: "alice", Limit: 50})
	wantErr(t, "bob lists alice's", err, domain.ErrForbidden)
	if theirs, err := e.svc.ListPayments(e.ctx, other, payments.PaymentQuery{Limit: 50}); err != nil || len(theirs) != 0 {
		t.Fatalf("other app's %d, %v", len(theirs), err)
	}
}

func TestTopUpCheckoutAndCredit(t *testing.T) {
	e := newEnv(t)
	p, err := e.svc.CreatePayment(e.ctx, alice, domain.PaymentRequest{Purpose: domain.TopUp, Flow: domain.CheckoutFlow, Amount: 10_000,
		Currency: "USD", IdempotencyKey: "topup-1", SuccessURL: "https://shop.example/ok", CancelURL: "https://shop.example/no"})
	if err != nil {
		t.Fatal(err)
	}
	want(t, "status", p.Status, domain.RequiresPayment)
	want(t, "customer", p.Customer, "alice")
	if p.CheckoutURL == "" || p.StripeCheckoutSession == "" || p.ClientSecret != "" {
		t.Fatalf("checkout %+v", p)
	}
	piID := e.fake.Complete(p.StripeCheckoutSession, stripetest.CardVisa)
	e.deliver("checkout.session.completed", p.StripeCheckoutSession)
	got := e.payment(p.ID())
	want(t, "status", got.Status, domain.Succeeded)
	want(t, "intent", got.StripePaymentIntent, piID)
	b, err := e.svc.Balance(e.ctx, alice, "", "usd")
	if err != nil || b.Balance != 10_000 || b.Available != 10_000 {
		t.Fatalf("balance %+v, %v", b, err)
	}
	// The intent's own event changes nothing more.
	e.deliver("payment_intent.succeeded", piID)
	want(t, "credit", e.balance("credit:shop:alice:USD"), 10_000)

	// Spend: a hold, captured in part; a direct spend; a spend too large.
	s, err := e.svc.Spend(e.ctx, backend, payments.SpendRequest{ID: "job-1", Customer: "alice", Currency: "USD", Amount: 3000, Hold: true, Description: "GPU"})
	if err != nil || s.Status != domain.SpendHeld || s.ExpiresAt.IsZero() {
		t.Fatalf("hold %+v, %v", s, err)
	}
	b, _ = e.svc.Balance(e.ctx, backend, "alice", "USD")
	want(t, "available while held", b.Available, int64(7000))
	want(t, "held", b.Held, int64(3000))
	s, err = e.svc.CaptureSpend(e.ctx, backend, "job-1", 1200)
	if err != nil || s.Status != domain.SpendCaptured || s.CapturedAmount != 1200 {
		t.Fatalf("capture %+v, %v", s, err)
	}
	if again, err := e.svc.CaptureSpend(e.ctx, backend, "job-1", 1200); err != nil || again.CapturedAmount != 1200 {
		t.Fatalf("capture replay %+v, %v", again, err)
	}
	_, err = e.svc.CaptureSpend(e.ctx, backend, "job-1", 1)
	wantErr(t, "capture another amount", err, domain.ErrConflict)
	_, err = e.svc.ReleaseSpend(e.ctx, backend, "job-1")
	wantErr(t, "release a captured spend", err, domain.ErrSpendClosed)
	if s, err = e.svc.Spend(e.ctx, backend, payments.SpendRequest{ID: "msg-1", Customer: "alice", Currency: "USD", Amount: 800}); err != nil || s.Status != domain.SpendPosted {
		t.Fatalf("spend %+v, %v", s, err)
	}
	// The same spend again is a replay.
	if again, err := e.svc.Spend(e.ctx, backend, payments.SpendRequest{ID: "msg-1", Customer: "alice", Currency: "USD", Amount: 800}); err != nil || again.Amount != 800 {
		t.Fatalf("replay %+v, %v", again, err)
	}
	_, err = e.svc.Spend(e.ctx, backend, payments.SpendRequest{ID: "msg-1", Customer: "alice", Currency: "USD", Amount: 900})
	wantErr(t, "another spend under the ID", err, domain.ErrConflict)
	_, err = e.svc.Spend(e.ctx, backend, payments.SpendRequest{ID: "big", Customer: "alice", Currency: "USD", Amount: 8001})
	wantErr(t, "spend more than there is", err, domain.ErrInsufficientCredit)
	_, err = e.svc.Spend(e.ctx, backend, payments.SpendRequest{ID: "bad", Customer: "alice", Currency: "USD", Amount: 1, HoldTimeout: time.Hour})
	wantErr(t, "a timeout without a hold", err, domain.ErrInvalid)
	_, err = e.svc.GetSpend(e.ctx, backend, "nope")
	wantErr(t, "a spend that is not", err, domain.ErrNotFound)

	// A grant, once per key.
	b, err = e.svc.Grant(e.ctx, backend, payments.GrantRequest{Customer: "alice", Currency: "USD", Amount: 500, Key: "welcome", Reason: "welcome bonus"})
	if err != nil || b.Balance != 10_000-1200-800+500 {
		t.Fatalf("grant %+v, %v", b, err)
	}
	if _, err := e.svc.Grant(e.ctx, backend, payments.GrantRequest{Customer: "alice", Currency: "USD", Amount: 500, Key: "welcome", Reason: "welcome bonus"}); err != nil {
		t.Fatalf("grant replay: %v", err)
	}
	_, err = e.svc.Grant(e.ctx, backend, payments.GrantRequest{Customer: "alice", Currency: "USD", Amount: 600, Key: "welcome", Reason: ""})
	wantErr(t, "another grant under the key", err, domain.ErrConflict)
	want(t, "promotions", e.balance("promotions:USD"), 500)

	// A hold that times out returns the credit.
	if _, err := e.svc.Spend(e.ctx, backend, payments.SpendRequest{ID: "job-2", Customer: "alice", Currency: "USD", Amount: 2000, Hold: true, HoldTimeout: time.Minute}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Spend(e.ctx, backend, payments.SpendRequest{ID: "job-3", Customer: "alice", Currency: "USD", Amount: 100, Hold: true}); err != nil {
		t.Fatal(err)
	}
	if s, err := e.svc.ReleaseSpend(e.ctx, backend, "job-3"); err != nil || s.Status != domain.SpendReleased {
		t.Fatalf("release %+v, %v", s, err)
	}
	e.clock.Add(2 * time.Minute)
	if n, err := e.svc.ExpireHolds(e.ctx); err != nil || n != 1 {
		t.Fatalf("expired %d, %v", n, err)
	}
	if s, _ := e.svc.GetSpend(e.ctx, backend, "job-2"); s.Status != domain.SpendExpired {
		t.Fatalf("job-2 %+v", s)
	}
	b, _ = e.svc.Balance(e.ctx, alice, "", "USD")
	want(t, "balance", b.Balance, int64(8500))
	want(t, "available", b.Available, int64(8500))
	want(t, "usage", e.balance("usage:USD"), 2000)

	entries, err := e.svc.Entries(e.ctx, alice, "", "USD", 0, 3)
	if err != nil || len(entries) != 3 {
		t.Fatalf("entries %d, %v", len(entries), err)
	}
	all, err := e.svc.Entries(e.ctx, backend, "alice", "USD", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	first := all[len(all)-1]
	want(t, "first entry", first.Kind, domain.CodeTopUp)
	want(t, "first amount", first.Amount, int64(10_000))
	want(t, "first reference", first.Reference, p.ID())
	if grant := slices.IndexFunc(all, func(x payments.Entry) bool { return x.Kind == domain.CodeGrant }); grant < 0 || all[grant].Reference != "welcome" {
		t.Fatalf("grant entry in %+v", all)
	}
	older, err := e.svc.Entries(e.ctx, backend, "alice", "USD", entries[2].Seq, 100)
	if err != nil || len(older) != len(all)-3 {
		t.Fatalf("older %d, %v", len(older), err)
	}
	if none, err := e.svc.Entries(e.ctx, backend, "nobody", "USD", 0, 10); err != nil || len(none) != 0 {
		t.Fatalf("nobody's %v, %v", none, err)
	}
	if b, err := e.svc.Balance(e.ctx, backend, "nobody", "USD"); err != nil || b.Balance != 0 {
		t.Fatalf("nobody's balance %+v, %v", b, err)
	}
}

func TestRefunds(t *testing.T) {
	e := newEnv(t)
	p := e.paid(backend, "order-1", 5000)
	fee := p.Fee
	r, err := e.svc.RefundPayment(e.ctx, backend, payments.RefundRequest{PaymentID: p.ID(), Amount: 1000, Reason: "requested_by_customer", IdempotencyKey: "r1"})
	if err != nil || r.Status != domain.RefundSucceeded || r.StripeRefund == "" {
		t.Fatalf("refund %+v, %v", r, err)
	}
	// A retry returns it; another request under the key is refused.
	if again, err := e.svc.RefundPayment(e.ctx, backend, payments.RefundRequest{PaymentID: p.ID(), Amount: 1000, Reason: "requested_by_customer", IdempotencyKey: "r1"}); err != nil || again.ID != r.ID {
		t.Fatalf("replay %+v, %v", again, err)
	}
	_, err = e.svc.RefundPayment(e.ctx, backend, payments.RefundRequest{PaymentID: p.ID(), Amount: 999, IdempotencyKey: "r1"})
	wantErr(t, "another refund under the key", err, domain.ErrConflict)
	_, err = e.svc.RefundPayment(e.ctx, backend, payments.RefundRequest{PaymentID: p.ID(), Amount: 4001, IdempotencyKey: "r2"})
	wantErr(t, "too much", err, domain.ErrNotRefundable)
	_, err = e.svc.RefundPayment(e.ctx, backend, payments.RefundRequest{PaymentID: p.ID(), Reason: "because", IdempotencyKey: "r2"})
	wantErr(t, "a reason Stripe does not take", err, domain.ErrInvalid)
	// The refund's own event changes nothing.
	e.deliver("refund.created", r.StripeRefund)
	e.deliver("charge.refunded", p.StripeCharge)
	// The rest, by leaving out the amount.
	rest, err := e.svc.RefundPayment(e.ctx, backend, payments.RefundRequest{PaymentID: p.ID(), IdempotencyKey: "r2"})
	if err != nil || rest.Amount != 4000 || rest.Status != domain.RefundSucceeded {
		t.Fatalf("rest %+v, %v", rest, err)
	}
	got := e.payment(p.ID())
	want(t, "refunded", got.AmountRefunded, int64(5000))
	want(t, "stripe balance", e.balance("stripe:USD"), 5000-fee-5000)
	want(t, "refunds", e.balance("refunds:USD"), 5000)
	_, err = e.svc.RefundPayment(e.ctx, backend, payments.RefundRequest{PaymentID: p.ID(), IdempotencyKey: "r3"})
	wantErr(t, "nothing left", err, domain.ErrNotRefundable)
	list, err := e.svc.Refunds(e.ctx, alice, p.ID())
	if err != nil || len(list) != 2 {
		t.Fatalf("refunds %d, %v", len(list), err)
	}
	want(t, "events", slices.Equal(e.events("shop"), []string{"payment.succeeded", "refund.succeeded", "refund.succeeded"}), true)
	unpaid := e.order(backend, "order-2", 100)
	_, err = e.svc.RefundPayment(e.ctx, backend, payments.RefundRequest{PaymentID: unpaid.ID(), IdempotencyKey: "r4"})
	wantErr(t, "refund an unpaid payment", err, domain.ErrNotRefundable)
}

func TestConcurrentFullRefund(t *testing.T) {
	for _, tc := range []struct {
		name, key, reason string
		wantErr           error
	}{
		{"same request", "same", "", nil},
		{"same key with another reason", "same", "requested_by_customer", domain.ErrConflict},
		{"another key", "other", "", domain.ErrNotRefundable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Let both requests miss the key before either locks the payment.
			var arrived atomic.Int32
			both := make(chan struct{})
			e := newEnv(t, writ.Middleware(func(ctx context.Context, call writ.Call, next func(context.Context) error) error {
				if _, ok := call.Input.(payments.RequestRefund); ok {
					if arrived.Add(1) == 2 {
						close(both)
					}
					select {
					case <-both:
					case <-ctx.Done():
						return ctx.Err()
					}
				}
				return next(ctx)
			}))
			p := e.paid(backend, "order", 5000)
			reqs := [2]payments.RefundRequest{
				{PaymentID: p.ID(), IdempotencyKey: "same"},
				{PaymentID: p.ID(), IdempotencyKey: tc.key, Reason: tc.reason},
			}
			ctx, cancel := context.WithTimeout(e.ctx, 10*time.Second)
			defer cancel()
			var wg sync.WaitGroup
			var results [2]domain.Refund
			var errs [2]error
			for i := range reqs {
				wg.Go(func() {
					results[i], errs[i] = e.svc.RefundPayment(ctx, backend, reqs[i])
				})
			}
			wg.Wait()
			// Either request may win the lock.
			winner := 0
			if errs[0] != nil {
				winner = 1
			}
			if err := errs[winner]; err != nil {
				t.Fatalf("neither refund succeeded: %v", errs)
			}
			wantErr(t, "second request", errs[1-winner], tc.wantErr)
			if tc.wantErr == nil {
				want(t, "replayed ID", results[0].ID, results[1].ID)
			}
			refunds, err := e.store.Refunds(e.ctx, p.ID())
			if err != nil || len(refunds) != 1 || refunds[0].ID != results[winner].ID {
				t.Fatalf("returned %v, recorded %+v, %v", results, refunds, err)
			}
			var calls int
			for _, r := range e.fake.Requests() {
				if r.Path == "/v1/refunds" {
					calls++
				}
			}
			want(t, "calls to Stripe", calls, 1)
			want(t, "refunded", e.payment(p.ID()).AmountRefunded, p.Amount)
			want(t, "refunds in the ledger", e.balance("refunds:USD"), p.Amount)
			want(t, "events", slices.Equal(e.events("shop"), []string{"payment.succeeded", "refund.succeeded"}), true)
		})
	}
}

func TestTopUpRefund(t *testing.T) {
	e := newEnv(t)
	p, err := e.svc.CreatePayment(e.ctx, alice, domain.PaymentRequest{Purpose: domain.TopUp, Amount: 5000, Currency: "USD", IdempotencyKey: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	e.fake.Pay(p.StripePaymentIntent, stripetest.CardVisa)
	e.deliver("payment_intent.succeeded", p.StripePaymentIntent)
	if _, err := e.svc.Spend(e.ctx, backend, payments.SpendRequest{ID: "s1", Customer: "alice", Currency: "USD", Amount: 3000}); err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.RefundPayment(e.ctx, backend, payments.RefundRequest{PaymentID: p.ID(), IdempotencyKey: "r1"})
	wantErr(t, "refund spent credit", err, domain.ErrInsufficientCredit)

	// A refund Stripe settles later holds the credit meanwhile.
	e.fake.RefundStatus = "pending"
	r, err := e.svc.RefundPayment(e.ctx, backend, payments.RefundRequest{PaymentID: p.ID(), Amount: 1500, IdempotencyKey: "r2"})
	if err != nil || r.Status != domain.RefundPending {
		t.Fatalf("pending refund %+v, %v", r, err)
	}
	b, _ := e.svc.Balance(e.ctx, alice, "", "USD")
	want(t, "available while refunding", b.Available, int64(500))
	_, err = e.svc.RefundPayment(e.ctx, backend, payments.RefundRequest{PaymentID: p.ID(), Amount: 3600, IdempotencyKey: "r3"})
	wantErr(t, "more than is left besides the pending", err, domain.ErrNotRefundable)
	// Stripe fails it; the poller learns of it and gives the credit back.
	e.fake.SetRefund(r.StripeRefund, "failed", "expired_or_canceled_card")
	e.clock.Add(11 * time.Minute)
	if _, err := e.svc.Check(e.ctx, 100); err != nil {
		t.Fatal(err)
	}
	failed, _ := e.store.Refund(e.ctx, r.ID, false)
	want(t, "status", failed.Status, domain.RefundFailed)
	want(t, "reason", failed.FailureReason, "expired_or_canceled_card")
	b, _ = e.svc.Balance(e.ctx, alice, "", "USD")
	want(t, "available after failure", b.Available, int64(2000))

	// One that succeeds takes the credit for good.
	r, err = e.svc.RefundPayment(e.ctx, backend, payments.RefundRequest{PaymentID: p.ID(), Amount: 2000, IdempotencyKey: "r4"})
	if err != nil {
		t.Fatal(err)
	}
	e.fake.SetRefund(r.StripeRefund, "succeeded", "")
	e.deliver("refund.updated", r.StripeRefund)
	b, _ = e.svc.Balance(e.ctx, alice, "", "USD")
	want(t, "balance after refund", b.Balance, int64(0))
	want(t, "refunded", e.payment(p.ID()).AmountRefunded, int64(2000))
	want(t, "events", slices.Equal(e.events("shop"), []string{"payment.succeeded", "refund.failed", "refund.succeeded"}), true)
}

func TestDashboardRefund(t *testing.T) {
	e := newEnv(t)
	order := e.paid(backend, "order-1", 3000)
	re := e.fake.RefundDashboard(order.StripePaymentIntent, 1000)
	e.deliver("refund.created", re)
	e.deliver("refund.created", re)
	refunds, _ := e.svc.Refunds(e.ctx, backend, order.ID())
	if len(refunds) != 1 || !refunds[0].External || refunds[0].Status != domain.RefundSucceeded {
		t.Fatalf("refunds %+v", refunds)
	}
	want(t, "refunded", e.payment(order.ID()).AmountRefunded, int64(1000))

	// A top-up refunded in the dashboard takes back what is left of its credit;
	// what was spent is written off. Other credit stays.
	p, err := e.svc.CreatePayment(e.ctx, alice, domain.PaymentRequest{Purpose: domain.TopUp, Amount: 2000, Currency: "USD", IdempotencyKey: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	e.fake.Pay(p.StripePaymentIntent, stripetest.CardVisa)
	e.deliver("payment_intent.succeeded", p.StripePaymentIntent)
	if _, err := e.svc.Spend(e.ctx, backend, payments.SpendRequest{ID: "s1", Customer: "alice", Currency: "USD", Amount: 1500}); err != nil {
		t.Fatal(err)
	}
	second, err := e.svc.CreatePayment(e.ctx, alice, domain.PaymentRequest{Purpose: domain.TopUp, Amount: 700, Currency: "USD", IdempotencyKey: "t2"})
	if err != nil {
		t.Fatal(err)
	}
	e.fake.Pay(second.StripePaymentIntent, stripetest.CardVisa)
	e.deliver("payment_intent.succeeded", second.StripePaymentIntent)
	e.deliver("refund.created", e.fake.RefundDashboard(p.StripePaymentIntent, 300))
	want(t, "all of it was left", e.balance("credit:shop:alice:USD"), 200+700)
	want(t, "nothing written off", e.balance("adjustments:USD"), 0)
	e.deliver("refund.created", e.fake.RefundDashboard(p.StripePaymentIntent, 1000))
	want(t, "the rest taken back, and no other credit", e.balance("credit:shop:alice:USD"), 700)
	want(t, "the spent part written off", e.balance("adjustments:USD"), 800)
	e.deliver("refund.created", e.fake.RefundDashboard(p.StripePaymentIntent, 500))
	want(t, "nothing left to take", e.balance("credit:shop:alice:USD"), 700)
	want(t, "all written off", e.balance("adjustments:USD"), 1300)
	want(t, "money", e.balance("stripe:USD"), 2700-300-1000-500+3000-1000-fee(3000)-fee(2000)-fee(700))
	e.lotsAddUp()
}

// A Checkout Session that another integration of the account made does not take
// a payment over, whatever its client_reference_id says.
func TestSessionMustMatchPayment(t *testing.T) {
	e := newEnv(t)
	foreign := func(reference string, metadata map[string]string) string {
		cs, err := e.fake.Client().CreateCheckoutSession(e.ctx, stripe.NewParams().Set("mode", "payment").
			Set("line_items[0][price_data][currency]", "usd").Int("line_items[0][price_data][unit_amount]", 3000).
			Set("success_url", "https://elsewhere.example/ok").Set("client_reference_id", reference).Metadata("metadata", metadata), "")
		if err != nil {
			t.Fatal(err)
		}
		e.fake.Complete(cs.ID, stripetest.CardVisa)
		return cs.ID
	}
	open := e.order(backend, "order-1", 3000)
	checkout, err := e.svc.CreatePayment(e.ctx, backend, domain.PaymentRequest{Customer: "alice", Purpose: domain.Order, Flow: domain.CheckoutFlow,
		Amount: 3000, Currency: "USD", IdempotencyKey: "order-2", SuccessURL: "https://shop.example/ok"})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []domain.Payment{open, checkout} {
		for _, metadata := range []map[string]string{nil, {"till_payment": p.ID()}} {
			e.deliver("checkout.session.completed", foreign(p.ID(), metadata))
			got := e.payment(p.ID())
			want(t, "status", got.Status, domain.RequiresPayment)
			want(t, "session", got.StripeCheckoutSession, p.StripeCheckoutSession)
			want(t, "intent", got.StripePaymentIntent, p.StripePaymentIntent)
		}
	}
	want(t, "sales", e.balance("sales:USD"), 0)
	// Its own still pays it, when nothing but Stripe's answer names it.
	e.fake.Complete(checkout.StripeCheckoutSession, stripetest.CardVisa)
	e.deliver("checkout.session.completed", checkout.StripeCheckoutSession)
	want(t, "paid", e.payment(checkout.ID()).Status, domain.Succeeded)
	want(t, "sales", e.balance("sales:USD"), 3000)
}

// An intent posts a payment only for the amount and currency it asked for,
// and only when it is the payment's own intent.
func TestIntentMustMatchPayment(t *testing.T) {
	e := newEnv(t)

	// Another intent naming the payment in its metadata does not take it.
	p := e.order(backend, "order-1", 3000)
	other := e.fake.NewIntent(1, "usd", map[string]string{"till_payment": p.ID()})
	e.fake.Pay(other, stripetest.CardVisa)
	e.deliver("payment_intent.succeeded", other)
	got := e.payment(p.ID())
	want(t, "intent kept", got.StripePaymentIntent, p.StripePaymentIntent)
	want(t, "status", got.Status, domain.RequiresPayment)
	want(t, "sales", e.balance("sales:USD"), 0)

	// Its own intent, paid for another amount, is refused and posts nothing.
	e.fake.SetAmount(p.StripePaymentIntent, 1)
	e.fake.Pay(p.StripePaymentIntent, stripetest.CardVisa)
	ev, err := stripe.ParseEvent(e.fake.Event("payment_intent.succeeded", p.StripePaymentIntent))
	if err != nil {
		t.Fatal(err)
	}
	wantErr(t, "intent of another amount", e.svc.HandleEvent(e.ctx, ev), domain.ErrProviderRejected)
	want(t, "status after mismatch", e.payment(p.ID()).Status, domain.RequiresPayment)
	want(t, "sales after mismatch", e.balance("sales:USD"), 0)
}

func TestDeclinedAndCanceled(t *testing.T) {
	e := newEnv(t)
	p := e.order(backend, "order-1", 1000)
	e.fake.Pay(p.StripePaymentIntent, stripetest.CardDeclined)
	e.deliver("payment_intent.payment_failed", p.StripePaymentIntent)
	got := e.payment(p.ID())
	want(t, "status", got.Status, domain.RequiresPayment)
	want(t, "failure", got.FailureCode, "generic_decline")
	// Then 3-D Secure, then paid.
	e.fake.Pay(p.StripePaymentIntent, stripetest.CardThreeDS)
	e.deliver("payment_intent.requires_action", p.StripePaymentIntent)
	want(t, "status", e.payment(p.ID()).Status, domain.RequiresAction)
	e.fake.Pay(p.StripePaymentIntent, stripetest.CardVisa)
	e.deliver("payment_intent.succeeded", p.StripePaymentIntent)
	got = e.payment(p.ID())
	want(t, "status", got.Status, domain.Succeeded)
	want(t, "failure cleared", got.FailureCode, "")

	q := e.order(backend, "order-2", 1000)
	c, err := e.svc.CancelPayment(e.ctx, backend, q.ID())
	if err != nil || c.Status != domain.Canceled {
		t.Fatalf("cancel %+v, %v", c, err)
	}
	want(t, "intent", e.fake.Intent(q.StripePaymentIntent).Status, stripe.Canceled)
	if again, err := e.svc.CancelPayment(e.ctx, backend, q.ID()); err != nil || again.Status != domain.Canceled {
		t.Fatalf("cancel again %+v, %v", again, err)
	}
	// A late event of the old state changes nothing.
	e.deliver("payment_intent.created", q.StripePaymentIntent)
	want(t, "status", e.payment(q.ID()).Status, domain.Canceled)

	// A checkout canceled expires its session; one Stripe expired is
	// canceled by its event.
	cs, err := e.svc.CreatePayment(e.ctx, backend, domain.PaymentRequest{Customer: "alice", Purpose: domain.Order, Flow: domain.CheckoutFlow,
		Amount: 700, Currency: "USD", IdempotencyKey: "order-3", SuccessURL: "https://shop.example/ok"})
	if err != nil {
		t.Fatal(err)
	}
	if c, err := e.svc.CancelPayment(e.ctx, backend, cs.ID()); err != nil || c.Status != domain.Canceled {
		t.Fatalf("cancel checkout %+v, %v", c, err)
	}
	cs2, err := e.svc.CreatePayment(e.ctx, backend, domain.PaymentRequest{Customer: "alice", Purpose: domain.Order, Flow: domain.CheckoutFlow,
		Amount: 700, Currency: "USD", IdempotencyKey: "order-4", SuccessURL: "https://shop.example/ok"})
	if err != nil {
		t.Fatal(err)
	}
	e.fake.Expire(cs2.StripeCheckoutSession)
	e.deliver("checkout.session.expired", cs2.StripeCheckoutSession)
	want(t, "expired", e.payment(cs2.ID()).Status, domain.Canceled)
	want(t, "events", slices.Equal(e.events("shop"), []string{"payment.failed", "payment.succeeded", "payment.canceled", "payment.canceled", "payment.canceled"}), true)
}

func TestDispute(t *testing.T) {
	e := newEnv(t)
	p := e.paid(backend, "order-1", 4000)
	du := e.fake.Dispute(p.StripePaymentIntent)
	_ = du
	e.deliver("charge.dispute.created", "du_"+p.StripeCharge[3:])
	want(t, "disputed", e.payment(p.ID()).Disputed, true)
	e.deliver("charge.dispute.updated", "du_"+p.StripeCharge[3:])
	want(t, "events", slices.Equal(e.events("shop"), []string{"payment.succeeded", "payment.disputed"}), true)
	// Events about what till did not make are ignored.
	e.deliver("customer.created", "cus_1")
	e.deliver("charge.dispute.created", "du_unknown")
}

func TestStripeOutage(t *testing.T) {
	e := newEnv(t)
	e.fake.Fail("/v1/payment_intents", http.StatusServiceUnavailable, "api_error", "", "down", 3)
	_, err := e.svc.CreatePayment(e.ctx, backend, domain.PaymentRequest{Customer: "alice", Purpose: domain.Order, Amount: 900, Currency: "USD", IdempotencyKey: "o1"})
	wantErr(t, "Stripe down", err, domain.ErrStripeUnavailable)
	p, err := e.store.PaymentByKey(e.ctx, "shop", "o1", false)
	if err != nil || p.Status != domain.Pending {
		t.Fatalf("pending %+v, %v", p, err)
	}
	// The poller submits it once Stripe answers.
	e.clock.Add(11 * time.Minute)
	if n, err := e.svc.Check(e.ctx, 100); err != nil || n != 1 {
		t.Fatalf("check %d, %v", n, err)
	}
	p = e.payment(p.ID())
	want(t, "status", p.Status, domain.RequiresPayment)
	// Both attempts used one idempotency key.
	keys := map[string]bool{}
	for _, r := range e.fake.Requests() {
		if r.Method == http.MethodPost && r.Path == "/v1/payment_intents" {
			keys[r.IdempotencyKey] = true
		}
	}
	want(t, "keys", len(keys), 1)

	// A refusal cancels the payment.
	e.fake.Fail("/v1/payment_intents", http.StatusBadRequest, "invalid_request_error", "amount_too_small", "Amount must be at least $0.50 usd", 1)
	_, err = e.svc.CreatePayment(e.ctx, backend, domain.PaymentRequest{Customer: "alice", Purpose: domain.Order, Amount: 10, Currency: "USD", IdempotencyKey: "o2"})
	wantErr(t, "refused", err, domain.ErrStripeRejected)
	p, _ = e.store.PaymentByKey(e.ctx, "shop", "o2", false)
	want(t, "status", p.Status, domain.Canceled)
	want(t, "failure", p.FailureCode, "amount_too_small")

	// A refund Stripe cannot take now stays pending, then goes through.
	paid := e.paid(backend, "o3", 2500)
	e.fake.Fail("/v1/refunds", http.StatusInternalServerError, "api_error", "", "down", 3)
	r, err := e.svc.RefundPayment(e.ctx, backend, payments.RefundRequest{PaymentID: paid.ID(), IdempotencyKey: "r1"})
	if err != nil || r.Status != domain.RefundPending || r.StripeRefund != "" {
		t.Fatalf("refund during outage %+v, %v", r, err)
	}
	if again, err := e.svc.RefundPayment(e.ctx, backend, payments.RefundRequest{PaymentID: paid.ID(), IdempotencyKey: "r1"}); err != nil || again.Status != domain.RefundSucceeded {
		t.Fatalf("retried refund %+v, %v", again, err)
	}
	// A refused refund fails.
	e.fake.Fail("/v1/refunds", http.StatusBadRequest, "invalid_request_error", "charge_disputed", "disputed", 1)
	paid2 := e.paid(backend, "o4", 2500)
	r, err = e.svc.RefundPayment(e.ctx, backend, payments.RefundRequest{PaymentID: paid2.ID(), IdempotencyKey: "r2"})
	if err != nil || r.Status != domain.RefundFailed || r.FailureReason != "disputed" {
		t.Fatalf("refused refund %+v, %v", r, err)
	}
}

// A key that Stripe does not take, such as one that was rolled, says nothing
// of what it was asked for: all of it waits for the next key.
func TestKeyRefused(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		e := newEnv(t)
		paid := e.paid(backend, "paid", 2500)
		refuse := func(path string) {
			e.fake.Fail(path, status, "invalid_request_error", "api_key_expired", "Expired API Key provided", 1)
		}
		refuse("/v1/payment_intents")
		r := domain.PaymentRequest{Customer: "alice", Purpose: domain.Order, Amount: 900, Currency: "USD", IdempotencyKey: "o1"}
		_, err := e.svc.CreatePayment(e.ctx, backend, r)
		wantErr(t, "payment", err, domain.ErrStripeUnavailable)
		p, err := e.svc.CreatePayment(e.ctx, backend, r)
		if err != nil || p.Status != domain.RequiresPayment {
			t.Fatalf("payment with the next key %+v, %v", p, err)
		}

		refuse("/v1/refunds")
		ask := payments.RefundRequest{PaymentID: paid.ID(), IdempotencyKey: "r1"}
		if rf, err := e.svc.RefundPayment(e.ctx, backend, ask); err != nil || rf.Status != domain.RefundPending {
			t.Fatalf("refund %+v, %v", rf, err)
		}
		if rf, err := e.svc.RefundPayment(e.ctx, backend, ask); err != nil || rf.Status != domain.RefundSucceeded {
			t.Fatalf("refund with the next key %+v, %v", rf, err)
		}

		refuse("/v1/subscriptions")
		sub := domain.SubscriptionRequest{Customer: "alice", Plan: "pro", IdempotencyKey: "s1"}
		_, err = e.svc.CreateSubscription(e.ctx, backend, sub)
		wantErr(t, "subscription", err, domain.ErrStripeUnavailable)
		if got, err := e.svc.CreateSubscription(e.ctx, backend, sub); err != nil || got.Status != domain.SubIncomplete {
			t.Fatalf("subscription with the next key %+v, %v", got, err)
		}
	}
}

func TestAbandoned(t *testing.T) {
	e := newEnv(t)
	p := e.order(backend, "o1", 1000)
	cs, err := e.svc.CreatePayment(e.ctx, backend, domain.PaymentRequest{Customer: "alice", Purpose: domain.Order, Flow: domain.CheckoutFlow,
		Amount: 700, Currency: "USD", IdempotencyKey: "o2", SuccessURL: "https://shop.example/ok"})
	if err != nil {
		t.Fatal(err)
	}
	// Paid without a webhook: the poller notices.
	piID := e.fake.Complete(cs.StripeCheckoutSession, stripetest.CardVisa)
	e.clock.Add(11 * time.Minute)
	if _, err := e.svc.Check(e.ctx, 100); err != nil {
		t.Fatal(err)
	}
	got := e.payment(cs.ID())
	want(t, "polled", got.Status, domain.Succeeded)
	want(t, "intent", got.StripePaymentIntent, piID)
	want(t, "open", e.payment(p.ID()).Status, domain.RequiresPayment)
	e.clock.Add(73 * time.Hour)
	if _, err := e.svc.Check(e.ctx, 100); err != nil {
		t.Fatal(err)
	}
	want(t, "abandoned", e.payment(p.ID()).Status, domain.Canceled)
	want(t, "intent canceled", e.fake.Intent(p.StripePaymentIntent).Status, stripe.Canceled)
}

func TestConcurrentCreate(t *testing.T) {
	e := newEnv(t)
	var wg sync.WaitGroup
	ids := make([]string, 12)
	errs := make([]error, 12)
	for i := range ids {
		wg.Go(func() {
			p, err := e.svc.CreatePayment(e.ctx, backend, domain.PaymentRequest{Customer: "alice", Purpose: domain.Order, Amount: 1000,
				Currency: "USD", IdempotencyKey: "same"})
			ids[i], errs[i] = p.ID(), err
		})
	}
	wg.Wait()
	for i := range ids {
		if errs[i] != nil || ids[i] != ids[0] {
			t.Fatalf("request %d: %s, %v; want %s", i, ids[i], errs[i], ids[0])
		}
	}
	intents := map[string]bool{}
	for _, r := range e.fake.Requests() {
		if r.Path == "/v1/payment_intents" {
			intents[r.IdempotencyKey] = true
		}
	}
	want(t, "Stripe keys", len(intents), 1)

	// Concurrent spends never overdraw.
	if _, err := e.svc.Grant(e.ctx, backend, payments.GrantRequest{Customer: "bob", Currency: "USD", Amount: 1000, Key: "g", Reason: ""}); err != nil {
		t.Fatal(err)
	}
	var ok atomic.Int32
	for i := range 20 {
		wg.Go(func() {
			_, err := e.svc.Spend(e.ctx, backend, payments.SpendRequest{ID: "s" + string(rune('a'+i)), Customer: "bob", Currency: "USD", Amount: 100})
			if err == nil {
				ok.Add(1)
			} else if !errors.Is(err, domain.ErrInsufficientCredit) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	want(t, "spends", ok.Load(), int32(10))
	want(t, "balance", e.balance("credit:shop:bob:USD"), 0)
}

func TestReconcile(t *testing.T) {
	e := newEnv(t)
	day := e.clock.Now()
	order := e.paid(backend, "o1", 10_000)
	if _, err := e.svc.RefundPayment(e.ctx, backend, payments.RefundRequest{PaymentID: order.ID(), Amount: 2500, IdempotencyKey: "r1"}); err != nil {
		t.Fatal(err)
	}
	// Paid in a currency settled as another: the fee is not posted.
	eur := e.order(backend, "o2", 3000)
	e.fake.Pay(eur.StripePaymentIntent, stripetest.CardEUR)
	e.deliver("payment_intent.succeeded", eur.StripePaymentIntent)
	want(t, "fee of the converted payment", e.payment(eur.ID()).Fee, int64(0))
	// Paid, with the webhook lost: the poller has not run yet.
	lost := e.order(backend, "o3", 1000)
	e.fake.Pay(lost.StripePaymentIntent, stripetest.CardVisa)
	// Disputed and paid out.
	disputed := e.paid(backend, "o4", 2000)
	e.fake.Dispute(disputed.StripePaymentIntent)
	e.fake.Payout(5000, "usd")

	r, err := e.svc.Reconcile(e.ctx, day)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]int{}
	for _, p := range r.Problems {
		kinds[p.Kind]++
	}
	want(t, "status", r.Status, payments.ReconciledProblems)
	want(t, "transactions", r.Transactions, 7)
	want(t, "currency conversion", kinds["currency_conversion"], 1)
	want(t, "adjustment", kinds["adjustment"], 1)
	want(t, "problems", len(r.Problems), 2)
	// The payment whose webhook was lost was settled from its charge.
	want(t, "lost payment", e.payment(lost.ID()).Status, domain.Succeeded)
	want(t, "lost payment's fee", e.payment(lost.ID()).Fee, int64(1000*29/1000+30))
	want(t, "bank", e.balance("bank:USD"), 5000)
	want(t, "adjustments", e.balance("adjustments:USD"), 2000+1500)
	stripeBalance := e.balance("stripe:USD")

	// Again, after the poller ran: nothing is posted twice.
	e.clock.Add(11 * time.Minute)
	if _, err := e.svc.Check(e.ctx, 100); err != nil {
		t.Fatal(err)
	}
	r, err = e.svc.Reconcile(e.ctx, day)
	if err != nil {
		t.Fatal(err)
	}
	want(t, "problems after", len(r.Problems), 2)
	want(t, "stripe balance after", e.balance("stripe:USD"), stripeBalance)
	list, err := e.svc.Reconciliations(e.ctx, 10)
	if err != nil || len(list) != 1 || len(list[0].Problems) != 2 {
		t.Fatalf("reconciliations %+v, %v", list, err)
	}

	// A day with nothing is clean.
	empty, err := e.svc.Reconcile(e.ctx, day.AddDate(0, 0, -5))
	if err != nil || empty.Status != payments.ReconciledOK || empty.Transactions != 0 {
		t.Fatalf("empty day %+v, %v", empty, err)
	}

	// A fee that Stripe had not settled when the payment succeeded is
	// posted by the reconciliation.
	late := e.order(backend, "o5", 1000)
	e.fake.Unsettled = true
	e.fake.Pay(late.StripePaymentIntent, stripetest.CardVisa)
	e.deliver("payment_intent.succeeded", late.StripePaymentIntent)
	e.fake.Unsettled = false
	want(t, "fee before", e.payment(late.ID()).Fee, int64(0))
	fees := e.balance("fees:USD")
	if _, err := e.svc.Reconcile(e.ctx, day); err != nil {
		t.Fatal(err)
	}
	want(t, "fee after", e.payment(late.ID()).Fee, int64(1000*29/1000+30))
	want(t, "fees", e.balance("fees:USD"), fees+1000*29/1000+30)
}

func TestUnknownCharge(t *testing.T) {
	e := newEnv(t)
	day := e.clock.Now()
	// A PaymentIntent another integration made on the account.
	c := e.fake.Client()
	pi, err := c.CreatePaymentIntent(e.ctx, stripe.NewParams().Int("amount", 100).Set("currency", "usd"), "")
	if err != nil {
		t.Fatal(err)
	}
	e.fake.Pay(pi.ID, stripetest.CardVisa)
	e.deliver("payment_intent.succeeded", pi.ID)
	r, err := e.svc.Reconcile(e.ctx, day)
	if err != nil || len(r.Problems) != 1 || r.Problems[0].Kind != "unknown_charge" {
		t.Fatalf("reconcile %+v, %v", r, err)
	}
	if err := e.svc.PruneEvents(e.ctx, e.clock.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
}
