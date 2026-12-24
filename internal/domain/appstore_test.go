package domain_test

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/luminyra/till/internal/domain"
)

func eventNames(events []string, want ...string) bool {
	if len(events) != len(want) {
		return false
	}
	for i := range want {
		if events[i] != want[i] {
			return false
		}
	}
	return true
}

func pulled(s *domain.Subscription) []string {
	var out []string
	for _, e := range s.PullEvents() {
		out = append(out, e.(*domain.Event).Name)
	}
	return out
}

func TestApplyAppStore(t *testing.T) {
	now := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	st := domain.AppStoreState{Original: "1", Plan: "pro", Status: domain.SubActive, PeriodStart: now, PeriodEnd: now.AddDate(0, 1, 0), SignedAt: now}
	sub := domain.NewAppStoreSubscription("shop", "alice", st, now)
	if !sub.ApplyAppStore(st, now) || sub.Status != domain.SubActive || sub.ManageURL() == "" || !eventNames(pulled(&sub), "subscription.created") {
		t.Fatalf("created: %+v", sub)
	}
	if sub.ApplyAppStore(st, now) || len(pulled(&sub)) != 0 {
		t.Fatal("the same state again changed something")
	}
	grace := st
	grace.Status, grace.SignedAt = domain.SubPastDue, now.Add(time.Minute)
	if !sub.ApplyAppStore(grace, now) || !eventNames(pulled(&sub), "subscription.updated") {
		t.Fatalf("grace: %+v", sub)
	}
	// One that was read before and comes after changes nothing.
	if sub.ApplyAppStore(st, now) || sub.Status != domain.SubPastDue {
		t.Fatalf("an older state changed it: %+v", sub)
	}
	end := st
	end.Status, end.SignedAt, end.EndedAt, end.EndsWithPeriod = domain.SubCanceled, now.Add(time.Hour), now.Add(30*time.Minute), true
	if !sub.ApplyAppStore(end, now) || !sub.CanceledAt.Equal(end.EndedAt) || sub.CancelAtPeriodEnd || !eventNames(pulled(&sub), "subscription.canceled") {
		t.Fatalf("ended: %+v", sub)
	}
	back := st
	back.SignedAt = now.Add(2 * time.Hour)
	if sub.ApplyAppStore(back, now); sub.Status != domain.SubCanceled || len(pulled(&sub)) != 0 {
		t.Fatalf("an ended subscription came back: %+v", sub)
	}
	if (domain.Subscription{Provider: domain.Stripe}).ManageURL() != "" {
		t.Error("a Stripe subscription has no page of Apple's")
	}
}

func TestAppStoreKeysAreNobodys(t *testing.T) {
	// A caller cannot name the key of a transaction, to take its place.
	if domain.ValidKey(domain.AppStoreKey("2000000000000001")) {
		t.Fatal("a caller's idempotency key may be an App Store transaction's")
	}
	r := domain.PaymentRequest{Customer: "alice", Purpose: domain.TopUp, Flow: domain.AppStoreFlow, Amount: 1, Currency: "USD", IdempotencyKey: "k"}
	if err := r.Validate(); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("payment started with flow app_store: %v", err)
	}
	if domain.AppStoreFlow.Provider() != domain.AppStore {
		t.Fatal("provider of app_store")
	}
}

func TestRefundCreditDoesNotOverflow(t *testing.T) {
	// 100 million VND-like units, and packs of the largest credit.
	p := domain.Payment{Status: domain.Succeeded, Pack: "p", Amount: 10_000_000_000_000, Credit: 1000 * domain.MaxPackCredit}
	if got := domain.RefundCredit(p, p.Amount/2, 0, 0); got != p.Credit/2 {
		t.Fatalf("half: %d, want %d", got, p.Credit/2)
	}
	if got := domain.RefundCredit(p, 1, 0, 0); got < 0 || got > p.Credit || got == math.MaxInt64 {
		t.Fatalf("one unit: %d", got)
	}
}
