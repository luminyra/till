package provider

import (
	"errors"
	"time"
)

// China is the time zone of Alipay's and WeChat Pay's bills: a bill is of a
// day of it. China has kept one offset, with no daylight saving, since 1991.
var China = time.FixedZone("CST", 8*60*60)

// ErrInvalidBill is a bill that cannot be read whole: a file that is not what
// the provider signed for, or one whose columns, amounts or totals are not
// what the provider documents. Nothing of such a bill is used.
var ErrInvalidBill = errors.New("provider: invalid bill")

// Bill is what a provider says it did in a day of China: its payments and
// refunds, with their fees, and every movement of the merchant's balance.
type Bill struct {
	Payments []BillPayment
	Refunds  []BillRefund
	Flows    []BillFlow
}

// BillPayment is an order that was paid.
type BillPayment struct {
	// OrderID is the out_trade_no, and TradeID the provider's ID.
	OrderID, TradeID string
	// Amount is the order's, and Settled what of it the merchant gets before
	// the fee, less for a coupon the merchant pays for.
	Amount, Settled int64
	// Fee is what the provider keeps.
	Fee int64
}

// BillRefund is a refund that was made.
type BillRefund struct {
	OrderID, TradeID string
	// RequestID is the out_refund_no or out_request_no: till's refund ID,
	// or the provider's own number for a refund made in its console. A
	// refund without one has the order's ID, as Alipay's default is.
	RequestID string
	// ProviderID is WeChat Pay's refund_id.
	ProviderID string
	// Amount is what was refunded, and Settled what of it the merchant pays.
	Amount, Settled int64
	// Fee is what the provider gives back of the payment's fee.
	Fee int64
	// Status is where the refund stood when the bill was made.
	Status RefundStatus
}

// FlowKind says what a movement of the balance is to till.
type FlowKind int

const (
	// FlowOther is any other movement, such as a transfer or a fee that
	// belongs to no order.
	FlowOther FlowKind = iota
	// FlowTrade is the money of a payment, a refund or their fees, which the
	// bill's Payments and Refunds tell of.
	FlowTrade
	// FlowFee is a fee, kept or given back, that names an order in
	// Reference. The bill's Payments and Refunds have it when they have the
	// order.
	FlowFee
	// FlowBank is a withdrawal to the bank, or a deposit from it.
	FlowBank
)

// BillFlow is one movement of the merchant's balance.
type BillFlow struct {
	// ID is the provider's, of this movement alone.
	ID   string
	Kind FlowKind
	// Reference is the order or refund it belongs to, when it names one.
	Reference string
	// Amount is positive when money came in, negative when it went out.
	Amount int64
	// Type is the provider's name of it.
	Type string
}
