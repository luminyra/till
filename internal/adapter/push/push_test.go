package push_test

import (
	"context"
	"errors"
	"github.com/luminyra/writ"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/luminyra/moor"
	paymentv1 "github.com/luminyra/till/api/gen/go/till/payment/v1"
	"github.com/luminyra/till/internal/adapter/push"
	"github.com/luminyra/till/internal/application/payments"
	"github.com/luminyra/till/internal/domain"
	"go.opentelemetry.io/otel/metric/noop"
	"google.golang.org/protobuf/proto"
)

type sent struct {
	frame  moor.Frame
	target moor.Target
}

type router struct {
	mu   sync.Mutex
	got  []sent
	fail error
}

func (r *router) Deliver(_ context.Context, f moor.Frame, targets ...moor.Target) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fail != nil {
		return r.fail
	}
	r.got = append(r.got, sent{f, targets[0]})
	return nil
}

func (r *router) sent() []sent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.got
}

func start(t *testing.T, cfg push.Config) *push.Pusher {
	t.Helper()
	cfg.Logger = slog.New(slog.DiscardHandler)
	cfg.Meter = noop.NewMeterProvider().Meter("test")
	p, err := push.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	return p
}

func stop(t *testing.T, p *push.Pusher) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := p.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if err := p.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestPushes(t *testing.T) {
	r := &router{}
	credit := func(_ context.Context, app, customer, currency, transfer string) (payments.Balance, *payments.Entry, error) {
		if customer == "broke" {
			return payments.Balance{}, nil, errors.New("no ledger")
		}
		return payments.Balance{Customer: customer, Currency: currency, Balance: 700, Available: 700},
			&payments.Entry{Seq: 3, Kind: "grant", Amount: 700, Balance: 700, Reference: transfer}, nil
	}
	p := start(t, push.Config{Router: func(context.Context) (push.Router, error) { return r, nil }, Credit: credit})
	p.Balance("shop", "alice", "USD", "grant:shop:g1")
	p.Payment(domain.Payment{Root: writ.NewRoot("pay_1"), App: "shop", Customer: "alice", Purpose: domain.Order, Status: domain.RequiresPayment,
		Amount: 100, Currency: "USD", ClientSecret: "pi_secret",
		OrderString: "app_id=1&sign=2", WeChatApp: &domain.WeChatAppParams{Sign: "s"}, JSAPI: &domain.JSAPIParams{PaySign: "p"}})
	p.Subscription(domain.Subscription{Root: writ.NewRoot("sub_1"), App: "shop", Customer: "a:b", Plan: "pro", Status: domain.SubIncomplete,
		ClientSecret: "pi_secret"})
	p.Balance("shop", "broke", "USD", "")
	stop(t, p)

	got := r.sent()
	if len(got) != 3 {
		t.Fatalf("sent %d", len(got))
	}
	for i, method := range []uint32{16<<16 | 1, 16<<16 | 2, 16<<16 | 3} {
		if got[i].frame.Kind != moor.KindPush || got[i].frame.Command != method {
			t.Fatalf("frame %d: %+v", i, got[i].frame)
		}
	}
	if got[0].target.User != "shop:alice" || got[2].target.User != "shop:a:b" {
		t.Fatalf("targets %+v %+v", got[0].target, got[2].target)
	}
	var b paymentv1.BalancePush
	if err := proto.Unmarshal(got[0].frame.Payload, &b); err != nil || b.Balance.GetBalance() != 700 || b.Entry.GetAmount() != 700 {
		t.Fatalf("balance %v, %v", &b, err)
	}
	var pay paymentv1.PaymentPush
	if err := proto.Unmarshal(got[1].frame.Payload, &pay); err != nil || pay.Payment.GetId() != "pay_1" || pay.Payment.ClientSecret != "" ||
		pay.Payment.OrderString != "" || pay.Payment.WechatApp != nil || pay.Payment.Jsapi != nil {
		t.Fatalf("payment %v, %v", &pay, err)
	}
	var sub paymentv1.SubscriptionPush
	if err := proto.Unmarshal(got[2].frame.Payload, &sub); err != nil || sub.Subscription.GetId() != "sub_1" || sub.Subscription.ClientSecret != "" {
		t.Fatalf("subscription %v, %v", &sub, err)
	}
	if p.Command(push.MethodSubscription) != 16<<16|3 {
		t.Fatal("command")
	}
}

func TestPushFailures(t *testing.T) {
	if _, err := push.New(push.Config{}); err == nil {
		t.Fatal("no router accepted")
	}
	// A router that cannot be made is not asked for again at once; a
	// delivery that fails drops the push.
	calls := 0
	p := start(t, push.Config{Service: 9, Queue: 1, Router: func(context.Context) (push.Router, error) {
		calls++
		return nil, errors.New("no NATS")
	}})
	p.Payment(domain.Payment{Root: writ.NewRoot("pay_1"), App: "shop", Customer: "alice"})
	p.Payment(domain.Payment{Root: writ.NewRoot("pay_2"), App: "shop", Customer: "alice"})
	p.Payment(domain.Payment{Root: writ.NewRoot("pay_3"), App: "shop", Customer: "alice"})
	p.Balance("shop", "alice", "USD", "")
	stop(t, p)
	if calls != 1 {
		t.Fatalf("router made %d times", calls)
	}
	r := &router{fail: errors.New("down")}
	q := start(t, push.Config{Router: func(context.Context) (push.Router, error) { return r, nil }})
	q.Subscription(domain.Subscription{Root: writ.NewRoot("sub_1"), App: "shop", Customer: "alice"})
	stop(t, q)
	// Shutting down one never started returns at once.
	idle, _ := push.New(push.Config{Router: func(context.Context) (push.Router, error) { return r, nil }})
	if err := idle.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
}
