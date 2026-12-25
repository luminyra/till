package domain

import (
	"cmp"
	"math/bits"
	"regexp"
	"slices"
	"time"
)

// Pack is a fixed amount of credit an app sells for a fixed price. Its
// credit may be in a currency of the app's own, such as points, that
// nobody pays in.
type Pack struct {
	ID, Name       string
	Amount         int64
	Currency       string
	Credit         int64
	CreditCurrency string
	UserSelectable bool
	// AppStoreProducts are the App Store's consumable products that sell
	// it, at Apple's price of the customer's storefront.
	AppStoreProducts []string
	// Retired packs are not sold any more.
	Retired bool
	// Earlier are what the pack was before, the latest first.
	Earlier []PackVersion
}

// PackVersion is what a pack cost and credited until it was changed.
type PackVersion struct {
	Until            time.Time
	Amount           int64
	Currency         string
	Credit           int64
	CreditCurrency   string
	AppStoreProducts []string
}

// SoldAs returns the pack as it was when an App Store product sold it at a
// time, and false when the product never did. A customer who paid gets what was
// offered then, also when till hears of it later. A purchase of a time when the
// product did not sell the pack yet, or no longer, gets the latest version that
// it sold.
func (p Pack) SoldAs(product string, at time.Time) (Pack, bool) {
	now := PackVersion{Amount: p.Amount, Currency: p.Currency, Credit: p.Credit, CreditCurrency: p.CreditCurrency, AppStoreProducts: p.AppStoreProducts}
	versions := append([]PackVersion{now}, p.Earlier...)
	found := -1
	for i, v := range versions {
		if !slices.Contains(v.AppStoreProducts, product) {
			continue
		}
		if found < 0 {
			found = i
		}
		// The version was in force from the end of the one before it.
		if i+1 == len(versions) || !at.Before(versions[i+1].Until) {
			if i == 0 || at.Before(v.Until) {
				found = i
			}
			break
		}
	}
	if found < 0 {
		return Pack{}, false
	}
	v := versions[found]
	p.Amount, p.Currency, p.Credit, p.CreditCurrency = v.Amount, v.Currency, v.Credit, v.CreditCurrency
	return p, true
}

var packPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// ValidPackID reports whether s may name a pack: 1 to 64 letters, digits
// and ._-.
func ValidPackID(s string) bool { return packPattern.MatchString(s) }

// MaxPackCredit bounds a pack's credit, so that its share of a refund is
// computed without overflow.
const MaxPackCredit = 1_000_000_000

// RefundCredit returns what a refund of amount takes back of a pack's
// credit: its share of what the pack credited, rounded down, and all that
// is left when the refund returns the rest of the payment. taken is the
// credit that earlier refunds, not failed, took back, and pending the
// amount of refunds still pending.
func RefundCredit(p Payment, amount, pending, taken int64) int64 {
	if p.Pack == "" || p.Credit <= 0 || p.Amount <= 0 {
		return 0
	}
	if amount >= p.Refundable(pending) {
		return max(0, p.Credit-taken)
	}
	// In 128 bits: prices of the App Store may be large.
	hi, lo := bits.Mul64(uint64(p.Credit), uint64(max(0, amount)))
	share, _ := bits.Div64(hi, lo, uint64(p.Amount))
	return min(int64(share), max(0, p.Credit-taken))
}

// LotKind says how a lot of credit was had.
type LotKind string

const (
	// LotGranted is credit nobody paid for, which may expire.
	LotGranted LotKind = "grant"
	// LotPurchased is credit a top-up, a pack or a purchased grant bought.
	LotPurchased LotKind = "purchased"
)

// Lot is what one top-up, pack or grant credited a customer, and what is
// left of it to spend.
type Lot struct {
	// ID is the ledger transfer that credited it.
	ID, Account string
	Kind        LotKind
	Amount      int64
	Remaining   int64
	// Expired is what of it expired so far.
	Expired   int64
	ExpiresAt time.Time
	CreatedAt time.Time
}

// Due reports whether what is left of the lot expires by now.
func (l Lot) Due(now time.Time) bool {
	return l.Remaining > 0 && !l.ExpiresAt.IsZero() && !now.Before(l.ExpiresAt)
}

// CompareLots orders lots as credit is taken from them: those that expire,
// soonest first; then granted credit; then purchased; each oldest first.
func CompareLots(a, b Lot) int {
	switch {
	case !a.ExpiresAt.IsZero() && b.ExpiresAt.IsZero():
		return -1
	case a.ExpiresAt.IsZero() && !b.ExpiresAt.IsZero():
		return 1
	}
	if c := a.ExpiresAt.Compare(b.ExpiresAt); c != 0 {
		return c
	}
	if a.Kind != b.Kind {
		if a.Kind == LotGranted {
			return -1
		}
		return 1
	}
	return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID, b.ID))
}

// Take is what is taken of one lot.
type Take struct {
	Lot    string
	Amount int64
}

// Allocate takes amount from lots, in the order they are given, and
// returns what it takes of each and what they lack. It changes the lots'
// Remaining.
func Allocate(lots []Lot, amount int64) (takes []Take, short int64) {
	for i := range lots {
		if amount == 0 {
			break
		}
		n := min(lots[i].Remaining, amount)
		if n <= 0 {
			continue
		}
		lots[i].Remaining -= n
		amount -= n
		takes = append(takes, Take{Lot: lots[i].ID, Amount: n})
	}
	return takes, amount
}

// CreditSplit is what is available of a customer's credit, by kind, and
// what expires first.
type CreditSplit struct {
	Granted, Purchased int64
	Expiring           int64
	NextExpiry         time.Time
}

// Split adds up lots.
func Split(lots []Lot) CreditSplit {
	var s CreditSplit
	for _, l := range lots {
		if l.Remaining <= 0 {
			continue
		}
		if l.Kind == LotGranted {
			s.Granted += l.Remaining
		} else {
			s.Purchased += l.Remaining
		}
		switch {
		case l.ExpiresAt.IsZero():
		case s.NextExpiry.IsZero() || l.ExpiresAt.Before(s.NextExpiry):
			s.NextExpiry, s.Expiring = l.ExpiresAt, l.Remaining
		case l.ExpiresAt.Equal(s.NextExpiry):
			s.Expiring += l.Remaining
		}
	}
	return s
}
