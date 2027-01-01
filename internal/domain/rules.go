package domain

import (
	"regexp"
	"slices"
	"time"
)

// OnlyCNY reports whether a provider takes payments in CNY alone.
func OnlyCNY(p Provider) bool { return p == Alipay || p == WeChatPay }

// The bounds of Rules.
const (
	MaxCurrencies    = 200
	MinReconcileDays = 1
	MaxReconcileDays = 31
)

// Rules hold for a till as a whole, which has one ledger and one account at each
// provider for all of its apps.
type Rules struct {
	// Currencies are those new payments may be made in; empty is any. What was
	// begun in another goes on: its notifications, refunds, invoices and
	// reconciliation do not look here.
	Currencies []string
	// ReconcileAt is the time of day, UTC, hh:mm, when the daily reconciliation
	// runs, of the ReconcileDays days before.
	ReconcileAt   string
	ReconcileDays int
}

// Takes reports whether new payments may be made in a currency.
func (r Rules) Takes(currency string) bool {
	return len(r.Currencies) == 0 || slices.Contains(r.Currencies, currency)
}

var clockPattern = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

// ValidClock reports whether s is a time of day, hh:mm.
func ValidClock(s string) bool { return clockPattern.MatchString(s) }

// ReconcileTime returns when the daily reconciliation of the date of day, in UTC,
// is due, and false without a time of day.
func (r Rules) ReconcileTime(day time.Time) (time.Time, bool) {
	if !ValidClock(r.ReconcileAt) {
		return time.Time{}, false
	}
	at, _ := time.Parse("15:04", r.ReconcileAt)
	return Date(day).Add(time.Duration(at.Hour())*time.Hour + time.Duration(at.Minute())*time.Minute), true
}

// Date returns the start of the day of t, in UTC.
func Date(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}
