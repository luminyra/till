package till

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"slices"
	"time"

	"github.com/luminyra/dove"
	dovenats "github.com/luminyra/dove/nats"
	"github.com/luminyra/till/internal/application/payments"
	"github.com/luminyra/till/internal/application/settings"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/trans"
	"github.com/luminyra/ward/event"
	ward "github.com/luminyra/ward/sdk/go"
	"github.com/luminyra/ward/sdk/go/apps"
	"github.com/nats-io/nats.go/jetstream"
)

// closer closes a customer whom ward deleted, as *payments.Service does.
type closer interface {
	CustomerDeleted(ctx context.Context, app, customer string, at time.Time) error
}

// appGone handles ward's event of a deleted app.
type appGone func(ctx context.Context, m event.Message[event.AppData]) error

// othersHear is how long after an app was turned off no replica sells anything
// for it any more: each asks for new settings every second.
const othersHear = 3 * time.Second

// newAppGone retires an app that ward deleted, once ward says itself that it is
// gone.
func newAppGone(set *settings.Service, svc *payments.Service, logger *slog.Logger) appGone {
	directory, _ := set.Ward.(*apps.Directory)
	return func(ctx context.Context, m event.Message[event.AppData]) error {
		return directory.WhenDeleted(func(ctx context.Context, app string) error { return retireApp(ctx, set, svc, app, m.Timestamp) }, logger)(ctx, m)
	}
}

// retireApp has nothing sold or charged any more for an app that ward deleted at
// at. The app is turned off and its customers are closed, twice: the second time
// finds whom another replica took on before it heard. An app that was never used is
// deleted; what was paid for any other is kept, as is the app, by whose plans its
// subscriptions are ended.
func retireApp(ctx context.Context, set *settings.Service, svc *payments.Service, app string, at time.Time) error {
	by := settings.Operator{Name: "ward"}
	since, found, err := set.RetireApp(ctx, by, app)
	if err != nil || !found {
		return err
	}
	if err := svc.AppDeleted(ctx, app, at); err != nil {
		return err
	}
	if wait := time.Until(since.Add(othersHear)); wait > 0 {
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return ctx.Err()
		}
		if err := svc.AppDeleted(ctx, app, at); err != nil {
			return err
		}
	}
	err = set.DeleteApp(ctx, by, app)
	if errors.Is(err, domain.ErrInUse) || errors.Is(err, domain.ErrNotFound) {
		return nil
	}
	return err
}

// newSweep retires the apps that ward deleted without till hearing of it, or
// returns nil when till has no address of ward to ask.
func newSweep(set *setup, svc *payments.Service, console string, now func() time.Time, logger *slog.Logger) *apps.Sweep {
	directory, _ := set.settings.Ward.(*apps.Directory)
	if directory == nil {
		return nil
	}
	return &apps.Sweep{
		Directory: directory, Witness: console, Logger: logger, Apps: set.unretired,
		Remove: func(ctx context.Context, app string) error { return retireApp(ctx, set.settings, svc, app, now()) },
	}
}

// unretired returns the apps but for those with which retireApp has nothing more to
// do. These stay for good, for what was paid.
func (s *setup) unretired(ctx context.Context) ([]string, error) {
	all, err := s.settings.Everything(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, a := range all.Apps {
		if !a.Enabled && !slices.ContainsFunc(all.Keys, func(k settings.Key) bool { return k.App == a.ID }) {
			used, err := s.store.AppUsed(ctx, a.ID)
			if err != nil {
				return nil, err
			}
			open, err := s.store.OpenCustomers(ctx, a.ID)
			if err != nil {
				return nil, err
			}
			if used && len(open) == 0 {
				continue
			}
		}
		out = append(out, a.ID)
	}
	return out, nil
}

// deletions act on the users and machines that ward deleted, which are till's
// customers by the same IDs, and on the apps. One that is gone never comes back,
// so neither a repeated event nor the order matters. ward sends one of a user for
// each app.
func deletions(c closer, gone appGone) ward.Events {
	return ward.Events{
		App: gone,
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
func wardConsumer(cfg WardEvents, c closer, gone appGone, logger *slog.Logger) (*dove.Consumer, func(context.Context) error, error) {
	nc, err := dovenats.Connect(cfg.NATS, dovenats.ConnectOptions{Name: "till-ward", Logger: logger, Retry: true})
	if err != nil {
		return nil, nil, fmt.Errorf("ward.events: nats: %w", err)
	}
	js, err := jetstream.New(nc)
	if err == nil {
		var consumer *dove.Consumer
		consumer, err = dovenats.NewConsumer(dovenats.Config{JS: js, Stream: cfg.Stream},
			dovenats.Subscription{Topic: event.Filter(cfg.SubjectPrefix, "", "*.deleted"), Group: cfg.Group},
			deletions(c, gone).Dove(), dove.ConsumerConfig{Concurrency: 2, HandlerTimeout: 5 * time.Minute, Logger: logger.With(slog.String("source", "ward events"))})
		if err == nil {
			return consumer, func(context.Context) error { nc.Close(); return nil }, nil
		}
	}
	nc.Close()
	return nil, nil, fmt.Errorf("ward.events: %w", err)
}

// clockSkew is how far a deletion may lie ahead of till's clock.
const clockSkew = time.Minute

// closeCustomer closes a customer whose deletion till never heard of: the body
// is {"app","customer"}, and may have the "deleteTime". It answers with
// whether that was news. A web page cannot send it: a browser asks before it
// sends JSON to another origin, and nobody here allows it.
func closeCustomer(svc *payments.Service, now func() time.Time, logger *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if typ, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || typ != "application/json" {
			http.Error(w, "the body must be application/json", http.StatusUnsupportedMediaType)
			return
		}
		var in struct {
			App        string    `json:"app"`
			Customer   string    `json:"customer"`
			DeleteTime time.Time `json:"deleteTime"`
		}
		body := trans.JSONBody{MaxBytes: 4096, DisallowUnknownFields: true}
		if err := body.Decode(r.Body, &in); err != nil {
			http.Error(w, "the body must be a JSON object of app, customer and, if you know it, deleteTime", http.StatusBadRequest)
			return
		}
		if in.DeleteTime.IsZero() {
			in.DeleteTime = now()
		}
		if in.DeleteTime.After(now().Add(clockSkew)) {
			http.Error(w, "deleteTime must not be in the future", http.StatusBadRequest)
			return
		}
		news, err := svc.CloseCustomer(r.Context(), in.App, in.Customer, in.DeleteTime)
		switch {
		case errors.Is(err, domain.ErrInvalid):
			http.Error(w, "app must be one that till serves, and customer the ID of a user or machine", http.StatusBadRequest)
			return
		case errors.Is(err, domain.ErrNotFound):
			http.Error(w, "till knows no such customer of the app", http.StatusNotFound)
			return
		case err != nil:
			logger.ErrorContext(r.Context(), "customer not closed", slog.String("app", in.App), slog.String("customer", in.Customer), slog.Any("error", err))
			http.Error(w, "customer not closed", http.StatusInternalServerError)
			return
		}
		logger.InfoContext(r.Context(), "customer closed by an operator", slog.String("app", in.App), slog.String("customer", in.Customer), slog.Bool("news", news))
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"app": in.App, "customer": in.Customer, "news": news})
	})
}

// closures lists the deleted customers whom something may still charge.
func closures(svc *payments.Service) http.Handler {
	type closure struct {
		App         string    `json:"app"`
		Customer    string    `json:"customer"`
		DeleteTime  time.Time `json:"deleteTime"`
		CloseTime   time.Time `json:"closeTime"`
		Attempts    int       `json:"attempts"`
		NextAttempt time.Time `json:"nextAttemptTime"`
		LastError   string    `json:"lastError,omitempty"`
		// ReviewTime is since when a person has to look at it.
		ReviewTime *time.Time `json:"reviewTime,omitempty"`
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		list, err := svc.Closures(r.Context(), 100)
		if err != nil {
			http.Error(w, "closures unavailable", http.StatusInternalServerError)
			return
		}
		out := make([]closure, len(list))
		for i, c := range list {
			out[i] = closure{c.App, c.Customer, c.DeletedAt.UTC(), c.ClosedAt.UTC(), c.Attempts, c.NextAttemptAt.UTC(), c.LastError, c.ReviewSince}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"closures": out})
	})
}
