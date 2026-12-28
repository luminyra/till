package alipaytest

import (
	"archive/zip"
	"bytes"
	"cmp"
	"crypto/rand"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"

	"github.com/luminyra/till/internal/adapter/alipay"
	"github.com/luminyra/till/internal/adapter/fakestate"
	"github.com/luminyra/till/internal/adapter/provider"
)

// billPath is where the fake serves the files of its bills.
const billPath = "/downloadBillFile.resource"

// refund is a refund as a bill tells it.
type refund struct {
	id     string
	amount int64
	at     time.Time
}

// Movement is a movement of the account that no trade makes, such as a
// withdrawal, 提现.
type Movement struct {
	ID, Type, Reference string
	// Amount is negative when money goes out.
	Amount int64
	At     time.Time
}

// bills is the state of the fake's bills.
type bills struct {
	// FeeRate is what Alipay keeps of a payment, in hundredths of a percent:
	// 60 is 0.60%.
	FeeRate int64
	// EditBill, when set, changes the file of details of a bill, trade or
	// signcustomer, before it is zipped; EditFile changes the zip.
	EditBill func(kind, file string) string
	EditFile func(zip []byte) []byte
	// DownloadBase, when set, replaces the start of the bill_download_url.
	DownloadBase string

	movements []Movement
	files     map[string][]byte
}

// refund notes a refund of a trade; s.mu is held.
func (s *Server) refund(t *Trade, id string, amount int64) {
	t.Refunds[id] = amount
	t.made = append(t.made, refund{id: id, amount: amount, at: s.Now()})
}

// Move adds a movement of the account, at the fake's time.
func (s *Server) Move(m Movement) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next = fakestate.Number(s.next)
	m.ID, m.At = cmp.Or(m.ID, fmt.Sprintf("3026%016d", s.next)), s.Now()
	s.movements = append(s.movements, m)
}

// PlaceTrade makes a paid trade that another system of the merchant made.
func (s *Server) PlaceTrade(outTradeNo string, amount int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next = fakestate.Number(s.next)
	s.trades[outTradeNo] = &Trade{OutTradeNo: outTradeNo, TradeNo: fmt.Sprintf("2026%016d", s.next), Amount: amount, Status: "TRADE_SUCCESS",
		Refunds: map[string]int64{}, Opened: s.Now(), Paid: s.Now()}
}

// ConsoleRefund refunds a trade in the merchant's console under the number
// id, which may be empty: the bill then has none, and no query finds it. A
// trade refunded in full is closed, as Alipay closes it.
func (s *Server) ConsoleRefund(outTradeNo, id string, amount int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.trades[outTradeNo]
	if id != "" {
		s.refund(t, id, amount)
	} else {
		t.made = append(t.made, refund{amount: amount, at: s.Now()})
	}
	var refunded int64
	for _, r := range t.made {
		refunded += r.amount
	}
	if refunded >= t.Amount {
		t.Status = "TRADE_CLOSED"
	}
}

// RefundNotification returns the body of Alipay's notification of a refund,
// whose number is its out_biz_no.
func (s *Server) RefundNotification(outTradeNo, id string) []byte {
	v, _ := url.ParseQuery(string(s.Notification(outTradeNo)))
	v.Set("out_biz_no", id)
	v.Del("sign")
	return []byte(Sign(v).Encode())
}

// ForgetRefund makes the refund query not find a refund that the bills have.
func (s *Server) ForgetRefund(outTradeNo, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.trades[outTradeNo].Refunds, id)
}

func (b *bills) fee(amount int64) int64 { return (amount*b.FeeRate + 5000) / 10000 }

// billURL answers alipay.data.dataservice.bill.downloadurl.query; s.mu is
// held.
func (s *Server) billURL(kind, date string) map[string]any {
	day, err := time.ParseInLocation(time.DateOnly, date, alipay.China)
	if err != nil || kind != "trade" && kind != "signcustomer" {
		return business("isp.invalid-parameter")
	}
	if s.Now().Before(day.AddDate(0, 0, 1).Add(9 * time.Hour)) {
		return business("isp.bill_not_exist")
	}
	title, file, empty := "业务明细", "", false
	if kind == "trade" {
		file, empty = s.tradeBill(day)
	} else {
		title = "账务明细"
		file, empty = s.accountBill(day)
	}
	if empty {
		return ok(map[string]any{"bill_download_url": s.fileURL(nil), "bill_file_code": "EMPTY_DATA_WITH_BILL_FILE"})
	}
	if s.EditBill != nil {
		file = s.EditBill(kind, file)
	}
	summary := strings.Replace("#支付宝"+title+"查询\r\n#------汇总------\r\n合计\r\n", "明细查询", "汇总查询", 1)
	data := Zip(map[string]string{SellerID + "_" + title + ".csv": file, SellerID + "_" + title + "(汇总).csv": summary})
	if s.EditFile != nil {
		data = s.EditFile(data)
	}
	return ok(map[string]any{"bill_download_url": s.fileURL(data)})
}

func (s *Server) fileURL(data []byte) string {
	id := rand.Text()
	if s.files == nil {
		s.files = map[string][]byte{}
	}
	s.files[id] = data
	base := s.DownloadBase
	if base == "" && s.Server != nil {
		base = s.URL
	}
	return base + billPath + "?bizType=trade&fileId=" + id
}

// Zip zips files, encoded in GBK as Alipay's are.
func Zip(files map[string]string) []byte {
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		raw, err := simplifiedchinese.GBK.NewEncoder().String(files[name])
		if err != nil {
			panic(err)
		}
		w, err := z.Create(name)
		if err == nil {
			_, err = w.Write([]byte(raw))
		}
		if err != nil {
			panic(err)
		}
	}
	if err := z.Close(); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

func (s *Server) serveBill(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	data := s.files[r.URL.Query().Get("fileId")]
	s.mu.Unlock()
	if data == nil {
		http.Error(w, "expired", http.StatusNotFound)
		return
	}
	_, _ = w.Write(data)
}

func on(day, t time.Time) bool { return !t.Before(day) && t.Before(day.AddDate(0, 0, 1)) }

func stamp(t time.Time) string { return t.In(alipay.China).Format(alipay.TimeLayout) }

func signed(fen int64) string {
	if fen < 0 {
		return "-" + provider.Yuan(-fen)
	}
	return provider.Yuan(fen)
}

// each calls pay with the trades paid in a day, and back with its refunds.
func (s *Server) each(day time.Time, pay func(t *Trade), back func(t *Trade, r refund)) {
	for _, no := range slices.Sorted(maps.Keys(s.trades)) {
		t := s.trades[no]
		if !t.Paid.IsZero() && on(day, t.Paid) {
			pay(t)
		}
		for _, r := range t.made {
			if on(day, r.at) {
				back(t, r)
			}
		}
	}
}

func (s *Server) tradeBill(day time.Time) (string, bool) {
	var b strings.Builder
	fmt.Fprintf(&b, "#支付宝业务明细查询\r\n#账号：[%s0156]\r\n#起始日期：[%s]   终止日期：[%s]\r\n", SellerID, stamp(day), stamp(day.AddDate(0, 0, 1)))
	b.WriteString("#-----------------------------------------业务明细列表----------------------------------------\r\n")
	b.WriteString("支付宝交易号,商户订单号,业务类型,商品名称,创建时间,完成时间,门店编号,门店名称,操作员,终端号,对方账户,订单金额（元）,商家实收（元）,支付宝红包（元）,集分宝（元）,支付宝优惠（元）,商家优惠（元）,券核销金额（元）,券名称,商家红包消费金额（元）,卡消费金额（元）,退款批次号/请求号,服务费（元）,分润（元）,备注\r\n")
	row := func(t *Trade, kind string, at time.Time, amount int64, batch string, fee int64) {
		b.WriteString(strings.Join([]string{t.TradeNo + "\t", t.OutTradeNo + "\t", kind, cmp.Or(t.Subject, "Payment"), stamp(t.Opened), stamp(at), "", "", "", "",
			"*明(138****0000)", signed(amount), signed(amount), "0.00", "0.00", "0.00", "0.00", "0.00", "", "0.00", "0.00", batch, signed(fee), "0.00", ""}, ",") + "\r\n")
	}
	var payments, refunds int
	var paid, back int64
	s.each(day, func(t *Trade) {
		payments, paid = payments+1, paid+t.Amount
		row(t, "交易", t.Paid, t.Amount, "", -s.fee(t.Amount))
	}, func(t *Trade, r refund) {
		refunds, back = refunds+1, back+r.amount
		row(t, "退款", r.at, -r.amount, r.id, s.fee(r.amount))
	})
	b.WriteString("#-----------------------------------------业务明细列表结束------------------------------------\r\n")
	fmt.Fprintf(&b, "#交易合计：%d笔，商家实收共%s元，商家优惠共0.00元\r\n#退款合计：%d笔，商家实收退款共%s元，商家优惠退款共0.00元\r\n",
		payments, provider.Yuan(paid), refunds, signed(-back))
	fmt.Fprintf(&b, "#导出时间：[%s]\r\n", stamp(s.Now()))
	return b.String(), payments+refunds == 0
}

func (s *Server) accountBill(day time.Time) (string, bool) {
	var b strings.Builder
	fmt.Fprintf(&b, "#支付宝账务明细查询\r\n#账号：[%s0156]\r\n#起始日期：[%s]   终止日期：[%s]\r\n", SellerID, stamp(day), stamp(day.AddDate(0, 0, 1)))
	b.WriteString("#-----------------------------------------账务明细列表----------------------------------------\r\n")
	b.WriteString("账务流水号,业务流水号,商户订单号,商品名称,发生时间,对方账号,收入金额（+元）,支出金额（-元）,账户余额（元）,交易渠道,业务类型,备注\r\n")
	var ins, outs int
	var in, out int64
	move := func(m Movement) {
		if m.Amount == 0 {
			return
		}
		income, expense := "0.00", "0.00"
		if m.Amount > 0 {
			income, ins, in = provider.Yuan(m.Amount), ins+1, in+m.Amount
		} else {
			expense, outs, out = signed(m.Amount), outs+1, out+m.Amount
		}
		b.WriteString(strings.Join([]string{m.ID + "\t", "2026\t", m.Reference + "\t", "", stamp(m.At), "", income, expense, "0.00", "支付宝", m.Type, ""}, ",") + "\r\n")
	}
	s.each(day, func(t *Trade) {
		move(Movement{ID: t.TradeNo + "1", Type: "在线支付", Reference: t.OutTradeNo, Amount: t.Amount, At: t.Paid})
		move(Movement{ID: t.TradeNo + "2", Type: "收费", Reference: t.OutTradeNo, Amount: -s.fee(t.Amount), At: t.Paid})
	}, func(t *Trade, r refund) {
		id := t.TradeNo + r.id + fmt.Sprint(slices.Index(t.made, r))
		move(Movement{ID: id + "3", Type: "交易退款", Reference: t.OutTradeNo, Amount: -r.amount, At: r.at})
		move(Movement{ID: id + "4", Type: "退费", Reference: t.OutTradeNo, Amount: s.fee(r.amount), At: r.at})
	})
	for _, m := range s.movements {
		if on(day, m.At) {
			move(m)
		}
	}
	b.WriteString("#-----------------------------------------账务明细列表结束------------------------------------\r\n")
	fmt.Fprintf(&b, "#支出合计：%d笔，共%s元\r\n#收入合计：%d笔，共%s元\r\n#导出时间：[%s]\r\n", outs, signed(out), ins, provider.Yuan(in), stamp(s.Now()))
	return b.String(), ins+outs == 0
}
