//go:build integration

package settings_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/luminyra/cask"
	"github.com/luminyra/cask/casktest"
	"github.com/luminyra/conf/stored"
	"github.com/luminyra/resil"
	"github.com/luminyra/seal/safe"
	"github.com/luminyra/till/internal/adapter/alipay/alipaytest"
	"github.com/luminyra/till/internal/adapter/appstore/appstoretest"
	"github.com/luminyra/till/internal/adapter/live"
	"github.com/luminyra/till/internal/adapter/persistence"
	"github.com/luminyra/till/internal/adapter/persistence/migrations"
	"github.com/luminyra/till/internal/adapter/providers"
	"github.com/luminyra/till/internal/adapter/stripe/stripetest"
	"github.com/luminyra/till/internal/application/settings"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/wake"
)

var sue = settings.Operator{ID: "sue", Name: "Sue"}

type env struct {
	t      *testing.T
	ctx    context.Context
	db     *cask.DB
	store  *persistence.Store
	set    *settings.Service
	live   *live.Settings
	stripe *stripetest.Server
	alipay *alipaytest.Server
	apple  *appstoretest.Server
	keys   *safe.Keyring
	logs   *bytes.Buffer
	now    time.Time
	// defaults are the rules of the configuration file.
	defaults domain.Rules
}

func ring(t *testing.T, c safe.Config) *safe.Keyring {
	t.Helper()
	k, err := c.Keyring()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, ctx: t.Context(), db: casktest.Open(t, "TILL_TEST_DATABASE_URL", migrations.FS), stripe: stripetest.New(),
		alipay: alipaytest.New(), apple: appstoretest.New(), logs: &bytes.Buffer{}, now: time.Now().UTC().Truncate(time.Second)}
	t.Cleanup(e.stripe.Close)
	t.Cleanup(e.alipay.Close)
	t.Cleanup(e.apple.Close)
	e.stripe.AddPrice("price_1", 1500, "usd", "month", 1)
	e.stripe.AddPrice("price_2", 1900, "usd", "month", 1)
	e.stripe.AddPrice("price_once", 100, "usd", "", 0)
	e.store = persistence.New(e.db)
	e.with(ring(t, safe.Config{Key: safe.GenerateKey()}))
	return e
}

// with starts till anew with keys.
func (e *env) with(keys *safe.Keyring) {
	e.t.Helper()
	known, err := providers.New(providers.Options{Allow: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}, PublicURL: "https://till.example", Simulated: e.store.Simulated(),
		Retry: func(string) resil.Retry { return resil.Retry{Attempts: 1} }, Now: func() time.Time { return e.now }})
	if err != nil {
		e.t.Fatal(err)
	}
	trail, err := wake.NewSQL(e.db, wake.SQLConfig{})
	if err != nil {
		e.t.Fatal(err)
	}
	audit, err := wake.New(trail, wake.Options{})
	if err != nil {
		e.t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(e.logs, nil))
	e.keys = keys
	e.live = live.New(live.Config{Source: e.store, Secrets: keys, Providers: known, ConsoleApp: "console", Defaults: e.defaults, Logger: logger, Now: func() time.Time { return e.now }})
	e.set = &settings.Service{Store: e.store, Secrets: keys, Providers: known.Settings(), ConsoleApp: "console", Defaults: e.defaults, Changed: e.live.Changed, Audit: audit,
		Logger: logger, Now: func() time.Time { return e.now }}
	if err := e.live.Refresh(e.ctx); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) ok(err error) {
	e.t.Helper()
	if err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) fails(err, kind error, says string) {
	e.t.Helper()
	if !errors.Is(err, kind) {
		e.t.Fatalf("%v; want %v", err, kind)
	}
	field, _ := domain.Field.Outer(err)
	if !strings.Contains(field+" "+err.Error(), says) {
		e.t.Fatalf("%s: %v; want %q", field, err, says)
	}
}

func (e *env) channel(p domain.Provider) settings.Configured {
	e.t.Helper()
	all, err := e.set.Everything(e.ctx)
	e.ok(err)
	c, _ := all.Find(p)
	return c
}

func (e *env) saveStripe(key string, change func(c *settings.SaveChannel)) error {
	c := settings.SaveChannel{Provider: domain.Stripe, Revision: e.channel(domain.Stripe).Revision, Enabled: true,
		Plain: map[string]string{"base_url": e.stripe.URL}, Secrets: map[string]string{"secret_key": key, "webhook_secret": "whsec_1"}}
	if change != nil {
		change(&c)
	}
	return e.set.SaveChannel(e.ctx, sue, c)
}

func (e *env) saveAlipay() error {
	return e.set.SaveChannel(e.ctx, sue, settings.SaveChannel{Provider: domain.Alipay, Enabled: true,
		Plain:   map[string]string{"app_id": alipaytest.AppID, "gateway": e.alipay.Gateway(), "public_key": alipaytest.AlipayPublicKeyPEM()},
		Secrets: map[string]string{"private_key": alipaytest.AppPrivateKeyPEM()}})
}

// use notes that something is recorded, as a payment does.
func (e *env) use(p domain.Provider, account string) error {
	return e.db.Tx(e.ctx, func(ctx context.Context) error {
		return e.store.UseAccount(ctx, p, providers.Account{ID: account, Simulated: true})
	})
}

func TestProvider(t *testing.T) {
	e := newEnv(t)
	// A key that Stripe does not take is not stored.
	e.fails(e.saveStripe("sk_test_wrong", nil), domain.ErrInvalid, "secret_key")
	if c := e.channel(domain.Stripe); c.Live != 0 {
		t.Fatalf("stored %+v", c)
	}
	e.stripe.Fail("/v1/account", 503, "api_error", "", "down", 1)
	e.fails(e.saveStripe(stripetest.SecretKey, nil), domain.ErrProviderUnavailable, "")
	e.ok(e.saveStripe(stripetest.SecretKey, nil))
	c := e.channel(domain.Stripe)
	if c.Account.ID != stripetest.AccountID || c.Account.Live || !c.Account.Simulated || c.Account.Used || c.Live != 1 || c.Version.CreatedBy != "Sue" {
		t.Fatalf("%+v", c)
	}
	if _, ok := e.live.Opened(domain.Stripe); !ok {
		t.Fatal("not in use at once")
	}

	// Saved again as it is, nothing changes; read before a change, it is refused.
	same := func(c *settings.SaveChannel) { c.Secrets, c.Keep = nil, []string{"secret_key", "webhook_secret"} }
	e.ok(e.saveStripe("", same))
	if again := e.channel(domain.Stripe); again.Revision != c.Revision {
		t.Fatalf("a version without a change: %+v", again)
	}
	e.ok(e.set.SwitchChannel(e.ctx, sue, domain.Stripe, false))
	if !e.live.Use().Closed[domain.Stripe] || e.live.Use().Stripe == nil {
		t.Fatal("turned off, it takes nothing new, and goes on with the rest")
	}
	e.fails(e.saveStripe("", func(x *settings.SaveChannel) { same(x); x.Revision = c.Revision }), domain.ErrSettingsChanged, "")
	e.ok(e.set.SwitchChannel(e.ctx, sue, domain.Stripe, true))

	// To another server, the stored secrets are not sent.
	e.fails(e.saveStripe("", func(c *settings.SaveChannel) { same(c); c.Plain["base_url"] = "https://stripe.example" }), domain.ErrInvalid, "Enter this secret again")

	// Nothing shows a secret: not the tables, the log or the audit trail.
	var dump []string
	for _, table := range []string{"channels", "channel_versions", "provider_accounts", "wake_events"} {
		rows, err := e.db.List[string](e.ctx, `SELECT row_to_json(t)::text FROM `+table+` t`)
		e.ok(err)
		dump = append(dump, rows...)
	}
	if all := strings.Join(dump, "\n") + e.logs.String(); strings.Contains(all, stripetest.SecretKey) || strings.Contains(all, "whsec_1") || strings.Contains(all, "sk_test_wrong") {
		t.Error("a secret shows")
	}
	page, err := e.set.Audit.Query(e.ctx, wake.Query{Stream: settings.Stream, Limit: 50})
	e.ok(err)
	if len(page.Events) != 3 || page.Events[2].Action != settings.ActionSaveProvider || page.Events[2].Actor.ID != "sue" {
		t.Errorf("audit %+v", page.Events)
	}
}

// Another account is refused once something is recorded at the one before, and
// a key of the same account always goes.
func TestAccounts(t *testing.T) {
	e := newEnv(t)
	e.ok(e.saveStripe(stripetest.SecretKey, nil))
	// Unused, the account may change.
	e.stripe.Account = "acct_second"
	e.stripe.SetKey("sk_test_second")
	e.ok(e.saveStripe("sk_test_second", nil))

	e.ok(e.use(domain.Stripe, "acct_second"))
	if err := e.use(domain.Stripe, stripetest.AccountID); !errors.Is(err, domain.ErrProviderUnavailable) {
		t.Fatalf("a payment at the account before: %v", err)
	}
	e.stripe.SetKey("sk_test_rolled")
	e.ok(e.saveStripe("sk_test_rolled", nil))
	e.stripe.Account = "acct_third"
	e.fails(e.saveStripe("sk_test_rolled", func(c *settings.SaveChannel) { c.Secrets["webhook_secret"] = "whsec_3" }), domain.ErrAccountInUse, "acct_third")
	e.fails(e.set.DeleteChannel(e.ctx, sue, domain.Stripe), domain.ErrInUse, "")
	e.stripe.Account = "acct_second"

	// Back to a version whose key Stripe no longer takes: refused, and the one in
	// use stays.
	e.fails(e.set.RollbackChannel(e.ctx, sue, domain.Stripe, 2), domain.ErrInvalid, "secret_key")
	if c := e.channel(domain.Stripe); c.Live != 3 || c.Account.ID != "acct_second" || !c.Account.Used {
		t.Fatalf("%+v", c)
	}
	e.stripe.SetKey("sk_test_second")
	e.ok(e.set.RollbackChannel(e.ctx, sue, domain.Stripe, 2))
	if c := e.channel(domain.Stripe); c.Live != 2 || c.Latest != 3 {
		t.Fatalf("%+v", c)
	}
}

// Test accounts and live ones are not used side by side.
func TestMixedModes(t *testing.T) {
	e := newEnv(t)
	e.ok(e.saveAlipay())
	_, err := e.db.Exec(e.ctx, `UPDATE provider_accounts SET live = true, simulated = false`)
	e.ok(err)
	e.fails(e.saveStripe(stripetest.SecretKey, nil), domain.ErrMixedModes, "")
	if c := e.channel(domain.Stripe); c.Live != 0 {
		t.Fatalf("stored %+v", c)
	}
	if _, err := e.set.DeleteTestData(e.ctx, sue, e.store, true); err == nil {
		t.Fatal("deleted the data of a live account")
	}
}

// A simulated provider needs no keys, gives way to a real account until it was
// used, and never stands beside one where money moves.
func TestSimulatedProvider(t *testing.T) {
	e := newEnv(t)
	simulate := func(p domain.Provider) error {
		return e.set.SaveChannel(e.ctx, sue, settings.SaveChannel{Provider: p, Revision: e.channel(p).Revision, Enabled: true, Plain: map[string]string{"simulated": "true"}})
	}
	e.ok(simulate(domain.Alipay))
	e.ok(simulate(domain.WeChatPay))
	if o, ok := e.live.Opened(domain.WeChatPay); !ok || !o.Channel.Supports(domain.WeChatNative) || o.Channel.Supports(domain.WeChatJSAPI) || o.Bills {
		t.Fatalf("%+v", o)
	}
	real := func() error {
		return e.set.SaveChannel(e.ctx, sue, settings.SaveChannel{Provider: domain.Alipay, Revision: e.channel(domain.Alipay).Revision, Enabled: true,
			Plain:   map[string]string{"app_id": alipaytest.AppID, "gateway": e.alipay.Gateway(), "public_key": alipaytest.AlipayPublicKeyPEM()},
			Secrets: map[string]string{"private_key": alipaytest.AppPrivateKeyPEM()}})
	}
	e.ok(real())
	e.ok(simulate(domain.Alipay))
	e.ok(e.use(domain.Alipay, "simulated"))
	e.fails(real(), domain.ErrAccountInUse, "")
	_, err := e.db.Exec(e.ctx, `UPDATE provider_accounts SET live = true, simulated = false, account = '2021' WHERE provider = 'alipay'`)
	e.ok(err)
	e.ok(e.set.DeleteChannel(e.ctx, sue, domain.WeChatPay))
	e.fails(simulate(domain.WeChatPay), domain.ErrMixedModes, "")
}

// Payments that start while the account changes are at one of the two, and the
// provider is set up with that one.
func TestAccountChangesUnderPayments(t *testing.T) {
	for range 8 {
		e := newEnv(t)
		e.ok(e.saveStripe(stripetest.SecretKey, nil))
		var wg sync.WaitGroup
		var mu sync.Mutex
		recorded := 0
		for range 4 {
			wg.Go(func() {
				if err := e.use(domain.Stripe, stripetest.AccountID); err == nil {
					mu.Lock()
					recorded++
					mu.Unlock()
				} else if !errors.Is(err, domain.ErrProviderUnavailable) {
					t.Error(err)
				}
			})
		}
		var changed error
		wg.Go(func() {
			e.stripe.Account = "acct_other"
			changed = e.saveStripe(stripetest.SecretKey, func(c *settings.SaveChannel) { c.Secrets["webhook_secret"] = "whsec_2" })
		})
		wg.Wait()
		c := e.channel(domain.Stripe)
		switch {
		case changed == nil && (recorded != 0 || c.Account.ID != "acct_other"):
			t.Fatalf("moved to %s with %d payments at the one before", c.Account.ID, recorded)
		case changed != nil && (!errors.Is(changed, domain.ErrAccountInUse) || recorded == 0 || c.Account.ID != stripetest.AccountID):
			t.Fatalf("%v with %d payments, at %s", changed, recorded, c.Account.ID)
		}
	}
}

func TestWebhookSecretOverlap(t *testing.T) {
	e := newEnv(t)
	e.ok(e.saveStripe(stripetest.SecretKey, nil))
	e.ok(e.saveStripe("", func(c *settings.SaveChannel) {
		c.Secrets, c.Keep, c.Overlap = map[string]string{"webhook_secret": "whsec_2"}, []string{"secret_key"}, 24*time.Hour
	}))
	taken := func() []string {
		o, ok := e.live.Opened(domain.Stripe)
		if !ok {
			t.Fatal("not usable")
		}
		return o.Webhook().Secrets
	}
	if got := taken(); !slices.Equal(got, []string{"whsec_2", "whsec_1"}) {
		t.Fatalf("during the rotation %q", got)
	}
	// Another change meanwhile keeps it.
	e.ok(e.saveStripe("", func(c *settings.SaveChannel) {
		c.Secrets, c.Keep, c.Plain["api_version"] = nil, []string{"secret_key", "webhook_secret"}, "2026-11-17"
	}))
	if got := taken(); !slices.Equal(got, []string{"whsec_2", "whsec_1"}) {
		t.Fatalf("after another change %q", got)
	}
	e.now = e.now.Add(25 * time.Hour)
	if got := taken(); !slices.Equal(got, []string{"whsec_2"}) {
		t.Fatalf("after its time %q", got)
	}
	e.fails(e.saveStripe("", func(c *settings.SaveChannel) { c.Overlap = 8 * 24 * time.Hour }), domain.ErrInvalid, "overlap_hours")
}

// A provider that cannot be opened keeps working as before, and the others move
// on. After a rotation of the key that seals, all of it opens with the new one.
func TestBrokenSettingsAndRotation(t *testing.T) {
	e := newEnv(t)
	e.ok(e.saveStripe(stripetest.SecretKey, nil))
	e.ok(e.saveAlipay())
	_, err := e.db.Exec(e.ctx, `INSERT INTO channel_versions SELECT provider, 2, settings, 'tampered', hints, created_at, created_by FROM channel_versions WHERE provider = 'stripe'`)
	e.ok(err)
	_, err = e.db.Exec(e.ctx, `UPDATE channels SET live = 2, latest = 2 WHERE provider = 'stripe'`)
	e.ok(err)
	e.ok(e.set.SwitchChannel(e.ctx, sue, domain.Alipay, false))
	if _, ok := e.live.Opened(domain.Stripe); !ok || !e.live.Use().Closed[domain.Alipay] {
		t.Fatal("the settings from before are not in use, or the others did not move on")
	}
	if inUse, err := e.live.Problem(domain.Stripe); inUse != 1 || !errors.Is(err, stored.ErrSealed) {
		t.Fatalf("in use %d, %v", inUse, err)
	}
	e.with(e.keys) // a start has nothing from before.
	if _, ok := e.live.Opened(domain.Stripe); ok || !e.live.Use().Unusable[domain.Stripe] {
		t.Fatal("used settings that cannot be opened")
	}
	_, err = e.db.Exec(e.ctx, `UPDATE channels SET live = 1 WHERE provider = 'stripe'`)
	e.ok(err)
	_, err = e.db.Exec(e.ctx, `DELETE FROM channel_versions WHERE version = 2`)
	e.ok(err)

	first, second := safe.GenerateKey(), safe.GenerateKey()
	e2 := newEnv(t)
	e2.with(ring(t, safe.Config{Key: first}))
	e2.ok(e2.saveStripe(stripetest.SecretKey, nil))
	e2.ok(e2.set.CreateApp(e2.ctx, sue, "shop"))
	if _, err := e2.set.RotateWebhookSecret(e2.ctx, sue, "shop", 0, 0); err != nil {
		t.Fatal(err)
	}
	both := ring(t, safe.Config{Key: second, KeyID: "2", Previous: map[string]string{"1": first}})
	if sealed, lost, err := e2.store.Reseal(e2.ctx, both); sealed != 2 || lost != 0 || err != nil {
		t.Fatalf("sealed %d, lost %d, %v", sealed, lost, err)
	}
	e2.with(ring(t, safe.Config{Key: second, KeyID: "2"}))
	if _, ok := e2.live.Opened(domain.Stripe); !ok || e2.live.AppProblem("shop") != nil {
		t.Fatal("not opened with the new key alone")
	}
}

func TestApps(t *testing.T) {
	e := newEnv(t)
	e.fails(e.set.CreateApp(e.ctx, sue, "console"), domain.ErrInvalid, "app_id")
	e.fails(e.set.CreateApp(e.ctx, sue, "a b"), domain.ErrInvalid, "app_id")
	e.ok(e.set.CreateApp(e.ctx, sue, "shop"))
	e.fails(e.set.CreateApp(e.ctx, sue, "shop"), domain.ErrInvalid, "app_id")

	k, secret, err := e.set.CreateKey(e.ctx, sue, "shop", "backend")
	e.ok(err)
	if app, ok := e.live.Key(settings.Digest(secret)); !ok || app != "shop" || strings.Contains(k.Hint, secret[:20]) {
		t.Fatalf("the key opens %q", app)
	}
	e.ok(e.set.RevokeKey(e.ctx, sue, "shop", k.ID))
	if _, ok := e.live.Key(settings.Digest(secret)); ok {
		t.Fatal("a revoked key opens")
	}

	revision := func() int64 {
		all, err := e.set.Everything(e.ctx)
		e.ok(err)
		a, err := all.App("shop")
		e.ok(err)
		return a.Revision
	}
	update := func(on bool, x settings.AppSettings) error {
		return e.set.UpdateApp(e.ctx, sue, settings.UpdateApp{App: "shop", Revision: revision(), Enabled: on, AppSettings: x})
	}
	hook := settings.AppSettings{WebhookEnabled: true, WebhookURL: "https://shop.example/hook", WebhookTypes: []string{"payment.*"}}
	e.fails(update(true, hook), domain.ErrInvalid, "webhook_enabled")
	first, err := e.set.RotateWebhookSecret(e.ctx, sue, "shop", 0, 0)
	e.ok(err)
	e.ok(update(true, hook))
	if !e.live.Accepts("shop", "payment.succeeded") || e.live.Accepts("shop", "refund.succeeded") {
		t.Fatal("types")
	}
	read := revision()
	if second, err := e.set.RotateWebhookSecret(e.ctx, sue, "shop", read, time.Hour); err != nil || second == first {
		t.Fatal(err)
	}
	// Its answer lost, the same rotation once more leaves the first secret signing.
	_, err = e.set.RotateWebhookSecret(e.ctx, sue, "shop", read, time.Hour)
	e.fails(err, domain.ErrSettingsChanged, "")
	if ep, err := e.live.Endpoint(e.ctx, "shop"); err != nil || len(ep.Secrets) != 2 || ep.Secrets[1].Encode() != first {
		t.Fatalf("%+v, %v", ep, err)
	}
	e.now = e.now.Add(2 * time.Hour)
	if ep, err := e.live.Endpoint(e.ctx, "shop"); err != nil || len(ep.Secrets) != 1 {
		t.Fatalf("%+v, %v", ep, err)
	}
	for field, x := range map[string]settings.AppSettings{
		"top_up_currencies":  {TopUpCurrencies: []string{"dollar"}},
		"top_up_min":         {TopUpMin: 5, TopUpMax: 1},
		"bundle_id":          {AppleID: 1},
		"subscription_group": {BundleID: "com.example.shop", SubscriptionGroup: "x"},
		"webhook_url":        {WebhookURL: "ftp://x"},
		"webhook_types":      {WebhookTypes: []string{"user.*"}},
		"providers":          {Providers: []domain.Provider{"cash"}},
	} {
		e.fails(update(true, x), domain.ErrInvalid, field)
	}
	e.ok(update(false, hook))
	if len(e.live.IDs()) != 0 || !slices.Equal(e.live.Known(), []string{"shop"}) || !e.live.Accepts("shop", "payment.succeeded") {
		t.Fatal("turned off, nobody may call, and its events go on")
	}
	_, err = e.db.Exec(e.ctx, `INSERT INTO stripe_customers VALUES ('shop', 'alice', 'cus_1', now())`)
	e.ok(err)
	e.fails(e.set.DeleteApp(e.ctx, sue, "shop"), domain.ErrInUse, "")
	_, err = e.db.Exec(e.ctx, `DELETE FROM stripe_customers`)
	e.ok(err)
	e.ok(e.set.DeleteApp(e.ctx, sue, "shop"))
}

func TestOffers(t *testing.T) {
	e := newEnv(t)
	e.ok(e.set.CreateApp(e.ctx, sue, "shop"))
	plan := func(revision int64, price string, change func(p *settings.SavePlan)) error {
		p := settings.SavePlan{App: "shop", ID: "pro", Revision: revision, Name: "Pro", OnSale: true, StripePrice: price}
		if change != nil {
			change(&p)
		}
		return e.set.SavePlan(e.ctx, sue, p)
	}
	e.fails(plan(0, "price_1", nil), domain.ErrInvalid, "stripe_price")
	e.ok(e.saveStripe(stripetest.SecretKey, nil))
	for _, price := range []string{"", "prod_1", "price_none", "price_once"} {
		e.fails(plan(0, price, nil), domain.ErrInvalid, "stripe_price")
	}
	e.ok(plan(0, "price_1", nil))
	e.now = e.now.Add(time.Minute)
	e.ok(plan(1, "price_2", nil))
	e.fails(plan(1, "price_2", nil), domain.ErrSettingsChanged, "")
	// The price of before is still the plan's, and no other's.
	e.fails(plan(0, "price_1", func(p *settings.SavePlan) { p.ID = "team" }), domain.ErrInvalid, "stripe_price")
	if p := e.live.Use().Apps["shop"].Plans[0]; p.StripePrice != "price_2" || !p.Bills("price_1") {
		t.Fatalf("%+v", p)
	}
	checks, err := e.set.CheckPrices(e.ctx, "shop")
	if err != nil || len(checks) != 1 || checks[0].State != settings.PriceOK || checks[0].Amount != 1900 {
		t.Fatalf("%+v, %v", checks, err)
	}
	e.stripe.AddPrice("price_2", 2100, "usd", "month", 1)
	if checks, _ = e.set.CheckPrices(e.ctx, "shop"); checks[0].State != settings.PriceDiffers {
		t.Fatalf("%+v", checks)
	}

	pack := func(revision, amount, credit int64, products ...string) error {
		return e.set.SavePack(e.ctx, sue, settings.SavePack{App: "shop", ID: "pts", Revision: revision, OnSale: true, AppStoreProducts: products,
			Amount: amount, Currency: "usd", Credit: credit, CreditCurrency: "pts"})
	}
	e.fails(pack(0, 0, 1), domain.ErrInvalid, "amount")
	e.fails(pack(0, 1, 0), domain.ErrInvalid, "credit")
	e.fails(pack(0, 1, 1, "points.100"), domain.ErrInvalid, "app_store_products")
	e.ok(pack(0, 990, 100))
	e.ok(pack(1, 990, 100)) // as it is.
	e.now = e.now.Add(time.Minute)
	e.ok(pack(1, 1290, 100))
	all, err := e.set.Everything(e.ctx)
	e.ok(err)
	if p, _ := all.Pack("shop", "pts"); len(p.Prices) != 2 || p.Prices[0].Amount != 1290 || p.Prices[1].Amount != 990 || p.Revision != 2 {
		t.Fatalf("%+v", p)
	}
	_, err = e.db.Exec(e.ctx, `INSERT INTO subscription_changes SELECT 'shop', 'k', id, 'pro', now() FROM subscriptions LIMIT 0`)
	e.ok(err)
	e.ok(e.set.DeletePack(e.ctx, sue, "shop", "pts"))
	e.ok(e.set.DeletePlan(e.ctx, sue, "shop", "pro"))
}

// A plan with a price of its own needs no Stripe, and each price is kept.
func TestPrepaidPlan(t *testing.T) {
	e := newEnv(t)
	e.ok(e.set.CreateApp(e.ctx, sue, "shop"))
	save := func(revision int64, change func(p *settings.SavePlan)) error {
		p := settings.SavePlan{App: "shop", ID: "pro", Revision: revision, Name: "Pro", OnSale: true, Amount: 3000, Currency: "cny", Interval: domain.Month}
		if change != nil {
			change(&p)
		}
		return e.set.SavePlan(e.ctx, sue, p)
	}
	for field, change := range map[string]func(p *settings.SavePlan){
		"amount":         func(p *settings.SavePlan) { p.Amount = -1 },
		"currency":       func(p *settings.SavePlan) { p.Currency = "usd" },
		"interval":       func(p *settings.SavePlan) { p.Interval = "hour" },
		"interval_count": func(p *settings.SavePlan) { p.IntervalCount = 37 },
	} {
		e.fails(save(0, change), domain.ErrInvalid, field)
	}
	e.fails(save(0, func(p *settings.SavePlan) { p.StripePrice = "price_1" }), domain.ErrInvalid, "amount")
	e.ok(save(0, nil))
	e.ok(save(1, nil)) // as it is.
	e.now = e.now.Add(time.Minute)
	e.ok(save(1, func(p *settings.SavePlan) { p.Amount = 3600 }))
	all, err := e.set.Everything(e.ctx)
	e.ok(err)
	if p, _ := all.Plan("shop", "pro"); p.Revision != 2 || len(p.Prices) != 2 || p.Prices[0].Amount != 3600 || p.Prices[1].Amount != 3000 ||
		p.Prices[0].Currency != "CNY" || p.Prices[0].Interval != domain.Month || p.Prices[0].IntervalCount != 1 {
		t.Fatalf("%+v", p)
	}
	if p := e.live.Use().Apps["shop"].Plans[0]; !p.Prepaid() || !p.Priced || p.Amount != 3600 || p.Currency != "CNY" {
		t.Fatalf("%+v", p)
	}
}

// Changes made at once end as if one came after the other: none is lost.
func TestConcurrentChanges(t *testing.T) {
	e := newEnv(t)
	e.ok(e.set.CreateApp(e.ctx, sue, "shop"))
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Go(func() {
			if _, _, err := e.set.CreateKey(e.ctx, sue, "shop", "key "+string(rune('a'+i))); err != nil && !errors.Is(err, domain.ErrSettingsChanged) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	all, err := e.set.Everything(e.ctx)
	e.ok(err)
	events, err := e.set.Audit.Query(e.ctx, wake.Query{Stream: "shop", Action: settings.ActionCreateKey, Limit: 10})
	e.ok(err)
	if len(all.Keys) == 0 || len(all.Keys) != len(events.Events) {
		t.Fatalf("%d keys, %d in the audit trail", len(all.Keys), len(events.Events))
	}
	if rev, ok := e.live.InUse(); !ok || rev == 0 {
		t.Fatal("no settings in use")
	}
}

func TestDeleteTestData(t *testing.T) {
	e := newEnv(t)
	e.ok(e.set.CreateApp(e.ctx, sue, "shop"))
	e.ok(e.saveStripe(stripetest.SecretKey, nil))
	e.ok(e.use(domain.Stripe, stripetest.AccountID))
	_, err := e.db.Exec(e.ctx, `INSERT INTO stripe_customers VALUES ('shop', 'alice', 'cus_1', now())`)
	e.ok(err)
	for _, yes := range []bool{false, true} {
		counts, err := e.set.DeleteTestData(e.ctx, sue, e.store, yes)
		if got, _ := json.Marshal(counts); err != nil || string(got) != `{"stripe_customers":1}` {
			t.Fatalf("%s, %v", got, err)
		}
		if used := e.channel(domain.Stripe).Account.Used; used == yes {
			t.Fatalf("with yes %v: used %v", yes, used)
		}
	}
	// Now another account may be set up, and the apps are still there.
	e.stripe.Account = "acct_new"
	e.ok(e.saveStripe(stripetest.SecretKey, func(c *settings.SaveChannel) { c.Secrets["webhook_secret"] = "whsec_9" }))
	if !slices.Equal(e.live.Known(), []string{"shop"}) {
		t.Fatal("the apps are gone")
	}
}

// wardSays answers for ward about keys: only is the one that reads, and away has
// ward not answer.
type wardSays struct {
	only string
	away bool
}

func (w *wardSays) Has(context.Context, string) (bool, error) { return true, nil }

func (w *wardSays) CheckReader(_ context.Context, app, key string) (bool, error) {
	if w.away {
		return false, errors.New("connection refused")
	}
	return app == "shop" && key == w.only, nil
}

// The key at ward is one that ward says is the app's and only reads, wherever
// it comes from, and one from before that is not used.
func TestWardKeyOnlyReads(t *testing.T) {
	e := newEnv(t)
	hint := func() string {
		t.Helper()
		all, err := e.set.Everything(e.ctx)
		e.ok(err)
		a, err := all.App("shop")
		e.ok(err)
		return a.Secrets.Hints["ward_key"]
	}
	shop := func(key string) settings.Import {
		return settings.Import{Apps: []settings.ImportApp{{ID: "shop", Secrets: settings.AppSecrets{WardKey: key}}}}
	}
	ward := &wardSays{only: "rk_shop"}
	_, err := e.set.Import(e.ctx, sue, shop("rk_shop"), true)
	e.fails(err, domain.ErrInvalid, "key") // no address of ward.
	e.set.Ward = ward
	_, err = e.set.Import(e.ctx, sue, shop("rk_blog"), true)
	e.fails(err, domain.ErrInvalid, "key")
	ward.away = true
	if _, err := e.set.Import(e.ctx, sue, shop("rk_shop"), true); !errors.Is(err, domain.ErrWardUnavailable) {
		t.Errorf("imported while ward is away: %v", err)
	}
	ward.away = false
	_, err = e.set.Import(e.ctx, sue, shop("rk_shop"), true)
	e.ok(err)
	if key, err := e.live.WardKey("shop"); key != "rk_shop" || err != nil {
		t.Fatalf("%q, %v", key, err)
	}

	before := hint()
	for _, key := range []string{"sk_shop", "rk_blog", "shop", "rk_ shop"} {
		e.fails(e.set.SetWardKey(e.ctx, sue, "shop", key), domain.ErrInvalid, "key")
	}
	ward.away = true
	if err := e.set.SetWardKey(e.ctx, sue, "shop", "rk_shop"); !errors.Is(err, domain.ErrWardUnavailable) {
		t.Errorf("set while ward is away: %v", err)
	}
	if hint() != before {
		t.Error("a key that was refused took the place of the other")
	}

	// A till from before may have stored a full key.
	sealed, err := stored.Seal(e.keys, settings.AppBinding("shop"), nil, map[string]string{"ward_key": "sk_shop"})
	e.ok(err)
	_, err = e.db.Exec(e.ctx, "UPDATE apps SET secrets = @sealed WHERE app_id = 'shop'", cask.Args{"sealed": sealed.Sealed})
	e.ok(err)
	e.with(e.keys)
	if key, err := e.live.WardKey("shop"); key != "" || !errors.Is(err, live.ErrFullWardKey) || strings.Contains(err.Error(), "sk_shop") {
		t.Errorf("%q, %v", key, err)
	}
	e.ok(e.set.SetWardKey(e.ctx, sue, "shop", "")) // which takes no word of ward's.
	if key, err := e.live.WardKey("shop"); key != "" || err != nil {
		t.Errorf("%q, %v after its removal", key, err)
	}
}
