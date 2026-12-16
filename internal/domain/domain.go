// Package domain holds till's records and their rules: payments, refunds,
// spends of prepaid credit, plans, subscriptions and their invoices, the errors till reports, and the accounts
// of the ledger that they post to. It knows nothing of Stripe, SQL or gRPC.
package domain

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/luminyra/errs"
)

// Errors that till reports. Each carries a TILL_ code and a public message
// for the caller.
var (
	ErrInvalid            = sentinel("TILL_INVALID_ARGUMENT", "The request is not valid.")
	ErrNotFound           = sentinel("TILL_NOT_FOUND", "No such payment, refund, spend, plan, subscription or invoice.")
	ErrForbidden          = sentinel("TILL_FORBIDDEN", "The caller may not do this.")
	ErrConflict           = sentinel("TILL_IDEMPOTENCY_CONFLICT", "The idempotency key was used for a different request.")
	ErrNotRefundable      = sentinel("TILL_NOT_REFUNDABLE", "The payment cannot be refunded for that amount.")
	ErrNotCancelable      = sentinel("TILL_NOT_CANCELABLE", "The payment has succeeded and cannot be canceled.")
	ErrInsufficientCredit = sentinel("TILL_INSUFFICIENT_CREDIT", "Not enough credit is available.")
	ErrSpendClosed        = sentinel("TILL_SPEND_CLOSED", "The spend is no longer held.")
	ErrSubscriptionEnded  = sentinel("TILL_SUBSCRIPTION_ENDED", "The subscription has ended.")
	ErrStripeUnavailable  = sentinel("TILL_STRIPE_UNAVAILABLE", "Stripe could not be reached. Try again with the same idempotency key.")
	ErrStripeRejected     = sentinel("TILL_STRIPE_REJECTED", "Stripe refused the request.")
)

func sentinel(code, public string) error {
	return errs.Sentinel("till: "+strings.ToLower(strings.ReplaceAll(strings.TrimPrefix(code, "TILL_"), "_", " ")),
		errs.Code.Attr(code), errs.Public.Attr(public))
}

// Fail returns kind with details for the log, and a public message when
// public is not empty.
func Fail(kind error, public, format string, args ...any) error {
	err := errs.Errorf("%w: "+format, append([]any{kind}, args...)...)
	if public != "" {
		err = errs.Wrap(err, "", errs.Public.Attr(public))
	}
	return err
}

// Purpose says what a payment pays for.
type Purpose string

const (
	Order Purpose = "order"
	TopUp Purpose = "top_up"
)

// Flow says how a customer pays.
type Flow string

const (
	IntentFlow   Flow = "payment_intent"
	CheckoutFlow Flow = "checkout"
)

// Status is where a payment stands.
type Status string

const (
	Pending         Status = "pending"
	RequiresPayment Status = "requires_payment"
	RequiresAction  Status = "requires_action"
	Processing      Status = "processing"
	Succeeded       Status = "succeeded"
	Canceled        Status = "canceled"
)

// Final reports whether a payment in s can no longer be paid.
func (s Status) Final() bool { return s == Succeeded || s == Canceled }

// Payment is a payment of an app's customer.
type Payment struct {
	ID, App, Customer string
	Purpose           Purpose
	Flow              Flow
	Amount            int64
	Currency          string
	Status            Status
	Description       string
	Reference         string
	Metadata          map[string]string
	IdempotencyKey    string
	// RequestHash fingerprints what the request asked for, to tell a retry
	// from another request under the same key.
	RequestHash  string
	SuccessURL   string
	CancelURL    string
	ReceiptEmail string

	ClientSecret          string
	CheckoutURL           string
	StripePaymentIntent   string
	StripeCheckoutSession string
	StripeCharge          string

	AmountRefunded int64
	Fee            int64
	FailureCode    string
	FailureMessage string
	Disputed       bool

	CreatedAt, UpdatedAt, SucceededAt time.Time
	// CheckedAt is when till last read the payment from Stripe.
	CheckedAt time.Time
}

// PaymentRequest is what an app asks to be paid.
type PaymentRequest struct {
	Customer       string
	Purpose        Purpose
	Flow           Flow
	Amount         int64
	Currency       string
	Description    string
	Reference      string
	Metadata       map[string]string
	IdempotencyKey string
	SuccessURL     string
	CancelURL      string
	ReceiptEmail   string
}

var (
	currencyPattern = regexp.MustCompile(`^[A-Z]{3}$`)
	keyPattern      = regexp.MustCompile(`^[A-Za-z0-9._:@/+=-]{1,128}$`)
	emailPattern    = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)
)

// ValidKey reports whether s may name a customer, an idempotency key or a
// spend: 1 to 128 letters, digits and ._:@/+=-.
func ValidKey(s string) bool { return keyPattern.MatchString(s) }

// ValidCurrency reports whether s is three upper-case letters.
func ValidCurrency(s string) bool { return currencyPattern.MatchString(s) }

// Normalize upper-cases the currency and fills in the default flow.
func (r *PaymentRequest) Normalize() {
	r.Currency = strings.ToUpper(strings.TrimSpace(r.Currency))
	if r.Flow == "" {
		r.Flow = IntentFlow
	}
}

// Validate checks a request.
func (r PaymentRequest) Validate() error {
	switch {
	case !ValidKey(r.Customer):
		return invalid("customer_id must be 1 to 128 letters, digits and ._:@/+=-")
	case r.Purpose != Order && r.Purpose != TopUp:
		return invalid("purpose must be order or top_up")
	case r.Flow != IntentFlow && r.Flow != CheckoutFlow:
		return invalid("flow must be payment_intent or checkout")
	case r.Amount <= 0 || r.Amount > 99_999_999:
		return invalid("amount must be from 1 to 99999999 in the currency's smallest unit")
	case !ValidCurrency(r.Currency):
		return invalid("currency must be an ISO 4217 code such as USD")
	case !ValidKey(r.IdempotencyKey):
		return invalid("idempotency_key is required: 1 to 128 letters, digits and ._:@/+=-")
	case len(r.Description) > 500 || !utf8.ValidString(r.Description):
		return invalid("description must be at most 500 bytes of UTF-8")
	case len(r.Reference) > 200 || !utf8.ValidString(r.Reference):
		return invalid("reference must be at most 200 bytes of UTF-8")
	case r.ReceiptEmail != "" && !emailPattern.MatchString(r.ReceiptEmail):
		return invalid("receipt_email is not an email address")
	case r.Flow == CheckoutFlow && (!absoluteURL(r.SuccessURL) || r.CancelURL != "" && !absoluteURL(r.CancelURL)):
		return invalid("a checkout needs an absolute https success_url, and cancel_url if set")
	}
	return ValidMetadata(r.Metadata)
}

func absoluteURL(s string) bool {
	return len(s) <= 2048 && (strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://localhost") || strings.HasPrefix(s, "http://127.0.0.1"))
}

// ValidMetadata checks metadata against Stripe's limits, keeping the till_
// keys for till.
func ValidMetadata(m map[string]string) error {
	if len(m) > 40 {
		return invalid("metadata has more than 40 keys")
	}
	for k, v := range m {
		if k == "" || len(k) > 40 || strings.ContainsAny(k, "[]") || strings.HasPrefix(k, "till_") || len(v) > 500 ||
			!utf8.ValidString(k) || !utf8.ValidString(v) {
			return invalid("metadata key " + k + ": keys are 1 to 40 bytes without brackets or the till_ prefix, values at most 500")
		}
	}
	return nil
}

func invalid(public string) error { return Fail(ErrInvalid, public, "%s", public) }

// Hash fingerprints the request, so that a retry under the same key is
// told from a different request.
func (r PaymentRequest) Hash() string {
	h := sha256.New()
	for _, s := range []string{r.Customer, string(r.Purpose), string(r.Flow), strconv.FormatInt(r.Amount, 10), r.Currency, r.Description,
		r.Reference, r.SuccessURL, r.CancelURL, r.ReceiptEmail} {
		h.Write([]byte(s))
		h.Write([]byte{0})
	}
	for _, k := range slices.Sorted(maps.Keys(r.Metadata)) {
		h.Write([]byte(k + "\x00" + r.Metadata[k] + "\x00"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// NewPayment returns a pending payment of the request.
func NewPayment(app string, r PaymentRequest, now time.Time) Payment {
	return Payment{
		ID: NewID("pay_"), App: app, Customer: r.Customer, Purpose: r.Purpose, Flow: r.Flow,
		Amount: r.Amount, Currency: r.Currency, Status: Pending, Description: r.Description, Reference: r.Reference,
		Metadata: maps.Clone(r.Metadata), IdempotencyKey: r.IdempotencyKey, RequestHash: r.Hash(),
		SuccessURL: r.SuccessURL, CancelURL: r.CancelURL, ReceiptEmail: r.ReceiptEmail,
		CreatedAt: now, UpdatedAt: now,
	}
}

// Refundable returns what is left to refund, less the refunds pending.
func (p Payment) Refundable(pending int64) int64 {
	if p.Status != Succeeded {
		return 0
	}
	return max(0, p.Amount-p.AmountRefunded-pending)
}

// RefundStatus is where a refund stands.
type RefundStatus string

const (
	RefundPending   RefundStatus = "pending"
	RefundSucceeded RefundStatus = "succeeded"
	RefundFailed    RefundStatus = "failed"
	RefundCanceled  RefundStatus = "canceled"
)

// Final reports whether a refund in s changes no more.
func (s RefundStatus) Final() bool { return s != RefundPending }

// Refund returns money of a payment.
type Refund struct {
	ID, App, PaymentID string
	Amount             int64
	Currency           string
	Status             RefundStatus
	Reason             string
	FailureReason      string
	StripeRefund       string
	IdempotencyKey     string
	// External is true for a refund made in Stripe's dashboard, which till
	// learned of by webhook.
	External                        bool
	CreatedAt, UpdatedAt, CheckedAt time.Time
}

// RefundReasons are the reasons Stripe takes.
var RefundReasons = []string{"", "duplicate", "fraudulent", "requested_by_customer"}

// NewID returns a new ID with prefix: 26 characters of a time-ordered
// random ID in Crockford's base 32.
func NewID(prefix string) string {
	var b [16]byte
	ms := uint64(time.Now().UnixMilli())
	for i := range 6 {
		b[i] = byte(ms >> (40 - 8*i))
	}
	_, _ = rand.Read(b[6:])
	const alphabet = "0123456789abcdefghjkmnpqrstvwxyz"
	out := make([]byte, 26)
	// 128 bits in 26 characters of 5 bits, the first carrying 3.
	var acc uint64
	bits := 0
	j := 25
	for i := 15; i >= 0; i-- {
		acc |= uint64(b[i]) << bits
		bits += 8
		for bits >= 5 && j >= 0 {
			out[j] = alphabet[acc&31]
			acc >>= 5
			bits -= 5
			j--
		}
	}
	if j >= 0 {
		out[j] = alphabet[acc&31]
	}
	return prefix + string(out)
}
