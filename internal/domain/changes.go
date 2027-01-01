package domain

import (
	"cmp"
	"reflect"
	"strings"
	"time"

	"github.com/luminyra/till/event"
)

// The changes of payments and subscriptions. What the providers' APIs say
// is the truth, which these methods apply: a payment only moves forward,
// one that succeeded stays so, and a subscription that ended never comes
// back, so that news that comes late or twice changes nothing. Each method
// records the events its change tells of; the caller posts to the ledger
// what its Outcome asks for and saves the aggregate, in one transaction.

// Outcome is what a change of a payment did, for what follows it in the
// same transaction.
type Outcome struct {
	// Succeeded is set when the payment has just succeeded: post it.
	Succeeded bool
	// FeeAdded is set when the payment's fee has just been learned: post
	// it.
	FeeAdded bool
	// Changed is set when something but the time of the last look changed:
	// tell the customer's devices.
	Changed bool
}

// IntentState is what Stripe says of a payment's PaymentIntent.
type IntentState struct {
	ID           string
	Status       Status
	ClientSecret string
	// AmountReceived and Currency are what the intent collected.
	AmountReceived int64
	Currency       string
	// Charge is the intent's latest charge, if any, with whether it is
	// disputed and the fee of its balance transaction.
	Charge      string
	Disputed    bool
	Fee         int64
	FeeCurrency string
	// Failed is set when an attempt to pay failed, which the failure code
	// and message tell of.
	Failed                      bool
	FailureCode, FailureMessage string
}

// ApplyIntent brings the payment up to what Stripe says of its
// PaymentIntent.
func (p *Payment) ApplyIntent(i IntentState, now time.Time) Outcome {
	old := *p
	p.StripePaymentIntent = i.ID
	if p.Flow == IntentFlow && p.Purpose != SubscriptionPurpose && i.ClientSecret != "" {
		p.ClientSecret = i.ClientSecret
	}
	if i.Charge != "" {
		p.StripeCharge = i.Charge
		p.Disputed = p.Disputed || i.Disputed
	}
	switch {
	case p.Status == Succeeded:
		// A payment that succeeded stays so; refunds and disputes are told
		// of apart.
	case p.Status == Canceled && i.Status != Succeeded:
	default:
		p.Status = i.Status
	}
	if i.Failed && p.Status != Succeeded {
		p.FailureCode, p.FailureMessage = i.FailureCode, i.FailureMessage
	} else if p.Status == Succeeded {
		p.FailureCode, p.FailureMessage = "", ""
	}
	var o Outcome
	var events []event.Type
	if p.Status == Succeeded && old.Status != Succeeded {
		p.SucceededAt = now
		o.Succeeded = true
		events = append(events, event.PaymentSucceeded)
	}
	if p.Status == Canceled && old.Status != Canceled {
		events = append(events, event.PaymentCanceled)
	}
	if p.FailureCode != "" && (p.FailureCode != old.FailureCode || p.FailureMessage != old.FailureMessage) {
		events = append(events, event.PaymentFailed)
	}
	if p.Disputed && !old.Disputed {
		events = append(events, event.PaymentDisputed)
	}
	if p.Status == Succeeded && p.Fee == 0 && i.Fee > 0 && strings.EqualFold(i.FeeCurrency, p.Currency) {
		p.Fee = i.Fee
		o.FeeAdded = true
	}
	o.Changed = p.looked(old, now)
	for _, t := range events {
		p.Tell(t, now)
	}
	return o
}

// SessionState is what Stripe says of a Checkout Session.
type SessionState struct {
	ID, URL string
	// PaymentIntent is the intent of a payment's session, once it has one.
	PaymentIntent string
	// Open and Expired say whether the session may still be paid, or
	// expired unpaid.
	Open, Expired bool
}

// ApplySession brings the payment up to what Stripe says of its Checkout
// Session.
func (p *Payment) ApplySession(cs SessionState, now time.Time) Outcome {
	old := *p
	p.StripeCheckoutSession, p.CheckoutURL = cs.ID, cmp.Or(cs.URL, p.CheckoutURL)
	p.StripePaymentIntent = cmp.Or(cs.PaymentIntent, p.StripePaymentIntent)
	canceled := false
	switch {
	case p.Status.Final():
	case cs.Expired:
		p.Status, canceled = Canceled, true
	case p.Status == Pending:
		p.Status = RequiresPayment
	}
	o := Outcome{Changed: p.looked(old, now)}
	if canceled {
		p.Tell(event.PaymentCanceled, now)
	}
	return o
}

// Checkout is what the customer pays a trade with: a page to open, the URL
// of a QR code, the parameters of WeChat's JSAPI or Mini Program, or the
// signed order that an app hands to Alipay's or WeChat's SDK.
type Checkout struct {
	// RedirectURL is the page to open: Alipay's cashier or WeChat Pay's H5.
	RedirectURL string
	// CodeURL is the content of WeChat Pay's Native QR code.
	CodeURL string
	// JSAPI are the parameters of WeChat Pay's JSAPI or Mini Program.
	JSAPI *JSAPIParams
	// OrderString is the signed order of Alipay's app payment.
	OrderString string
	// WeChatApp is what a mobile app pays WeChat Pay with.
	WeChatApp *WeChatAppParams
}

func (p *Payment) setCheckout(c Checkout) {
	p.RedirectURL, p.CodeURL, p.JSAPI, p.OrderString, p.WeChatApp = c.RedirectURL, c.CodeURL, c.JSAPI, c.OrderString, c.WeChatApp
}

// ApplyCheckout records what the customer pays the payment's trade with.
// A payment that is final takes none, and ok is false.
func (p *Payment) ApplyCheckout(c Checkout, now time.Time) (o Outcome, ok bool) {
	if p.Status.Final() {
		return o, false
	}
	old := *p
	p.setCheckout(c)
	if p.Status == Pending {
		p.Status = RequiresPayment
	}
	return Outcome{Changed: p.looked(old, now)}, true
}

// TradeState is what Alipay or WeChat Pay says of a payment's trade.
type TradeState struct {
	// ID is the provider's trade, once it has one.
	ID string
	// Status is the payment status the trade stands for.
	Status Status
	// Failed is set for a trade the provider failed to take, with the
	// provider's State.
	Failed bool
	State  string
}

// ApplyTrade brings the payment up to what its provider says of its
// trade.
func (p *Payment) ApplyTrade(t TradeState, now time.Time) Outcome {
	old := *p
	p.ProviderTrade = cmp.Or(t.ID, p.ProviderTrade)
	switch {
	case p.Status == Succeeded:
		// A payment that succeeded stays so; refunds are told of apart.
	case p.Status == Canceled && t.Status != Succeeded:
	case p.Status == Pending && t.Status == RequiresPayment:
		// Not submitted yet: the submission moves it.
	default:
		p.Status = t.Status
	}
	if t.Failed && p.Status == Canceled {
		p.FailureCode, p.FailureMessage = cmp.Or(p.FailureCode, t.State), cmp.Or(p.FailureMessage, "The provider failed to take the payment.")
	} else if p.Status == Succeeded {
		p.FailureCode, p.FailureMessage = "", ""
	}
	var o Outcome
	var events []event.Type
	if p.Status == Succeeded && old.Status != Succeeded {
		p.SucceededAt = now
		// The payer has paid: what they paid with is no longer needed.
		p.setCheckout(Checkout{RedirectURL: p.RedirectURL})
		o.Succeeded = true
		events = append(events, event.PaymentSucceeded)
	}
	if p.Status == Canceled && old.Status != Canceled {
		// What the customer would pay with is withdrawn; a trade paid all
		// the same still succeeds, by notification or reconciliation.
		p.setCheckout(Checkout{})
		events = append(events, event.PaymentCanceled)
	}
	if p.FailureCode != "" && p.FailureCode != old.FailureCode {
		events = append(events, event.PaymentFailed)
	}
	o.Changed = p.looked(old, now)
	for _, typ := range events {
		p.Tell(typ, now)
	}
	return o
}

// Reject cancels a pending payment that its provider refused to take,
// and reports whether it was pending: one the provider took meanwhile is
// left as it is.
func (p *Payment) Reject(code, message string, now time.Time) bool {
	if p.Status != Pending {
		return false
	}
	p.Status, p.FailureCode, p.FailureMessage = Canceled, code, message
	p.UpdatedAt, p.CheckedAt = now, now
	p.Tell(event.PaymentCanceled, now)
	return true
}

// CancelPending cancels a payment that has not reached its provider, and
// reports whether it had not.
func (p *Payment) CancelPending(now time.Time) bool {
	if p.Status != Pending {
		return false
	}
	p.Status, p.UpdatedAt = Canceled, now
	p.Tell(event.PaymentCanceled, now)
	return true
}

// RecordFee records the provider's fee of the payment, when it has none
// yet, and reports whether it had none.
func (p *Payment) RecordFee(fee int64, now time.Time) bool {
	if p.Fee != 0 {
		return false
	}
	p.Fee, p.UpdatedAt = fee, now
	return true
}

// SettleRefund closes a pending refund of the payment with status, and
// records the refund's event. One that succeeded counts on the payment;
// one that did not says why, with reason.
func (p *Payment) SettleRefund(rf *Refund, status RefundStatus, reason string, now time.Time) {
	rf.Status, rf.UpdatedAt = status, now
	if status != RefundSucceeded {
		rf.FailureReason = cmp.Or(reason, string(status))
		p.TellRefund(event.RefundFailed, *rf, now)
		return
	}
	p.AmountRefunded += rf.Amount
	p.UpdatedAt = now
	p.TellRefund(event.RefundSucceeded, *rf, now)
}

// looked records the time of a look at the provider, and of the change
// when anything else changed since old, which it reports.
func (p *Payment) looked(old Payment, now time.Time) bool {
	p.CheckedAt = now
	if !changed(old, *p) {
		return false
	}
	p.UpdatedAt = now
	return true
}

// changed reports whether anything but the time of the last look changed.
func changed(a, b Payment) bool {
	return a.Status != b.Status || a.ClientSecret != b.ClientSecret || a.CheckoutURL != b.CheckoutURL ||
		a.StripePaymentIntent != b.StripePaymentIntent || a.StripeCheckoutSession != b.StripeCheckoutSession ||
		a.StripeCharge != b.StripeCharge || a.AmountRefunded != b.AmountRefunded || a.Fee != b.Fee ||
		a.FailureCode != b.FailureCode || a.FailureMessage != b.FailureMessage || a.Disputed != b.Disputed ||
		!a.SucceededAt.Equal(b.SucceededAt) || a.ProviderTrade != b.ProviderTrade || a.RedirectURL != b.RedirectURL ||
		a.CodeURL != b.CodeURL || !reflect.DeepEqual(a.JSAPI, b.JSAPI) || a.OrderString != b.OrderString ||
		!reflect.DeepEqual(a.WeChatApp, b.WeChatApp)
}

// SubscriptionState is what Stripe says of a subscription.
type SubscriptionState struct {
	ID, Customer, Item, Price string
	// Plan is the app's plan of Price; empty for a price of no plan.
	Plan                                 string
	Status                               SubscriptionStatus
	CurrentPeriodStart, CurrentPeriodEnd time.Time
	TrialEnd, CanceledAt                 time.Time
	CancelAtPeriodEnd                    bool
	// UpdatePending is set while a change of plan waits for the latest invoice
	// to be paid.
	UpdatePending bool
}

// LatestInvoice is what a subscription keeps of its latest invoice.
type LatestInvoice struct {
	ID string
	// Open is set while the invoice waits to be paid, with the client
	// secret that confirms its payment.
	Open         bool
	ClientSecret string
}

// Apply brings the subscription up to what Stripe says of it. invoice,
// when not nil, records the subscription's latest invoice, with the
// subscription as Stripe left it, and returns what the subscription keeps
// of it. Apply reports whether anything but the time of the last look
// changed.
func (s *Subscription) Apply(st SubscriptionState, now time.Time, invoice func(Subscription) (*LatestInvoice, error)) (bool, error) {
	old := *s
	s.StripeSubscription = st.ID
	s.StripeCustomer = cmp.Or(st.Customer, s.StripeCustomer)
	s.StripeItem = cmp.Or(st.Item, s.StripeItem)
	if st.Price != "" {
		s.StripePrice = st.Price
		s.Plan = cmp.Or(st.Plan, s.Plan)
	}
	if !s.Status.Final() {
		s.Status = st.Status
	}
	if !st.CurrentPeriodEnd.IsZero() {
		s.CurrentPeriodStart, s.CurrentPeriodEnd = st.CurrentPeriodStart, st.CurrentPeriodEnd
	}
	s.TrialEnd = st.TrialEnd
	s.CancelAtPeriodEnd = st.CancelAtPeriodEnd && !s.Status.Final()
	s.CanceledAt = cmp.Or(st.CanceledAt, s.CanceledAt)
	if s.Status != SubIncomplete {
		s.CheckoutURL = ""
	}
	if invoice != nil {
		latest, err := invoice(*s)
		if err != nil {
			*s = old
			return false, err
		}
		if latest != nil {
			s.LatestInvoice = latest.ID
			awaiting := s.Status == SubIncomplete || s.Status == SubPastDue || s.Status == SubUnpaid || st.UpdatePending
			if latest.Open && awaiting {
				s.ClientSecret = cmp.Or(latest.ClientSecret, s.ClientSecret)
			} else {
				s.ClientSecret = ""
			}
		}
	}
	if s.Status.Final() {
		s.ClientSecret = ""
	}
	changed := s.looked(old, now)
	s.tellChanges(old, !old.Settled(), now)
	return changed, nil
}

// tellChanges records the events of a change of the subscription since old,
// which its provider did not have yet when created is set.
func (s *Subscription) tellChanges(old Subscription, created bool, now time.Time) {
	var events []event.Type
	switch {
	case created && !old.Status.Final():
		events = append(events, event.SubscriptionCreated)
	case updated(old, *s) && !(s.Status.Final() && !old.Status.Final()):
		events = append(events, event.SubscriptionUpdated)
	}
	if s.Status.Final() && !old.Status.Final() {
		events = append(events, event.SubscriptionCanceled)
	}
	for _, t := range events {
		s.Tell(t, now)
	}
}

// ApplySession brings a subscription of the checkout flow up to what
// Stripe says of its Checkout Session, and reports whether anything but
// the time of the last look changed. A session that expired before it
// made a subscription ends the subscription.
func (s *Subscription) ApplySession(cs SessionState, now time.Time) bool {
	old := *s
	s.StripeCheckoutSession = cs.ID
	switch {
	case s.Status.Final():
	case cs.Expired && s.StripeSubscription == "":
		s.End(SubIncompleteExpired, now)
		return true
	case s.Status == SubPending:
		s.Status = SubIncomplete
	}
	if cs.Open && s.Status == SubIncomplete {
		s.CheckoutURL = cmp.Or(cs.URL, s.CheckoutURL)
	} else {
		s.CheckoutURL = ""
	}
	return s.looked(old, now)
}

// Settled reports whether a subscription of Stripe's was brought up to what
// Stripe says of it once, which happens after all others that were made for it
// were canceled. Until then StripeSubscription may be there alone: it says which
// one stays, and that there may be others.
func (s Subscription) Settled() bool { return s.StripeCustomer != "" }

// EndPending ends a subscription that has not reached Stripe, and
// reports whether it had not: one Stripe has, or one that ended, is left
// as it is.
func (s *Subscription) EndPending(now time.Time) bool {
	if s.StripeSubscription != "" || s.Status.Final() {
		return false
	}
	s.End(SubCanceled, now)
	return true
}

// End ends a subscription that Stripe does not bill, with status.
func (s *Subscription) End(status SubscriptionStatus, now time.Time) {
	s.Status, s.CheckoutURL, s.ClientSecret, s.CanceledAt = status, "", "", now
	s.UpdatedAt, s.CheckedAt = now, now
	s.Tell(event.SubscriptionCanceled, now)
}

// looked records the time of a look at Stripe, and of the change when
// anything else changed since old, which it reports.
func (s *Subscription) looked(old Subscription, now time.Time) bool {
	s.CheckedAt = now
	if !subscriptionChanged(old, *s) {
		return false
	}
	s.UpdatedAt = now
	return true
}

// updated reports whether a subscription changed in a way that its
// subscription.updated event tells of.
func updated(a, b Subscription) bool {
	return a.Status != b.Status || a.Plan != b.Plan || !a.CurrentPeriodStart.Equal(b.CurrentPeriodStart) ||
		!a.CurrentPeriodEnd.Equal(b.CurrentPeriodEnd) || !a.TrialEnd.Equal(b.TrialEnd) ||
		a.CancelAtPeriodEnd != b.CancelAtPeriodEnd || !a.CanceledAt.Equal(b.CanceledAt)
}

// subscriptionChanged reports whether anything but the time of the last
// look changed.
func subscriptionChanged(a, b Subscription) bool {
	return updated(a, b) || a.StripeSubscription != b.StripeSubscription || a.StripeCheckoutSession != b.StripeCheckoutSession ||
		a.CheckoutURL != b.CheckoutURL || a.ClientSecret != b.ClientSecret || a.LatestInvoice != b.LatestInvoice ||
		a.StripePrice != b.StripePrice || a.StripeItem != b.StripeItem || a.StripeCustomer != b.StripeCustomer ||
		a.AppStoreOriginal != b.AppStoreOriginal || a.OpenPayment != b.OpenPayment
}
