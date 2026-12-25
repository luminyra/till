package domain

import (
	"testing"
	"time"
)

func TestSoldAs(t *testing.T) {
	day := func(d int) time.Time { return time.Date(2026, 12, d, 0, 0, 0, 0, time.UTC) }
	p := Pack{ID: "pts", Credit: 300, AppStoreProducts: []string{"new", "both"}, Earlier: []PackVersion{
		{Until: day(20), Credit: 200, AppStoreProducts: []string{"old", "both"}},
		{Until: day(10), Credit: 100, AppStoreProducts: []string{"old", "first"}},
	}}
	for _, tt := range []struct {
		product string
		at      time.Time
		credit  int64
	}{
		{"both", day(25), 300},
		{"both", day(20), 300},
		{"both", day(15), 200},
		{"both", day(5), 300}, // not sold then: what it sells now.
		{"old", day(15), 200},
		{"old", day(5), 100},
		{"old", day(25), 200}, // bought after the change, with a product still on sale.
		{"first", day(15), 100},
		{"new", day(5), 300},
		{"none", day(15), 0},
	} {
		got, ok := p.SoldAs(tt.product, tt.at)
		if ok != (tt.credit > 0) || got.Credit != tt.credit {
			t.Errorf("%s on the %d: %d, %v; want %d", tt.product, tt.at.Day(), got.Credit, ok, tt.credit)
		}
	}
}

func TestPlanKeepsOldPrices(t *testing.T) {
	p := Plan{StripePrice: "price_2", OldPrices: []string{"price_1"}, AppStoreProducts: []string{"b"}, OldProducts: []string{"a"}}
	for price, want := range map[string]bool{"price_1": true, "price_2": true, "price_3": false, "": false} {
		if p.Bills(price) != want {
			t.Errorf("Bills(%q) = %v", price, !want)
		}
	}
	for product, want := range map[string]bool{"a": true, "b": true, "c": false} {
		if p.Sells(product) != want {
			t.Errorf("Sells(%q) = %v", product, !want)
		}
	}
}
