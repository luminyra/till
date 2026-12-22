package till

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/luminyra/dove"
	natsgo "github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// streamPublisher makes sure that the stream exists before it publishes the
// first message, and tries again on the next publication when it could not. A
// publication that finds no stream, as when it was deleted, makes the next one
// make sure again; other failures, such as a lost connection, do not.
type streamPublisher struct {
	next   dove.Publisher
	ensure func(context.Context) error

	ready atomic.Bool
}

// Publish publishes msgs once the stream exists. ensure runs without a lock:
// publications that find the stream unchecked at once each check it, which is
// harmless.
func (p *streamPublisher) Publish(ctx context.Context, msgs ...dove.Message) error {
	if !p.ready.Load() {
		if err := p.ensure(ctx); err != nil {
			return err
		}
		p.ready.Store(true)
	}
	err := p.next.Publish(ctx, msgs...)
	if errors.Is(err, jetstream.ErrNoStreamResponse) || errors.Is(err, natsgo.ErrNoResponders) {
		p.ready.Store(false)
	}
	return err
}

// System returns "nats", for the telemetry of the relay.
func (p *streamPublisher) System() string { return "nats" }

// ensureStream creates the stream of the events when there is none, over
// every subject under the prefix, kept for MaxAge. An existing stream is
// left as its owner configured it.
func ensureStream(ctx context.Context, js jetstream.JetStream, cfg Events) error {
	_, err := js.Stream(ctx, cfg.Stream)
	if !errors.Is(err, jetstream.ErrStreamNotFound) {
		return err
	}
	_, err = js.CreateStream(ctx, jetstream.StreamConfig{
		Name:        cfg.Stream,
		Description: "till's events: payments, refunds, subscriptions and invoices",
		Subjects:    []string{cfg.SubjectPrefix + ".>"},
		MaxAge:      cfg.MaxAge,
		Storage:     jetstream.FileStorage,
		Duplicates:  2 * time.Minute,
	})
	if errors.Is(err, jetstream.ErrStreamNameAlreadyInUse) {
		return nil
	}
	return err
}
