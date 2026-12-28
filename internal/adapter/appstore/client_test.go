package appstore_test

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/luminyra/resil"
	"github.com/luminyra/till/internal/adapter/appstore"
	"github.com/luminyra/till/internal/adapter/appstore/appstoretest"
	"github.com/luminyra/till/internal/adapter/provider"
)

var points = appstoretest.Purchase{Product: "points.100", Token: "6E0D1C6E-0000-4000-8000-000000000001", Price: 1990, Currency: "USD"}

func newClient(t *testing.T, change ...func(*appstoretest.Server, *appstore.Config)) (*appstoretest.Server, *appstore.Client) {
	t.Helper()
	s := appstoretest.New()
	t.Cleanup(s.Close)
	cfg := s.Config()
	cfg.Retry = resil.Retry{Attempts: 2, Delay: time.Millisecond}
	for _, f := range change {
		f(s, &cfg)
	}
	c, err := appstore.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return s, c
}

func TestVerifyTransaction(t *testing.T) {
	s, c := newClient(t)
	bought := s.Buy(points)
	got, err := c.VerifyTransaction(t.Context(), appstoretest.BundleID, s.Signed(bought.ID))
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != bought.ID || got.ProductID != "points.100" || got.Price != 1990 || got.Currency != "USD" || got.Quantity != 1 ||
		got.AccountToken != strings.ToLower(points.Token) || got.Type != appstore.Consumable || !got.RevokedAt.IsZero() {
		t.Fatalf("%+v", got)
	}
	// The certificates' status is asked for once, both of them.
	if _, err := c.VerifyTransaction(t.Context(), appstoretest.BundleID, s.Signed(bought.ID)); err != nil || s.Calls("ocsp") != 2 {
		t.Fatalf("%d questions to the responder, %v", s.Calls("ocsp"), err)
	}
}

func TestVerifyRefuses(t *testing.T) {
	s, c := newClient(t)
	id := s.Buy(points).ID
	good := s.Signed(id)
	parts := strings.Split(good, ".")
	ocsp := s.URL + "/ocsp"
	signer := func(root appstoretest.Root, o appstoretest.SignerOptions) string {
		o.OCSP = ocsp
		return s.SignWith(appstoretest.NewSigner(root, o), id)
	}
	header := func(f func(map[string]any)) string {
		return s.SignWith(appstoretest.NewSigner(s.Root, appstoretest.SignerOptions{OCSP: ocsp}), id, f)
	}
	payload, _ := base64.RawURLEncoding.DecodeString(parts[1])
	forged := base64.RawURLEncoding.EncodeToString([]byte(strings.Replace(string(payload), "1990", "1", 1)))
	for name, signed := range map[string]string{
		"empty": "", "two parts": parts[0] + "." + parts[1], "four parts": good + ".x", "too long": strings.Repeat("a", 300<<10),
		"header not base64": "*." + parts[1] + "." + parts[2], "header not JSON": "YQ." + parts[1] + "." + parts[2],
		"changed payload":     parts[0] + "." + forged + "." + parts[2],
		"changed signature":   parts[0] + "." + parts[1] + "." + base64.RawURLEncoding.EncodeToString(make([]byte, 64)),
		"short signature":     parts[0] + "." + parts[1] + ".AAAA",
		"another root":        signer(appstoretest.NewRoot(), appstoretest.SignerOptions{}),
		"no leaf marker":      signer(s.Root, appstoretest.SignerOptions{NoLeafMarker: true}),
		"no authority marker": signer(s.Root, appstoretest.SignerOptions{NoIntermediateMarker: true}),
		"expired leaf":        signer(s.Root, appstoretest.SignerOptions{Expired: true}),
		"no responder":        s.SignWith(appstoretest.NewSigner(s.Root, appstoretest.SignerOptions{}), id),
		"alg none":            header(func(h map[string]any) { h["alg"] = "none" }),
		"alg HS256":           header(func(h map[string]any) { h["alg"] = "HS256" }),
		"critical":            header(func(h map[string]any) { h["crit"] = []string{"exp"} }),
		"no chain":            header(func(h map[string]any) { delete(h, "x5c") }),
		"chain of two":        header(func(h map[string]any) { h["x5c"] = h["x5c"].([]string)[:2] }),
		"chain not base64":    header(func(h map[string]any) { h["x5c"] = []string{"*", "*", "*"} }),
		"chain not certs":     header(func(h map[string]any) { h["x5c"] = []string{"YQ==", "YQ==", "YQ=="} }),
	} {
		if _, err := c.VerifyTransaction(t.Context(), appstoretest.BundleID, signed); !errors.Is(err, appstore.ErrUntrusted) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := c.VerifyTransaction(t.Context(), "com.example.other", good); !errors.Is(err, appstore.ErrUntrusted) {
		t.Errorf("another bundle: %v", err)
	}
	for name, change := range map[string]func(map[string]any){
		"no transaction": func(p map[string]any) { delete(p, "transactionId") }, "path in ID": func(p map[string]any) { p["transactionId"] = "../1" },
		"no product": func(p map[string]any) { p["productId"] = "" }, "negative price": func(p map[string]any) { p["price"] = -1 },
		"no signing time": func(p map[string]any) { delete(p, "signedDate") }, "price is text": func(p map[string]any) { p["price"] = "1" },
	} {
		var p map[string]any
		if err := json.Unmarshal(payload, &p); err != nil {
			t.Fatal(err)
		}
		change(p)
		if _, err := c.VerifyTransaction(t.Context(), appstoretest.BundleID, s.SignPayload(p)); !errors.Is(err, appstore.ErrUntrusted) {
			t.Errorf("%s: %v", name, err)
		}
	}
	other, err := s.Change(id, func(tx *appstoretest.Transaction) { tx.Environment = appstore.Production })
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.VerifyTransaction(t.Context(), appstoretest.BundleID, s.Signed(other.ID))
	if e, ok := errors.AsType[*appstore.EnvironmentError](err); !ok || e.Got != appstore.Production || e.Error() == "" {
		t.Errorf("another environment: %v", err)
	}
}

func TestRevokedCertificates(t *testing.T) {
	now := time.Now()
	s, c := newClient(t, func(s *appstoretest.Server, cfg *appstore.Config) {
		s.Now = func() time.Time { return now }
	})
	id := s.Buy(points).ID
	verify := func() error {
		_, err := c.VerifyTransaction(t.Context(), appstoretest.BundleID, s.Signed(id))
		return err
	}
	s.SetOCSPDown(true)
	if err := verify(); err == nil || errors.Is(err, appstore.ErrUntrusted) || provider.Rejected(err) != nil {
		t.Fatalf("the responder is down, which is temporary: %v", err)
	}
	s.SetOCSPDown(false)
	if err := verify(); err != nil {
		t.Fatal(err)
	}
	// An answer lasts while the responder is down, until its own end.
	s.SetOCSPDown(true)
	now = now.Add(time.Hour)
	if err := verify(); err != nil {
		t.Fatalf("an hour later: %v", err)
	}
	now = now.Add(12 * time.Hour)
	if err := verify(); err == nil {
		t.Fatal("an answer was used beyond its time")
	}
	s.SetOCSPDown(false)
	s.SetRevoked(true)
	if err := verify(); !errors.Is(err, appstore.ErrUntrusted) {
		t.Fatalf("revoked: %v", err)
	}
	cfg := s.Config()
	cfg.SkipOCSP = true
	off, err := appstore.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := off.VerifyTransaction(t.Context(), appstoretest.BundleID, s.Signed(id)); err != nil {
		t.Fatalf("without OCSP: %v", err)
	}
}

func TestTransactionAndErrors(t *testing.T) {
	s, c := newClient(t)
	bought := s.Buy(points)
	if _, err := s.Refund(bought.ID, 40_000); err != nil {
		t.Fatal(err)
	}
	got, err := c.Transaction(t.Context(), appstoretest.BundleID, bought.ID)
	if err != nil || got.RevokedAt.IsZero() || got.RevokedShare != 40_000 || got.Refunded(199) != 80 || got.Refunded(0) != 0 {
		t.Fatalf("%+v, %v", got, err)
	}
	if _, err := c.Transaction(t.Context(), appstoretest.BundleID, "99"); !appstore.IsNotFound(err) || provider.Rejected(err) == nil {
		t.Fatalf("unknown: %v", err)
	}
	if _, err := c.Transaction(t.Context(), appstoretest.BundleID, "../x"); !errors.Is(err, appstore.ErrUntrusted) {
		t.Fatalf("path: %v", err)
	}
	read := func() error {
		_, err := c.Transaction(t.Context(), appstoretest.BundleID, bought.ID)
		return err
	}
	calls := s.Calls("transactions")
	s.Fail(500, 5000001, nil)
	if err := read(); err != nil || s.Calls("transactions") != calls+2 {
		t.Fatalf("a server error is tried again: %v", err)
	}
	// 404, but listed under "Errors to retry".
	s.Fail(404, 4040002, nil)
	if err := read(); err != nil {
		t.Fatalf("a retryable 404: %v", err)
	}
	s.Fail(401, 0, nil)
	calls = s.Calls("transactions")
	if err := read(); !provider.KeyRefused(err) || provider.Rejected(err) != nil || s.Calls("transactions") != calls+1 {
		t.Fatalf("a refused token: %v after %d calls", err, s.Calls("transactions")-calls)
	}
	// Retry-After is a time in milliseconds: soon is waited for, late not.
	at := func(d time.Duration) http.Header {
		return http.Header{"Retry-After": {strconv.FormatInt(time.Now().Add(d).UnixMilli(), 10)}}
	}
	s.Fail(429, 4290000, at(20*time.Millisecond))
	if err := read(); err != nil {
		t.Fatalf("limited for a moment: %v", err)
	}
	calls = s.Calls("transactions")
	s.Fail(429, 4290000, at(time.Hour))
	if err := read(); err == nil || provider.Rejected(err) != nil || s.Calls("transactions") != calls+1 {
		t.Fatalf("limited for an hour: %v after %d calls", err, s.Calls("transactions")-calls)
	}
}

func TestSubscriptionAndHistory(t *testing.T) {
	s, c := newClient(t)
	s.PageSize = 2
	first := s.Subscribe(appstoretest.Purchase{Product: "pro.month", Price: 9990, Currency: "USD", Token: points.Token})
	for range 4 {
		if _, err := s.Renew(first.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.SetRenews(first.ID, false); err != nil {
		t.Fatal(err)
	}
	got, err := c.Subscription(t.Context(), appstoretest.BundleID, first.ID)
	if err != nil || got.Status != appstore.Active || got.Renews || got.Latest.OriginalID != first.ID || got.Latest.Group != appstoretest.Group {
		t.Fatalf("%+v, %v", got, err)
	}
	pages, seen := 0, 0
	each := func(more bool) func([]appstore.Transaction) (bool, error) {
		return func(list []appstore.Transaction) (bool, error) {
			pages, seen = pages+1, seen+len(list)
			return more, nil
		}
	}
	if err := c.Transactions(t.Context(), appstoretest.BundleID, appstoretest.Group, first.ID, each(true)); err != nil || pages != 3 || seen != 5 {
		t.Fatalf("%d in %d pages, %v", seen, pages, err)
	}
	pages, seen = 0, 0
	if err := c.Transactions(t.Context(), appstoretest.BundleID, appstoretest.Group, first.ID, each(false)); err != nil || pages != 1 {
		t.Fatalf("%d pages, %v", pages, err)
	}
	pack := s.Buy(points)
	if _, err := c.Subscription(t.Context(), appstoretest.BundleID, pack.ID); err == nil || provider.Rejected(err) != nil {
		t.Fatalf("not a subscription: %v", err)
	}
	if _, err := s.SetStatus(first.ID, 9); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Subscription(t.Context(), appstoretest.BundleID, first.ID); err == nil || provider.Rejected(err) != nil {
		t.Fatalf("a status of tomorrow: %v", err)
	}
	for st, want := range map[appstore.Status]string{appstore.Active: "active", appstore.Expired: "expired", appstore.BillingRetry: "billing_retry",
		appstore.GracePeriod: "grace_period", appstore.Revoked: "revoked", 7: "unknown"} {
		if st.String() != want {
			t.Errorf("%d: %s", st, st)
		}
	}
}

func TestNotifications(t *testing.T) {
	s, c := newClient(t)
	id := s.Buy(points).ID
	n, err := c.ParseNotification(t.Context(), s.Notification("ONE_TIME_CHARGE", "", id, false))
	if err != nil || n.ID == "" || n.Type != "ONE_TIME_CHARGE" || n.Transaction == nil || n.Transaction.ID != id {
		t.Fatalf("%+v, %v", n, err)
	}
	if n, err := c.ParseNotification(t.Context(), s.Notification("TEST", "", "", false)); err != nil || n.Transaction != nil {
		t.Fatalf("TEST: %+v, %v", n, err)
	}
	wrap := func(p map[string]any) []byte {
		body, _ := json.Marshal(map[string]string{"signedPayload": s.SignPayload(p)})
		return body
	}
	base := map[string]any{"notificationType": "X", "notificationUUID": "u", "version": "2.0", "signedDate": time.Now().UnixMilli()}
	if n, err := c.ParseNotification(t.Context(), wrap(base)); err != nil || n.Transaction != nil {
		t.Fatalf("a kind that till does not know: %v", err)
	}
	with := func(k string, v any) map[string]any {
		out := map[string]any{k: v}
		for name, value := range base {
			if name != k {
				out[name] = value
			}
		}
		return out
	}
	for name, body := range map[string][]byte{
		"not JSON": []byte("x"), "no payload": []byte(`{}`), "version 1": wrap(with("version", "1.0")),
		"another app": wrap(with("summary", map[string]any{"bundleId": "com.example.other", "environment": "Sandbox"})),
		"a transaction, not a notification": func() []byte {
			b, _ := json.Marshal(map[string]string{"signedPayload": s.Signed(id)})
			return b
		}(),
	} {
		if _, err := c.ParseNotification(t.Context(), body); !errors.Is(err, appstore.ErrUntrusted) {
			t.Errorf("%s: %v", name, err)
		}
	}
	_, err = c.ParseNotification(t.Context(), wrap(with("appData", map[string]any{"bundleId": appstoretest.BundleID, "environment": "Production"})))
	if _, ok := errors.AsType[*appstore.EnvironmentError](err); !ok {
		t.Errorf("another environment: %v", err)
	}

	s.PageSize = 1
	s.Notification("REFUND", "", id, true)
	s.Notification("ONE_TIME_CHARGE", "", id, true)
	var got []string
	err = c.MissedNotifications(t.Context(), appstoretest.BundleID, time.Now().Add(-time.Hour), time.Now().Add(time.Minute), func(n appstore.Notification, err error) error {
		got = append(got, n.Type)
		return err
	})
	if err != nil || len(got) != 2 {
		t.Fatalf("missed: %v, %v", got, err)
	}
	stop := errors.New("stop")
	if err := c.MissedNotifications(t.Context(), appstoretest.BundleID, time.Now().Add(-time.Hour), time.Now().Add(time.Minute),
		func(appstore.Notification, error) error { return stop }); !errors.Is(err, stop) {
		t.Fatalf("stopped: %v", err)
	}
}

func TestProductionNamesTheApp(t *testing.T) {
	s, c := newClient(t, func(s *appstoretest.Server, cfg *appstore.Config) {
		s.Environment, cfg.Environment = appstore.Production, appstore.Production
	})
	if c.Environment() != appstore.Production {
		t.Fatal("environment")
	}
	if _, err := c.ParseNotification(t.Context(), s.Notification("TEST", "", "", false)); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]string{"signedPayload": s.SignPayload(map[string]any{"notificationType": "TEST", "notificationUUID": "u",
		"version": "2.0", "signedDate": time.Now().UnixMilli(), "data": map[string]any{"bundleId": appstoretest.BundleID, "environment": "Production", "appAppleId": 7}})})
	if _, err := c.ParseNotification(t.Context(), body); !errors.Is(err, appstore.ErrUntrusted) {
		t.Fatalf("another app's Apple ID: %v", err)
	}
	if appstore.BaseURL(appstore.Production) != appstore.ProductionURL || appstore.BaseURL(appstore.Sandbox) != appstore.SandboxURL ||
		appstore.Production.HistoryAge() <= appstore.Sandbox.HistoryAge() {
		t.Fatal("environments")
	}
}

func TestMinor(t *testing.T) {
	for _, c := range []struct {
		milli    int64
		currency string
		want     int64
	}{{1990, "USD", 199}, {3300000, "KRW", 3300}, {300000, "JPY", 300}, {1500, "KWD", 1500}, {4999, "EUR", 500}, {0, "USD", 0}, {12_345_670_000, "IDR", 1_234_567_000}} {
		if got, err := appstore.Minor(c.milli, c.currency); err != nil || got != c.want {
			t.Errorf("%d %s: %d, %v; want %d", c.milli, c.currency, got, err, c.want)
		}
	}
	for _, bad := range []int64{-1, 1 << 62} {
		if _, err := appstore.Minor(bad, "USD"); err == nil {
			t.Errorf("%d passed", bad)
		}
	}
}

func TestNewAndParseKey(t *testing.T) {
	s := appstoretest.New()
	defer s.Close()
	key, err := appstore.ParseKey(appstoretest.KeyPEM(s.Key))
	if err != nil || !key.Equal(s.Key) {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "-----BEGIN PRIVATE KEY-----\nYQ==\n-----END PRIVATE KEY-----\n"} {
		if _, err := appstore.ParseKey([]byte(bad)); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
	for name, change := range map[string]func(*appstore.Config){
		"issuer": func(c *appstore.Config) { c.IssuerID = "" }, "key": func(c *appstore.Config) { c.PrivateKey = nil },
		"environment": func(c *appstore.Config) { c.Environment = "Xcode" },
		"Apple ID":    func(c *appstore.Config) { c.Environment, c.Apps = appstore.Production, []appstore.App{{BundleID: "a"}} },
		"retry":       func(c *appstore.Config) { c.Retry.Attempts = -1 },
	} {
		cfg := s.Config()
		change(&cfg)
		if _, err := appstore.New(cfg); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
