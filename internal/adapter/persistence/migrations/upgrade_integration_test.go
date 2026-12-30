//go:build integration

package migrations_test

import (
	"testing"
	"testing/fstest"

	"github.com/luminyra/cask"
	"github.com/luminyra/cask/casktest"
	"github.com/luminyra/till/internal/adapter/persistence/migrations"
)

// TestUpgrade keeps the payment, refund and posted balances of a v0.15.0 database
// across an upgrade and a second startup with no pending migrations.
func TestUpgrade(t *testing.T) {
	ctx := t.Context()
	const name = "0001_init.sql"
	const checksum = "a87a10688125501aab46487acf6eb5a453c54537704812147223be7dca42ea74"
	scripts, err := cask.Migrations(migrations.FS)
	if err != nil {
		t.Fatal(err)
	}
	if len(scripts) == 0 || scripts[0].Name != name || scripts[0].Checksum != checksum {
		t.Fatal("v0.15.0 baseline changed: append a migration instead")
	}
	initial, err := migrations.FS.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	db := casktest.Open(t, "TILL_TEST_DATABASE_URL", fstest.MapFS{name: {Data: initial}})
	if _, err := db.Pool().ExecContext(ctx, `
INSERT INTO payments (id, app, customer, purpose, flow, amount, currency, status, idempotency_key,
                      request_hash, amount_refunded, created_at, updated_at, succeeded_at)
    VALUES ('p1', 'shop', 'ada', 'order', 'payment_intent', 5000, 'USD', 'succeeded', 'order-1',
            'fixture', 1000, now(), now(), now());
INSERT INTO refunds (id, app, payment_id, amount, currency, status, idempotency_key, created_at, updated_at)
    VALUES ('r1', 'shop', 'p1', 1000, 'USD', 'succeeded', 'refund-1', now(), now());
INSERT INTO book_accounts (id, currency, normal, no_overdraft, debits_posted, credits_posted, created_at)
    VALUES ('cash', 'USD', 1, false, 5000, 1000, now()), ('sales', 'USD', 2, false, 1000, 5000, now());`); err != nil {
		t.Fatal(err)
	}
	for start := range 2 {
		if err := db.Migrate(ctx, migrations.FS); err != nil {
			t.Fatal(err)
		}
		var preserved bool
		if err := db.Pool().QueryRowContext(ctx, `
SELECT count(*) = 1 AND
    (SELECT sum(debits_posted) = 6000 AND sum(credits_posted) = 6000
            AND sum(debits_posted - credits_posted) FILTER (WHERE id = 'cash') = 4000
     FROM book_accounts WHERE currency = 'USD')
FROM payments p JOIN refunds r ON r.payment_id = p.id
WHERE p.idempotency_key = 'order-1' AND r.idempotency_key = 'refund-1'
  AND p.amount_refunded = r.amount AND p.amount - r.amount = 4000`).Scan(&preserved); err != nil {
			t.Fatal(err)
		}
		if !preserved {
			t.Fatalf("startup %d lost the payment, refund and posted balances", start+1)
		}
	}
}
