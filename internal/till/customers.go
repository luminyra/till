package till

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/luminyra/hail"
	"github.com/luminyra/seal/workload"
	"github.com/luminyra/srv"
	"github.com/luminyra/till/internal/adapter/notify"
	"github.com/luminyra/till/internal/adapter/persistence"
	"github.com/luminyra/till/internal/application/payments"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/ward/sdk/go/leavers"
)

// openService returns till's use cases on the database that cfg names, for a
// command that asks no provider, with the settings, and closes them.
func openService(ctx context.Context, cfg Config, app string) (*payments.Service, *setup, *workload.Identity, func(), error) {
	db, set, id, err := open(cfg, nil)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	closeDB := func() { _ = db.Close() }
	if err = set.live.Refresh(ctx); err == nil && !slices.Contains(set.live.Known(), app) {
		err = srv.UsageError(fmt.Errorf("app %q is none that till serves", app))
	}
	var events notify.Events
	if err == nil {
		events, err = stagedEvents(cfg, db, set.live.Accepts, hail.QueueConfig{})
	}
	if err != nil {
		closeDB()
		return nil, nil, nil, nil, err
	}
	return payments.New(payments.Deps{Store: set.store, Commit: notify.Commit(db, events), Settings: set.live.Use}, serviceConfig(cfg)), set, id, closeDB, nil
}

// CloseCustomers finds the customers of an app whom ward deleted without till
// hearing of it, among ids or, without any, among all, and says on out what
// each would lose. With yes it closes them; the tills that serve do the rest.
// It asks ward with the app's key there, and acts on nobody whom ward does
// not say to be gone.
func CloseCustomers(ctx context.Context, cfg Config, app string, ids []string, yes bool, out io.Writer) error {
	svc, set, id, closeDB, err := openService(ctx, cfg, app)
	if err != nil {
		return err
	}
	defer closeDB()
	st, origin := set.store, cfg.ward()
	key, err := set.live.WardKey(app)
	if err != nil {
		return fmt.Errorf("the key of %q at ward: %w", app, err)
	}
	if key == "" || origin == "" {
		return srv.UsageError(fmt.Errorf("asking ward takes the key of %q at ward, which the console sets, and ward.origin or auth.issuer", app))
	}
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

// losses says what a customer has who is to be closed, or
// leavers.ErrUnknown of one whom till does not know or has closed.
func losses(ctx context.Context, st *persistence.Store, app, customer string) (string, error) {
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
	svc, set, _, closeDB, err := openService(ctx, cfg, app)
	if err != nil {
		return err
	}
	defer closeDB()
	st := set.store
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
