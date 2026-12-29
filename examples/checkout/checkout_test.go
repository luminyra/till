package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/luminyra/seal"
	paymentv1 "github.com/luminyra/till/api/gen/go/till/payment/v1"
)

const key = "till_sk_0123456789abcdefghijklmnopqrstuv"

// fakeTill is an in-process till service substitute for the checkout example.
type fakeTill struct {
	paymentv1.UnimplementedPaymentServiceServer
	paymentv1.UnimplementedSubscriptionServiceServer
	paymentv1.UnimplementedAppStoreServiceServer
	payments []*paymentv1.Payment
	subs     []*paymentv1.Subscription
	// down makes every call fail.
	down bool
}

func (f *fakeTill) intercept(ctx context.Context, req any, _ *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	if got := md.Get("authorization"); len(got) != 1 || got[0] != "Bearer "+key {
		return nil, status.Error(codes.Unauthenticated, "no key")
	}
	if f.down {
		return nil, status.Error(codes.Unavailable, "till is down")
	}
	return h(ctx, req)
}

func (f *fakeTill) ListPacks(context.Context, *paymentv1.ListPacksRequest) (*paymentv1.ListPacksResponse, error) {
	return &paymentv1.ListPacksResponse{Packs: []*paymentv1.Pack{{Id: "points", Name: "100 points", Amount: 600, Currency: "CNY", Credit: 100, CreditCurrency: "PTS"}}}, nil
}

func (f *fakeTill) ListPlans(context.Context, *paymentv1.ListPlansRequest) (*paymentv1.ListPlansResponse, error) {
	return &paymentv1.ListPlansResponse{Plans: []*paymentv1.Plan{{Id: "pro", Name: "Pro", Amount: 1500, Currency: "USD", Interval: paymentv1.Interval_INTERVAL_MONTH}}}, nil
}

func (f *fakeTill) CreatePayment(_ context.Context, r *paymentv1.CreatePaymentRequest) (*paymentv1.Payment, error) {
	if r.GetCurrency() == "USD" && r.GetFlow() != paymentv1.Flow_FLOW_CHECKOUT {
		return nil, status.Error(codes.InvalidArgument, "currency: must be CNY <b>")
	}
	p := &paymentv1.Payment{Id: fmt.Sprintf("pay_%d", len(f.payments)+1), CustomerId: r.GetCustomerId(), Flow: r.GetFlow(), Amount: r.GetAmount(), Currency: r.GetCurrency(),
		Purpose: r.GetPurpose(), Pack: r.GetPack(), Reference: r.GetReference(), Status: paymentv1.PaymentStatus_PAYMENT_STATUS_REQUIRES_PAYMENT}
	switch r.GetFlow() {
	case paymentv1.Flow_FLOW_CHECKOUT:
		p.CheckoutUrl = "https://checkout.stripe.com/c/pay/cs_test_123"
	}
	f.payments = append(f.payments, p)
	return p, nil
}

func (f *fakeTill) GetPayment(_ context.Context, r *paymentv1.GetPaymentRequest) (*paymentv1.Payment, error) {
	for _, p := range f.payments {
		if p.GetId() == r.GetId() {
			return p, nil
		}
	}
	return nil, status.Error(codes.NotFound, "no such payment")
}

func (f *fakeTill) ListPayments(_ context.Context, r *paymentv1.ListPaymentsRequest) (*paymentv1.ListPaymentsResponse, error) {
	out := &paymentv1.ListPaymentsResponse{}
	for _, p := range f.payments {
		if p.GetCustomerId() == r.GetCustomerId() {
			out.Payments = append(out.Payments, p)
		}
	}
	return out, nil
}

func (f *fakeTill) CancelPayment(ctx context.Context, r *paymentv1.CancelPaymentRequest) (*paymentv1.Payment, error) {
	p, err := f.GetPayment(ctx, &paymentv1.GetPaymentRequest{Id: r.GetId()})
	if err == nil {
		p.Status = paymentv1.PaymentStatus_PAYMENT_STATUS_CANCELED
	}
	return p, err
}

func (f *fakeTill) ListSubscriptions(context.Context, *paymentv1.ListSubscriptionsRequest) (*paymentv1.ListSubscriptionsResponse, error) {
	return &paymentv1.ListSubscriptionsResponse{Subscriptions: f.subs}, nil
}

func (f *fakeTill) CreateSubscription(_ context.Context, r *paymentv1.CreateSubscriptionRequest) (*paymentv1.Subscription, error) {
	if r.GetPlanId() == "had" {
		return nil, status.Error(codes.FailedPrecondition, "the customer has a subscription already")
	}
	s := &paymentv1.Subscription{PlanId: r.GetPlanId(), Status: paymentv1.SubscriptionStatus_SUBSCRIPTION_STATUS_INCOMPLETE}
	if r.GetPlanId() == "pro" {
		s.CheckoutUrl = "https://checkout.stripe.com/c/pay/cs_test_456"
	}
	f.subs = append(f.subs, s)
	return s, nil
}

func (f *fakeTill) GetAppStoreAccount(context.Context, *paymentv1.GetAppStoreAccountRequest) (*paymentv1.AppStoreAccount, error) {
	return &paymentv1.AppStoreAccount{AppAccountToken: "token-1", Products: []*paymentv1.AppStoreProduct{{ProductId: "points.100", Pack: "points"}, {ProductId: "pro.monthly", PlanId: "pro"}}}, nil
}

func (f *fakeTill) SubmitAppStoreTransaction(_ context.Context, r *paymentv1.SubmitAppStoreTransactionRequest) (*paymentv1.SubmitAppStoreTransactionResponse, error) {
	if r.GetSignedTransaction() == "signed points.100 token-1" {
		p := &paymentv1.Payment{Id: "pay_apple", CustomerId: r.GetCustomerId(), Flow: paymentv1.Flow_FLOW_APP_STORE, Status: paymentv1.PaymentStatus_PAYMENT_STATUS_SUCCEEDED, Currency: "CNY", Amount: 600}
		f.payments = append(f.payments, p)
		return &paymentv1.SubmitAppStoreTransactionResponse{Payment: p}, nil
	}
	return &paymentv1.SubmitAppStoreTransactionResponse{Subscription: &paymentv1.Subscription{}}, nil
}

// fakeWard is an in-process ward substitute for sign-in tests.
type fakeWard struct {
	*httptest.Server
	signer    *seal.Signer
	user      string
	roles     []string
	challenge string
	asked     url.Values
	broken    bool
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func newWard(t *testing.T) *fakeWard {
	ring := must(seal.NewKeyRing(must(seal.GenerateKey("EdDSA"))))
	f := &fakeWard{user: "tsukikage", roles: []string{"till.admin"}}
	mux := http.NewServeMux()
	mux.Handle("/.well-known/jwks.json", ring.Handler(time.Minute))
	mux.HandleFunc("GET /oauth2/authorize", func(w http.ResponseWriter, r *http.Request) {
		f.asked = r.URL.Query()
		f.challenge = f.asked.Get("code_challenge")
		http.Redirect(w, r, f.asked.Get("redirect_uri")+"?code=c1&state="+url.QueryEscape(f.asked.Get("state")), http.StatusSeeOther)
	})
	mux.HandleFunc("POST /oauth2/token", func(w http.ResponseWriter, r *http.Request) {
		sum := sha256.Sum256([]byte(r.FormValue("code_verifier")))
		if f.broken || base64.RawURLEncoding.EncodeToString(sum[:]) != f.challenge || r.FormValue("code") != "c1" || r.FormValue("client_id") != "console" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":"invalid_grant"}`)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": f.token(time.Hour), "expires_in": 900})
	})
	f.Server = httptest.NewServer(mux)
	t.Cleanup(f.Close)
	f.signer = must(seal.NewSigner(seal.SignerConfig{Issuer: f.URL, Keys: ring, Type: "at+jwt"}))
	return f
}

func (f *fakeWard) token(ttl time.Duration) string {
	return must(f.signer.Sign(context.Background(), seal.Token{Subject: f.user, Audience: []string{"console"}, TTL: ttl,
		Extra: map[string]any{"sid": "s1", "roles": f.roles, "preferred_username": f.user}}))
}

// harness is a shop, with what it calls.
type harness struct {
	t       *testing.T
	base    string
	browser *http.Client
	till    *fakeTill
	ward    *fakeWard
	// asked and secret are reserved for request-boundary assertions.
	asked  []string
	secret []string
}

func start(t *testing.T, drop ...string) *harness {
	t.Helper()
	h := &harness{t: t, till: &fakeTill{}, ward: newWard(t)}
	ln := must(net.Listen("tcp", "127.0.0.1:0"))
	srv := grpc.NewServer(grpc.UnaryInterceptor(h.till.intercept))
	paymentv1.RegisterPaymentServiceServer(srv, h.till)
	paymentv1.RegisterSubscriptionServiceServer(srv, h.till)
	paymentv1.RegisterAppStoreServiceServer(srv, h.till)
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(srv.Stop)

	addr := must(net.Listen("tcp", "127.0.0.1:0"))
	h.base = "http://" + addr.Addr().String() + "/demo"
	addr.Close()
	args := []string{"-addr", addr.Addr().String(), "-url", h.base + "/", "-console", "http://console.test/", "-till", ln.Addr().String(), "-issuer", h.ward.URL, "-client-id", "console"}
	_ = drop
	ctx, cancel := context.WithCancel(context.Background())
	ready, done := make(chan string, 1), make(chan error, 1)
	go func() { done <- run(ctx, args, func(string) string { return key }, io.Discard, ready) }()
	select {
	case <-ready:
	case err := <-done:
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	h.browser = &http.Client{Jar: must(cookiejar.New(nil))}
	return h
}

// open asks for a page, or posts form to it, and returns where it ended.
func (h *harness) open(path string, form url.Values, want int) (string, *http.Response) {
	h.t.Helper()
	req := must(http.NewRequest(http.MethodGet, h.base+path, nil))
	if form != nil {
		req = must(http.NewRequest(http.MethodPost, h.base+path, strings.NewReader(form.Encode())))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
	}
	resp, err := h.browser.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	body := string(must(io.ReadAll(resp.Body)))
	if resp.StatusCode != want {
		h.t.Fatalf("%s: %d, want %d\n%s", path, resp.StatusCode, want, body)
	}
	return body, resp
}

func (h *harness) contains(body string, want ...string) {
	h.t.Helper()
	for _, w := range want {
		if !strings.Contains(body, w) {
			h.t.Errorf("no %q in\n%s", w, body)
		}
	}
}

func TestOnlyOperators(t *testing.T) {
	h := start(t)
	closed := *h.browser
	closed.Jar, closed.CheckRedirect = nil, func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	for _, path := range []string{"/", "/payments/pay_1", "/back/x", "/provider/checkout/cs_1", "/provider/pay/pi_1", "/nowhere", "/provider/api/payouts"} {
		resp := must(closed.Get(h.base + path))
		resp.Body.Close()
		if to := resp.Header.Get("Location"); resp.StatusCode != http.StatusSeeOther || !strings.HasPrefix(to, h.base+"/login?back=") {
			t.Errorf("GET %s: %d to %q", path, resp.StatusCode, to)
		}
	}
	for _, path := range []string{"/buy", "/payments/pay_1/cancel", "/payments/pay_1/dispute", "/provider/checkout/cs_1", "/provider/pay/pi_1"} {
		resp := must(closed.Post(h.base+path, "application/x-www-form-urlencoded", nil))
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("POST %s: %d", path, resp.StatusCode)
		}
	}
	h.ward.roles = []string{"till.viewer"}
	body, _ := h.open("/", nil, http.StatusForbidden)
	h.contains(body, "You have no access", h.base+"/login?again=1")
	if len(h.asked) != 0 {
		t.Errorf("a fake was asked %q", h.asked)
	}
	// A machine is nobody, whatever its roles.
	h.ward.user, h.ward.roles = "machine_ci", []string{"till.admin"}
	h.open("/login", nil, http.StatusForbidden)
	h.ward.user = "tsukikage"
	h.open("/login?again=1", nil, http.StatusOK)
	if h.ward.asked.Get("prompt") != "login" || h.ward.asked.Get("code_challenge_method") != "S256" {
		t.Errorf("asked ward %v", h.ward.asked)
	}
	// Provider APIs are never proxied through the example shop.
	for _, path := range []string{"/provider/api/payouts", "/provider/v1/refunds", "/provider/"} {
		h.open(path, nil, http.StatusNotFound)
		h.open(path, url.Values{}, http.StatusNotFound)
	}
	if len(h.asked) != 0 {
		t.Errorf("an external provider was asked %q", h.asked)
	}
}

func TestSignIn(t *testing.T) {
	h := start(t)
	// Back to the page that was asked for, and only to one of the shop's.
	_, resp := h.open("/login?back=/back/x", nil, http.StatusOK)
	if resp.Request.URL.String() != h.base+"/" {
		t.Errorf("ended at %s", resp.Request.URL)
	}
	for _, back := range []string{"//evil.test", "https://evil.test", `/\evil.test`} {
		if _, resp := h.open("/login?back="+url.QueryEscape(back), nil, http.StatusOK); resp.Request.URL.String() != h.base+"/" {
			t.Errorf("%s ended at %s", back, resp.Request.URL)
		}
	}
	h.open("/callback?code=c1&state=forged", nil, http.StatusBadRequest)
	// Without the cookie of a sign-in there is no state to compare with.
	h.open("/callback?code=c1&state=", nil, http.StatusBadRequest)
	body, _ := h.open("/logout", url.Values{}, http.StatusOK)
	h.contains(body, "Signed out")
	h.ward.broken = true
	h.open("/", nil, http.StatusBadGateway)
	// A sign-in that ward refuses.
	h.browser.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	_, resp = h.open("/login", nil, http.StatusSeeOther)
	to := must(url.Parse(resp.Header.Get("Location")))
	h.open("/callback?error=access_denied&state="+to.Query().Get("state"), nil, http.StatusBadGateway)
}

// No script reads the shop's cookies, no other site's form sends them, and
// they never leave in the clear.
func TestCookies(t *testing.T) {
	h := start(t)
	h.browser.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	_, resp := h.open("/login", nil, http.StatusSeeOther)
	got := resp.Cookies()
	to := must(url.Parse(must(h.browser.Get(resp.Header.Get("Location"))).Header.Get("Location")))
	_, resp = h.open("/callback?"+to.RawQuery, nil, http.StatusSeeOther)
	got = append(got, resp.Cookies()...)
	set := map[string]bool{}
	for _, c := range got {
		set[c.Name] = set[c.Name] || c.Value != ""
		if !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/demo/" || c.Secure {
			t.Errorf("cookie %v", c)
		}
	}
	if !set[loginCookie] || !set[tokenCookie] {
		t.Errorf("cookies %v", got)
	}
	if c := (&shop{url: "https://till.test/demo"}).cookie(tokenCookie, "x", time.Minute); !c.Secure {
		t.Errorf("cookie over https %v", c)
	}
}

func TestOtherSitesPostNothing(t *testing.T) {
	h := start(t)
	h.open("/", nil, http.StatusOK)
	req := must(http.NewRequest(http.MethodPost, h.base+"/buy", strings.NewReader("what=order&amount=1&currency=CNY&method=checkout")))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	resp := must(h.browser.Do(req))
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || len(h.till.payments) != 0 {
		t.Fatalf("%d, %d payments", resp.StatusCode, len(h.till.payments))
	}
}

func TestPay(t *testing.T) {
	h := start(t)
	body, resp := h.open("/", nil, http.StatusOK)
	h.contains(body, "Sandbox payments", `value="pack:points"`, "¥6.00", "100 PTS", `value="plan:pro"`, "$15.00 a month", "None yet.", "tsukikage", "App Store Sandbox")
	for name, want := range map[string]string{"Cache-Control": "no-store", "Content-Security-Policy": "default-src 'none'"} {
		if !strings.Contains(resp.Header.Get(name), want) {
			t.Errorf("%s: %q", name, resp.Header.Get(name))
		}
	}
	body, resp = h.open("/buy", url.Values{"what": {"order"}, "method": {"checkout"}, "amount": {"12.5"}, "currency": {"CNY"}}, http.StatusOK)
	if resp.Request.URL.Path != "/demo/payments/pay_1" {
		t.Fatalf("ended at %s", resp.Request.URL)
	}
	h.contains(body, "https://checkout.stripe.com/c/pay/cs_test_123", "Waiting to be paid")
	body, _ = h.open("/payments/pay_1/cancel", url.Values{}, http.StatusOK)
	h.contains(body, "Canceled")
	if strings.Contains(body, "refresh") || strings.Contains(body, "Open Stripe Checkout") {
		t.Errorf("a canceled payment waits")
	}
	h.till.payments[0].AmountRefunded, h.till.payments[0].Disputed = 300, true
	h.till.payments[0].FailureMessage = "Your card was declined."
	body, _ = h.open("/", nil, http.StatusOK)
	h.contains(body, "Refunded ¥3.00", "Disputed")
	body, _ = h.open("/payments/pay_1", nil, http.StatusOK)
	h.contains(body, "The last attempt failed: Your card was declined.", "¥3.00")
}

func TestPlans(t *testing.T) {
	h := start(t)
	h.open("/", nil, http.StatusOK)
	h.browser.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp := must(h.browser.PostForm(h.base+"/buy", url.Values{"what": {"plan:pro"}, "method": {"checkout"}}))
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "https://checkout.stripe.com/c/pay/cs_test_456" {
		t.Errorf("plan redirect: %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	h.browser.CheckRedirect = nil
	body, _ := h.open("/buy", url.Values{"what": {"plan:trial"}, "method": {"checkout"}}, http.StatusOK)
	h.contains(body, "Your subscriptions", "Waiting to be paid", "checkout.stripe.com/c/pay/cs_test_456")
}

func TestRefusals(t *testing.T) {
	h := start(t)
	h.open("/", nil, http.StatusOK)
	for name, form := range map[string]url.Values{
		"method":    {"what": {"order"}, "amount": {"1"}},
		"what":      {"method": {"checkout"}},
		"amount":    {"what": {"order"}, "method": {"checkout"}, "amount": {"-1"}},
		"no amount": {"what": {"credit"}, "method": {"checkout"}, "amount": {"0.00"}},
		"plan":      {"what": {"plan:pro"}, "method": {"unsupported"}},
	} {
		if body, _ := h.open("/buy", form, http.StatusBadRequest); !strings.Contains(body, "That did not work") {
			t.Errorf("%s:\n%s", name, body)
		}
	}
	body, _ := h.open("/buy", url.Values{"what": {"plan:had"}, "method": {"checkout"}}, http.StatusConflict)
	h.contains(body, "has a subscription already")
	h.open("/payments/pay_none", nil, http.StatusNotFound)
	h.till.down = true
	for _, path := range []string{"/", "/back/x", "/payments/pay_1"} {
		h.open(path, nil, http.StatusBadGateway)
	}
	h.open("/buy", url.Values{"what": {"plan:pro"}, "method": {"checkout"}}, http.StatusBadGateway)
}

// Every text of the pages is in Chinese too.
func TestChinese(t *testing.T) {
	v := view{Zh: true}
	for _, m := range regexp.MustCompile(`\.T "([^"]+)"`).FindAllStringSubmatch(source, -1) {
		if v.T(m[1]) == m[1] {
			t.Errorf("%q is not in Chinese", m[1])
		}
	}
	for enum, name := range names {
		if name != "App Store" && v.T(name) == name {
			t.Errorf("%s, %q, is not in Chinese", enum, name)
		}
	}
	for accept, want := range map[string]bool{"zh-CN,zh;q=0.9,en;q=0.8": true, "en-US,en;q=0.9,zh;q=0.8": false, "": false, "zh": true, "fr": false} {
		if chinese(accept) != want {
			t.Errorf("%q: Chinese %v", accept, !want)
		}
	}
}

func TestCents(t *testing.T) {
	for in, want := range map[string]int64{"12.50": 1250, "12.5": 1250, " 7 ": 700, "0.01": 1, "0": 0, "": 0, "1e3": 0, "1.234": 0, "1234567": 0} {
		if got, err := cents(in); got != want || (err == nil) != (want > 0) {
			t.Errorf("cents(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
}

func TestParse(t *testing.T) {
	good := []string{"-issuer", "https://auth.test/", "-client-id", "console"}
	env := func(string) string { return key }
	cfg, err := parse(good, env, io.Discard)
	if err != nil || cfg.issuer != "https://auth.test" || cfg.ward != cfg.issuer || cfg.role != "till.admin" {
		t.Fatalf("%+v, %v", cfg, err)
	}
	for name, args := range map[string][]string{
		"issuer": {"-issuer", "auth.test"}, "url": {"-url", "shop"}, "client": {"-client-id", ""},
		"role": {"-role", ""}, "argument": {"extra"}, "flag": {"-nope"},
	} {
		if _, err := parse(append(slices.Clone(good), args...), env, io.Discard); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	if _, err := parse(good, func(string) string { return "" }, io.Discard); err == nil {
		t.Error("no key: want an error")
	}
	var help bytes.Buffer
	if err := run(t.Context(), []string{"-h"}, env, &help, nil); !errors.Is(err, flag.ErrHelp) || !strings.Contains(help.String(), "-client-id") {
		t.Errorf("help: %v", err)
	}
	if err := run(t.Context(), append(good, "-addr", "nowhere"), env, io.Discard, nil); err == nil {
		t.Error("a bad address: want an error")
	}
}
