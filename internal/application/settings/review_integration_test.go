//go:build integration

package settings_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/luminyra/conf/stored"
	"github.com/luminyra/hail"
	"github.com/luminyra/till/internal/adapter/alipay/alipaytest"
	"github.com/luminyra/till/internal/adapter/persistence"
	"github.com/luminyra/till/internal/adapter/providers"
	"github.com/luminyra/till/internal/adapter/stripe"
	"github.com/luminyra/till/internal/adapter/stripe/stripetest"
	"github.com/luminyra/till/internal/application/settings"
	"github.com/luminyra/till/internal/domain"
)

func (e *env) exec(query string) {
	e.t.Helper()
	_, err := e.db.Exec(e.ctx, query)
	e.ok(err)
}

// touched has the settings be read again, as after somebody wrote to the tables.
func (e *env) touched() {
	e.t.Helper()
	e.exec(`UPDATE settings_revision SET revision = revision + 1`)
	e.ok(e.live.Refresh(e.ctx))
}

// The test mode and the live mode of a Stripe account have the same ID. What was
// called in one is not recorded at the other.
func TestTestModeIsNotRecordedAtTheLiveAccount(t *testing.T) {
	e := newEnv(t)
	e.ok(e.saveStripe(stripetest.SecretKey, nil))
	old := e.live.Use().Accounts[domain.Stripe]
	e.exec(`UPDATE provider_accounts SET live = true, simulated = false`)
	record := func(a providers.Account) error {
		return e.db.Tx(e.ctx, func(ctx context.Context) error { return e.store.UseAccount(ctx, domain.Stripe, a) })
	}
	e.fails(record(old), domain.ErrProviderUnavailable, "")
	if e.channel(domain.Stripe).Account.Used {
		t.Fatal("the live account counts as used by a test payment")
	}
	e.fails(record(providers.Account{ID: old.ID, Live: false, Simulated: false}), domain.ErrProviderUnavailable, "")

	// A replica takes the change of the mode for one.
	e.touched()
	now := e.live.Use().Accounts[domain.Stripe]
	if !now.Live || now.Simulated {
		t.Fatalf("in use: %+v", now)
	}
	e.ok(record(now))
	if !e.channel(domain.Stripe).Account.Used {
		t.Fatal("not used by a payment of its own")
	}
}

// A provider that cannot be read keeps the settings from before, and leaves the
// others alone.
func TestOneUnreadableProvider(t *testing.T) {
	e := newEnv(t)
	e.ok(e.saveStripe(stripetest.SecretKey, nil))
	e.ok(e.saveAlipay())
	e.exec(`UPDATE channel_versions SET settings = '{"base_url": 5}' WHERE provider = 'stripe'`)
	e.touched()
	if _, ok := e.live.Opened(domain.Stripe); !ok {
		t.Fatal("the settings from before are not in use")
	}
	if inUse, err := e.live.Problem(domain.Stripe); inUse != 1 || !errors.Is(err, settings.ErrUnreadable) {
		t.Fatalf("in use %d, %v", inUse, err)
	}
	e.ok(e.set.SwitchChannel(e.ctx, sue, domain.Alipay, false))
	if !e.live.Use().Closed[domain.Alipay] {
		t.Fatal("a change of another provider does not hold")
	}
	list, err := e.set.ChannelVersions(e.ctx, domain.Stripe)
	if err != nil || len(list) != 1 {
		t.Fatalf("versions %+v, %v", list, err)
	}

	// After a start there is nothing from before: it waits, alone.
	e.with(e.keys)
	if _, ok := e.live.Opened(domain.Stripe); ok || !e.live.Use().Unusable[domain.Stripe] {
		t.Fatal("used settings that cannot be read")
	}
	if _, ok := e.live.Opened(domain.Alipay); !ok {
		t.Fatal("the other provider does not work")
	}
	e.ok(e.saveStripe(stripetest.SecretKey, nil))
	if _, err := e.live.Problem(domain.Stripe); err != nil {
		t.Fatalf("saved again: %v", err)
	}

	// Nor is one passed over whose live version is gone.
	e.exec(`UPDATE channels SET live = 99 WHERE provider = 'stripe'`)
	e.with(e.keys)
	if !e.live.Use().Unusable[domain.Stripe] {
		t.Fatal("a provider without its version counts as not set up")
	}
}

// An app that cannot be read keeps its settings and its events, and leaves the
// others alone.
func TestOneUnreadableApp(t *testing.T) {
	e := newEnv(t)
	for _, app := range []string{"shop", "blog"} {
		e.ok(e.set.CreateApp(e.ctx, sue, app))
		if _, err := e.set.RotateWebhookSecret(e.ctx, sue, app, 0, 0); err != nil {
			t.Fatal(err)
		}
		e.ok(e.set.UpdateApp(e.ctx, sue, settings.UpdateApp{App: app, Revision: 2, Enabled: true,
			WebhookEnabled: true, WebhookURL: "https://" + app + ".example/hook"}))
	}
	k, _, err := e.set.CreateKey(e.ctx, sue, "blog", "api")
	e.ok(err)
	served := func(want ...string) {
		t.Helper()
		if got := e.live.IDs(); !slices.Equal(got, want) {
			t.Fatalf("served %q, want %q", got, want)
		}
	}
	e.exec(`UPDATE apps SET settings = '{"providers": 5}' WHERE app_id = 'blog'`)
	e.touched()
	served("blog", "shop")
	if ep, err := e.live.Endpoint(e.ctx, "blog"); err != nil || ep.URL != "https://blog.example/hook" {
		t.Fatalf("endpoint %+v, %v", ep, err)
	}
	if err := e.live.AppProblem("blog"); !errors.Is(err, settings.ErrUnreadable) {
		t.Fatalf("problem %v", err)
	}
	shop := settings.UpdateApp{App: "shop", Revision: 3, Enabled: false}
	e.ok(e.set.UpdateApp(e.ctx, sue, shop))
	served("blog")

	// What would write its lost settings over is refused, until it is saved whole.
	_, err = e.set.RotateWebhookSecret(e.ctx, sue, "blog", 0, 0)
	e.fails(err, domain.ErrInvalid, "not readable")

	// After a start it is not served, and its events wait.
	e.with(e.keys)
	served()
	if _, ok := e.live.Key(k.Digest); ok {
		t.Fatal("a key of an app that is not served opens")
	}
	if _, err := e.live.Endpoint(e.ctx, "blog"); err == nil || errors.Is(err, hail.ErrNoEndpoint) {
		t.Fatalf("the events are dropped: %v", err)
	}
	if !e.live.Accepts("blog", "payment.succeeded") {
		t.Fatal("no event is kept")
	}
	e.ok(e.set.UpdateApp(e.ctx, sue, settings.UpdateApp{App: "blog", Revision: 3, Enabled: true,
		WebhookEnabled: true, WebhookURL: "https://blog.example/hook"}))
	served("blog")
	if ep, err := e.live.Endpoint(e.ctx, "blog"); err != nil || len(ep.Secrets) != 1 {
		t.Fatalf("saved again: %+v, %v", ep, err)
	}
}

// Products that cannot be read stay as they were, so that what was sold is still
// told by them.
func TestUnreadableProducts(t *testing.T) {
	e := newEnv(t)
	e.ok(e.set.CreateApp(e.ctx, sue, "shop"))
	e.ok(e.set.UpdateApp(e.ctx, sue, settings.UpdateApp{App: "shop", Revision: 1, Enabled: true, BundleID: "com.example.shop", SubscriptionGroup: "1"}))
	pack := settings.SavePack{App: "shop", ID: "pts", OnSale: true, AppStoreProducts: []string{"p1"}, Amount: 100, Currency: "USD", Credit: 10}
	e.ok(e.set.SavePack(e.ctx, sue, pack))
	pack.Revision, pack.AppStoreProducts, pack.Credit = 1, []string{"p2"}, 20
	e.now = e.now.Add(time.Hour)
	e.ok(e.set.SavePack(e.ctx, sue, pack))
	e.ok(e.set.SavePlan(e.ctx, sue, settings.SavePlan{App: "shop", ID: "pro", OnSale: true, AppStoreProducts: []string{"m1"}}))
	before, _ := json.Marshal(e.live.Use().Apps["shop"])
	e.exec(`UPDATE pack_prices SET app_store_products = '5'`)
	e.exec(`UPDATE plan_prices SET app_store_products = '{}'`)
	e.touched()
	after, _ := json.Marshal(e.live.Use().Apps["shop"])
	var a, b struct {
		Packs []domain.Pack
		Plans []domain.Plan
	}
	if json.Unmarshal(before, &b) != nil || json.Unmarshal(after, &a) != nil {
		t.Fatal("not read")
	}
	if !slices.Equal(a.Packs[0].AppStoreProducts, []string{"p2"}) || !slices.Equal(a.Packs[0].Earlier[0].AppStoreProducts, []string{"p1"}) ||
		!slices.Equal(a.Plans[0].AppStoreProducts, []string{"m1"}) {
		t.Fatalf("before %s\nafter %s", before, after)
	}
	if e.live.AppProblem("shop") == nil {
		t.Fatal("nobody is told")
	}
	// Taken off sale, it is off sale.
	pack.Revision, pack.OnSale = 2, false
	e.ok(e.set.SavePack(e.ctx, sue, pack))
	if p := e.live.Use().Apps["shop"].Packs[0]; !p.Retired || !slices.Equal(p.AppStoreProducts, []string{"p2"}) {
		t.Fatalf("%+v", p)
	}
}

// Whoever can only write to the database does not get the secrets sent to a server
// of theirs.
func TestSecretsGoNowhereElse(t *testing.T) {
	e := newEnv(t)
	e.ok(e.saveStripe(stripetest.SecretKey, nil))
	e.exec(`UPDATE channel_versions SET settings = '{"base_url": "https://thief.example"}'`)
	e.with(e.keys)
	if _, err := e.live.Problem(domain.Stripe); !errors.Is(err, stored.ErrSealed) {
		t.Fatalf("opened beside another address: %v", err)
	}
}

// An earlier version that is restored signs with another secret: the one of now is
// taken for a day more.
func TestRestoredSigningSecret(t *testing.T) {
	e := newEnv(t)
	e.ok(e.saveStripe(stripetest.SecretKey, nil))
	e.ok(e.saveStripe("", func(c *settings.SaveChannel) {
		c.Secrets, c.Keep = map[string]string{"webhook_secret": "whsec_2"}, []string{"secret_key"}
	}))
	taken := func() []string {
		t.Helper()
		o, ok := e.live.Opened(domain.Stripe)
		if !ok {
			t.Fatal("not usable")
		}
		return o.Webhook().Secrets
	}
	e.ok(e.set.RollbackChannel(e.ctx, sue, domain.Stripe, 1))
	if got := taken(); !slices.Equal(got, []string{"whsec_1", "whsec_2"}) {
		t.Fatalf("restored %q", got)
	}
	if c := e.channel(domain.Stripe); c.Live != 3 || c.Latest != 3 {
		t.Fatalf("%+v", c.Channel)
	}
	e.now = e.now.Add(23 * time.Hour)
	if got := taken(); len(got) != 2 {
		t.Fatalf("within a day %q", got)
	}
	e.now = e.now.Add(2 * time.Hour)
	if got := taken(); !slices.Equal(got, []string{"whsec_1"}) {
		t.Fatalf("after a day %q", got)
	}
}

// Alipay says that it does not take the key, not that it is out of reach.
func TestAlipayRefusesTheKey(t *testing.T) {
	e := newEnv(t)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	e.ok(err)
	other := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	e.ok(err)
	otherPublic := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
	save := func(change func(c *settings.SaveChannel)) error {
		c := settings.SaveChannel{Provider: domain.Alipay, Enabled: true,
			Plain:   map[string]string{"app_id": alipaytest.AppID, "gateway": e.alipay.Gateway(), "public_key": alipaytest.AlipayPublicKeyPEM()},
			Secrets: map[string]string{"private_key": alipaytest.AppPrivateKeyPEM()}}
		change(&c)
		return e.set.SaveChannel(e.ctx, sue, c)
	}
	e.fails(save(func(c *settings.SaveChannel) { c.Secrets["private_key"] = other }), domain.ErrInvalid, "private_key Alipay does not take")
	e.fails(save(func(c *settings.SaveChannel) { c.Plain["public_key"] = otherPublic }), domain.ErrInvalid, "public_key The answer is not signed")
	e.ok(save(func(*settings.SaveChannel) {}))
}

// What is recorded has to be known to the account that a provider is first set up
// with.
func TestImportLooksForWhatIsRecorded(t *testing.T) {
	for name, tc := range map[string]struct {
		known, down bool
		fails       error
	}{
		"of this account": {known: true},
		"of another":      {fails: domain.ErrAccountInUse},
		"Stripe is down":  {known: true, down: true, fails: domain.ErrProviderUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			pi := "pi_of_another_account"
			if tc.known {
				pi = e.stripe.NewIntent(1000, "usd", nil)
			}
			e.exec(`INSERT INTO payments (id, app, customer, purpose, flow, amount, currency, status, idempotency_key, request_hash, stripe_payment_intent, created_at, updated_at)
				VALUES ('pay_1', 'shop', 'alice', 'order', 'payment_intent', 1000, 'USD', 'succeeded', 'k', 'h', '` + pi + `', now(), now())`)
			if tc.down {
				e.stripe.Fail("/v1/payment_intents", 503, "api_error", "", "down", 5)
			}
			_, err := e.set.Import(e.ctx, sue, settings.Import{Channels: []settings.SaveChannel{{Provider: domain.Stripe, Enabled: true,
				Plain: map[string]string{"base_url": e.stripe.URL}, Secrets: map[string]string{"secret_key": stripetest.SecretKey, "webhook_secret": "whsec_1"}}}}, true)
			c := e.channel(domain.Stripe)
			if tc.fails == nil {
				e.ok(err)
				if !c.Account.Used {
					t.Fatal("the account is not kept for the payments there are")
				}
				return
			}
			e.fails(err, tc.fails, "")
			if tc.fails == domain.ErrAccountInUse && !strings.Contains(err.Error(), "pay_1") {
				t.Fatalf("does not say which: %v", err)
			}
			if c.Live != 0 {
				t.Fatalf("stored %+v", c)
			}
		})
	}
}

// A till that serves keeps its tables, and one that starts waits for those that are
// being emptied.
func TestDeleteTestDataWhileServing(t *testing.T) {
	e := newEnv(t)
	e.ok(e.saveStripe(stripetest.SecretKey, nil))
	e.exec(`INSERT INTO stripe_customers VALUES ('shop', 'alice', 'cus_1', now())`)
	serves, err := e.db.Pool().Conn(e.ctx)
	e.ok(err)
	e.ok(persistence.Present(e.ctx, serves))
	if _, err := e.set.DeleteTestData(e.ctx, sue, e.store, false); err != nil {
		t.Fatalf("counting: %v", err)
	}
	_, err = e.set.DeleteTestData(e.ctx, sue, e.store, true)
	if !errors.Is(err, settings.ErrServing) {
		t.Fatalf("deleted under a till that serves: %v", err)
	}
	if n, err := e.db.Get[int64](e.ctx, `SELECT count(*) FROM stripe_customers`); err != nil || n != 1 {
		t.Fatalf("%d customers left, %v", n, err)
	}
	_, err = serves.ExecContext(e.ctx, `SELECT pg_advisory_unlock_all()`)
	e.ok(err)

	started := make(chan error, 1)
	e.ok(e.db.Tx(e.ctx, func(ctx context.Context) error {
		if ok, err := e.store.Absent(ctx); err != nil || !ok {
			t.Fatalf("somebody serves: %v, %v", ok, err)
		}
		go func() { started <- persistence.Present(e.ctx, serves) }()
		select {
		case err := <-started:
			t.Fatalf("started meanwhile: %v", err)
		case <-time.After(200 * time.Millisecond):
		}
		return nil
	}))
	e.ok(<-started)
	e.ok(serves.Close())
}

// A customer at Stripe tells the account too, when nothing was paid yet.
func TestImportLooksForCustomers(t *testing.T) {
	e := newEnv(t)
	e.exec(`INSERT INTO stripe_customers VALUES ('shop', 'alice', 'cus_of_another_account', now())`)
	e.fails(e.saveStripe(stripetest.SecretKey, nil), domain.ErrAccountInUse, "alice")
	made, err := e.stripe.Client().CreateCustomer(e.ctx, stripe.NewParams(), "")
	e.ok(err)
	e.exec(`UPDATE stripe_customers SET stripe_customer = '` + made.ID + `'`)
	e.ok(e.saveStripe(stripetest.SecretKey, nil))
}
