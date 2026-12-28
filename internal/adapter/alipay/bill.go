package alipay

import (
	"archive/zip"
	"bytes"
	"cmp"
	"context"
	"encoding/csv"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"

	"github.com/luminyra/till/internal/adapter/provider"
)

// maxBill bounds the zip of a bill, and maxBillFile each file in it.
const (
	maxBill     = 64 << 20
	maxBillFile = 256 << 20
)

// Bill reads the trade bill of a day, of its orders and refunds, and the
// account bill, of every movement of the merchant's balance, with
// alipay.data.dataservice.bill.downloadurl.query:
//
//	https://opendocs.alipay.com/open/028woc.md
//	https://opendocs.alipay.com/open/03axls.md
//
// Alipay makes them by about 9:00 of the next day.
func (c *Channel) Bill(ctx context.Context, day time.Time) (provider.Bill, error) {
	date := day.Format(time.DateOnly)
	var bill provider.Bill
	trades, err := c.bill(ctx, "trade", date, "业务明细")
	if err != nil {
		return bill, err
	}
	if trades != nil {
		if bill.Payments, bill.Refunds, err = trades.trades(); err != nil {
			return provider.Bill{}, err
		}
	}
	flows, err := c.bill(ctx, "signcustomer", date, "账务明细")
	if err != nil {
		return provider.Bill{}, err
	}
	if flows != nil {
		if bill.Flows, err = flows.flows(); err != nil {
			return provider.Bill{}, err
		}
	}
	return bill, nil
}

// bill gets the detail file, whose first line has title, of a kind of bill;
// nil is of a day without movements.
func (c *Channel) bill(ctx context.Context, kind, date, title string) (*detail, error) {
	a, err := c.call(ctx, "alipay.data.dataservice.bill.downloadurl.query", map[string]string{"bill_type": kind, "bill_date": date})
	if err != nil {
		return nil, err
	}
	if a.BillFileCode == "EMPTY_DATA_WITH_BILL_FILE" {
		return nil, nil
	}
	u, err := url.Parse(a.BillDownloadURL)
	if err != nil || !c.trustedHost(u) {
		return nil, c.temporary("UNTRUSTED_URL", "the bill's file is not at Alipay")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, c.temporary("UNTRUSTED_URL", "the bill's URL cannot be used")
	}
	data, err := provider.Download(ctx, c.http, req, maxBill)
	if err != nil {
		return nil, err
	}
	text, err := unzip(data, title)
	if err != nil {
		return nil, err
	}
	return c.parse(text)
}

// trustedHost reports whether u is the gateway's own host, or Alipay's, whose
// http URLs, as it gives them, it turns into https: nothing else vouches for
// the file.
func (c *Channel) trustedHost(u *url.URL) bool {
	if u.User != nil {
		return false
	}
	if gateway, err := url.Parse(c.cfg.Gateway); err == nil && gateway.Scheme == u.Scheme && gateway.Host == u.Host {
		return true
	}
	host := u.Hostname()
	if !strings.HasSuffix(host, ".alipay.com") && !strings.HasSuffix(host, ".alipaydev.com") || u.Port() != "" ||
		u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	u.Scheme = "https"
	return true
}

// unzip returns the one file of a bill's zip whose first line has title and
// is of the details, not of the totals (汇总) that come with them, decoded
// from GBK.
func unzip(data []byte, title string) (string, error) {
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", provider.InvalidBill("the file is not a zip")
	}
	found := ""
	for _, f := range z.File {
		if f.FileInfo().IsDir() {
			continue
		}
		r, err := f.Open()
		if err != nil {
			return "", provider.InvalidBill("the zip: %v", err)
		}
		raw, err := io.ReadAll(io.LimitReader(r, maxBillFile+1))
		// Reading to the end checks the file's CRC.
		if err = errors.Join(err, r.Close()); err != nil || len(raw) > maxBillFile {
			return "", provider.InvalidBill("the zip: a file cannot be read, or is too large: %v", err)
		}
		if !utf8.Valid(raw) {
			if raw, err = simplifiedchinese.GB18030.NewDecoder().Bytes(raw); err != nil || bytes.ContainsRune(raw, utf8.RuneError) {
				return "", provider.InvalidBill("a file is neither UTF-8 nor GBK")
			}
		}
		text := strings.TrimPrefix(string(raw), "\ufeff")
		first, _, _ := strings.Cut(text, "\n")
		if !strings.HasPrefix(first, "#") || !strings.Contains(first, title) || strings.Contains(first, "汇总") {
			continue
		}
		if found != "" {
			return "", provider.InvalidBill("two files of %s", title)
		}
		found = text
	}
	if found == "" {
		return "", provider.InvalidBill("no file of %s", title)
	}
	return found, nil
}

// detail is a file of details: a header and its rows, between lines that
// start with #.
type detail struct {
	at   map[string]int
	rows [][]string
	// notes are the lines that start with #.
	notes string
}

// parse reads a file of details. Merchants choose the columns of their
// bills, so the columns are found by name.
func (c *Channel) parse(text string) (*detail, error) {
	d := &detail{}
	var header []string
	ended := false
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "":
			continue
		case strings.HasPrefix(line, "#"):
			d.notes += line + "\n"
			if strings.Contains(line, "列表结束") {
				ended = true
			}
			account, ok := strings.CutPrefix(strings.ReplaceAll(line, ":", "："), "#账号：")
			if ok && c.cfg.SellerID != "" && !strings.Contains(account, c.cfg.SellerID) {
				return nil, provider.InvalidBill("the bill is of another account")
			}
			continue
		case ended:
			return nil, provider.InvalidBill("a row after the end of the list")
		}
		r := csv.NewReader(strings.NewReader(line))
		r.FieldsPerRecord, r.LazyQuotes = -1, true
		row, err := r.Read()
		if err != nil {
			return nil, provider.InvalidBill("a row cannot be read: %v", err)
		}
		for i := range row {
			row[i] = strings.TrimSpace(row[i])
		}
		// A line may end with a comma.
		if n := len(row); header != nil && n == len(header)+1 && row[n-1] == "" {
			row = row[:n-1]
		}
		if header == nil {
			if n := len(row); row[n-1] == "" {
				row = row[:n-1]
			}
			header = row
			for i, h := range header {
				// The unit follows a name, 订单金额（元）, or more of it, 收入金额（+元）.
				h, _, _ = strings.Cut(strings.ReplaceAll(h, "(", "（"), "（")
				header[i] = strings.TrimSpace(h)
			}
			continue
		}
		if len(row) != len(header) {
			return nil, provider.InvalidBill("row %d has %d fields, the header %d", len(d.rows)+1, len(row), len(header))
		}
		d.rows = append(d.rows, row)
	}
	if header == nil || !ended {
		return nil, provider.InvalidBill("the list of details has no header or no end; the file was cut short")
	}
	at, err := provider.Columns(header)
	d.at = at
	return d, err
}

func (d *detail) need(names ...string) error {
	for _, n := range names {
		if _, ok := d.at[n]; !ok {
			return provider.InvalidBill("no column %q", n)
		}
	}
	return nil
}

// trades reads the details of a trade bill.
func (d *detail) trades() ([]provider.BillPayment, []provider.BillRefund, error) {
	const trade, order, kind, amount, received, fee, batch = "支付宝交易号", "商户订单号", "业务类型", "订单金额", "商家实收", "服务费", "退款批次号"
	for name, i := range d.at {
		// 退款批次号, or 退款批次号/请求号: the out_request_no.
		if name != batch && strings.HasPrefix(name, batch) {
			d.at[batch] = i
			break
		}
	}
	if err := d.need(trade, order, kind, amount, received, fee, batch); err != nil {
		return nil, nil, err
	}
	var payments []provider.BillPayment
	var refunds []provider.BillRefund
	for i, row := range d.rows {
		get := func(name string) string { return row[d.at[name]] }
		bad := func(format string, args ...any) error {
			return provider.InvalidBill("row %d, order %q: "+format, append([]any{i + 1, get(order)}, args...)...)
		}
		if get(order) == "" || get(trade) == "" {
			return nil, nil, bad("no order or trade number")
		}
		fen := map[string]int64{}
		for _, name := range []string{amount, received, fee} {
			n, err := provider.BillFen(strings.TrimPrefix(get(name), "+"))
			if err != nil {
				return nil, nil, bad("%s: %v", name, err)
			}
			fen[name] = n
		}
		// The fee is negative as it leaves the account, and positive when
		// a refund gives it back.
		switch get(kind) {
		case "交易":
			if fen[amount] <= 0 || fen[received] < 0 || fen[fee] > 0 {
				return nil, nil, bad("the amounts are not a payment's")
			}
			payments = append(payments, provider.BillPayment{OrderID: get(order), TradeID: get(trade), Amount: fen[amount],
				Settled: fen[received], Fee: -fen[fee]})
		case "退款":
			if fen[amount] >= 0 || fen[received] > 0 || fen[fee] < 0 {
				return nil, nil, bad("the amounts are not a refund's")
			}
			refunds = append(refunds, provider.BillRefund{OrderID: get(order), TradeID: get(trade),
				RequestID: cmp.Or(get(batch), get(order)), Amount: -fen[amount], Settled: -fen[received], Fee: fen[fee],
				Status: provider.RefundSucceeded})
		default:
			return nil, nil, bad("kind %q", get(kind))
		}
	}
	return payments, refunds, errors.Join(d.total("交易合计", len(payments), nil, false), d.total("退款合计", len(refunds), nil, false))
}

// The 业务类型 of the money of orders and refunds, and of fees.
var (
	tradeFlows = []string{"在线支付", "交易付款", "交易退款", "退款"}
	feeFlows   = []string{"收费", "退费"}
	bankFlows  = []string{"提现", "充值"}
)

// flows reads the details of an account bill.
func (d *detail) flows() ([]provider.BillFlow, error) {
	const id, order, in, out, kind = "账务流水号", "商户订单号", "收入金额", "支出金额", "业务类型"
	if err := d.need(id, order, in, out, kind); err != nil {
		return nil, err
	}
	var flows []provider.BillFlow
	var ins, outs provider.Sum
	var inRows, outRows int
	for i, row := range d.rows {
		get := func(name string) string { return row[d.at[name]] }
		// An amount that is not there is printed empty, or as zero.
		income, err := provider.BillFen(cmp.Or(strings.TrimPrefix(get(in), "+"), "0"))
		expense, err2 := provider.BillFen(cmp.Or(get(out), "0"))
		if err = errors.Join(err, err2); err != nil || income < 0 || expense > 0 || income != 0 && expense != 0 || get(id) == "" {
			return nil, provider.InvalidBill("row %d, movement %q of %q in, %q out", i+1, get(id), get(in), get(out))
		}
		if income != 0 {
			inRows++
		}
		if expense != 0 {
			outRows++
		}
		if err := errors.Join(ins.Add(income), outs.Add(expense)); err != nil {
			return nil, err
		}
		f := provider.BillFlow{ID: get(id), Reference: get(order), Amount: income + expense, Type: get(kind), Kind: provider.FlowOther}
		switch {
		case slices.Contains(tradeFlows, f.Type):
			f.Kind = provider.FlowTrade
		case slices.Contains(feeFlows, f.Type) && f.Reference != "":
			f.Kind = provider.FlowFee
		case slices.Contains(bankFlows, f.Type):
			f.Kind = provider.FlowBank
		}
		flows = append(flows, f)
	}
	return flows, errors.Join(d.total("收入合计", inRows, &ins, true), d.total("支出合计", outRows, &outs, true))
}

var totalPattern = regexp.MustCompile(`#(\p{Han}+)[：:]\s*(\d+)笔(?:[，,]共([+-]?[0-9.]+)元)?`)

// total compares the number of rows, and their sum, with what a note such as
// #收入合计：1笔，共0.88元 says.
func (d *detail) total(name string, rows int, sum *provider.Sum, required bool) error {
	for _, m := range totalPattern.FindAllStringSubmatch(d.notes, -1) {
		if m[1] != name {
			continue
		}
		err := provider.Count(name, m[2], rows)
		if sum != nil {
			err = errors.Join(err, sum.Equals(name, strings.TrimPrefix(m[3], "+")))
		}
		return err
	}
	if required {
		return provider.InvalidBill("no total %s", name)
	}
	return nil
}
