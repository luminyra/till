package till

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/luminyra/cask"
	"github.com/luminyra/cask/postgres"
	"github.com/luminyra/hail"
	"github.com/luminyra/seal/workload"
	"github.com/luminyra/srv"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/service"
	"github.com/luminyra/till/internal/store"
	"github.com/luminyra/ward/sdk/leavers"
)

// openService returns till's use cases on the database that cfg names, for a
// command that asks no provider, and closes them.
func openService(cfg Config) (*service.Service, *store.Store, func(), error) {
	endpoints, err := webhookEndpoints(cfg.Apps)
	if err != nil {
		return nil, nil, nil, srv.UsageError(err)
	}
	db, err := cask.Open(postgres.Driver, cfg.Database, cask.Config{Dialect: cask.Postgres})
	if err != nil {
		return nil, nil, nil, fmt.Errorf("database: %w", err)
	}
	events, err := stagedEvents(cfg, db, endpoints, hail.QueueConfig{})
	if err != nil {
		db.Close()
		return nil, nil, nil, err
	}
	st := store.New(db)
	return service.New(service.Deps{Store: st, Events: events, Settings: service.Fixed(serviceSettings(cfg, nil, nil, nil))}, serviceConfig(cfg)), st, func() { db.Close() }, nil
}

// CloseCustomers finds the customers of an app whom ward deleted without till
// hearing of it, among ids or, without any, among all, and says on out what
// each would lose. With yes it closes them; the tills that serve do the rest.
// It asks ward with the app's key in cfg, and acts on nobody whom ward does
// not say to be gone.
func CloseCustomers(ctx context.Context, cfg Config, app string, ids []string, yes bool, out io.Writer) error {
	if !hasApp(cfg, app) {
		return srv.UsageError(fmt.Errorf("app %q is none that till serves", app))
	}
	key, origin := cfg.Ward.SecretKeys[app], cmp.Or(cfg.Ward.Origin, cfg.Auth.Issuer)
	if key == "" || origin == "" {
		return srv.UsageError(fmt.Errorf("asking ward takes ward.secret_keys of %q, and ward.origin or auth.issuer", app))
	}
	id, err := workload.New(cfg.Identity, "till", slog.Default())
	if err != nil {
		return srv.UsageError(fmt.Errorf("identity: %w", err))
	}
	svc, st, closeDB, err := openService(cfg)
	if err != nil {
		return err
	}
	defer closeDB()
	sweep := leavers.Sweep{
		Ward: origin, App: app, Key: key, IDs: ids, Yes: yes, Out: out,
		Known:    func(ctx context.Context) ([]string, error) { return st.OpenCustomers(ctx, app) },
		Describe: func(ctx context.Context, customer string) (string, error) { return losses(ctx, st, app, customer) },
		Delete: func(ctx context.Context, customer string) (string, error) {
			_, err := svc.CloseCustomer(ctx, app, customer, time.Now())
			return "the customer; the tills that serve end what charges them", err
		},
	}
	if id != nil {
		sweep.Client = id.HTTPClient("ward")
	}
	if err := sweep.Run(ctx); errors.Is(err, leavers.ErrUsage) {
		return srv.UsageError(err)
	} else {
		return err
	}
}

func hasApp(cfg Config, app string) bool {
	for _, a := range cfg.Apps {
		if a.ID == app {
			return true
		}
	}
	return false
}

// losses says what a customer has who is to be closed, or
// leavers.ErrUnknown of one whom till does not know or has closed.
func losses(ctx context.Context, st *store.Store, app, customer string) (string, error) {
	known, err := st.KnownCustomer(ctx, app, customer)
	if err != nil {
		return "", err
	}
	closed, err := st.CustomerClosed(ctx, app, customer)
	if err != nil {
		return "", err
	}
	if !known || closed {
		return "", leavers.ErrUnknown
	}
	subs, err := st.OpenSubscriptions(ctx, app, customer)
	if err != nil {
		return "", err
	}
	balances, err := st.Balances(ctx, app, customer)
	if err != nil {
		return "", err
	}
	last, unpaid, err := st.LastPayments(ctx, app, customer)
	if err != nil {
		return "", err
	}
	var parts []string
	add := func(format string, args ...any) { parts = append(parts, fmt.Sprintf(format, args...)) }
	for _, s := range subs {
		text := fmt.Sprintf("subscription %s to %s, %s", s.ID(), s.Plan, s.Status)
		if !s.CurrentPeriodEnd.IsZero() {
			text += " until " + s.CurrentPeriodEnd.UTC().Format(time.DateOnly)
		}
		if s.Provider == domain.AppStore {
			text += ", in the App Store, where only they can end it"
		}
		add("%s", text)
	}
	for _, b := range balances {
		add("credit of %d %s", b.Amount, b.Currency)
	}
	if unpaid > 0 {
		add("payments not paid: %d", unpaid)
	}
	for _, p := range last {
		add("last paid %d %s on %s", p.Amount, p.Currency, p.At.UTC().Format(time.DateOnly))
	}
	if len(parts) == 0 {
		parts = []string{"nothing open, no credit, never paid"}
	}
	return "the customer, who has: " + strings.Join(parts, "; "), nil
}

// SettleCustomers settles deleted customers of an app who wait for a person,
// and says on out why each waited. Without yes it only says so.
func SettleCustomers(ctx context.Context, cfg Config, app string, ids []string, yes bool, out io.Writer) error {
	if !hasApp(cfg, app) {
		return srv.UsageError(fmt.Errorf("app %q is none that till serves", app))
	}
	svc, st, closeDB, err := openService(cfg)
	if err != nil {
		return err
	}
	defer closeDB()
	var errs []error
	for _, customer := range ids {
		c, err := st.Review(ctx, app, customer)
		if errors.Is(err, domain.ErrNotFound) {
			errs = append(errs, fmt.Errorf("%s does not wait for a person", customer))
			continue
		}
		if err == nil && yes {
			err = svc.SettleCustomer(ctx, app, customer)
		}
		if err != nil {
			return err
		}
		state := "waits for a person"
		if yes {
			state = "settled"
		}
		if _, err := fmt.Fprintf(out, "%s: %s; %s\n", customer, state, c.LastError); err != nil {
			return err
		}
	}
	if !yes {
		if _, err := fmt.Fprintln(out, "Nothing was changed. Make sure that the key is the right Stripe account's and that nothing there charges them, then run it again with -yes."); err != nil {
			return err
		}
	}
	return errors.Join(errs...)
}
