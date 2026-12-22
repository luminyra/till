package till

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/luminyra/dove"
	dovenats "github.com/luminyra/dove/nats"
	"github.com/nats-io/nats-server/v2/server"
	natsgo "github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// A stream deleted while till runs is made again by the publication after
// the one that finds it gone. TILL_TEST_NATS_URL names a NATS server to use instead of an
// embedded one.
func TestEventsOutliveTheStream(t *testing.T) {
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
	p := dovenats.NewStreamPublisher(js, eventStream(cfg))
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
	if info := stream.CachedInfo(); info.State.Msgs != 1 || info.Config.MaxAge != cfg.MaxAge || info.Config.Duplicates != 2*time.Minute {
		t.Errorf("the new stream has %d messages, want 1: %+v", info.State.Msgs, info.Config)
	}
}
