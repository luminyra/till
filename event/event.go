// Package event is what till tells apps' backends: the body of the message
// that till posts to an app's webhook, and publishes to NATS, when one of
// the app's payments, refunds, subscriptions or invoices changes.
//
// It is a module of its own that imports the standard library and dove's
// event envelope alone, so that any service can decode till's events without
// till's gRPC contract. The sdk module receives them.
package event

import (
	"cmp"
	"time"

	"github.com/luminyra/dove/envelope"
)

// Type says what an event tells of. till may add types, which a receiver
// acknowledges and ignores. Its Matches and MatchesAny compare it with
// patterns such as "payment.*".
type Type = envelope.Type

// The types of event.
const (
	// PaymentSucceeded tells that a payment was paid. A top-up's credit is
	// added in the same transaction.
	PaymentSucceeded Type = "payment.succeeded"
	// PaymentFailed tells that an attempt to pay failed. The payment waits
	// for another attempt until it is canceled.
	PaymentFailed Type = "payment.failed"
	// PaymentCanceled tells that a payment was canceled, or that its
	// checkout page expired, before it was paid.
	PaymentCanceled Type = "payment.canceled"
	// PaymentDisputed tells that the customer disputed a payment with their
	// bank.
	PaymentDisputed Type = "payment.disputed"
	// RefundSucceeded tells that a refund returned money to the customer.
	RefundSucceeded Type = "refund.succeeded"
	// RefundFailed tells that a refund could not be made, or was canceled,
	// also after it succeeded: the App Store reverses one after a dispute.
	RefundFailed Type = "refund.failed"
	// SubscriptionCreated tells that a subscription reached Stripe, or was
	// made in the App Store: it waits for its first payment, or is in its
	// trial, or is paid for.
	SubscriptionCreated Type = "subscription.created"
	// SubscriptionUpdated tells that a subscription changed: its status,
	// plan, period, or whether it ends with its period.
	SubscriptionUpdated Type = "subscription.updated"
	// SubscriptionCanceled tells that a subscription ended, canceled or
	// never paid for; it does not come back.
	SubscriptionCanceled Type = "subscription.canceled"
	// SubscriptionTrialEnding tells that a subscription's trial ends in
	// three days or less, as Stripe warns: remind the customer before the
	// first charge. It comes once per trial, and only while the
	// subscription is still trialing.
	SubscriptionTrialEnding Type = "subscription.trial_ending"
	// InvoicePaid tells that an invoice of a subscription was paid. Its
	// payment, of purpose subscription, is posted in the same transaction.
	InvoicePaid Type = "invoice.paid"
	// InvoicePaymentFailed tells that an attempt to pay an invoice failed;
	// Stripe tries again as the account's settings say.
	InvoicePaymentFailed Type = "invoice.payment_failed"
)

// Types lists every type till sends.
var Types = []Type{PaymentSucceeded, PaymentFailed, PaymentCanceled, PaymentDisputed, RefundSucceeded, RefundFailed,
	SubscriptionCreated, SubscriptionUpdated, SubscriptionCanceled, SubscriptionTrialEnding, InvoicePaid, InvoicePaymentFailed}

// DefaultSubjectPrefix comes before the app and the type in the NATS
// subject of an event, when till's events.subject_prefix is not set.
const DefaultSubjectPrefix = "till.events"

// Subject returns the NATS subject that till publishes an app's events of
// type t on: prefix, the app and the type, such as
// till.events.shop.payment.succeeded. An empty prefix means
// DefaultSubjectPrefix.
func Subject(prefix, app string, t Type) string {
	return envelope.Subject(cmp.Or(prefix, DefaultSubjectPrefix), app, t)
}

// Subjects returns the NATS subjects of every event of app under prefix, such
// as till.events.shop.>, or of every app when app is empty. An empty prefix
// means DefaultSubjectPrefix.
func Subjects(prefix, app string) string {
	return envelope.Subjects(cmp.Or(prefix, DefaultSubjectPrefix), app)
}

// The headers of an event published to NATS, besides dove's envelope
// (Dove-Id, the event's ID, and Dove-Key, the payment's ID, or the
// subscription's for the subscription and invoice events). Webhooks carry
// neither: their body says the same.
const (
	// HeaderType holds the event's Type.
	HeaderType = "Till-Event-Type"
	// HeaderApp holds the ID of the app whose payment or subscription it is
	// about.
	HeaderApp = "Till-App-Id"
)

// Message is the body of an event: PaymentData for the payment events,
// RefundData for the refund events, SubscriptionData for the subscription
// events and InvoiceData for the invoice events.
type Message[D any] struct {
	// ID identifies the event, the same in every delivery of it and by
	// either way: drop one already handled. It is the webhook-id header of a
	// webhook and the message ID on NATS.
	ID string `json:"id"`
	// Type says what happened.
	Type Type `json:"type"`
	// App is the ID of the app whose payment or subscription it is.
	App string `json:"app"`
	// Time is when it happened.
	Time time.Time `json:"time"`
	// Data is what changed, as it is after the change.
	Data D `json:"data"`
}

// PaymentData is the data of the payment events.
type PaymentData struct {
	Payment Payment `json:"payment"`
}

// RefundData is the data of the refund events: the refund, and its payment
// as the refund left it.
type RefundData struct {
	Refund  Refund  `json:"refund"`
	Payment Payment `json:"payment"`
}

// SubscriptionData is the data of the subscription events.
type SubscriptionData struct {
	Subscription Subscription `json:"subscription"`
}

// InvoiceData is the data of the invoice events: the invoice, its
// subscription and, once it is paid, the payment that paid it.
type InvoiceData struct {
	Invoice      Invoice      `json:"invoice"`
	Subscription Subscription `json:"subscription"`
	Payment      *Payment     `json:"payment,omitempty"`
}

// Payment is a payment as an event tells of it. Amounts are in the
// currency's smallest unit, such as cents.
type Payment struct {
	ID         string `json:"id"`
	CustomerID string `json:"customer_id"`
	// Purpose is order, top_up or subscription. The reference of a
	// subscription's payment is the subscription's ID.
	Purpose  string `json:"purpose"`
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
	// Status is pending, requires_payment, requires_action, processing,
	// succeeded or canceled.
	Status         string            `json:"status"`
	Description    string            `json:"description,omitempty"`
	Reference      string            `json:"reference,omitempty"`
	Metadata       map[string]string `json:"metadata,omitempty"`
	AmountRefunded int64             `json:"amount_refunded"`
	Fee            int64             `json:"fee"`
	FailureCode    string            `json:"failure_code,omitempty"`
	FailureMessage string            `json:"failure_message,omitempty"`
	Disputed       bool              `json:"disputed"`
	// StripePaymentIntentID is the PaymentIntent that paid it.
	StripePaymentIntentID string `json:"stripe_payment_intent_id,omitempty"`
	// Provider is stripe, alipay, wechatpay or appstore.
	Provider string `json:"provider,omitempty"`
	// ProviderTradeID is the trade of Alipay, trade_no, or WeChat Pay,
	// transaction_id, or the transaction of the App Store that paid it.
	ProviderTradeID string `json:"provider_trade_id,omitempty"`
	// Pack is the credit pack the payment buys, which credits Credit in
	// CreditCurrency.
	Pack           string    `json:"pack,omitempty"`
	Credit         int64     `json:"credit,omitempty"`
	CreditCurrency string    `json:"credit_currency,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	SucceededAt    time.Time `json:"succeeded_at,omitzero"`
}

// Refund is a refund as an event tells of it.
type Refund struct {
	ID        string `json:"id"`
	PaymentID string `json:"payment_id"`
	Amount    int64  `json:"amount"`
	Currency  string `json:"currency"`
	// Status is pending, succeeded, failed or canceled.
	Status         string `json:"status"`
	Reason         string `json:"reason,omitempty"`
	FailureReason  string `json:"failure_reason,omitempty"`
	StripeRefundID string `json:"stripe_refund_id,omitempty"`
	// ProviderRefundID is WeChat Pay's refund_id or Alipay's trade_no.
	ProviderRefundID string    `json:"provider_refund_id,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
}

// Subscription is a subscription as an event tells of it.
type Subscription struct {
	ID         string `json:"id"`
	CustomerID string `json:"customer_id"`
	PlanID     string `json:"plan_id"`
	// Status is pending, incomplete, trialing, active, past_due, unpaid,
	// canceled or incomplete_expired.
	Status             string            `json:"status"`
	Reference          string            `json:"reference,omitempty"`
	Metadata           map[string]string `json:"metadata,omitempty"`
	CurrentPeriodStart time.Time         `json:"current_period_start,omitzero"`
	CurrentPeriodEnd   time.Time         `json:"current_period_end,omitzero"`
	TrialEnd           time.Time         `json:"trial_end,omitzero"`
	// CancelAtPeriodEnd is true when it ends with its period.
	CancelAtPeriodEnd    bool      `json:"cancel_at_period_end"`
	CanceledAt           time.Time `json:"canceled_at,omitzero"`
	StripeSubscriptionID string    `json:"stripe_subscription_id,omitempty"`
	CreatedAt            time.Time `json:"created_at"`
	// Provider is stripe or appstore.
	Provider string `json:"provider,omitempty"`
	// ManageURL is the page where the customer cancels or changes one that
	// till cannot, as Apple's for the App Store.
	ManageURL string `json:"manage_url,omitempty"`
	// AppStoreOriginalTransactionID is Apple's ID of it.
	AppStoreOriginalTransactionID string `json:"app_store_original_transaction_id,omitempty"`
}

// Invoice is an invoice of a subscription as an event tells of it.
type Invoice struct {
	ID             string `json:"id"`
	SubscriptionID string `json:"subscription_id"`
	// PaymentID is the payment that paid it.
	PaymentID  string `json:"payment_id,omitempty"`
	AmountDue  int64  `json:"amount_due"`
	AmountPaid int64  `json:"amount_paid"`
	Currency   string `json:"currency"`
	// Status is open, paid, void or uncollectible.
	Status           string    `json:"status"`
	PeriodStart      time.Time `json:"period_start,omitzero"`
	PeriodEnd        time.Time `json:"period_end,omitzero"`
	HostedInvoiceURL string    `json:"hosted_invoice_url,omitempty"`
	AttemptCount     int       `json:"attempt_count"`
	// NextAttemptAt is when Stripe tries to collect it again.
	NextAttemptAt   time.Time `json:"next_attempt_at,omitzero"`
	StripeInvoiceID string    `json:"stripe_invoice_id,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
	PaidAt          time.Time `json:"paid_at,omitzero"`
	// AppStoreTransactionID is the transaction with which the App Store
	// charged the period.
	AppStoreTransactionID string `json:"app_store_transaction_id,omitempty"`
}

// ErrMalformed marks a body that is not an event, which no retry can handle:
// a consumer should drop it.
var ErrMalformed = envelope.ErrMalformed

// TypeOf returns the type of the event in body.
func TypeOf(body []byte) (Type, error) { return envelope.TypeOf(body) }

// Decode decodes body, the event whose ID is id, as a Message of D, the data
// of its type. An empty id leaves the one in body.
func Decode[D any](id string, body []byte) (Message[D], error) {
	m, err := envelope.Unmarshal[Message[D]](body)
	if err != nil {
		return m, err
	}
	m.ID = cmp.Or(id, m.ID)
	return m, nil
}
