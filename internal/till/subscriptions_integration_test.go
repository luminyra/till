//go:build integration

package till_test

import (
	"encoding/binary"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/luminyra/moor"
	moornats "github.com/luminyra/moor/nats"
	pier "github.com/luminyra/pier/api"
	paymentv1 "github.com/luminyra/till/api/gen/go/till/payment/v1"
	"github.com/luminyra/till/event"
	"github.com/luminyra/till/internal/adapter/stripe/stripetest"
	natsgo "github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"
)

// device is a connection of a customer, as pier's node n1 holds it: it
// reads what till routes to the node.
type device struct {
	t   *testing.T
	sub *natsgo.Subscription
}

func connect(t *testing.T, a *app, user string) *device {
	t.Helper()
	nc := must(natsgo.Connect(a.nats))
	t.Cleanup(nc.Close)
	js := must(jetstream.New(nc))
	routes, err := moornats.NewLocator(t.Context(), moornats.Config{JetStream: js})
	if err != nil {
		t.Fatal(err)
	}
	if err := routes.Register(t.Context(), time.Hour, moor.Route{User: user, Device: "phone", Session: "s1", Node: "n1", Since: time.Now()}); err != nil {
		t.Fatal(err)
	}
	return &device{t: t, sub: must(nc.SubscribeSync("im.push.n1"))}
}

// next returns the next push of the method given, skipping others.
func (d *device) next(method uint16, into proto.Message) {
	d.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		msg, err := d.sub.NextMsg(time.Until(deadline))
		if err != nil {
			break
		}
		// The envelope: version, op, the frame's length, the frame.
		n := binary.BigEndian.Uint32(msg.Data[2:6])
		f, err := moor.ParseFrame(msg.Data[6 : 6+n])
		if err != nil {
			d.t.Fatal(err)
		}
		if f.Kind != moor.KindPush {
			d.t.Fatalf("frame kind %v", f.Kind)
		}
		if f.Command != pier.Command(16, method) {
			continue
		}
		if err := proto.Unmarshal(f.Payload, into); err != nil {
			d.t.Fatal(err)
		}
		return
	}
	d.t.Fatalf("no push %d", method)
}

func TestSubscriptionsAndPushes(t *testing.T) {
	a := start(t)
	phone := connect(t, a, pier.UserKey(appID, "alice"))
	ctx := backend(t.Context())
	user := metadata.AppendToOutgoingContext(t.Context(), "authorization", "Bearer "+a.token("alice"))

	plans, err := a.subs.ListPlans(user, &paymentv1.ListPlansRequest{})
	if err != nil || len(plans.Plans) != 1 || plans.Plans[0].Id != "pro" || plans.Plans[0].Amount != 1500 ||
		plans.Plans[0].Interval != paymentv1.Interval_INTERVAL_MONTH || plans.Plans[0].Currency != "USD" {
		t.Fatalf("user's plans %v, %v", plans, err)
	}
	if all, err := a.subs.ListPlans(ctx, &paymentv1.ListPlansRequest{}); err != nil || len(all.Plans) != 2 || all.Plans[1].TrialDays != 7 {
		t.Fatalf("plans %v, %v", all, err)
	}

	sub, err := a.subs.CreateSubscription(user, &paymentv1.CreateSubscriptionRequest{PlanId: "pro", IdempotencyKey: "s1"})
	if err != nil || sub.Status != paymentv1.SubscriptionStatus_SUBSCRIPTION_STATUS_INCOMPLETE || sub.ClientSecret == "" || sub.CustomerId != "alice" {
		t.Fatalf("created %v, %v", sub, err)
	}
	var pushed paymentv1.SubscriptionPush
	phone.next(3, &pushed)
	if pushed.Subscription.GetId() != sub.Id || pushed.Subscription.ClientSecret != "" {
		t.Fatalf("pushed %v", &pushed)
	}
	a.hooks.wait(t, "subscription.created")
	_, err = a.subs.CreateSubscription(user, &paymentv1.CreateSubscriptionRequest{PlanId: "team", IdempotencyKey: "s2"})
	wantCode(t, err, codes.PermissionDenied, "")
	_, err = a.subs.CreateSubscription(user, &paymentv1.CreateSubscriptionRequest{PlanId: "pro", IdempotencyKey: "s1", Reference: "x"})
	wantCode(t, err, codes.AlreadyExists, "TILL_IDEMPOTENCY_CONFLICT")

	// Stripe tells of the paid invoice.
	inv, pi := a.fake.LatestInvoice(sub.StripeSubscriptionId)
	a.fake.Pay(pi, stripetest.CardVisa)
	if code := a.stripeEvent("invoice.paid", inv, webhookSecret, time.Now()); code != http.StatusOK {
		t.Fatalf("event: %d", code)
	}
	a.hooks.wait(t, "subscription.updated")
	a.hooks.wait(t, "invoice.paid")
	a.hooks.mu.Lock()
	last := a.hooks.events[len(a.hooks.events)-1]
	a.hooks.mu.Unlock()
	var data event.InvoiceData
	if err := json.Unmarshal(last.Data, &data); err != nil || data.Payment == nil || data.Invoice.AmountPaid != 1500 ||
		data.Subscription.ID != sub.Id || data.Payment.Purpose != "subscription" || data.AppID != appID {
		t.Fatalf("invoice.paid %s, %v", last.Data, err)
	}
	var paid paymentv1.PaymentPush
	phone.next(2, &paid)
	if paid.Payment.GetPurpose() != paymentv1.Purpose_PURPOSE_SUBSCRIPTION || paid.Payment.Reference != sub.Id ||
		paid.Payment.Status != paymentv1.PaymentStatus_PAYMENT_STATUS_SUCCEEDED {
		t.Fatalf("payment pushed %v", &paid)
	}
	got, err := a.subs.GetSubscription(user, &paymentv1.GetSubscriptionRequest{Id: sub.Id})
	if err != nil || got.Status != paymentv1.SubscriptionStatus_SUBSCRIPTION_STATUS_ACTIVE || got.CurrentPeriodEnd == nil {
		t.Fatalf("active %v, %v", got, err)
	}
	invoices, err := a.subs.ListInvoices(user, &paymentv1.ListInvoicesRequest{SubscriptionId: sub.Id})
	if err != nil || len(invoices.Invoices) != 1 || invoices.Invoices[0].Status != paymentv1.InvoiceStatus_INVOICE_STATUS_PAID ||
		invoices.Invoices[0].PaymentId != paid.Payment.Id {
		t.Fatalf("invoices %v, %v", invoices, err)
	}

	// Over HTTP/JSON: cancel at the period's end, resume, change.
	h := http.Header{"Authorization": {"Bearer " + tillKey}}
	var out map[string]any
	if code := a.do(http.MethodPost, "/v1/subscriptions/"+sub.Id+":cancel", h, map[string]any{"at_period_end": true}, &out); code != http.StatusOK || out["cancelAtPeriodEnd"] != true {
		t.Fatalf("cancel: %d %v", code, out)
	}
	if code := a.do(http.MethodPost, "/v1/subscriptions/"+sub.Id+":resume", h, map[string]any{}, &out); code != http.StatusOK || out["cancelAtPeriodEnd"] == true {
		t.Fatalf("resume: %d %v", code, out)
	}
	if code := a.do(http.MethodPost, "/v1/subscriptions/"+sub.Id+":change", h, map[string]any{"plan_id": "team", "idempotency_key": "c1"}, &out); code != http.StatusOK || out["planId"] != "team" {
		t.Fatalf("change: %d %v", code, out)
	}
	if code := a.do(http.MethodGet, "/v1/subscriptions?customer_id=alice", h, nil, &out); code != http.StatusOK {
		t.Fatalf("list: %d %v", code, out)
	}
	if list, _ := out["subscriptions"].([]any); len(list) != 1 {
		t.Fatalf("list %v", out)
	}
	bob := metadata.AppendToOutgoingContext(t.Context(), "authorization", "Bearer "+a.token("bob"))
	_, err = a.subs.GetSubscription(bob, &paymentv1.GetSubscriptionRequest{Id: sub.Id})
	wantCode(t, err, codes.NotFound, "TILL_NOT_FOUND")
	ended, err := a.subs.CancelSubscription(user, &paymentv1.CancelSubscriptionRequest{Id: sub.Id})
	if err != nil || ended.Status != paymentv1.SubscriptionStatus_SUBSCRIPTION_STATUS_CANCELED {
		t.Fatalf("canceled %v, %v", ended, err)
	}
	_, err = a.subs.ResumeSubscription(user, &paymentv1.ResumeSubscriptionRequest{Id: sub.Id})
	wantCode(t, err, codes.FailedPrecondition, "TILL_SUBSCRIPTION_ENDED")

	// Credit pushes the balance, with the entry.
	if _, err := a.credits.GrantCredit(ctx, &paymentv1.GrantCreditRequest{CustomerId: "alice", Currency: "usd", Amount: 700, IdempotencyKey: "g1"}); err != nil {
		t.Fatal(err)
	}
	var balance paymentv1.BalancePush
	phone.next(1, &balance)
	if balance.Balance.GetBalance() != 700 || balance.Entry.GetAmount() != 700 || balance.Balance.Currency != "USD" {
		t.Fatalf("balance pushed %v", &balance)
	}
}
