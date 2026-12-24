package domain

import (
	"cmp"
	"time"

	"github.com/luminyra/till/event"
	"github.com/luminyra/writ"
)

// Purchases made in Apple's App Store. The customer pays Apple in the app,
// and till learns of it afterwards: a payment of the App Store is recorded
// when it has succeeded, and a subscription as Apple says it stands.

// AppStorePurchase is a transaction of the App Store that a customer paid,
// as a payment records it.
type AppStorePurchase struct {
	Transaction string
	// Amount is what the customer paid, in Currency's smallest unit.
	Amount   int64
	Currency string
	SignedAt time.Time
}

// AppStoreKey is the idempotency key that an App Store transaction is
// recorded under. No request can name it: a key of a caller's has no '#'.
func AppStoreKey(transaction string) string { return "appstore#" + transaction }

// NewAppStorePayment returns the payment of a purchase, which succeeded.
func NewAppStorePayment(app, customer string, purpose Purpose, a AppStorePurchase, now time.Time) Payment {
	key := AppStoreKey(a.Transaction)
	return Payment{
		Root: writ.NewRoot(NewID("pay")), App: app, Customer: customer, Purpose: purpose, Flow: AppStoreFlow, Provider: AppStore,
		Amount: a.Amount, Currency: a.Currency, Status: Succeeded, IdempotencyKey: key, RequestHash: key, ProviderTrade: a.Transaction,
		CreatedAt: now, UpdatedAt: now, SucceededAt: now, CheckedAt: now, AppStoreSignedAt: a.SignedAt,
	}
}

// PaidInAppStore records the event of a new payment of the App Store, once
// it says all of what was bought.
func (p *Payment) PaidInAppStore() { p.Tell(event.PaymentSucceeded, p.SucceededAt) }

// ReverseRefund takes a refund of the payment back that succeeded, as when
// the App Store reversed it after a dispute: the refund is canceled, and
// what it returned counts as paid again.
func (p *Payment) ReverseRefund(rf *Refund, now time.Time) {
	rf.Status, rf.FailureReason, rf.UpdatedAt = RefundCanceled, "refund_reversed", now
	p.AmountRefunded -= rf.Amount
	p.UpdatedAt = now
	p.TellRefund(event.RefundFailed, *rf, now)
}

// AppStoreState is what the App Store says of a subscription.
type AppStoreState struct {
	Original string
	Plan     string
	Status   SubscriptionStatus
	// PeriodStart and PeriodEnd are of the latest transaction.
	PeriodStart, PeriodEnd time.Time
	// TrialEnd is the end of a free trial; zero for a period that is paid.
	TrialEnd time.Time
	// EndedAt is when a subscription ended.
	EndedAt time.Time
	// EndsWithPeriod is set when the customer turned its renewal off.
	EndsWithPeriod bool
	SignedAt       time.Time
}

// NewAppStoreSubscription returns a subscription that the App Store bills,
// before ApplyAppStore.
func NewAppStoreSubscription(app, customer string, st AppStoreState, now time.Time) Subscription {
	id := NewID("sub")
	return Subscription{
		Root: writ.NewRoot(id), App: app, Customer: customer, Plan: st.Plan, Flow: AppStoreFlow, Status: SubPending, Provider: AppStore,
		IdempotencyKey: AppStoreKey(st.Original + "#" + id), RequestHash: st.Original, CreatedAt: now, UpdatedAt: now,
	}
}

// ApplyAppStore brings the subscription up to what the App Store says of it,
// and reports whether anything but the time of the last look changed. A
// state signed before the one the subscription has changes nothing, and a
// subscription that ended stays so.
func (s *Subscription) ApplyAppStore(st AppStoreState, now time.Time) bool {
	old := *s
	if st.SignedAt.Before(s.AppStoreSignedAt) {
		return s.looked(old, now)
	}
	s.AppStoreOriginal, s.AppStoreSignedAt = st.Original, st.SignedAt
	if !s.Status.Final() {
		s.Plan, s.Status = st.Plan, st.Status
		s.CurrentPeriodStart, s.CurrentPeriodEnd, s.TrialEnd = st.PeriodStart, st.PeriodEnd, st.TrialEnd
		s.CancelAtPeriodEnd = st.EndsWithPeriod && !s.Status.Final()
		if s.Status.Final() {
			s.CanceledAt = cmp.Or(st.EndedAt, now)
		}
	}
	changed := s.looked(old, now)
	s.tellChanges(old, old.AppStoreOriginal == "", now)
	return changed
}
