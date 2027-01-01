package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"math/big"
	"time"

	"github.com/luminyra/till/event"
)

// A prepaid subscription is one that the customer pays period by period, with
// Alipay or WeChat Pay, which charge nobody by themselves here. till keeps its
// periods: one that is paid begins where the one before ends, and a
// subscription whose time is over, with no payment under way, ends for good.

// Prepaid reports whether the plan is paid period by period, at a price of its
// own.
func (p Plan) Prepaid() bool { return p.StripePrice == "" && p.Amount > 0 && p.Interval != "" }

// Prepaid reports whether the customer pays the subscription period by period.
func (s Subscription) Prepaid() bool { return s.Provider == Alipay || s.Provider == WeChatPay }

// PeriodRequest is what a period of a prepaid subscription is asked for with.
type PeriodRequest struct {
	// Plan is the plan to pay for; empty for the subscription's own.
	Plan string
	Flow Flow
	// IdempotencyKey names the request among those of the subscription.
	IdempotencyKey        string
	SuccessURL, CancelURL string
	ClientIP, PayerOpenID string
}

// Payment returns the request of the payment of a period.
func (r PeriodRequest) Payment(sub Subscription, plan Plan, amount int64) PaymentRequest {
	description := plan.Name
	if description == "" {
		description = "Subscription " + plan.ID
	}
	return PaymentRequest{Customer: sub.Customer, Purpose: SubscriptionPurpose, Flow: r.Flow, Amount: amount, Currency: plan.Currency,
		Description: description, Reference: sub.ID(), IdempotencyKey: PeriodKey(sub.ID(), r.IdempotencyKey),
		SuccessURL: r.SuccessURL, CancelURL: r.CancelURL, ClientIP: r.ClientIP, PayerOpenID: r.PayerOpenID}
}

// Validate checks a request, but for the plan and its price.
func (r PeriodRequest) Validate() error {
	switch {
	case r.Plan != "" && !ValidPlanID(r.Plan):
		return invalid("plan_id must name one of the app's plans")
	case r.Flow.Provider() != Alipay && r.Flow.Provider() != WeChatPay:
		return invalid("flow must be one of Alipay or WeChat Pay")
	}
	// The rest is as for any payment; what is filled in here is not asked for.
	return PaymentRequest{Customer: "x", Purpose: Order, Flow: r.Flow, Amount: 1, Currency: CNY, IdempotencyKey: r.IdempotencyKey,
		SuccessURL: r.SuccessURL, CancelURL: r.CancelURL, ClientIP: r.ClientIP, PayerOpenID: r.PayerOpenID}.Validate()
}

// Hash fingerprints the request. What a period costs is not part of it, which
// may have changed when the request comes again.
func (r PeriodRequest) Hash() string {
	return digest("period", r.Plan, string(r.Flow), r.SuccessURL, r.CancelURL, r.PayerOpenID)
}

// PeriodKey is the idempotency key that the payment of a period has: the
// request's own may be that of another payment of the app.
func PeriodKey(subscription, key string) string {
	return "till_period:" + digest(subscription, key)
}

func digest(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// china is where the days of a prepaid subscription are counted: its providers
// take money in China alone, which has kept one offset since 1991.
var china = time.FixedZone("CST", 8*60*60)

// PeriodEnd returns when a period that begins at start ends. Months keep the
// day of anchor, where the first one began: from the 31st of January to the
// last of February, and then to the 31st of March.
func PeriodEnd(anchor, start time.Time, interval Interval, count int) time.Time {
	count = max(count, 1)
	from := start.In(china)
	switch interval {
	case Day:
		return from.AddDate(0, 0, count).UTC()
	case Week:
		return from.AddDate(0, 0, 7*count).UTC()
	case Year:
		count *= 12
	}
	y, m, _ := from.Date()
	first := time.Date(y, m+time.Month(count), 1, from.Hour(), from.Minute(), from.Second(), from.Nanosecond(), china)
	last := first.AddDate(0, 1, -1).Day()
	return first.AddDate(0, 0, min(anchor.In(china).Day(), last)-1).UTC()
}

// StartTrial begins a prepaid subscription with a trial, for which nothing is
// paid.
func (s *Subscription) StartTrial(days int, now time.Time) {
	s.Status = SubTrialing
	s.CurrentPeriodStart, s.CurrentPeriodEnd = now, now.In(china).AddDate(0, 0, days).UTC()
	s.TrialEnd, s.PeriodAnchor = s.CurrentPeriodEnd, s.CurrentPeriodEnd
	s.CancelAtPeriodEnd = true
	s.Tell(event.SubscriptionCreated, now)
}

// Await records a payment that the customer may pay a period with.
func (s *Subscription) Await(inv Invoice, p Payment, now time.Time) {
	old := *s
	s.OpenPayment, s.LatestInvoice = p.ID(), inv.ID
	if s.Status == SubPending || s.Status == SubIncomplete {
		s.Status, s.Plan, s.Provider = SubIncomplete, inv.Plan, p.Provider
	}
	s.looked(old, now)
	if old.Status == SubPending {
		s.Tell(event.SubscriptionCreated, now)
	}
}

// PayPeriod adds the period of an invoice that p paid. next is the payment
// still open, if there is one.
func (s *Subscription) PayPeriod(inv *Invoice, p Payment, next string, now time.Time) {
	old := *s
	start := s.CurrentPeriodEnd
	if s.Status == SubIncomplete || inv.Replaces {
		start = now
		s.Plan, s.PeriodAnchor = inv.Plan, now
	}
	if s.Status == SubIncomplete || inv.Replaces || !now.Before(s.CurrentPeriodEnd) {
		// Otherwise it is paid ahead, and the period under way goes on.
		s.CurrentPeriodStart = start
	}
	inv.PeriodStart, inv.PeriodEnd = start, PeriodEnd(s.PeriodAnchor, start, inv.Interval, inv.IntervalCount)
	inv.Status, inv.AmountPaid, inv.AttemptCount, inv.PaidAt, inv.UpdatedAt = InvoicePaid, p.Amount, 1, now, now
	s.CurrentPeriodEnd, s.Status, s.Provider, s.CancelAtPeriodEnd = inv.PeriodEnd, SubActive, p.Provider, true
	s.LatestInvoice, s.OpenPayment = inv.ID, next
	s.looked(old, now)
	s.tellChanges(old, false, now)
	s.TellInvoice(event.InvoicePaid, *inv, &p, now)
}

// LosePayment is told of a payment that came to nothing. next is the one still
// open, if there is one: without one a subscription ends that was never paid,
// or whose time is over.
func (s *Subscription) LosePayment(next string, now time.Time) {
	s.OpenPayment, s.UpdatedAt, s.CheckedAt = next, now, now
	switch {
	case next != "":
	case s.Status == SubIncomplete:
		s.End(SubIncompleteExpired, now)
	case !now.Before(s.CurrentPeriodEnd):
		s.End(SubCanceled, now)
	}
}

// Lapse ends a prepaid subscription whose time is over, or keeps it past due
// while a payment is under way. It reports whether it changed.
func (s *Subscription) Lapse(now time.Time) bool {
	switch {
	case s.Status.Final() || s.Status == SubIncomplete || now.Before(s.CurrentPeriodEnd):
		return false
	case s.OpenPayment == "":
		s.End(SubCanceled, now)
		return true
	case s.Status == SubPastDue:
		return false
	}
	old := *s
	s.Status = SubPastDue
	s.looked(old, now)
	s.tellChanges(old, false, now)
	return true
}

// WarnExpiring tells, once for each end, that the paid time ends soon.
func (s *Subscription) WarnExpiring(now time.Time) bool {
	if s.Status != SubTrialing && s.Status != SubActive || s.ExpiryTold.Equal(s.CurrentPeriodEnd) || !now.Before(s.CurrentPeriodEnd) {
		return false
	}
	s.ExpiryTold = s.CurrentPeriodEnd
	s.Tell(event.SubscriptionExpiring, now)
	return true
}

// Unused returns what the time that is paid and not over is worth at now.
// invoices are the subscription's, newest first, and refunded is what was given
// back of each, by ID. Those from before the last change of plan are left out:
// the change took what was left of them.
func Unused(invoices []Invoice, refunded map[string]int64, now time.Time) int64 {
	var total int64
	for _, inv := range invoices {
		if inv.Status != InvoicePaid || inv.PeriodEnd.IsZero() {
			continue
		}
		whole := inv.PeriodEnd.Sub(inv.PeriodStart)
		left := inv.PeriodEnd.Sub(now)
		if value := inv.Value - refunded[inv.ID]; value > 0 && left > 0 && whole > 0 {
			// Nanoseconds times fen do not fit an int64.
			share := new(big.Int).Mul(big.NewInt(value), big.NewInt(int64(min(left, whole))))
			total += share.Div(share, big.NewInt(int64(whole))).Int64()
		}
		if inv.Replaces {
			break
		}
	}
	return total
}
