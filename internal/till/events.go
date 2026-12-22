package till

import (
	"time"

	"github.com/nats-io/nats.go/jetstream"
)

// eventStream is the stream of the events, over every subject under the
// prefix, kept for MaxAge. It describes the one that till creates: an
// existing stream is left as its owner configured it.
func eventStream(cfg Events) jetstream.StreamConfig {
	return jetstream.StreamConfig{
		Name:        cfg.Stream,
		Description: "till's events: payments, refunds, subscriptions and invoices",
		Subjects:    []string{cfg.SubjectPrefix + ".>"},
		MaxAge:      cfg.MaxAge,
		Storage:     jetstream.FileStorage,
		Duplicates:  2 * time.Minute,
	}
}
