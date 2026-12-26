package till

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/luminyra/codec/toml"
	"github.com/luminyra/conf"
	"github.com/luminyra/conf/conftest"
	"github.com/luminyra/till/internal/domain"
)

// No secret of the configuration shows in the log or in an error, whether it
// is right, malformed or of the wrong type.
func TestHidesSecrets(t *testing.T) {
	noVars := func(string) (string, bool) { return "", false }
	conftest.HidesSecrets(t, conftest.Secrets[Config]{
		Program: conf.Program{Name: "till", Decode: Decode, Keys: "toml", Env: true},
		Encode:  toml.Marshal,
		Config: `
http.addr = "127.0.0.1:0"
grpc.addr = "127.0.0.1:0"
internal.addr = "127.0.0.1:0"
auth = { issuer = "https://ward.test", gateway_secrets = ["BwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwc="] }
secrets.key = "BwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwc="
database.url = "postgres://till:hunter2@127.0.0.1:1/till"
events = { enabled = true, nats.url = "nats://nats:hunter2@127.0.0.1:1" }
ward.events = { enabled = true, nats.url = "nats://nats:hunter2@127.0.0.1:1" }
ward.webhook = { secrets = ["whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw"], app_secrets.shop = ["whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw"] }
`,
		Run: func(ctx context.Context, args []string, out io.Writer) error {
			return Run(ctx, args, Options{Log: out, Lookup: noVars})
		},
	})
}

// Nor does one of the configuration that till import reads.
func TestImportHidesSecrets(t *testing.T) {
	conftest.HidesSecrets(t, conftest.Secrets[legacyConfig]{
		Program: conf.Program{Name: "till", Decode: Decode, Keys: "toml"},
		Encode:  toml.Marshal,
		Config: `
stripe = { secret_key = "sk_test_123", webhook_secrets = ["whsec_abc"] }
alipay = { app_id = "1", seller_id = "2", private_key = "key", public_key = "key", notify_url = "https://till.test/alipay/notify", flows = ["alipay_page"] }
wechatpay = { mch_id = "1", app_id = "2", merchant_serial = "3", private_key = "key", apiv3_key = "0123456789abcdef0123456789abcdef", public_key_id = "4", public_key = "key", notify_url = "https://till.test/wechatpay/notify", flows = ["wechat_native"] }
appstore = { issuer_id = "1", key_id = "2", private_key = "key", environment = "sandbox" }

[[apps]]
id = "shop"
keys = ["till_sk_0123456789abcdefghijklmnopqrstuv"]
webhook = { enabled = true, url = "https://user:hunter2@shop.test/hook", secrets = ["whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw"] }
`,
		Run: func(_ context.Context, args []string, out io.Writer) error {
			noVars := func(string) (string, bool) { return "", false }
			callback := func(p domain.Provider) string { return "https://till.test/" + string(p) }
			_, notes, err := ReadOld(args[len(args)-1], noVars, callback)
			_, _ = fmt.Fprintln(out, notes)
			return err
		},
	})
}

// An import leaves out a key of ward's that can change users, and says so
// without the key.
func TestImportLeavesOutFullWardKeys(t *testing.T) {
	file := filepath.Join(t.TempDir(), "old.toml")
	doc := "apps = [{ id = \"shop\" }, { id = \"blog\" }]\nward = { secret_keys = { shop = \"sk_hunter2\", blog = \"rk_blog\" } }\n"
	if err := os.WriteFile(file, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	in, notes, err := ReadOld(file, func(string) (string, bool) { return "", false }, func(domain.Provider) string { return "" })
	if err != nil || len(in.Apps) != 2 || in.Apps[0].Secrets.WardKey != "" || in.Apps[1].Secrets.WardKey != "rk_blog" {
		t.Fatalf("%+v, %v", in.Apps, err)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "app shop") || !strings.Contains(notes[0], "rk_") || strings.Contains(notes[0], "hunter2") {
		t.Errorf("notes %q", notes)
	}
}
