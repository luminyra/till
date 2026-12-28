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

func retryable(err error) bool {
	if e, ok := errors.AsType[*Error](err); ok {
		return e.Temporary() && e.RetryAfter <= maxRetryAfter
	}
	return !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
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

// Dispute reads a dispute.
func (c *Client) Dispute(ctx context.Context, id string) (Dispute, error) {
	var d Dispute
	err := c.do(ctx, http.MethodGet, "/v1/disputes/"+url.PathEscape(id), Params{}, "", &d)
	return d, err
}

// BalanceTransactions lists the balance transactions created in [from,
// to), oldest last as Stripe orders them, following every page.
func (c *Client) BalanceTransactions(ctx context.Context, from, to time.Time) ([]BalanceTransaction, error) {
	return list(ctx, c, "/v1/balance_transactions", func() Params {
		return NewParams().Int("created[gte]", from.Unix()).Int("created[lt]", to.Unix())
	}, func(b BalanceTransaction) string { return b.ID })
}

// Post sends a POST of params to path, for calls the client has no method
// for, such as confirming a PaymentIntent in a test.
func (c *Client) Post(ctx context.Context, path string, p Params, idempotencyKey string, out any) error {
	return c.do(ctx, http.MethodPost, path, p, idempotencyKey, out)
}
