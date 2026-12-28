//go:build integration

package till_test

import (
	"math/rand/v2"
	"net"
	"net/http"
	"strconv"
	"testing"
	"time"

	paymentv1 "github.com/luminyra/till/api/gen/go/till/payment/v1"
	"github.com/luminyra/till/internal/adapter/stripe/stripetest"
	"github.com/nats-io/nats-server/v2/server"
	natsgo "github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// natsServer is a NATS server with JetStream, on an address and with a store
// that stay the same when it is stopped and started again.
type natsServer struct {
	port int
	dir  string
	s    *server.Server
}

// newNATS returns a server for the test that has not started. Its port is
// below those that systems give to clients and to listeners on port 0: while
// nothing listens on it, one of those might take it.
func newNATS(t testing.TB) *natsServer {
	t.Helper()
	for range 100 {
		port := 20000 + rand.IntN(10000)
		l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err != nil {
			continue
		}
		if err := l.Close(); err != nil {
			t.Fatal(err)
		}
		n := &natsServer{port: port, dir: t.TempDir()}
		t.Cleanup(n.stop)
		return n
	}
	t.Fatal("no free port")
	return nil
}

func (n *natsServer) url() string { return "nats://127.0.0.1:" + strconv.Itoa(n.port) }

func (n *natsServer) start(t testing.TB) {
	t.Helper()
	s, err := server.NewServer(&server.Options{Host: "127.0.0.1", Port: n.port, JetStream: true, StoreDir: n.dir, NoLog: true, NoSigs: true})
	if err != nil {
		t.Fatal(err)
	}
	go s.Start()
	if !s.ReadyForConnections(10 * time.Second) {
		t.Fatal("NATS did not start")
	}
	n.s = s
}

func (n *natsServer) stop() {
	if n.s != nil {
		n.s.Shutdown()
		n.s.WaitForShutdown()
		n.s = nil
	}
}

// till starts while NATS is down and takes payments. Their events wait in the
// outbox, and reach the stream once NATS is there.
func TestStartsWithoutNATS(t *testing.T) {
	nats := newNATS(t)
	a := start(t, map[string]string{
		"TILL_EVENTS_NATS_URL": nats.url(), "TILL_PUSH_NATS_URL": nats.url(), "TILL_WARD_EVENTS_NATS_URL": nats.url(),
	})
	pay := func(key string) {
		t.Helper()
		p, err := a.payments.CreatePayment(backend(t.Context()), &paymentv1.CreatePaymentRequest{CustomerId: "alice", Purpose: paymentv1.Purpose_PURPOSE_ORDER,
			Amount: 4200, Currency: "usd", IdempotencyKey: key})
		if err != nil {
			t.Fatal(err)
		}
		a.fake.Pay(p.StripePaymentIntentId, stripetest.CardVisa)
		if code := a.stripeEvent("payment_intent.succeeded", p.StripePaymentIntentId, webhookSecret, time.Now()); code != http.StatusOK {
			t.Fatalf("event: %d", code)
		}
		a.hooks.wait(t, "payment.succeeded")
	}
	ready := func() {
		t.Helper()
		resp, err := http.DefaultClient.Do(must(http.NewRequestWithContext(t.Context(), http.MethodGet, a.internal+"/readyz", nil)))
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("not ready: %d", resp.StatusCode)
		}
	}
	published := func(want uint64) {
		t.Helper()
		nc, err := natsgo.Connect(nats.url())
		if err != nil {
			t.Fatal(err)
		}
		defer nc.Close()
		js := must(jetstream.New(nc))
		var got uint64
		for deadline := time.Now().Add(45 * time.Second); got < want; time.Sleep(50 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%d events, want %d", got, want)
			}
			stream, err := js.Stream(t.Context(), "TILL_EVENTS")
			if err != nil {
				continue
			}
			info, err := stream.Info(t.Context(), jetstream.WithSubjectFilter("till.events.shop.payment.succeeded"))
			if err == nil {
				got = info.State.Subjects["till.events.shop.payment.succeeded"]
			}
		}
		if got != want {
			t.Fatalf("%d events, want %d", got, want)
		}
	}
	ready()
	pay("order-1")

	nats.start(t)
	published(1)

	nats.stop()
	ready()
	pay("order-2")
	nats.start(t)
	published(2)
}
