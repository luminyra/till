package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/luminyra/writ"
)

// SubscriptionPurpose is the purpose of the payment of a subscription's
// invoice. Its amount is income, as an order's.
const SubscriptionPurpose Purpose = "subscription"

// Interval is how often a plan bills.
type Interval string

const (
	Day   Interval = "day"
	Week  Interval = "week"
	Month Interval = "month"
	Year  Interval = "year"
)

// Bills reports whether the plan bills, or once billed, a Stripe Price.
func (p Plan) Bills(price string) bool {
	return price != "" && (p.StripePrice == price || slices.Contains(p.OldPrices, price))
}

// Sells reports whether an App Store product sells, or once sold, the plan.
func (p Plan) Sells(product string) bool {
	return slices.Contains(p.AppStoreProducts, product) || slices.Contains(p.OldProducts, product)
}

// Plan is a price an app offers: configured in till, and priced by Stripe or,
// inside an app, by the App Store, or there too, to be paid period by period.
type Plan struct {
	// ID is the app's name for the plan, such as pro-monthly.
	ID   string
	Name string
	// StripePrice is the recurring Stripe Price the plan bills; empty for a
	// plan sold in the App Store alone.
	StripePrice string
	// AppStoreProducts are the App Store's auto-renewable subscriptions that
	// sell the plan.
	AppStoreProducts []string
	// TrialDays is the free trial of a new subscription of a customer who had
	// none in the app before.
	TrialDays int
	// UserSelectable lets users subscribe themselves to the plan.
	UserSelectable bool
	// Retired plans take no new subscription. Those there are go on.
	Retired bool
	// OldPrices are the Stripe Prices that the plan billed before StripePrice,
	// and OldProducts the products that sold it before AppStoreProducts: a
	// subscription that has one of them still is of the plan.
	OldPrices, OldProducts []string

	// Flows are those that new subscriptions can be paid with now.
	Flows []Flow

	// The price of its own of a prepaid plan, or read from the price at Stripe;
	// Priced is false until it is.
	Priced        bool
	Amount        int64
	Currency      string
	Interval      Interval
	IntervalCount int
}

var planPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// ValidPlanID reports whether s may name a plan: 1 to 64 letters, digits
// and ._-.
func ValidPlanID(s string) bool { return planPattern.MatchString(s) }

// SubscriptionStatus is where a subscription stands, as Stripe or the App
// Store says.
type SubscriptionStatus string

const (
	// SubPending is recorded, but not at Stripe yet.
	SubPending           SubscriptionStatus = "pending"
	SubIncomplete        SubscriptionStatus = "incomplete"
	SubTrialing          SubscriptionStatus = "trialing"
	SubActive            SubscriptionStatus = "active"
	SubPastDue           SubscriptionStatus = "past_due"
	SubUnpaid            SubscriptionStatus = "unpaid"
	SubCanceled          SubscriptionStatus = "canceled"
	SubIncompleteExpired SubscriptionStatus = "incomplete_expired"
)

// Final reports whether a subscription in s has ended for good.
func (s SubscriptionStatus) Final() bool { return s == SubCanceled || s == SubIncompleteExpired }

// Subscription bills an app's customer for a plan, again and again. It is
// an aggregate, as a Payment is; its invoices change with it.
type Subscription struct {
	writ.Root
	App, Customer, Plan   string
	Flow                  Flow
	Status                SubscriptionStatus
	Reference             string
	Metadata              map[string]string
	IdempotencyKey        string
	RequestHash           string
	SuccessURL, CancelURL string
	// TrialDays is the trial asked for: zero takes the plan's, if the customer
	// had none before, a negative number none.
	TrialDays int

	StripeCustomer        string
	StripeSubscription    string
	StripeItem            string
	StripePrice           string
	StripeCheckoutSession string
	CheckoutURL           string
	// ClientSecret confirms the payment of the latest open invoice.
	ClientSecret string
	// LatestInvoice is till's ID of the latest invoice.
	LatestInvoice string

	CurrentPeriodStart, CurrentPeriodEnd, TrialEnd time.Time
	CancelAtPeriodEnd                              bool
	CanceledAt                                     time.Time

	// Provider bills it: Stripe or the App Store; or it took the last payment of
	// a prepaid one.
	Provider Provider
	// OpenPayment is the payment that a prepaid subscription waits for, and
	// Payment the same one, for who asked for it: it is not stored.
	OpenPayment string
	Payment     *Payment
	// PeriodAnchor is where the first period of a prepaid one began, and
	// ExpiryTold the end that the app was last warned of.
	PeriodAnchor, ExpiryTold time.Time
	// AppStoreOriginal is the original transaction by which the App Store
	// knows it. A customer who subscribes again after it ended gets another
	// subscription of till's with the same original transaction.
	AppStoreOriginal string
	// AppStoreSignedAt is when the App Store signed the state that the
	// subscription has: an older one changes nothing.
	AppStoreSignedAt time.Time

	CreatedAt, UpdatedAt time.Time
	// CheckedAt is when till last read the subscription from its provider.
	CheckedAt time.Time
}

// ManageURL returns the page where the customer manages a subscription that
// till cannot change: Apple's, for one that the App Store bills.
func (s Subscription) ManageURL() string {
	if s.Provider == AppStore {
		return AppStoreManageURL
	}
	return ""
}

// AppStoreManageURL is Apple's page of the customer's subscriptions, which
// opens the App Store on their device:
// https://developer.apple.com/documentation/storekit/handling-subscriptions-billing.
const AppStoreManageURL = "https://apps.apple.com/account/subscriptions"

// SubscriptionRequest is what an app asks to subscribe a customer to.
type SubscriptionRequest struct {
	Customer       string
	Plan           string
	Flow           Flow
	Reference      string
	Metadata       map[string]string
	IdempotencyKey string
	SuccessURL     string
	CancelURL      string
	TrialDays      int
	// ClientIP and PayerOpenID are for WeChat Pay, as a payment's.
	ClientIP, PayerOpenID string
}

// Period returns the request of the first period of a prepaid subscription.
func (r SubscriptionRequest) Period() PeriodRequest {
	return PeriodRequest{Flow: r.Flow, IdempotencyKey: r.IdempotencyKey, SuccessURL: r.SuccessURL, CancelURL: r.CancelURL,
		ClientIP: r.ClientIP, PayerOpenID: r.PayerOpenID}
}

func (r SubscriptionRequest) prepaid() bool {
	return r.Flow.Provider() == Alipay || r.Flow.Provider() == WeChatPay
}

// Validate checks a request.
func (r SubscriptionRequest) Validate() error {
	switch {
	case !ValidKey(r.Customer):
		return invalid("customer_id must be 1 to 128 letters, digits and ._:@/+=-")
	case !ValidPlanID(r.Plan):
		return invalid("plan_id must name one of the app's plans")
	case r.Flow.Provider() != Stripe && !r.prepaid():
		return invalid("flow must be payment_intent, checkout or one of Alipay or WeChat Pay")
	case !ValidKey(r.IdempotencyKey):
		return invalid("idempotency_key is required: 1 to 128 letters, digits and ._:@/+=-")
	case len(r.Reference) > 200 || !utf8.ValidString(r.Reference):
		return invalid("reference must be at most 200 bytes of UTF-8")
	case r.TrialDays > 730:
		return invalid("trial_days must be at most 730")
	case r.Flow == CheckoutFlow && (!absoluteURL(r.SuccessURL) || r.CancelURL != "" && !absoluteURL(r.CancelURL)):
		return invalid("a checkout needs an absolute https success_url, and cancel_url if set")
	}
	if r.prepaid() {
		if err := r.Period().Validate(); err != nil {
			return err
		}
	}
	return ValidMetadata(r.Metadata)
}

// Hash fingerprints the request, so that a retry under the same key is
// told from a different request.
func (r SubscriptionRequest) Hash() string {
	h := sha256.New()
	for _, s := range []string{r.Customer, r.Plan, string(r.Flow), r.Reference, r.SuccessURL, r.CancelURL, strconv.Itoa(r.TrialDays)} {
		h.Write([]byte(s))
		h.Write([]byte{0})
	}
	for _, k := range slices.Sorted(maps.Keys(r.Metadata)) {
		h.Write([]byte(k + "\x00" + r.Metadata[k] + "\x00"))
	}
	// Written only when set, so that the hashes of earlier requests hold.
	if r.PayerOpenID != "" {
		h.Write([]byte("openid\x00" + r.PayerOpenID + "\x00"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// NewSubscription returns a pending subscription of the request.
func NewSubscription(app string, r SubscriptionRequest, now time.Time) Subscription {
	return Subscription{
		Root: writ.NewRoot(NewID("sub")), App: app, Customer: r.Customer, Plan: r.Plan, Flow: r.Flow, Status: SubPending,
		Reference: r.Reference, Metadata: maps.Clone(r.Metadata), IdempotencyKey: r.IdempotencyKey, RequestHash: r.Hash(),
		SuccessURL: r.SuccessURL, CancelURL: r.CancelURL, TrialDays: r.TrialDays, Provider: r.Flow.Provider(), CreatedAt: now, UpdatedAt: now,
	}
}

// InvoiceStatus is where an invoice stands.
type InvoiceStatus string

const (
	InvoiceOpen          InvoiceStatus = "open"
	InvoicePaid          InvoiceStatus = "paid"
	InvoiceVoid          InvoiceStatus = "void"
	InvoiceUncollectible InvoiceStatus = "uncollectible"
)

// rank orders invoice statuses: an invoice moves up, never down. An
// uncollectible invoice may still be paid or voided.
func (s InvoiceStatus) rank() int {
	switch s {
	case InvoiceUncollectible:
		return 1
	case InvoicePaid, InvoiceVoid:
		return 2
	}
	return 0
}

// Final reports whether an invoice in s changes no more.
func (s InvoiceStatus) Final() bool { return s.rank() == 2 }

// Next returns the status an invoice in s takes when Stripe says next: s
// itself when next would move it back.
func (s InvoiceStatus) Next(next InvoiceStatus) InvoiceStatus {
	if s == "" || next.rank() > s.rank() {
		return next
	}
	return s
}

// Invoice is one bill of a subscription.
type Invoice struct {
	ID, App, SubscriptionID string
	// PaymentID is the payment of purpose subscription that paid it.
	PaymentID           string
	StripeInvoice       string
	StripePaymentIntent string
	// AppStoreTransaction is the transaction that charged a period of a
	// subscription of the App Store, which has no invoices of its own.
	AppStoreTransaction string
	AmountDue           int64
	AmountPaid          int64
	Currency            string
	Status              InvoiceStatus
	PeriodStart         time.Time
	PeriodEnd           time.Time
	HostedURL           string
	AttemptCount        int
	// FailedAttempts are the failed attempts till told of.
	FailedAttempts int
	NextAttemptAt  time.Time
	CreatedAt      time.Time
	UpdatedAt      time.Time
	PaidAt         time.Time
	CheckedAt      time.Time
	// Of a prepaid subscription: the plan whose period it is for, with the
	// plan's interval and its price, Value, and whether it changes the plan at
	// once, less what was left of the one before.
	Plan          string
	Interval      Interval
	IntervalCount int
	Value         int64
	Replaces      bool
}

// ID returns the subscription's ID, as Root does, on a value too.
func (s Subscription) ID() string { return s.Root.ID() }

// Version returns the version the subscription was loaded at, as Root does,
// on a value too.
func (s Subscription) Version() int64 { return s.Root.Version() }
