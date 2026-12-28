package wechatpay

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/luminyra/till/internal/adapter/provider"
	"github.com/luminyra/till/internal/domain"
)

// maxBill bounds the file of a bill.
const maxBill = 64 << 20

// noBill is the error of a day on which nothing happened.
const noBill = "NO_STATEMENT_EXIST"

// Bill reads the trade bill of a day, of all its orders and refunds, and the
// fund flow bill of the merchant's basic account, whose balance they change:
//
//	https://pay.weixin.qq.com/doc/v3/merchant/4012791866
//	https://pay.weixin.qq.com/doc/v3/merchant/4012791867
//
// WeChat Pay makes them after 10:00 of the next day, and keeps them for three
// months.
func (c *Channel) Bill(ctx context.Context, day time.Time) (provider.Bill, error) {
	date := day.Format(time.DateOnly)
	var bill provider.Bill
	trades, err := c.bill(ctx, "/v3/bill/tradebill?bill_date="+date+"&bill_type=ALL")
	if err != nil {
		return bill, err
	}
	if trades != nil {
		if bill.Payments, bill.Refunds, err = c.parseTrades(trades); err != nil {
			return provider.Bill{}, err
		}
	}
	flows, err := c.bill(ctx, "/v3/bill/fundflowbill?bill_date="+date+"&account_type=BASIC")
	if err != nil {
		return provider.Bill{}, err
	}
	if flows != nil {
		if bill.Flows, err = parseFlows(flows); err != nil {
			return provider.Bill{}, err
		}
	}
	return bill, nil
}

// bill asks for a bill's file and downloads it; nil is of a day without one.
func (c *Channel) bill(ctx context.Context, path string) ([]byte, error) {
	status, body, err := c.call(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		err := c.failure(status, body)
		if e, ok := errors.AsType[*provider.Error](err); ok && e.Code == noBill {
			return nil, nil
		}
		return nil, err
	}
	var a struct {
		HashType    string `json:"hash_type"`
		HashValue   string `json:"hash_value"`
		DownloadURL string `json:"download_url"`
	}
	if json.Unmarshal(body, &a) != nil || a.HashType != "SHA1" || a.HashValue == "" {
		return nil, c.untrusted("the bill's answer has no SHA1 of its file")
	}
	return c.download(ctx, a.DownloadURL, a.HashValue)
}

// download gets a bill's file. Its answer carries no signature: the hash
// that WeChat Pay signed proves the file.
//
//	https://pay.weixin.qq.com/doc/v3/merchant/4012791868
func (c *Channel) download(ctx context.Context, from, hash string) ([]byte, error) {
	u, err := url.Parse(from)
	if err != nil || !c.trustedHost(u) {
		return nil, c.untrusted("the bill's file is not at WeChat Pay")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, c.untrusted("the bill's download_url cannot be used")
	}
	auth, err := c.Authorization(http.MethodGet, u.RequestURI(), rand.Text(), c.cfg.Now().Unix(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", auth)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "till")
	data, err := provider.Download(ctx, c.http, req, maxBill)
	if err != nil {
		return nil, err
	}
	sum := sha1.Sum(data)
	if !strings.EqualFold(hex.EncodeToString(sum[:]), hash) {
		return nil, provider.InvalidBill("the file's SHA1 is not the one WeChat Pay signed")
	}
	return data, nil
}

// trustedHost reports whether u is of the API's own host, or of WeChat Pay
// over https: the request to it is signed, and goes nowhere else.
func (c *Channel) trustedHost(u *url.URL) bool {
	if u.User != nil {
		return false
	}
	base, err := url.Parse(c.cfg.BaseURL)
	return err == nil && base.Scheme == u.Scheme && base.Host == u.Host ||
		u.Scheme == "https" && (u.Host == "api.mch.weixin.qq.com" || strings.HasSuffix(u.Host, ".mch.weixin.qq.com"))
}

// table reads a bill's file: a header and its rows, then the header of the
// totals and their one row. Each field of a row starts with a backtick, and
// a comma within a field is escaped.
func table(data []byte) (header []string, rows [][]string, totals map[string]string, err error) {
	if !utf8.Valid(data) {
		return nil, nil, nil, provider.InvalidBill("the file is not UTF-8")
	}
	text := strings.TrimPrefix(string(data), "\ufeff")
	var lines []string
	for line := range strings.SplitSeq(text, "\n") {
		if line = strings.TrimSuffix(line, "\r"); line != "" {
			lines = append(lines, line)
		}
	}
	split := func(line string, width int) ([]string, error) {
		first, ok := strings.CutPrefix(line, "`")
		if !ok {
			return nil, provider.InvalidBill("a row does not start with a backtick")
		}
		fields := strings.Split(first, ",`")
		if len(fields) != width {
			return nil, provider.InvalidBill("a row has %d fields, the header %d", len(fields), width)
		}
		for i := range fields {
			fields[i] = strings.TrimSpace(fields[i])
		}
		return fields, nil
	}
	if len(lines) < 3 {
		return nil, nil, nil, provider.InvalidBill("the file has %d lines", len(lines))
	}
	header = strings.Split(lines[0], ",")
	n := len(lines)
	names := strings.Split(lines[n-2], ",")
	if strings.HasPrefix(lines[n-2], "`") {
		return nil, nil, nil, provider.InvalidBill("the file has no totals; it was cut short")
	}
	for _, line := range lines[1 : n-2] {
		row, err := split(line, len(header))
		if err != nil {
			return nil, nil, nil, err
		}
		rows = append(rows, row)
	}
	values, err := split(lines[n-1], len(names))
	if err != nil {
		return nil, nil, nil, err
	}
	totals = make(map[string]string, len(names))
	for i, name := range names {
		totals[name] = values[i]
	}
	return header, rows, totals, nil
}

// parseTrades reads a trade bill of type ALL:
// https://pay.weixin.qq.com/doc/v3/merchant/4013071246
func (c *Channel) parseTrades(data []byte) ([]provider.BillPayment, []provider.BillRefund, error) {
	header, rows, totals, err := table(data)
	if err != nil {
		return nil, nil, err
	}
	const (
		merchant, sub, transaction, order         = "商户号", "特约商户号", "微信订单号", "商户订单号"
		state, currency, fee                      = "交易状态", "货币种类", "手续费"
		settled, amount                           = "应结订单金额", "订单金额"
		refundID, requestID, refunded, refundable = "微信退款单号", "商户退款单号", "退款金额", "申请退款金额"
		refundState                               = "退款状态"
	)
	at, err := provider.Columns(header, merchant, sub, transaction, order, state, currency, fee, settled, amount,
		refundID, requestID, refunded, refundable, refundState)
	if err != nil {
		return nil, nil, err
	}
	var payments []provider.BillPayment
	var refunds []provider.BillRefund
	money := []string{settled, amount, refunded, refundable, fee}
	sums := map[string]*provider.Sum{}
	for _, name := range money {
		sums[name] = &provider.Sum{}
	}
	for i, row := range rows {
		get := func(name string) string { return row[at[name]] }
		bad := func(format string, args ...any) error {
			return provider.InvalidBill("row %d, order %q: "+format, append([]any{i + 1, get(order)}, args...)...)
		}
		if get(merchant) != c.cfg.MerchantID || get(sub) != "0" && get(sub) != "" {
			return nil, nil, bad("of merchant %q, sub-merchant %q", get(merchant), get(sub))
		}
		if get(currency) != domain.CNY {
			return nil, nil, bad("in %q", get(currency))
		}
		if get(order) == "" || get(transaction) == "" {
			return nil, nil, bad("no order or transaction number")
		}
		fen := map[string]int64{}
		for _, name := range money {
			n, err := provider.BillFen(get(name))
			if err != nil {
				return nil, nil, bad("%s: %v", name, err)
			}
			if err := sums[name].Add(n); err != nil {
				return nil, nil, err
			}
			fen[name] = n
		}
		switch get(state) {
		case "SUCCESS":
			if fen[amount] <= 0 || fen[settled] < 0 || fen[fee] < 0 || fen[refundable] != 0 || fen[refunded] != 0 {
				return nil, nil, bad("the amounts are not a payment's")
			}
			payments = append(payments, provider.BillPayment{OrderID: get(order), TradeID: get(transaction),
				Amount: fen[amount], Settled: fen[settled], Fee: fen[fee]})
		case "REFUND", "REVOKED":
			if fen[refundable] <= 0 || fen[refunded] < 0 || fen[fee] > 0 || fen[amount] != 0 || fen[settled] != 0 {
				return nil, nil, bad("the amounts are not a refund's")
			}
			r := provider.BillRefund{OrderID: get(order), TradeID: get(transaction), RequestID: get(requestID), ProviderID: get(refundID),
				Amount: fen[refundable], Settled: fen[refunded], Fee: -fen[fee]}
			switch get(refundState) {
			case "SUCCESS":
				r.Status = provider.RefundSucceeded
			case "FAIL":
				r.Status = provider.RefundFailed
			case "PROCESSING", "CHANGE":
				// CHANGE waits for the merchant, as ABNORMAL does.
				r.Status = provider.RefundPending
			default:
				return nil, nil, bad("refund status %q", get(refundState))
			}
			if r.RequestID == "" || r.RequestID == "0" {
				return nil, nil, bad("a refund without its number")
			}
			refunds = append(refunds, r)
		default:
			return nil, nil, bad("state %q", get(state))
		}
	}
	if err := provider.Count("总交易单数", totals["总交易单数"], len(rows)); err != nil {
		return nil, nil, err
	}
	for name, total := range map[string]string{settled: "应结订单总金额", amount: "订单总金额", refunded: "退款总金额",
		refundable: "申请退款总金额", fee: "手续费总金额"} {
		if err := sums[name].Equals(total, totals[total]); err != nil {
			return nil, nil, err
		}
	}
	return payments, refunds, nil
}

// tradeFlows are the 业务类型 of the money of orders, refunds and their fees.
var tradeFlows = []string{"交易", "扣除交易手续费", "退款", "退款关闭", "退还交易手续费"}

// parseFlows reads a fund flow bill:
// https://pay.weixin.qq.com/doc/v3/merchant/4013071249
func parseFlows(data []byte) ([]provider.BillFlow, error) {
	header, rows, totals, err := table(data)
	if err != nil {
		return nil, err
	}
	// The unit is part of the documented names of two columns.
	for i, h := range header {
		header[i] = strings.TrimSuffix(strings.TrimSuffix(h, "(元)"), "（元）")
	}
	const id, name, kind, direction, amount, reference = "资金流水单号", "业务名称", "业务类型", "收支类型", "收支金额", "业务凭证号"
	at, err := provider.Columns(header, id, name, kind, direction, amount, reference)
	if err != nil {
		return nil, err
	}
	var flows []provider.BillFlow
	var in, out provider.Sum
	var ins, outs int
	for i, row := range rows {
		get := func(name string) string { return row[at[name]] }
		n, err := provider.BillFen(get(amount))
		if err != nil || n < 0 || get(id) == "" {
			return nil, provider.InvalidBill("row %d, movement %q of %q", i+1, get(id), get(amount))
		}
		f := provider.BillFlow{ID: get(id), Reference: get(reference), Amount: n, Type: cmp.Or(get(kind), get(name)), Kind: provider.FlowOther}
		switch get(direction) {
		case "收入":
			err, ins = in.Add(n), ins+1
		case "支出":
			err, outs = out.Add(n), outs+1
			f.Amount = -n
		default:
			return nil, provider.InvalidBill("row %d, movement %q goes %q", i+1, f.ID, get(direction))
		}
		if err != nil {
			return nil, err
		}
		both := get(name) + get(kind)
		switch {
		case (get(name) == "交易" || get(name) == "退款") && slices.Contains(tradeFlows, get(kind)):
			f.Kind = provider.FlowTrade
		case (strings.Contains(both, "提现") || strings.Contains(both, "充值")) && !strings.Contains(both, "手续费"):
			f.Kind = provider.FlowBank
		}
		flows = append(flows, f)
	}
	return flows, errors.Join(
		provider.Count("资金流水总笔数", totals["资金流水总笔数"], len(rows)),
		provider.Count("收入笔数", totals["收入笔数"], ins), provider.Count("支出笔数", totals["支出笔数"], outs),
		in.Equals("收入金额", totals["收入金额"]), out.Equals("支出金额", totals["支出金额"]))
}
