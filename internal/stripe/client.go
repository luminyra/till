// Package stripe is till's client of the Stripe API: the PaymentIntents,
// Checkout Sessions, Refunds and Balance Transactions that till uses, the
// Prices, Customers, Subscriptions and Invoices of Stripe Billing, and the
// verification of Stripe's webhook signatures. It is written on the
// standard library; amounts are integers in the currency's smallest unit.
package stripe

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/luminyra/resil"
)

// DefaultBaseURL is Stripe's API.
const DefaultBaseURL = "https://api.stripe.com"

// maxRetryAfter is the longest Retry-After that a call waits for. Stripe's
// answer to a later one is returned at once: the caller, or till's next
// check, tries again.
const maxRetryAfter = 10 * time.Second

// Config configures a Client.
type Config struct {
	// SecretKey is the account's secret key, sk_live_ or sk_test_, or a
	// restricted key, rk_.
	SecretKey string
	// BaseURL is the API's address; empty means DefaultBaseURL.
	BaseURL string
	// APIVersion pins the Stripe-Version header; empty uses the account's.
	APIVersion string
	// HTTP sends the requests; nil uses a client with Timeout.
	HTTP *http.Client
	// Timeout bounds each attempt; zero means 30 seconds.
	Timeout time.Duration
	// Retry retries requests that failed on the network, were rate limited
	// or met a server error, with the same idempotency key. The zero value
	// makes three attempts. A Retry-After of Stripe's longer than the backoff
	// is waited for, up to ten seconds; a longer one ends the attempts.
	Retry resil.Retry
}

// Client calls Stripe. It is safe for concurrent use.
type Client struct {
	cfg  Config
	http *http.Client
	base string
}

// New returns a client.
func New(cfg Config) (*Client, error) {
	if cfg.SecretKey == "" {
		return nil, errors.New("stripe: secret key is required")
	}
	base := strings.TrimSuffix(cmp.Or(cfg.BaseURL, DefaultBaseURL), "/")
	if _, err := url.Parse(base); err != nil {
		return nil, fmt.Errorf("stripe: base URL: %w", err)
	}
	if err := cfg.Retry.Validate(); err != nil {
		return nil, fmt.Errorf("stripe: retry: %w", err)
	}
	hc := cfg.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: cmp.Or(cfg.Timeout, 30*time.Second)}
	}
	retry := cfg.Retry
	retry.Retryable = retryable
	retry.WaitFor = func(attempt int, err error) (time.Duration, bool) {
		e, ok := errors.AsType[*Error](err)
		if !ok {
			return 0, false
		}
		return max(retry.Backoff(attempt), e.RetryAfter), true
	}
	cfg.Retry = retry
	return &Client{cfg: cfg, http: hc, base: base}, nil
}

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

func retryable(err error) bool {
	if e, ok := errors.AsType[*Error](err); ok {
		return e.Temporary() && e.RetryAfter <= maxRetryAfter
	}
	return !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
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

// do sends one request, with retries, and decodes the answer into out. A
// POST carries idempotencyKey, which Stripe keeps for 24 hours.
func (c *Client) do(ctx context.Context, method, path string, params Params, idempotencyKey string, out any) error {
	return c.cfg.Retry.Do(ctx, func(ctx context.Context) error {
		return c.once(ctx, method, path, params, idempotencyKey, out)
	})
}

func (c *Client) once(ctx context.Context, method, path string, params Params, idempotencyKey string, out any) error {
	var body io.Reader
	target := c.base + path
	encoded := ""
	if params.Values != nil {
		encoded = params.Encode()
	}
	if method == http.MethodGet || method == http.MethodDelete {
		if encoded != "" {
			target += "?" + encoded
		}
	} else {
		body = strings.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return resil.Stop(fmt.Errorf("stripe: %w", err))
	}
	req.Header.Set("Authorization", "Bearer "+c.cfg.SecretKey)
	req.Header.Set("Accept", "application/json")
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if method != http.MethodGet {
		if idempotencyKey != "" {
			req.Header.Set("Idempotency-Key", idempotencyKey)
		}
	}
	if c.cfg.APIVersion != "" {
		req.Header.Set("Stripe-Version", c.cfg.APIVersion)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("stripe: %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return fmt.Errorf("stripe: %s %s: %w", method, path, err)
	}
	if resp.StatusCode >= 300 {
		var wrapper struct {
			Error *Error `json:"error"`
		}
		e := &Error{}
		if json.Unmarshal(data, &wrapper) == nil && wrapper.Error != nil {
			e = wrapper.Error
		}
		e.Status, e.RequestID = resp.StatusCode, resp.Header.Get("Request-Id")
		e.RetryAfter, _ = resil.ParseRetryAfter(resp.Header.Get("Retry-After"), time.Now())
		return e
	}
	if err := json.Unmarshal(data, out); err != nil {
		return resil.Stop(fmt.Errorf("stripe: %s %s: decode: %w", method, path, err))
	}
	return nil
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
	b.Source = objectID(raw.Source)
	return nil
}

// objectID reads an object's ID, whether it is expanded or not.
func objectID(raw json.RawMessage) string {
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

// CreatePaymentIntent creates a PaymentIntent that the client confirms, with
// automatic payment methods.
func (c *Client) CreatePaymentIntent(ctx context.Context, p Params, idempotencyKey string) (PaymentIntent, error) {
	var pi PaymentIntent
	err := c.do(ctx, http.MethodPost, "/v1/payment_intents", p, idempotencyKey, &pi)
	return pi, err
}

// PaymentIntent reads a PaymentIntent with its latest charge and the
// charge's balance transaction.
func (c *Client) PaymentIntent(ctx context.Context, id string) (PaymentIntent, error) {
	var pi PaymentIntent
	err := c.do(ctx, http.MethodGet, "/v1/payment_intents/"+url.PathEscape(id), NewParams().Expand("latest_charge.balance_transaction"), "", &pi)
	return pi, err
}

// CancelPaymentIntent cancels a PaymentIntent.
func (c *Client) CancelPaymentIntent(ctx context.Context, id, idempotencyKey string) (PaymentIntent, error) {
	var pi PaymentIntent
	err := c.do(ctx, http.MethodPost, "/v1/payment_intents/"+url.PathEscape(id)+"/cancel", NewParams(), idempotencyKey, &pi)
	return pi, err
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
	s.PaymentIntent = objectID(raw.PaymentIntent)
	s.Subscription = objectID(raw.Subscription)
	return nil
}

// CreateCheckoutSession creates a Checkout Session.
func (c *Client) CreateCheckoutSession(ctx context.Context, p Params, idempotencyKey string) (CheckoutSession, error) {
	var s CheckoutSession
	err := c.do(ctx, http.MethodPost, "/v1/checkout/sessions", p, idempotencyKey, &s)
	return s, err
}

// CheckoutSession reads a Checkout Session.
func (c *Client) CheckoutSession(ctx context.Context, id string) (CheckoutSession, error) {
	var s CheckoutSession
	err := c.do(ctx, http.MethodGet, "/v1/checkout/sessions/"+url.PathEscape(id), Params{}, "", &s)
	return s, err
}

// ExpireCheckoutSession expires an open Checkout Session.
func (c *Client) ExpireCheckoutSession(ctx context.Context, id, idempotencyKey string) (CheckoutSession, error) {
	var s CheckoutSession
	err := c.do(ctx, http.MethodPost, "/v1/checkout/sessions/"+url.PathEscape(id)+"/expire", NewParams(), idempotencyKey, &s)
	return s, err
}

// Charge reads a charge.
func (c *Client) Charge(ctx context.Context, id string) (Charge, error) {
	var ch Charge
	err := c.do(ctx, http.MethodGet, "/v1/charges/"+url.PathEscape(id), Params{}, "", &ch)
	return ch, err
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

// CreateRefund refunds a PaymentIntent.
func (c *Client) CreateRefund(ctx context.Context, p Params, idempotencyKey string) (Refund, error) {
	var r Refund
	err := c.do(ctx, http.MethodPost, "/v1/refunds", p, idempotencyKey, &r)
	return r, err
}

// Refund reads a refund.
func (c *Client) Refund(ctx context.Context, id string) (Refund, error) {
	var r Refund
	err := c.do(ctx, http.MethodGet, "/v1/refunds/"+url.PathEscape(id), Params{}, "", &r)
	return r, err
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
	*d = Dispute{ID: raw.ID, Amount: raw.Amount, Currency: raw.Currency, Charge: objectID(raw.Charge), PaymentIntent: objectID(raw.PaymentIntent),
		Reason: raw.Reason, Status: raw.Status, Created: raw.Created, DueBy: raw.EvidenceDetails.DueBy}
	return nil
}

// Dispute reads a dispute.
func (c *Client) Dispute(ctx context.Context, id string) (Dispute, error) {
	var d Dispute
	err := c.do(ctx, http.MethodGet, "/v1/disputes/"+url.PathEscape(id), Params{}, "", &d)
	return d, err
}

// BalanceTransactions lists the balance transactions created in [from,
// to), oldest last as Stripe orders them, following every page.
func (c *Client) BalanceTransactions(ctx context.Context, from, to time.Time) ([]BalanceTransaction, error) {
	var out []BalanceTransaction
	after := ""
	for {
		p := NewParams().Int("created[gte]", from.Unix()).Int("created[lt]", to.Unix()).Int("limit", 100).Set("starting_after", after)
		var page struct {
			Data    []BalanceTransaction `json:"data"`
			HasMore bool                 `json:"has_more"`
		}
		if err := c.do(ctx, http.MethodGet, "/v1/balance_transactions", p, "", &page); err != nil {
			return nil, err
		}
		out = append(out, page.Data...)
		if !page.HasMore || len(page.Data) == 0 {
			return out, nil
		}
		after = page.Data[len(page.Data)-1].ID
	}
}

// Post sends a POST of params to path, for calls the client has no method
// for, such as confirming a PaymentIntent in a test.
func (c *Client) Post(ctx context.Context, path string, p Params, idempotencyKey string, out any) error {
	return c.do(ctx, http.MethodPost, path, p, idempotencyKey, out)
}
