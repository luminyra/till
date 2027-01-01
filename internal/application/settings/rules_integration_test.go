//go:build integration

package settings_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/luminyra/till/internal/adapter/stripe/stripetest"
	"github.com/luminyra/till/internal/application/settings"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/wake"
)

func (e *env) rules() settings.Rules {
	e.t.Helper()
	all, err := e.set.Everything(e.ctx)
	e.ok(err)
	return all.Rules
}

// setRules changes the rules as they are now.
func (e *env) setRules(change func(c *settings.UpdateRules)) error {
	now := e.rules()
	c := settings.UpdateRules{Revision: now.Revision, Currencies: now.Currencies, ReconcileAt: now.ReconcileAt, ReconcileDays: now.ReconcileDays}
	change(&c)
	return e.set.UpdateRules(e.ctx, sue, c)
}

func currencies(list ...string) func(c *settings.UpdateRules) {
	return func(c *settings.UpdateRules) { c.Currencies = &list }
}

// What operators did not set follows the configuration file, each for itself.
func TestRulesFollowTheConfiguration(t *testing.T) {
	e := newEnv(t)
	e.defaults = domain.Rules{Currencies: []string{"USD"}, ReconcileAt: "03:00", ReconcileDays: 3}
	e.with(e.keys)
	inForce := func(list []string, at string, days int) {
		t.Helper()
		if r := e.live.Use().Rules; !slices.Equal(r.Currencies, list) || r.ReconcileAt != at || r.ReconcileDays != days {
			t.Fatalf("in force %+v, want %v %s %d", r, list, at, days)
		}
	}
	inForce([]string{"USD"}, "03:00", 3)
	if r := e.rules(); r.Revision != 0 || r.Currencies != nil || r.ReconcileAt != nil || r.ReconcileDays != nil {
		t.Fatalf("set before anybody did: %+v", r)
	}
	at := "05:30"
	e.ok(e.setRules(func(c *settings.UpdateRules) { c.ReconcileAt = &at }))
	inForce([]string{"USD"}, "05:30", 3)

	// The file changes, and a restart reads it.
	e.defaults = domain.Rules{Currencies: []string{"EUR"}, ReconcileAt: "04:00", ReconcileDays: 7}
	e.with(e.keys)
	inForce([]string{"EUR"}, "05:30", 7)

	// An empty list is every currency, unlike none.
	e.ok(e.setRules(currencies()))
	inForce([]string{}, "05:30", 7)
	e.with(e.keys)
	inForce([]string{}, "05:30", 7)
	e.ok(e.setRules(func(c *settings.UpdateRules) { c.Currencies, c.ReconcileAt = nil, nil }))
	inForce([]string{"EUR"}, "04:00", 7)
}

func TestRulesAreChecked(t *testing.T) {
	e := newEnv(t)
	for field, list := range map[string][][]string{"currencies": {{"US"}, {"USD", ""}, {"U$D"}, slices.Repeat([]string{"USD"}, 201)}} {
		for _, l := range list {
			e.fails(e.setRules(currencies(l...)), domain.ErrInvalid, field)
		}
	}
	for _, at := range []string{"", "3:00", "24:00", "03:60", "noon"} {
		e.fails(e.setRules(func(c *settings.UpdateRules) { c.ReconcileAt = &at }), domain.ErrInvalid, "reconcile_at")
	}
	for _, n := range []int{-1, 0, 32} {
		e.fails(e.setRules(func(c *settings.UpdateRules) { c.ReconcileDays = &n }), domain.ErrInvalid, "reconcile_days")
	}
	if r := e.rules(); r.Revision != 0 {
		t.Fatalf("saved %+v", r)
	}
	for _, n := range []int{1, 31} {
		e.ok(e.setRules(func(c *settings.UpdateRules) { c.ReconcileDays = &n }))
	}
	e.ok(e.setRules(currencies(" usd ", "eur", "USD")))
	r := e.rules()
	if !slices.Equal(*r.Currencies, []string{"EUR", "USD"}) || r.Revision != 3 || r.UpdatedBy != "Sue" {
		t.Fatalf("%+v", r)
	}

	// Read before somebody else's change, it is refused.
	days := 5
	e.fails(e.set.UpdateRules(e.ctx, sue, settings.UpdateRules{Revision: 2, ReconcileDays: &days}), domain.ErrSettingsChanged, "")
	// Saved as it is, nothing changes.
	e.ok(e.setRules(func(*settings.UpdateRules) {}))
	if again := e.rules(); again.Revision != 3 {
		t.Fatalf("a revision without a change: %+v", again)
	}

	page, err := e.set.Audit.Query(e.ctx, wake.Query{Stream: settings.Stream, Action: settings.ActionUpdateRules, Limit: 10})
	e.ok(err)
	if len(page.Events) != 3 || page.Events[0].Actor.ID != "sue" {
		t.Fatalf("audit %+v", page.Events)
	}
	if b, _ := json.Marshal(page.Events[0]); !strings.Contains(string(b), "EUR, USD") || !strings.Contains(string(b), "previous_currencies") {
		t.Fatalf("audit %s", b)
	}
}

// A currency that something sells in stays until that is off sale. Then nothing
// new comes in it, and the console goes on finding what was.
func TestCurrencyInUse(t *testing.T) {
	e := newEnv(t)
	e.ok(e.saveStripe(stripetest.SecretKey, nil))
	e.ok(e.set.CreateApp(e.ctx, sue, "shop"))
	pack := settings.SavePack{App: "shop", ID: "pts", OnSale: true, Amount: 100, Currency: "USD", Credit: 10}
	e.ok(e.set.SavePack(e.ctx, sue, pack))
	e.ok(e.set.SavePlan(e.ctx, sue, settings.SavePlan{App: "shop", ID: "pro", OnSale: true, StripePrice: "price_1"}))
	topUp := settings.UpdateApp{App: "shop", Revision: 1, Enabled: true, TopUpCurrencies: []string{"JPY"}}
	e.ok(e.set.UpdateApp(e.ctx, sue, topUp))
	e.ok(e.saveAlipay())

	var uses []string
	all, err := e.set.Everything(e.ctx)
	e.ok(err)
	for _, u := range all.CurrencyUses() {
		uses = append(uses, u.Currency+" "+u.Kind)
	}
	slices.Sort(uses)
	if want := []string{"CNY provider", "JPY top_up", "USD pack", "USD plan"}; !slices.Equal(uses, want) {
		t.Fatalf("uses %q, want %q", uses, want)
	}
	for left, list := range map[string][]string{"CNY": {"USD", "JPY", "EUR"}, "JPY": {"CNY", "USD"}, "USD": {"CNY", "JPY"}} {
		e.fails(e.setRules(currencies(list...)), domain.ErrInUse, "currencies")
		e.fails(e.setRules(currencies(list...)), domain.ErrInUse, left)
	}
	if !e.live.Use().Rules.Takes("USD") || e.rules().Revision != 0 {
		t.Fatal("a refused change holds")
	}
	e.ok(e.setRules(currencies("CNY", "EUR", "JPY", "USD")))

	// Taken off sale, each may go.
	pack.Revision, pack.OnSale = 1, false
	e.ok(e.set.SavePack(e.ctx, sue, pack))
	e.fails(e.setRules(currencies("CNY", "EUR", "JPY")), domain.ErrInUse, "pro")
	plan := settings.SavePlan{App: "shop", ID: "pro", Revision: 1, StripePrice: "price_1"}
	e.ok(e.set.SavePlan(e.ctx, sue, plan))
	topUp.Revision, topUp.TopUpCurrencies = 2, nil
	e.ok(e.set.UpdateApp(e.ctx, sue, topUp))
	e.ok(e.set.SwitchChannel(e.ctx, sue, domain.Alipay, false))
	e.ok(e.setRules(currencies("EUR")))

	// And nothing comes back in it by the side.
	pack.Revision, pack.OnSale = 2, true
	e.fails(e.set.SavePack(e.ctx, sue, pack), domain.ErrInvalid, "currency")
	plan.Revision, plan.OnSale = 2, true
	e.fails(e.set.SavePlan(e.ctx, sue, plan), domain.ErrInvalid, "stripe_price")
	topUp.Revision, topUp.TopUpCurrencies = 3, []string{"USD"}
	e.fails(e.set.UpdateApp(e.ctx, sue, topUp), domain.ErrInvalid, "top_up_currencies")
	e.fails(e.set.SwitchChannel(e.ctx, sue, domain.Alipay, true), domain.ErrInvalid, "enabled")
	// What is off sale may still be changed, and deleted.
	pack.OnSale, pack.Name = false, "Points"
	e.ok(e.set.SavePack(e.ctx, sue, pack))

	e.with(e.keys)
	for _, c := range []string{"CNY", "EUR", "JPY", "USD"} {
		if !slices.Contains(e.live.Currencies(), c) {
			t.Errorf("%s cannot be filtered by: %v", c, e.live.Currencies())
		}
	}
}
