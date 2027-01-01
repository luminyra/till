package domain_test

import (
	"testing"
	"time"

	"github.com/luminyra/till/internal/domain"
)

func TestRulesTake(t *testing.T) {
	if r := (domain.Rules{}); !r.Takes("USD") || !r.Takes("CNY") {
		t.Error("without a list, a currency is refused")
	}
	if r := (domain.Rules{Currencies: []string{"USD"}}); !r.Takes("USD") || r.Takes("CNY") {
		t.Error("the list is not followed")
	}
}

func TestReconcileTime(t *testing.T) {
	// The evening of the 14th in New York is the 15th in UTC.
	day := time.Date(2026, 12, 14, 21, 0, 0, 0, time.FixedZone("EST", -5*3600))
	for at, want := range map[string]time.Time{
		"00:00": time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC),
		"03:05": time.Date(2026, 12, 15, 3, 5, 0, 0, time.UTC),
		"23:59": time.Date(2026, 12, 15, 23, 59, 0, 0, time.UTC),
	} {
		if got, ok := (domain.Rules{ReconcileAt: at}).ReconcileTime(day); !ok || !got.Equal(want) {
			t.Errorf("%s: %v %v, want %v", at, got, ok, want)
		}
	}
	for _, at := range []string{"", "3:00", "24:00", "12:60", "03:00 ", "03:00\n", "ab:cd"} {
		if _, ok := (domain.Rules{ReconcileAt: at}).ReconcileTime(day); ok || domain.ValidClock(at) {
			t.Errorf("%q is taken for a time of day", at)
		}
	}
}
