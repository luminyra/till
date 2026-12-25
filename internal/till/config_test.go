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

	"github.com/luminyra/till/internal/till"
)

const good = `secrets = { key = "BwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwc=" }
auth = { issuer = "https://auth.example.com", gateway_secrets = ["BwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwc="] }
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
	if cfg.Payments.PollAfter.Minutes() != 10 || len(cfg.Payments.Currencies) != 2 {
		t.Fatalf("%+v", cfg)
	}
	if _, err := till.Load([]string{"-h"}, nil, &bytes.Buffer{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("help: %v", err)
	}
}

func TestValidate(t *testing.T) {
	const wardHook = "whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw"
	envs := map[string]map[string]string{
		"no key":         {"TILL_SECRETS_KEY": ""},
		"short key":      {"TILL_SECRETS_KEY": "c2hvcnQ="},
		"public URL":     {"TILL_HTTP_PUBLIC_URL": "http://pay.example.com"},
		"public query":   {"TILL_HTTP_PUBLIC_URL": "https://pay.example.com/?a=b"},
		"trade timeout":  {"TILL_PAYMENTS_TRADE_TIMEOUT": "100h"},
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
		"events host":    {"TILL_EVENTS_ENABLED": "true", "TILL_EVENTS_NATS_URL": "nats"},
		"ward host":      {"TILL_WARD_EVENTS_ENABLED": "true", "TILL_WARD_EVENTS_NATS_URL": "nats"},
		"push host":      {"TILL_PUSH_ENABLED": "true", "TILL_PUSH_NATS_URL": "nats"},
		"push nats":      {"TILL_PUSH_ENABLED": "true", "TILL_PUSH_NATS_URL": ""},
	}
	for name, secrets := range map[string]string{
		"ward app secret":  `{ shop = ["whsec_x"] }`,
		"ward app without": `{ shop = [] }`,
	} {
		if _, err := load(t, good+"\n[ward.webhook]\napp_secrets = "+secrets+"\n", nil); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	for name, ward := range map[string]string{
		"origin no url":   `origin = "ward"`,
		"origin and path": `origin = "https://ward.example.com/v1"`,
		"origin http":     `origin = "http://ward:8080"`,
	} {
		if _, err := load(t, good+"\n[ward]\n"+ward+"\n", nil); err == nil {
			t.Errorf("ward, %s: loaded", name)
		}
	}
	if cfg, err := load(t, good+"\n[ward]\norigin = \"http://127.0.0.1:8080\"\n", nil); err != nil {
		t.Errorf("ward: %+v, %v", cfg.Ward, err)
	}
	perApp, err := load(t, good+"\n[ward.webhook]\napp_secrets = { shop = [\""+wardHook+"\"] }\n", nil)
	if err != nil || !perApp.Ward.Webhook.Configured() || perApp.Ward.Webhook.Path != "/hooks/ward" || perApp.Ward.Events.Enabled ||
		perApp.Ward.Events.Stream != "WARD_EVENTS" || perApp.Ward.Events.SubjectPrefix != "ward.events" || perApp.Ward.Events.Group != "till" {
		t.Errorf("ward: %+v, %v", perApp.Ward, err)
	}
	const admin = "TILL_ADMIN_CONSOLE_APP"
	maps.Copy(envs, map[string]map[string]string{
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
	noIssuer := strings.Replace(good, `issuer = "https://auth.example.com", `, "", 1)
	if _, err := load(t, noIssuer, nil); err == nil {
		t.Error("gateway secrets without an issuer: want an error")
	}
	backendsOnly := strings.Replace(noIssuer, `gateway_secrets = ["BwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwc="]`, "", 1)
	if _, err := load(t, backendsOnly, nil); err != nil {
		t.Errorf("backends only: %v", err)
	}
	cfg, err := load(t, good, map[string]string{"TILL_PUSH_ENABLED": "true", "TILL_PUSH_NATS_URL": "nats://pier:4222"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Push.Service != 16 || cfg.Push.RoutesBucket != "moor_routes" || cfg.Push.Prefix != "im.push" || cfg.Push.NATS.URL != "nats://pier:4222" {
		t.Fatalf("%+v", cfg)
	}
	// What moved to the database is not taken from the file any more.
	for _, section := range []string{"[[apps]]\nid = \"shop\"", "[stripe]\nsecret_key = \"sk_test_1\"", "[alipay]\napp_id = \"1\"", "[wechatpay]\nmch_id = \"1\"", "[appstore]\nkey_id = \"1\""} {
		if _, err := load(t, good+section+"\n", nil); err == nil {
			t.Errorf("%s: loaded", section)
		}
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
		!slices.Equal(cfg.Admin.SettingsRoles, []string{"till.settings"}) || !slices.Equal(cfg.Admin.ViewerRoles, []string{"till.viewer"}) {
		t.Fatalf("on: %+v, %v", cfg.Admin, err)
	}
	if _, err = load(t, good+"\n[admin]\nconsole_app = \"pay-console\"\nadmin_roles = [\"\"]\n", nil); err == nil {
		t.Error("an empty role: want an error")
	}
}
