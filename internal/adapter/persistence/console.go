package persistence

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"strconv"
	"strings"
	"time"

	"github.com/luminyra/cask"
	"github.com/luminyra/errs"
	"github.com/luminyra/till/internal/application/payments"
	"github.com/luminyra/till/internal/domain"
)

// What the console reads: lists over every app, totals, and the ledger.
// Everything here only reads.

// where collects the conditions of a query and their arguments.
type where struct {
	conds []string
	args  cask.Args
}

func (w *where) add(cond string, args cask.Args) {
	w.conds = append(w.conds, cond)
	w.set(args)
}

func (w *where) set(args cask.Args) {
	if w.args == nil {
		w.args = cask.Args{}
	}
	maps.Copy(w.args, args)
}

// eq keeps the rows whose column is value, when there is a value.
func (w *where) eq(column, value string) {
	if value != "" {
		w.add(column+` = @`+column, cask.Args{column: value})
	}
}

// between keeps the rows whose column is in [from, to); a zero time is no
// bound.
func (w *where) between(column string, from, to time.Time) {
	if !from.IsZero() {
		w.add(column+` >= @from`, cask.Args{"from": from})
	}
	if !to.IsZero() {
		w.add(column+` < @to`, cask.Args{"to": to})
	}
}

func (w *where) before(b payments.Before) {
	if b.ID != "" {
		w.add(`(created_at, id) < (@before_time, @before_id)`, cask.Args{"before_time": b.Time, "before_id": b.ID})
	}
}

func (w *where) sql() string {
	if len(w.conds) == 0 {
		return ""
	}
	return ` WHERE ` + strings.Join(w.conds, ` AND `)
}

func (w *where) limit(n int) string {
	w.set(cask.Args{"limit": n})
	return ` LIMIT @limit`
}

// SearchPayments lists payments, newest first.
func (s *Store) SearchPayments(ctx context.Context, q payments.PaymentSearch) ([]domain.Payment, error) {
	var w where
	if q.Text != "" {
		// A branch each, so that each uses its index.
		w.add(`id IN (SELECT id FROM payments WHERE id = @text
			UNION ALL SELECT id FROM payments WHERE customer = @text
			UNION ALL SELECT id FROM payments WHERE reference = @text AND reference <> ''
			UNION ALL SELECT id FROM payments WHERE stripe_payment_intent = @text AND stripe_payment_intent <> ''
			UNION ALL SELECT id FROM payments WHERE stripe_checkout_session = @text AND stripe_checkout_session <> ''
			UNION ALL SELECT id FROM payments WHERE stripe_charge = @text AND stripe_charge <> ''
			UNION ALL SELECT id FROM payments WHERE provider_trade = @text AND provider_trade <> ''
			UNION ALL SELECT payment_id FROM refunds WHERE id = @text
			UNION ALL SELECT payment_id FROM refunds WHERE stripe_refund = @text AND stripe_refund <> ''
			UNION ALL SELECT payment_id FROM disputes WHERE id = @text)`, cask.Args{"text": q.Text})
	}
	w.eq("app", q.App)
	w.eq("customer", q.Customer)
	w.eq("status", q.Status)
	w.eq("provider", q.Provider)
	w.eq("currency", q.Currency)
	if q.Disputed {
		w.add(`disputed`, nil)
	}
	w.between("created_at", q.From, q.To)
	w.before(q.Before)
	return s.payments(ctx, `SELECT `+paymentColumns+` FROM payments`+w.sql()+` ORDER BY created_at DESC, id DESC`+w.limit(q.Limit), w.args)
}

// SearchSubscriptions lists subscriptions, newest first.
func (s *Store) SearchSubscriptions(ctx context.Context, q payments.SubscriptionSearch) ([]domain.Subscription, error) {
	var w where
	if q.Text != "" {
		w.add(`(id = @text OR customer = @text OR reference = @text OR stripe_subscription = @text OR app_store_original = @text)`, cask.Args{"text": q.Text})
	}
	w.eq("app", q.App)
	w.eq("status", q.Status)
	w.eq("plan", q.Plan)
	w.before(q.Before)
	return s.subscriptions(ctx, `SELECT `+subscriptionColumns+` FROM subscriptions`+w.sql()+` ORDER BY created_at DESC, id DESC`+w.limit(q.Limit), w.args)
}

// Totals adds up the payments that succeeded and the refunds made in [from,
// to), by currency and provider, of an app or of all.
func (s *Store) Totals(ctx context.Context, app string, from, to time.Time) ([]payments.Total, error) {
	rows, err := s.db.List[payments.Total](ctx, `SELECT currency, provider, CAST(SUM(payments) AS BIGINT) AS payments,
		CAST(SUM(amount) AS BIGINT) AS amount, CAST(SUM(fees) AS BIGINT) AS fees, CAST(SUM(refunds) AS BIGINT) AS refunds,
		CAST(SUM(refunded) AS BIGINT) AS refunded FROM (
			SELECT currency, provider, 1 AS payments, amount, fee AS fees, 0 AS refunds, 0 AS refunded FROM payments
			WHERE succeeded_at >= @from AND succeeded_at < @to AND (@app = '' OR app = @app)
			UNION ALL
			SELECT r.currency, p.provider, 0, 0, 0, 1, r.amount FROM refunds r JOIN payments p ON p.id = r.payment_id
			WHERE r.status = 'succeeded' AND r.updated_at >= @from AND r.updated_at < @to AND (@app = '' OR r.app = @app)
		) AS moved GROUP BY currency, provider ORDER BY currency, provider`, cask.Args{"app": app, "from": from, "to": to})
	return rows, errs.Wrap(err, "till: add up payments")
}

// DailyTotals adds up as Totals does, by day and currency. Days without any
// are left out.
func (s *Store) DailyTotals(ctx context.Context, app string, from, to time.Time) ([]payments.DayTotal, error) {
	rows, err := s.db.List[payments.DayTotal](ctx, `SELECT day, currency, CAST(SUM(payments) AS BIGINT) AS payments,
		CAST(SUM(amount) AS BIGINT) AS amount, CAST(SUM(refunded) AS BIGINT) AS refunded FROM (
			SELECT CAST(succeeded_at AT TIME ZONE 'UTC' AS DATE) AS day, currency, 1 AS payments, amount, 0 AS refunded FROM payments
			WHERE succeeded_at >= @from AND succeeded_at < @to AND (@app = '' OR app = @app)
			UNION ALL
			SELECT CAST(updated_at AT TIME ZONE 'UTC' AS DATE), currency, 0, 0, amount FROM refunds
			WHERE status = 'succeeded' AND updated_at >= @from AND updated_at < @to AND (@app = '' OR app = @app)
		) AS moved GROUP BY day, currency ORDER BY day, currency`, cask.Args{"app": app, "from": from, "to": to})
	return rows, errs.Wrap(err, "till: add up days")
}

// secondCharges selects the payments that a second subscription charged, by the
// index payments_second, with what is left to refund. One that is being refunded is not among them, nor one
// that the customer's bank took back, or may.
const secondCharges = `SELECT id, app, customer, currency, succeeded_at, left_over FROM (
		SELECT p.id, p.app, p.customer, p.currency, p.succeeded_at, p.amount - p.amount_refunded
			- (SELECT COALESCE(SUM(r.amount), 0) FROM refunds r WHERE r.payment_id = p.id AND r.status = 'pending') AS left_over
		FROM payments p WHERE p.purpose = 'subscription' AND p.status = 'succeeded' AND p.metadata ? '` + domain.SecondSubscription + `'
			AND (@app = '' OR p.app = @app)
			AND NOT EXISTS (SELECT 1 FROM disputes d WHERE d.payment_id = p.id AND d.status IN ('needs_response', 'under_review', 'lost'))
	) AS second WHERE left_over > 0`

// SecondCharges returns the payments that a second subscription charged and that
// wait to be refunded, of an app or of all, the oldest first.
func (s *Store) SecondCharges(ctx context.Context, app string, limit int) ([]payments.SecondCharge, error) {
	list, err := s.db.List[payments.SecondCharge](ctx, secondCharges+` ORDER BY succeeded_at, id LIMIT @limit`, cask.Args{"app": app, "limit": limit})
	return list, errs.Wrap(err, "till: read second charges")
}

// disputeSoon is how long before its evidence is due a dispute counts as due
// soon.
const disputeSoon = 72 * time.Hour

// Attention counts the open disputes, the refunds pending, the subscriptions
// whose payment is overdue and the deleted customers who wait for a person, of an
// app or of all.
func (s *Store) Attention(ctx context.Context, app string, now time.Time) (payments.Attention, error) {
	a, err := s.db.Get[payments.Attention](ctx, `SELECT
		(SELECT COUNT(*) FROM disputes WHERE status NOT IN ('won', 'lost', 'warning_closed', 'prevented') AND (@app = '' OR app = @app)) AS open_disputes,
		(SELECT COUNT(*) FROM refunds WHERE status = 'pending' AND (@app = '' OR app = @app)) AS pending_refunds,
		(SELECT COUNT(*) FROM subscriptions WHERE status IN ('past_due', 'unpaid') AND (@app = '' OR app = @app)) AS past_due,
		(SELECT COUNT(*) FROM subscriptions WHERE status = 'unpaid' AND (@app = '' OR app = @app)) AS unpaid,
		(SELECT COUNT(*) FROM disputes WHERE status IN ('needs_response', 'warning_needs_response')
			AND due_at > @now AND due_at < @soon AND (@app = '' OR app = @app)) AS disputes_due,
		(SELECT COUNT(*) FROM customer_closures WHERE settled_at IS NULL AND review_since IS NOT NULL AND (@app = '' OR app = @app)) AS closures,
		(SELECT COUNT(*) FROM (`+secondCharges+`) AS due) AS refunds_due`,
		cask.Args{"app": app, "now": now, "soon": now.Add(disputeSoon)})
	return a, errs.Wrap(err, "till: count what is open")
}

// The balance of an account: a debit account, 1, grows with debits, a
// credit account, 2, with credits. What is held is what pending transfers
// may take.
const accountColumns = `id, currency, normal,
	CASE WHEN normal = 1 THEN debits_posted - credits_posted ELSE credits_posted - debits_posted END AS balance,
	CASE WHEN normal = 1 THEN credits_pending ELSE debits_pending END AS held, created_at`

// LedgerAccounts lists the merchant's accounts by currency, without the
// customers'.
func (s *Store) LedgerAccounts(ctx context.Context) ([]payments.LedgerAccount, error) {
	rows, err := s.db.List[payments.LedgerAccount](ctx, `SELECT `+accountColumns+` FROM book_accounts WHERE NOT no_overdraft ORDER BY currency, id`)
	return rows, errs.Wrap(err, "till: list ledger accounts")
}

// CreditTotals adds up the customers' credit by currency.
func (s *Store) CreditTotals(ctx context.Context) ([]payments.CreditTotal, error) {
	rows, err := s.db.List[payments.CreditTotal](ctx, `SELECT currency, COUNT(*) AS accounts,
		CAST(SUM(credits_posted - debits_posted) AS BIGINT) AS balance, CAST(SUM(debits_pending) AS BIGINT) AS held
		FROM book_accounts WHERE no_overdraft GROUP BY currency ORDER BY currency`)
	return rows, errs.Wrap(err, "till: add up credit")
}

// CreditAccounts lists the customers' credit accounts whose ID starts with
// one of prefixes, or all of them, in the order of their IDs after after.
func (s *Store) CreditAccounts(ctx context.Context, prefixes []string, currency, after string, limit int) ([]payments.LedgerAccount, error) {
	var w where
	w.add(`no_overdraft`, nil)
	if len(prefixes) > 0 {
		likes := make([]string, len(prefixes))
		for i, p := range prefixes {
			name := "prefix" + strconv.Itoa(i)
			likes[i] = `id LIKE @` + name
			w.set(cask.Args{name: likeEscaper.Replace(p) + "%"})
		}
		w.add(`(`+strings.Join(likes, ` OR `)+`)`, nil)
	}
	w.eq("currency", currency)
	if after != "" {
		w.add(`id > @after`, cask.Args{"after": after})
	}
	rows, err := s.db.List[payments.LedgerAccount](ctx, `SELECT `+accountColumns+` FROM book_accounts`+w.sql()+` ORDER BY id`+w.limit(limit), w.args)
	return rows, errs.Wrap(err, "till: list credit accounts")
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// LedgerEntries lists the entries of an account, newest first, before the
// one with Seq before when it is positive.
func (s *Store) LedgerEntries(ctx context.Context, account string, before int64, limit int) ([]payments.LedgerEntry, error) {
	rows, err := s.db.List[payments.LedgerEntry](ctx, `SELECT e.seq, e.transfer, e.code, t.debit_account, t.credit_account, e.side, a.normal,
		e.amount, e.balance, COALESCE(t.metadata->>'payment', '') AS payment,
		COALESCE(t.metadata->>'description', t.metadata->>'reason', t.metadata->>'type', '') AS note, e.created_at
		FROM book_entries e JOIN book_transfers t ON t.id = e.transfer JOIN book_accounts a ON a.id = e.account
		WHERE e.account = @account AND (@before = 0 OR e.seq < @before) ORDER BY e.seq DESC LIMIT @limit`,
		cask.Args{"account": account, "before": max(before, 0), "limit": limit})
	return rows, errs.Wrap(err, "till: list ledger entries")
}

// PaymentTransfers lists the ledger's transfers of a payment and its
// refunds, in order.
func (s *Store) PaymentTransfers(ctx context.Context, payment string) ([]payments.LedgerTransfer, error) {
	rows, err := s.db.List[payments.LedgerTransfer](ctx, `SELECT id, debit_account, credit_account, amount, currency, code, state, created_at
		FROM book_transfers WHERE metadata->>'payment' = @payment AND metadata->>'payment' IS NOT NULL ORDER BY seq`,
		cask.Args{"payment": payment})
	return rows, errs.Wrap(err, "till: list transfers of payment")
}

type reconciledDayRow struct {
	Day          time.Time  `db:"day"`
	Status       string     `db:"status"`
	Transactions int        `db:"transactions"`
	Matched      int        `db:"matched"`
	Posted       int        `db:"posted"`
	Problems     string     `db:"problems"`
	RanAt        *time.Time `db:"ran_at"`
	Outcome      string     `db:"outcome"`
	RunAt        *time.Time `db:"run_at"`
	Error        string     `db:"error"`
}

// ReconciledDays lists the days, newest first, before before unless it is
// zero.
func (s *Store) ReconciledDays(ctx context.Context, before time.Time, limit int) ([]payments.ReconciledDay, error) {
	until := `9999-12-31`
	if !before.IsZero() {
		until = before.Format(time.DateOnly)
	}
	return s.reconciledDays(ctx, `day < CAST(@until AS DATE)`, cask.Args{"until": until, "limit": limit})
}

// ReconciledDay returns a day; one never reconciled nor asked for has
// neither RanAt nor Run.
func (s *Store) ReconciledDay(ctx context.Context, day time.Time) (payments.ReconciledDay, error) {
	rows, err := s.reconciledDays(ctx, `day = CAST(@day AS DATE)`, cask.Args{"day": day.Format(time.DateOnly), "limit": 1})
	if err != nil || len(rows) == 0 {
		return payments.ReconciledDay{Day: day, Problems: []payments.Problem{}}, err
	}
	return rows[0], nil
}

func (s *Store) reconciledDays(ctx context.Context, cond string, args cask.Args) ([]payments.ReconciledDay, error) {
	args["resource"], args["action"] = payments.ReconcileResource, payments.ReconcileAction
	rows, err := s.db.List[reconciledDayRow](ctx, `WITH runs AS (
			SELECT DISTINCT ON (resource_id) CAST(resource_id AS DATE) AS day, outcome, occurred_at, attrs->>'error' AS error FROM wake_events
			WHERE resource_type = @resource AND action = @action ORDER BY resource_id, occurred_at DESC, id DESC
		) SELECT day, COALESCE(r.status, '') AS status, COALESCE(r.transactions, 0) AS transactions, COALESCE(r.matched, 0) AS matched,
		COALESCE(r.posted, 0) AS posted, COALESCE(CAST(r.problems AS TEXT), '[]') AS problems, r.ran_at,
		COALESCE(runs.outcome, '') AS outcome, runs.occurred_at AS run_at, COALESCE(runs.error, '') AS error
		FROM reconciliations r FULL JOIN runs USING (day) WHERE `+cond+` ORDER BY day DESC LIMIT @limit`, args)
	if err != nil {
		return nil, errs.Wrap(err, "till: list reconciled days")
	}
	out := make([]payments.ReconciledDay, len(rows))
	for i, r := range rows {
		var problems []payments.Problem
		if err := json.Unmarshal([]byte(cmp.Or(r.Problems, "[]")), &problems); err != nil {
			return nil, errs.Wrap(err, "till: read problems")
		}
		out[i] = payments.ReconciledDay{Day: r.Day.UTC(), Status: r.Status, Transactions: r.Transactions,
			Matched: r.Matched, Posted: r.Posted, Problems: problems, RanAt: deref(r.RanAt)}
		if r.Outcome != "" {
			out[i].Run = &payments.ReconcileRun{Outcome: r.Outcome, At: deref(r.RunAt), Error: r.Error}
		}
	}
	return out, nil
}

// LockReconcile serializes the requests to reconcile a day until the
// transaction of ctx ends.
func (s *Store) LockReconcile(ctx context.Context, day time.Time) error {
	_, err := s.db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended(@day, 7412))`, cask.Args{"day": day.Format(time.DateOnly)})
	return errs.Wrap(err, "till: lock reconciliation")
}
