package till

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/luminyra/cask"
	"github.com/luminyra/cask/postgres"
	"github.com/luminyra/resil"
	"github.com/luminyra/seal/safe"
	"github.com/luminyra/seal/workload"
	"github.com/luminyra/srv"
	"github.com/luminyra/till/internal/adapter/live"
	"github.com/luminyra/till/internal/adapter/persistence"
	"github.com/luminyra/till/internal/adapter/providers"
	"github.com/luminyra/till/internal/application/settings"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/wake"
	"github.com/luminyra/ward/sdk/go/apps"
	"github.com/luminyra/writ"
)

// setup is what sets till up: the use cases of the settings, and the settings
// in use.
type setup struct {
	keys     *safe.Keyring
	store    *persistence.Store
	settings *settings.Service
	live     *live.Settings
}

// tools are the parts of a setup that a till that serves has, and a command has
// not.
type tools struct {
	transport func(http.RoundTripper) http.RoundTripper
	retry     func(name string) resil.Retry
	now       func() time.Time
	logger    *slog.Logger
	audit     *wake.Recorder
	layers    []writ.Layer
}

func newSetup(cfg Config, db *cask.DB, id *workload.Identity, t tools) (*setup, error) {
	keys, err := cfg.keyring()
	if err != nil {
		return nil, srv.UsageError(err)
	}
	if t.now == nil {
		t.now = time.Now
	}
	st := persistence.New(db)
	known, err := providers.New(providers.Options{Simulated: st.Simulated(), Allow: cfg.Channels.AllowNetworks, PublicURL: cfg.HTTP.PublicURL,
		Transport: t.transport, Retry: t.retry, Now: t.now})
	if err != nil {
		return nil, srv.UsageError(fmt.Errorf("channels.allow_networks: %w", err))
	}
	s := &setup{keys: keys, store: st}
	s.live = live.New(live.Config{Source: st, Secrets: keys, Providers: known, ConsoleApp: cfg.Admin.ConsoleApp, Defaults: cfg.rules(), Logger: t.logger, Now: t.now})
	s.settings = &settings.Service{Store: st, Secrets: keys, Providers: known.Settings(), ConsoleApp: cfg.Admin.ConsoleApp, Defaults: cfg.rules(),
		Changed: s.live.Changed, Layers: t.layers, Audit: t.audit, Logger: t.logger, Now: t.now}
	if at := cfg.ward(); at != "" {
		directory := &apps.Directory{URL: at}
		if id != nil {
			directory.Client = id.HTTPClient("ward")
		}
		s.settings.Ward = directory
	}
	return s, nil
}

// load seals again what an earlier key sealed, and reads the settings for the
// first time.
func (s *setup) load(ctx context.Context, logger *slog.Logger) error {
	sealed, lost, err := s.store.Reseal(ctx, s.keys)
	if err != nil {
		return err
	}
	if lost > 0 {
		logger.ErrorContext(ctx, "stored secrets cannot be opened with the keys of [secrets]; put the key that sealed them in secrets.previous, or enter them again in the console",
			slog.Int("count", lost))
	}
	if sealed > 0 {
		logger.InfoContext(ctx, "sealed the stored secrets with the current key", slog.Int("count", sealed))
	}
	return s.live.Refresh(ctx)
}

// open returns the database and the setup for a command. now is nil for the
// clock of the machine.
func open(cfg Config, now func() time.Time) (*cask.DB, *setup, *workload.Identity, error) {
	id, err := workload.New(cfg.Identity, "till", slog.Default())
	if err != nil {
		return nil, nil, nil, srv.UsageError(fmt.Errorf("identity: %w", err))
	}
	db, err := cask.Open(postgres.Driver, cfg.Database, cask.Config{Dialect: cask.Postgres})
	if err != nil {
		return nil, nil, nil, fmt.Errorf("database: %w", err)
	}
	var s *setup
	trail, err := wake.NewSQL(db, wake.SQLConfig{Table: auditTable})
	if err == nil {
		var auditor *wake.Recorder
		if auditor, err = wake.New(trail, wake.Options{Now: now}); err == nil {
			s, err = newSetup(cfg, db, id, tools{now: now, logger: slog.Default(), audit: auditor, retry: func(string) resil.Retry { return resil.Retry{Attempts: 1} }})
		}
	}
	if err != nil {
		return nil, nil, nil, errors.Join(err, db.Close())
	}
	return db, s, id, nil
}

// withSettings runs a command that changes the settings.
func withSettings(ctx context.Context, cfg Config, now func() time.Time, do func(context.Context, *cask.DB, *settings.Service) error) error {
	db, s, _, err := open(cfg, now)
	if err != nil {
		return err
	}
	return errors.Join(do(ctx, db, s.settings), db.Close())
}

// Check asks every provider that is set up whether it still takes its keys,
// Stripe about the prices of the plans, and ward about the apps' keys there, and
// says so on out.
func Check(ctx context.Context, cfg Config, out io.Writer) error {
	db, s, _, err := open(cfg, nil)
	if err != nil {
		return err
	}
	defer db.Close()
	all, err := s.settings.Everything(ctx)
	if err != nil {
		// As before the database is upgraded, or where it is out of reach.
		_, err = fmt.Fprintf(out, "providers and apps not checked: the database cannot be read, or does not have the tables of this version: %v\n", err)
		return err
	}
	if err := s.live.Refresh(ctx); err != nil {
		return err
	}
	var errs []error
	say := func(format string, args ...any) { _, _ = fmt.Fprintf(out, format+"\n", args...) }
	for _, c := range all.Channels {
		o, ok := s.live.Opened(c.Provider)
		if !ok {
			_, err := s.live.Problem(c.Provider)
			errs = append(errs, fmt.Errorf("%s: %w", c.Provider, err))
			continue
		}
		a, err := o.Verify(ctx)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("%s: %w", c.Provider, err))
		case a.ID != c.Account.ID:
			errs = append(errs, fmt.Errorf("%s: the key is of account %s, not of %s", c.Provider, a.ID, c.Account.ID))
		default:
			say("%s ok: account %s", c.Provider, a.ID)
		}
	}
	for _, a := range all.Apps {
		if _, err := settings.OpenApp(s.keys, a); err != nil {
			errs = append(errs, fmt.Errorf("app %s: %w", a.ID, err))
		}
		if err := s.checkWardKey(ctx, a.ID); err != nil {
			errs = append(errs, fmt.Errorf("app %s: its key at ward: %w", a.ID, err))
		}
		if _, ok := all.Find(domain.Stripe); !ok {
			continue
		}
		prices, err := s.settings.CheckPrices(ctx, a.ID)
		if err != nil {
			errs = append(errs, fmt.Errorf("app %s: %w", a.ID, err))
		}
		for _, p := range prices {
			if p.State != settings.PriceOK {
				errs = append(errs, fmt.Errorf("app %s: plan %s: its price %s at Stripe: %s", a.ID, p.Plan, p.StripePrice, p.State))
			}
		}
	}
	say("%d providers, %d apps, %d plans, %d packs", len(all.Channels), len(all.Apps), len(all.Plans), len(all.Packs))
	return errors.Join(errs...)
}

// checkWardKey asks ward whether the key of an app there, if it has one, still
// is the app's and only reads.
func (s *setup) checkWardKey(ctx context.Context, app string) error {
	key, err := s.live.WardKey(app)
	if err != nil && !errors.Is(err, live.ErrFullWardKey) {
		return nil // that the app's secrets cannot be opened is said already.
	}
	if err != nil || key == "" {
		return err
	}
	return s.settings.CheckWardKey(ctx, app, key)
}

// DeleteTestData deletes what customers did in a till that took no real money,
// before it is set up with live accounts. Without yes it only counts.
func DeleteTestData(ctx context.Context, cfg Config, yes bool, out io.Writer) error {
	db, s, _, err := open(cfg, nil)
	if err != nil {
		return err
	}
	defer db.Close()
	counts, err := s.settings.DeleteTestData(ctx, settings.Operator{Name: "test-data"}, s.store, yes)
	if err != nil {
		return fmt.Errorf("till test-data delete: nothing was deleted: %w", err)
	}
	for _, table := range slices.Sorted(maps.Keys(counts)) {
		_, _ = fmt.Fprintf(out, "%8d %s\n", counts[table], table)
	}
	switch {
	case !yes:
		_, _ = fmt.Fprintln(out, "Nothing was deleted. The providers, the apps, what they sell and the audit trail stay. Stop every till, back the database up, then run it again with -yes.")
	default:
		_, _ = fmt.Fprintln(out, "Deleted. The providers can be set up with live accounts now.")
	}
	return nil
}
