package settings

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/luminyra/conf/stored"
	"github.com/luminyra/till/internal/domain"
)

// Import is what a configuration file held before the settings moved to the
// database.
type Import struct {
	Channels []SaveChannel
	Apps     []ImportApp
}

// ImportApp is an app with all it has.
type ImportApp struct {
	ID string
	AppSettings
	Secrets AppSecrets
	// Keys are the till keys of its backends, which stay valid.
	Keys  []string
	Plans []SavePlan
	Packs []SavePack
}

// ErrImported is that there are settings in the database already.
var ErrImported = errors.New("the database has providers or apps already; an import is done once, and changes are made in the console")

// Import stores all of in at once, once every provider takes its settings, and
// returns the accounts that they are of. Without write it stores nothing. The
// signing secrets of the past are taken for another week. ward is
// asked about the apps' keys there, but not whether it has the apps: till served
// them before.
func (s *Service) Import(ctx context.Context, op Operator, in Import, write bool) (map[domain.Provider]domain.ProviderAccount, error) {
	return s.commands().importSettings.Handle(ctx, ImportCommand{Operator: op, Import: in, Write: write})
}

type importHandler struct{ s *Service }

func (h importHandler) Handle(ctx context.Context, cmd ImportCommand) (map[domain.Provider]domain.ProviderAccount, error) {
	op, in, write := cmd.Operator, cmd.Import, cmd.Write
	accounts := map[domain.Provider]domain.ProviderAccount{}
	err := h.s.change(ctx, func(ctx context.Context, all Everything) (func(context.Context) error, error) {
		if !all.Empty() {
			return nil, ErrImported
		}
		clear(accounts)
		var steps []func(context.Context) error
		then := func(f func(context.Context) error) { steps = append(steps, f) }
		// The apps come first: Apple checks its key together with one.
		for _, x := range in.Apps {
			a, err := h.s.newApp(all, x.ID)
			if err != nil {
				return nil, fmt.Errorf("app %s: %w", x.ID, err)
			}
			if key := x.Secrets.WardKey; key != "" {
				if err := h.s.CheckWardKey(ctx, x.ID, key); err != nil {
					return nil, fmt.Errorf("app %s: ward.secret_keys: %w", x.ID, Public(err))
				}
			}
			if x.Secrets.WebhookSecretOld != "" {
				x.WebhookOldUntil = h.s.now().Add(maxOverlap)
			}
			if err := h.s.seal(&a, x.Secrets); err != nil {
				return nil, err
			}
			all.Apps = append(all.Apps, a)
			for _, p := range x.Plans {
				if len(p.AppStoreProducts) > 0 && x.SubscriptionGroup == "" {
					return nil, fmt.Errorf("app %s: plan %s is sold in the App Store without a subscription group", x.ID, p.ID)
				}
			}
			if err := h.s.checkApp(ctx, &x.AppSettings, a, all); err != nil {
				return nil, fmt.Errorf("app %s: %w", x.ID, err)
			}
			a.AppSettings = x.AppSettings
			all.Apps[len(all.Apps)-1] = a
			then(func(ctx context.Context) error { return h.s.addApp(ctx, op, a) })
			for i, secret := range x.Keys {
				k, err := h.s.newKey(op, x.ID, fmt.Sprintf("keys[%d]", i), secret)
				if err != nil {
					return nil, err
				}
				then(func(ctx context.Context) error { return h.s.addKey(ctx, op, k) })
			}
		}
		var bound []Account
		for _, c := range in.Channels {
			next, err := h.s.apply(c, Configured{})
			if err != nil {
				return nil, fmt.Errorf("%s: %w", c.Provider, Public(err))
			}
			values := maps.Clone(next.Plain)
			maps.Copy(values, next.Secrets)
			account, err := h.s.verify(ctx, c.Provider, values, all)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", c.Provider, err)
			}
			if err := mixes(bound, c.Provider, account); err != nil {
				return nil, err
			}
			accounts[c.Provider] = account
			bound = append(bound, Account{Provider: c.Provider, ProviderAccount: account})
			ch := Channel{Provider: c.Provider, CreateTime: h.s.now()}
			// As it will be stored, for the plans to be checked with.
			v := Version{Provider: c.Provider, Number: 1}
			if v.Values, err = stored.Seal(h.s.Secrets, v.Binding(), next.Plain, next.Secrets); err != nil {
				return nil, err
			}
			all.Channels = append(all.Channels, Configured{Channel: ch, Version: v})
			then(func(ctx context.Context) error {
				return h.s.write(ctx, op, ch, c.Enabled, next, account, ActionSaveProvider, nil)
			})
		}
		for _, x := range in.Apps {
			for _, p := range x.Plans {
				step, err := h.s.planPlan(ctx, op, p, all)
				if err != nil {
					return nil, fmt.Errorf("app %s: plan %s: %w", x.ID, p.ID, err)
				}
				all.Plans = append(all.Plans, Plan{App: x.ID, ID: p.ID, Revision: 1, Prices: []PlanPrice{{Version: 1, StripePrice: p.StripePrice, Amount: p.Amount, Currency: p.Currency, AppStoreProducts: p.AppStoreProducts}}})
				then(step)
			}
			for _, p := range x.Packs {
				step, err := h.s.planPack(op, p, all)
				if err != nil {
					return nil, fmt.Errorf("app %s: pack %s: %w", x.ID, p.ID, err)
				}
				all.Packs = append(all.Packs, Pack{App: x.ID, ID: p.ID, Revision: 1, Prices: []PackPrice{{Version: 1, AppStoreProducts: p.AppStoreProducts}}})
				then(step)
			}
		}
		if !write {
			return nil, nil
		}
		return func(ctx context.Context) error {
			for _, step := range steps {
				if err := step(ctx); err != nil {
					return err
				}
			}
			return nil
		}, nil
	})
	return accounts, err
}

// ActionDeleteTestData is the action of DeleteTestData in the audit trail.
const ActionDeleteTestData = "test_data.delete"

// TestData counts and deletes what customers did, as *persistence.Store.
type TestData interface {
	Store
	CountTestData(ctx context.Context) (map[string]int64, error)
	DeleteTestData(ctx context.Context) error
	// Absent reports whether no till serves, and keeps others from starting until
	// the transaction of ctx ends.
	Absent(ctx context.Context) (bool, error)
}

// ErrServing is that a till serves with the database.
var ErrServing = errors.New("a till serves with this database: stop every one first")

// DeleteTestData deletes the payments, subscriptions, credit and ledger of a
// till that took no real money, so that it can be set up with live accounts, and
// returns how many rows there were, by table. Without write it only counts. It
// refuses while a till serves, which would go on with the accounts of a ledger
// that is empty.
func (s *Service) DeleteTestData(ctx context.Context, op Operator, data TestData, write bool) (map[string]int64, error) {
	return s.commands().deleteTestData.Handle(ctx, DeleteTestDataCommand{Operator: op, Data: data, Write: write})
}

type deleteTestDataHandler struct{ s *Service }

func (h deleteTestDataHandler) Handle(ctx context.Context, cmd DeleteTestDataCommand) (map[string]int64, error) {
	op, data, write := cmd.Operator, cmd.Data, cmd.Write
	var counts map[string]int64
	err := data.Tx(ctx, func(ctx context.Context) error {
		if write {
			if ok, err := data.Absent(ctx); err != nil {
				return err
			} else if !ok {
				return ErrServing
			}
		}
		if err := data.LockAccounts(ctx); err != nil {
			return err
		}
		accounts, err := data.Accounts(ctx)
		if err != nil {
			return err
		}
		used, err := data.ProvidersUsed(ctx)
		if err != nil {
			return err
		}
		for _, p := range used {
			// Of a provider without an account, till cannot tell whether money moved.
			if !slices.ContainsFunc(accounts, func(a Account) bool { return a.Provider == p }) {
				return fmt.Errorf("there are payments of %s, which is not set up, so that till cannot tell whether they were real", p)
			}
		}
		for _, a := range accounts {
			if a.Live {
				return fmt.Errorf("%s is set up with %s, where real money moves: nothing of it is test data", a.Provider, describe(a.ProviderAccount))
			}
		}
		if len(accounts) == 0 {
			return errors.New("no provider is set up, so that till cannot tell whether what is recorded is test data")
		}
		if counts, err = data.CountTestData(ctx); err != nil || !write {
			return err
		}
		if err := data.DeleteTestData(ctx); err != nil {
			return err
		}
		total := int64(0)
		for _, n := range counts {
			total += n
		}
		return h.s.record(ctx, op, Stream, ActionDeleteTestData, "test_data", "", map[string]any{"rows": total, "time": h.s.now().Format(time.RFC3339)})
	})
	return counts, err
}
