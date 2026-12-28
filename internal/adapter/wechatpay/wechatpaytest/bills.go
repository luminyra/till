package wechatpaytest

import (
	"cmp"
	"crypto/rand"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/luminyra/till/internal/adapter/fakestate"
	"github.com/luminyra/till/internal/adapter/provider"
	"github.com/luminyra/till/internal/adapter/wechatpay"
)

// Movement is a movement of the merchant's balance that no order makes, such
// as a withdrawal: 业务名称 Name and 业务类型 Type.
type Movement struct {
	ID, Name, Type, Reference string
	// Amount is negative when money goes out.
	Amount int64
	At     time.Time
}

// bills is the state of the fake's bills.
type bills struct {
	// FeeRate is what WeChat Pay keeps of a payment, in hundredths of a
	// percent: 60 is 0.60%.
	FeeRate int64
	// EditBill, when set, changes the file of a bill, tradebill or
	// fundflowbill, before it is hashed; EditFile changes it after.
	EditBill, EditFile func(kind, file string) string
	// DownloadBase, when set, replaces the start of the download_url.
	DownloadBase string

	movements []Movement
	files     map[string]string
}

// Move adds a movement of the balance, at the fake's time.
func (s *Server) Move(m Movement) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next = fakestate.Number(s.next)
	m.ID, m.At = cmp.Or(m.ID, fmt.Sprintf("19000000012026%010d", s.next)), s.Now()
	s.movements = append(s.movements, m)
}

// PlaceOrder makes a paid order that another system of the merchant placed.
func (s *Server) PlaceOrder(outTradeNo string, amount int64) {
	s.mu.Lock()
	s.orders[outTradeNo] = &Order{OutTradeNo: outTradeNo, AppID: AppID, Kind: "native", Amount: amount, State: "NOTPAY",
		Description: "other", Placed: s.Now()}
	s.mu.Unlock()
	if err := s.Pay(outTradeNo); err != nil {
		panic(err)
	}
}

// ConsoleRefund refunds an order in the merchant's console, which gives it a
// number of its own, and returns the refund.
func (s *Server) ConsoleRefund(outTradeNo string, amount int64, status string) Refund {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next = fakestate.Number(s.next)
	r := &Refund{OutRefundNo: fmt.Sprintf("BO2026%010d", s.next), RefundID: fmt.Sprintf("5030000%010d", s.next), OutTradeNo: outTradeNo,
		Amount: amount, Status: status, Made: s.Now()}
	s.refunds[r.OutRefundNo] = r
	s.orders[outTradeNo].State = "REFUND"
	return *r
}

// Refunded returns what was refunded of an order.
func (s *Server) Refunded(outTradeNo string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	var n int64
	for _, r := range s.refunds {
		if r.OutTradeNo == outTradeNo && r.Status != "CLOSED" {
			n += r.Amount
		}
	}
	return n
}

// ForgetRefund makes the fake's API not know a refund that its bills have.
func (s *Server) ForgetRefund(outRefundNo string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refunds["forgotten "+outRefundNo] = s.refunds[outRefundNo]
	delete(s.refunds, outRefundNo)
}

func (b *bills) fee(amount int64) int64 { return (amount*b.FeeRate + 5000) / 10000 }

func (s *Server) serveBill(w http.ResponseWriter, r *http.Request) {
	kind, _ := strings.CutPrefix(r.URL.Path, "/v3/bill/")
	if r.URL.Path == "/v3/billdownload/file" {
		file, ok := s.files[r.URL.Query().Get("token")]
		if !ok {
			http.Error(w, "expired", http.StatusForbidden)
			return
		}
		if s.EditFile != nil {
			file = s.EditFile("", file)
		}
		// The file's answer carries no signature.
		_, _ = w.Write([]byte(file))
		return
	}
	q := r.URL.Query()
	day, err := time.ParseInLocation(time.DateOnly, q.Get("bill_date"), wechatpay.China)
	switch {
	case err != nil, kind == "tradebill" && q.Get("bill_type") != "ALL", kind == "fundflowbill" && q.Get("account_type") != "BASIC":
		s.reply(w, http.StatusBadRequest, errorBody("PARAM_ERROR", "参数错误"))
		return
	case s.Now().Before(day.AddDate(0, 0, 1).Add(10 * time.Hour)):
		s.reply(w, http.StatusBadRequest, errorBody("STATEMENT_CREATING", "账单生成中"))
		return
	}
	var file string
	if kind == "tradebill" {
		file = s.tradeBill(day)
	} else {
		file = s.fundBill(day)
	}
	if file == "" {
		s.reply(w, http.StatusBadRequest, errorBody("NO_STATEMENT_EXIST", "账单不存在"))
		return
	}
	if s.EditBill != nil {
		file = s.EditBill(kind, file)
	}
	token := rand.Text()
	if s.files == nil {
		s.files = map[string]string{}
	}
	s.files[token] = file
	sum := sha1.Sum([]byte(file))
	base := cmp.Or(s.DownloadBase, "http://"+r.Host)
	s.reply(w, http.StatusOK, map[string]string{"hash_type": "SHA1", "hash_value": hex.EncodeToString(sum[:]),
		"download_url": base + "/v3/billdownload/file?token=" + token})
}

func line(fields ...string) string { return "`" + strings.Join(fields, ",`") + "\r\n" }

func on(day, t time.Time) bool { return !t.Before(day) && t.Before(day.AddDate(0, 0, 1)) }

func stamp(t time.Time) string { return t.In(wechatpay.China).Format("2006-01-02 15:04:05") }

func signed(fen int64) string {
	if fen < 0 {
		return "-" + provider.Yuan(-fen)
	}
	return provider.Yuan(fen)
}

// dayOf returns the orders paid and the refunds made in a day, in order.
func (s *Server) dayOf(day time.Time) (orders []*Order, refunds []*Refund) {
	for _, no := range slices.Sorted(maps.Keys(s.orders)) {
		if o := s.orders[no]; o.TransactionID != "" && on(day, o.Paid) {
			orders = append(orders, o)
		}
	}
	for _, no := range slices.Sorted(maps.Keys(s.refunds)) {
		if r := s.refunds[no]; on(day, r.Made) {
			refunds = append(refunds, r)
		}
	}
	return orders, refunds
}

func (s *Server) tradeBill(day time.Time) string {
	orders, refunds := s.dayOf(day)
	if len(orders)+len(refunds) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\ufeff交易时间,公众账号ID,商户号,特约商户号,设备号,微信订单号,商户订单号,用户标识,交易类型,交易状态,付款银行,货币种类,应结订单金额,代金券金额,微信退款单号,商户退款单号,退款金额,充值券退款金额,退款类型,退款状态,商品名称,商户数据包,手续费,费率,订单金额,申请退款金额,费率备注\r\n")
	var paid, refunded, fees int64
	for _, o := range orders {
		fee := s.fee(o.Amount)
		paid, fees = paid+o.Amount, fees+fee
		b.WriteString(line(stamp(o.Paid), o.AppID, MerchantID, "0", "", o.TransactionID, o.OutTradeNo, "o-1", strings.ToUpper(o.Kind), "SUCCESS",
			"OTHERS", "CNY", provider.Yuan(o.Amount), "0.00", "0", "0", "0.00", "0.00", "", "", o.Description, "", provider.Yuan(fee)+"000", "0.60%",
			provider.Yuan(o.Amount), "0.00", ""))
	}
	for _, r := range refunds {
		o, fee := s.orders[r.OutTradeNo], s.fee(r.Amount)
		refunded, fees = refunded+r.Amount, fees-fee
		status := map[string]string{"CLOSED": "FAIL", "ABNORMAL": "CHANGE"}[r.Status]
		b.WriteString(line(stamp(r.Made), o.AppID, MerchantID, "0", "", o.TransactionID, o.OutTradeNo, "o-1", strings.ToUpper(o.Kind), "REFUND",
			"OTHERS", "CNY", "0.00", "0.00", r.RefundID, r.OutRefundNo, provider.Yuan(r.Amount), "0.00", "ORIGINAL", cmp.Or(status, r.Status),
			o.Description, "", signed(-fee)+"000", "0.60%", "0.00", provider.Yuan(r.Amount), ""))
	}
	b.WriteString("总交易单数,应结订单总金额,退款总金额,充值券退款总金额,手续费总金额,订单总金额,申请退款总金额\r\n")
	b.WriteString(line(fmt.Sprint(len(orders)+len(refunds)), provider.Yuan(paid), provider.Yuan(refunded), "0.00", signed(fees)+"000",
		provider.Yuan(paid), provider.Yuan(refunded)))
	return b.String()
}

func (s *Server) fundBill(day time.Time) string {
	orders, refunds := s.dayOf(day)
	var b strings.Builder
	b.WriteString("记账时间,微信支付业务单号,资金流水单号,业务名称,业务类型,收支类型,收支金额(元),账户结余(元),资金变更提交申请人,备注,业务凭证号\r\n")
	var in, out int64
	var ins, outs int
	move := func(m Movement) {
		direction, amount := "收入", m.Amount
		if amount < 0 {
			direction, amount = "支出", -amount
			out, outs = out+amount, outs+1
		} else {
			in, ins = in+amount, ins+1
		}
		b.WriteString(line(stamp(m.At), "4200", m.ID, m.Name, m.Type, direction, provider.Yuan(amount), "0.00", "system", "", m.Reference))
	}
	for _, o := range orders {
		move(Movement{ID: o.TransactionID + "1", Name: "交易", Type: "交易", Amount: o.Amount, Reference: o.OutTradeNo, At: o.Paid})
		if fee := s.fee(o.Amount); fee > 0 {
			move(Movement{ID: o.TransactionID + "2", Name: "交易", Type: "扣除交易手续费", Amount: -fee, Reference: o.OutTradeNo, At: o.Paid})
		}
	}
	for _, r := range refunds {
		move(Movement{ID: r.RefundID + "1", Name: "退款", Type: "退款", Amount: -r.Amount, Reference: r.OutRefundNo, At: r.Made})
		if fee := s.fee(r.Amount); fee > 0 {
			move(Movement{ID: r.RefundID + "2", Name: "退款", Type: "退还交易手续费", Amount: fee, Reference: r.OutRefundNo, At: r.Made})
		}
		if r.Status == "CLOSED" {
			move(Movement{ID: r.RefundID + "3", Name: "退款", Type: "退款关闭", Amount: r.Amount, Reference: r.OutRefundNo, At: r.Made})
		}
	}
	for _, m := range s.movements {
		if on(day, m.At) {
			move(m)
		}
	}
	if ins+outs == 0 {
		return ""
	}
	b.WriteString("资金流水总笔数,收入笔数,收入金额,支出笔数,支出金额\r\n")
	b.WriteString(line(fmt.Sprint(ins+outs), fmt.Sprint(ins), provider.Yuan(in), fmt.Sprint(outs), provider.Yuan(out)))
	return b.String()
}
