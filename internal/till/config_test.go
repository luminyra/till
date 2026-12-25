package till_test

import (
	"bytes"
	"errors"
	"flag"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/luminyra/till/internal/stripe/stripetest"
	"github.com/luminyra/till/internal/till"
)

const good = `apps = [{ id = "shop", keys = ["till_sk_0123456789abcdefghijklmnopqrstuv"], top_up = { currencies = ["usd"], min = 100, max = 10000 }, webhook = { enabled = true, url = "https://shop.example/hooks/till", secrets = ["whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw"], types = ["payment.*"] } }]
auth = { issuer = "https://auth.example.com", gateway_secrets = ["BwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwc="] }
stripe = { secret_key = "sk_test_123", webhook_secrets = ["whsec_abc"] }
database = { url = "postgres://till@localhost/till" }
`

func load(t *testing.T, doc string, env map[string]string) (till.Config, error) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "till.toml")
	if err := os.WriteFile(file, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	return till.Load([]string{"-config", file}, func(k string) (string, bool) { v, ok := env[k]; return v, ok }, &bytes.Buffer{})
}

func TestLoad(t *testing.T) {
	cfg, err := load(t, good, map[string]string{"TILL_PAYMENTS_CURRENCIES": "usd,eur"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Stripe.WebhookPath != "/stripe/webhook" || cfg.Payments.PollAfter.Minutes() != 10 || len(cfg.Payments.Currencies) != 2 || cfg.AppIDs()[0] != "shop" {
		t.Fatalf("%+v", cfg)
	}
	if _, err := till.Load([]string{"-h"}, nil, &bytes.Buffer{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("help: %v", err)
	}
}

func TestValidate(t *testing.T) {
	const wardHook = "whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw"
	bad := map[string]string{
		"no apps":         "apps = []\n",
		"app id":          "apps = [{ id = \"a b\" }]\n",
		"twice":           "apps = [{ id = \"a\" }, { id = \"a\" }]\n",
		"short key":       "apps = [{ id = \"a\", keys = [\"till_sk_short\"] }]\n",
		"same key":        "apps = [{ id = \"a\", keys = [\"till_sk_0123456789abcdefghijklmnopqrstuv\"] }, { id = \"b\", keys = [\"till_sk_0123456789abcdefghijklmnopqrstuv\"] }]\n",
		"hook url":        "apps = [{ id = \"a\", webhook = { enabled = true, url = \"ftp://x\", secrets = [\"nope\"] } }]\n",
		"hook secrets":    "apps = [{ id = \"a\", webhook = { enabled = true, url = \"https://x\" } }]\n",
		"hook types":      "apps = [{ id = \"a\", webhook = { enabled = true, url = \"https://x\", secrets = [\"whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw\"], types = [\"user.*\"] } }]\n",
		"top-up currency": "apps = [{ id = \"a\", top_up = { currencies = [\"dollars\"] } }]\n",
		"top-up bounds":   "apps = [{ id = \"a\", top_up = { min = 10, max = 5 } }]\n",
		"plan id":         "apps = [{ id = \"a\", plans = [{ id = \"a b\", stripe_price = \"price_1\" }] }]\n",
		"plan twice":      "apps = [{ id = \"a\", plans = [{ id = \"p\", stripe_price = \"price_1\" }, { id = \"p\", stripe_price = \"price_2\" }] }]\n",
		"plan price":      "apps = [{ id = \"a\", plans = [{ id = \"p\", stripe_price = \"prod_1\" }] }]\n",
		"plan trial":      "apps = [{ id = \"a\", plans = [{ id = \"p\", stripe_price = \"price_1\", trial_days = 1000 }] }]\n",
		"pack id":         "apps = [{ id = \"a\", packs = [{ id = \"a b\", amount = 1, currency = \"CNY\", credit = 1 }] }]\n",
		"pack twice":      "apps = [{ id = \"a\", packs = [{ id = \"p\", amount = 1, currency = \"CNY\", credit = 1 }, { id = \"p\", amount = 1, currency = \"CNY\", credit = 1 }] }]\n",
		"pack amount":     "apps = [{ id = \"a\", packs = [{ id = \"p\", amount = 0, currency = \"CNY\", credit = 1 }] }]\n",
		"pack currency":   "apps = [{ id = \"a\", packs = [{ id = \"p\", amount = 1, currency = \"yuan\", credit = 1 }] }]\n",
		"pack credit":     "apps = [{ id = \"a\", packs = [{ id = \"p\", amount = 1, currency = \"CNY\", credit = 0 }] }]\n",
		"pack credit cur": "apps = [{ id = \"a\", packs = [{ id = \"p\", amount = 1, currency = \"CNY\", credit = 1, credit_currency = \"points\" }] }]\n",
		"pack name":       "apps = [{ id = \"a\", packs = [{ id = \"p\", amount = 1, currency = \"CNY\", credit = 1, name = \"" + strings.Repeat("n", 201) + "\" }] }]\n",
		"plan name":       "apps = [{ id = \"a\", plans = [{ id = \"p\", stripe_price = \"price_1\", name = \"" + strings.Repeat("n", 201) + "\" }] }]\n",
	}
	base := strings.SplitN(good, "auth =", 2)[1]
	for name, apps := range bad {
		if _, err := load(t, apps+"auth ="+base, nil); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	envs := map[string]map[string]string{
		"stripe key":     {"TILL_STRIPE_SECRET_KEY": "pk_test"},
		"stripe secret":  {"TILL_STRIPE_WEBHOOK_SECRETS": "abc"},
		"stripe path":    {"TILL_STRIPE_WEBHOOK_PATH": "hook"},
		"stripe url":     {"TILL_STRIPE_BASE_URL": "nowhere"},
		"currency":       {"TILL_PAYMENTS_CURRENCIES": "dollar"},
		"abandon":        {"TILL_PAYMENTS_ABANDON_AFTER": "1m"},
		"at":             {"TILL_RECONCILIATION_AT": "25:00"},
		"days":           {"TILL_RECONCILIATION_DAYS": "0"},
		"events":         {"TILL_EVENTS_ENABLED": "true", "TILL_EVENTS_SUBJECT_PREFIX": "a.*", "TILL_EVENTS_STREAM": "", "TILL_EVENTS_CONCURRENCY": "0", "TILL_EVENTS_NATS_URL": ""},
		"addr":           {"TILL_HTTP_ADDR": "nope"},
		"issuer":         {"TILL_AUTH_ISSUER": "nope"},
		"jwks":           {"TILL_AUTH_JWKS_URL": "nope"},
		"jwks http":      {"TILL_AUTH_JWKS_URL": "http://ward:8081/.well-known/jwks.json"},
		"issuer http":    {"TILL_AUTH_ISSUER": "http://ward:8081"},
		"leeway":         {"TILL_AUTH_LEEWAY": "-1s"},
		"gateway secret": {"TILL_AUTH_GATEWAY_SECRETS": "c2hvcnQ="},
		"push":           {"TILL_PUSH_ENABLED": "true", "TILL_PUSH_SERVICE": "0", "TILL_PUSH_ROUTES_BUCKET": "a.b", "TILL_PUSH_PREFIX": "", "TILL_PUSH_QUEUE": "0", "TILL_PUSH_TIMEOUT": "0s"},
		"ward nats":      {"TILL_WARD_EVENTS_ENABLED": "true", "TILL_WARD_EVENTS_NATS_URL": ""},
		"ward stream":    {"TILL_WARD_EVENTS_ENABLED": "true", "TILL_WARD_EVENTS_STREAM": ""},
		"ward prefix":    {"TILL_WARD_EVENTS_ENABLED": "true", "TILL_WARD_EVENTS_SUBJECT_PREFIX": "ward.>"},
		"ward group":     {"TILL_WARD_EVENTS_ENABLED": "true", "TILL_WARD_EVENTS_GROUP": "a.b"},
		"ward secret":    {"TILL_WARD_WEBHOOK_SECRETS": "short"},
		"ward path":      {"TILL_WARD_WEBHOOK_SECRETS": wardHook, "TILL_WARD_WEBHOOK_PATH": "/metrics"},
		"ward no path":   {"TILL_WARD_WEBHOOK_SECRETS": wardHook, "TILL_WARD_WEBHOOK_PATH": "hooks"},
		"ward internal":  {"TILL_WARD_WEBHOOK_SECRETS": wardHook, "TILL_INTERNAL_DISABLED": "true"},
		"push nats":      {"TILL_PUSH_ENABLED": "true", "TILL_PUSH_NATS_URL": ""},
	}
	for name, secrets := range map[string]string{
		"ward app":         `{ nobody = ["` + wardHook + `"] }`,
		"ward app secret":  `{ shop = ["whsec_x"] }`,
		"ward app without": `{ shop = [] }`,
	} {
		if _, err := load(t, good+"\n[ward.webhook]\napp_secrets = "+secrets+"\n", nil); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	for name, ward := range map[string]string{
		"key of no app":   `secret_keys = { nobody = "sk_x" }`,
		"key of till's":   `secret_keys = { shop = "till_sk_x" }`,
		"origin no url":   `origin = "ward"`,
		"origin and path": `origin = "https://ward.example.com/v1"`,
		"origin http":     `origin = "http://ward:8080"`,
	} {
		if _, err := load(t, good+"\n[ward]\n"+ward+"\n", nil); err == nil {
			t.Errorf("ward, %s: loaded", name)
		}
	}
	if cfg, err := load(t, good+"\n[ward]\norigin = \"http://127.0.0.1:8080\"\nsecret_keys = { shop = \"sk_x\" }\n", nil); err != nil || cfg.Ward.SecretKeys["shop"] != "sk_x" {
		t.Errorf("ward: %+v, %v", cfg.Ward, err)
	}
	perApp, err := load(t, good+"\n[ward.webhook]\napp_secrets = { shop = [\""+wardHook+"\"] }\n", nil)
	if err != nil || !perApp.Ward.Webhook.Configured() || perApp.Ward.Webhook.Path != "/hooks/ward" || perApp.Ward.Events.Enabled ||
		perApp.Ward.Events.Stream != "WARD_EVENTS" || perApp.Ward.Events.SubjectPrefix != "ward.events" || perApp.Ward.Events.Group != "till" {
		t.Errorf("ward: %+v, %v", perApp.Ward, err)
	}
	const admin = "TILL_ADMIN_CONSOLE_APP"
	maps.Copy(envs, map[string]map[string]string{
		"admin app":      {admin: "shop"},
		"admin issuer":   {admin: "pay-console", "TILL_AUTH_ISSUER": "", "TILL_AUTH_GATEWAY_SECRETS": ""},
		"admin addr":     {admin: "pay-console", "TILL_ADMIN_ADDR": "nope"},
		"admin origin *": {admin: "pay-console", "TILL_ADMIN_CORS_ORIGINS": "*"},
		"admin origin /": {admin: "pay-console", "TILL_ADMIN_CORS_ORIGINS": "https://console.example.com/"},
		"admin origin 2": {admin: "pay-console", "TILL_ADMIN_CORS_ORIGINS": "https://*.example.com"},
	})
	for name, env := range envs {
		if _, err := load(t, good, env); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	for name, env := range map[string]map[string]string{
		"loopback":         {"TILL_AUTH_JWKS_URL": "http://localhost:8081/jwks"},
		"allowed":          {"TILL_AUTH_JWKS_URL": "http://ward:8081/jwks", "TILL_AUTH_JWKS_ALLOW_HTTP": "true"},
		"issuer elsewhere": {"TILL_AUTH_ISSUER": "http://ward:8081", "TILL_AUTH_JWKS_URL": "https://ward.internal/jwks"},
	} {
		if _, err := load(t, good, env); err != nil {
			t.Errorf("ward's keys, %s: %v", name, err)
		}
	}
	disabledHook := strings.Replace(good, `webhook = { enabled = true, url = "https://shop.example/hooks/till", secrets = ["whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw"]`, `webhook = { url = "ftp://x", secrets = ["nope"]`, 1)
	if disabledHook == good {
		t.Fatal("disabled hook: replacement missed")
	}
	if _, err := load(t, disabledHook, nil); err != nil {
		t.Errorf("a disabled webhook is not checked: %v", err)
	}
	if _, err := load(t, strings.Replace(disabledHook, "webhook = {", "webhook = { enabled = true,", 1), nil); err == nil {
		t.Error("an enabled webhook with a bad URL and secret: want an error")
	}
	noIssuer := strings.Replace(good, `issuer = "https://auth.example.com", `, "", 1)
	if _, err := load(t, noIssuer, nil); err == nil {
		t.Error("gateway secrets without an issuer: want an error")
	}
	backendsOnly := strings.Replace(noIssuer, `gateway_secrets = ["BwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwc="]`, "", 1)
	if _, err := load(t, backendsOnly, nil); err != nil {
		t.Errorf("backends only: %v", err)
	}
	withPlans := strings.Replace(good, `top_up =`, `plans = [{ id = "pro", name = "Pro", stripe_price = "price_pro", trial_days = 14, user_selectable = true }], top_up =`, 1)
	cfg, err := load(t, withPlans, map[string]string{"TILL_PUSH_ENABLED": "true", "TILL_PUSH_NATS_URL": "nats://pier:4222"})
	if err != nil {
		t.Fatal(err)
	}
	if p := cfg.Apps[0].Plans[0]; p.ID != "pro" || p.TrialDays != 14 || !p.UserSelectable || cfg.Push.Service != 16 ||
		cfg.Push.RoutesBucket != "moor_routes" || cfg.Push.Prefix != "im.push" || cfg.Push.NATS.URL != "nats://pier:4222" {
		t.Fatalf("%+v", cfg)
	}
}

func TestAdminConfig(t *testing.T) {
	// Off, the rest is not checked.
	cfg, err := load(t, good, map[string]string{"TILL_ADMIN_ADDR": "nope"})
	if err != nil || cfg.Admin.Enabled() {
		t.Fatalf("off: %+v, %v", cfg.Admin, err)
	}
	cfg, err = load(t, good+"\n[admin]\nconsole_app = \"pay-console\"\ncors_origins = [\"https://pay-console.example.com\", \"http://localhost:5173\"]\n", nil)
	if err != nil || !cfg.Admin.Enabled() || cfg.Admin.Addr != ":8081" || !slices.Equal(cfg.Admin.AdminRoles, []string{"till.admin"}) ||
		!slices.Equal(cfg.Admin.ViewerRoles, []string{"till.viewer"}) {
		t.Fatalf("on: %+v, %v", cfg.Admin, err)
	}
	if _, err = load(t, good+"\n[admin]\nconsole_app = \"pay-console\"\nadmin_roles = [\"\"]\n", nil); err == nil {
		t.Error("an empty role: want an error")
	}
}

func TestCheckPlans(t *testing.T) {
	fake := stripetest.New()
	t.Cleanup(fake.Close)
	fake.AddPrice("price_pro", 1500, "usd", "month", 1)
	fake.AddPrice("price_once", 1500, "usd", "", 0)
	cfg, err := load(t, strings.Replace(good, `webhook = {`, `plans = [{ id = "pro", stripe_price = "price_pro" }, { id = "again", stripe_price = "price_pro" }], webhook = {`, 1), map[string]string{"TILL_STRIPE_BASE_URL": fake.URL, "TILL_STRIPE_SECRET_KEY": stripetest.SecretKey})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := till.CheckPlans(t.Context(), cfg, &out); err != nil || out.String() != "plans ok: 1 prices\n" {
		t.Fatalf("check: %q, %v", out.String(), err)
	}
	// A one-time or missing price fails.
	cfg.Apps[0].Plans = append(cfg.Apps[0].Plans, till.Plan{ID: "once", StripePrice: "price_once"}, till.Plan{ID: "gone", StripePrice: "price_gone"})
	err = till.CheckPlans(t.Context(), cfg, &out)
	if err == nil || !strings.Contains(err.Error(), "price_once") || !strings.Contains(err.Error(), "price_gone") {
		t.Fatalf("bad prices: %v", err)
	}
	// Stripe out of reach checks nothing.
	out.Reset()
	fake.Fail("/v1/prices", 503, "api_error", "", "down", 10)
	if err := till.CheckPlans(t.Context(), cfg, &out); err != nil || !strings.HasPrefix(out.String(), "plans not checked") {
		t.Fatalf("offline: %q, %v", out.String(), err)
	}
	// No plans, no Stripe.
	cfg.Apps[0].Plans = nil
	if err := till.CheckPlans(t.Context(), cfg, &out); err != nil {
		t.Fatal(err)
	}
}
