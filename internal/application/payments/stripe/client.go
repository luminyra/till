package stripe

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// Error is an error that Stripe answered with.
type Error struct {
	// Status is the HTTP status.
	Status int `json:"-"`
	// Type is api_error, card_error, idempotency_error,
	// invalid_request_error and so on.
	Type    string `json:"type"`
	Code    string `json:"code"`
	Message string `json:"message"`
	Param   string `json:"param"`
	// DeclineCode tells why a card was declined.
	DeclineCode string `json:"decline_code"`
	// RequestID is Stripe's Request-Id, for its support.
	RequestID string `json:"-"`
	// RetryAfter is how long Stripe asked to wait before the next attempt,
	// zero when it did not say.
	RetryAfter time.Duration `json:"-"`
}

func (e *Error) Error() string {
	msg := fmt.Sprintf("stripe: %d %s", e.Status, cmp.Or(e.Type, "error"))
	if e.Code != "" {
		msg += " " + e.Code
	}
	if e.Message != "" {
		msg += ": " + e.Message
	}
	return msg
}

// Temporary reports whether the request may succeed when sent again.
func (e *Error) Temporary() bool {
	return e.Status == http.StatusTooManyRequests || e.Status >= 500 || e.Status == http.StatusConflict && e.Type == "idempotency_error" && e.Code == "idempotency_key_in_use"
}

// KeyRefused reports whether Stripe refused the key, not the request: the key
// was rolled or deleted, or may not do this. It says nothing of the object, and
// the same request may succeed with another key.
func (e *Error) KeyRefused() bool {
	return e.Status == http.StatusUnauthorized || e.Status == http.StatusForbidden
}

// Final reports whether Stripe refused the request itself, for good.
func (e *Error) Final() bool { return !e.Temporary() && !e.KeyRefused() }

// IsNotFound reports whether err is Stripe's answer that an object does not
// exist.
func IsNotFound(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == http.StatusNotFound
}

// Params are the form parameters of a request, in Stripe's bracketed
// notation, such as metadata[order]=42.
type Params struct{ url.Values }

// NewParams returns empty parameters.
func NewParams() Params { return Params{url.Values{}} }

// Set sets a parameter unless value is empty.
func (p Params) Set(key, value string) Params {
	if value != "" {
		p.Values.Set(key, value)
	}
	return p
}

// Int sets an integer parameter.
func (p Params) Int(key string, n int64) Params {
	p.Values.Set(key, strconv.FormatInt(n, 10))
	return p
}

// Metadata sets metadata[key] for each entry, under prefix, such as
// "metadata" or "payment_intent_data[metadata]".
func (p Params) Metadata(prefix string, m map[string]string) Params {
	for k, v := range m {
		p.Values.Set(prefix+"["+k+"]", v)
	}
	return p
}

// Expand asks for objects in place of their IDs.
func (p Params) Expand(fields ...string) Params {
	for _, f := range fields {
		p.Values.Add("expand[]", f)
	}
	return p
}

// PaymentIntent is the part of a Stripe PaymentIntent that till reads.
type PaymentIntent struct {
	ID               string            `json:"id"`
	Object           string            `json:"object"`
	Amount           int64             `json:"amount"`
	AmountReceived   int64             `json:"amount_received"`
	Currency         string            `json:"currency"`
	Status           string            `json:"status"`
	ClientSecret     string            `json:"client_secret"`
	Metadata         map[string]string `json:"metadata"`
	Created          int64             `json:"created"`
	LastPaymentError *Error            `json:"last_payment_error"`
	// LatestCharge is the latest charge, expanded with its balance
	// transaction when till asks for it.
	LatestCharge *Charge `json:"latest_charge"`
}

// The statuses of a PaymentIntent.
const (
	RequiresPaymentMethod = "requires_payment_method"
	RequiresConfirmation  = "requires_confirmation"
	RequiresAction        = "requires_action"
	Processing            = "processing"
	RequiresCapture       = "requires_capture"
	Succeeded             = "succeeded"
	Canceled              = "canceled"
)

// Charge is the part of a Stripe Charge that till reads. Stripe returns
// its ID alone unless it is expanded.
type Charge struct {
	ID                 string              `json:"id"`
	Amount             int64               `json:"amount"`
	AmountRefunded     int64               `json:"amount_refunded"`
	Currency           string              `json:"currency"`
	Disputed           bool                `json:"disputed"`
	PaymentIntent      string              `json:"payment_intent"`
	BalanceTransaction *BalanceTransaction `json:"balance_transaction"`
}

// UnmarshalJSON reads a charge or its ID.
func (c *Charge) UnmarshalJSON(b []byte) error {
	var id string
	if json.Unmarshal(b, &id) == nil {
		*c = Charge{ID: id}
		return nil
	}
	type plain Charge
	return json.Unmarshal(b, (*plain)(c))
}

// BalanceTransaction is a movement of the Stripe balance: a charge, its
// refund, a payout, a fee or an adjustment.
type BalanceTransaction struct {
	ID string `json:"id"`
	// Amount is the gross amount in Currency, the balance's currency, and
	// Fee what Stripe kept of it: Net = Amount - Fee.
	Amount   int64  `json:"amount"`
	Fee      int64  `json:"fee"`
	Net      int64  `json:"net"`
	Currency string `json:"currency"`
	// Type is charge, payment, refund, payment_refund, payout, stripe_fee,
	// adjustment and so on.
	Type string `json:"type"`
	// Source is the ID of the object that made it, such as ch_ or re_.
	Source      string `json:"source"`
	Created     int64  `json:"created"`
	AvailableOn int64  `json:"available_on"`
	Status      string `json:"status"`
}

// UnmarshalJSON reads a balance transaction or its ID, and a source that
// is expanded or not.
func (b *BalanceTransaction) UnmarshalJSON(data []byte) error {
	var id string
	if json.Unmarshal(data, &id) == nil {
		*b = BalanceTransaction{ID: id}
		return nil
	}
	type plain BalanceTransaction
	var raw struct {
		plain
		Source json.RawMessage `json:"source"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*b = BalanceTransaction(raw.plain)
	b.Source = ObjectID(raw.Source)
	return nil
}

// ObjectID reads an object's ID, whether it is expanded or not.
func ObjectID(raw json.RawMessage) string {
	var id string
	if json.Unmarshal(raw, &id) == nil {
		return id
	}
	var obj struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &obj)
	return obj.ID
}

// CheckoutSession is the part of a Stripe Checkout Session that till reads.
type CheckoutSession struct {
	ID string `json:"id"`
	// Status is open, complete or expired.
	Status string `json:"status"`
	// PaymentStatus is paid, unpaid or no_payment_required.
	PaymentStatus string `json:"payment_status"`
	URL           string `json:"url"`
	PaymentIntent string `json:"-"`
	// Mode is payment or subscription.
	Mode string `json:"mode"`
	// Subscription is the subscription a session in subscription mode
	// made, once it is complete.
	Subscription      string            `json:"-"`
	ClientReferenceID string            `json:"client_reference_id"`
	Metadata          map[string]string `json:"metadata"`
	ExpiresAt         int64             `json:"expires_at"`
}

// UnmarshalJSON reads a session whose payment_intent and subscription are
// expanded or not.
func (s *CheckoutSession) UnmarshalJSON(data []byte) error {
	type plain CheckoutSession
	var raw struct {
		plain
		PaymentIntent json.RawMessage `json:"payment_intent"`
		Subscription  json.RawMessage `json:"subscription"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*s = CheckoutSession(raw.plain)
	s.PaymentIntent = ObjectID(raw.PaymentIntent)
	s.Subscription = ObjectID(raw.Subscription)
	return nil
}

// Refund is the part of a Stripe Refund that till reads.
type Refund struct {
	ID            string `json:"id"`
	Amount        int64  `json:"amount"`
	Currency      string `json:"currency"`
	PaymentIntent string `json:"payment_intent"`
	Charge        string `json:"charge"`
	// Status is pending, requires_action, succeeded, failed or canceled.
	Status        string            `json:"status"`
	FailureReason string            `json:"failure_reason"`
	Metadata      map[string]string `json:"metadata"`
}

// Dispute is the part of a Stripe Dispute that till reads.
type Dispute struct {
	ID       string
	Amount   int64
	Currency string
	// Charge and PaymentIntent are the IDs of what is disputed.
	Charge, PaymentIntent string
	// Reason is the cardholder's, such as fraudulent, and Status where the
	// dispute stands, such as needs_response, won or lost.
	Reason, Status string
	Created        int64
	// DueBy is when the evidence is due, zero when none is.
	DueBy int64
}

// UnmarshalJSON reads a dispute, with what it is about expanded or not.
func (d *Dispute) UnmarshalJSON(b []byte) error {
	var raw struct {
		ID              string          `json:"id"`
		Amount          int64           `json:"amount"`
		Currency        string          `json:"currency"`
		Charge          json.RawMessage `json:"charge"`
		PaymentIntent   json.RawMessage `json:"payment_intent"`
		Reason          string          `json:"reason"`
		Status          string          `json:"status"`
		Created         int64           `json:"created"`
		EvidenceDetails struct {
			DueBy int64 `json:"due_by"`
		} `json:"evidence_details"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	*d = Dispute{ID: raw.ID, Amount: raw.Amount, Currency: raw.Currency, Charge: ObjectID(raw.Charge), PaymentIntent: ObjectID(raw.PaymentIntent),
		Reason: raw.Reason, Status: raw.Status, Created: raw.Created, DueBy: raw.EvidenceDetails.DueBy}
	return nil
}
