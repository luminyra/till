package provider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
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

// InvalidBill returns an ErrInvalidBill that says why.
func InvalidBill(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalidBill}, args...)...)
}

// BillFen parses an amount of a bill, in yuan, into fen. It may be negative.
// Bills print some amounts, such as WeChat Pay's fees, with more than two
// decimals; those beyond fen must be zeros.
func BillFen(yuan string) (int64, error) {
	s, negative := strings.CutPrefix(yuan, "-")
	whole, part, dot := strings.Cut(s, ".")
	if dot && len(part) > 2 {
		if strings.Trim(part[2:], "0") != "" {
			return 0, fmt.Errorf("amount %q has a part of a fen", yuan)
		}
		s = whole + "." + part[:2]
	}
	fen, err := Fen(s)
	if err != nil {
		return 0, fmt.Errorf("amount %q is not yuan", yuan)
	}
	if negative {
		fen = -fen
	}
	return fen, nil
}

// Sum adds the amounts of a bill and compares them with the totals the bill
// prints.
type Sum struct{ total int64 }

// Add adds n. A sum out of range fails.
func (s *Sum) Add(n int64) error {
	if n > 0 && s.total > math.MaxInt64-n || n < 0 && s.total < math.MinInt64-n {
		return InvalidBill("a total is out of range")
	}
	s.total += n
	return nil
}

// Equals compares the sum with a printed total, in yuan.
func (s *Sum) Equals(name, printed string) error {
	want, err := BillFen(printed)
	if err != nil {
		return InvalidBill("%s: %v", name, err)
	}
	if want != s.total {
		return InvalidBill("%s is %d fen, the rows add up to %d", name, want, s.total)
	}
	return nil
}

// Count compares a printed number of rows with the number read.
func Count(name, printed string, got int) error {
	if n, err := strconv.Atoi(printed); err != nil || n != got {
		return InvalidBill("%s is %q, %d rows were read", name, printed, got)
	}
	return nil
}

// Columns finds the named columns in a bill's header, each of which must be
// there once, and returns their indexes.
func Columns(header []string, names ...string) (map[string]int, error) {
	at := make(map[string]int, len(names))
	for i, h := range header {
		if _, twice := at[h]; twice {
			return nil, InvalidBill("column %q is there twice", h)
		}
		at[h] = i
	}
	for _, n := range names {
		if _, ok := at[n]; !ok {
			return nil, InvalidBill("no column %q", n)
		}
	}
	return at, nil
}

// Download reads the body of a bill's file, of at most limit bytes. The URL
// of the file is a secret for as long as it is valid, so errors do not say
// it.
func Download(ctx context.Context, client *http.Client, req *http.Request, limit int64) ([]byte, error) {
	resp, err := client.Do(req.WithContext(ctx))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("download the bill from %s: %w", req.URL.Host, errors.Unwrap(err))
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download the bill from %s: status %d", req.URL.Host, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("download the bill from %s: %w", req.URL.Host, err)
	}
	if int64(len(data)) > limit {
		return nil, InvalidBill("the file is larger than %d bytes", limit)
	}
	return data, nil
}
