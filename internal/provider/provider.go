// Package provider is what till asks of a payment provider that works by
// trades, as Alipay and WeChat Pay do: a trade is made for each of till's
// payments under the payment's ID, its out_trade_no, and a refund under
// the refund's ID; till reads them back by those IDs, closes trades not
// paid, and verifies the provider's notifications. Stripe, with its
// PaymentIntents, charges, fees and subscriptions, has its own client in
// package stripe.
//
// Amounts are int64 in the currency's smallest unit, fen for CNY.
package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/luminyra/till/internal/domain"
)

// Channel is a provider. Its methods are safe for concurrent use.
type Channel interface {
	// Provider names the provider.
	Provider() domain.Provider
	// Supports reports whether the channel is configured for a flow.
	Supports(domain.Flow) bool
	// Create makes the trade of an order, or makes it again with the same
	// out_trade_no and parameters, which the provider answers with the same
	// trade, and returns what the customer pays with.
	Create(ctx context.Context, o Order) (domain.Checkout, error)
	// Query reads the trade of an order.
	Query(ctx context.Context, orderID string) (Trade, error)
	// Close closes a trade that was not paid, so that it can no longer be.
	// A trade that does not exist, or was paid or closed, is not an error:
	// Query tells what became of it.
	Close(ctx context.Context, orderID string) error
	// Refund asks for a refund, once per refund ID.
	Refund(ctx context.Context, r RefundOrder) (Refund, error)
	// QueryRefund reads a refund.
	QueryRefund(ctx context.Context, r RefundOrder) (Refund, error)
	// Bill downloads the bills of a day of China, which are made the day
	// after, verifies and reads them whole. A bill that cannot be trusted
	// fails with ErrInvalidBill; any other error is of a bill that is not
	// there yet, or could not be fetched.
	Bill(ctx context.Context, day time.Time) (Bill, error)
	// ParseNotification verifies a notification posted to till and returns
	// what it is about. Its content is not the truth: till reads the trade
	// or the refund it names from the provider before acting.
	ParseNotification(header http.Header, body []byte) (Notification, error)
	// Acknowledge answers a notification: handled when err is nil, so that
	// the provider stops sending it, and to be sent again otherwise.
	Acknowledge(w http.ResponseWriter, err error)
}

// Order is a payment as a provider is asked for it.
type Order struct {
	// ID is till's payment ID, the trade's out_trade_no.
	ID          string
	Flow        domain.Flow
	Amount      int64
	Currency    string
	Description string
	// ReturnURL is where the customer goes once they paid; CancelURL where
	// they go when they leave Alipay's cashier on a phone. Empty takes the
	// channel's.
	ReturnURL, CancelURL string
	// ClientIP is the payer's address, for WeChat Pay's H5.
	ClientIP string
	// OpenID is the payer's openid, for WeChat Pay's JSAPI and Mini Program.
	OpenID string
	// ExpiresAt is when the trade can no longer be paid.
	ExpiresAt time.Time
}

// TradeStatus is where a trade stands.
type TradeStatus int

const (
	// TradeNotFound is a trade the provider does not have: Alipay makes it
	// only when the customer opens its cashier.
	TradeNotFound TradeStatus = iota
	// TradeUnpaid waits for the customer.
	TradeUnpaid
	// TradePaying is being paid, as when WeChat waits for a password.
	TradePaying
	// TradePaid was paid. A trade refunded later stays paid.
	TradePaid
	// TradeClosed was closed, or expired, before it was paid.
	TradeClosed
	// TradeFailed failed to be paid and cannot be paid any more.
	TradeFailed
)

func (s TradeStatus) String() string {
	return [...]string{"not_found", "unpaid", "paying", "paid", "closed", "failed"}[s]
}

// Trade is a provider's trade of an order.
type Trade struct {
	OrderID string
	// ID is the provider's: Alipay's trade_no, WeChat Pay's
	// transaction_id.
	ID       string
	Status   TradeStatus
	Amount   int64
	Currency string
	// State is the provider's own status, such as TRADE_SUCCESS.
	State string
}

// RefundOrder is a refund as a provider is asked for it.
type RefundOrder struct {
	// ID is till's refund ID, or the provider's number of a refund made in
	// its console: out_request_no, out_refund_no.
	ID string
	// OrderID is the payment's, out_trade_no.
	OrderID string
	Amount  int64
	// Total is the payment's amount.
	Total    int64
	Currency string
	Reason   string
}

// RefundStatus is where a refund stands.
type RefundStatus int

const (
	// RefundNotFound is a refund the provider does not have: ask for it
	// again, under the same ID.
	RefundNotFound RefundStatus = iota
	RefundPending
	RefundSucceeded
	RefundFailed
)

func (s RefundStatus) String() string {
	return [...]string{"not_found", "pending", "succeeded", "failed"}[s]
}

// Refund is a provider's refund.
type Refund struct {
	// ID is till's refund ID.
	ID string
	// OrderID is the order that was refunded, when the provider says so.
	OrderID string
	// ProviderID is the provider's: WeChat Pay's refund_id, Alipay's
	// trade_no.
	ProviderID    string
	Status        RefundStatus
	Amount        int64
	FailureReason string
}

// Notification is what a verified notification is about.
type Notification struct {
	// ID tells a notification sent again from another.
	ID string
	// Type is the provider's, such as TRADE_SUCCESS or REFUND.SUCCESS.
	Type string
	// OrderID is the payment's ID, when it names one.
	OrderID string
	// RefundID is the refund's ID, when it is about a refund.
	RefundID string
}

// Error is a provider's answer that it did not do what it was asked.
type Error struct {
	Provider domain.Provider
	// Status is the HTTP status, when there was one.
	Status int
	// Code and Message are the provider's, such as ACQ.TRADE_HAS_SUCCESS.
	Code, Message string
	// Temporary is true when asking again may succeed: the provider failed,
	// limited the rate, or its answer could not be trusted.
	Temporary bool
	// KeyRefused is true when the provider refused the key or the signature
	// made with it, not the request: it says nothing of the trade, and the
	// same request may succeed once till has another key.
	KeyRefused bool
}

func (e *Error) Error() string {
	msg := fmt.Sprintf("%s: %s", e.Provider, e.Code)
	if e.Status != 0 {
		msg = fmt.Sprintf("%s: %d %s", e.Provider, e.Status, e.Code)
	}
	if e.Message != "" {
		msg += ": " + e.Message
	}
	return msg
}

// Rejected returns the refusal err carries, when the provider refused for
// good; nil when it may succeed later, also with another key, or could not be
// asked.
func Rejected(err error) *Error {
	if e, ok := errors.AsType[*Error](err); ok && !e.Temporary && !e.KeyRefused {
		return e
	}
	return nil
}

// KeyRefused reports whether err is a provider's refusal of the key.
func KeyRefused(err error) bool {
	e, ok := errors.AsType[*Error](err)
	return ok && e.KeyRefused
}

// ErrInvalidNotification is a notification whose signature, origin or body
// is not what the provider sends.
var ErrInvalidNotification = errors.New("provider: invalid notification")
