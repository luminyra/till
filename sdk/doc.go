// Package till is the Go SDK of till for apps' backends: a client of its
// gRPC API, with the app's till key, to take payments, refund them, spend
// customers' credit and bill their subscriptions; and receivers of the
// events till sends, by webhook, signed as Standard Webhooks are, or over
// NATS with dove.
//
// The package is named till and its path ends in sdk, so import it by name:
//
//	import till "github.com/luminyra/till/sdk"
//
// The messages of the API are those of
// github.com/luminyra/till/api/gen/go/till/payment/v1, and the events those
// of github.com/luminyra/till/api/event.
package till
