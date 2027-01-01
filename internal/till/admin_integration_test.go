//go:build integration

package till_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/luminyra/seal"
	paymentv1 "github.com/luminyra/till/api/gen/go/till/payment/v1"
	"github.com/luminyra/till/internal/adapter/stripe/stripetest"
	"github.com/luminyra/till/internal/till"
	"google.golang.org/grpc/codes"
)

const (
	consoleApp    = "pay-console"
	consoleOrigin = "https://pay-console.example.com"
)

// operator returns an access token of a person with roles in an app.
func (a *app) operator(user, audience string, roles ...string) string {
	a.t.Helper()
	tok, err := a.tokens.Sign(context.Background(), seal.Token{Subject: user, Audience: []string{audience}, TTL: time.Hour,
		Extra: map[string]any{"sid": "s1", "roles": roles, "preferred_username": user + "-name"}})
	if err != nil {
		a.t.Fatal(err)
	}
	return tok
}

type answer struct {
	t      *testing.T
	what   string
	code   int
	header http.Header
	raw    string
	body   map[string]any
}

// console calls the admin API.
func (a *app) console(method, path, token string, body any) answer {
	a.t.Helper()
	var r io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		r = strings.NewReader(b)
	default:
		r = bytes.NewReader(must(json.Marshal(b)))
	}
	req := must(http.NewRequest(method, a.admin+path, r))
	req.Header.Set("Origin", consoleOrigin)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	data := must(io.ReadAll(resp.Body))
	out := answer{t: a.t, what: method + " " + path, code: resp.StatusCode, header: resp.Header, raw: string(data)}
	if err := json.Unmarshal(data, &out.body); err != nil {
		a.t.Fatalf("%s: %d %s", out.what, out.code, data)
	}
	return out
}

func (r answer) want(code int, reason string) answer {
	r.t.Helper()
	if got, _ := r.body["code"].(string); r.code != code || got != reason {
		r.t.Fatalf("%s: %d %s; want %d %s", r.what, r.code, r.raw, code, reason)
	}
	return r
}

func (r answer) ok() map[string]any {
	r.t.Helper()
	if r.code != http.StatusOK && r.code != http.StatusAccepted {
		r.t.Fatalf("%s: %d %s", r.what, r.code, r.raw)
	}
	return r.body
}

// list returns a list of an answer.
func (r answer) list(name string) []map[string]any {
	r.t.Helper()
	items, ok := r.ok()[name].([]any)
	if !ok {
		r.t.Fatalf("%s has no list %s: %s", r.what, name, r.raw)
	}
	out := make([]map[string]any, len(items))
	for i, item := range items {
		out[i] = item.(map[string]any)
	}
	return out
}

// Every endpoint, with a body it could take, and whether it changes things.
var endpoints = []struct {
	method, path string
	change       bool
}{
	{"GET", "/v1/me", false}, {"GET", "/v1/overview", false}, {"GET", "/v1/payments", false}, {"GET", "/v1/payments/pay_x", false},
	{"POST", "/v1/payments/pay_x/refunds", true}, {"GET", "/v1/credit", false}, {"GET", "/v1/credit/customer", false},
	{"GET", "/v1/credit/entries", false}, {"POST", "/v1/credit/grants", true}, {"GET", "/v1/subscriptions", false},
	{"GET", "/v1/subscriptions/sub_x", false}, {"POST", "/v1/subscriptions/sub_x/cancel", true}, {"POST", "/v1/subscriptions/sub_x/resume", true},
	{"GET", "/v1/disputes", false}, {"GET", "/v1/reconciliations", false}, {"GET", "/v1/reconciliations/2026-12-01", false},
	{"POST", "/v1/reconciliations/2026-12-01/runs", true}, {"GET", "/v1/ledger/accounts", false}, {"GET", "/v1/ledger/entries", false},
	{"GET", "/v1/audit", false}, {"GET", "/v1/nothing", false},
	{"GET", "/v1/rules", false}, {"GET", "/v1/providers", false}, {"GET", "/v1/providers/stripe/versions", false}, {"GET", "/v1/apps", false}, {"GET", "/v1/apps/shop", false},
	{"GET", "/v1/apps/shop/prices", false}, {"GET", "/v1/admin/apps", false},
}

// Every endpoint that changes what is set up, for which refunding is no right.
var setUps = []struct{ method, path string }{
	{"POST", "/v1/admin/apps"}, {"POST", "/v1/admin/apps/shop:setWardKey"},
	{"PUT", "/v1/rules"}, {"PUT", "/v1/providers/stripe"}, {"DELETE", "/v1/providers/stripe"}, {"POST", "/v1/providers/stripe/switch"},
	{"POST", "/v1/providers/stripe/versions/1/restore"}, {"POST", "/v1/apps"}, {"PUT", "/v1/apps/shop"}, {"DELETE", "/v1/apps/shop"},
	{"PUT", "/v1/apps/shop/ward-key"}, {"POST", "/v1/apps/shop/webhook-secret"}, {"POST", "/v1/apps/shop/keys"}, {"DELETE", "/v1/apps/shop/keys/x"},
	{"PUT", "/v1/apps/shop/plans/pro"}, {"DELETE", "/v1/apps/shop/plans/pro"}, {"PUT", "/v1/apps/shop/packs/pts-100"}, {"DELETE", "/v1/apps/shop/packs/pts-100"},
}

// An operator gives a plan a price of its own, and reads it back.
func TestPrepaidPlanInTheConsole(t *testing.T) {
	a := start(t)
	sue := a.operator("sue", consoleApp, "till.settings")
	plan := map[string]any{"name": "Member", "on_sale": true, "amount": 3000, "currency": "CNY", "interval": "month", "interval_count": 3}
	a.console(http.MethodPut, "/v1/apps/shop/plans/member", sue, map[string]any{"on_sale": true, "amount": 3000, "currency": "USD", "interval": "month"}).want(http.StatusBadRequest, "TILL_INVALID_ARGUMENT")
	rules := a.console(http.MethodGet, "/v1/rules", sue, nil).ok()
	a.console(http.MethodPut, "/v1/rules", sue, map[string]any{"revision": rules["revision"], "currencies": []string{"CNY", "USD", "EUR", "JPY"}}).ok()
	r := a.console(http.MethodPut, "/v1/apps/shop/plans/member", sue, plan)
	r.ok()
	if !strings.Contains(r.raw, `"amount":3000,"currency":"CNY","interval":"month","interval_count":3`) {
		t.Fatalf("%s", r.raw)
	}
}

// The rules of the till follow the configuration file until an operator sets them.
func TestRulesOfTheTill(t *testing.T) {
	a := start(t)
	viewer, sue := a.operator("vic", consoleApp, "till.viewer"), a.operator("sue", consoleApp, "till.settings")
	r := a.console(http.MethodGet, "/v1/rules", viewer, nil)
	if b := r.ok(); b["revision"] != 0.0 || b["currencies"] != nil || b["reconcile_at"] != nil || b["reconcile_days"] != nil ||
		!maps.EqualFunc(b["in_force"].(map[string]any), b["configured"].(map[string]any), func(x, y any) bool { return fmt.Sprint(x) == fmt.Sprint(y) }) ||
		b["in_force"].(map[string]any)["reconcile_at"] != "03:00" || b["in_force"].(map[string]any)["reconcile_days"] != 3.0 || b["update_time"] != nil {
		t.Fatalf("%s", r.raw)
	}
	if uses := r.list("uses"); len(uses) == 0 || uses[0]["currency"] != "USD" {
		t.Fatalf("%s", r.raw)
	}
	save := func(body map[string]any) answer { return a.console(http.MethodPut, "/v1/rules", sue, body) }
	if x := save(map[string]any{"revision": 0, "currencies": []string{"EUR"}}).want(http.StatusConflict, "TILL_IN_USE"); x.body["field"] != "currencies" {
		t.Fatalf("%s", x.raw)
	}
	if x := save(map[string]any{"revision": 0, "reconcile_days": 32}).want(http.StatusBadRequest, "TILL_INVALID_ARGUMENT"); x.body["field"] != "reconcile_days" {
		t.Fatalf("%s", x.raw)
	}
	saved := save(map[string]any{"revision": 0, "currencies": []string{"usd", "eur"}, "reconcile_at": "04:30"})
	if b := saved.ok(); b["revision"] != 1.0 || b["reconcile_at"] != "04:30" || b["reconcile_days"] != nil || b["updated_by"] != "sue-name" ||
		b["in_force"].(map[string]any)["reconcile_days"] != 3.0 {
		t.Fatalf("%s", saved.raw)
	}
	save(map[string]any{"revision": 0}).want(http.StatusConflict, "TILL_SETTINGS_CHANGED")
	if _, err := a.payments.CreatePayment(backend(t.Context()), &paymentv1.CreatePaymentRequest{CustomerId: "alice", Purpose: paymentv1.Purpose_PURPOSE_ORDER,
		Amount: 4200, Currency: "gbp", IdempotencyKey: "pounds"}); err == nil {
		t.Fatal("a payment in a currency that is not taken")
	}
}

// TestAppProvisioning uses the same Ward applications and settings on both admin routes.
func TestAppProvisioning(t *testing.T) {
	ward := fakeWard(t, "")
	a := start(t, map[string]string{"TILL_WARD_ORIGIN": ward.URL})
	sue := a.operator("sue", consoleApp, "till.settings")
	viewer := a.operator("vic", consoleApp, "till.viewer")
	const apps = "/v1/admin/apps"
	create := func(id string) answer { return a.console("POST", apps, sue, map[string]string{"appId": id}) }
	create("unknown").want(http.StatusBadRequest, "TILL_INVALID_ARGUMENT")
	if got := create("mall").ok(); got["appId"] != "mall" {
		t.Fatalf("created %v", got)
	}
	create("mall").want(http.StatusBadRequest, "TILL_INVALID_ARGUMENT")
	a.console("POST", "/v1/apps", sue, map[string]string{"id": "mall"}).want(http.StatusBadRequest, "TILL_INVALID_ARGUMENT")
	legacy := a.console("GET", "/v1/apps/mall", viewer, nil).ok()
	if legacy["id"] != "mall" || legacy["enabled"] != true {
		t.Fatalf("legacy details %v", legacy)
	}
	rows := a.console("GET", apps, viewer, nil).list("apps")
	seen := map[string]bool{}
	for _, row := range rows {
		id, ok := row["appId"].(string)
		if !ok || id == "" || seen[id] || row["enabled"] != true {
			t.Fatalf("unexpected row %v", row)
		}
		seen[id] = true
	}
	if !maps.Equal(seen, map[string]bool{"mall": true, "shop": true, "other": true}) {
		t.Fatalf("apps %v", seen)
	}
	key := func(action, key string) answer {
		return a.console("POST", apps+"/"+action, sue, map[string]string{"key": key})
	}
	for _, action := range []string{"shop", ":setWardKey", "shop:setWardKey:again", "shop:unknown", "shop%2Fother:setWardKey"} {
		key(action, appKey).want(http.StatusNotFound, "TILL_NOT_FOUND")
	}
	key("shop:setWardKey", "rk_full").want(http.StatusBadRequest, "TILL_INVALID_ARGUMENT")
	key("shop:setWardKey", "rk_ill").want(http.StatusServiceUnavailable, "TILL_WARD_UNAVAILABLE")
	wrote := key("shop:setWardKey", appKey)
	if wrote.ok()["appId"] != "shop" || strings.Contains(wrote.raw, appKey) {
		t.Fatal("unexpected response to setting the Ward key")
	}
	shop := a.console("GET", "/v1/apps/shop", viewer, nil).ok()
	if hint, _ := shop["ward_key_hint"].(string); hint == "" || hint == appKey {
		t.Fatal("missing Ward key hint in legacy details")
	}
}

// TestSetUp changes what till is set up with while it serves.
func TestSetUp(t *testing.T) {
	a := start(t)
	admin, viewer, sue := a.operator("olive", consoleApp, "till.admin"), a.operator("vic", consoleApp, "till.viewer"), a.operator("sue", consoleApp, "till.settings")
	for _, e := range setUps {
		for name, token := range map[string]string{"an administrator": admin, "a viewer": viewer} {
			if r := a.console(e.method, e.path, token, "{}"); r.code != http.StatusForbidden || r.body["code"] != "TILL_SETTINGS_ROLE_REQUIRED" {
				t.Errorf("%s %s as %s: %d %s", e.method, e.path, name, r.code, r.raw)
			}
		}
		a.console(e.method, e.path, tillKey, "{}").want(http.StatusUnauthorized, "TILL_UNAUTHENTICATED")
	}
	a.console(http.MethodPost, "/v1/credit/grants", sue, "{}").want(http.StatusForbidden, "TILL_ADMIN_REQUIRED")
	if me := a.console(http.MethodGet, "/v1/me", sue, nil).ok(); me["settings"] != true || me["role"] != "viewer" {
		t.Fatalf("me %v", me)
	}

	stripeNow := func() map[string]any {
		return a.console(http.MethodGet, "/v1/providers", viewer, nil).list("providers")[0]
	}
	was := stripeNow()
	if account := was["account"].(map[string]any); account["simulated"] != true || was["callback_url"] != "https://till.example/stripe/webhook" {
		t.Fatalf("%v", was)
	}
	save := func(change map[string]any) answer {
		body := map[string]any{"revision": stripeNow()["revision"], "enabled": true, "settings": map[string]string{"base_url": a.fake.URL}, "keep": []string{"secret_key", "webhook_secret"}}
		maps.Copy(body, change)
		return a.console(http.MethodPut, "/v1/providers/stripe", sue, body)
	}
	if r := save(map[string]any{"secrets": map[string]string{"secret_key": "sk_test_wrong"}}).want(http.StatusBadRequest, "TILL_INVALID_ARGUMENT"); r.body["field"] != "secret_key" {
		t.Fatalf("%s", r.raw)
	}
	save(map[string]any{"revision": 99}).want(http.StatusConflict, "TILL_SETTINGS_CHANGED")

	// The account of a payment stays; another key of it is in use at once.
	p, err := a.payments.CreatePayment(backend(t.Context()), &paymentv1.CreatePaymentRequest{CustomerId: "alice", Purpose: paymentv1.Purpose_PURPOSE_ORDER, Amount: 900, Currency: "USD", IdempotencyKey: "one"})
	if err != nil {
		t.Fatal(err)
	}
	a.fake.SetKey("sk_test_rolled")
	if r := save(map[string]any{"secrets": map[string]string{"secret_key": "sk_test_rolled"}}); r.code != http.StatusOK || strings.Contains(r.raw, "sk_test_rolled") {
		t.Fatalf("%d %s", r.code, r.raw)
	}
	if _, err := a.payments.CancelPayment(backend(t.Context()), &paymentv1.CancelPaymentRequest{Id: p.Id}); err != nil {
		t.Fatalf("with the next key: %v", err)
	}
	a.fake.Account = "acct_other"
	save(map[string]any{"secrets": map[string]string{"webhook_secret": "whsec_2"}}).want(http.StatusConflict, "TILL_ACCOUNT_IN_USE")
	a.console(http.MethodDelete, "/v1/providers/stripe", sue, nil).want(http.StatusConflict, "TILL_IN_USE")
	a.fake.Account = stripetest.AccountID

	// A signing secret is replaced once for each revision read.
	revision := a.console(http.MethodGet, "/v1/apps/shop", sue, nil).ok()["revision"]
	rotate := fmt.Sprintf("/v1/apps/shop/webhook-secret?revision=%v", revision)
	a.console(http.MethodPost, rotate, sue, map[string]any{"overlap_hours": 24}).ok()
	a.console(http.MethodPost, rotate, sue, map[string]any{"overlap_hours": 24}).want(http.StatusConflict, "TILL_SETTINGS_CHANGED")
	a.console(http.MethodPost, "/v1/apps/shop/webhook-secret?revision=x", sue, map[string]any{}).want(http.StatusBadRequest, "TILL_INVALID_ARGUMENT")

	// A key works from the moment it is made to the moment it is revoked.
	made := a.console(http.MethodPost, "/v1/apps/shop/keys", sue, map[string]string{"name": "worker"}).ok()
	call := func() int {
		return a.do(http.MethodGet, "/v1/payments", http.Header{"Authorization": {"Bearer " + made["secret"].(string)}}, nil, nil)
	}
	if code := call(); code != http.StatusOK {
		t.Fatalf("a new key: %d", code)
	}
	a.console(http.MethodDelete, "/v1/apps/shop/keys/"+made["key"].(map[string]any)["id"].(string), sue, nil).ok()
	if code := call(); code != http.StatusUnauthorized {
		t.Fatalf("a revoked key: %d", code)
	}
	if r := a.console(http.MethodGet, "/v1/apps/shop", viewer, nil); strings.Contains(r.raw, tillKey) || strings.Contains(r.raw, hookSecret.Encode()) || strings.Contains(r.raw, made["secret"].(string)) {
		t.Fatal("a secret shows")
	}
	if n := len(a.console(http.MethodGet, "/v1/audit?app=shop&action=key.create&operator_id=sue", viewer, nil).list("events")); n != 1 {
		t.Fatalf("%d in the audit trail", n)
	}

	// Turned off, till takes nothing new with it.
	a.console(http.MethodPost, "/v1/providers/stripe/switch", sue, map[string]bool{"enabled": false}).ok()
	_, err = a.payments.CreatePayment(backend(t.Context()), &paymentv1.CreatePaymentRequest{CustomerId: "alice", Purpose: paymentv1.Purpose_PURPOSE_ORDER, Amount: 900, Currency: "USD", IdempotencyKey: "two"})
	wantCode(t, err, codes.FailedPrecondition, "TILL_UNSUPPORTED")
	var out strings.Builder
	if err := till.Check(t.Context(), a.cfg, &out); err != nil || !strings.Contains(out.String(), "stripe ok: account "+stripetest.AccountID) {
		t.Fatalf("check: %q, %v", out.String(), err)
	}
}

func TestAdminAuthorization(t *testing.T) {
	a := start(t)
	viewer := a.operator("vic", consoleApp, "till.viewer")
	earlier := must(seal.NewSigner(seal.SignerConfig{Issuer: issuer, Keys: a.keys, Type: "at+jwt", Now: func() time.Time { return time.Now().Add(-time.Hour) }}))
	expired := must(earlier.Sign(t.Context(), seal.Token{Subject: "olive", Audience: []string{consoleApp}, TTL: time.Minute,
		Extra: map[string]any{"sid": "s1", "roles": []string{"till.admin"}}}))
	for _, e := range endpoints {
		var body any
		if e.method == http.MethodPost {
			body = "{}"
		}
		for name, token := range map[string]string{
			"nothing": "", "junk": "junk", "a till key": tillKey, "another app's admin": a.operator("mallory", appID, "till.admin"), "an expired token": expired,
		} {
			r := a.console(e.method, e.path, token, body)
			if r.code != http.StatusUnauthorized || r.body["code"] != "TILL_UNAUTHENTICATED" || r.header.Get("WWW-Authenticate") != "Bearer" {
				t.Errorf("%s %s with %s: %d %s", e.method, e.path, name, r.code, r.raw)
			}
		}
		if r := a.console(e.method, e.path, a.operator("rolf", consoleApp, "editor"), body); r.code != http.StatusForbidden || r.body["code"] != "TILL_ROLE_REQUIRED" {
			t.Errorf("%s %s without a role: %d %s", e.method, e.path, r.code, r.raw)
		}
		r := a.console(e.method, e.path, viewer, body)
		if e.change != (r.code == http.StatusForbidden && r.body["code"] == "TILL_ADMIN_REQUIRED") {
			t.Errorf("%s %s as a viewer: %d %s", e.method, e.path, r.code, r.raw)
		}
	}
	// The apps' API knows no operator, and the console's no path of it.
	if code := a.do(http.MethodGet, "/v1/payments", http.Header{"Authorization": {"Bearer " + a.operator("olive", consoleApp, "till.admin")}}, nil, nil); code != http.StatusUnauthorized {
		t.Errorf("an operator's token at the apps' API: %d", code)
	}
	if code := a.do(http.MethodGet, "/v1/ledger/accounts", http.Header{"Authorization": {"Bearer " + a.operator("olive", consoleApp, "till.admin")}}, nil, nil); code != http.StatusNotFound {
		t.Errorf("the console's API at the apps' listener: %d", code)
	}
}

func TestAdminCORS(t *testing.T) {
	a := start(t)
	preflight := func(origin string) http.Header {
		req := must(http.NewRequest(http.MethodOptions, a.admin+"/v1/payments/pay_1/refunds", nil))
		req.Header.Set("Origin", origin)
		req.Header.Set("Access-Control-Request-Method", "POST")
		resp := must(http.DefaultClient.Do(req))
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent || resp.Header.Get("Vary") != "Origin" {
			t.Fatalf("preflight of %s: %d %v", origin, resp.StatusCode, resp.Header)
		}
		return resp.Header
	}
	h := preflight(consoleOrigin)
	if h.Get("Access-Control-Allow-Origin") != consoleOrigin || !strings.Contains(h.Get("Access-Control-Allow-Headers"), "Authorization") ||
		h.Get("Access-Control-Allow-Credentials") != "" {
		t.Fatalf("console's origin: %v", h)
	}
	for _, origin := range []string{"https://evil.example", consoleOrigin + ".evil.example", "null"} {
		if h := preflight(origin); h.Get("Access-Control-Allow-Origin") != "" || h.Get("Access-Control-Allow-Methods") != "" {
			t.Errorf("%s allowed: %v", origin, h)
		}
	}
	// An error answers with the headers too, or the console cannot read it.
	if r := a.console(http.MethodGet, "/v1/me", "", nil); r.header.Get("Access-Control-Allow-Origin") != consoleOrigin || r.header.Get("Cache-Control") != "no-store" {
		t.Errorf("headers of an error: %v", r.header)
	}
}

func TestAdminConsole(t *testing.T) {
	a := start(t)
	ctx := backend(t.Context())
	admin := a.operator("olive", consoleApp, "till.admin")
	get := func(path string) answer { t.Helper(); return a.console(http.MethodGet, path, admin, nil) }
	post := func(path string, body any) answer { t.Helper(); return a.console(http.MethodPost, path, admin, body) }

	me := get("/v1/me").ok()
	if me["role"] != "admin" || me["name"] != "olive-name" || len(me["apps"].([]any)) != 2 || len(me["currencies"].([]any)) != 2 ||
		len(me["test_providers"].([]any)) != 1 || me["test_providers"].([]any)[0] != "stripe" {
		t.Fatalf("me %v", me)
	}
	var paid []*paymentv1.Payment
	for _, key := range []string{"order-1", "order-2", "order-3"} {
		p, err := a.payments.CreatePayment(ctx, &paymentv1.CreatePaymentRequest{CustomerId: "alice", Purpose: paymentv1.Purpose_PURPOSE_ORDER,
			Amount: 4200, Currency: "usd", IdempotencyKey: key, Reference: "ref-" + key, Metadata: map[string]string{"order": key}})
		if err != nil {
			t.Fatal(err)
		}
		a.fake.Pay(p.StripePaymentIntentId, stripetest.CardVisa)
		if code := a.stripeEvent("payment_intent.succeeded", p.StripePaymentIntentId, webhookSecret, time.Now()); code/100 != 2 {
			t.Fatalf("event: %d", code)
		}
		paid = append(paid, p)
	}
	id := paid[0].Id

	// Lists page through, newest first.
	first := get("/v1/payments?page_size=2")
	if l := first.list("payments"); len(l) != 2 || l[0]["id"] != paid[2].Id || strings.Contains(first.raw, "secret") {
		t.Fatalf("first page %s", first.raw)
	}
	second := get("/v1/payments?page_size=2&page_token=" + first.body["next_page_token"].(string))
	if l := second.list("payments"); len(l) != 1 || l[0]["id"] != id || second.body["next_page_token"] != nil {
		t.Fatalf("second page %s", second.raw)
	}
	if l := get("/v1/payments?q=ref-order-2&status=succeeded&provider=stripe&currency=usd&app=shop&from=2020-01-01T00:00:00Z").list("payments"); len(l) != 1 || l[0]["id"] != paid[1].Id {
		t.Fatalf("search %v", l)
	}
	for _, path := range []string{"/v1/payments?status=nope", "/v1/payments?page_size=0", "/v1/payments?from=yesterday", "/v1/payments?currency=dollar",
		"/v1/payments?q=" + strings.Repeat("a", 300), "/v1/overview?days=3", "/v1/reconciliations/someday", "/v1/ledger/entries",
		"/v1/credit/customer?app=shop", "/v1/payments?q=%00", "/v1/payments/%00", "/v1/subscriptions?q=%ff", "/v1/ledger/entries?account=%00", "/v1/disputes?state=maybe", "/v1/audit?from=2026-01-02T00:00:00Z&to=2026-01-01T00:00:00Z"} {
		get(path).want(http.StatusBadRequest, "TILL_INVALID_ARGUMENT")
	}
	for _, path := range []string{"/v1/payments?page_token=x", "/v1/payments?page_token=" + base64.RawURLEncoding.EncodeToString([]byte("1")), "/v1/ledger/entries?account=stripe:USD&page_token=-1",
		"/v1/credit?page_token=*", "/v1/credit?page_token=" + base64.RawURLEncoding.EncodeToString([]byte("a\x00")),
		"/v1/payments?page_token=" + base64.RawURLEncoding.EncodeToString([]byte("1|\x00")), "/v1/reconciliations?page_token=x", "/v1/audit?page_token=x"} {
		get(path).want(http.StatusBadRequest, "TILL_INVALID_PAGE_TOKEN")
	}

	// A refund, in part, twice under its key.
	refunds := "/v1/payments/" + id + "/refunds"
	ask := map[string]any{"amount": 1200, "reason": "damaged", "category": "requested_by_customer", "idempotency_key": "k1"}
	rf := post(refunds, ask).ok()
	if rf["status"] != "succeeded" || rf["amount"] != 1200.0 {
		t.Fatalf("refund %v", rf)
	}
	if again := post(refunds, ask).ok(); again["id"] != rf["id"] {
		t.Fatalf("again %v", again)
	}
	ask["amount"] = 1
	post(refunds, ask).want(http.StatusConflict, "TILL_IDEMPOTENCY_CONFLICT")
	post(refunds, map[string]any{"amount": 9999, "reason": "r", "idempotency_key": "k2"}).want(http.StatusUnprocessableEntity, "TILL_NOT_REFUNDABLE")
	post(refunds, map[string]any{"amount": 1, "idempotency_key": "k2"}).want(http.StatusBadRequest, "TILL_INVALID_ARGUMENT")
	post(refunds, `{"amount": 1, "idempotency_key": "k2", "customer": "x"}`).want(http.StatusBadRequest, "TILL_INVALID_ARGUMENT")
	post(refunds, `{} {}`).want(http.StatusBadRequest, "TILL_INVALID_ARGUMENT")
	post(refunds, `{"reason": "`+strings.Repeat("x", 70<<10)+`"}`).want(http.StatusRequestEntityTooLarge, "TILL_INVALID_ARGUMENT")
	post("/v1/payments/pay_none/refunds", map[string]any{"amount": 1, "reason": "r", "idempotency_key": "k2"}).want(http.StatusNotFound, "TILL_NOT_FOUND")

	detail := get("/v1/payments/" + id)
	if detail.ok()["refundable"] != 3000.0 || len(detail.list("refunds")) != 1 || len(detail.list("transfers")) != 3 ||
		len(detail.list("timeline")) != 4 || strings.Contains(detail.raw, "_secret_") {
		t.Fatalf("detail %s", detail.raw)
	}
	get("/v1/payments/pay_none").want(http.StatusNotFound, "TILL_NOT_FOUND")

	// Credit: a grant, its balance and its history.
	grant := map[string]any{"app": "shop", "customer_id": "team/alice", "currency": "pts", "amount": 50, "reason": "sorry", "idempotency_key": "g1",
		"expire_time": time.Now().Add(48 * time.Hour).UTC().Format(time.RFC3339)}
	for range 2 {
		if b := post("/v1/credit/grants", grant).ok(); b["available"] != 50.0 || b["currency"] != "PTS" {
			t.Fatalf("grant %v", b)
		}
	}
	customer := url.Values{"app": {"shop"}, "customer_id": {"team/alice"}, "currency": {"PTS"}}.Encode()
	if b := get("/v1/credit/customer?" + customer).list("balances"); len(b) != 1 || len(b[0]["lots"].([]any)) != 1 || b[0]["granted"] != 50.0 {
		t.Fatalf("balances %v", b)
	}
	if e := get("/v1/credit/entries?" + customer).list("entries"); len(e) != 1 || e[0]["description"] != "sorry" {
		t.Fatalf("entries %v", e)
	}
	if l := get("/v1/credit?customer_id=team").list("accounts"); len(l) != 1 || l[0]["customer_id"] != "team/alice" {
		t.Fatalf("credit %v", l)
	}

	// Subscriptions.
	sub, err := a.subs.CreateSubscription(ctx, &paymentv1.CreateSubscriptionRequest{CustomerId: "alice", PlanId: "pro", IdempotencyKey: "s1"})
	if err != nil {
		t.Fatal(err)
	}
	inv, pi := a.fake.LatestInvoice(sub.StripeSubscriptionId)
	a.fake.Pay(pi, stripetest.CardVisa)
	if code := a.stripeEvent("invoice.paid", inv, webhookSecret, time.Now()); code/100 != 2 {
		t.Fatalf("event: %d", code)
	}
	if l := get("/v1/subscriptions?q=alice&status=active").list("subscriptions"); len(l) != 1 {
		t.Fatalf("subscriptions %v", l)
	}
	path := "/v1/subscriptions/" + sub.Id
	if s := post(path+"/cancel", map[string]any{"at_period_end": true, "reason": "asked"}).ok(); s["cancel_at_period_end"] != true {
		t.Fatalf("cancel %v", s)
	}
	if s := post(path+"/resume", map[string]any{}).ok(); s["cancel_at_period_end"] != false {
		t.Fatalf("resume %v", s)
	}
	if s := post(path+"/cancel", map[string]any{}).ok(); s["status"] != "canceled" {
		t.Fatalf("end %v", s)
	}
	post(path+"/resume", map[string]any{}).want(http.StatusUnprocessableEntity, "TILL_SUBSCRIPTION_ENDED")
	if d := get(path); len(d.list("invoices")) != 1 || strings.Contains(d.raw, "secret") {
		t.Fatalf("subscription %s", d.raw)
	}

	// Disputes.
	a.fake.Dispute(paid[1].StripePaymentIntentId)
	if code := a.stripeEvent("charge.dispute.created", a.fake.DisputeID(paid[1].StripePaymentIntentId), webhookSecret, time.Now()); code/100 != 2 {
		t.Fatalf("event: %d", code)
	}
	if l := get("/v1/disputes?state=open").list("disputes"); len(l) != 1 || l[0]["status"] != "needs_response" {
		t.Fatalf("disputes %v", l)
	}
	if l := get("/v1/disputes?state=closed").list("disputes"); len(l) != 0 {
		t.Fatalf("closed disputes %v", l)
	}

	// The reconciliation of yesterday, in the background.
	day := time.Now().UTC().AddDate(0, 0, -1).Format(time.DateOnly)
	run := post("/v1/reconciliations/"+day+"/runs", nil)
	if run.code != http.StatusAccepted || run.body["started"] != true {
		t.Fatalf("run %d %s", run.code, run.raw)
	}
	for i := 0; ; i++ {
		d := get("/v1/reconciliations/" + day).ok()
		if d["running"] == false && d["status"] == "ok" {
			break
		}
		if i > 100 {
			t.Fatalf("day %v", d)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if l := get("/v1/reconciliations").list("days"); len(l) != 1 || l[0]["day"] != day {
		t.Fatalf("days %v", l)
	}
	post("/v1/reconciliations/"+time.Now().UTC().Format(time.DateOnly)+"/runs", nil).want(http.StatusBadRequest, "TILL_INVALID_ARGUMENT")

	// The overview and the ledger.
	o := get("/v1/overview?days=7")
	if totals := o.list("totals"); len(totals) != 1 || totals[0]["payments"] != 4.0 || totals[0]["refunded"] != 1200.0 || o.body["reconciliation"].(map[string]any)["status"] != "ok" ||
		o.body["attention"].(map[string]any)["open_disputes"] != 1.0 {
		t.Fatalf("overview %s", o.raw)
	}
	accounts := get("/v1/ledger/accounts")
	if len(accounts.list("credit")) != 1 || len(accounts.list("accounts")) != 28 {
		t.Fatalf("accounts %s", accounts.raw)
	}
	entries := get("/v1/ledger/entries?account=stripe:USD&page_size=2")
	if l := entries.list("entries"); len(l) != 2 || entries.body["next_page_token"] == nil {
		t.Fatalf("entries %s", entries.raw)
	}

	// The audit trail has each change of the operator once, and no reading. The
	// import that set till up is in it too, under no operator of ward.
	log := get("/v1/audit?operator_id=olive&page_size=3")
	if l := log.list("events"); len(l) != 3 || l[0]["operator_id"] != "olive" || l[0]["operator_name"] != "olive-name" || l[0]["action"] != "reconciliation.run" ||
		l[0]["client_ip"] != "127.0.0.1" || !strings.HasPrefix(l[0]["request_id"].(string), "req_") {
		t.Fatalf("audit %s", log.raw)
	}
	rest := get("/v1/audit?operator_id=olive&page_size=100&page_token=" + log.body["next_page_token"].(string)).list("events")
	if len(rest) != 7 { // of 2 for the run, 2 for each of 3 changes of the subscription, the grant and the refund
		t.Fatalf("%d more events %v", len(rest), rest)
	}
	if l := get("/v1/audit?app=shop&action=payment.refund&operator_id=olive&resource_id=" + id + "&outcome=success").list("events"); len(l) != 1 ||
		l[0]["reason"] != "damaged" || l[0]["details"].(map[string]any)["amount"] != 1200.0 {
		t.Fatalf("refund's event %v", l)
	}
}

// TestAppsWithoutWard has ward gone while an app is turned on: whoever has a
// token goes on, and only those of an app that is off are refused.
func TestAppsWithoutWard(t *testing.T) {
	a := start(t)
	sue := a.operator("sue", consoleApp, "till.settings")
	user := func(app string) (int, string) {
		t.Helper()
		var out struct {
			Details []struct{ Reason string }
		}
		code := a.do(http.MethodGet, "/v1/subscriptions", http.Header{"Authorization": {"Bearer " + a.operator("alice", app)}}, nil, &out)
		for _, d := range out.Details {
			if d.Reason != "" {
				return code, d.Reason
			}
		}
		return code, ""
	}
	in := func(app string) {
		t.Helper()
		if code, reason := user(app); code != http.StatusOK {
			t.Errorf("a user of %s: %d %s", app, code, reason)
		}
	}
	turn := func(app string, on bool) {
		t.Helper()
		now, body := a.console(http.MethodGet, "/v1/apps/"+app, sue, nil).ok(), map[string]any{"enabled": on}
		for _, name := range []string{"revision", "providers", "top_up_currencies", "top_up_min", "top_up_max", "bundle_id", "apple_id", "subscription_group", "webhook_enabled", "webhook_url", "webhook_types"} {
			if v, ok := now[name]; ok {
				body[name] = v
			}
		}
		a.console(http.MethodPut, "/v1/apps/"+app, sue, body).ok()
	}
	turn("other", false)
	in("shop")
	if code, _ := user("other"); code != http.StatusUnauthorized {
		t.Errorf("a user of an app that has been off: %d", code)
	}
	sub := a.subscribed("carol")

	a.jwks.Close()
	turn("other", true)
	in("shop")
	in("other")
	turn("shop", false)
	in("other")
	if code, reason := user("shop"); code != http.StatusForbidden || reason != "TILL_UNKNOWN_APP" {
		t.Errorf("a user of an app that is off: %d %s", code, reason)
	}
	if !strings.Contains(a.logs(), `"level":"INFO","msg":"refused a user of an app that is not served","app":"shop"`) {
		t.Error("the log does not tell of it")
	}
	if code, _ := user(consoleApp); code != http.StatusUnauthorized {
		t.Errorf("an operator: %d", code)
	}
	// What was sold goes on.
	if l := a.console(http.MethodGet, "/v1/subscriptions?app=shop&q=carol", sue, nil).list("subscriptions"); len(l) != 1 || l[0]["id"] != sub.Id || l[0]["status"] != "trialing" {
		t.Errorf("the subscription of an app that is off: %v", l)
	}
	turn("shop", true)
	in("shop")
}
