package till

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/luminyra/dove"
	"github.com/nats-io/nats.go/jetstream"
)

// streamPublisher makes sure that the stream exists before it publishes the
// first message, and tries again on the next publication when it could not.
type streamPublisher struct {
	next   dove.Publisher
	ensure func(context.Context) error

	mu    sync.Mutex
	ready bool
}

func (p *streamPublisher) Publish(ctx context.Context, msgs ...dove.Message) error {
	p.mu.Lock()
	if !p.ready {
		if err := p.ensure(ctx); err != nil {
			p.mu.Unlock()
			return err
		}
		p.ready = true
	}
	p.mu.Unlock()
	return p.next.Publish(ctx, msgs...)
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
