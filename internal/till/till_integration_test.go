//go:build integration

package till_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/luminyra/cask"
	"github.com/luminyra/cask/casktest"
	"github.com/luminyra/dove"
	"github.com/luminyra/hail"
	"github.com/luminyra/seal"
	"github.com/luminyra/seal/pass"
	"github.com/luminyra/seal/safe"
	paymentv1 "github.com/luminyra/till/api/gen/go/till/payment/v1"
	"github.com/luminyra/till/event"
	"github.com/luminyra/till/internal/adapter/stripe/stripetest"
	"github.com/luminyra/till/internal/till"
	"github.com/nats-io/nats-server/v2/server"
	natsgo "github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	appID         = "shop"
	tillKey       = "till_sk_0123456789abcdefghijklmnopqrstuv"
	webhookSecret = "whsec_test_endpoint"
	issuer        = "https://ward.test"
)

var (
	hookSecret    = hail.NewSecret()
	wardSecret    = hail.NewSecret()
	gatewaySecret = bytes.Repeat([]byte{7}, 32)
)

// startNATS runs a NATS server with JetStream for the test.
func startNATS(t testing.TB) string {
	t.Helper()
	s, err := server.NewServer(&server.Options{
		Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: t.TempDir(), NoLog: true, NoSigs: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	go s.Start()
	if !s.ReadyForConnections(10 * time.Second) {
		t.Fatal("NATS did not start")
	}
	t.Cleanup(func() { s.Shutdown(); s.WaitForShutdown() })
	return s.ClientURL()
}

// receiver is an app's backend that takes till's webhooks.
type receiver struct {
	*httptest.Server
	mu     sync.Mutex
	events []event.Message[json.RawMessage]
	got    chan string
}

func startReceiver(t *testing.T) *receiver {
	r := &receiver{got: make(chan string, 100)}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		if err := hail.Verify(req.Header, body, hookSecret); err != nil {
			t.Errorf("webhook signature: %v", err)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		m, err := event.Decode[json.RawMessage](req.Header.Get("webhook-id"), body)
		if err != nil {
			t.Errorf("webhook body: %v", err)
		}
		r.mu.Lock()
		r.events = append(r.events, m)
		r.mu.Unlock()
		r.got <- string(m.Type)
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(r.Close)
	return r
}

func (r *receiver) wait(t *testing.T, want string) {
	t.Helper()
	select {
	case got := <-r.got:
		if got != want {
			t.Fatalf("webhook %s; want %s", got, want)
		}
	case <-time.After(15 * time.Second):
		t.Fatalf("no webhook %s", want)
	}
}

type app struct {
	t        *testing.T
	fake     *stripetest.Server
	http     string
	internal string
	admin    string
	conn     *grpc.ClientConn
	payments paymentv1.PaymentServiceClient
	credits  paymentv1.CreditServiceClient
	subs     paymentv1.SubscriptionServiceClient
	tokens   *seal.Signer
	keys     *seal.KeyRing
	gateway  *pass.Signer
	jwks     *httptest.Server // ward's keys.
	nats     string
	hooks    *receiver
	db       *cask.DB
	cfg      till.Config
	logs     func() string
}

// start runs till with a database of its own, and with the variables of more
// besides those that every test needs.
func start(t *testing.T, more ...map[string]string) *app {
	t.Helper()
	key, err := seal.GenerateKey("EdDSA")
	if err != nil {
		t.Fatal(err)
	}
	ring, err := seal.NewKeyRing(key)
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := seal.NewSigner(seal.SignerConfig{Issuer: issuer, Keys: ring, Type: "at+jwt"})
	if err != nil {
		t.Fatal(err)
	}
	jwks := httptest.NewServer(ring.Handler(time.Minute))
	t.Cleanup(jwks.Close)
	gateway, err := pass.NewSigner(pass.SignerConfig{Secret: gatewaySecret})
	if err != nil {
		t.Fatal(err)
	}
	fake := stripetest.New()
	t.Cleanup(fake.Close)
	fake.AddPrice("price_pro", 1500, "usd", "month", 1)
	fake.AddPrice("price_team", 4000, "usd", "month", 1)
	hooks := startReceiver(t)
	natsURL := startNATS(t)
	for _, m := range more {
		if own := m["TILL_EVENTS_NATS_URL"]; own != "" {
			natsURL = own
		}
	}
	dbURL := casktest.URL(t, "TILL_TEST_DATABASE_URL")

	old := fmt.Sprintf(`apps = [{ id = "shop", keys = ["%s"], top_up = { currencies = ["usd"], min = 100, max = 100000 }, plans = [{ id = "pro", name = "Pro", stripe_price = "price_pro", user_selectable = true }, { id = "team", name = "Team", stripe_price = "price_team", trial_days = 7 }], packs = [{ id = "pts-100", name = "100 points", amount = 990, currency = "usd", credit = 100, credit_currency = "pts", user_selectable = true }], webhook = { enabled = true, url = %q, secrets = [%q] } }, { id = "other", keys = ["till_sk_otherotherotherotherotherother12"] }]
stripe = { secret_key = %q, webhook_secrets = [%q, "whsec_old"], base_url = %q }
`, tillKey, hooks.URL, hookSecret.Encode(), stripetest.SecretKey, webhookSecret, fake.URL)
	env := map[string]string{
		"TILL_SECRETS_KEY":             masterKey,
		"TILL_CHANNELS_ALLOW_NETWORKS": "127.0.0.0/8",
		"TILL_DATABASE_URL":            dbURL,
		"TILL_HTTP_ADDR":               "127.0.0.1:0",
		"TILL_HTTP_PUBLIC_URL":         "https://till.example",
		"TILL_GRPC_ADDR":               "127.0.0.1:0",
		"TILL_INTERNAL_ADDR":           "127.0.0.1:0",
		"TILL_AUTH_ISSUER":             issuer,
		"TILL_AUTH_JWKS_URL":           jwks.URL,
		"TILL_AUTH_GATEWAY_SECRETS":    base64.StdEncoding.EncodeToString(gatewaySecret),
		"TILL_EVENTS_ENABLED":          "true",
		"TILL_EVENTS_NATS_URL":         natsURL,
		"TILL_EVENTS_INTERVAL":         "50ms",
		"TILL_WEBHOOKS_INTERVAL":       "50ms",
		"TILL_PAYMENTS_POLL_INTERVAL":  "200ms",
		"TILL_LIFECYCLE_DRAIN_DELAY":   "0s",
		"TILL_PUSH_ENABLED":            "true",
		"TILL_PUSH_NATS_URL":           natsURL,
		"TILL_ADMIN_CONSOLE_APP":       consoleApp,
		"TILL_ADMIN_ADDR":              "127.0.0.1:0",
		"TILL_ADMIN_CORS_ORIGINS":      consoleOrigin,
		"TILL_WARD_EVENTS_ENABLED":     "true",
		"TILL_WARD_EVENTS_NATS_URL":    natsURL,
		"TILL_WARD_WEBHOOK_SECRETS":    wardSecret.Encode(),
	}
	for _, m := range more {
		maps.Copy(env, m)
	}
	cfg := imported(t, old, `log = { level = "debug" }`, env, nil)
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan map[string]net.Addr, 1)
	done := make(chan error, 1)
	logs := &bytes.Buffer{}
	var logMu sync.Mutex
	go func() {
		done <- till.Serve(ctx, cfg, till.Options{Version: "test", Log: lockedWriter{&logMu, logs}, Started: func(a map[string]net.Addr) { started <- a }})
	}()
	var addrs map[string]net.Addr
	select {
	case addrs = <-started:
	case err := <-done:
		t.Fatalf("till stopped: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("till did not start")
	}
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("till: %v", err)
		}
		if t.Failed() {
			logMu.Lock()
			t.Log(logs.String())
			logMu.Unlock()
		}
	})
	conn, err := grpc.NewClient(addrs["grpc"].String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	db, err := cask.Open("pgx", cask.PoolConfig{URL: dbURL}, cask.Config{Dialect: cask.Postgres})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return &app{t: t, fake: fake, http: "http://" + addrs["http"].String(), internal: "http://" + addrs["internal"].String(),
		admin: "http://" + addrs["admin"].String(),
		conn:  conn, payments: paymentv1.NewPaymentServiceClient(conn), credits: paymentv1.NewCreditServiceClient(conn),
		subs:   paymentv1.NewSubscriptionServiceClient(conn),
		tokens: tokens, keys: ring, jwks: jwks, gateway: gateway, nats: natsURL, hooks: hooks, db: db, cfg: cfg, logs: func() string {
			logMu.Lock()
			defer logMu.Unlock()
			return logs.String()
		}}
}

// masterKey seals the secrets in the databases of the tests.
var masterKey = safe.GenerateKey()

// imported moves the providers and the apps of an old configuration into the
// database, as an operator does once, and returns the new one.
func imported(t *testing.T, old, doc string, env map[string]string, now func() time.Time) till.Config {
	t.Helper()
	dir := t.TempDir()
	was, file := filepath.Join(dir, "old.toml"), filepath.Join(dir, "till.toml")
	for name, content := range map[string]string{was: old, file: doc} {
		if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	lookup := func(name string) (string, bool) { v, ok := env[name]; return v, ok }
	var out bytes.Buffer
	if err := till.Import(t.Context(), []string{was, "-yes", "-config", file}, till.Options{Lookup: lookup, Now: now}, &out); err != nil {
		t.Fatalf("import: %v\n%s", err, out.String())
	}
	cfg, err := till.Load([]string{"-config", file}, lookup, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

type lockedWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (l lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// backend is the context of a call with the app's till key.
func backend(ctx context.Context) context.Context {
	return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+tillKey)
}

func (a *app) token(user string) string {
	a.t.Helper()
	tok, err := a.tokens.Sign(context.Background(), seal.Token{Subject: user, Audience: []string{appID}, TTL: time.Hour,
		Extra: map[string]any{"sid": "s1"}})
	if err != nil {
		a.t.Fatal(err)
	}
	return tok
}

// do sends an HTTP/JSON request and decodes the answer into out.
func (a *app) do(method, path string, header http.Header, body, out any) int {
	a.t.Helper()
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(must(json.Marshal(body)))
	}
	req := must(http.NewRequest(method, a.http+path, r))
	req.Header.Set("Content-Type", "application/json")
	maps.Copy(req.Header, header)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			a.t.Fatalf("%s %s: %d %s", method, path, resp.StatusCode, data)
		}
	}
	return resp.StatusCode
}

func (a *app) stripeEvent(eventType, id, secret string, at time.Time) int {
	a.t.Helper()
	code, err := stripetest.Deliver(context.Background(), a.http+"/stripe/webhook", secret, a.fake.Event(eventType, id), at)
	if err != nil {
		a.t.Fatal(err)
	}
	return code
}

func wantCode(t *testing.T, err error, code codes.Code, reason string) {
	t.Helper()
	st, _ := status.FromError(err)
	if st.Code() != code {
		t.Fatalf("code %v (%v); want %v", st.Code(), err, code)
	}
	if reason != "" && !strings.Contains(st.String()+st.Proto().String(), reason) {
		t.Fatalf("status %v lacks %s", st.Proto(), reason)
	}
}

func TestPaymentFlow(t *testing.T) {
	a := start(t)
	ctx := backend(t.Context())
	p, err := a.payments.CreatePayment(ctx, &paymentv1.CreatePaymentRequest{CustomerId: "alice", Purpose: paymentv1.Purpose_PURPOSE_ORDER,
		Amount: 4200, Currency: "usd", IdempotencyKey: "order-1", Description: "Two books", Metadata: map[string]string{"order": "1"}})
	if err != nil {
		t.Fatal(err)
	}
	if p.Status != paymentv1.PaymentStatus_PAYMENT_STATUS_REQUIRES_PAYMENT || p.ClientSecret == "" || p.Currency != "USD" {
		t.Fatalf("created %v", p)
	}
	// Stripe tells of the payment; a bad signature is refused first.
	a.fake.Pay(p.StripePaymentIntentId, stripetest.CardVisa)
	if code := a.stripeEvent("payment_intent.succeeded", p.StripePaymentIntentId, "whsec_wrong", time.Now()); code != http.StatusBadRequest {
		t.Fatalf("bad signature: %d", code)
	}
	if code := a.stripeEvent("payment_intent.succeeded", p.StripePaymentIntentId, webhookSecret, time.Now().Add(-time.Hour)); code != http.StatusBadRequest {
		t.Fatalf("old signature: %d", code)
	}
	if code := a.stripeEvent("payment_intent.succeeded", p.StripePaymentIntentId, webhookSecret, time.Now()); code != http.StatusOK {
		t.Fatalf("event: %d", code)
	}
	a.hooks.wait(t, "payment.succeeded")
	got, err := a.payments.GetPayment(ctx, &paymentv1.GetPaymentRequest{Id: p.Id})
	if err != nil || got.Status != paymentv1.PaymentStatus_PAYMENT_STATUS_SUCCEEDED || got.Fee != 4200*29/1000+30 || got.SucceedTime == nil {
		t.Fatalf("paid %v, %v", got, err)
	}
	// The event reached NATS too.
	nc := must(natsgo.Connect(a.nats))
	defer nc.Close()
	js := must(jetstream.New(nc))
	var msg *jetstream.RawStreamMsg
	deadline := time.Now().Add(15 * time.Second)
	for msg == nil && time.Now().Before(deadline) {
		if stream, err := js.Stream(t.Context(), "TILL_EVENTS"); err == nil {
			msg, _ = stream.GetLastMsgForSubject(t.Context(), "till.events.shop.payment.succeeded")
		}
		if msg == nil {
			time.Sleep(50 * time.Millisecond)
		}
	}
	if msg == nil {
		t.Fatal("no event in NATS")
	}
	m, err := event.Decode[event.PaymentData](msg.Header.Get("Dove-Id"), msg.Data)
	if err != nil || m.Data.Payment.ID != p.Id || m.Data.Payment.Amount != 4200 || m.Data.AppID != appID || m.Data.UserID != p.CustomerId {
		t.Fatalf("NATS event %+v, %v", m, err)
	}
	// The same event as the webhook's, with dove's envelope and till's
	// headers alone: writ's headers stay in the outbox.
	a.hooks.mu.Lock()
	hook := a.hooks.events[len(a.hooks.events)-1]
	a.hooks.mu.Unlock()
	if m.ID == "" || hook.ID != m.ID || !hook.Timestamp.Equal(m.Timestamp) {
		t.Fatalf("webhook %s at %s, NATS %s at %s", hook.ID, hook.Timestamp, m.ID, m.Timestamp)
	}
	hdr := msg.Header
	if hdr.Get(event.HeaderType) != "payment.succeeded" || hdr.Get(event.HeaderApp) != appID ||
		hdr.Get(dove.HeaderContentType) != "application/json" || hdr.Get("Dove-Key") != p.Id || hdr.Get("Dove-Topic") != "till.events.shop.payment.succeeded" {
		t.Fatalf("NATS headers %v", hdr)
	}
	for name := range hdr {
		if strings.HasPrefix(strings.ToLower(name), "writ-") {
			t.Fatalf("NATS header %s: %v", name, hdr)
		}
	}

	// A refund over HTTP/JSON.
	var refund map[string]any
	h := http.Header{"Authorization": {"Bearer " + tillKey}}
	if code := a.do(http.MethodPost, "/v1/payments/"+p.Id+"/refunds", h, map[string]any{"amount": 1200, "idempotency_key": "r1"}, &refund); code != http.StatusOK {
		t.Fatalf("refund: %d %v", code, refund)
	}
	if refund["status"] != "REFUND_STATUS_SUCCEEDED" || refund["amount"] != "1200" {
		t.Fatalf("refund %v", refund)
	}
	a.hooks.wait(t, "refund.succeeded")
	var refunds paymentv1.ListRefundsResponse
	list, err := a.payments.ListRefunds(ctx, &paymentv1.ListRefundsRequest{PaymentId: p.Id})
	if err != nil || len(list.Refunds) != 1 {
		t.Fatalf("refunds %v, %v", &refunds, err)
	}
	var problem map[string]any
	if code := a.do(http.MethodPost, "/v1/payments/"+p.Id+"/refunds", h, map[string]any{"amount": 9999, "idempotency_key": "r2"}, &problem); code != http.StatusBadRequest {
		t.Fatalf("too much: %d %v", code, problem)
	}
	_, err = a.payments.CancelPayment(ctx, &paymentv1.CancelPaymentRequest{Id: p.Id})
	wantCode(t, err, codes.FailedPrecondition, "TILL_NOT_CANCELABLE")
	_, err = a.payments.GetPayment(ctx, &paymentv1.GetPaymentRequest{Id: "pay_missing"})
	wantCode(t, err, codes.NotFound, "TILL_NOT_FOUND")
	_, err = a.payments.CreatePayment(ctx, &paymentv1.CreatePaymentRequest{CustomerId: "alice", Purpose: paymentv1.Purpose_PURPOSE_ORDER,
		Amount: 1, Currency: "usd", IdempotencyKey: "order-1"})
	wantCode(t, err, codes.AlreadyExists, "TILL_IDEMPOTENCY_CONFLICT")
	_, err = a.payments.CreatePayment(ctx, &paymentv1.CreatePaymentRequest{CustomerId: "alice", Amount: 1, Currency: "usd", IdempotencyKey: "x"})
	wantCode(t, err, codes.InvalidArgument, "TILL_INVALID_ARGUMENT")

	// Listing pages through the payments.
	for i := range 3 {
		if _, err := a.payments.CreatePayment(ctx, &paymentv1.CreatePaymentRequest{CustomerId: "bob", Purpose: paymentv1.Purpose_PURPOSE_ORDER,
			Flow: paymentv1.Flow_FLOW_CHECKOUT, Amount: 100, Currency: "usd", IdempotencyKey: "more-" + string(rune('a'+i)),
			SuccessUrl: "https://shop.example/ok", CancelUrl: "https://shop.example/no"}); err != nil {
			t.Fatal(err)
		}
	}
	first, err := a.payments.ListPayments(ctx, &paymentv1.ListPaymentsRequest{PageSize: 3})
	if err != nil || len(first.Payments) != 3 || first.NextPageToken == "" || first.Payments[0].CheckoutUrl == "" {
		t.Fatalf("first page %v, %v", first, err)
	}
	second, err := a.payments.ListPayments(ctx, &paymentv1.ListPaymentsRequest{PageSize: 3, PageToken: first.NextPageToken})
	if err != nil || len(second.Payments) != 1 || second.Payments[0].Id != p.Id || second.NextPageToken != "" {
		t.Fatalf("second page %v, %v", second, err)
	}
	_, err = a.payments.ListPayments(ctx, &paymentv1.ListPaymentsRequest{PageToken: "!!"})
	wantCode(t, err, codes.InvalidArgument, "TILL_INVALID_PAGE_TOKEN")
	bobs, err := a.payments.ListPayments(ctx, &paymentv1.ListPaymentsRequest{CustomerId: "bob", Status: paymentv1.PaymentStatus_PAYMENT_STATUS_REQUIRES_PAYMENT})
	if err != nil || len(bobs.Payments) != 3 {
		t.Fatalf("bob's %v, %v", bobs, err)
	}
	if c, err := a.payments.CancelPayment(ctx, &paymentv1.CancelPaymentRequest{Id: bobs.Payments[0].Id}); err != nil || c.Status != paymentv1.PaymentStatus_PAYMENT_STATUS_CANCELED {
		t.Fatalf("cancel %v, %v", c, err)
	}
	a.hooks.wait(t, "payment.canceled")
}

func TestUsersAndCredit(t *testing.T) {
	a := start(t)
	alice := http.Header{"Authorization": {"Bearer " + a.token("alice")}}
	var created map[string]any
	if code := a.do(http.MethodPost, "/v1/payments", alice, map[string]any{"purpose": "PURPOSE_TOP_UP", "amount": 5000,
		"currency": "usd", "idempotency_key": "top-1"}, &created); code != http.StatusOK {
		t.Fatalf("top-up: %d %v", code, created)
	}
	id, intent := created["id"].(string), created["stripePaymentIntentId"].(string)
	if created["customerId"] != "alice" || created["clientSecret"] == "" {
		t.Fatalf("top-up %v", created)
	}
	var problem map[string]any
	if code := a.do(http.MethodPost, "/v1/payments", alice, map[string]any{"purpose": "PURPOSE_ORDER", "amount": 5000,
		"currency": "usd", "idempotency_key": "o-1"}, &problem); code != http.StatusForbidden {
		t.Fatalf("a user's order: %d %v", code, problem)
	}
	if code := a.do(http.MethodPost, "/v1/payments", nil, map[string]any{}, &problem); code != http.StatusUnauthorized {
		t.Fatalf("anonymous: %d %v", code, problem)
	}
	if code := a.do(http.MethodPost, "/v1/payments", http.Header{"Authorization": {"Bearer till_sk_wrong"}}, map[string]any{}, &problem); code != http.StatusUnauthorized {
		t.Fatalf("bad key: %d %v", code, problem)
	}
	// Bob, behind a gateway, sees none of it.
	bob := http.Header{}
	if err := a.gateway.Write(pass.HeaderCarrier(bob), pass.Identity{Issuer: issuer, Subject: "bob", App: appID}); err != nil {
		t.Fatal(err)
	}
	if code := a.do(http.MethodGet, "/v1/payments/"+id, bob, nil, &problem); code != http.StatusNotFound {
		t.Fatalf("bob reads alice's: %d %v", code, problem)
	}
	var mine map[string]any
	if code := a.do(http.MethodGet, "/v1/payments", bob, nil, &mine); code != http.StatusOK || len(mine["payments"].([]any)) != 0 {
		t.Fatalf("bob's: %d %v", code, mine)
	}
	forged := http.Header{}
	maps.Copy(forged, bob)
	forged.Set(pass.HeaderSubject, "alice")
	if code := a.do(http.MethodGet, "/v1/payments/"+id, forged, nil, &problem); code != http.StatusUnauthorized {
		t.Fatalf("forged identity: %d %v", code, problem)
	}

	// Paid; the poller learns of it without a webhook.
	a.fake.Pay(intent, stripetest.CardVisa)
	var balance map[string]any
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		a.do(http.MethodGet, "/v1/customers/alice/balances/USD", alice, nil, &balance)
		if balance["balance"] == "5000" {
			break
		}
		// The poller asks after PollAfter; ask Stripe's webhook instead.
		a.stripeEvent("payment_intent.succeeded", intent, webhookSecret, time.Now())
		time.Sleep(100 * time.Millisecond)
	}
	if balance["balance"] != "5000" {
		t.Fatalf("balance %v", balance)
	}
	ctx := backend(t.Context())
	sp, err := a.credits.SpendCredit(ctx, &paymentv1.SpendCreditRequest{Id: "job-1", CustomerId: "alice", Currency: "USD", Amount: 2000, Hold: true, Description: "render"})
	if err != nil || sp.Status != paymentv1.SpendStatus_SPEND_STATUS_HELD || sp.ExpireTime == nil {
		t.Fatalf("hold %v, %v", sp, err)
	}
	if sp, err = a.credits.CaptureSpend(ctx, &paymentv1.CaptureSpendRequest{Id: "job-1", Amount: 1500}); err != nil || sp.CapturedAmount != 1500 {
		t.Fatalf("capture %v, %v", sp, err)
	}
	if sp, err = a.credits.GetSpend(ctx, &paymentv1.GetSpendRequest{Id: "job-1"}); err != nil || sp.Status != paymentv1.SpendStatus_SPEND_STATUS_CAPTURED {
		t.Fatalf("get %v, %v", sp, err)
	}
	if _, err := a.credits.SpendCredit(ctx, &paymentv1.SpendCreditRequest{Id: "job-2", CustomerId: "alice", Currency: "USD", Amount: 100, Hold: true}); err != nil {
		t.Fatal(err)
	}
	if sp, err = a.credits.ReleaseSpend(ctx, &paymentv1.ReleaseSpendRequest{Id: "job-2"}); err != nil || sp.Status != paymentv1.SpendStatus_SPEND_STATUS_RELEASED {
		t.Fatalf("release %v, %v", sp, err)
	}
	// CaptureSpend with 0 takes the whole hold, as it always did; with 0,
	// SettleSpend takes nothing, and it does not guess a missing amount.
	for _, test := range []struct {
		id       string
		settle   bool
		amount   *int64
		status   paymentv1.SpendStatus
		captured int64
	}{
		{"all", false, nil, paymentv1.SpendStatus_SPEND_STATUS_CAPTURED, 100},
		{"part", true, new(int64(30)), paymentv1.SpendStatus_SPEND_STATUS_CAPTURED, 30},
		{"none", true, new(int64(0)), paymentv1.SpendStatus_SPEND_STATUS_RELEASED, 0},
	} {
		if _, err := a.credits.SpendCredit(ctx, &paymentv1.SpendCreditRequest{Id: test.id, CustomerId: "alice", Currency: "USD", Amount: 100, Hold: true}); err != nil {
			t.Fatal(err)
		}
		if test.settle {
			_, err := a.credits.SettleSpend(ctx, &paymentv1.SettleSpendRequest{Id: test.id})
			wantCode(t, err, codes.InvalidArgument, "TILL_INVALID_ARGUMENT")
			_, err = a.credits.SettleSpend(ctx, &paymentv1.SettleSpendRequest{Id: test.id, Amount: new(int64(101))})
			wantCode(t, err, codes.InvalidArgument, "TILL_INVALID_ARGUMENT")
			_, err = a.credits.SettleSpend(ctx, &paymentv1.SettleSpendRequest{Id: test.id, Amount: new(int64(-1))})
			wantCode(t, err, codes.InvalidArgument, "amount must not be negative")
		}
		for range 2 { // a retry changes nothing
			if test.settle {
				sp, err = a.credits.SettleSpend(ctx, &paymentv1.SettleSpendRequest{Id: test.id, Amount: test.amount})
			} else {
				sp, err = a.credits.CaptureSpend(ctx, &paymentv1.CaptureSpendRequest{Id: test.id})
			}
			if err != nil || sp.Status != test.status || sp.CapturedAmount != test.captured {
				t.Fatalf("%s: %v, %v", test.id, sp, err)
			}
		}
	}
	if b, err := a.credits.GrantCredit(ctx, &paymentv1.GrantCreditRequest{CustomerId: "alice", Currency: "USD", Amount: 130, IdempotencyKey: "back"}); err != nil || b.Balance != 3500 || b.Held != 0 {
		t.Fatalf("after the holds %v, %v", b, err)
	}
	_, err = a.credits.SpendCredit(ctx, &paymentv1.SpendCreditRequest{Id: "big", CustomerId: "alice", Currency: "USD", Amount: 1_000_000})
	wantCode(t, err, codes.FailedPrecondition, "TILL_INSUFFICIENT_CREDIT")
	if b, err := a.credits.GrantCredit(ctx, &paymentv1.GrantCreditRequest{CustomerId: "alice", Currency: "USD", Amount: 300, IdempotencyKey: "gift"}); err != nil || b.Balance != 3800 {
		t.Fatalf("grant %v, %v", b, err)
	}
	if b, err := a.credits.GetBalance(ctx, &paymentv1.GetBalanceRequest{CustomerId: "alice", Currency: "usd"}); err != nil || b.Available != 3800 {
		t.Fatalf("balance %v, %v", b, err)
	}
	first, err := a.credits.ListEntries(ctx, &paymentv1.ListEntriesRequest{CustomerId: "alice", Currency: "USD", PageSize: 2})
	if err != nil || len(first.Entries) != 2 || first.NextPageToken == "" || first.Entries[0].Kind != "grant" {
		t.Fatalf("entries %v, %v", first, err)
	}
	rest, err := a.credits.ListEntries(ctx, &paymentv1.ListEntriesRequest{CustomerId: "alice", Currency: "USD", PageToken: first.NextPageToken})
	if err != nil || len(rest.Entries) == 0 || rest.Entries[len(rest.Entries)-1].Kind != "top_up" {
		t.Fatalf("older entries %v, %v", rest, err)
	}
	_, err = a.credits.ListEntries(ctx, &paymentv1.ListEntriesRequest{CustomerId: "alice", Currency: "USD", PageToken: "x"})
	wantCode(t, err, codes.InvalidArgument, "TILL_INVALID_PAGE_TOKEN")
	var entries map[string]any
	if code := a.do(http.MethodGet, "/v1/customers/alice/balances/USD/entries", alice, nil, &entries); code != http.StatusOK {
		t.Fatalf("alice's entries: %d %v", code, entries)
	}
	if code := a.do(http.MethodPost, "/v1/customers/alice/balances/USD:grant", alice, map[string]any{"amount": 1, "idempotency_key": "g"}, &problem); code != http.StatusForbidden {
		t.Fatalf("a user grants: %d %v", code, problem)
	}
	// Packs, and grants that expire or were purchased elsewhere.
	var packs map[string]any
	if code := a.do(http.MethodGet, "/v1/packs", alice, nil, &packs); code != http.StatusOK || len(packs["packs"].([]any)) != 1 {
		t.Fatalf("packs: %d %v", code, packs)
	}
	var bought map[string]any
	if code := a.do(http.MethodPost, "/v1/payments", alice, map[string]any{"pack": "pts-100", "idempotency_key": "pack-1"}, &bought); code != http.StatusOK ||
		bought["pack"] != "pts-100" || bought["credit"] != "100" || bought["creditCurrency"] != "PTS" || bought["amount"] != "990" {
		t.Fatalf("pack: %d %v", code, bought)
	}
	expires := timestamppb.New(time.Now().Add(time.Hour))
	if b, err := a.credits.GrantCredit(ctx, &paymentv1.GrantCreditRequest{CustomerId: "alice", Currency: "PTS", Amount: 5, IdempotencyKey: "promo", ExpireTime: expires}); err != nil ||
		b.Granted != 5 || b.Expiring != 5 || b.NextExpireTime == nil {
		t.Fatalf("expiring grant %v, %v", b, err)
	}
	if b, err := a.credits.GrantCredit(ctx, &paymentv1.GrantCreditRequest{CustomerId: "alice", Currency: "PTS", Amount: 7, IdempotencyKey: "open", Purchased: true}); err != nil ||
		b.Purchased != 7 || b.Balance != 12 {
		t.Fatalf("purchased grant %v, %v", b, err)
	}
	_, err = a.credits.GrantCredit(ctx, &paymentv1.GrantCreditRequest{CustomerId: "alice", Currency: "PTS", Amount: 7, IdempotencyKey: "bad",
		ExpireTime: &timestamppb.Timestamp{Seconds: 1, Nanos: -1}})
	wantCode(t, err, codes.InvalidArgument, "TILL_INVALID_ARGUMENT")

	// Another app's key sees nothing of this app.
	other := metadata.AppendToOutgoingContext(t.Context(), "authorization", "Bearer till_sk_otherotherotherotherotherother12")
	_, err = a.payments.GetPayment(other, &paymentv1.GetPaymentRequest{Id: id})
	wantCode(t, err, codes.NotFound, "")
	_, err = a.credits.SpendCredit(ctx, &paymentv1.SpendCreditRequest{Id: "x", CustomerId: "alice", Currency: "USD", Amount: 1,
		HoldTimeout: nil, Hold: false})
	if err != nil {
		t.Fatal(err)
	}
}

func TestInternal(t *testing.T) {
	a := start(t)
	ctx := backend(t.Context())
	p, err := a.payments.CreatePayment(ctx, &paymentv1.CreatePaymentRequest{CustomerId: "alice", Purpose: paymentv1.Purpose_PURPOSE_ORDER,
		Amount: 1000, Currency: "usd", IdempotencyKey: "o1"})
	if err != nil {
		t.Fatal(err)
	}
	a.fake.Pay(p.StripePaymentIntentId, stripetest.CardVisa)
	a.fake.Payout(500, "usd")
	day := time.Now().UTC().Format(time.DateOnly)
	resp, err := http.Post(a.internal+"/reconciliations?day="+day, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	var r struct {
		Status       string
		Transactions int
	}
	_ = json.NewDecoder(resp.Body).Decode(&r)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || r.Transactions != 2 || r.Status != "ok" {
		t.Fatalf("reconcile: %d %+v", resp.StatusCode, r)
	}
	if resp, _ := http.Post(a.internal+"/reconciliations?day=yesterday", "", nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad day: %d", resp.StatusCode)
	}
	resp, err = http.Get(a.internal + "/reconciliations")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), day) {
		t.Fatalf("reconciliations: %s", body)
	}
	resp, err = http.Get(a.internal + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "till_payments_created") {
		t.Fatalf("metrics lack till's: %.500s", body)
	}
	// A Stripe outage answers 500, for Stripe to deliver again.
	a.fake.Fail("/v1/payment_intents", http.StatusInternalServerError, "api_error", "", "down", 10)
	if code := a.stripeEvent("payment_intent.succeeded", p.StripePaymentIntentId, webhookSecret, time.Now()); code != http.StatusInternalServerError {
		t.Fatalf("outage: %d", code)
	}
	req := must(http.NewRequest(http.MethodPost, a.http+"/stripe/webhook", strings.NewReader("{}")))
	req.Header.Set("Stripe-Signature", "t=1,v1=00")
	if resp, _ := http.DefaultClient.Do(req); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("garbage: %d", resp.StatusCode)
	}
}
