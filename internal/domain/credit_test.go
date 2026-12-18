package domain_test

import (
	"slices"
	"testing"
	"time"

	"github.com/luminyra/till/internal/domain"
)

func TestCompareLotsAndAllocate(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	lots := []domain.Lot{
		{ID: "bought-old", Kind: domain.LotPurchased, Remaining: 50, CreatedAt: t0},
		{ID: "gift-forever", Kind: domain.LotGranted, Remaining: 10, CreatedAt: t0.Add(time.Hour)},
		{ID: "gift-late", Kind: domain.LotGranted, Remaining: 5, CreatedAt: t0, ExpiresAt: t0.Add(48 * time.Hour)},
		{ID: "gift-soon", Kind: domain.LotGranted, Remaining: 5, CreatedAt: t0.Add(2 * time.Hour), ExpiresAt: t0.Add(24 * time.Hour)},
		{ID: "bought-new", Kind: domain.LotPurchased, Remaining: 50, CreatedAt: t0.Add(time.Hour)},
		{ID: "gift-old", Kind: domain.LotGranted, Remaining: 10, CreatedAt: t0},
	}
	slices.SortFunc(lots, domain.CompareLots)
	var order []string
	for _, l := range lots {
		order = append(order, l.ID)
	}
	want := []string{"gift-soon", "gift-late", "gift-old", "gift-forever", "bought-old", "bought-new"}
	if !slices.Equal(order, want) {
		t.Fatalf("order %v; want %v", order, want)
	}
	split := domain.Split(lots)
	if split.Granted != 30 || split.Purchased != 100 || split.Expiring != 5 || !split.NextExpiry.Equal(t0.Add(24*time.Hour)) {
		t.Fatalf("split %+v", split)
	}
	takes, short := domain.Allocate(lots, 32)
	if short != 0 || len(takes) != 5 || takes[0] != (domain.Take{Lot: "gift-soon", Amount: 5}) ||
		takes[4] != (domain.Take{Lot: "bought-old", Amount: 2}) || lots[4].Remaining != 48 || lots[0].Remaining != 0 {
		t.Fatalf("takes %v, lots %+v", takes, lots)
	}
	if _, short := domain.Allocate(lots, 1000); short != 1000-98 {
		t.Fatalf("short %d", short)
	}
	if (domain.Lot{Remaining: 1, ExpiresAt: t0}).Due(t0) != true || (domain.Lot{Remaining: 1}).Due(t0) ||
		(domain.Lot{ExpiresAt: t0}).Due(t0) {
		t.Fatal("Due")
	}
	if split := domain.Split([]domain.Lot{{Kind: domain.LotGranted, Remaining: 2, ExpiresAt: t0},
		{Kind: domain.LotGranted, Remaining: 3, ExpiresAt: t0}, {Remaining: 0, ExpiresAt: t0.Add(-time.Hour)}}); split.Expiring != 5 {
		t.Fatalf("same expiry %+v", split)
	}
}

func TestRefundCredit(t *testing.T) {
	p := domain.Payment{Pack: "p", Amount: 9900, Credit: 100, Status: domain.Succeeded}
	for _, c := range []struct {
		amount, pending, taken, want int64
	}{
		{9900, 0, 0, 100},
		{4950, 0, 0, 50},
		{1, 0, 0, 0},
		{99, 0, 0, 1},
		{4950, 4950, 50, 50},
		{4950, 0, 99, 1},
	} {
		if got := domain.RefundCredit(p, c.amount, c.pending, c.taken); got != c.want {
			t.Errorf("RefundCredit(%d, %d, %d) = %d; want %d", c.amount, c.pending, c.taken, got, c.want)
		}
	}
	if domain.RefundCredit(domain.Payment{Amount: 100, Status: domain.Succeeded}, 100, 0, 0) != 0 {
		t.Fatal("a top-up without a pack")
	}
	if !domain.ValidPackID("growth.v2") || domain.ValidPackID("") || domain.ValidPackID("a b") {
		t.Fatal("ValidPackID")
	}
}
