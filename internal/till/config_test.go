package till_test

import (
	"bytes"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/luminyra/till/internal/till"
)

const good = `apps = [{ id = "shop", keys = ["till_sk_0123456789abcdefghijklmnopqrstuv"], top_up = { currencies = ["usd"], min = 100, max = 10000 }, webhook = { url = "https://shop.example/hooks/till", secrets = ["whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw"], types = ["payment.*"] } }]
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
	bad := map[string]string{
		"no apps":         "apps = []\n",
		"app id":          "apps = [{ id = \"a b\" }]\n",
		"twice":           "apps = [{ id = \"a\" }, { id = \"a\" }]\n",
		"short key":       "apps = [{ id = \"a\", keys = [\"till_sk_short\"] }]\n",
		"same key":        "apps = [{ id = \"a\", keys = [\"till_sk_0123456789abcdefghijklmnopqrstuv\"] }, { id = \"b\", keys = [\"till_sk_0123456789abcdefghijklmnopqrstuv\"] }]\n",
		"hook url":        "apps = [{ id = \"a\", webhook = { url = \"ftp://x\", secrets = [\"nope\"] } }]\n",
		"hook secrets":    "apps = [{ id = \"a\", webhook = { url = \"https://x\" } }]\n",
		"hook types":      "apps = [{ id = \"a\", webhook = { url = \"https://x\", secrets = [\"whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw\"], types = [\"user.*\"] } }]\n",
		"top-up currency": "apps = [{ id = \"a\", top_up = { currencies = [\"dollars\"] } }]\n",
		"top-up bounds":   "apps = [{ id = \"a\", top_up = { min = 10, max = 5 } }]\n",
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
		"leeway":         {"TILL_AUTH_LEEWAY": "-1s"},
		"gateway secret": {"TILL_AUTH_GATEWAY_SECRETS": "c2hvcnQ="},
	}
	for name, env := range envs {
		if _, err := load(t, good, env); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	noIssuer := strings.Replace(good, `issuer = "https://auth.example.com", `, "", 1)
	if _, err := load(t, noIssuer, nil); err == nil {
		t.Error("gateway secrets without an issuer: want an error")
	}
	backendsOnly := strings.Replace(noIssuer, `gateway_secrets = ["BwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwc="]`, "", 1)
	if _, err := load(t, backendsOnly, nil); err != nil {
		t.Errorf("backends only: %v", err)
	}
}
