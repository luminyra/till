// Package event is github.com/luminyra/till/event under the path it had
// before it became a module of its own.
//
// Deprecated: import github.com/luminyra/till/event, whose names are the
// same.
package event

import "github.com/luminyra/till/event"

// The types of event.
const (
	PaymentSucceeded        = event.PaymentSucceeded
	PaymentFailed           = event.PaymentFailed
	PaymentCanceled         = event.PaymentCanceled
	PaymentDisputed         = event.PaymentDisputed
	RefundSucceeded         = event.RefundSucceeded
	RefundFailed            = event.RefundFailed
	SubscriptionCreated     = event.SubscriptionCreated
	SubscriptionUpdated     = event.SubscriptionUpdated
	SubscriptionCanceled    = event.SubscriptionCanceled
	SubscriptionTrialEnding = event.SubscriptionTrialEnding
	InvoicePaid             = event.InvoicePaid
	InvoicePaymentFailed    = event.InvoicePaymentFailed
)

// The subject prefix and the headers of an event published to NATS.
const (
	DefaultSubjectPrefix = event.DefaultSubjectPrefix
	HeaderType           = event.HeaderType
	HeaderApp            = event.HeaderApp
)

var (
	// Types lists every type till sends.
	Types = event.Types
	// ErrMalformed marks a body that is not an event.
	ErrMalformed = event.ErrMalformed
)

// The body of an event and its data.
type (
	Type             = event.Type
	Message[D any]   = event.Message[D]
	PaymentData      = event.PaymentData
	RefundData       = event.RefundData
	SubscriptionData = event.SubscriptionData
	InvoiceData      = event.InvoiceData
	Payment          = event.Payment
	Refund           = event.Refund
	Subscription     = event.Subscription
	Invoice          = event.Invoice
)

// Subject returns the NATS subject of an app's events of type t.
func Subject(prefix, app string, t Type) string { return event.Subject(prefix, app, t) }

// TypeOf returns the type of the event in body.
func TypeOf(body []byte) (Type, error) { return event.TypeOf(body) }

// Decode decodes body, the event whose ID is id.
func Decode[D any](id string, body []byte) (Message[D], error) { return event.Decode[D](id, body) }
