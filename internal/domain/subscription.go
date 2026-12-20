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

// Plan is a price an app offers: configured in till, and priced by Stripe.
type Plan struct {
	// ID is the app's name for the plan, such as pro-monthly.
	ID   string
	Name string
	// StripePrice is the recurring Stripe Price the plan bills.
	StripePrice string
	// TrialDays is the free trial of a new subscription.
	TrialDays int
	// UserSelectable lets users subscribe themselves to the plan.
	UserSelectable bool

	// Read from the price at Stripe; Priced is false until it is.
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

// SubscriptionStatus is where a subscription stands, as Stripe says.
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
	// TrialDays is the trial asked for: zero takes the plan's, a negative
	// number none.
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

	CreatedAt, UpdatedAt time.Time
	// CheckedAt is when till last read the subscription from Stripe.
	CheckedAt time.Time
}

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
}

// Validate checks a request.
func (r SubscriptionRequest) Validate() error {
	switch {
	case !ValidKey(r.Customer):
		return invalid("customer_id must be 1 to 128 letters, digits and ._:@/+=-")
	case !ValidPlanID(r.Plan):
		return invalid("plan_id must name one of the app's plans")
	case r.Flow != IntentFlow && r.Flow != CheckoutFlow:
		return invalid("flow must be payment_intent or checkout")
	case !ValidKey(r.IdempotencyKey):
		return invalid("idempotency_key is required: 1 to 128 letters, digits and ._:@/+=-")
	case len(r.Reference) > 200 || !utf8.ValidString(r.Reference):
		return invalid("reference must be at most 200 bytes of UTF-8")
	case r.TrialDays > 730:
		return invalid("trial_days must be at most 730")
	case r.Flow == CheckoutFlow && (!absoluteURL(r.SuccessURL) || r.CancelURL != "" && !absoluteURL(r.CancelURL)):
		return invalid("a checkout needs an absolute https success_url, and cancel_url if set")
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
	return hex.EncodeToString(h.Sum(nil))
}

// NewSubscription returns a pending subscription of the request.
func NewSubscription(app string, r SubscriptionRequest, now time.Time) Subscription {
	return Subscription{
		Root: writ.NewRoot(NewID("sub_")), App: app, Customer: r.Customer, Plan: r.Plan, Flow: r.Flow, Status: SubPending,
		Reference: r.Reference, Metadata: maps.Clone(r.Metadata), IdempotencyKey: r.IdempotencyKey, RequestHash: r.Hash(),
		SuccessURL: r.SuccessURL, CancelURL: r.CancelURL, TrialDays: r.TrialDays, CreatedAt: now, UpdatedAt: now,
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
}

// ID returns the subscription's ID, as Root does, on a value too.
func (s Subscription) ID() string { return s.Root.ID() }

// Version returns the version the subscription was loaded at, as Root does,
// on a value too.
func (s Subscription) Version() int64 { return s.Root.Version() }
