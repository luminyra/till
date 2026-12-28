package provider

import (
	"net/http"

	contract "github.com/luminyra/till/internal/application/payments/provider"
)

// Channel also handles the HTTP notification protocol at the adapter boundary.
type Channel interface {
	contract.Channel
	// ParseNotification verifies a notification posted to till and returns
	// what it is about. Its content is not the truth: till reads the trade
	// or the refund it names from the provider before acting.
	ParseNotification(header http.Header, body []byte) (Notification, error)
	// Acknowledge answers a notification: handled when err is nil, so that
	// the provider stops sending it, and to be sent again otherwise.
	Acknowledge(w http.ResponseWriter, err error)
}
type Order = contract.Order
type TradeStatus = contract.TradeStatus

const TradeNotFound = contract.TradeNotFound
const TradeUnpaid = contract.TradeUnpaid
const TradePaying = contract.TradePaying
const TradePaid = contract.TradePaid
const TradeClosed = contract.TradeClosed
const TradeFailed = contract.TradeFailed

type Trade = contract.Trade
type RefundOrder = contract.RefundOrder
type RefundStatus = contract.RefundStatus

const RefundNotFound = contract.RefundNotFound
const RefundPending = contract.RefundPending
const RefundSucceeded = contract.RefundSucceeded
const RefundFailed = contract.RefundFailed

type Refund = contract.Refund
type Notification = contract.Notification
type Error = contract.Error

func Rejected(err error) *Error { return contract.Rejected(err) }
func KeyRefused(err error) bool { return contract.KeyRefused(err) }

var ErrInvalidNotification = contract.ErrInvalidNotification
var China = contract.China
var ErrInvalidBill = contract.ErrInvalidBill

type Bill = contract.Bill
type BillPayment = contract.BillPayment
type BillRefund = contract.BillRefund
type FlowKind = contract.FlowKind

const FlowOther = contract.FlowOther
const FlowTrade = contract.FlowTrade
const FlowFee = contract.FlowFee
const FlowBank = contract.FlowBank

type BillFlow = contract.BillFlow
