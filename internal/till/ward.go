package till

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/luminyra/dove"
	dovenats "github.com/luminyra/dove/nats"
	"github.com/luminyra/till/internal/service"
	"github.com/luminyra/ward/event"
	ward "github.com/luminyra/ward/sdk"
	"github.com/nats-io/nats.go/jetstream"
)

// closer closes a customer whom ward deleted, as *service.Service does.
type closer interface {
	CustomerDeleted(ctx context.Context, app, customer string, at time.Time) error
}

// deletions act on the users and machines that ward deleted, which are till's
// customers by the same IDs. One that is gone never comes back, so neither a
// repeated event nor the order matters. ward sends one for each app.
func deletions(c closer) ward.Events {
	return ward.Events{
		User: func(ctx context.Context, m event.Message[event.UserData]) error {
			if m.Type != event.UserDeleted {
				return nil
			}
			return c.CustomerDeleted(ctx, m.Data.AppID, m.Data.UserID, m.Timestamp)
		},
		Machine: func(ctx context.Context, m event.Message[event.MachineData]) error {
			if m.Type != event.MachineDeleted {
				return nil
			}
			return c.CustomerDeleted(ctx, m.Data.AppID, m.Data.UserID, m.Timestamp)
		},
	}
}

// wardConsumer consumes ward's events of deletions through one durable that
// all replicas share. NATS, or ward's stream, may come later: till serves on
// without them, and subscribes once they are there. An event is never given
// up while the database is away.
func wardConsumer(cfg WardEvents, c closer, logger *slog.Logger) (*dove.Consumer, func(context.Context) error, error) {
	nc, err := dovenats.Connect(cfg.NATS, dovenats.ConnectOptions{Name: "till-ward", Logger: logger, Retry: true})
	if err != nil {
		return nil, nil, fmt.Errorf("ward.events: nats: %w", err)
	}
	js, err := jetstream.New(nc)
	if err == nil {
		var consumer *dove.Consumer
		consumer, err = dovenats.NewConsumer(dovenats.Config{JS: js, Stream: cfg.Stream},
			dovenats.Subscription{Topic: event.Filter(cfg.SubjectPrefix, "", "*.deleted"), Group: cfg.Group},
			deletions(c).Dove(), dove.ConsumerConfig{Concurrency: 2, Logger: logger.With(slog.String("source", "ward events"))})
		if err == nil {
			return consumer, func(context.Context) error { nc.Close(); return nil }, nil
		}
	}
	nc.Close()
	return nil, nil, fmt.Errorf("ward.events: %w", err)
}

// closures lists the deleted customers whom something may still charge.
func closures(svc *service.Service) http.Handler {
	type closure struct {
		App         string    `json:"app"`
		Customer    string    `json:"customer"`
		DeleteTime  time.Time `json:"deleteTime"`
		CloseTime   time.Time `json:"closeTime"`
		Attempts    int       `json:"attempts"`
		NextAttempt time.Time `json:"nextAttemptTime"`
		LastError   string    `json:"lastError,omitempty"`
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		list, err := svc.Closures(r.Context(), 100)
		if err != nil {
			http.Error(w, "closures unavailable", http.StatusInternalServerError)
			return
		}
		out := make([]closure, len(list))
		for i, c := range list {
			out[i] = closure{c.App, c.Customer, c.DeletedAt.UTC(), c.ClosedAt.UTC(), c.Attempts, c.NextAttemptAt.UTC(), c.LastError}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"closures": out})
	})
}
