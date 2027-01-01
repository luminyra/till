package persistence

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/luminyra/cask"
	"github.com/luminyra/conf/stored"
	"github.com/luminyra/errs"
	"github.com/luminyra/till/internal/application/payments"
	"github.com/luminyra/till/internal/application/settings"
	"github.com/luminyra/till/internal/domain"
)

var (
	_ settings.Store    = (*Store)(nil)
	_ settings.TestData = (*Store)(nil)
)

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
		if out.Packs, err = s.packs(ctx); err != nil {
			return err
		}
		out.Rules, err = s.rules(ctx)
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

// lenient is a JSON column that does not fail the statement when it holds
// something else than a T: what cannot be read is a matter of its row alone.
type lenient[T any] struct {
	V   T
	Err error
}

// Scan reads the column.
func (l *lenient[T]) Scan(src any) error {
	var v cask.JSON[T]
	if err := v.Scan(src); err != nil {
		*l = lenient[T]{Err: settings.ErrUnreadable} // err may quote what is there.
		return nil
	}
	*l = lenient[T]{V: v.V}
	return nil
}

type channelRow struct {
	Provider  string    `db:"provider"`
	Enabled   bool      `db:"enabled"`
	Live      int       `db:"live"`
	Latest    int       `db:"latest"`
	Revision  int64     `db:"revision"`
	CreatedAt time.Time `db:"created_at"`
	UpdatedAt time.Time `db:"updated_at"`

	Settings  lenient[map[string]string] `db:"settings"`
	Secrets   string                     `db:"secrets"`
	Hints     lenient[map[string]string] `db:"hints"`
	VersionAt time.Time                  `db:"version_at"`
	VersionBy string                     `db:"version_by"`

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
		CreateTime: r.CreatedAt.UTC(), UpdateTime: r.UpdatedAt.UTC(), Err: cmp.Or(r.Settings.Err, r.Hints.Err),
		Version: settings.Version{Provider: p, Number: r.Live, Values: stored.Values{Plain: r.Settings.V, Sealed: r.Secrets, Hints: r.Hints.V},
			CreateTime: r.VersionAt.UTC(), CreatedBy: r.VersionBy},
		Account: settings.Account{Provider: p, Used: r.Used, BoundAt: deref(r.BoundAt),
			ProviderAccount: domain.ProviderAccount{ID: r.Account, Name: r.AccountName, Live: r.IsLive, Simulated: r.Simulated}},
	}
}

func (s *Store) channels(ctx context.Context) ([]settings.Configured, error) {
	rows, err := s.db.List[channelRow](ctx, `SELECT c.provider, c.enabled, c.live, c.latest, c.revision, c.created_at, c.updated_at,
			COALESCE(v.settings, '{}') AS settings, COALESCE(v.secrets, '') AS secrets, COALESCE(v.hints, '{}') AS hints,
			COALESCE(v.created_at, c.updated_at) AS version_at, COALESCE(v.created_by, '') AS version_by,
			COALESCE(a.account, '') AS account, COALESCE(a.name, '') AS account_name, COALESCE(a.live, false) AS account_live,
			COALESCE(a.simulated, false) AS simulated, COALESCE(a.used, false) AS used, a.bound_at
		FROM channels c LEFT JOIN channel_versions v ON v.provider = c.provider AND v.version = c.live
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
	Provider  string                     `db:"provider"`
	Version   int                        `db:"version"`
	Settings  lenient[map[string]string] `db:"settings"`
	Secrets   string                     `db:"secrets"`
	Hints     lenient[map[string]string] `db:"hints"`
	CreatedAt time.Time                  `db:"created_at"`
	CreatedBy string                     `db:"created_by"`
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

// present is the advisory lock that a till that serves shares, and that who
// empties its tables holds alone. It is of the schema, as a database may have
// several tills.
const present = `hashtextextended('till serves:' || current_schema(), 0)`

// Present takes the lock of a till that serves, for as long as conn is open. It
// waits for who empties the tables.
func Present(ctx context.Context, conn *sql.Conn) error {
	_, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock_shared(`+present+`)`)
	return errs.Wrap(err, "till: say that till serves")
}

// Absent reports whether no till serves, and has those that start wait until the
// transaction of ctx ends.
func (s *Store) Absent(ctx context.Context) (bool, error) {
	ok, err := s.db.Get[bool](ctx, `SELECT pg_try_advisory_xact_lock(`+present+`)`)
	return ok, errs.Wrap(err, "till: look for a till that serves")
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

// SaveAccount stores the account of a provider, which takes the key that till
// has for it.
func (s *Store) SaveAccount(ctx context.Context, a settings.Account) error {
	_, err := s.db.Exec(ctx, `INSERT INTO provider_accounts (provider, account, live, simulated, name, used, bound_at)
		VALUES (@provider, @account, @live, @simulated, @name, @used, @at)
		ON CONFLICT (provider) DO UPDATE SET account = EXCLUDED.account, live = EXCLUDED.live, simulated = EXCLUDED.simulated,
			name = EXCLUDED.name, used = EXCLUDED.used, bound_at = EXCLUDED.bound_at, refused_since = NULL, refused_at = NULL, refused_version = 0`,
		cask.Args{"provider": string(a.Provider), "account": a.ID, "live": a.Live, "simulated": a.Simulated, "name": a.Name, "used": a.Used, "at": a.BoundAt})
	return errs.Wrap(err, "till: write account")
}

// KeyRefused notes at now that a provider refused the key of a version of its
// settings, if that is the live one. It goes on from an earlier refusal that was
// heard after since.
func (s *Store) KeyRefused(ctx context.Context, p domain.Provider, version int, now, since time.Time) error {
	_, err := s.db.Exec(ctx, `UPDATE provider_accounts a SET refused_at = @now, refused_version = @version,
			refused_since = CASE WHEN refused_version = @version AND refused_at > @since THEN refused_since ELSE @now END
		FROM channels c WHERE a.provider = @provider AND c.provider = a.provider AND c.live = @version`,
		cask.Args{"provider": string(p), "version": version, "now": now, "since": since})
	return errs.Wrap(err, "till: note refused key")
}

// Refusals lists the providers whose last refusal of the live key was heard
// after since.
func (s *Store) Refusals(ctx context.Context, since time.Time) ([]payments.Refusal, error) {
	list, err := s.db.List[payments.Refusal](ctx, `SELECT a.provider, a.refused_since,
			(SELECT count(*) FROM payments p WHERE p.provider = a.provider AND p.status NOT IN ('succeeded', 'canceled')) AS payments,
			(SELECT count(*) FROM refunds r JOIN payments p ON p.id = r.payment_id WHERE p.provider = a.provider AND r.status = 'pending') AS refunds,
			(SELECT count(*) FROM subscriptions s WHERE s.provider = a.provider AND s.status IN ('pending', 'incomplete', 'past_due')) AS subscriptions
		FROM provider_accounts a JOIN channels c ON c.provider = a.provider AND c.live = a.refused_version
		WHERE a.refused_at > @since ORDER BY a.provider`, cask.Args{"since": since})
	return list, errs.Wrap(err, "till: read refused keys")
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
// Stripe, and those that are prepaid by "plan:" and the plan.
func (s *Store) Billed(ctx context.Context, app string) (map[string]int64, error) {
	rows, err := s.db.List[struct {
		Price string `db:"stripe_price"`
		Count int64  `db:"n"`
	}](ctx, `SELECT CASE WHEN provider IN ('alipay', 'wechatpay') THEN 'plan:' || plan ELSE stripe_price END AS stripe_price, count(*) AS n FROM subscriptions
		WHERE app = @app AND (stripe_price <> '' OR provider IN ('alipay', 'wechatpay')) AND status NOT IN ('canceled', 'incomplete_expired') GROUP BY 1`, cask.Args{"app": app})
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
	"book_accounts", "book_transfers", "book_entries", "till_events", "till_events_dedup", "till_webhooks", "till_webhooks_leases",
	"simulated_trades", "simulated_refunds"}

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

// Samples returns the last payment that succeeded with a provider, and of
// Stripe, which knows them for good, the first too, the last subscription and the
// last customer: what the provider has to know if till's payments are at the
// account that it is asked with.
func (s *Store) Samples(ctx context.Context, p domain.Provider) ([]settings.Sample, error) {
	list, err := s.db.List[settings.Sample](ctx, `SELECT * FROM (
			(SELECT id, app, stripe_payment_intent, provider_trade, '' AS stripe_subscription, '' AS stripe_customer FROM payments
				WHERE provider = @provider AND provider = 'stripe' AND status = 'succeeded' AND stripe_payment_intent <> ''
				ORDER BY created_at LIMIT 1)
			UNION
			(SELECT id, app, stripe_payment_intent, provider_trade, '', '' FROM payments
				WHERE provider = @provider AND status = 'succeeded' AND (provider <> 'stripe' OR stripe_payment_intent <> '')
				ORDER BY created_at DESC LIMIT 1)
			UNION
			(SELECT id, app, '', '', stripe_subscription, '' FROM subscriptions
				WHERE provider = @provider AND stripe_subscription <> '' ORDER BY created_at DESC LIMIT 1)
			UNION
			(SELECT customer, app, '', '', '', stripe_customer FROM stripe_customers
				WHERE @provider = 'stripe' ORDER BY created_at DESC LIMIT 1)
		) AS samples`, cask.Args{"provider": string(p)})
	return list, errs.Wrap(err, "till: read samples")
}

// UseAccount notes, in the transaction of ctx, that something is recorded at
// the account that a provider was called with, of the same mode: the test mode
// and the live mode of a Stripe account have the same ID. It fails with
// domain.ErrProviderUnavailable when the provider is set up with another one by
// now: the caller works with settings from before the change.
func (s *Store) UseAccount(ctx context.Context, p domain.Provider, account domain.ProviderAccount) error {
	args := cask.Args{"provider": string(p), "account": account.ID, "live": account.Live, "simulated": account.Simulated, "lock": accountsLock}
	if _, err := s.db.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(@lock::bigint)`, args); err != nil {
		return errs.Wrap(err, "till: lock accounts")
	}
	used, err := s.db.Get[bool](ctx, `SELECT used FROM provider_accounts
		WHERE provider = @provider AND account = @account AND live = @live AND simulated = @simulated`, args)
	if errors.Is(err, cask.ErrNotFound) {
		return domain.Fail(domain.ErrProviderUnavailable, "", "%s is not set up with account %s (live %v) any more", p, account.ID, account.Live)
	}
	if err != nil || used {
		return errs.Wrap(err, "till: read account")
	}
	_, err = s.db.Exec(ctx, `UPDATE provider_accounts SET used = true WHERE provider = @provider AND NOT used`, args)
	return errs.Wrap(err, "till: use account")
}

type appRow struct {
	ID        string                        `db:"app_id"`
	Enabled   bool                          `db:"enabled"`
	Settings  lenient[settings.AppSettings] `db:"settings"`
	Secrets   string                        `db:"secrets"`
	Hints     lenient[map[string]string]    `db:"hints"`
	Revision  int64                         `db:"revision"`
	CreatedAt time.Time                     `db:"created_at"`
	UpdatedAt time.Time                     `db:"updated_at"`
}

func (r appRow) app() settings.App {
	return settings.App{ID: r.ID, Enabled: r.Enabled, AppSettings: r.Settings.V, Secrets: stored.Values{Sealed: r.Secrets, Hints: r.Hints.V},
		Revision: r.Revision, CreateTime: r.CreatedAt.UTC(), UpdateTime: r.UpdatedAt.UTC(), Err: cmp.Or(r.Settings.Err, r.Hints.Err)}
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

// TurnOffApp turns an app off, whatever its settings are.
func (s *Store) TurnOffApp(ctx context.Context, id string, at time.Time) error {
	_, err := s.db.Exec(ctx, `UPDATE apps SET enabled = false, revision = revision + 1, updated_at = @at WHERE app_id = @app`, cask.Args{"app": id, "at": at})
	return errs.Wrap(err, "till: turn off app")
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
	App           string            `db:"app_id"`
	Plan          string            `db:"plan_id"`
	Version       int               `db:"version"`
	StripePrice   string            `db:"stripe_price"`
	Amount        int64             `db:"amount"`
	Currency      string            `db:"currency"`
	Interval      string            `db:"bill_interval"`
	IntervalCount int               `db:"interval_count"`
	Products      lenient[[]string] `db:"app_store_products"`
	CreatedAt     time.Time         `db:"created_at"`
	CreatedBy     string            `db:"created_by"`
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
			CreateTime: p.CreatedAt.UTC(), CreatedBy: p.CreatedBy, Err: p.Products.Err})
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
	App            string            `db:"app_id"`
	Pack           string            `db:"pack_id"`
	Version        int               `db:"version"`
	Amount         int64             `db:"amount"`
	Currency       string            `db:"currency"`
	Credit         int64             `db:"credit"`
	CreditCurrency string            `db:"credit_currency"`
	Products       lenient[[]string] `db:"app_store_products"`
	CreatedAt      time.Time         `db:"created_at"`
	CreatedBy      string            `db:"created_by"`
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
			Credit: p.Credit, CreditCurrency: p.CreditCurrency, AppStoreProducts: p.Products.V, CreateTime: p.CreatedAt.UTC(), CreatedBy: p.CreatedBy, Err: p.Products.Err})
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
		OR EXISTS (SELECT 1 FROM subscription_changes WHERE app = @app AND plan = @id)
		OR EXISTS (SELECT 1 FROM invoices WHERE app = @app AND plan = @id)`, cask.Args{"app": app, "id": id})
	return used, errs.Wrap(err, "till: read use of plan")
}

// PackUsed reports whether anybody bought a pack.
func (s *Store) PackUsed(ctx context.Context, app, id string) (bool, error) {
	used, err := s.db.Get[bool](ctx, `SELECT EXISTS (SELECT 1 FROM payments WHERE app = @app AND pack = @id)`, cask.Args{"app": app, "id": id})
	return used, errs.Wrap(err, "till: read use of pack")
}

// Reseal seals every secret again that was not sealed with the current key, so
// that the keys before it can go. It returns how many it sealed again, and how
// many it could not open, which stay as they are.
func (s *Store) Reseal(ctx context.Context, keys stored.Resealer) (sealed, lost int, err error) {
	again := func(old stored.Values, binding, query string, args cask.Args) error {
		text, stale, err := old.Reseal(keys, binding)
		if err != nil {
			lost++
			return nil
		}
		if !stale {
			return nil
		}
		// Only over what was read: somebody may have saved another meanwhile.
		args["old"], args["new"] = old.Sealed, text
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
		if err := again(a.Secrets, settings.AppBinding(a.ID), `UPDATE apps SET secrets = @new WHERE app_id = @app AND secrets = @old`,
			cask.Args{"app": a.ID}); err != nil {
			return sealed, lost, err
		}
	}
	versions, err := s.versions(ctx, "", nil)
	if err != nil {
		return sealed, lost, errs.Wrap(err, "till: read versions")
	}
	for _, v := range versions {
		if err := again(v.Values, v.Binding(), `UPDATE channel_versions SET secrets = @new WHERE provider = @provider AND version = @version AND secrets = @old`,
			cask.Args{"provider": string(v.Provider), "version": v.Number}); err != nil {
			return sealed, lost, err
		}
	}
	return sealed, lost, nil
}
