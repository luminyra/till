//go:build integration

package payments_test

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/luminyra/till/internal/adapter/stripe/stripetest"
	"github.com/luminyra/till/internal/application/payments"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/wake"
)

var olive = payments.Operator{ID: "usr_olive", Name: "olive"}

// trail returns the audit trail of an action as "outcome resource", oldest
// first.
func (e *env) trail(action string) []wake.Event {
	e.t.Helper()
	page, err := e.svc.Audit(e.ctx, wake.Query{Action: action, Ascending: true})
	if err != nil {
		e.t.Fatal(err)
	}
	return page.Events
}

func outcomes(events []wake.Event) string {
	out := make([]string, len(events))
	for i, ev := range events {
		out[i] = string(ev.Outcome)
	}
	return strings.Join(out, " ")
}

func TestOperatorRefund(t *testing.T) {
	e := newEnv(t)
	p := e.paid(backend, "order-1", 4000)
	ask := payments.OperatorRefund{Payment: p.ID(), Amount: 1000, Category: "requested_by_customer", Reason: "  damaged in transit ", Key: "k1"}
	for name, bad := range map[string]payments.OperatorRefund{
		"no reason":  {Payment: p.ID(), Amount: 1, Key: "x"},
		"no key":     {Payment: p.ID(), Amount: 1, Reason: "r"},
		"long key":   {Payment: p.ID(), Amount: 1, Reason: "r", Key: strings.Repeat("k", 121)},
		"no amount":  {Payment: p.ID(), Reason: "r", Key: "x"},
		"category":   {Payment: p.ID(), Amount: 1, Reason: "r", Key: "x", Category: "whim"},
		"not text":   {Payment: p.ID(), Amount: 1, Reason: "a\x00b", Key: "x"},
		"long words": {Payment: p.ID(), Amount: 1, Reason: strings.Repeat("r", 501), Key: "x"},
	} {
		_, err := e.svc.Refund(e.ctx, olive, bad)
		wantErr(t, name, err, domain.ErrInvalid)
	}
	_, err := e.svc.Refund(e.ctx, olive, payments.OperatorRefund{Payment: "pay_none", Amount: 1, Reason: "r", Key: "x"})
	wantErr(t, "unknown", err, domain.ErrNotFound)
	want(t, "refused changes leave no trace", len(e.trail("")), 0)

	// Clicked many times at once, it refunds and is recorded once.
	ctx := wake.WithOrigin(e.ctx, wake.Origin{RequestID: "req_1", Client: wake.Client{IP: "192.0.2.7"}})
	var wg sync.WaitGroup
	ids := make([]string, 6)
	for i := range ids {
		wg.Go(func() {
			rf, err := e.svc.Refund(ctx, olive, ask)
			if err != nil {
				t.Error(err)
			}
			ids[i] = rf.ID
		})
	}
	wg.Wait()
	want(t, "one refund", len(slices.Compact(ids)), 1)
	want(t, "refunded", e.payment(p.ID()).AmountRefunded, int64(1000))
	events := e.trail(payments.ActionRefund)
	want(t, "recorded", len(events), 1)
	ev := events[0]
	if ev.Actor != wake.UserActor("usr_olive") || ev.Stream != "shop" || ev.Resource.ID != p.ID() || ev.Reason != "damaged in transit" ||
		ev.Attrs["refund"] != ids[0] || ev.Attrs["operator"] != "olive" || ev.RequestID != "req_1" || ev.Client.IP != "192.0.2.7" || ev.Outcome != wake.Success {
		t.Fatalf("event %+v", ev)
	}
	// Another request under the key is refused; the app's own key of the
	// same name is another refund.
	other := ask
	other.Amount = 5
	_, err = e.svc.Refund(e.ctx, olive, other)
	wantErr(t, "key reused", err, domain.ErrConflict)
	if rf, err := e.svc.RefundPayment(e.ctx, backend, payments.RefundRequest{PaymentID: p.ID(), Amount: 200, IdempotencyKey: "k1"}); err != nil || rf.ID == ids[0] {
		t.Fatalf("app's refund %+v, %v", rf, err)
	}
	_, err = e.svc.Refund(e.ctx, olive, payments.OperatorRefund{Payment: p.ID(), Amount: 3000, Reason: "r", Key: "k2"})
	wantErr(t, "too much", err, domain.ErrNotRefundable)
	want(t, "recorded still once", len(e.trail("")), 1)

	d, err := e.svc.PaymentDetail(e.ctx, p.ID())
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, m := range d.Timeline {
		kinds = append(kinds, m.Kind)
	}
	want(t, "timeline", strings.Join(kinds, " "), "created succeeded refund_requested refund_succeeded refund_requested refund_succeeded")
	i := slices.IndexFunc(d.Timeline, func(m payments.Moment) bool { return m.Object == ids[0] })
	want(t, "who", d.Timeline[i].Operator+": "+d.Timeline[i].Reason, "olive: damaged in transit")
	want(t, "left", d.Refundable, int64(2800))
	want(t, "transfers", len(d.Transfers), 4) // the sale, its fee and two refunds
}

func TestOperatorChangeNeedsItsRecord(t *testing.T) {
	e := newEnv(t)
	p := e.paid(backend, "order-1", 4000)
	if _, err := e.db.Pool().ExecContext(e.ctx, `ALTER TABLE wake_events ADD CONSTRAINT closed CHECK (action = '') NOT VALID`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Refund(e.ctx, olive, payments.OperatorRefund{Payment: p.ID(), Amount: 1000, Reason: "r", Key: "k1"}); err == nil {
		t.Fatal("refunded without a record")
	}
	refunds, err := e.store.Refunds(e.ctx, p.ID())
	want(t, "refunds", len(refunds), 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.GrantCredit(e.ctx, olive, payments.OperatorGrant{App: "shop", Customer: "alice", Currency: "USD", Amount: 5, Reason: "r", Key: "k1"}); err == nil {
		t.Fatal("granted without a record")
	}
	want(t, "credit", e.balance("credit:shop:alice:USD"), int64(0))
	sub := e.active("s1", "pro")
	if _, err := e.svc.EndSubscription(e.ctx, olive, sub.ID(), true, ""); err == nil {
		t.Fatal("canceled without a record")
	}
	_, ending := e.fake.SubscriptionStatus(sub.StripeSubscription)
	want(t, "Stripe not asked", ending, false)
}

func TestOperatorGrant(t *testing.T) {
	e := newEnv(t)
	g := payments.OperatorGrant{App: "shop", Customer: "alice", Currency: "pts", Amount: 300, Reason: "late delivery", Key: "g1", ExpiresAt: e.clock.Now().Add(48 * time.Hour)}
	for name, change := range map[string]func(*payments.OperatorGrant){
		"app":      func(g *payments.OperatorGrant) { g.App = "nope" },
		"customer": func(g *payments.OperatorGrant) { g.Customer = "a b" },
		"currency": func(g *payments.OperatorGrant) { g.Currency = "points" },
		"amount":   func(g *payments.OperatorGrant) { g.Amount = 0 },
		"too much": func(g *payments.OperatorGrant) { g.Amount = 1_000_000_001 },
		"reason":   func(g *payments.OperatorGrant) { g.Reason = " " },
		"key":      func(g *payments.OperatorGrant) { g.Key = "" },
		"expiry":   func(g *payments.OperatorGrant) { g.ExpiresAt = e.clock.Now().Add(-time.Hour) },
	} {
		bad := g
		change(&bad)
		_, err := e.svc.GrantCredit(e.ctx, olive, bad)
		wantErr(t, name, err, domain.ErrInvalid)
	}
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			if b, err := e.svc.GrantCredit(e.ctx, olive, g); err != nil || b.Available != 300 {
				t.Errorf("grant %+v, %v", b, err)
			}
		})
	}
	wg.Wait()
	events := e.trail(payments.ActionGrant)
	want(t, "recorded", len(events), 1)
	want(t, "resource", events[0].Resource.ID, "shop/alice/PTS")
	bigger := g
	bigger.Amount = 301
	_, err := e.svc.GrantCredit(e.ctx, olive, bigger)
	wantErr(t, "key reused", err, domain.ErrConflict)
	// An app's grant is no operator's.
	if _, err := e.svc.Grant(e.ctx, backend, payments.GrantRequest{Customer: "alice:2", Currency: "PTS", Amount: 7, Key: "g1"}); err != nil {
		t.Fatal(err)
	}
	want(t, "recorded still once", len(e.trail("")), 1)

	found, next, err := e.svc.SearchCredit(e.ctx, "", "alice", "", "", 1)
	if err != nil || len(found) != 1 || next == "" || found[0].Customer != "alice:2" {
		t.Fatalf("search %+v, %q, %v", found, next, err)
	}
	found, next, err = e.svc.SearchCredit(e.ctx, "", "alice", "", next, 1)
	if err != nil || len(found) != 1 || found[0].Customer != "alice" || found[0].Available != 300 {
		t.Fatalf("second %+v, %q, %v", found, next, err)
	}
	if none, _, err := e.svc.SearchCredit(e.ctx, "shop", "al_ce", "", "", 9); err != nil || len(none) != 0 {
		t.Fatalf("a wildcard matched %+v, %v", none, err)
	}
	currencies, err := e.svc.CreditCurrencies(e.ctx, "shop", "alice")
	if err != nil || !slices.Equal(currencies, []string{"PTS"}) {
		t.Fatalf("currencies %v, %v", currencies, err)
	}
	lots, err := e.svc.Lots(e.ctx, "shop", "alice", "PTS")
	if err != nil || len(lots) != 1 || lots[0].Remaining != 300 {
		t.Fatalf("lots %+v, %v", lots, err)
	}
}

func TestOperatorSubscription(t *testing.T) {
	e := newEnv(t)
	sub := e.active("s1", "pro")
	// Stripe refuses: the attempt is on record, and nothing changed.
	e.fake.Fail("/v1/subscriptions/", http.StatusBadRequest, "invalid_request_error", "", "no", 2)
	_, err := e.svc.EndSubscription(e.ctx, olive, sub.ID(), true, "asked by phone")
	wantErr(t, "refused", err, domain.ErrStripeRejected)
	want(t, "refused", outcomes(e.trail(payments.ActionCancel)), "pending failed")

	got, err := e.svc.EndSubscription(e.ctx, olive, sub.ID(), true, "asked by phone")
	if err != nil || !got.CancelAtPeriodEnd {
		t.Fatalf("cancel %+v, %v", got, err)
	}
	want(t, "canceled", outcomes(e.trail(payments.ActionCancel)), "pending failed pending success")
	// Again changes nothing and records nothing.
	if _, err := e.svc.EndSubscription(e.ctx, olive, sub.ID(), true, ""); err != nil {
		t.Fatal(err)
	}
	want(t, "again", len(e.trail(payments.ActionCancel)), 4)

	if got, err = e.svc.KeepSubscription(e.ctx, olive, sub.ID(), ""); err != nil || got.CancelAtPeriodEnd {
		t.Fatalf("resume %+v, %v", got, err)
	}
	if _, err = e.svc.KeepSubscription(e.ctx, olive, sub.ID(), ""); err != nil {
		t.Fatal(err)
	}
	want(t, "resumed", outcomes(e.trail(payments.ActionResume)), "pending success")

	if got, err = e.svc.EndSubscription(e.ctx, olive, sub.ID(), false, "fraud"); err != nil || got.Status != domain.SubCanceled {
		t.Fatalf("end %+v, %v", got, err)
	}
	if got, err = e.svc.EndSubscription(e.ctx, olive, sub.ID(), false, "fraud"); err != nil || got.Status != domain.SubCanceled {
		t.Fatalf("end again %+v, %v", got, err)
	}
	want(t, "ended", len(e.trail(payments.ActionCancel)), 6)
	_, err = e.svc.KeepSubscription(e.ctx, olive, sub.ID(), "")
	wantErr(t, "ended", err, domain.ErrSubscriptionEnded)

	// One that Stripe never heard of ends here alone.
	e.fake.Fail("/v1/subscriptions", http.StatusServiceUnavailable, "api_error", "", "down", 3)
	_, err = e.svc.CreateSubscription(e.ctx, alice, domain.SubscriptionRequest{Plan: "pro", IdempotencyKey: "s2"})
	wantErr(t, "Stripe down", err, domain.ErrStripeUnavailable)
	list, err := e.svc.SearchSubscriptions(e.ctx, payments.SubscriptionSearch{Text: "alice", Status: "pending", Limit: 5})
	if err != nil || len(list) != 1 {
		t.Fatalf("pending %+v, %v", list, err)
	}
	if got, err = e.svc.EndSubscription(e.ctx, olive, list[0].ID(), false, ""); err != nil || got.Status != domain.SubCanceled {
		t.Fatalf("end pending %+v, %v", got, err)
	}
	want(t, "pending ended", outcomes(e.trail(payments.ActionCancel)[6:]), "pending success")
	_, _, err = e.svc.SubscriptionDetail(e.ctx, "sub_none")
	wantErr(t, "unknown", err, domain.ErrNotFound)
}

func TestOperatorReconcile(t *testing.T) {
	e := newEnv(t)
	e.paid(backend, "order-1", 4000)
	today := e.clock.Now()
	_, err := e.svc.RequestReconcile(e.ctx, olive, today)
	wantErr(t, "today", err, domain.ErrInvalid)
	_, err = e.svc.RequestReconcile(e.ctx, olive, today.AddDate(-2, 0, 0))
	wantErr(t, "long ago", err, domain.ErrInvalid)

	e.clock.Add(24 * time.Hour)
	started, err := e.svc.RequestReconcile(e.ctx, olive, today)
	if err != nil || !started {
		t.Fatalf("started %v, %v", started, err)
	}
	if started, err = e.svc.RequestReconcile(e.ctx, olive, today); err != nil || started {
		t.Fatalf("twice: started %v, %v", started, err)
	}
	day, err := e.svc.ReconciledDay(e.ctx, today)
	if err != nil || !e.svc.Reconciling(day) || !day.RanAt.IsZero() {
		t.Fatalf("under way %+v, %v", day, err)
	}
	ctx, cancel := context.WithCancel(e.ctx)
	done := make(chan error, 1)
	go func() { done <- e.svc.RunReconciles(ctx) }()
	wait := func(what string, ok func(payments.ReconciledDay) bool) {
		t.Helper()
		for range 200 {
			if day, err = e.svc.ReconciledDay(e.ctx, today); err != nil {
				t.Fatal(err)
			}
			if ok(day) {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("%s: %+v", what, day)
	}
	wait("ran", func(d payments.ReconciledDay) bool { return !e.svc.Reconciling(d) })
	if day.Status != payments.ReconciledOK || day.Matched != 1 || day.Run.Outcome != "success" {
		t.Fatalf("ran %+v", day)
	}
	// A run that fails says why, and the day keeps its earlier outcome.
	e.clock.Add(time.Minute)
	e.fake.Fail("/v1/balance_transactions", http.StatusBadRequest, "invalid_request_error", "", "not today", 1)
	if started, err = e.svc.RequestReconcile(e.ctx, olive, today); err != nil || !started {
		t.Fatalf("again: %v, %v", started, err)
	}
	wait("failed", func(d payments.ReconciledDay) bool { return d.Run.Outcome == "failed" })
	if !strings.Contains(day.Run.Error, "not today") || day.Status != payments.ReconciledOK {
		t.Fatalf("failed %+v", day)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// Stopped before its turn, a run is recorded as failed.
	e.clock.Add(time.Minute)
	if started, err = e.svc.RequestReconcile(e.ctx, olive, today); err != nil || !started {
		t.Fatalf("third: %v, %v", started, err)
	}
	if err := e.svc.RunReconciles(ctx); err != nil {
		t.Fatal(err)
	}
	wait("stopped", func(d payments.ReconciledDay) bool { return !e.svc.Reconciling(d) })
	if !strings.Contains(day.Run.Error, "stopped") {
		t.Fatalf("stopped %+v", day)
	}
	// A run whose replica was lost does not hold the day for ever.
	e.clock.Add(time.Minute)
	if started, err = e.svc.RequestReconcile(e.ctx, olive, today); err != nil || !started {
		t.Fatalf("fourth: %v, %v", started, err)
	}
	e.clock.Add(31 * time.Minute)
	if started, err = e.svc.RequestReconcile(e.ctx, olive, today); err != nil || !started {
		t.Fatalf("after a lost run: %v, %v", started, err)
	}
	days, err := e.svc.ReconciledDays(e.ctx, time.Time{}, 10)
	if err != nil || len(days) != 1 {
		t.Fatalf("days %+v, %v", days, err)
	}
}

func TestDisputesFollowed(t *testing.T) {
	e := newEnv(t)
	p := e.paid(backend, "order-1", 4000)
	q := e.paid(backend, "order-2", 700)
	e.fake.Dispute(p.StripePaymentIntent)
	id := e.fake.DisputeID(p.StripePaymentIntent)
	e.deliver("charge.dispute.created", id)
	open := true
	list, err := e.svc.Disputes(e.ctx, payments.DisputeQuery{Open: &open, Limit: 5})
	if err != nil || len(list) != 1 {
		t.Fatalf("disputes %+v, %v", list, err)
	}
	if d := list[0]; d.ID != id || d.PaymentID != p.ID() || d.Amount != 4000 || d.Currency != "USD" || d.Reason != "fraudulent" ||
		d.Status != "needs_response" || !d.DueAt.Equal(e.clock.Now().Add(7*24*time.Hour)) || !d.Open() {
		t.Fatalf("dispute %+v", d)
	}
	// Decided with its webhook lost: the poller asks after a day.
	e.fake.SetDispute(id, "won")
	e.clock.Add(25 * time.Hour)
	if _, err := e.svc.Check(e.ctx, 10); err != nil {
		t.Fatal(err)
	}
	if list, err = e.svc.Disputes(e.ctx, payments.DisputeQuery{Payment: p.ID(), Limit: 5}); err != nil || list[0].Status != "won" || list[0].Open() {
		t.Fatalf("decided %+v, %v", list, err)
	}
	// A webhook lost altogether: the reconciliation finds it in the balance.
	e.fake.Dispute(q.StripePaymentIntent)
	day := e.clock.Now()
	e.clock.Add(24 * time.Hour)
	if _, err := e.svc.Reconcile(e.ctx, day); err != nil {
		t.Fatal(err)
	}
	if list, err = e.svc.Disputes(e.ctx, payments.DisputeQuery{Payment: q.ID(), Limit: 5}); err != nil || len(list) != 1 {
		t.Fatalf("found %+v, %v", list, err)
	}
	want(t, "disputed", e.payment(q.ID()).Disputed, true)
	// An older answer does not replace a newer one.
	old := list[0]
	old.Status, old.CheckedAt = "lost", old.CheckedAt.Add(-time.Hour)
	if err := e.store.SaveDispute(e.ctx, old); err != nil {
		t.Fatal(err)
	}
	if list, err = e.svc.Disputes(e.ctx, payments.DisputeQuery{Payment: q.ID(), Limit: 5}); err != nil || list[0].Status != "needs_response" {
		t.Fatalf("overwritten %+v, %v", list, err)
	}
}

func TestDisputeUnreadable(t *testing.T) {
	e := newEnv(t)
	p := e.paid(backend, "order-1", 4000)
	e.fake.Dispute(p.StripePaymentIntent)
	// A restricted key without the permission: the event is still handled.
	e.fake.Fail("/v1/disputes", http.StatusForbidden, "invalid_request_error", "", "The provided key does not have the required permissions", 1)
	e.deliver("charge.dispute.created", e.fake.DisputeID(p.StripePaymentIntent))
	want(t, "disputed", e.payment(p.ID()).Disputed, true)
	list, err := e.svc.Disputes(e.ctx, payments.DisputeQuery{Limit: 5})
	if err != nil || len(list) != 0 {
		t.Fatalf("disputes %+v, %v", list, err)
	}
}

func TestOverviewAndSearch(t *testing.T) {
	e := newEnv(t)
	p := e.paid(backend, "order-1", 4000)
	e.clock.Add(time.Second)
	open := e.order(backend, "order-2", 900)
	rf, err := e.svc.RefundPayment(e.ctx, backend, payments.RefundRequest{PaymentID: p.ID(), Amount: 1500, IdempotencyKey: "r1"})
	if err != nil {
		t.Fatal(err)
	}
	o, err := e.svc.Overview(e.ctx, "", 7)
	if err != nil || len(o.Totals) != 1 || len(o.Days) != 1 {
		t.Fatalf("overview %+v, %v", o, err)
	}
	want(t, "totals", o.Totals[0], payments.Total{Currency: "USD", Provider: "stripe", Payments: 1, Amount: 4000, Fees: fee(4000), Refunds: 1, Refunded: 1500})
	want(t, "day", o.Days[0].Refunded, int64(1500))
	if o, err = e.svc.Overview(e.ctx, "other", 7); err != nil || len(o.Totals) != 0 {
		t.Fatalf("other app's overview %+v, %v", o, err)
	}
	e.clock.Add(8 * 24 * time.Hour)
	if o, err = e.svc.Overview(e.ctx, "", 7); err != nil || len(o.Totals) != 0 {
		t.Fatalf("a week later %+v, %v", o, err)
	}
	for _, text := range []string{p.ID(), p.StripePaymentIntent, p.StripeCharge, rf.ID, rf.StripeRefund} {
		list, err := e.svc.SearchPayments(e.ctx, payments.PaymentSearch{Text: text, Limit: 5})
		if err != nil || len(list) != 1 || list[0].ID() != p.ID() {
			t.Errorf("search %s: %+v, %v", text, list, err)
		}
	}
	for name, c := range map[string]struct {
		q    payments.PaymentSearch
		want int
	}{
		"customer":  {payments.PaymentSearch{Text: "alice"}, 2},
		"nothing":   {payments.PaymentSearch{Text: "ali"}, 0},
		"status":    {payments.PaymentSearch{Status: "requires_payment"}, 1},
		"app":       {payments.PaymentSearch{App: "other"}, 0},
		"provider":  {payments.PaymentSearch{Provider: "stripe", Currency: "USD", Customer: "alice"}, 2},
		"disputed":  {payments.PaymentSearch{Disputed: true}, 0},
		"from":      {payments.PaymentSearch{From: open.CreatedAt}, 1},
		"to":        {payments.PaymentSearch{To: open.CreatedAt}, 1},
		"next page": {payments.PaymentSearch{Time: open.CreatedAt, ID: open.ID()}, 1},
	} {
		c.q.Limit = 5
		list, err := e.svc.SearchPayments(e.ctx, c.q)
		if err != nil || len(list) != c.want {
			t.Errorf("%s: %d payments, %v; want %d", name, len(list), err, c.want)
		}
	}
	accounts, credit, err := e.svc.LedgerAccounts(e.ctx)
	if err != nil || len(accounts) != 14 || len(credit) != 0 {
		t.Fatalf("accounts %d, credit %+v, %v", len(accounts), credit, err)
	}
	entries, err := e.svc.LedgerEntries(e.ctx, "stripe:USD", 0, 2)
	if err != nil || len(entries) != 2 || entries[0].Payment != p.ID() || entries[0].Credit != "stripe:USD" {
		t.Fatalf("entries %+v, %v", entries, err)
	}
	rest, err := e.svc.LedgerEntries(e.ctx, "stripe:USD", entries[1].Seq, 5)
	if err != nil || len(rest) != 1 || rest[0].Code != "sale" {
		t.Fatalf("rest %+v, %v", rest, err)
	}
}

// The customer finishes the checkout just as an operator cancels: what the
// checkout made is canceled at Stripe, not left to bill the customer.
func TestOperatorCancelsCheckoutBeingPaid(t *testing.T) {
	e := newEnv(t)
	sub := e.subscribe(backend, domain.SubscriptionRequest{Customer: "alice", Plan: "pro", Flow: domain.CheckoutFlow, IdempotencyKey: "c1",
		SuccessURL: "https://shop.example.com/ok", CancelURL: "https://shop.example.com/no"})
	var made string
	e.fake.OnRequest = func(path string) {
		if made == "" && strings.HasSuffix(path, "/expire") {
			made = e.fake.Complete(sub.StripeCheckoutSession, stripetest.CardVisa)
			e.deliver("checkout.session.completed", sub.StripeCheckoutSession)
		}
	}
	got, err := e.svc.EndSubscription(e.ctx, olive, sub.ID(), false, "asked")
	if err != nil {
		t.Fatal(err)
	}
	want(t, "status", got.Status, domain.SubCanceled)
	status, _ := e.fake.SubscriptionStatus(made)
	want(t, "at Stripe", status, "canceled")
	events := e.trail(payments.ActionCancel)
	want(t, "outcome", events[len(events)-1].Outcome, wake.Success)
}
