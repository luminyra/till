package main

import (
	"fmt"
	"html/template"
	"net/http"
	"net/url"

	"github.com/luminyra/till/internal/adapter/alipay/alipaytest"
	"github.com/luminyra/till/internal/adapter/wechatpay/wechatpaytest"
)

var page = template.Must(template.New("page").Parse(`<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}} · china-fake</title>
<style>
body { font: 16px/1.5 system-ui, sans-serif; max-width: 44rem; margin: 3rem auto; padding: 0 1rem; color: #222; }
.warning { background: #fff3cd; border: 1px solid #e0c36c; padding: .75rem 1rem; border-radius: .5rem; }
.amount { font-size: 2rem; font-weight: 600; margin: 1.5rem 0 .25rem; }
.message { color: #a40000; }
form { display: inline; }
button { font: inherit; padding: .4rem .9rem; border-radius: .4rem; border: 1px solid #888; cursor: pointer; }
button.pay { background: #1677ff; color: #fff; border-color: #1677ff; }
button.wechat { background: #07c160; color: #fff; border-color: #07c160; }
.table { overflow-x: auto; }
table { border-collapse: collapse; width: 100%; font-size: .9rem; }
th, td { text-align: left; padding: .35rem .5rem; border-bottom: 1px solid #ddd; white-space: nowrap; }
code { font-size: .85em; }
</style>
</head>
<body>
<p class="warning"><strong>Not Alipay or WeChat Pay.</strong> This page belongs to china-fake, a fake for development and test platforms. No money moves. 这是模拟收银台，不会真的扣款。</p>
<h1>{{.Title}}</h1>
{{if .Amount}}<p class="amount">¥{{.Amount}}</p>{{end}}
{{if .ID}}<p><code>{{.ID}}</code> · {{.Status}}{{if .Subject}} · {{.Subject}}{{end}}</p>{{end}}
{{if .Message}}<p class="message">{{.Message}}</p>{{end}}
{{if .PayAction}}<form method="post" action="{{.PayAction}}"><button class="{{.ButtonClass}}">Pay ¥{{.Amount}}</button></form>{{end}}
{{if .Next}}<p><a href="{{.Next}}">Back to the shop</a></p>{{end}}
{{if .Home}}
<h2>Alipay trades</h2>
<p>A trade appears once its cashier, till's <code>redirect_url</code>, is opened, or its <code>order_string</code> is posted to <code>/fake/alipay/pay</code>.</p>
<div class="table"><table>
<tr><th>out_trade_no</th><th>Amount</th><th>Status</th><th>Subject</th><th></th></tr>
{{range .Trades}}<tr><td><code>{{.OutTradeNo}}</code></td><td>¥{{.Amount}}</td><td>{{.Status}}</td><td>{{.Subject}}</td>
<td>{{if .Open}}<form method="post" action="alipay/trades/{{.OutTradeNo}}/pay"><button class="pay">Pay</button></form>{{end}}</td></tr>
{{else}}<tr><td colspan="5">None yet.</td></tr>{{end}}
</table></div>
<h2>WeChat Pay orders</h2>
<div class="table"><table>
<tr><th>out_trade_no</th><th>Kind</th><th>Amount</th><th>State</th><th>Description</th><th></th></tr>
{{range .Orders}}<tr><td><code>{{.OutTradeNo}}</code></td><td>{{.Kind}}</td><td>¥{{.Amount}}</td><td>{{.Status}}</td><td>{{.Subject}}</td>
<td>{{if .Open}}<form method="post" action="wechatpay/orders/{{.OutTradeNo}}/pay"><button class="wechat">Pay</button></form>{{end}}</td></tr>
{{else}}<tr><td colspan="6">None yet.</td></tr>{{end}}
</table></div>
{{end}}
</body>
</html>
`))

type row struct {
	OutTradeNo, Kind, Amount, Status, Subject string
	Open                                      bool
}

type pageData struct {
	Title, ID, Status, Subject, Amount, Message string
	PayAction, ButtonClass, Next                string
	Home                                        bool
	Trades, Orders                              []row
}

// yuan formats fen.
func yuan(fen int64) string { return fmt.Sprintf("%d.%02d", fen/100, fen%100) }

func render(w http.ResponseWriter, status int, d pageData) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = page.Execute(w, d)
}

func (f *fake) home(w http.ResponseWriter, _ *http.Request) {
	d := pageData{Title: "china-fake", Home: true}
	for _, t := range f.alipay.Trades() {
		d.Trades = append(d.Trades, row{OutTradeNo: t.OutTradeNo, Amount: yuan(t.Amount), Status: t.Status, Subject: t.Subject,
			Open: t.Status == "WAIT_BUYER_PAY"})
	}
	for _, o := range f.wechat.Orders() {
		d.Orders = append(d.Orders, row{OutTradeNo: o.OutTradeNo, Kind: o.Kind, Amount: yuan(o.Amount), Status: o.State,
			Subject: o.Description, Open: o.State == "NOTPAY"})
	}
	render(w, http.StatusOK, d)
}

func tradePage(t alipaytest.Trade, message string) pageData {
	d := pageData{Title: "支付宝收银台 · Alipay cashier", ID: t.OutTradeNo, Status: t.Status, Subject: t.Subject, Amount: yuan(t.Amount),
		Message: message, ButtonClass: "pay"}
	if t.Status == "WAIT_BUYER_PAY" {
		// Relative to /gateway.do, as every link of the pages is, so that a
		// proxy can serve them under a path of its own.
		d.PayAction = "alipay/trades/" + url.PathEscape(t.OutTradeNo) + "/pay"
	} else {
		d.Next = t.ReturnURL
	}
	return d
}

// cashier opens Alipay's cashier of a URL that till returned.
func (f *fake) cashier(w http.ResponseWriter, r *http.Request) {
	t, err := f.alipay.Open("/gateway.do?" + r.URL.RawQuery)
	if err != nil {
		render(w, http.StatusBadRequest, pageData{Title: "Alipay cashier", Message: err.Error()})
		return
	}
	render(w, http.StatusOK, tradePage(t, ""))
}

func (f *fake) alipayPaySubmit(w http.ResponseWriter, r *http.Request) {
	t, err := f.payAlipay(r.PathValue("no"))
	switch {
	case t.OutTradeNo == "":
		render(w, http.StatusNotFound, pageData{Title: "Not found", Message: err.Error()})
	case err != nil:
		render(w, http.StatusConflict, tradePage(t, "This trade can no longer be paid."))
	case t.ReturnURL != "":
		http.Redirect(w, r, t.ReturnURL, http.StatusSeeOther)
	default:
		render(w, http.StatusOK, tradePage(t, "Paid."))
	}
}

func orderPage(o wechatpaytest.Order, message string) pageData {
	d := pageData{Title: "微信支付 · WeChat Pay", ID: o.OutTradeNo, Status: o.State, Subject: o.Description, Amount: yuan(o.Amount),
		Message: message, ButtonClass: "wechat"}
	if o.State == "NOTPAY" {
		d.PayAction = "../orders/" + url.PathEscape(o.OutTradeNo) + "/pay"
	}
	return d
}

// wechatH5Page is the h5_url of an H5 order, which a phone's browser opens.
func (f *fake) wechatH5Page(w http.ResponseWriter, r *http.Request) {
	o, ok := f.wechat.Order(r.PathValue("no"))
	if !ok {
		render(w, http.StatusNotFound, pageData{Title: "Not found", Message: "No such order."})
		return
	}
	render(w, http.StatusOK, orderPage(o, ""))
}

func (f *fake) wechatPaySubmit(w http.ResponseWriter, r *http.Request) {
	o, err := f.payWeChat(r.PathValue("no"))
	switch {
	case o.OutTradeNo == "":
		render(w, http.StatusNotFound, pageData{Title: "Not found", Message: "No such order."})
	case err != nil:
		render(w, http.StatusConflict, orderPage(o, "This order can no longer be paid."))
	default:
		render(w, http.StatusOK, orderPage(o, "Paid."))
	}
}
