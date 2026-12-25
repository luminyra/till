package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/luminyra/cask"
	"github.com/luminyra/conf/stored"
	"github.com/luminyra/errs"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/providers"
	"github.com/luminyra/till/internal/settings"
)

var _ settings.Store = (*Store)(nil)

// Tx runs fn in a transaction, or in that of ctx.
func (s *Store) Tx(ctx context.Context, fn func(ctx context.Context) error) error {
	return s.db.Tx(ctx, fn)
}

// Touch counts up the revision of all settings, whose row stays locked until
// the transaction of ctx ends.
func (s *Store) Touch(ctx context.Context) error {
	_, err := s.db.Exec(ctx, `UPDATE settings_revision SET revision = revision + 1`)
	return errs.Wrap(err, "till: count up the settings")
}

// SettingsRevision returns the revision of all settings.
func (s *Store) SettingsRevision(ctx context.Context) (int64, error) {
	return s.db.Get[int64](ctx, `SELECT revision FROM settings_revision`)
}

// Everything reads all settings, as of one moment.
func (s *Store) Everything(ctx context.Context) (settings.Everything, error) {
	var out settings.Everything
	err := s.db.TxWith(ctx, sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}, func(ctx context.Context) error {
		var err error
		if out.Channels, err = s.channels(ctx); err != nil {
			return err
		}
		if out.Apps, err = s.apps(ctx); err != nil {
			return err
		}
		if out.Keys, err = s.keys(ctx); err != nil {
			return err
		}
		if out.Plans, err = s.plans(ctx); err != nil {
			return err
		}
		out.Packs, err = s.packs(ctx)
		return err
	})
	return out, errs.Wrap(err, "till: read settings")
}

// first returns the only one of a list read by its key.
func first[T any](list []T, err error, what string) (T, error) {
	var none T
	switch {
	case err != nil:
		return none, errs.Wrap(err, "till: read "+what)
	case len(list) == 0:
		return none, domain.Fail(domain.ErrNotFound, "There is no such "+what+".", "no such %s", what)
	}
	return list[0], nil
}

func mapped[R, T any](rows []R, err error, f func(R) T) ([]T, error) {
	if err != nil {
		return nil, err
	}
	out := make([]T, len(rows))
	for i, r := range rows {
		out[i] = f(r)
	}
	return out, nil
}

type channelRow struct {
	Provider  string    `db:"provider"`
	Enabled   bool      `db:"enabled"`
	Live      int       `db:"live"`
	Latest    int       `db:"latest"`
	Revision  int64     `db:"revision"`
	CreatedAt time.Time `db:"created_at"`
	UpdatedAt time.Time `db:"updated_at"`

	Settings  cask.JSON[map[string]string] `db:"settings"`
	Secrets   string                       `db:"secrets"`
	Hints     cask.JSON[map[string]string] `db:"hints"`
	VersionAt time.Time                    `db:"version_at"`
	VersionBy string                       `db:"version_by"`

	Account     string     `db:"account"`
	AccountName string     `db:"account_name"`
	IsLive      bool       `db:"account_live"`
	Simulated   bool       `db:"simulated"`
	Used        bool       `db:"used"`
	BoundAt     *time.Time `db:"bound_at"`
}

func (r channelRow) configured() settings.Configured {
	p := domain.Provider(r.Provider)
	return settings.Configured{
		Provider: p, Enabled: r.Enabled, Live: r.Live, Latest: r.Latest, Revision: r.Revision,
		CreateTime: r.CreatedAt.UTC(), UpdateTime: r.UpdatedAt.UTC(),
		Version: settings.Version{Provider: p, Number: r.Live, Values: stored.Values{Plain: r.Settings.V, Sealed: r.Secrets, Hints: r.Hints.V},
			CreateTime: r.VersionAt.UTC(), CreatedBy: r.VersionBy},
		Account: settings.Account{Provider: p, Used: r.Used, BoundAt: deref(r.BoundAt),
			Account: providers.Account{ID: r.Account, Name: r.AccountName, Live: r.IsLive, Simulated: r.Simulated}},
	}
}

func (s *Store) channels(ctx context.Context) ([]settings.Configured, error) {
	rows, err := s.db.List[channelRow](ctx, `SELECT c.provider, c.enabled, c.live, c.latest, c.revision, c.created_at, c.updated_at,
			v.settings, v.secrets, v.hints, v.created_at AS version_at, v.created_by AS version_by,
			COALESCE(a.account, '') AS account, COALESCE(a.name, '') AS account_name, COALESCE(a.live, false) AS account_live,
			COALESCE(a.simulated, false) AS simulated, COALESCE(a.used, false) AS used, a.bound_at
		FROM channels c JOIN channel_versions v ON v.provider = c.provider AND v.version = c.live
		LEFT JOIN provider_accounts a ON a.provider = c.provider ORDER BY c.provider`)
	return mapped(rows, err, channelRow.configured)
}

// SaveChannel stores a provider, new or not.
func (s *Store) SaveChannel(ctx context.Context, c settings.Channel) error {
	_, err := s.db.Exec(ctx, `INSERT INTO channels (provider, enabled, live, latest, revision, created_at, updated_at)
		VALUES (@provider, @enabled, @live, @latest, @revision, @created, @updated)
		ON CONFLICT (provider) DO UPDATE SET enabled = EXCLUDED.enabled, live = EXCLUDED.live, latest = EXCLUDED.latest,
			revision = EXCLUDED.revision, updated_at = EXCLUDED.updated_at`,
		cask.Args{"provider": string(c.Provider), "enabled": c.Enabled, "live": c.Live, "latest": c.Latest, "revision": c.Revision,
			"created": c.CreateTime, "updated": c.UpdateTime})
	return errs.Wrap(err, "till: write provider")
}

// DeleteChannel deletes a provider with its versions and its account.
func (s *Store) DeleteChannel(ctx context.Context, p domain.Provider) error {
	for _, table := range []string{"channels", "provider_accounts"} {
		if _, err := s.db.Exec(ctx, `DELETE FROM `+table+` WHERE provider = @provider`, cask.Args{"provider": string(p)}); err != nil {
			return errs.Wrap(err, "till: delete provider")
		}
	}
	return nil
}

type versionRow struct {
	Provider  string                       `db:"provider"`
	Version   int                          `db:"version"`
	Settings  cask.JSON[map[string]string] `db:"settings"`
	Secrets   string                       `db:"secrets"`
	Hints     cask.JSON[map[string]string] `db:"hints"`
	CreatedAt time.Time                    `db:"created_at"`
	CreatedBy string                       `db:"created_by"`
}

const versionColumns = `provider, version, settings, secrets, hints, created_at, created_by`

func (r versionRow) version() settings.Version {
	return settings.Version{Provider: domain.Provider(r.Provider), Number: r.Version,
		Plain: r.Settings.V, Sealed: r.Secrets, Hints: r.Hints.V, CreateTime: r.CreatedAt.UTC(), CreatedBy: r.CreatedBy}
}

// AddChannelVersion stores a version of a provider's settings.
func (s *Store) AddChannelVersion(ctx context.Context, v settings.Version) error {
	_, err := s.db.Exec(ctx, `INSERT INTO channel_versions (`+versionColumns+`)
		VALUES (@provider, @version, @settings, @secrets, @hints, @created, @by)`,
		cask.Args{"provider": string(v.Provider), "version": v.Number, "settings": cask.JSON[map[string]string]{V: orEmpty(v.Plain)},
			"secrets": v.Sealed, "hints": cask.JSON[map[string]string]{V: orEmpty(v.Hints)}, "created": v.CreateTime, "by": v.CreatedBy})
	return errs.Wrap(err, "till: write provider's settings")
}

func (s *Store) versions(ctx context.Context, where string, args cask.Args) ([]settings.Version, error) {
	rows, err := s.db.List[versionRow](ctx, `SELECT `+versionColumns+` FROM channel_versions `+where+` ORDER BY provider, version DESC`, args)
	return mapped(rows, err, versionRow.version)
}

// ChannelVersion returns a version of a provider's settings.
func (s *Store) ChannelVersion(ctx context.Context, p domain.Provider, number int) (settings.Version, error) {
	list, err := s.versions(ctx, `WHERE provider = @provider AND version = @version`, cask.Args{"provider": string(p), "version": number})
	return first(list, err, "version")
}

// ChannelVersions lists the versions that are kept, the newest first.
func (s *Store) ChannelVersions(ctx context.Context, p domain.Provider) ([]settings.Version, error) {
	list, err := s.versions(ctx, `WHERE provider = @provider`, cask.Args{"provider": string(p)})
	return list, errs.Wrap(err, "till: read versions")
}

// PruneChannelVersions deletes all but the newest keep versions and the live
// one.
func (s *Store) PruneChannelVersions(ctx context.Context, p domain.Provider, keep int) error {
	_, err := s.db.Exec(ctx, `DELETE FROM channel_versions v USING channels c
		WHERE c.provider = v.provider AND v.provider = @provider AND v.version <> c.live AND v.version <= c.latest - @keep`,
		cask.Args{"provider": string(p), "keep": keep})
	return errs.Wrap(err, "till: prune versions")
}

// accountsLock is the advisory lock of the merchant's accounts: shared by what
// records something at one, and held alone by what changes them.
const accountsLock = 7415

// LockAccounts keeps payments from being recorded, and waits for those that
// are, until the transaction of ctx ends.
func (s *Store) LockAccounts(ctx context.Context) error {
	_, err := s.db.Exec(ctx, `SELECT pg_advisory_xact_lock(@lock::bigint)`, cask.Args{"lock": accountsLock})
	return errs.Wrap(err, "till: lock accounts")
}

type accountRow struct {
	Provider  string    `db:"provider"`
	Account   string    `db:"account"`
	Live      bool      `db:"live"`
	Simulated bool      `db:"simulated"`
	Name      string    `db:"name"`
	Used      bool      `db:"used"`
	BoundAt   time.Time `db:"bound_at"`
}

func (r accountRow) account() settings.Account {
	return settings.Account{Provider: domain.Provider(r.Provider), Used: r.Used, BoundAt: r.BoundAt.UTC(),
		ID: r.Account, Name: r.Name, Live: r.Live, Simulated: r.Simulated}
}

// Accounts lists the accounts that the providers are set up with.
func (s *Store) Accounts(ctx context.Context) ([]settings.Account, error) {
	rows, err := s.db.List[accountRow](ctx, `SELECT provider, account, live, simulated, name, used, bound_at FROM provider_accounts ORDER BY provider`)
	list, err := mapped(rows, err, accountRow.account)
	return list, errs.Wrap(err, "till: read accounts")
}

// SaveAccount stores the account of a provider.
func (s *Store) SaveAccount(ctx context.Context, a settings.Account) error {
	_, err := s.db.Exec(ctx, `INSERT INTO provider_accounts (provider, account, live, simulated, name, used, bound_at)
		VALUES (@provider, @account, @live, @simulated, @name, @used, @at)
		ON CONFLICT (provider) DO UPDATE SET account = EXCLUDED.account, live = EXCLUDED.live, simulated = EXCLUDED.simulated,
			name = EXCLUDED.name, used = EXCLUDED.used, bound_at = EXCLUDED.bound_at`,
		cask.Args{"provider": string(a.Provider), "account": a.ID, "live": a.Live, "simulated": a.Simulated, "name": a.Name, "used": a.Used, "at": a.BoundAt})
	return errs.Wrap(err, "till: write account")
}

// Open counts what has not ended, of a provider and an app, or of all when they
// are empty.
func (s *Store) Open(ctx context.Context, p domain.Provider, app string) (settings.Open, error) {
	out, err := s.db.Get[settings.Open](ctx, `SELECT
		(SELECT count(*) FROM payments WHERE status NOT IN ('succeeded', 'canceled') AND (@provider = '' OR provider = @provider) AND (@app = '' OR app = @app)) AS payments,
		(SELECT count(*) FROM refunds r JOIN payments p ON p.id = r.payment_id
			WHERE r.status = 'pending' AND (@provider = '' OR p.provider = @provider) AND (@app = '' OR p.app = @app)) AS refunds,
		(SELECT count(*) FROM subscriptions WHERE status NOT IN ('canceled', 'incomplete_expired') AND (@provider = '' OR provider = @provider) AND (@app = '' OR app = @app)) AS subscriptions`,
		cask.Args{"provider": string(p), "app": app})
	return out, errs.Wrap(err, "till: count what is open")
}

// Billed counts the subscriptions of an app that have not ended, by the price at
// Stripe.
func (s *Store) Billed(ctx context.Context, app string) (map[string]int64, error) {
	rows, err := s.db.List[struct {
		Price string `db:"stripe_price"`
		Count int64  `db:"n"`
	}](ctx, `SELECT stripe_price, count(*) AS n FROM subscriptions
		WHERE app = @app AND stripe_price <> '' AND status NOT IN ('canceled', 'incomplete_expired') GROUP BY stripe_price`, cask.Args{"app": app})
	if err != nil {
		return nil, errs.Wrap(err, "till: count subscriptions")
	}
	out := map[string]int64{}
	for _, r := range rows {
		out[r.Price] = r.Count
	}
	return out, nil
}

// ProvidersUsed lists the providers that something is recorded with: payments,
// subscriptions, customers, or movements of the balance.
func (s *Store) ProvidersUsed(ctx context.Context) ([]domain.Provider, error) {
	list, err := s.db.List[domain.Provider](ctx, `SELECT provider FROM payments UNION SELECT provider FROM subscriptions
		UNION SELECT 'stripe' WHERE EXISTS (SELECT 1 FROM stripe_customers)
		UNION SELECT 'stripe' WHERE EXISTS (SELECT 1 FROM book_transfers WHERE starts_with(id, 'bt:'))
		UNION SELECT split_part(id, ':', 2) FROM book_transfers WHERE starts_with(id, 'flow:') ORDER BY 1`)
	return list, errs.Wrap(err, "till: read providers")
}

// testData are the tables that hold what customers did, and what became of it.
// The settings, the audit trail and whom ward deleted are not among them.
var testData = []string{"payments", "refunds", "disputes", "stripe_customers", "app_store_accounts", "app_store_cursors", "subscriptions",
	"subscription_changes", "invoices", "credit_lots", "credit_holds", "provider_events", "reconciliations", "bill_entries",
	"book_accounts", "book_transfers", "book_entries", "till_events", "till_events_dedup", "till_webhooks", "till_webhooks_leases"}

// CountTestData returns how many rows DeleteTestData would delete, by table.
func (s *Store) CountTestData(ctx context.Context) (map[string]int64, error) {
	out := map[string]int64{}
	for _, table := range testData {
		n, err := s.db.Get[int64](ctx, `SELECT count(*) FROM `+table)
		if err != nil {
			return nil, errs.Wrap(err, "till: count "+table)
		}
		if n > 0 {
			out[table] = n
		}
	}
	return out, nil
}

// DeleteTestData deletes what customers did, in the transaction of ctx, so that
// the providers may be set up with other accounts.
func (s *Store) DeleteTestData(ctx context.Context) error {
	if _, err := s.db.Exec(ctx, `TRUNCATE `+strings.Join(testData, ", ")); err != nil {
		return errs.Wrap(err, "till: delete test data")
	}
	_, err := s.db.Exec(ctx, `UPDATE provider_accounts SET used = false`)
	return errs.Wrap(err, "till: delete test data")
}

// UseAccount notes, in the transaction of ctx, that something is recorded at
// the account that a provider was called with. It fails with
// domain.ErrProviderUnavailable when the provider is set up with another one by
// now: the caller works with settings from before the change.
func (s *Store) UseAccount(ctx context.Context, p domain.Provider, account string) error {
	args := cask.Args{"provider": string(p), "account": account, "lock": accountsLock}
	if _, err := s.db.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(@lock::bigint)`, args); err != nil {
		return errs.Wrap(err, "till: lock accounts")
	}
	used, err := s.db.Get[bool](ctx, `SELECT used FROM provider_accounts WHERE provider = @provider AND account = @account`, args)
	if errors.Is(err, cask.ErrNotFound) {
		return domain.Fail(domain.ErrProviderUnavailable, "", "%s is not set up with account %s any more", p, account)
	}
	if err != nil || used {
		return errs.Wrap(err, "till: read account")
	}
	_, err = s.db.Exec(ctx, `UPDATE provider_accounts SET used = true WHERE provider = @provider AND NOT used`, args)
	return errs.Wrap(err, "till: use account")
}

type appRow struct {
	ID        string                          `db:"app_id"`
	Enabled   bool                            `db:"enabled"`
	Settings  cask.JSON[settings.AppSettings] `db:"settings"`
	Secrets   string                          `db:"secrets"`
	Hints     cask.JSON[map[string]string]    `db:"hints"`
	Revision  int64                           `db:"revision"`
	CreatedAt time.Time                       `db:"created_at"`
	UpdatedAt time.Time                       `db:"updated_at"`
}

func (r appRow) app() settings.App {
	return settings.App{ID: r.ID, Enabled: r.Enabled, AppSettings: r.Settings.V, Secrets: stored.Values{Sealed: r.Secrets, Hints: r.Hints.V},
		Revision: r.Revision, CreateTime: r.CreatedAt.UTC(), UpdateTime: r.UpdatedAt.UTC()}
}

func (s *Store) apps(ctx context.Context) ([]settings.App, error) {
	rows, err := s.db.List[appRow](ctx, `SELECT app_id, enabled, settings, secrets, hints, revision, created_at, updated_at FROM apps ORDER BY app_id`)
	return mapped(rows, err, appRow.app)
}

// SaveApp stores an app, new or not.
func (s *Store) SaveApp(ctx context.Context, a settings.App) error {
	_, err := s.db.Exec(ctx, `INSERT INTO apps (app_id, enabled, settings, secrets, hints, revision, created_at, updated_at)
		VALUES (@app, @enabled, @settings, @secrets, @hints, @revision, @created, @updated)
		ON CONFLICT (app_id) DO UPDATE SET enabled = EXCLUDED.enabled, settings = EXCLUDED.settings, secrets = EXCLUDED.secrets,
			hints = EXCLUDED.hints, revision = EXCLUDED.revision, updated_at = EXCLUDED.updated_at`,
		cask.Args{"app": a.ID, "enabled": a.Enabled, "settings": cask.JSON[settings.AppSettings]{V: a.AppSettings}, "secrets": a.Secrets.Sealed,
			"hints": cask.JSON[map[string]string]{V: orEmpty(a.Secrets.Hints)}, "revision": a.Revision, "created": a.CreateTime, "updated": a.UpdateTime})
	return errs.Wrap(err, "till: write app")
}

// DeleteApp deletes an app with its keys, plans and packs.
func (s *Store) DeleteApp(ctx context.Context, id string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM apps WHERE app_id = @app`, cask.Args{"app": id})
	return errs.Wrap(err, "till: delete app")
}

// AppStoreUsed reports whether a purchase of the app in the App Store is kept.
func (s *Store) AppStoreUsed(ctx context.Context, id string) (bool, error) {
	used, err := s.db.Get[bool](ctx, `SELECT EXISTS (SELECT 1 FROM payments WHERE app = @app AND provider = 'appstore')
		OR EXISTS (SELECT 1 FROM subscriptions WHERE app = @app AND provider = 'appstore')`, cask.Args{"app": id})
	return used, errs.Wrap(err, "till: read use of app")
}

// AppUsed reports whether anything of the app's customers is kept.
func (s *Store) AppUsed(ctx context.Context, id string) (bool, error) {
	used, err := s.db.Get[bool](ctx, `SELECT EXISTS (`+customers+`)
		OR EXISTS (SELECT 1 FROM customer_closures WHERE app = @app)`, cask.Args{"app": id, "credit": creditPrefix(id)})
	return used, errs.Wrap(err, "till: read use of app")
}

type keyRow struct {
	ID        string    `db:"id"`
	App       string    `db:"app_id"`
	Name      string    `db:"name"`
	Digest    string    `db:"digest"`
	Hint      string    `db:"hint"`
	CreatedAt time.Time `db:"created_at"`
	CreatedBy string    `db:"created_by"`
}

const keyColumns = `id, app_id, name, digest, hint, created_at, created_by`

func (r keyRow) key() settings.Key {
	return settings.Key{ID: r.ID, App: r.App, Name: r.Name, Digest: r.Digest, Hint: r.Hint, CreateTime: r.CreatedAt.UTC(), CreatedBy: r.CreatedBy}
}

func (s *Store) keys(ctx context.Context) ([]settings.Key, error) {
	rows, err := s.db.List[keyRow](ctx, `SELECT `+keyColumns+` FROM app_keys ORDER BY created_at, id`)
	return mapped(rows, err, keyRow.key)
}

// AddKey stores a new key.
func (s *Store) AddKey(ctx context.Context, k settings.Key) error {
	_, err := s.db.Exec(ctx, `INSERT INTO app_keys (`+keyColumns+`) VALUES (@id, @app, @name, @digest, @hint, @created, @by)`,
		cask.Args{"id": k.ID, "app": k.App, "name": k.Name, "digest": k.Digest, "hint": k.Hint, "created": k.CreateTime, "by": k.CreatedBy})
	return errs.Wrap(err, "till: write key")
}

// deleted fails with domain.ErrNotFound when a statement deleted nothing.
func deleted(res sql.Result, err error, what string) error {
	if err != nil {
		return errs.Wrap(err, "till: delete "+what)
	}
	if n, err := res.RowsAffected(); err != nil || n > 0 {
		return errs.Wrap(err, "till: delete "+what)
	}
	return domain.Fail(domain.ErrNotFound, "There is no such "+what+".", "no such %s", what)
}

// DeleteKey deletes a key of an app.
func (s *Store) DeleteKey(ctx context.Context, app, id string) error {
	res, err := s.db.Exec(ctx, `DELETE FROM app_keys WHERE app_id = @app AND id = @id`, cask.Args{"app": app, "id": id})
	return deleted(res, err, "key")
}

// offer names what a plan and a pack are, for their tables.
type offer struct{ App, ID string }

type planRow struct {
	App            string    `db:"app_id"`
	ID             string    `db:"id"`
	Name           string    `db:"name"`
	TrialDays      int       `db:"trial_days"`
	UserSelectable bool      `db:"user_selectable"`
	OnSale         bool      `db:"on_sale"`
	Revision       int64     `db:"revision"`
	CreatedAt      time.Time `db:"created_at"`
	UpdatedAt      time.Time `db:"updated_at"`
}

type planPriceRow struct {
	App           string              `db:"app_id"`
	Plan          string              `db:"plan_id"`
	Version       int                 `db:"version"`
	StripePrice   string              `db:"stripe_price"`
	Amount        int64               `db:"amount"`
	Currency      string              `db:"currency"`
	Interval      string              `db:"bill_interval"`
	IntervalCount int                 `db:"interval_count"`
	Products      cask.JSON[[]string] `db:"app_store_products"`
	CreatedAt     time.Time           `db:"created_at"`
	CreatedBy     string              `db:"created_by"`
}

func (s *Store) plans(ctx context.Context) ([]settings.Plan, error) {
	rows, err := s.db.List[planRow](ctx, `SELECT app_id, id, name, trial_days, user_selectable, on_sale, revision, created_at, updated_at
		FROM plans ORDER BY app_id, created_at, id`)
	if err != nil {
		return nil, err
	}
	prices, err := s.db.List[planPriceRow](ctx, `SELECT * FROM plan_prices ORDER BY version DESC`)
	if err != nil {
		return nil, err
	}
	of := map[offer][]settings.PlanPrice{}
	for _, p := range prices {
		of[offer{p.App, p.Plan}] = append(of[offer{p.App, p.Plan}], settings.PlanPrice{Version: p.Version, StripePrice: p.StripePrice, Amount: p.Amount,
			Currency: p.Currency, Interval: domain.Interval(p.Interval), IntervalCount: p.IntervalCount, AppStoreProducts: p.Products.V,
			CreateTime: p.CreatedAt.UTC(), CreatedBy: p.CreatedBy})
	}
	return mapped(rows, nil, func(r planRow) settings.Plan {
		return settings.Plan{App: r.App, ID: r.ID, Name: r.Name, TrialDays: r.TrialDays, UserSelectable: r.UserSelectable, OnSale: r.OnSale,
			Revision: r.Revision, CreateTime: r.CreatedAt.UTC(), UpdateTime: r.UpdatedAt.UTC(), Prices: of[offer{r.App, r.ID}]}
	})
}

// SavePlan stores a plan, new or not, without its prices.
func (s *Store) SavePlan(ctx context.Context, p settings.Plan) error {
	_, err := s.db.Exec(ctx, `INSERT INTO plans (app_id, id, name, trial_days, user_selectable, on_sale, revision, created_at, updated_at)
		VALUES (@app, @id, @name, @trial, @selectable, @sale, @revision, @created, @updated)
		ON CONFLICT (app_id, id) DO UPDATE SET name = EXCLUDED.name, trial_days = EXCLUDED.trial_days, user_selectable = EXCLUDED.user_selectable,
			on_sale = EXCLUDED.on_sale, revision = EXCLUDED.revision, updated_at = EXCLUDED.updated_at`,
		cask.Args{"app": p.App, "id": p.ID, "name": p.Name, "trial": p.TrialDays, "selectable": p.UserSelectable, "sale": p.OnSale,
			"revision": p.Revision, "created": p.CreateTime, "updated": p.UpdateTime})
	return errs.Wrap(err, "till: write plan")
}

func products(list []string) cask.JSON[[]string] {
	if list == nil {
		list = []string{}
	}
	return cask.JSON[[]string]{V: list}
}

// AddPlanPrice stores what a plan is sold as from now on.
func (s *Store) AddPlanPrice(ctx context.Context, app, plan string, p settings.PlanPrice) error {
	_, err := s.db.Exec(ctx, `INSERT INTO plan_prices (app_id, plan_id, version, stripe_price, amount, currency, bill_interval, interval_count,
			app_store_products, created_at, created_by)
		VALUES (@app, @plan, @version, @price, @amount, @currency, @interval, @count, @products, @created, @by)`,
		cask.Args{"app": app, "plan": plan, "version": p.Version, "price": p.StripePrice, "amount": p.Amount, "currency": p.Currency,
			"interval": string(p.Interval), "count": p.IntervalCount, "products": products(p.AppStoreProducts), "created": p.CreateTime, "by": p.CreatedBy})
	return errs.Wrap(err, "till: write price of plan")
}

type packRow struct {
	App            string    `db:"app_id"`
	ID             string    `db:"id"`
	Name           string    `db:"name"`
	UserSelectable bool      `db:"user_selectable"`
	OnSale         bool      `db:"on_sale"`
	Revision       int64     `db:"revision"`
	CreatedAt      time.Time `db:"created_at"`
	UpdatedAt      time.Time `db:"updated_at"`
}

type packPriceRow struct {
	App            string              `db:"app_id"`
	Pack           string              `db:"pack_id"`
	Version        int                 `db:"version"`
	Amount         int64               `db:"amount"`
	Currency       string              `db:"currency"`
	Credit         int64               `db:"credit"`
	CreditCurrency string              `db:"credit_currency"`
	Products       cask.JSON[[]string] `db:"app_store_products"`
	CreatedAt      time.Time           `db:"created_at"`
	CreatedBy      string              `db:"created_by"`
}

func (s *Store) packs(ctx context.Context) ([]settings.Pack, error) {
	rows, err := s.db.List[packRow](ctx, `SELECT app_id, id, name, user_selectable, on_sale, revision, created_at, updated_at
		FROM packs ORDER BY app_id, created_at, id`)
	if err != nil {
		return nil, err
	}
	prices, err := s.db.List[packPriceRow](ctx, `SELECT * FROM pack_prices ORDER BY version DESC`)
	if err != nil {
		return nil, err
	}
	of := map[offer][]settings.PackPrice{}
	for _, p := range prices {
		of[offer{p.App, p.Pack}] = append(of[offer{p.App, p.Pack}], settings.PackPrice{Version: p.Version, Amount: p.Amount, Currency: p.Currency,
			Credit: p.Credit, CreditCurrency: p.CreditCurrency, AppStoreProducts: p.Products.V, CreateTime: p.CreatedAt.UTC(), CreatedBy: p.CreatedBy})
	}
	return mapped(rows, nil, func(r packRow) settings.Pack {
		return settings.Pack{App: r.App, ID: r.ID, Name: r.Name, UserSelectable: r.UserSelectable, OnSale: r.OnSale,
			Revision: r.Revision, CreateTime: r.CreatedAt.UTC(), UpdateTime: r.UpdatedAt.UTC(), Prices: of[offer{r.App, r.ID}]}
	})
}

// SavePack stores a pack, new or not, without its prices.
func (s *Store) SavePack(ctx context.Context, p settings.Pack) error {
	_, err := s.db.Exec(ctx, `INSERT INTO packs (app_id, id, name, user_selectable, on_sale, revision, created_at, updated_at)
		VALUES (@app, @id, @name, @selectable, @sale, @revision, @created, @updated)
		ON CONFLICT (app_id, id) DO UPDATE SET name = EXCLUDED.name, user_selectable = EXCLUDED.user_selectable,
			on_sale = EXCLUDED.on_sale, revision = EXCLUDED.revision, updated_at = EXCLUDED.updated_at`,
		cask.Args{"app": p.App, "id": p.ID, "name": p.Name, "selectable": p.UserSelectable, "sale": p.OnSale,
			"revision": p.Revision, "created": p.CreateTime, "updated": p.UpdateTime})
	return errs.Wrap(err, "till: write pack")
}

// AddPackPrice stores what a pack costs and credits from now on.
func (s *Store) AddPackPrice(ctx context.Context, app, pack string, p settings.PackPrice) error {
	_, err := s.db.Exec(ctx, `INSERT INTO pack_prices (app_id, pack_id, version, amount, currency, credit, credit_currency, app_store_products,
			created_at, created_by)
		VALUES (@app, @pack, @version, @amount, @currency, @credit, @credits, @products, @created, @by)`,
		cask.Args{"app": app, "pack": pack, "version": p.Version, "amount": p.Amount, "currency": p.Currency, "credit": p.Credit,
			"credits": p.CreditCurrency, "products": products(p.AppStoreProducts), "created": p.CreateTime, "by": p.CreatedBy})
	return errs.Wrap(err, "till: write price of pack")
}

// DeletePlan deletes a plan with its prices.
func (s *Store) DeletePlan(ctx context.Context, app, id string) error {
	res, err := s.db.Exec(ctx, `DELETE FROM plans WHERE app_id = @app AND id = @id`, cask.Args{"app": app, "id": id})
	return deleted(res, err, "plan")
}

// DeletePack deletes a pack with its prices.
func (s *Store) DeletePack(ctx context.Context, app, id string) error {
	res, err := s.db.Exec(ctx, `DELETE FROM packs WHERE app_id = @app AND id = @id`, cask.Args{"app": app, "id": id})
	return deleted(res, err, "pack")
}

// PlanUsed reports whether anybody subscribed to a plan, or asked to change to
// it.
func (s *Store) PlanUsed(ctx context.Context, app, id string) (bool, error) {
	used, err := s.db.Get[bool](ctx, `SELECT EXISTS (SELECT 1 FROM subscriptions WHERE app = @app AND plan = @id)
		OR EXISTS (SELECT 1 FROM subscription_changes WHERE app = @app AND plan = @id)`, cask.Args{"app": app, "id": id})
	return used, errs.Wrap(err, "till: read use of plan")
}

// PackUsed reports whether anybody bought a pack.
func (s *Store) PackUsed(ctx context.Context, app, id string) (bool, error) {
	used, err := s.db.Get[bool](ctx, `SELECT EXISTS (SELECT 1 FROM payments WHERE app = @app AND pack = @id)`, cask.Args{"app": app, "id": id})
	return used, errs.Wrap(err, "till: read use of pack")
}

// Resealer opens a sealed text and seals it again if its key is not the current
// one, as *safe.Keyring does.
type Resealer interface {
	ResealStringStrict(sealed, ad string) (string, bool, error)
}

// Reseal seals every secret again that was not sealed with the current key, so
// that the keys before it can go. It returns how many it sealed again, and how
// many it could not open, which stay as they are.
func (s *Store) Reseal(ctx context.Context, keys Resealer) (sealed, lost int, err error) {
	again := func(old, binding, query string, args cask.Args) error {
		if old == "" {
			return nil
		}
		text, stale, err := keys.ResealStringStrict(old, binding)
		if err != nil {
			lost++
			return nil
		}
		if !stale {
			return nil
		}
		// Only over what was read: somebody may have saved another meanwhile.
		args["old"], args["new"] = old, text
		res, err := s.db.Exec(ctx, query, args)
		if err != nil {
			return errs.Wrap(err, "till: seal again")
		}
		n, err := res.RowsAffected()
		sealed += int(n)
		return err
	}
	apps, err := s.apps(ctx)
	if err != nil {
		return 0, 0, errs.Wrap(err, "till: read apps")
	}
	for _, a := range apps {
		if err := again(a.Secrets.Sealed, settings.AppBinding(a.ID), `UPDATE apps SET secrets = @new WHERE app_id = @app AND secrets = @old`,
			cask.Args{"app": a.ID}); err != nil {
			return sealed, lost, err
		}
	}
	versions, err := s.versions(ctx, "", nil)
	if err != nil {
		return sealed, lost, errs.Wrap(err, "till: read versions")
	}
	for _, v := range versions {
		if err := again(v.Sealed, v.Binding(), `UPDATE channel_versions SET secrets = @new WHERE provider = @provider AND version = @version AND secrets = @old`,
			cask.Args{"provider": string(v.Provider), "version": v.Number}); err != nil {
			return sealed, lost, err
		}
	}
	return sealed, lost, nil
}
