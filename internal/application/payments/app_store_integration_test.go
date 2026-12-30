//go:build integration

package payments_test

import (
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/luminyra/book"
	"github.com/luminyra/cask/casktest"
	"github.com/luminyra/dove/outbox"
	"github.com/luminyra/hail"
	"github.com/luminyra/resil"
	"github.com/luminyra/till/event"
	"github.com/luminyra/till/internal/adapter/appstore"
	"github.com/luminyra/till/internal/adapter/appstore/appstoretest"
	"github.com/luminyra/till/internal/adapter/notify"
	"github.com/luminyra/till/internal/adapter/persistence"
	"github.com/luminyra/till/internal/adapter/persistence/migrations"
	"github.com/luminyra/till/internal/adapter/stripe/stripetest"
	"github.com/luminyra/till/internal/application/payments"
	"github.com/luminyra/till/internal/domain"
)

// apple is till with the App Store and Stripe.
type apple struct {
	*env
	store  *appstoretest.Server
	client *appstore.Client
}

func newApple(t *testing.T) *apple {
	t.Helper()
	db := casktest.Open(t, "TILL_TEST_DATABASE_URL", migrations.FS)
	clk := newClock(time.Now().UTC().Truncate(time.Second))
	fake := stripetest.New()
	t.Cleanup(fake.Close)
	fake.Now = clk.Now
	fake.AddPrice("price_pro", 1500, "usd", "month", 1)
	as := appstoretest.New()
	t.Cleanup(as.Close)
	as.Now = clk.Now
	cfg := as.Config()
	cfg.Retry = resil.Retry{Attempts: 1}
	client, err := appstore.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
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
	push := &pushes{}
	settings := payments.Settings{Stripe: fake.Client(), AppStore: client, Apps: map[string]payments.App{
		"shop": {AppStore: &payments.AppStoreApp{BundleID: appstoretest.BundleID, Group: appstoretest.Group},
			Plans: []domain.Plan{
				{ID: "pro", Name: "Pro", StripePrice: "price_pro", UserSelectable: true, AppStoreProducts: []string{"pro.month"}},
				{ID: "max", Name: "Max", AppStoreProducts: []string{"max.month"}},
			},
			Packs: []domain.Pack{
				{ID: "pts-100", Name: "100 points", Amount: 990, Currency: "USD", Credit: 100, CreditCurrency: "PTS", UserSelectable: true, AppStoreProducts: []string{"points.100"}},
			}},
		"other": {},
	}}
	svc := payments.New(payments.Deps{Store: st, Ledger: ledger, Settings: payments.Fixed(settings), Now: clk.Now,
		Commit: notify.Commit(db, notify.Events{Outbox: box, Publish: true, Prefix: event.DefaultSubjectPrefix, Webhooks: queue,
			HasWebhook: func(app string, _ event.Type) bool { return app == "shop" }}),
		Logger: slog.New(slog.DiscardHandler), Push: push}, payments.Config{})
	return &apple{env: &env{t: t, ctx: t.Context(), db: db, fake: fake, svc: svc, ledger: ledger, store: st, clock: clk, push: push}, store: as, client: client}
}

func (a *apple) token(c payments.Caller) string {
	a.t.Helper()
	acc, err := a.svc.AppStoreAccount(a.ctx, c, "")
	if err != nil {
		a.t.Fatal(err)
	}
	return acc.Token
}

// buy buys a pack in the app as a customer.
func (a *apple) buy(c payments.Caller) appstoretest.Transaction {
	return a.store.Buy(appstoretest.Purchase{Account: c.User, Product: "points.100", Token: a.token(c), Price: 12_990, Currency: "USD"})
}

func (a *apple) submit(c payments.Caller, id string) (payments.AppStoreResult, error) {
	return a.svc.SubmitAppStoreTransaction(a.ctx, c, "", a.store.Signed(id))
}

func (a *apple) submitted(c payments.Caller, id string) payments.AppStoreResult {
	a.t.Helper()
	r, err := a.submit(c, id)
	if err != nil {
		a.t.Fatalf("submit %s: %v", id, err)
	}
	return r
}

func (a *apple) notify(typ, id string) error {
	a.t.Helper()
	n, err := a.client.ParseNotification(a.ctx, a.store.Notification(typ, "", id, false))
	if err != nil {
		a.t.Fatal(err)
	}
	return a.svc.HandleAppStoreNotification(a.ctx, n)
}

func (a *apple) notified(typ, id string) {
	a.t.Helper()
	if err := a.notify(typ, id); err != nil {
		a.t.Fatalf("%s of %s: %v", typ, id, err)
	}
}

func (a *apple) points(c payments.Caller) int64 { return a.balance("credit:shop:" + c.User + ":PTS") }

func (a *apple) subscribe(c payments.Caller, product string, price int64) appstoretest.Transaction {
	return a.store.Subscribe(appstoretest.Purchase{Account: c.User, Product: product, Token: a.token(c), Price: price, Currency: "USD"})
}

// balanced checks that the credit in the ledger is that of the lots.
func (a *apple) lotsMatch(c payments.Caller) {
	a.t.Helper()
	b, err := a.svc.Balance(a.ctx, c, "", "PTS")
	if err != nil || b.Available != b.Granted+b.Purchased {
		a.t.Fatalf("lots and ledger differ: %+v, %v", b, err)
	}
}

func TestAppStorePack(t *testing.T) {
	a := newApple(t)
	acc, err := a.svc.AppStoreAccount(a.ctx, alice, "")
	if err != nil || acc.Token != a.token(alice) || acc.Token == a.token(bob) || len(acc.Packs) != 1 || len(acc.Plans) != 2 || acc.Environment != appstore.Sandbox {
		t.Fatalf("account: %+v, %v", acc, err)
	}
	tx := a.buy(alice)
	p := a.submitted(alice, tx.ID).Payment
	if p.Status != domain.Succeeded || p.Provider != domain.AppStore || p.Flow != domain.AppStoreFlow || p.Amount != 1299 || p.Currency != "USD" ||
		p.Pack != "pts-100" || p.Credit != 100 || p.ProviderTrade != tx.ID || p.Customer != "alice" || p.Purpose != domain.TopUp {
		t.Fatalf("payment: %+v", p)
	}
	check := func(what string) {
		t.Helper()
		want(t, what+": points", a.points(alice), 100)
		want(t, what+": sales", a.balance("sales:USD"), 1299)
		want(t, what+": appstore", a.balance("appstore:USD"), 1299)
		want(t, what+": fees", a.balance("fees:USD"), 0)
	}
	check("bought")
	a.lotsMatch(alice)
	want(t, "events", slices.Equal(a.events("shop"), []string{"payment.succeeded"}), true)
	pushed := a.push.take()
	want(t, "pushes", slices.Contains(pushed, "balance shop:alice PTS") && slices.Contains(pushed, "payment "+p.ID()+" succeeded"), true)

	// Handed in again, and told of by Apple, twice: the same payment.
	want(t, "again", a.submitted(alice, tx.ID).Payment.ID(), p.ID())
	a.notified("ONE_TIME_CHARGE", tx.ID)
	a.notified("ONE_TIME_CHARGE", tx.ID)
	check("again")
	want(t, "events after", len(a.events("shop")), 1)

	// Another's hands get nothing, nor learn whose it is.
	_, err = a.submit(bob, tx.ID)
	wantErr(t, "bob's", err, domain.ErrForbidden)
	if strings.Contains(err.Error(), "alice") {
		t.Errorf("the error names its owner: %v", err)
	}
	want(t, "bob", a.points(bob), 0)
	// A backend acts for a customer of the app.
	r, err := a.svc.SubmitAppStoreTransaction(a.ctx, backend, "alice", a.store.Signed(tx.ID))
	if err != nil || r.Payment.ID() != p.ID() {
		t.Fatalf("backend: %v", err)
	}
	_, err = a.svc.SubmitAppStoreTransaction(a.ctx, other, "alice", a.store.Signed(tx.ID))
	wantErr(t, "app without the App Store", err, domain.ErrUnsupported)
	_, err = a.svc.AppStoreAccount(a.ctx, alice, "bob")
	wantErr(t, "another's account", err, domain.ErrForbidden)

	// Two of a kind in one transaction.
	two := a.store.Buy(appstoretest.Purchase{Account: "alice", Product: "points.100", Token: strings.ToUpper(a.token(alice)), Price: 25_980, Currency: "USD", Quantity: 2})
	want(t, "credit of two", a.submitted(alice, two.ID).Payment.Credit, 200)
	want(t, "points of three", a.points(alice), 300)
	// Apple refunds, not till.
	_, err = a.svc.RefundPayment(a.ctx, backend, payments.RefundRequest{PaymentID: p.ID(), IdempotencyKey: "r"})
	wantErr(t, "refund", err, domain.ErrAppStoreManaged)
	_, err = a.svc.CancelPayment(a.ctx, alice, p.ID())
	wantErr(t, "cancel", err, domain.ErrNotCancelable)
}

// The client and Apple at once, many times over: one credit, its owner's.
func TestAppStorePackAtOnce(t *testing.T) {
	a := newApple(t)
	for range 5 {
		tx := a.buy(alice)
		signed := a.store.Signed(tx.ID)
		var wg sync.WaitGroup
		for i := range 12 {
			var n appstore.Notification
			if i%3 == 1 {
				var err error
				if n, err = a.client.ParseNotification(a.ctx, a.store.Notification("ONE_TIME_CHARGE", "", tx.ID, false)); err != nil {
					t.Fatal(err)
				}
			}
			wg.Go(func() {
				var err error
				switch i % 3 {
				case 0:
					_, err = a.svc.SubmitAppStoreTransaction(a.ctx, alice, "", signed)
				case 1:
					err = a.svc.HandleAppStoreNotification(a.ctx, n)
				default:
					if _, err = a.svc.SubmitAppStoreTransaction(a.ctx, bob, "", signed); errors.Is(err, domain.ErrForbidden) {
						err = nil
					} else if err == nil {
						err = errors.New("bob was given alice's purchase")
					}
				}
				if err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
	}
	want(t, "points", a.points(alice), 500)
	want(t, "bob", a.points(bob), 0)
	want(t, "sales", a.balance("sales:USD"), 5*1299)
	want(t, "events", len(a.events("shop")), 5)
	a.lotsMatch(alice)
}

func TestAppStoreRefunds(t *testing.T) {
	a := newApple(t)
	tx := a.buy(alice)
	p := a.submitted(alice, tx.ID).Payment
	refund := func(share int64) {
		t.Helper()
		a.clock.Add(time.Minute)
		if _, err := a.store.Refund(tx.ID, share); err != nil {
			t.Fatal(err)
		}
		a.notified("REFUND", tx.ID)
		a.notified("REFUND", tx.ID)
	}
	refund(40_000)
	want(t, "refunded in part", a.payment(p.ID()).AmountRefunded, 520)
	want(t, "points left", a.points(alice), 60)
	refund(100_000)
	want(t, "refunded", a.payment(p.ID()).AmountRefunded, 1299)
	want(t, "no points", a.points(alice), 0)
	want(t, "refunds", a.balance("refunds:USD"), 1299)
	want(t, "Apple's money", a.balance("appstore:USD"), 0)
	refunds, err := a.svc.Refunds(a.ctx, alice, p.ID())
	if err != nil || len(refunds) != 2 || !refunds[0].External || refunds[0].Credit+refunds[1].Credit != 100 {
		t.Fatalf("refunds: %+v, %v", refunds, err)
	}
	// Reversed after a dispute: everything is back, once.
	a.clock.Add(time.Minute)
	if _, err := a.store.ReverseRefund(tx.ID); err != nil {
		t.Fatal(err)
	}
	a.notified("REFUND_REVERSED", tx.ID)
	a.notified("REFUND_REVERSED", tx.ID)
	want(t, "reversed", a.payment(p.ID()).AmountRefunded, 0)
	want(t, "points back", a.points(alice), 100)
	want(t, "refunds undone", a.balance("refunds:USD"), 0)
	want(t, "Apple's money back", a.balance("appstore:USD"), 1299)
	a.lotsMatch(alice)
	refund(100_000)
	want(t, "refunded again", a.points(alice), 0)

	// The credit is spent already: Apple gave the money back all the same.
	spentTx := a.buy(alice)
	spent := a.submitted(alice, spentTx.ID).Payment
	if _, err := a.svc.Spend(a.ctx, backend, payments.SpendRequest{ID: "s1", Customer: "alice", Currency: "PTS", Amount: 70}); err != nil {
		t.Fatal(err)
	}
	a.clock.Add(time.Minute)
	if _, err := a.store.Refund(spentTx.ID, 100_000); err != nil {
		t.Fatal(err)
	}
	a.notified("REFUND", spentTx.ID)
	want(t, "refunded though spent", a.payment(spent.ID()).AmountRefunded, 1299)
	want(t, "what was left is taken back", a.points(alice), 0)
	a.lotsMatch(alice)
	a.clock.Add(time.Minute)
	if _, err := a.store.ReverseRefund(spentTx.ID); err != nil {
		t.Fatal(err)
	}
	a.notified("REFUND_REVERSED", spentTx.ID)
	want(t, "what was taken is given back", a.points(alice), 30)

	// A refund that till hears of before the purchase.
	early := a.buy(bob)
	a.clock.Add(time.Minute)
	if _, err := a.store.Refund(early.ID, 100_000); err != nil {
		t.Fatal(err)
	}
	a.notified("REFUND", early.ID)
	want(t, "bob's refund", a.points(bob), 0)
	want(t, "bob's handed in after", a.submitted(bob, early.ID).Payment.AmountRefunded, 1299)
	want(t, "bob's points", a.points(bob), 0)
}

func TestAppStoreRefuses(t *testing.T) {
	a := newApple(t)
	token := a.token(alice)
	buy := func(p appstoretest.Purchase) string {
		p.Account, p.Currency = "alice", "USD"
		return a.store.Buy(p).ID
	}
	unknown := buy(appstoretest.Purchase{Product: "points.999", Token: token, Price: 990})
	for name, c := range map[string]struct {
		id   string
		want error
	}{
		"no token":        {buy(appstoretest.Purchase{Product: "points.100", Price: 990}), domain.ErrForbidden},
		"a stranger's":    {buy(appstoretest.Purchase{Product: "points.100", Price: 990, Token: "6e0d1c6e-0000-4000-8000-000000000009"}), domain.ErrForbidden},
		"unknown product": {unknown, domain.ErrNotFound},
		"non-consumable":  {buy(appstoretest.Purchase{Product: "points.100", Token: token, Price: 990, Type: "Non-Consumable"}), domain.ErrUnsupported},
		"family's":        {buy(appstoretest.Purchase{Product: "points.100", Token: token, Price: 990, Ownership: "FAMILY_SHARED"}), domain.ErrUnsupported},
		"too many":        {buy(appstoretest.Purchase{Product: "points.100", Token: token, Price: 990, Quantity: 1001}), domain.ErrUnsupported},
		"another group":   {a.store.Subscribe(appstoretest.Purchase{Account: "alice", Product: "pro.month", Token: token, Price: 990, Currency: "USD", Group: "7"}).ID, domain.ErrUnsupported},
		"unknown plan":    {a.subscribe(bob, "gold.month", 990).ID, domain.ErrForbidden},
	} {
		if _, err := a.submit(alice, c.id); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	_, err := a.svc.SubmitAppStoreTransaction(a.ctx, alice, "", "a.b.c")
	wantErr(t, "not signed", err, domain.ErrInvalid)
	want(t, "points", a.points(alice), 0)
	want(t, "sales", a.balance("sales:USD"), 0)
	// Of nobody till knows: handled. Of a product that is not configured
	// yet: sent again until it is.
	a.notified("ONE_TIME_CHARGE", buy(appstoretest.Purchase{Product: "points.100", Price: 990}))
	wantErr(t, "unknown product", a.notify("ONE_TIME_CHARGE", unknown), domain.ErrNotFound)

	// Apple does not answer, or does not have it yet: try again.
	tx := a.buy(alice)
	a.store.Fail(500, 5000000, nil)
	_, err = a.submit(alice, tx.ID)
	wantErr(t, "App Store down", err, domain.ErrProviderUnavailable)
	a.store.Fail(404, 4040010, nil)
	_, err = a.submit(alice, tx.ID)
	wantErr(t, "not there yet", err, domain.ErrProviderUnavailable)
	a.store.Fail(401, 0, nil)
	_, err = a.submit(alice, tx.ID)
	wantErr(t, "the key is refused", err, domain.ErrProviderUnavailable)
	a.submitted(alice, tx.ID)
	want(t, "points at last", a.points(alice), 100)

	// Free by an offer: credit without a sale. Without a price: the same.
	free := buy(appstoretest.Purchase{Product: "points.100", Token: token, Price: 0})
	want(t, "free", a.submitted(alice, free).Payment.Amount, 0)
	odd := buy(appstoretest.Purchase{Product: "points.100", Token: token, Price: 5})
	if _, err := a.store.Change(odd, func(tx *appstoretest.Transaction) { tx.NoPrice = true }); err != nil {
		t.Fatal(err)
	}
	a.submitted(alice, odd)
	want(t, "points of the free", a.points(alice), 300)
	want(t, "sales of the free", a.balance("sales:USD"), 1299)
}

// A purchase and a refund that no notification told of.
func TestAppStoreMissedNotifications(t *testing.T) {
	a := newApple(t)
	check := func() {
		t.Helper()
		if _, err := a.svc.Check(a.ctx, 100); err != nil {
			t.Fatal(err)
		}
	}
	check()
	tx, odd := a.buy(alice), a.store.Buy(appstoretest.Purchase{Account: "x", Product: "points.999", Token: a.token(alice), Price: 1, Currency: "USD"})
	a.store.Notification("ONE_TIME_CHARGE", "", odd.ID, true)
	a.store.Notification("ONE_TIME_CHARGE", "", tx.ID, true)
	check()
	want(t, "looked too soon", a.points(alice), 0)
	a.clock.Add(11 * time.Minute)
	a.store.Fail(500, 0, nil)
	if _, err := a.svc.Check(a.ctx, 100); err == nil {
		t.Fatal("the App Store is down, and no error")
	}
	a.clock.Add(11 * time.Minute)
	check()
	want(t, "found", a.points(alice), 100)
	a.clock.Add(20 * 24 * time.Hour)
	if _, err := a.store.Refund(tx.ID, 100_000); err != nil {
		t.Fatal(err)
	}
	a.store.Notification("REFUND", "", tx.ID, true)
	a.clock.Add(11 * time.Minute)
	check()
	want(t, "refund found", a.points(alice), 0)

	// Without any notification, the reconciliation of the day finds it.
	tx = a.buy(alice)
	p := a.submitted(alice, tx.ID).Payment
	if _, err := a.store.Refund(tx.ID, 100_000); err != nil {
		t.Fatal(err)
	}
	a.clock.Add(time.Minute)
	r, err := a.svc.Reconcile(a.ctx, p.CreatedAt)
	if err != nil || r.Matched != 1 || r.Posted != 1 || len(r.Problems) != 0 {
		t.Fatalf("reconciled: %+v, %v", r, err)
	}
	want(t, "refund reconciled", a.payment(p.ID()).AmountRefunded, 1299)
	if r, err = a.svc.Reconcile(a.ctx, p.CreatedAt); err != nil || r.Posted != 0 {
		t.Fatalf("again: %+v, %v", r, err)
	}
	if _, err := a.store.Change(tx.ID, func(tx *appstoretest.Transaction) { tx.Price = 1 }); err != nil {
		t.Fatal(err)
	}
	if r, err = a.svc.Reconcile(a.ctx, p.CreatedAt); err != nil || len(r.Problems) != 1 || r.Problems[0].Kind != "amount_mismatch" {
		t.Fatalf("another amount: %+v, %v", r, err)
	}
}
