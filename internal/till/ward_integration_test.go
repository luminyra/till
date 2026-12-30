//go:build integration

package till_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/luminyra/cask"
	"github.com/luminyra/dove"
	dovenats "github.com/luminyra/dove/nats"
	"github.com/luminyra/hail"
	paymentv1 "github.com/luminyra/till/api/gen/go/till/payment/v1"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/till"
	wardevent "github.com/luminyra/ward/event"
	"github.com/luminyra/ward/sdk/go/leavers"
	natsgo "github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/grpc/codes"
)

// wardBody is the body of an event of ward's about a user or a machine.
func wardBody(typ wardevent.Type, app, id string) []byte {
	var data any = wardevent.UserData{AppID: app, UserID: id, User: wardevent.User{UserID: id}}
	if wardevent.IsMachine(id) {
		data = wardevent.MachineData{AppID: app, UserID: id, Machine: wardevent.Machine{MachineID: id}}
	}
	return must(json.Marshal(wardevent.Message[any]{Type: typ, Timestamp: time.Now().UTC(), Data: data}))
}

// wardPosts posts an event to till as ward's webhook does.
func (a *app) wardPosts(id string, body []byte, secret hail.Secret) int {
	a.t.Helper()
	req := must(http.NewRequestWithContext(a.t.Context(), http.MethodPost, a.internal+"/hooks/ward", strings.NewReader(string(body))))
	hail.SetHeaders(req.Header, id, time.Now(), body, secret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

// ended waits until a subscription ends with its period.
func (a *app) ended(id string) {
	a.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		sub, err := a.subs.GetSubscription(backend(a.t.Context()), &paymentv1.GetSubscriptionRequest{Id: id})
		if err != nil {
			a.t.Fatal(err)
		}
		if sub.CancelAtPeriodEnd {
			return
		}
		if time.Now().After(deadline) {
			a.t.Fatalf("still renews: %v", sub)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (a *app) subscribed(customer string) *paymentv1.Subscription {
	a.t.Helper()
	sub, err := a.subs.CreateSubscription(backend(a.t.Context()), &paymentv1.CreateSubscriptionRequest{CustomerId: customer, PlanId: "team", IdempotencyKey: customer})
	if err != nil {
		a.t.Fatal(err)
	}
	return sub
}

// TestWardDeletions has ward tell of deletions by both ways, NATS and its
// webhook.
func TestWardDeletions(t *testing.T) {
	a := start(t)
	byNATS, byHook, machine := a.subscribed("user-nats"), a.subscribed("user-hook"), a.subscribed("machine_1")

	// The stream comes after till, as ward may start later.
	nc, err := natsgo.Connect(a.nats)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	js := must(jetstream.New(nc))
	pub := dovenats.NewStreamPublisher(js, jetstream.StreamConfig{Name: "WARD_EVENTS", Subjects: []string{"ward.events.>"}, Duplicates: time.Minute})
	send := func(id string, typ wardevent.Type, app, who string) {
		t.Helper()
		if err := pub.Publish(t.Context(), dove.Message{ID: id, Topic: wardevent.Subject("", app, typ), Key: who, Payload: wardBody(typ, app, who)}); err != nil {
			t.Fatal(err)
		}
	}
	send("e0", wardevent.UserUpdated, "shop", "user-hook")
	send("e1", wardevent.UserDeleted, "elsewhere", "user-hook")
	send("e2", wardevent.UserDeleted, "shop", "user-nats")
	send("e3", wardevent.MachineDeleted, "shop", "machine_1")
	a.ended(byNATS.Id)
	a.ended(machine.Id)
	if sub, err := a.subs.GetSubscription(backend(t.Context()), &paymentv1.GetSubscriptionRequest{Id: byHook.Id}); err != nil || sub.CancelAtPeriodEnd {
		t.Fatalf("another customer's: %v, %v", sub, err)
	}

	body := wardBody(wardevent.UserDeleted, "shop", "user-hook")
	if code := a.wardPosts("e4", body, hail.NewSecret()); code != http.StatusUnauthorized {
		t.Fatalf("not signed by ward: %d", code)
	}
	for range 2 {
		if code := a.wardPosts("e4", body, wardSecret); code != http.StatusNoContent {
			t.Fatalf("webhook: %d", code)
		}
	}
	// It comes by NATS as well.
	send("e4", wardevent.UserDeleted, "shop", "user-hook")
	a.ended(byHook.Id)
	for _, ignored := range []struct {
		typ wardevent.Type
		who string
	}{{wardevent.UserUpdated, "bob"}, {wardevent.MachineUpdated, "machine_2"}} {
		if code := a.wardPosts("i-"+ignored.who, wardBody(ignored.typ, "shop", ignored.who), wardSecret); code != http.StatusNoContent {
			t.Fatalf("%s: %d", ignored.typ, code)
		}
		a.subscribed(ignored.who)
	}

	_, err = a.payments.CreatePayment(backend(t.Context()), &paymentv1.CreatePaymentRequest{CustomerId: "user-hook", Purpose: paymentv1.Purpose_PURPOSE_ORDER,
		Amount: 1000, Currency: "usd", IdempotencyKey: "late"})
	wantCode(t, err, codes.FailedPrecondition, "TILL_CUSTOMER_DELETED")

	// Three wait to be looked at again, which operators can see.
	resp, err := http.Get(a.internal + "/closures")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		Closures []struct {
			App, Customer, LastError string
			CloseTime                time.Time
		}
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || len(out.Closures) != 3 {
		t.Fatalf("closures %+v, %v", out, err)
	}
	for _, c := range out.Closures {
		if c.App != "shop" || c.LastError != "" || c.CloseTime.IsZero() {
			t.Fatalf("closure %+v", c)
		}
	}
	if status, ends := a.fake.SubscriptionStatus(byHook.StripeSubscriptionId); status != "trialing" || !ends {
		t.Fatalf("at Stripe %s, ends %v", status, ends)
	}
}

// TestWithoutWard has till start with neither way, and with a NATS that is
// not there.
func TestWithoutWard(t *testing.T) {
	a := start(t, map[string]string{"TILL_WARD_EVENTS_ENABLED": "false", "TILL_WARD_WEBHOOK_SECRETS": ""})
	if code := a.wardPosts("e1", wardBody(wardevent.UserDeleted, "shop", "bob"), wardSecret); code != http.StatusNotFound {
		t.Fatalf("webhook without a secret: %d", code)
	}
	start(t, map[string]string{"TILL_WARD_EVENTS_NATS_URL": "nats://127.0.0.1:1"})
}

// The customers of TestCloseByHand, with IDs as ward makes them.
const (
	stays      = "0198c0de-0000-7000-8000-000000000001"
	leaver     = "0198c0de-0000-7000-8000-000000000002"
	other      = "0198c0de-0000-7000-8000-000000000003"
	oldMachine = "machine_0198c0de-0000-7000-8000-000000000004"
	newcomer   = "0198c0df-0000-7000-8000-000000000005" // made after the others
	appKey     = "rk_shop"
)

// fakeWard answers as ward does to who has the app's key: that it has those
// in there alone, and nothing else about unclear.
func fakeWard(t *testing.T, unclear string, there ...string) *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/access/key", func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("Authorization") {
		case "Bearer " + appKey:
			_, _ = io.WriteString(w, `{"appId":"shop","readOnly":true}`)
		case "Bearer rk_full":
			_, _ = io.WriteString(w, `{"appId":"shop"}`)
		case "Bearer rk_ill":
			w.WriteHeader(http.StatusBadGateway)
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	})
	mux.HandleFunc("GET /oauth2/apps", func(w http.ResponseWriter, r *http.Request) {
		apps := []map[string]string{}
		for _, id := range r.URL.Query()["app_id"] {
			if slices.Contains([]string{"shop", "other", "mall"}, id) {
				apps = append(apps, map[string]string{"app_id": id, "name": "The " + id})
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"apps": apps})
	})
	mux.HandleFunc("GET /v1/{kind}/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, reason := r.PathValue("id"), "USER_NOT_FOUND"
		if wardevent.IsMachine(id) {
			reason = "MACHINE_NOT_FOUND"
		}
		switch {
		case r.Header.Get("Authorization") != "Bearer "+appKey || id == unclear:
			w.WriteHeader(http.StatusForbidden)
		case slices.Contains(there, id):
			_, _ = io.WriteString(w, `{}`)
		default:
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"status":404,"code":"NOT_FOUND","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"`+reason+`","domain":"ward.luminyra.dev"}]}`)
		}
	})
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

// TestAppDeleted has ward delete the app shop: nobody is charged for it any
// more, and what was paid stays. An app that was never used goes.
func TestAppDeleted(t *testing.T) {
	var gone atomic.Value
	gone.Store("")
	ward := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apps := []map[string]string{}
		for _, id := range r.URL.Query()["app_id"] {
			if !strings.Contains(gone.Load().(string), id) {
				apps = append(apps, map[string]string{"app_id": id, "name": id})
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"apps": apps})
	}))
	t.Cleanup(ward.Close)
	a := start(t, map[string]string{"TILL_WARD_ORIGIN": ward.URL})
	first, second := a.subscribed("ada"), a.subscribed("bob")
	deleted := func(app string) []byte {
		return must(json.Marshal(wardevent.Message[wardevent.AppData]{Type: wardevent.AppDeleted, Timestamp: time.Now().UTC(), Data: wardevent.AppData{AppID: app}}))
	}
	count := func(query string) int {
		t.Helper()
		n, err := a.db.Get[int](t.Context(), query)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if code := a.wardPosts("e1", deleted("shop"), wardSecret); code != http.StatusInternalServerError {
		t.Fatalf("an app that ward still has: %d", code)
	}
	if n := count("SELECT count(*) FROM apps WHERE enabled"); n != 2 {
		t.Fatalf("%d apps are on", n)
	}
	gone.Store("shop other")
	for _, app := range []string{"shop", "other", "shop"} { // the last is told again
		if code := a.wardPosts("e-"+app, deleted(app), wardSecret); code != http.StatusNoContent {
			t.Fatalf("%s: %d", app, code)
		}
	}
	if n := count("SELECT count(*) FROM apps WHERE app_id = 'shop' AND NOT enabled"); n != 1 {
		t.Error("the app that was used is not kept, turned off")
	}
	if n := count("SELECT count(*) FROM apps WHERE app_id = 'other'") + count("SELECT count(*) FROM app_keys"); n != 0 {
		t.Errorf("%d unused apps and keys are left", n)
	}
	if n := count("SELECT count(*) FROM customer_closures WHERE app = 'shop'"); n != 2 {
		t.Errorf("%d customers are closed", n)
	}
	if n := count("SELECT count(*) FROM subscriptions WHERE app = 'shop'"); n != 2 {
		t.Errorf("%d subscriptions are kept", n)
	}
	_, err := a.subs.GetSubscription(backend(t.Context()), &paymentv1.GetSubscriptionRequest{Id: first.Id})
	if err == nil {
		t.Error("the key of a deleted app works")
	}
	deadline := time.Now().Add(15 * time.Second)
	for count("SELECT count(*) FROM subscriptions WHERE app = 'shop' AND NOT cancel_at_period_end AND status NOT IN ('canceled', 'incomplete_expired')") > 0 {
		if time.Now().After(deadline) {
			t.Fatalf("%s or %s still renews", first.Id, second.Id)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if n := count("SELECT count(*) FROM wake_events WHERE stream = 'shop' AND actor_id = 'ward' AND action IN ('app.update', 'key.revoke')"); n < 2 {
		t.Errorf("%d records of it", n)
	}
}

// TestSweep has ward delete apps of which till never heard: the used one is turned
// off, with what was paid kept, and the other goes. Nothing happens while ward does
// not answer, or to an app that it has.
func TestSweep(t *testing.T) {
	const used, unused, kept = "0198c0de-0000-7000-8000-000000000001", "0198c0de-0000-7000-8000-000000000002", "0198c0de-0000-7000-8000-000000000003"
	var away atomic.Bool
	away.Store(true)
	ward := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if away.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		apps := []map[string]string{}
		for _, id := range r.URL.Query()["app_id"] {
			if id != used && id != unused {
				apps = append(apps, map[string]string{"app_id": id, "name": id})
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"apps": apps})
	}))
	t.Cleanup(ward.Close)
	a := start(t, map[string]string{"TILL_WARD_ORIGIN": ward.URL})
	exec := func(query string, args cask.Args) {
		t.Helper()
		if _, err := a.db.Exec(t.Context(), query, args); err != nil {
			t.Fatal(err)
		}
	}
	for _, app := range []string{used, unused, kept} {
		exec("INSERT INTO apps SELECT (jsonb_populate_record(a, jsonb_build_object('app_id', @app::text))).* FROM apps a WHERE app_id = 'other'", cask.Args{"app": app})
	}
	exec("INSERT INTO app_store_accounts (token, app, customer, created_at) VALUES ('token', @app, 'ada', now())", cask.Args{"app": used})
	apps := func() string {
		t.Helper()
		s, err := a.db.Get[string](t.Context(), "SELECT string_agg(right(app_id, 1) || CASE WHEN enabled THEN ' on' ELSE ' off' END, ', ' ORDER BY app_id) FROM apps WHERE app_id LIKE '0198%'")
		if err != nil {
			t.Fatal(err)
		}
		return s
	}

	// Another replica, which looks more often.
	ctx, cancel := context.WithCancel(context.Background())
	started, done := make(chan map[string]net.Addr, 1), make(chan error, 1)
	go func() {
		done <- till.Serve(ctx, a.cfg, till.Options{Version: "test", Log: io.Discard, AppSweep: 10 * time.Millisecond, Started: func(m map[string]net.Addr) { started <- m }})
	}()
	select {
	case <-started:
	case err := <-done:
		cancel()
		t.Fatalf("till stopped: %v", err)
	}
	defer func() {
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	}()
	time.Sleep(time.Second) // a hundred checks
	if got := apps(); got != "1 on, 2 on, 3 on" {
		t.Fatalf("while ward is away: %s", got)
	}
	away.Store(false)
	for deadline := time.Now().Add(30 * time.Second); apps() != "1 off, 3 on"; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("apps: %s", apps())
		}
	}
	records := func() int {
		t.Helper()
		n, err := a.db.Get[int](t.Context(), "SELECT count(*) FROM wake_events WHERE stream = @app AND actor_id = 'ward'", cask.Args{"app": used})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	closed, err := a.db.Get[int](t.Context(), "SELECT count(*) FROM customer_closures WHERE app = @app AND customer = 'ada'", cask.Args{"app": used})
	if err != nil || closed != 1 {
		t.Errorf("%d customers are closed, %v", closed, err)
	}
	if bought, err := a.db.Get[int](t.Context(), "SELECT count(*) FROM app_store_accounts WHERE app = @app", cask.Args{"app": used}); err != nil || bought != 1 {
		t.Errorf("%d accounts of the used app are kept, %v", bought, err)
	}
	// It is done with, and not retired over and over.
	n := records()
	time.Sleep(time.Second)
	if again := records(); n == 0 || again != n {
		t.Errorf("%d records of it, then %d", n, again)
	}
}

// closures returns what the internal listener lists.
func (a *app) closures() map[string]bool {
	a.t.Helper()
	resp, err := http.Get(a.internal + "/closures")
	if err != nil {
		a.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		Closures []struct {
			Customer   string
			ReviewTime *time.Time
		}
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		a.t.Fatal(err)
	}
	list := map[string]bool{}
	for _, c := range out.Closures {
		list[c.Customer] = c.ReviewTime != nil
	}
	return list
}

// TestCloseByHand closes the customers whose deletion till never heard of,
// from the command line.
func TestCloseByHand(t *testing.T) {
	ward := fakeWard(t, other, stays, newcomer)
	a := start(t, map[string]string{"TILL_WARD_EVENTS_ENABLED": "false", "TILL_WARD_WEBHOOK_SECRETS": "", "TILL_WARD_ORIGIN": ward.URL})
	setUp := a.operator("sue", consoleApp, "till.settings")
	wardKey := func(key string) answer {
		return a.console(http.MethodPut, "/v1/apps/shop/ward-key", setUp, map[string]string{"key": key})
	}
	for _, key := range []string{"rk_mall", "rk_full", "sk_shop", "shop"} {
		wardKey(key).want(http.StatusBadRequest, "TILL_INVALID_ARGUMENT")
	}
	// That ward does not say is no word against the key, and none for it.
	wardKey("rk_ill").want(http.StatusServiceUnavailable, "TILL_WARD_UNAVAILABLE")
	if err := till.CloseCustomers(t.Context(), a.cfg, "shop", nil, true, io.Discard); err == nil {
		t.Error("closed without a key")
	}
	wardKey(appKey).ok()
	check := func(origin string) error {
		cfg := a.cfg
		cfg.Ward.Origin = origin
		return till.Check(t.Context(), cfg, io.Discard)
	}
	if err := check(ward.URL); err != nil {
		t.Errorf("checked with the key in order: %v", err)
	}
	if err := check("http://127.0.0.1:1"); !errors.Is(err, domain.ErrWardUnavailable) {
		t.Errorf("checked while ward is away: %v", err)
	}
	a.subscribed(stays)
	latest := a.subscribed(newcomer)
	gone, machine, unsure, guest := a.subscribed(leaver), a.subscribed(oldMachine), a.subscribed(other), a.subscribed("guest-7")
	run := func(ward *httptest.Server, yes bool, ids ...string) (string, error) {
		t.Helper()
		cfg := a.cfg
		cfg.Ward.Origin = ward.URL
		var out strings.Builder
		err := till.CloseCustomers(t.Context(), cfg, "shop", ids, yes, &out)
		return out.String(), err
	}
	// Nothing is written by a list, or when ward has nobody.
	out, err := run(ward, false)
	if !errors.Is(err, leavers.ErrIncomplete) || !strings.Contains(out, leaver) || !strings.Contains(out, gone.Id) || !strings.Contains(out, "last paid") && !strings.Contains(out, "trialing") {
		t.Errorf("listed %q, %v", out, err)
	}
	if _, err := run(fakeWard(t, ""), true); err == nil {
		t.Error("closed though ward has nobody")
	}
	// Restored from a backup, ward lacks whoever signed up since.
	if out, err := run(fakeWard(t, other, stays), true); !errors.Is(err, leavers.ErrOldWard) || !strings.Contains(out, newcomer) {
		t.Errorf("a ward with old data: %q, %v", out, err)
	}
	if out, err := run(ward, true, "0198c0de-0000-7000-8000-00000000000f", "guest-7", stays); err != nil {
		t.Errorf("nobody to close: %q, %v", out, err)
	}
	if list := a.closures(); len(list) != 0 {
		t.Fatalf("closed %v", list)
	}

	if out, err := run(ward, true); !errors.Is(err, leavers.ErrIncomplete) {
		t.Errorf("closed %q, %v; want that one is unclear", out, err)
	}
	if list := a.closures(); len(list) != 2 || list[leaver] || list[oldMachine] {
		t.Fatalf("closed %v", list)
	}
	// The till that serves looks for them within half a minute, or as soon as
	// it hears of another.
	waker := a.subscribed("waker")
	resp, err := http.Post(a.internal+"/closures", "application/json", strings.NewReader(`{"app":"shop","customer":"waker"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	for _, sub := range []*paymentv1.Subscription{waker, gone, machine} {
		a.ended(sub.Id)
	}
	for _, sub := range []*paymentv1.Subscription{unsure, guest, latest} {
		if got, err := a.subs.GetSubscription(backend(t.Context()), &paymentv1.GetSubscriptionRequest{Id: sub.Id}); err != nil || got.CancelAtPeriodEnd {
			t.Errorf("%s ends: %v, %v", sub.CustomerId, got, err)
		}
	}
	if err := till.CloseCustomers(t.Context(), a.cfg, "elsewhere", nil, true, io.Discard); err == nil {
		t.Error("closed in an app that till does not serve")
	}
}

// TestSettleByHand settles, from the command line, a customer whom Stripe
// does not have.
func TestSettleByHand(t *testing.T) {
	a := start(t)
	sub := a.subscribed(leaver)
	a.fake.ForgetCustomers()
	if code := a.wardPosts("e1", wardBody(wardevent.UserDeleted, "shop", leaver), wardSecret); code != http.StatusNoContent {
		t.Fatal(code)
	}
	for deadline := time.Now().Add(15 * time.Second); !a.closures()[leaver]; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("waits for nobody: %v", a.closures())
		}
	}
	for _, yes := range []bool{false, true} {
		var out strings.Builder
		if err := till.SettleCustomers(t.Context(), a.cfg, "shop", []string{leaver}, yes, &out); err != nil || !strings.Contains(out.String(), sub.StripeSubscriptionId) {
			t.Fatalf("%q, %v", out.String(), err)
		}
		if _, open := a.closures()[leaver]; open == yes {
			t.Fatalf("with yes %v: %v", yes, a.closures())
		}
	}
	for app, id := range map[string]string{"shop": leaver, "elsewhere": leaver} {
		if err := till.SettleCustomers(t.Context(), a.cfg, app, []string{id}, true, io.Discard); err == nil {
			t.Errorf("settled again in %s", app)
		}
	}
}

// TestPostClosure closes a customer through the internal listener.
func TestPostClosure(t *testing.T) {
	a := start(t, map[string]string{"TILL_WARD_EVENTS_ENABLED": "false", "TILL_WARD_WEBHOOK_SECRETS": ""})
	sub := a.subscribed("user-2")
	post := func(typ, body string, status int) string {
		t.Helper()
		resp, err := http.Post(a.internal+"/closures", typ, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		text := must(io.ReadAll(resp.Body))
		if resp.StatusCode != status {
			t.Fatalf("%s: %d %s", body, resp.StatusCode, text)
		}
		return string(text)
	}
	const json, good = "application/json", `{"app":"shop","customer":"user-2","deleteTime":"2026-12-01T00:00:00Z"}`
	for _, typ := range []string{"", "text/plain", "application/x-www-form-urlencoded", "text/plain; application/json"} {
		post(typ, good, http.StatusUnsupportedMediaType)
	}
	for _, body := range []string{
		good + " {}", good + "!", good + strings.Repeat(" ", 4096),
		"", "[]", `{"app":"shop"}`, `{"app":"elsewhere","customer":"user-2"}`, `{"app":"shop","customer":"user-2","reopen":true}`,
		`{"app":"shop","customer":"user-2","deleteTime":"2999-01-01T00:00:00Z"}`,
	} {
		post(json, body, http.StatusBadRequest)
	}
	post(json, `{"app":"shop","customer":"user-3"}`, http.StatusNotFound)
	if list := a.closures(); len(list) != 0 {
		t.Fatalf("closed %v", list)
	}
	for _, news := range []string{"true", "false"} {
		if got := post(json+"; charset=utf-8", good, http.StatusOK); !strings.Contains(got, `"news":`+news) {
			t.Fatal(got)
		}
	}
	a.ended(sub.Id)
}
