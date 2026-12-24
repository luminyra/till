package usage

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Schema creates the table of a [Postgres] store. Put it in a migration of
// the app's. Charges with a due_at of NULL are done with and may be deleted
// once nobody asks for them, but then their IDs must not come again.
const Schema = `CREATE TABLE IF NOT EXISTS till_charges (
	id         TEXT PRIMARY KEY,
	customer   TEXT NOT NULL,
	currency   TEXT NOT NULL,
	ref        TEXT NOT NULL,
	note       TEXT NOT NULL,
	state      TEXT NOT NULL,
	max        BIGINT NOT NULL,
	cost       BIGINT NOT NULL,
	paid       BIGINT NOT NULL,
	created_at TIMESTAMPTZ NOT NULL,
	ends_at    TIMESTAMPTZ NOT NULL,
	absent_at  TIMESTAMPTZ,
	unknown_at TIMESTAMPTZ,
	due_at     TIMESTAMPTZ,
	attempts   INTEGER NOT NULL,
	error      TEXT NOT NULL,
	version    BIGINT NOT NULL
);
CREATE INDEX IF NOT EXISTS till_charges_due ON till_charges (due_at) WHERE due_at IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS till_charges_ref ON till_charges (ref) WHERE ref <> '' AND state <> 'refused';
`

const columns = "id, customer, currency, ref, note, state, max, cost, paid, created_at, ends_at, absent_at, unknown_at, due_at, attempts, error, version"

// Postgres is a [Store] in a PostgreSQL table, till_charges of the search
// path, as [Schema] creates it. It works through any driver, such as pgx's
// stdlib.
type Postgres struct{ db *sql.DB }

// NewPostgres returns a store in db.
func NewPostgres(db *sql.DB) *Postgres { return &Postgres{db} }

// Add implements [Store].
func (p *Postgres) Add(ctx context.Context, c Charge) error {
	return p.exec(ctx, ErrExists, "INSERT INTO till_charges ("+columns+`)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17) ON CONFLICT DO NOTHING`, c.fields()...)
}

// Get implements [Store].
func (p *Postgres) Get(ctx context.Context, id string) (Charge, error) {
	c, err := scan(p.db.QueryRowContext(ctx, "SELECT "+columns+" FROM till_charges WHERE id = $1", id))
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return c, err
}

// Save implements [Store].
func (p *Postgres) Save(ctx context.Context, c Charge) error {
	return p.exec(ctx, ErrStale, "UPDATE till_charges SET ("+columns+`) =
($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17::bigint + 1) WHERE id = $1 AND version = $17`, c.fields()...)
}

// Claim implements [Store].
func (p *Postgres) Claim(ctx context.Context, now, until time.Time, limit int) ([]Charge, error) {
	rows, err := p.db.QueryContext(ctx, `UPDATE till_charges SET due_at = $2, version = version + 1 WHERE id IN (
	SELECT id FROM till_charges WHERE due_at <= $1 ORDER BY due_at LIMIT $3 FOR UPDATE SKIP LOCKED
) RETURNING `+columns, now, until, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var due []Charge
	for rows.Next() {
		c, err := scan(rows)
		if err != nil {
			return nil, err
		}
		due = append(due, c)
	}
	return due, rows.Err()
}

// exec runs a statement that changes one row, and returns none when it
// changed no row, or ErrExists when another charge has the Ref.
func (p *Postgres) exec(ctx context.Context, none error, query string, args ...any) error {
	res, err := p.db.ExecContext(ctx, query, args...)
	// pgx and lib/pq both tell the code this way: 23505 is unique_violation.
	var pg interface{ SQLState() string }
	if errors.As(err, &pg) && pg.SQLState() == "23505" {
		return ErrExists
	}
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		err = none
	}
	return err
}

// fields are the values of columns.
func (c Charge) fields() []any {
	return []any{c.ID, c.Customer, c.Currency, c.Ref, c.Note, string(c.State), c.Max, c.Cost, c.Paid, c.CreatedAt, c.EndsAt,
		null(c.AbsentAt), null(c.UnknownAt), null(c.DueAt), c.Attempts, c.Error, c.Version}
}

func null(t time.Time) sql.NullTime { return sql.NullTime{Time: t, Valid: !t.IsZero()} }

func scan(row interface{ Scan(...any) error }) (Charge, error) {
	var c Charge
	var absent, unknown, due sql.NullTime
	err := row.Scan(&c.ID, &c.Customer, &c.Currency, &c.Ref, &c.Note, &c.State, &c.Max, &c.Cost, &c.Paid, &c.CreatedAt, &c.EndsAt,
		&absent, &unknown, &due, &c.Attempts, &c.Error, &c.Version)
	c.AbsentAt, c.UnknownAt, c.DueAt = absent.Time, unknown.Time, due.Time
	return c, err
}
