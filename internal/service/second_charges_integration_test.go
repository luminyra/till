//go:build integration

package service_test

import (
	"context"
	"testing"
	"time"

	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/service"
	"github.com/luminyra/till/internal/store"
	"github.com/luminyra/till/internal/stripe/stripetest"
)

// due returns the payments that wait to be refunded, as the console and the
// metric have them.
func (o *operated) due(app string) []store.SecondCharge {
	o.t.Helper()
	v, err := o.svc.Overview(o.ctx, app, 7)
	if err != nil {
		o.t.Fatal(err)
	}
	want(o.t, "counted", v.Attention.RefundsDue, int64(len(v.SecondCharges)))
	if app == "" {
		a, err := o.svc.Attention(o.ctx)
		if err != nil {
			o.t.Fatal(err)
		}
		want(o.t, "in the metric", a.RefundsDue, v.Attention.RefundsDue)
	}
	return v.SecondCharges
}

// charged subscribes alice, and has a second subscription charge her, which till
// hears of by Stripe's webhook. It returns the payment.
func (o *operated) charged() domain.Payment {
	o.t.Helper()
	sub := o.active("s1", "pro")
	cus, err := o.store.StripeCustomer(o.ctx, "shop", "alice")
	if err != nil {
		o.t.Fatal(err)
	}
	want(o.t, "due for a subscription alone", len(o.due("")), 0)
	twin := o.twin(sub, cus, "price_pro", 0)
	inv, pi := o.fake.LatestInvoice(twin)
	o.fake.Pay(pi, stripetest.CardVisa)
	o.deliver("invoice.paid", inv)
	list := o.due("")
	if len(list) != 1 || list[0].Customer != "alice" || list[0].Amount != 1500 || list[0].Currency != "USD" || list[0].App != "shop" {
		o.t.Fatalf("due %+v", list)
	}
	p := o.payment(list[0].Payment)
	want(o.t, "says of which", p.Metadata[domain.SecondSubscription], twin)
	want(o.t, "is the second one's", p.StripePaymentIntent, pi)
	return p
}

// What a second subscription charged waits until it is refunded, by whomever.
func TestSecondChargeWaitsForItsRefund(t *testing.T) {
	o := newOperated(t)
	p := o.charged()
	want(t, "of the app", len(o.due("shop")), 1)
	want(t, "of another app", len(o.due("mall")), 0)
	o.clock.Add(90 * 24 * time.Hour)
	want(t, "months later", len(o.due("")), 1)

	refund := func(key string, amount int64) domain.Refund {
		t.Helper()
		rf, err := o.svc.RefundPayment(o.ctx, backend, service.RefundRequest{PaymentID: p.ID(), Amount: amount, IdempotencyKey: key})
		if err != nil {
			t.Fatal(err)
		}
		return rf
	}
	refund("part", 500)
	if list := o.due(""); len(list) != 1 || list[0].Amount != 1000 {
		t.Fatalf("after a part: %+v", list)
	}
	// While the rest is under way it does not wait; when that fails it does again.
	o.fake.SetRefundStatus("pending")
	rf := refund("rest", 0)
	want(t, "under way", rf.Status, domain.RefundPending)
	want(t, "due while under way", len(o.due("")), 0)
	o.fake.SetRefund(rf.StripeRefund, "failed", "expired_or_canceled_card")
	o.deliver("refund.failed", rf.StripeRefund)
	want(t, "due after it failed", len(o.due("")), 1)
	o.fake.SetRefundStatus("")
	o.deliver("charge.refunded", o.payment(p.ID()).StripeCharge)
	// The rest in Stripe's dashboard.
	o.deliver("refund.created", o.fake.RefundDashboard(p.StripePaymentIntent, 1000))
	want(t, "refunded", o.payment(p.ID()).AmountRefunded, 1500)
	want(t, "due at last", len(o.due("")), 0)
}

// One that the customer's bank disputes is dealt with there: Stripe takes no refund
// of it.
func TestSecondChargeDisputed(t *testing.T) {
	o := newOperated(t)
	p := o.charged()
	for status, n := range map[string]int{"needs_response": 0, "under_review": 0, "lost": 0, "won": 1, "warning_needs_response": 1} {
		if _, err := o.db.Exec(o.ctx, `DELETE FROM disputes`); err != nil {
			t.Fatal(err)
		}
		if err := o.store.SaveDispute(o.ctx, domain.Dispute{ID: "du_1", App: "shop", PaymentID: p.ID(), Amount: 1500, Currency: "USD", Status: status,
			CreatedAt: o.clock.Now(), CheckedAt: o.clock.Now()}); err != nil {
			t.Fatal(err)
		}
		want(t, "due with a dispute "+status, len(o.due("")), n)
	}
}

// What a subscription charged that a look finds, and no webhook ever told of, is
// recorded and waits at once.
func TestSecondChargeFoundByALook(t *testing.T) {
	for _, ended := range []bool{false, true} {
		o := newOperated(t)
		sub := o.active("s1", "pro")
		cus, err := o.store.StripeCustomer(o.ctx, "shop", "alice")
		if err != nil {
			t.Fatal(err)
		}
		twin := o.twin(sub, cus, "price_pro", 0)
		_, pi := o.fake.LatestInvoice(twin)
		o.fake.Pay(pi, stripetest.CardVisa)
		o.fake.Renew(twin, "") // a second period.
		if ended {
			o.fake.ExpireSubscription(twin)
		}
		if _, err := o.svc.CancelSubscription(o.ctx, backend, sub.ID(), false); err != nil {
			t.Fatal(err)
		}
		list := o.due("")
		want(t, "due", len(list), 2)
		for _, x := range list {
			want(t, "marked", o.payment(x.Payment).Metadata[domain.SecondSubscription], twin)
		}
		want(t, "sales", o.balance("sales:USD"), 4500)
	}
}

// No app can have a payment wait for a refund.
func TestSecondChargeIsNotForAppsToSay(t *testing.T) {
	o := newOperated(t)
	mark := map[string]string{domain.SecondSubscription: "sub_x"}
	_, err := o.svc.CreatePayment(o.ctx, backend, domain.PaymentRequest{Customer: "alice", Purpose: domain.Order, Amount: 100, Currency: "USD", IdempotencyKey: "p", Metadata: mark})
	wantErr(t, "a payment", err, domain.ErrInvalid)
	_, err = o.svc.CreateSubscription(o.ctx, backend, domain.SubscriptionRequest{Customer: "alice", Plan: "pro", IdempotencyKey: "s", Metadata: mark})
	wantErr(t, "a subscription", err, domain.ErrInvalid)
}

// What waits to be refunded is found by its index alone, also among many payments:
// the metric asks for it all the time.
func TestSecondChargesByTheirIndex(t *testing.T) {
	o := newOperated(t)
	p := o.charged()
	if _, err := o.db.Exec(o.ctx, `INSERT INTO payments (id, app, customer, purpose, flow, amount, currency, status, idempotency_key, request_hash, metadata, created_at, updated_at, succeeded_at)
		SELECT 'pay_' || i, 'shop', 'c' || i, 'subscription', 'payment_intent', 1500, 'USD', 'succeeded', 'k' || i, 'h', '{"seats": "3"}', now(), now(), now()
		FROM generate_series(1, 20000) AS i`); err != nil {
		t.Fatal(err)
	}
	if _, err := o.db.Exec(o.ctx, `ANALYZE payments`); err != nil {
		t.Fatal(err)
	}
	for name, ask := range map[string]func(ctx context.Context) error{
		"the count": func(ctx context.Context) error { _, err := o.store.Attention(ctx, "", o.clock.Now()); return err },
		"the list": func(ctx context.Context) error {
			list, err := o.store.SecondCharges(ctx, "", 5)
			if err == nil && (len(list) != 1 || list[0].Payment != p.ID()) {
				t.Errorf("due %+v", list)
			}
			return err
		},
	} {
		// What a transaction read of the table row by row, as PostgreSQL counts it.
		if err := o.db.Tx(o.ctx, func(ctx context.Context) error {
			read := func() (n int64, err error) {
				return o.db.Get[int64](ctx, `SELECT COALESCE(pg_stat_get_xact_numscans('payments'::regclass), 0)`)
			}
			before, err := read()
			if err != nil {
				return err
			}
			if err := ask(ctx); err != nil {
				return err
			}
			after, err := read()
			want(t, name+" reads the whole table", after-before, 0)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
}
