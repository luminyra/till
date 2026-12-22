package till

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/luminyra/dove"
	dovenats "github.com/luminyra/dove/nats"
	"github.com/nats-io/nats-server/v2/server"
	natsgo "github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

type countingPublisher struct {
	n   int
	err error
}

func (p *countingPublisher) Publish(_ context.Context, msgs ...dove.Message) error {
	if p.err == nil {
		p.n += len(msgs)
	}
	return p.err
}

// The stream is ensured before the first publication, again after a
// failure, and after that only once a publication finds no stream.
func TestStreamPublisher(t *testing.T) {
	next := &countingPublisher{}
	ensured, fail := 0, errors.New("no NATS")
	p := &streamPublisher{next: next, ensure: func(context.Context) error {
		ensured++
		if ensured == 1 {
			return fail
		}
		return nil
	}}
	if err := p.Publish(t.Context(), dove.Message{Topic: "a"}); !errors.Is(err, fail) || next.n != 0 {
		t.Fatalf("first: %v, %d published", err, next.n)
	}
	for range 2 {
		if err := p.Publish(t.Context(), dove.Message{Topic: "a"}); err != nil {
			t.Fatal(err)
		}
	}
	if ensured != 2 || next.n != 2 || p.System() != "nats" {
		t.Fatalf("ensured %d times, published %d", ensured, next.n)
	}
	for _, c := range []struct {
		err     error
		ensures int
	}{
		{context.DeadlineExceeded, 0}, {natsgo.ErrConnectionClosed, 0}, {natsgo.ErrTimeout, 0},
		{jetstream.ErrNoStreamResponse, 1}, {natsgo.ErrNoResponders, 1},
	} {
		before := ensured
		next.err = fmt.Errorf("publish: %w", c.err)
		if err := p.Publish(t.Context(), dove.Message{Topic: "a"}); !errors.Is(err, c.err) {
			t.Fatalf("got %v, want %v", err, c.err)
		}
		next.err = nil
		if err := p.Publish(t.Context(), dove.Message{Topic: "a"}); err != nil || ensured != before+c.ensures {
			t.Errorf("after %v: ensured %d times, want %d: %v", c.err, ensured-before, c.ensures, err)
		}
	}
}

// A stream deleted while till runs is made again by the publication after
// the one that finds it gone. TILL_TEST_NATS_URL names a NATS server to use instead of an
// embedded one.
func TestStreamPublisherOutlivesTheStream(t *testing.T) {
	url := os.Getenv("TILL_TEST_NATS_URL")
	if url == "" {
		s, err := server.NewServer(&server.Options{Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: t.TempDir(), NoLog: true, NoSigs: true})
		if err != nil {
			t.Fatal(err)
		}
		go s.Start()
		if !s.ReadyForConnections(10 * time.Second) {
			t.Fatal("NATS did not start")
		}
		t.Cleanup(func() { s.Shutdown(); s.WaitForShutdown() })
		url = s.ClientURL()
	}
	nc, err := natsgo.Connect(url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(nc.Close)
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatal(err)
	}
	cfg := Events{Stream: "till_TEST_DELETED", SubjectPrefix: "till-test-deleted", MaxAge: time.Hour}
	t.Cleanup(func() { _ = js.DeleteStream(context.Background(), cfg.Stream) })
	p := &streamPublisher{next: dovenats.NewPublisher(js), ensure: func(ctx context.Context) error {
		return ensureStream(ctx, js, cfg)
	}}
	m := dove.Message{ID: "e1", Topic: cfg.SubjectPrefix + ".a", Payload: []byte("{}")}
	if err := p.Publish(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	if err := js.DeleteStream(t.Context(), cfg.Stream); err != nil {
		t.Fatal(err)
	}
	if err := p.Publish(t.Context(), m); !errors.Is(err, jetstream.ErrNoStreamResponse) {
		t.Fatalf("without a stream: %v", err)
	}
	if err := p.Publish(t.Context(), m); err != nil {
		t.Fatalf("the stream did not come back: %v", err)
	}
	stream, err := js.Stream(t.Context(), cfg.Stream)
	if err != nil {
		t.Fatal(err)
	}
	if n := stream.CachedInfo().State.Msgs; n != 1 {
		t.Errorf("%d messages in the new stream, want 1", n)
	}
}
