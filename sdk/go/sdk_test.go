package till_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/luminyra/disc"
	"github.com/luminyra/dove"
	"github.com/luminyra/hail"
	"github.com/luminyra/resil"
	paymentv1 "github.com/luminyra/till/api/gen/go/till/payment/v1"
	"github.com/luminyra/till/event"
	till "github.com/luminyra/till/sdk/go"
	"github.com/luminyra/trans/rpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

const key = "till_sk_0123456789abcdefghijklmnopqrstuv"

type server struct {
	paymentv1.UnimplementedPaymentServiceServer
	paymentv1.UnimplementedCreditServiceServer
	paymentv1.UnimplementedSubscriptionServiceServer
}

func (server) GetSubscription(ctx context.Context, r *paymentv1.GetSubscriptionRequest) (*paymentv1.Subscription, error) {
	return &paymentv1.Subscription{Id: r.GetId(), Reference: authorization(ctx)}, nil
}

func authorization(ctx context.Context) string {
	md, _ := metadata.FromIncomingContext(ctx)
	return strings.Join(md.Get("authorization"), ",")
}

func (server) GetPayment(ctx context.Context, r *paymentv1.GetPaymentRequest) (*paymentv1.Payment, error) {
	return &paymentv1.Payment{Id: r.GetId(), Description: authorization(ctx)}, nil
}

func (server) GetBalance(ctx context.Context, r *paymentv1.GetBalanceRequest) (*paymentv1.Balance, error) {
	return &paymentv1.Balance{CustomerId: authorization(ctx), Balance: 7}, nil
}

func TestClient(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := grpc.NewServer()
	paymentv1.RegisterPaymentServiceServer(s, server{})
	paymentv1.RegisterCreditServiceServer(s, server{})
	paymentv1.RegisterSubscriptionServiceServer(s, server{})
	paymentv1.RegisterAppStoreServiceServer(s, paymentv1.UnimplementedAppStoreServiceServer{})
	go func() { _ = s.Serve(lis) }()
	defer s.Stop()
	for _, bad := range []till.ClientConfig{{Key: key}, {Address: "x:1", Key: "sk_live"}} {
		if _, err := till.Dial(bad); err == nil {
			t.Errorf("Dial(%+v): want an error", bad)
		}
	}
	if c, err := till.Dial(till.ClientConfig{Address: "localhost:1", Key: key}); err != nil {
		t.Fatal(err)
	} else {
		_ = c.Close()
	}
	c, err := till.Dial(till.ClientConfig{Address: lis.Addr().String(), Key: key, Insecure: true})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	p, err := c.Payments.GetPayment(t.Context(), &paymentv1.GetPaymentRequest{Id: "pay_1"})
	if err != nil || p.Description != "Bearer "+key {
		t.Fatalf("backend call %v, %v", p, err)
	}
	b, err := c.Credits.GetBalance(till.AsUser(t.Context(), "token"), &paymentv1.GetBalanceRequest{})
	if err != nil || b.CustomerId != "Bearer token" {
		t.Fatalf("user call %v, %v", b, err)
	}
	sub, err := c.Subscriptions.GetSubscription(t.Context(), &paymentv1.GetSubscriptionRequest{Id: "sub_1"})
	if err != nil || sub.Id != "sub_1" || sub.Reference != "Bearer "+key {
		t.Fatalf("subscription call %v, %v", sub, err)
	}
	if _, err := c.AppStore.GetAppStoreAccount(t.Context(), &paymentv1.GetAppStoreAccountRequest{}); status.Code(err) != codes.Unimplemented {
		t.Fatalf("App Store call: %v", err)
	}
	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	stream := till.New(conn, key)
	defer stream.Close()
	if _, err := stream.Payments.GetPayment(t.Context(), &paymentv1.GetPaymentRequest{}); err != nil {
		t.Fatal(err)
	}
}

func message(t event.Type, data any) []byte {
	b, _ := json.Marshal(map[string]any{"type": t, "timestamp": time.Now(), "data": data})
	return b
}

type recorder struct{ got []string }

func (r *recorder) events() till.Events {
	return till.Events{
		PaymentSucceeded: func(_ context.Context, m event.Message[event.PaymentData]) error {
			r.got = append(r.got, "succeeded:"+m.ID+":"+m.Data.Payment.ID)
			return nil
		},
		PaymentFailed: func(_ context.Context, m event.Message[event.PaymentData]) error {
			r.got = append(r.got, "failed")
			return nil
		},
		PaymentCanceled: func(_ context.Context, m event.Message[event.PaymentData]) error {
			return errors.New("busy")
		},
		PaymentDisputed: func(_ context.Context, m event.Message[event.PaymentData]) error {
			r.got = append(r.got, "disputed")
			return nil
		},
		Refund: func(_ context.Context, m event.Message[event.RefundData]) error {
			r.got = append(r.got, "refund:"+m.Data.Refund.ID)
			return nil
		},
		SubscriptionCreated: func(_ context.Context, m event.Message[event.SubscriptionData]) error {
			r.got = append(r.got, "created:"+m.Data.Subscription.ID)
			return nil
		},
		SubscriptionUpdated: func(_ context.Context, m event.Message[event.SubscriptionData]) error {
			r.got = append(r.got, "updated:"+m.Data.Subscription.Status)
			return nil
		},
		SubscriptionCanceled: func(_ context.Context, m event.Message[event.SubscriptionData]) error {
			r.got = append(r.got, "canceled")
			return nil
		},
		SubscriptionTrialEnding: func(_ context.Context, m event.Message[event.SubscriptionData]) error {
			r.got = append(r.got, "trial:"+m.Data.Subscription.ID)
			return nil
		},
		SubscriptionCancellationNeeded: func(_ context.Context, m event.Message[event.SubscriptionData]) error {
			r.got = append(r.got, "ask:"+m.Data.Subscription.ID)
			return nil
		},
		InvoicePaid: func(_ context.Context, m event.Message[event.InvoiceData]) error {
			r.got = append(r.got, "paid:"+m.Data.Invoice.ID+":"+m.Data.Payment.ID)
			return nil
		},
		InvoicePaymentFailed: func(_ context.Context, m event.Message[event.InvoiceData]) error {
			r.got = append(r.got, "unpaid:"+m.Data.Subscription.ID)
			return nil
		},
	}
}

func TestEvents(t *testing.T) {
	var r recorder
	e := r.events()
	ctx := t.Context()
	pay := event.PaymentData{AppID: "shop", Payment: event.Payment{ID: "pay_1"}}
	for _, typ := range []event.Type{event.PaymentSucceeded, event.PaymentFailed, event.PaymentDisputed, "payment.unknown"} {
		if err := e.Handle(ctx, "d1", message(typ, pay)); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.Handle(ctx, "", message(event.RefundSucceeded, event.RefundData{AppID: "shop", Refund: event.Refund{ID: "re_1"}})); err != nil {
		t.Fatal(err)
	}
	if err := e.Handle(ctx, "d2", message(event.PaymentCanceled, pay)); err == nil {
		t.Fatal("a failing handler: want its error")
	}
	if err := e.Handle(ctx, "d", []byte("{")); err == nil {
		t.Fatal("bad body: want an error")
	}
	if err := e.Handle(ctx, "d", []byte(`{"type":"payment.succeeded","data":[]}`)); err == nil {
		t.Fatal("bad data: want an error")
	}
	if err := (till.Events{}).Handle(ctx, "d", message(event.PaymentSucceeded, pay)); err != nil {
		t.Fatal(err)
	}
	sub := event.Subscription{ID: "sub_1", Status: "active"}
	for _, m := range []struct {
		t    event.Type
		data any
	}{
		{event.SubscriptionCreated, event.SubscriptionData{AppID: "shop", Subscription: sub}},
		{event.SubscriptionUpdated, event.SubscriptionData{AppID: "shop", Subscription: sub}},
		{event.SubscriptionCanceled, event.SubscriptionData{AppID: "shop", Subscription: sub}},
		{event.SubscriptionTrialEnding, event.SubscriptionData{AppID: "shop", Subscription: sub}},
		{event.SubscriptionCancellationNeeded, event.SubscriptionData{AppID: "shop", Subscription: sub}},
		{event.InvoicePaid, event.InvoiceData{AppID: "shop", Invoice: event.Invoice{ID: "inv_1"}, Subscription: sub, Payment: &event.Payment{ID: "pay_2"}}},
		{event.InvoicePaymentFailed, event.InvoiceData{AppID: "shop", Invoice: event.Invoice{ID: "inv_2"}, Subscription: sub}},
	} {
		if err := e.Handle(ctx, "d3", message(m.t, m.data)); err != nil {
			t.Fatal(err)
		}
	}
	want := "succeeded:d1:pay_1 failed disputed refund:re_1 created:sub_1 updated:active canceled trial:sub_1 ask:sub_1 paid:inv_1:pay_2 unpaid:sub_1"
	if got := strings.Join(r.got, " "); got != want {
		t.Fatalf("got %s; want %s", got, want)
	}
	h := e.Dove()
	if err := h(ctx, dove.Message{ID: "m1", Payload: message(event.PaymentSucceeded, pay)}); err != nil {
		t.Fatal(err)
	}
	// A body that is not an event is never delivered again; a function's
	// error is.
	for _, body := range []string{`nope`, `{"type":5}`, `{"type":"payment.succeeded","data":[]}`, `{"type":"payment.succeeded","data":{"appId":"shop","payment":{"id":1}}}`} {
		if err := h(ctx, dove.Message{Payload: []byte(body)}); !resil.IsStop(err) {
			t.Fatalf("%s: %v is not permanent", body, err)
		}
	}
	if err := h(ctx, dove.Message{ID: "m2", Payload: message(event.PaymentCanceled, pay)}); err == nil || resil.IsStop(err) {
		t.Fatalf("a failing handler: %v", err)
	}
	if r.got[len(r.got)-1] != "succeeded:m1:pay_1" {
		t.Fatalf("dove %v", r.got)
	}
	if till.Subjects("", "") != "till.events.>" || till.Subjects("x", "") != "x.>" || till.Subjects("", "shop") != "till.events.shop.>" || till.Subjects("p", "a") != "p.a.>" {
		t.Fatal("subjects")
	}
}

func TestConsumer(t *testing.T) {
	broker := dove.NewMemory()
	topic := event.Subject("", "shop", event.PaymentSucceeded)
	src, err := broker.Subscribe(topic, "shop")
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan event.Message[event.PaymentData], 1)
	consumer := till.NewConsumer(src, till.Events{PaymentSucceeded: func(_ context.Context, m event.Message[event.PaymentData]) error {
		got <- m
		return nil
	}}, dove.ConsumerConfig{Logger: slog.New(slog.DiscardHandler)})
	if err := consumer.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = consumer.Close() })
	body := message(event.PaymentSucceeded, event.PaymentData{AppID: "shop", UserID: "ada", Payment: event.Payment{ID: "pay_9", Amount: 500}})
	if err := broker.Publish(t.Context(), dove.Message{ID: "evt_9", Topic: topic, Key: "pay_9", Payload: body}); err != nil {
		t.Fatal(err)
	}
	select {
	case m := <-got:
		if m.ID != "evt_9" || m.Data.Payment.Amount != 500 || m.Data.AppID != "shop" || m.Data.UserID != "ada" {
			t.Fatalf("message %+v", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no event")
	}
}

func TestWebhook(t *testing.T) {
	if _, err := (till.Webhook{}).Handler(); err == nil {
		t.Fatal("no secrets: want an error")
	}
	if _, err := (till.Webhook{Secrets: []string{"nope"}}).Handler(); err == nil {
		t.Fatal("bad secret: want an error")
	}
	secret, other := hail.NewSecret(), hail.NewSecret()
	var r recorder
	h, err := till.Webhook{Events: r.events(), Secrets: []string{other.Encode(), secret.Encode()}}.Handler()
	if err != nil {
		t.Fatal(err)
	}
	post := func(method string, body []byte, sign hail.Secret) int {
		req := httptest.NewRequest(method, "/hooks/till", bytes.NewReader(body))
		if sign != nil {
			hail.SetHeaders(req.Header, "wh_1", time.Now(), body, sign)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}
	pay := event.PaymentData{AppID: "shop", Payment: event.Payment{ID: "pay_1"}}
	if code := post(http.MethodPost, message(event.PaymentSucceeded, pay), secret); code != http.StatusNoContent {
		t.Fatalf("signed: %d", code)
	}
	if r.got[0] != "succeeded:wh_1:pay_1" {
		t.Fatalf("got %v", r.got)
	}
	if code := post(http.MethodPost, message(event.PaymentSucceeded, pay), hail.NewSecret()); code != http.StatusUnauthorized {
		t.Fatalf("other secret: %d", code)
	}
	if code := post(http.MethodPost, message(event.PaymentCanceled, pay), secret); code != http.StatusInternalServerError {
		t.Fatalf("failing handler: %d", code)
	}
	// No retry helps an event that does not decode, so till must not send it
	// again.
	for _, body := range []string{`nope`, `{"type":"payment.succeeded","data":[]}`} {
		if code := post(http.MethodPost, []byte(body), secret); code != http.StatusNoContent {
			t.Errorf("malformed %s: %d", body, code)
		}
	}
	if code := post(http.MethodGet, nil, nil); code != http.StatusMethodNotAllowed {
		t.Fatalf("GET: %d", code)
	}
	if code := post(http.MethodPost, bytes.Repeat([]byte("x"), 2<<20), secret); code != http.StatusRequestEntityTooLarge {
		t.Fatalf("large: %d", code)
	}
}

// Connect reaches till through a disc:/// target.
func TestConnect(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := grpc.NewServer()
	paymentv1.RegisterPaymentServiceServer(s, server{})
	go func() { _ = s.Serve(lis) }()
	defer s.Stop()
	c, err := till.Connect(till.ClientConfig{Address: "disc:///till", Key: key, Insecure: true}, rpc.ClientOptions{
		Discoverer: disc.NewStatic(disc.Instance{Service: "till", Addr: lis.Addr().String()}),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if p, err := c.Payments.GetPayment(t.Context(), &paymentv1.GetPaymentRequest{Id: "pay_1"}); err != nil || p.Description != "Bearer "+key {
		t.Fatalf("backend call %v, %v", p, err)
	}
	if _, err := till.Connect(till.ClientConfig{Address: "disc:///till", Key: key}, rpc.ClientOptions{}); err == nil {
		t.Error("a disc:/// target without a discoverer")
	}
}
