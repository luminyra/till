package till_test

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/luminyra/till/internal/appstore/appstoretest"
	"github.com/luminyra/till/internal/till"
)

// appStoreDoc is a configuration with the App Store alone.
func appStoreDoc(t *testing.T, s *appstoretest.Server) string {
	t.Helper()
	dir := t.TempDir()
	key, root := filepath.Join(dir, "AuthKey.p8"), filepath.Join(dir, "root.pem")
	for file, data := range map[string][]byte{key: appstoretest.KeyPEM(s.Key), root: s.Root.PEM()} {
		if err := os.WriteFile(file, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return fmt.Sprintf(`database = { url = "postgres://till@localhost/till" }

[[apps]]
id = "shop"
keys = ["till_sk_0123456789abcdefghijklmnopqrstuv"]
appstore = { bundle_id = "com.example.shop", apple_id = 1234567890, subscription_group = "20990001" }
packs = [{ id = "pts-100", name = "100 points", amount = 990, currency = "usd", credit = 100, credit_currency = "pts", appstore_products = ["points.100"] }]
plans = [{ id = "pro", name = "Pro", appstore_products = ["pro.month", "pro.year"] }]

[appstore]
issuer_id = %q
key_id = %q
private_key_file = %q
environment = "sandbox"
base_url = %q
root_cert_file = %q
`, appstoretest.IssuerID, appstoretest.KeyID, key, s.URL, root)
}

func loadDoc(t *testing.T, doc string) (till.Config, error) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "till.toml")
	if err := os.WriteFile(file, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	return till.Load([]string{"-config", file}, func(string) (string, bool) { return "", false }, io.Discard)
}

func TestAppStoreConfig(t *testing.T) {
	s := appstoretest.New()
	defer s.Close()
	good := appStoreDoc(t, s)
	cfg, err := loadDoc(t, good)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := till.CheckAppStore(t.Context(), cfg, &out); err != nil || !strings.Contains(out.String(), "App Store ok") {
		t.Fatalf("check: %q, %v", out.String(), err)
	}
	if err := till.CheckPlans(t.Context(), cfg, &out); err != nil {
		t.Fatalf("plans of the App Store alone: %v", err)
	}
	s.Fail(401, 0, nil)
	if err := till.CheckAppStore(t.Context(), cfg, &out); err == nil {
		t.Fatal("a refused key passed the check")
	}
	s.Fail(503, 0, nil)
	out.Reset()
	if err := till.CheckAppStore(t.Context(), cfg, &out); err != nil || !strings.Contains(out.String(), "not checked") {
		t.Fatalf("App Store down: %q, %v", out.String(), err)
	}

	// Apple's own API with Apple's own roots, in production.
	production := strings.Replace(good, `environment = "sandbox"`, `environment = "production"`, 1)
	var lines []string
	for line := range strings.SplitSeq(production, "\n") {
		if !strings.HasPrefix(line, "base_url") && !strings.HasPrefix(line, "root_cert_file") {
			lines = append(lines, line)
		}
	}
	production = strings.Join(lines, "\n")
	if _, err := loadDoc(t, production); err != nil {
		t.Fatalf("production: %v", err)
	}
	for name, c := range map[string]struct{ doc, old, new, want string }{
		"environment":        {good, `"sandbox"`, `"xcode"`, "appstore.environment"},
		"no issuer":          {good, appstoretest.IssuerID, "", "appstore.issuer_id"},
		"no key ID":          {good, appstoretest.KeyID, "", "appstore.key_id"},
		"no key":             {good, "private_key_file", "# private_key_file", "appstore.private_key"},
		"own root, no URL":   {good, "base_url", "# base_url", "appstore.base_url"},
		"own root at Apple":  {good, s.URL, "https://api.storekit.apple.com", "root_cert_file"},
		"notify path":        {good, `environment = "sandbox"`, `environment = "sandbox"` + "\nnotify_path = \"x\"", "appstore.notify_path"},
		"bundle":             {good, "com.example.shop", "com example", "bundle_id"},
		"no Apple ID":        {production, ", apple_id = 1234567890", "", "apple_id"},
		"no group":           {good, `, subscription_group = "20990001"`, "", "subscription_group"},
		"product sold twice": {good, `"pro.year"`, `"points.100"`, "appstore_products"},
		"product ID":         {good, `"pro.year"`, `"pro year"`, "appstore_products"},
		"app not there":      {good, "appstore = { bundle", "# { bundle", "is required with appstore_products"},
		"no section":         {good, "[appstore]", "[apps.unused]", ""},
		"plan with nothing":  {good, `, appstore_products = ["pro.month", "pro.year"]`, "", "stripe_price"},
		"plan of Stripe's":   {good, `name = "Pro",`, `name = "Pro", stripe_price = "price_1",`, "need stripe"},
	} {
		if !strings.Contains(c.doc, c.old) {
			t.Fatalf("%s: %q is not there", name, c.old)
		}
		_, err := loadDoc(t, strings.Replace(c.doc, c.old, c.new, 1))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}
