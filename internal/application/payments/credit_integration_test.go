//go:build integration

package payments_test

import (
	"slices"
	"testing"
	"time"

	"github.com/luminyra/till/internal/adapter/stripe/stripetest"
	"github.com/luminyra/till/internal/application/payments"
	"github.com/luminyra/till/internal/domain"
)

func (e *env) grant(r payments.GrantRequest) payments.Balance {
	e.t.Helper()
	r.Customer, r.Currency = "alice", "PTS"
	b, err := e.svc.Grant(e.ctx, backend, r)
	if err != nil {
		e.t.Fatalf("grant %s: %v", r.Key, err)
	}
	return b
}

func (e *env) pts() payments.Balance {
	e.t.Helper()
	b, err := e.svc.Balance(e.ctx, backend, "alice", "PTS")
	if err != nil {
		e.t.Fatal(err)
	}
	return b
}

// lotsAddUp checks that the lots of alice's points add up to what is
// available of them.
func (e *env) lotsAddUp() {
	e.t.Helper()
	b := e.pts()
	if b.Granted+b.Purchased != b.Available {
		e.t.Fatalf("lots %d + %d, available %d", b.Granted, b.Purchased, b.Available)
	}
}

func TestCreditLots(t *testing.T) {
	e := newEnv(t)
	e.grant(payments.GrantRequest{Amount: 300, Key: "opening", Reason: "opening balance", Purchased: true})
	e.grant(payments.GrantRequest{Amount: 20, Key: "welcome", Reason: "welcome"})
	soon := e.clock.Now().Add(24 * time.Hour)
	b := e.grant(payments.GrantRequest{Amount: 50, Key: "promo", Reason: "promo", ExpiresAt: soon})
	if b.Balance != 370 || b.Granted != 70 || b.Purchased != 300 || b.Expiring != 50 || !b.NextExpiry.Equal(soon) {
		t.Fatalf("balance %+v", b)
	}
	// A retry grants once; another grant under the key, or an expiry that
	// differs, conflicts.
	if b := e.grant(payments.GrantRequest{Amount: 50, Key: "promo", Reason: "promo", ExpiresAt: soon}); b.Balance != 370 {
		t.Fatalf("replay %+v", b)
	}
	_, err := e.svc.Grant(e.ctx, backend, payments.GrantRequest{Customer: "alice", Currency: "PTS", Amount: 50, Key: "promo", Reason: "promo", ExpiresAt: soon.Add(time.Hour)})
	wantErr(t, "another expiry under the key", err, domain.ErrConflict)
	for _, bad := range []payments.GrantRequest{
		{Amount: 1, Key: "past", ExpiresAt: e.clock.Now().Add(-time.Second)},
		{Amount: 1, Key: "far", ExpiresAt: e.clock.Now().Add(11 * 366 * 24 * time.Hour)},
		{Amount: 1, Key: "both", ExpiresAt: soon, Purchased: true},
	} {
		bad.Customer, bad.Currency = "alice", "PTS"
		_, err := e.svc.Grant(e.ctx, backend, bad)
		wantErr(t, "grant "+bad.Key, err, domain.ErrInvalid)
	}
	want(t, "opening", e.balance("opening:PTS"), 300)
	want(t, "promotions", e.balance("promotions:PTS"), 70)

	// A spend takes what expires first, then granted, then purchased.
	if _, err := e.svc.Spend(e.ctx, backend, payments.SpendRequest{ID: "s1", Customer: "alice", Currency: "PTS", Amount: 60, Description: "job one"}); err != nil {
		t.Fatal(err)
	}
	b = e.pts()
	if b.Granted != 10 || b.Purchased != 300 || b.Expiring != 0 {
		t.Fatalf("after spend %+v", b)
	}
	// A replay takes nothing more.
	if _, err := e.svc.Spend(e.ctx, backend, payments.SpendRequest{ID: "s1", Customer: "alice", Currency: "PTS", Amount: 60, Description: "job one"}); err != nil {
		t.Fatal(err)
	}
	e.lotsAddUp()

	// A hold reserves from the lots; a capture of part gives the rest back
	// to the lots taken last.
	if _, err := e.svc.Spend(e.ctx, backend, payments.SpendRequest{ID: "h1", Customer: "alice", Currency: "PTS", Amount: 110, Hold: true, Description: "job two"}); err != nil {
		t.Fatal(err)
	}
	b = e.pts()
	if b.Granted != 0 || b.Purchased != 200 || b.Held != 110 {
		t.Fatalf("held %+v", b)
	}
	if _, err := e.svc.CaptureSpend(e.ctx, backend, "h1", 30); err != nil {
		t.Fatal(err)
	}
	b = e.pts()
	if b.Granted != 0 || b.Purchased != 280 || b.Balance != 280 {
		t.Fatalf("captured %+v", b)
	}
	// A release gives all back.
	if _, err := e.svc.Spend(e.ctx, backend, payments.SpendRequest{ID: "h2", Customer: "alice", Currency: "PTS", Amount: 100, Hold: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ReleaseSpend(e.ctx, backend, "h2"); err != nil {
		t.Fatal(err)
	}
	if b := e.pts(); b.Purchased != 280 || b.Held != 0 {
		t.Fatalf("released %+v", b)
	}
	_, err = e.svc.Spend(e.ctx, backend, payments.SpendRequest{ID: "big", Customer: "alice", Currency: "PTS", Amount: 281})
	wantErr(t, "spend more than there is", err, domain.ErrInsufficientCredit)

	// A hold of granted credit that expires with the hold: the hold times
	// out after the grant, and what it held expires as it comes back.
	e.grant(payments.GrantRequest{Amount: 40, Key: "promo2", ExpiresAt: e.clock.Now().Add(time.Hour)})
	if _, err := e.svc.Spend(e.ctx, backend, payments.SpendRequest{ID: "h3", Customer: "alice", Currency: "PTS", Amount: 25, Hold: true, HoldTimeout: 2 * time.Hour}); err != nil {
		t.Fatal(err)
	}
	e.clock.Add(90 * time.Minute)
	if n, err := e.svc.ExpireCredit(e.ctx); err != nil || n != 1 {
		t.Fatalf("expired %d, %v", n, err)
	}
	if b := e.pts(); b.Granted != 0 || b.Purchased != 280 || b.Balance != 305 || b.Held != 25 {
		t.Fatalf("promo2 expired %+v", b)
	}
	e.clock.Add(time.Hour)
	if _, err := e.svc.ExpireHolds(e.ctx); err != nil {
		t.Fatal(err)
	}
	// Settling the expired hold expired what it gave back at once.
	if n, err := e.svc.ExpireCredit(e.ctx); err != nil || n != 0 {
		t.Fatalf("expired again %d, %v", n, err)
	}
	b = e.pts()
	if b.Balance != 280 || b.Available != 280 || b.Granted != 0 {
		t.Fatalf("hold expired %+v", b)
	}
	want(t, "expired", e.balance("expired:PTS"), 40)
	e.lotsAddUp()

	entries, err := e.svc.Entries(e.ctx, alice, "", "PTS", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, x := range entries {
		kinds = append(kinds, x.Kind+":"+x.Reference+":"+x.Description)
	}
	for _, k := range []string{"grant:opening:opening balance", "spend:s1:job one", "spend:h1:job two", "expiry:promo2:expired"} {
		if !slices.Contains(kinds, k) {
			t.Fatalf("no %s in %v", k, kinds)
		}
	}
}

func TestPacks(t *testing.T) {
	e := newEnv(t)
	packs, flows := e.svc.Packs(e.ctx, alice)
	if len(packs) != 1 || packs[0].ID != "pts-100" || !slices.Contains(flows, domain.IntentFlow) || slices.Contains(flows, domain.AlipayPage) {
		t.Fatalf("packs %+v, flows %v", packs, flows)
	}
	if all, _ := e.svc.Packs(e.ctx, backend); len(all) != 2 {
		t.Fatalf("backend's packs %+v", all)
	}
	_, err := e.svc.CreatePayment(e.ctx, alice, domain.PaymentRequest{Pack: "pts-staff", IdempotencyKey: "k0"})
	wantErr(t, "a pack users may not buy", err, domain.ErrForbidden)
	_, err = e.svc.CreatePayment(e.ctx, alice, domain.PaymentRequest{Pack: "nope", IdempotencyKey: "k0"})
	wantErr(t, "no such pack", err, domain.ErrNotFound)
	_, err = e.svc.CreatePayment(e.ctx, alice, domain.PaymentRequest{Pack: "pts-100", Amount: 1, IdempotencyKey: "k0"})
	wantErr(t, "another amount", err, domain.ErrInvalid)
	_, err = e.svc.CreatePayment(e.ctx, backend, domain.PaymentRequest{Customer: "alice", Purpose: domain.Order, Pack: "pts-100", IdempotencyKey: "k0"})
	wantErr(t, "an order", err, domain.ErrInvalid)

	buy := func(key string) domain.Payment {
		t.Helper()
		// A user buys a pack outside the top-up currencies of the app.
		p, err := e.svc.CreatePayment(e.ctx, alice, domain.PaymentRequest{Pack: "pts-100", IdempotencyKey: key})
		if err != nil {
			t.Fatal(err)
		}
		if p.Purpose != domain.TopUp || p.Amount != 990 || p.Credit != 100 || p.CreditCurrency != "PTS" || p.Description != "100 points" {
			t.Fatalf("pack payment %+v", p)
		}
		e.fake.Pay(p.StripePaymentIntent, stripetest.CardVisa)
		e.deliver("payment_intent.succeeded", p.StripePaymentIntent)
		return e.payment(p.ID())
	}
	p1 := buy("k1")
	if again, err := e.svc.CreatePayment(e.ctx, alice, domain.PaymentRequest{Pack: "pts-100", IdempotencyKey: "k1"}); err != nil || again.ID() != p1.ID() {
		t.Fatalf("replay %+v, %v", again, err)
	}
	p2 := buy("k2")
	if b := e.pts(); b.Balance != 200 || b.Purchased != 200 {
		t.Fatalf("bought %+v", b)
	}
	want(t, "sales", e.balance("sales:USD"), 1980)
	want(t, "packs", e.balance("packs:PTS"), 200)
	want(t, "credit in USD", e.balance("credit:shop:alice:USD"), 0)

	// Spend 120: all of the first pack and 20 of the second.
	if _, err := e.svc.Spend(e.ctx, backend, payments.SpendRequest{ID: "s", Customer: "alice", Currency: "PTS", Amount: 120}); err != nil {
		t.Fatal(err)
	}
	// Half of the second pack's money takes back half of its points.
	r, err := e.svc.RefundPayment(e.ctx, backend, payments.RefundRequest{PaymentID: p2.ID(), Amount: 495, IdempotencyKey: "r1"})
	if err != nil || r.Status != domain.RefundSucceeded || r.Credit != 50 {
		t.Fatalf("refund %+v, %v", r, err)
	}
	if b := e.pts(); b.Balance != 30 {
		t.Fatalf("after refund %+v", b)
	}
	// The rest would take back the other 50 points, of which 30 are left.
	_, err = e.svc.RefundPayment(e.ctx, backend, payments.RefundRequest{PaymentID: p2.ID(), IdempotencyKey: "r2"})
	wantErr(t, "refund of spent points", err, domain.ErrInsufficientCredit)
	want(t, "refunds", e.balance("refunds:USD"), 495)
	e.lotsAddUp()
	entries, err := e.svc.Entries(e.ctx, alice, "", "PTS", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if last := entries[0]; last.Kind != domain.CodeRefund || last.Amount != -50 || last.Reference != r.ID {
		t.Fatalf("refund entry %+v", last)
	}
	if first := entries[len(entries)-1]; first.Kind != domain.CodeTopUp || first.Reference != p1.ID() || first.Description != "100 points" {
		t.Fatalf("pack entry %+v", first)
	}
}

func TestTopUpRefundTakesItsOwnLot(t *testing.T) {
	e := newEnv(t)
	top := func(key string, amount int64) domain.Payment {
		t.Helper()
		p, err := e.svc.CreatePayment(e.ctx, alice, domain.PaymentRequest{Purpose: domain.TopUp, Amount: amount, Currency: "USD", IdempotencyKey: key})
		if err != nil {
			t.Fatal(err)
		}
		e.fake.Pay(p.StripePaymentIntent, stripetest.CardVisa)
		e.deliver("payment_intent.succeeded", p.StripePaymentIntent)
		return p
	}
	top("t1", 1000)
	p2 := top("t2", 2000)
	if _, err := e.svc.Grant(e.ctx, backend, payments.GrantRequest{Customer: "alice", Currency: "USD", Amount: 500, Key: "g"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.RefundPayment(e.ctx, backend, payments.RefundRequest{PaymentID: p2.ID(), IdempotencyKey: "r"}); err != nil {
		t.Fatal(err)
	}
	b, err := e.svc.Balance(e.ctx, backend, "alice", "USD")
	if err != nil || b.Balance != 1500 || b.Granted != 500 || b.Purchased != 1000 {
		t.Fatalf("after refund %+v, %v", b, err)
	}
}

// A pack refunded partly by till and partly in Stripe's dashboard takes back
// its credit once, whichever comes first.
func TestPackDashboardRefundTakesCreditOnce(t *testing.T) {
	e := newEnv(t)
	if _, err := e.svc.Grant(e.ctx, backend, payments.GrantRequest{Customer: "alice", Currency: "PTS", Amount: 200, Key: "g"}); err != nil {
		t.Fatal(err)
	}
	buy := func(key string) domain.Payment {
		t.Helper()
		p, err := e.svc.CreatePayment(e.ctx, alice, domain.PaymentRequest{Pack: "pts-100", IdempotencyKey: key})
		if err != nil {
			t.Fatal(err)
		}
		e.fake.Pay(p.StripePaymentIntent, stripetest.CardVisa)
		e.deliver("payment_intent.succeeded", p.StripePaymentIntent)
		return e.payment(p.ID())
	}
	credits := func(p domain.Payment) []int64 {
		t.Helper()
		refunds, err := e.svc.Refunds(e.ctx, backend, p.ID())
		if err != nil {
			t.Fatal(err)
		}
		var out []int64
		for _, r := range refunds {
			out = append(out, r.Credit)
		}
		slices.Sort(out)
		return out
	}

	// Half through till, then the rest in the dashboard.
	p1 := buy("k1")
	if r, err := e.svc.RefundPayment(e.ctx, backend, payments.RefundRequest{PaymentID: p1.ID(), Amount: 495, IdempotencyKey: "r1"}); err != nil || r.Credit != 50 {
		t.Fatalf("refund %+v, %v", r, err)
	}
	e.deliver("refund.created", e.fake.RefundDashboard(p1.StripePaymentIntent, 495))
	want(t, "points after the first pack's refunds", e.pts().Balance, int64(200))
	want(t, "first pack's refund credits", slices.Equal(credits(p1), []int64{50, 50}), true)

	// Half in the dashboard, then the rest through till.
	p2 := buy("k2")
	e.deliver("refund.created", e.fake.RefundDashboard(p2.StripePaymentIntent, 495))
	want(t, "points after the dashboard refund", e.pts().Balance, int64(250))
	if r, err := e.svc.RefundPayment(e.ctx, backend, payments.RefundRequest{PaymentID: p2.ID(), IdempotencyKey: "r2"}); err != nil || r.Credit != 50 {
		t.Fatalf("refund %+v, %v", r, err)
	}
	want(t, "points after the second pack's refunds", e.pts().Balance, int64(200))
	want(t, "second pack's refund credits", slices.Equal(credits(p2), []int64{50, 50}), true)
	want(t, "packs", e.balance("packs:PTS"), 0)
	e.lotsAddUp()
}
