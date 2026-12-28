//go:build integration

package till_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/luminyra/cask/casktest"
	"github.com/luminyra/seal"
	"github.com/luminyra/till/internal/adapter/appstore"
	"github.com/luminyra/till/internal/adapter/appstore/appstoretest"
	"github.com/luminyra/till/internal/till"
)

// TestAppStoreOnly runs till with the App Store and no other provider, as a
// signed-in user of an iOS app uses it. Its jobs do not run: the one that
// polls would do so at each full minute, and take a failure that is meant
// for a notification.
func TestAppStoreOnly(t *testing.T) {
	s := appstoretest.New()
	t.Cleanup(s.Close)
	key := must(seal.GenerateKey("EdDSA"))
	ring := must(seal.NewKeyRing(key))
	tokens := must(seal.NewSigner(seal.SignerConfig{Issuer: issuer, Keys: ring, Type: "at+jwt"}))
	jwks := httptest.NewServer(ring.Handler(time.Minute))
	t.Cleanup(jwks.Close)
	cfg := imported(t, appStoreDoc(t, s), `
[auth]
issuer = "`+issuer+`"
jwks_url = "`+jwks.URL+`"
[payments]
poll_interval = "87600h"
[reconciliation]
disabled = true
`, map[string]string{
		"TILL_SECRETS_KEY": masterKey, "TILL_CHANNELS_ALLOW_NETWORKS": "127.0.0.0/8", "TILL_DATABASE_URL": casktest.URL(t, "TILL_TEST_DATABASE_URL"),
		"TILL_HTTP_ADDR": "127.0.0.1:0", "TILL_GRPC_ADDR": "127.0.0.1:0", "TILL_INTERNAL_ADDR": "127.0.0.1:0", "TILL_LIFECYCLE_DRAIN_DELAY": "0s",
	}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	started, done := make(chan map[string]net.Addr, 1), make(chan error, 1)
	go func() {
		done <- till.Serve(ctx, cfg, till.Options{Version: "test", Log: io.Discard, Started: func(a map[string]net.Addr) { started <- a }})
	}()
	var base string
	select {
	case a := <-started:
		base = "http://" + a["http"].String()
	case err := <-done:
		t.Fatalf("till stopped: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("till did not start")
	}
	defer func() {
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	}()
	call := func(user, method, path string, body any, want int) map[string]any {
		t.Helper()
		data, _ := json.Marshal(body)
		req := must(http.NewRequestWithContext(t.Context(), method, base+path, bytes.NewReader(data)))
		req.Header.Set("Content-Type", "application/json")
		if user != "" {
			req.Header.Set("Authorization", "Bearer "+must(tokens.Sign(t.Context(), seal.Token{Subject: user, Audience: []string{appID}})))
		}
		resp := must(http.DefaultClient.Do(req))
		defer resp.Body.Close()
		raw := must(io.ReadAll(resp.Body))
		if resp.StatusCode != want {
			t.Fatalf("%s %s: %d %s", method, path, resp.StatusCode, raw)
		}
		out := map[string]any{}
		if len(raw) > 0 && raw[0] == '{' {
			if err := json.Unmarshal(raw, &out); err != nil {
				t.Fatal(err)
			}
		}
		return out
	}
	call("", "GET", "/v1/app-store/account", nil, http.StatusUnauthorized)
	acc := call("alice", "GET", "/v1/app-store/account", nil, 200)
	token, _ := acc["appAccountToken"].(string)
	if products, _ := acc["products"].([]any); len(token) != 36 || len(products) != 3 || acc["environment"] != "APP_STORE_ENVIRONMENT_SANDBOX" {
		t.Fatalf("account: %v", acc)
	}
	pack := s.Buy(appstoretest.Purchase{Product: "points.100", Token: token, Price: 9990, Currency: "USD"})
	in := map[string]any{"signed_transaction": s.Signed(pack.ID)}
	got := call("alice", "POST", "/v1/app-store/transactions", in, 200)["payment"].(map[string]any)
	if got["provider"] != "PROVIDER_APP_STORE" || got["flow"] != "FLOW_APP_STORE" || got["status"] != "PAYMENT_STATUS_SUCCEEDED" || got["providerTradeId"] != pack.ID {
		t.Fatalf("payment: %v", got)
	}
	call("bob", "POST", "/v1/app-store/transactions", in, http.StatusForbidden)
	if b := call("alice", "GET", "/v1/customers/alice/balances/PTS", nil, 200); b["purchased"] != "100" {
		t.Fatalf("balance: %v", b)
	}
	sub := s.Subscribe(appstoretest.Purchase{Product: "pro.month", Token: token, Price: 9990, Currency: "USD"})
	notify := func(body []byte, want int) {
		t.Helper()
		resp := must(http.Post(base+"/appstore/notify", "application/json", bytes.NewReader(body)))
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("notification: %d, want %d", resp.StatusCode, want)
		}
	}
	notify(s.Notification("SUBSCRIBED", "INITIAL_BUY", sub.ID, false), 200)
	notify(s.Notification("TEST", "", "", false), 200)
	notify([]byte(`{"signedPayload":"a.b.c"}`), http.StatusBadRequest)
	s.Environment = appstore.Production
	notify(s.Notification("TEST", "", "", false), 200) // Another environment's: ignored.
	s.Environment = appstore.Sandbox
	s.Fail(500, 0, nil)
	s.Fail(500, 0, nil)
	s.Fail(500, 0, nil)
	notify(s.Notification("DID_RENEW", "", sub.ID, false), http.StatusInternalServerError)

	subs := call("alice", "GET", "/v1/subscriptions", nil, 200)["subscriptions"].([]any)
	if len(subs) != 1 {
		t.Fatalf("subscriptions: %v", subs)
	}
	one := subs[0].(map[string]any)
	if one["provider"] != "PROVIDER_APP_STORE" || one["status"] != "SUBSCRIPTION_STATUS_ACTIVE" || one["manageUrl"] == "" ||
		one["appStoreOriginalTransactionId"] != sub.Original {
		t.Fatalf("subscription: %v", one)
	}
	refused := call("alice", "POST", "/v1/subscriptions/"+one["id"].(string)+":cancel", map[string]any{}, http.StatusBadRequest)
	if raw := string(must(json.Marshal(refused))); !strings.Contains(raw, "TILL_APP_STORE_MANAGED") || !strings.Contains(raw, "apps.apple.com/account/subscriptions") {
		t.Fatalf("cancel: %s", raw)
	}
	if plans := call("alice", "GET", "/v1/plans", nil, 200); plans["plans"] != nil && len(plans["plans"].([]any)) != 0 {
		t.Fatalf("plans: %v", plans)
	}
}
