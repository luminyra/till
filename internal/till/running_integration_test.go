//go:build integration

package till_test

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	paymentv1 "github.com/luminyra/till/api/gen/go/till/payment/v1"
	"github.com/luminyra/till/internal/adapter/stripe/stripetest"
	"github.com/luminyra/till/internal/application/settings"
	"github.com/luminyra/till/internal/till"
)

// The test data of a till that serves is not deleted under it, also once the
// connection that says so broke. Its payments go on being booked.
func TestDeleteTestDataOfARunningTill(t *testing.T) {
	a := start(t)
	p, err := a.payments.CreatePayment(backend(t.Context()), &paymentv1.CreatePaymentRequest{CustomerId: "alice", Purpose: paymentv1.Purpose_PURPOSE_ORDER,
		Amount: 1000, Currency: "USD", IdempotencyKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	refused := func() bool {
		t.Helper()
		var out bytes.Buffer
		err := till.DeleteTestData(t.Context(), a.cfg, true, &out)
		if err != nil && !errors.Is(err, settings.ErrServing) {
			t.Fatal(err)
		}
		return err != nil
	}
	if !refused() {
		t.Fatal("deleted under a till that serves")
	}
	const held = `SELECT count(pg_terminate_backend(pid)) FROM pg_locks
		WHERE locktype = 'advisory' AND mode = 'ShareLock' AND granted AND objsubid = 1 AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
			AND (classid::bigint << 32 | objid::bigint) = hashtextextended('till serves:' || current_schema(), 0)`
	if n, err := a.db.Get[int64](t.Context(), held); err != nil || n != 1 {
		t.Fatalf("%d connections say that till serves, %v", n, err)
	}
	const holders = `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND mode = 'ShareLock' AND granted AND objsubid = 1
		AND (classid::bigint << 32 | objid::bigint) = hashtextextended('till serves:' || current_schema(), 0)`
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		n, err := a.db.Get[int64](t.Context(), holders)
		if err != nil {
			t.Fatal(err)
		}
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("till does not say again that it serves")
		}
	}
	if !refused() {
		t.Fatal("deleted under a till that serves, after its connection broke")
	}
	a.fake.Pay(p.StripePaymentIntentId, stripetest.CardVisa)
	if code := a.stripeEvent("payment_intent.succeeded", p.StripePaymentIntentId, webhookSecret, time.Now()); code != http.StatusOK {
		t.Fatalf("webhook: %d", code)
	}
	resp, err := http.Get(a.internal + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"till_closures_review", "till_disputes_due", "till_refunds_due", "till_provider_key_refused"} {
		if !strings.Contains(string(body), "\n"+name) {
			t.Errorf("no metric %s", name)
		}
	}
}
