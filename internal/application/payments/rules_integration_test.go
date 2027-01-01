//go:build integration

package payments_test

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/luminyra/cask"
	"github.com/luminyra/till/internal/adapter/stripe/stripetest"
	"github.com/luminyra/till/internal/application/payments"
	"github.com/luminyra/till/internal/domain"
)

// A currency that is no longer taken is so for new payments alone. Those there
// are go on: their notifications, refunds and reconciliation.
func TestCurrencyNoLongerTaken(t *testing.T) {
	o := newOperated(t)
	open, paid := o.order(backend, "k1", 1000), o.paid(backend, "k2", 2000)
	o.change(func(in *payments.Settings, _ *payments.App) { in.Rules.Currencies = []string{"EUR"} })

	_, err := o.svc.CreatePayment(o.ctx, backend, domain.PaymentRequest{Customer: "alice", Purpose: domain.Order, Amount: 500,
		Currency: "usd", IdempotencyKey: "k3", Description: "Order k3"})
	wantErr(t, "a new payment", err, domain.ErrInvalid)
	// Asked again under its key, it is the one before.
	want(t, "the payment of k1", o.order(backend, "k1", 1000).ID(), open.ID())

	o.fake.Pay(open.StripePaymentIntent, stripetest.CardVisa)
	o.deliver("payment_intent.succeeded", open.StripePaymentIntent)
	want(t, "status", o.payment(open.ID()).Status, domain.Succeeded)
	if _, err := o.svc.RefundPayment(o.ctx, backend, payments.RefundRequest{PaymentID: paid.ID(), Amount: 700, IdempotencyKey: "r1"}); err != nil {
		t.Fatalf("refund: %v", err)
	}
	want(t, "refunded", o.payment(paid.ID()).AmountRefunded, int64(700))

	day := o.clock.Now()
	o.clock.Add(24 * time.Hour)
	r, err := o.svc.Reconcile(o.ctx, day)
	if err != nil || len(r.Problems) != 0 || r.Matched == 0 {
		t.Fatalf("reconciled %+v, %v", r, err)
	}
}

type daily struct{ *operated }

func newDaily(t *testing.T, at string, days int) *daily {
	d := &daily{newOperated(t)}
	d.set(at, days)
	return d
}

func (d *daily) set(at string, days int) {
	d.change(func(in *payments.Settings, _ *payments.App) { in.Rules.ReconcileAt, in.Rules.ReconcileDays = at, days })
}

// at sets the clock to a time in December 2026.
func (d *daily) at(day, hour, minute int) {
	d.clock.Set(time.Date(2026, 12, day, hour, minute, 0, 0, time.UTC))
}

// ran runs the job as its minute comes, and returns how many days it reconciled.
func (d *daily) ran() int {
	d.t.Helper()
	if err := d.svc.ReconcileDaily(d.ctx); err != nil {
		d.t.Fatal(err)
	}
	n, err := d.db.Get[int64](d.ctx, `SELECT count(*) FROM reconciliations WHERE ran_at = @at`, cask.Args{"at": d.clock.Now()})
	if err != nil {
		d.t.Fatal(err)
	}
	return int(n)
}

func (d *daily) next(want time.Time) {
	d.t.Helper()
	if got, err := d.svc.NextReconcile(d.ctx); err != nil || !got.Equal(want) {
		d.t.Fatalf("next %v, %v; want %v", got, err, want)
	}
}

func december(day, hour, minute int) time.Time {
	return time.Date(2026, 12, day, hour, minute, 0, 0, time.UTC)
}

// A till that is updated after the run of the day does not run it again, and goes
// on the day after as before.
func TestDailyReconciliation(t *testing.T) {
	d := newDaily(t, "03:00", 2)
	d.at(14, 9, 0)
	d.next(december(15, 3, 0))
	want(t, "days on the first start", d.ran(), 0)
	d.at(15, 2, 59)
	want(t, "days before the time", d.ran(), 0)
	d.next(december(15, 3, 0))
	d.at(15, 3, 0)
	want(t, "days at the time", d.ran(), 2)
	d.next(december(16, 3, 0))
	d.at(15, 3, 1)
	want(t, "days a minute later", d.ran(), 0)
	// Down at the time, it catches up; down for two days, it takes what it left out.
	d.at(18, 11, 0)
	want(t, "days after a pause", d.ran(), 3)
	d.at(18, 11, 1)
	want(t, "days after that", d.ran(), 0)
}

// The first start before the time has the run of that day.
func TestDailyReconciliationBeforeTheTime(t *testing.T) {
	d := newDaily(t, "10:00", 1)
	d.at(14, 9, 0)
	want(t, "days before the time", d.ran(), 0)
	d.at(14, 10, 0)
	want(t, "days at the time", d.ran(), 1)
}

// However the time moves, each date has one run.
func TestReconcileTimeMoves(t *testing.T) {
	d := newDaily(t, "03:00", 1)
	d.at(14, 2, 0)
	want(t, "days", d.ran(), 0)
	d.at(14, 3, 0)
	want(t, "days", d.ran(), 1)

	// Later than now, on a day that had its run: tomorrow.
	d.set("12:00", 1)
	d.next(december(15, 12, 0))
	d.at(14, 12, 0)
	want(t, "days at the new time of the same day", d.ran(), 0)

	// Back past now, on a day that had none yet: at once.
	d.at(15, 9, 0)
	want(t, "days before the time", d.ran(), 0)
	d.set("04:00", 1)
	d.next(december(15, 4, 0))
	d.at(15, 9, 1)
	want(t, "days after the time moved back", d.ran(), 1)
	d.set("09:02", 1)
	d.at(15, 9, 2)
	want(t, "days at yet another time", d.ran(), 0)

	// Ahead on a day that had none yet: then.
	d.at(16, 3, 59)
	d.set("23:59", 1)
	d.at(16, 4, 0)
	want(t, "days at the time before", d.ran(), 0)
	d.at(16, 23, 59)
	want(t, "days at the last minute", d.ran(), 1)
	d.set("00:00", 1)
	d.at(17, 0, 0)
	want(t, "days at the first minute", d.ran(), 1)
}

// Of replicas that come at once, also by different times, one runs a date.
func TestOneReplicaReconciles(t *testing.T) {
	d := newDaily(t, "03:00", 1)
	d.at(14, 9, 0)
	d.ran()
	today := december(15, 0, 0)
	for _, first := range []time.Time{today, today.AddDate(0, 0, -1)} {
		var took atomic.Int32
		var all sync.WaitGroup
		for range 8 {
			all.Go(func() {
				ok, err := d.store.TakeReconcile(d.ctx, today, first, true)
				if err != nil {
					t.Error(err)
				}
				if ok {
					took.Add(1)
				}
			})
		}
		all.Wait()
		wanted := int32(1)
		if !first.Equal(today) {
			wanted = 0 // the round before took it.
		}
		want(t, "replicas that run it", took.Load(), wanted)
	}
	// A replica whose clock is behind does not take the day before again.
	if ok, err := d.store.TakeReconcile(d.ctx, december(14, 0, 0), december(14, 0, 0), true); err != nil || ok {
		t.Fatalf("took an earlier date: %v, %v", ok, err)
	}
}
