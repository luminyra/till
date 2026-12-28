package till_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/luminyra/till/internal/adapter/appstore/appstoretest"
)

// appStoreDoc is an old configuration with the App Store alone.
func appStoreDoc(t *testing.T, s *appstoretest.Server) string {
	t.Helper()
	dir := t.TempDir()
	key, root := filepath.Join(dir, "AuthKey.p8"), filepath.Join(dir, "root.pem")
	for file, data := range map[string][]byte{key: appstoretest.KeyPEM(s.Key), root: s.Root.PEM()} {
		if err := os.WriteFile(file, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return fmt.Sprintf(`[[apps]]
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
