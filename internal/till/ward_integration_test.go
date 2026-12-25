//go:build integration

package till_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/luminyra/dove"
	dovenats "github.com/luminyra/dove/nats"
	"github.com/luminyra/hail"
	paymentv1 "github.com/luminyra/till/api/gen/go/till/payment/v1"
	"github.com/luminyra/till/internal/till"
	wardevent "github.com/luminyra/ward/event"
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

// TestCloseByHand closes customers whose deletion till never heard of, from
// the command line and through the internal listener.
func TestCloseByHand(t *testing.T) {
	a := start(t, map[string]string{"TILL_WARD_EVENTS_ENABLED": "false", "TILL_WARD_WEBHOOK_SECRETS": ""})
	one, two := a.subscribed("user-1"), a.subscribed("user-2")
	var out strings.Builder
	if err := till.CloseCustomers(t.Context(), a.cfg, "shop", []string{"user-1", "user-1"}, &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != "shop user-1: closed\nshop user-1: closed before\n" {
		t.Fatalf("%q", out.String())
	}
	if err := till.CloseCustomers(t.Context(), a.cfg, "elsewhere", []string{"user-1"}, &out); err == nil {
		t.Fatal("closed in an app that till does not serve")
	}
	post := func(body string, status int) string {
		t.Helper()
		resp, err := http.Post(a.internal+"/closures", "application/json", strings.NewReader(body))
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
	for _, news := range []string{"true", "false"} {
		if got := post(`{"app":"shop","customer":"user-2","deleteTime":"2026-12-01T00:00:00Z"}`, http.StatusOK); !strings.Contains(got, `"news":`+news) {
			t.Fatal(got)
		}
	}
	for _, body := range []string{"", "[]", `{"app":"shop"}`, `{"app":"elsewhere","customer":"user-2"}`, `{"app":"shop","customer":"user-2","reopen":true}`} {
		post(body, http.StatusBadRequest)
	}
	a.ended(two.Id)
	// The till that serves looks for what the command left every 30 seconds,
	// and right after the request here.
	a.ended(one.Id)
}
