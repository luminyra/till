package domain_test

import (
	"testing"
	"time"

	"github.com/luminyra/till/internal/domain"
)

func day(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", s, time.FixedZone("CST", 8*60*60))
	if err != nil {
		panic(err)
	}
	return t
}

func TestPeriodEnd(t *testing.T) {
	for _, c := range []struct {
		anchor, start string
		interval      domain.Interval
		count         int
		want          string
	}{
		{"2027-01-31 10:00", "2027-01-31 10:00", domain.Month, 1, "2027-02-28 10:00"},
		{"2027-01-31 10:00", "2027-02-28 10:00", domain.Month, 1, "2027-03-31 10:00"},
		{"2027-11-30 10:00", "2027-11-30 10:00", domain.Month, 3, "2028-02-29 10:00"},
		// The day is that of China: it is the 1st there and the 28th in UTC.
		{"2027-03-01 01:00", "2027-03-01 01:00", domain.Month, 1, "2027-04-01 01:00"},
		{"2028-02-29 10:00", "2028-02-29 10:00", domain.Year, 1, "2029-02-28 10:00"},
		{"2028-02-29 10:00", "2031-02-28 10:00", domain.Year, 1, "2032-02-29 10:00"},
		{"2027-12-31 10:00", "2027-12-31 10:00", domain.Week, 2, "2028-01-14 10:00"},
		{"2027-12-31 10:00", "2027-12-31 10:00", domain.Day, 0, "2028-01-01 10:00"},
	} {
		if got := domain.PeriodEnd(day(c.anchor), day(c.start), c.interval, c.count); !got.Equal(day(c.want)) {
			t.Errorf("%+v: %s", c, got)
		}
	}
}

func TestUnused(t *testing.T) {
	now := day("2027-01-11 00:00")
	paid := func(id, from, to string, value int64) domain.Invoice {
		return domain.Invoice{ID: id, Status: domain.InvoicePaid, PeriodStart: day(from), PeriodEnd: day(to), Value: value}
	}
	ahead, current := paid("b", "2027-01-31 00:00", "2027-03-02 00:00", 3000), paid("a", "2027-01-01 00:00", "2027-01-31 00:00", 3000)
	old := paid("z", "2026-12-01 00:00", "2027-02-01 00:00", 9999)
	current.Replaces = true
	void := domain.Invoice{ID: "v", Status: domain.InvoiceVoid, Value: 500}
	list := []domain.Invoice{void, ahead, current, old}
	if got := domain.Unused(list, nil, now); got != 5000 {
		t.Errorf("unused %d", got)
	}
	if got := domain.Unused(list, map[string]int64{"b": 3000, "a": 1500}, now); got != 1000 {
		t.Errorf("unused less refunds %d", got)
	}
	// The largest price over three years does not overflow.
	if got := domain.Unused([]domain.Invoice{paid("m", "2027-01-11 00:00", "2030-01-11 00:00", 99_999_999)}, nil, now); got != 99_999_999 {
		t.Errorf("large %d", got)
	}
}

func TestPeriodRequest(t *testing.T) {
	ok := domain.PeriodRequest{Flow: domain.AlipayPage, IdempotencyKey: "k"}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, r := range map[string]domain.PeriodRequest{
		"stripe":  {Flow: domain.CheckoutFlow, IdempotencyKey: "k", SuccessURL: "https://a.example", CancelURL: "https://a.example"},
		"no flow": {IdempotencyKey: "k"}, "no key": {Flow: domain.AlipayPage}, "no address": {Flow: domain.WeChatH5, IdempotencyKey: "k"},
		"plan": {Flow: domain.AlipayPage, IdempotencyKey: "k", Plan: "no plan"},
	} {
		if r.Validate() == nil {
			t.Errorf("%s: valid", name)
		}
	}
	other := ok
	other.Plan = "pro"
	if ok.Hash() == other.Hash() || domain.PeriodKey("a", "bc") == domain.PeriodKey("ab", "c") {
		t.Error("two requests are told as one")
	}
}

func TestPrepaidEndsOnce(t *testing.T) {
	start := day("2027-01-01 00:00")
	s := domain.NewSubscription("shop", domain.SubscriptionRequest{Customer: "ada", Plan: "pro", Flow: domain.AlipayPage, IdempotencyKey: "k"}, start)
	s.StartTrial(7, start)
	if s.Status != domain.SubTrialing || s.WarnExpiring(start.AddDate(0, 0, 7)) || !s.WarnExpiring(start.AddDate(0, 0, 5)) || s.WarnExpiring(start.AddDate(0, 0, 6)) {
		t.Fatalf("%+v", s)
	}
	if s.Lapse(start.AddDate(0, 0, 6)) {
		t.Fatal("lapsed in its trial")
	}
	s.OpenPayment = "pay_1"
	if !s.Lapse(start.AddDate(0, 0, 7)) || s.Status != domain.SubPastDue || s.Lapse(start.AddDate(0, 0, 8)) {
		t.Fatalf("with a payment under way: %+v", s)
	}
	s.OpenPayment = ""
	if !s.Lapse(start.AddDate(0, 0, 8)) || s.Status != domain.SubCanceled || s.Lapse(start.AddDate(0, 0, 9)) {
		t.Fatalf("%+v", s)
	}
}
