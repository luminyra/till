package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/luminyra/till/internal/adapter/appstore"
	"github.com/luminyra/till/internal/adapter/appstore/appstoretest"
	"github.com/luminyra/till/internal/adapter/provider"
	"github.com/luminyra/till/internal/adapter/providers"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/till"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestParse(t *testing.T) {
	cfg, err := parse(nil, env(nil), io.Discard)
	if err != nil || cfg.addr != ":12113" || cfg.keysDir != "appstore-fake" || len(cfg.products) != 0 {
		t.Fatalf("defaults: %+v, %v", cfg, err)
	}
	cfg, err = parse([]string{"-product", "pro=9990:USD:720h"}, env(map[string]string{"APPSTORE_FAKE_PRODUCTS": "points=1990:USD, tip=0:EUR",
		"APPSTORE_FAKE_NOTIFY_DELAY": "1s"}), io.Discard)
	if err != nil || len(cfg.products) != 3 || cfg.products["pro"].period != 720*time.Hour || cfg.products["points"].price != 1990 || cfg.notifyDelay != time.Second {
		t.Fatalf("products: %+v, %v", cfg, err)
	}
	for name, args := range map[string][]string{"url": {"-public-url", "x"}, "notify url": {"-notify-url", "x"}, "keys": {"-keys-dir", ""},
		"delay": {"-notify-delay", "-1s"}, "argument": {"x"}, "flag": {"-nope"}, "product": {"-product", "a"}, "price": {"-product", "a=x:USD"},
		"currency": {"-product", "a=1:usd"}, "period": {"-product", "a=1:USD:month"}} {
		if _, err := parse(args, env(nil), io.Discard); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	for _, m := range []map[string]string{{"APPSTORE_FAKE_NOTIFY_DELAY": "soon"}, {"APPSTORE_FAKE_PRODUCTS": "a"}} {
		if _, err := parse(nil, env(m), io.Discard); err == nil {
			t.Errorf("%v: want an error", m)
		}
	}
	var help bytes.Buffer
	if _, err := parse([]string{"-h"}, env(nil), &help); err == nil || !strings.Contains(help.String(), "NOT the App Store") {
		t.Errorf("help: %q", help.String())
	}
}

// fresh connects anew for each request: a connection kept from before the
// fake restarted would fail a POST, which is not tried again.
var fresh = &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}

func post(t *testing.T, target string, form url.Values, want int) view {
	t.Helper()
	resp, err := fresh.PostForm(target, form)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != want {
		t.Fatalf("%s: %d %s", target, resp.StatusCode, body)
	}
	var v view
	if want == http.StatusOK {
		if err := json.Unmarshal(body, &v); err != nil {
			t.Fatal(err)
		}
	}
	return v
}

func TestFake(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "keys")
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	base := "http://" + addr

	bodies := make(chan []byte, 20)
	var refuse atomic.Int32
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if refuse.Add(-1) >= 0 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		bodies <- body
	}))
	defer hook.Close()
	start := func() (stop func()) {
		ctx, cancel := context.WithCancel(t.Context())
		ready, done := make(chan string, 1), make(chan error, 1)
		go func() {
			done <- run(ctx, []string{"-addr", addr, "-public-url", base, "-keys-dir", dir, "-notify-url", hook.URL, "-notify-delay", "0s",
				"-product", "points=1990:USD", "-product", "pro=9990:USD:720h", "-product", "max=19990:USD:720h"}, env(nil), io.Discard, ready)
		}()
		select {
		case <-ready:
		case err := <-done:
			t.Fatal(err)
		}
		return func() {
			cancel()
			if err := <-done; err != nil {
				t.Error(err)
			}
		}
	}
	stop := start()

	// The section it wrote is one that till takes.
	section, err := os.ReadFile(filepath.Join(dir, tillConfigFile))
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "till.toml")
	doc := `apps = [{ id = "shop", keys = ["till_sk_0123456789abcdefghijklmnopqrstuv"], appstore = { bundle_id = "com.example.shop", subscription_group = "20990001" }, packs = [{ id = "p", amount = 199, currency = "usd", credit = 1, appstore_products = ["points"] }] }]
database = { url = "postgres://till@localhost/till" }
` + string(section)
	if err := os.WriteFile(file, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	in, _, err := till.ReadOld(file, func(string) (string, bool) { return "", false }, providers.CallbackPath)
	if err != nil || len(in.Channels) != 1 {
		t.Fatalf("%+v, %v\n%s", in, err, doc)
	}
	known, err := providers.New(providers.Options{Allow: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}})
	if err != nil {
		t.Fatal(err)
	}
	values := maps.Clone(in.Channels[0].Plain)
	maps.Copy(values, in.Channels[0].Secrets)
	opened, err := known.Open(domain.AppStore, values, []appstore.App{{BundleID: in.Apps[0].BundleID}})
	if err != nil {
		t.Fatal(err)
	}
	if a, err := opened.Verify(t.Context()); err != nil || a.Live || !a.Simulated {
		t.Fatalf("account %+v, %v", a, err)
	}

	client := func() *appstore.Client {
		key, err := os.ReadFile(filepath.Join(dir, apiKeyFile))
		if err != nil {
			t.Fatal(err)
		}
		root, err := os.ReadFile(filepath.Join(dir, rootFile))
		if err != nil {
			t.Fatal(err)
		}
		pk, err := appstore.ParseKey(key)
		if err != nil {
			t.Fatal(err)
		}
		roots, err := provider.ParseCertificates(root)
		if err != nil {
			t.Fatal(err)
		}
		c, err := appstore.New(appstore.Config{IssuerID: appstoretest.IssuerID, KeyID: appstoretest.KeyID, PrivateKey: pk, Roots: roots,
			Environment: appstore.Sandbox, BaseURL: base, Apps: []appstore.App{{BundleID: appstoretest.BundleID}}})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	c := client()
	notified := func(typ string) {
		t.Helper()
		select {
		case body := <-bodies:
			n, err := c.ParseNotification(t.Context(), body)
			if err != nil || n.Type != typ {
				t.Fatalf("notified of %s, want %s: %v", n.Type, typ, err)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("no %s", typ)
		}
	}
	token := "6e0d1c6e-0000-4000-8000-000000000001"
	refuse.Store(1)
	bought := post(t, base+"/fake/purchases", url.Values{"product": {"points"}, "token": {token}, "quantity": {"2"}}, 200)
	notified("ONE_TIME_CHARGE")
	tx, err := c.VerifyTransaction(t.Context(), appstoretest.BundleID, bought.Signed)
	if err != nil || tx.AccountToken != token || tx.Price != 3980 || tx.Quantity != 2 {
		t.Fatalf("%+v, %v", tx, err)
	}
	post(t, base+"/fake/transactions/"+bought.ID+"/refund", url.Values{"percent": {"50"}}, 200)
	notified("REFUND")
	post(t, base+"/fake/transactions/"+bought.ID+"/reverse-refund", nil, 200)
	notified("REFUND_REVERSED")
	sub := post(t, base+"/fake/purchases", url.Values{"product": {"pro"}, "token": {token}, "trial": {"true"}}, 200)
	notified("SUBSCRIBED")
	path := base + "/fake/subscriptions/" + sub.Original + "/"
	for _, step := range []struct {
		do, typ string
		status  appstore.Status
	}{{"renew", "DID_RENEW", appstore.Active}, {"grace", "DID_FAIL_TO_RENEW", appstore.GracePeriod}, {"fail", "DID_FAIL_TO_RENEW", appstore.BillingRetry},
		{"renew", "DID_RENEW", appstore.Active}, {"cancel", "DID_CHANGE_RENEWAL_STATUS", appstore.Active}, {"resume", "DID_CHANGE_RENEWAL_STATUS", appstore.Active},
		{"upgrade", "DID_CHANGE_RENEWAL_PREF", appstore.Active}, {"expire", "EXPIRED", appstore.Expired}} {
		post(t, path+step.do, url.Values{"product": {"max"}}, 200)
		notified(step.typ)
		st, err := c.Subscription(t.Context(), appstoretest.BundleID, sub.Original)
		if err != nil || st.Status != step.status {
			t.Fatalf("%s: %s, %v", step.do, st.Status, err)
		}
	}
	post(t, base+"/fake/purchases", url.Values{"product": {"pro"}, "token": {token}}, 200)
	notified("SUBSCRIBED")
	for target, want := range map[string]int{"purchases?product=nope": 404, "purchases?product=points&quantity=0": 400, "transactions/1/refund": 404,
		"transactions/1/refund?percent=101": 400, "subscriptions/1/renew": 404, "subscriptions/1/upgrade?product=points": 404} {
		post(t, base+"/fake/"+target, nil, want)
	}
	resp, err := fresh.Get(base + "/fake/transactions")
	if err != nil {
		t.Fatal(err)
	}
	var all struct{ Transactions []view }
	if err := json.NewDecoder(resp.Body).Decode(&all); err != nil || len(all.Transactions) != 6 {
		t.Fatalf("%d transactions, %v", len(all.Transactions), err)
	}
	_ = resp.Body.Close()
	stop()
	// A POST on a connection to the one that stopped is not sent again.
	http.DefaultClient.CloseIdleConnections()

	// Its keys last: till trusts it after a restart.
	stop = start()
	defer stop()
	again := post(t, base+"/fake/purchases", url.Values{"product": {"points"}, "token": {token}}, 200)
	if _, err := client().Transaction(t.Context(), appstoretest.BundleID, again.ID); err != nil {
		t.Fatalf("after a restart: %v", err)
	}
}

func TestLoadKeysRefusesHalf(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, rootFile), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadKeys(dir); err == nil {
		t.Fatal("a directory with one of its files was taken")
	}
}
