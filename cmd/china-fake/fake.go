package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/luminyra/till/internal/adapter/alipay/alipaytest"
	"github.com/luminyra/till/internal/adapter/fakestate"
	"github.com/luminyra/till/internal/adapter/wechatpay/wechatpaytest"
)

// notice is a notification to post: built when it is posted, so that its
// signature is fresh.
type notice struct {
	name string
	// url is the notify_url of the trade.
	url  string
	make func() (http.Header, []byte)
	// alipay notices are taken when till answers "success".
	alipay bool
	at     time.Time
}

// fake is the fake Alipay and WeChat Pay, their pages and the control API.
type fake struct {
	cfg     config
	alipay  *alipaytest.Server
	wechat  *wechatpaytest.Server
	state   *fakestate.File
	log     *slog.Logger
	notices chan notice
	client  *http.Client
	// retries are the waits between attempts to post a notification.
	retries []time.Duration
}

// feeRate is what the fakes keep of a payment in their bills, 0.60%.
const feeRate = 60

func newFake(cfg config, logger *slog.Logger) (*fake, error) {
	base := strings.TrimSuffix(cfg.publicURL, "/")
	wx := wechatpaytest.Unstarted()
	wx.H5URL = base + "/wechatpay/h5/"
	wx.RefundStatus = cfg.refundStatus
	ali := alipaytest.Unstarted()
	ali.DownloadBase, wx.DownloadBase = base, base
	ali.FeeRate, wx.FeeRate = feeRate, feeRate
	state, err := fakestate.Open(cfg.stateFile, map[string]fakestate.Keeper{"alipay": ali, "wechatpay": wx})
	if err != nil {
		return nil, err
	}
	return &fake{cfg: cfg, alipay: ali, wechat: wx, state: state, log: logger, notices: make(chan notice, 1024),
		client:  &http.Client{Timeout: 15 * time.Second},
		retries: []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 15 * time.Second, 30 * time.Second}}, nil
}

func (f *fake) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/gateway.do", f.gateway)
	mux.Handle("GET /downloadBillFile.resource", f.alipay.Handler())
	mux.HandleFunc("/v3/", f.wechatAPI)
	mux.HandleFunc("GET /{$}", f.home)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	mux.HandleFunc("POST /alipay/trades/{no}/pay", f.alipayPaySubmit)
	mux.HandleFunc("GET /wechatpay/h5/{no}", f.wechatH5Page)
	mux.HandleFunc("POST /wechatpay/orders/{no}/pay", f.wechatPaySubmit)
	mux.HandleFunc("POST /fake/alipay/pay", f.controlAlipayPay)
	mux.HandleFunc("POST /fake/alipay/trades/{no}/pay", f.controlAlipayPay)
	mux.HandleFunc("POST /fake/wechatpay/orders/{no}/pay", f.controlWeChatPay)
	mux.HandleFunc("POST /fake/alipay/trades/{no}/refund", f.controlAlipayRefund)
	mux.HandleFunc("POST /fake/wechatpay/orders/{no}/refund", f.controlWeChatRefund)
	return f.state.Handler(mux, func(err error) { f.log.Error("state not written", slog.Any("error", err)) })
}

// gateway serves Alipay's gateway: to till, the signed methods it posts;
// to a browser, which GETs the cashier's URL, the cashier.
func (f *fake) gateway(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && r.URL.Query().Get("app_id") != "" {
		f.cashier(w, r)
		return
	}
	f.alipay.Handler().ServeHTTP(w, r)
}

// payAlipay pays an opened trade and posts its notification.
func (f *fake) payAlipay(no string) (alipaytest.Trade, error) {
	t, err := f.alipay.PayTrade(no)
	if err != nil {
		return t, err
	}
	f.emit(notice{name: "alipay " + t.Status + " " + no, url: t.NotifyURL, alipay: true,
		make: func() (http.Header, []byte) {
			h := http.Header{}
			h.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
			return h, f.alipay.Notification(no)
		}})
	return t, nil
}

// payWeChat pays an order and posts its notification.
func (f *fake) payWeChat(no string) (wechatpaytest.Order, error) {
	if err := f.wechat.Pay(no); err != nil {
		o, _ := f.wechat.Order(no)
		return o, err
	}
	o, _ := f.wechat.Order(no)
	f.emit(notice{name: "wechatpay TRANSACTION.SUCCESS " + no, url: o.NotifyURL, make: func() (http.Header, []byte) {
		h, body := f.wechat.Notification(no)
		h.Set("Content-Type", "application/json")
		return h, body
	}})
	return o, nil
}

// capture keeps what a handler wrote, besides writing it.
type capture struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
}

func (c *capture) WriteHeader(status int) {
	c.status = status
	c.ResponseWriter.WriteHeader(status)
}

func (c *capture) Write(b []byte) (int, error) {
	if c.status == 0 {
		c.status = http.StatusOK
	}
	c.body.Write(b)
	return c.ResponseWriter.Write(b)
}

// wechatAPI serves WeChat Pay's API to till, and posts the notification of
// a refund that succeeds at once.
func (f *fake) wechatAPI(w http.ResponseWriter, r *http.Request) {
	c := &capture{ResponseWriter: w}
	f.wechat.Handler().ServeHTTP(c, r)
	if r.Method != http.MethodPost || r.URL.Path != "/v3/refund/domestic/refunds" || c.status != http.StatusOK {
		return
	}
	var rf struct {
		OutRefundNo string `json:"out_refund_no"`
		OutTradeNo  string `json:"out_trade_no"`
		Status      string `json:"status"`
	}
	if json.Unmarshal(c.body.Bytes(), &rf) != nil || rf.Status != "SUCCESS" {
		return
	}
	o, _ := f.wechat.Order(rf.OutTradeNo)
	f.emit(notice{name: "wechatpay REFUND.SUCCESS " + rf.OutRefundNo, url: o.NotifyURL, make: func() (http.Header, []byte) {
		h, body := f.wechat.RefundNotification(rf.OutRefundNo)
		h.Set("Content-Type", "application/json")
		return h, body
	}})
}

// emit queues a notification, to post after cfg.notifyDelay.
func (f *fake) emit(n notice) {
	n.at = time.Now().Add(f.cfg.notifyDelay)
	select {
	case f.notices <- n:
	default:
		f.log.Warn("too many notifications waiting; dropped one", slog.String("notification", n.name))
	}
}

// deliver posts the queued notifications in order until ctx is done.
func (f *fake) deliver(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case n := <-f.notices:
			if wait := time.Until(n.at); wait > 0 {
				select {
				case <-ctx.Done():
					return
				case <-time.After(wait):
				}
			}
			f.post(ctx, n)
		}
	}
}

// target is where a notification goes: the notify_url, or its path on
// -till-url.
func (f *fake) target(notifyURL string) string {
	if f.cfg.tillURL == "" {
		return notifyURL
	}
	u, err := url.Parse(notifyURL)
	if err != nil {
		return notifyURL
	}
	return strings.TrimSuffix(f.cfg.tillURL, "/") + u.RequestURI()
}

// post posts one notification, retrying while till fails, as the providers
// do over a shorter time.
func (f *fake) post(ctx context.Context, n notice) {
	to := f.target(n.url)
	for attempt := 0; ; attempt++ {
		h, body := n.make()
		status, answer, err := f.send(ctx, to, h, body)
		if err == nil && status >= 200 && status < 300 && (!n.alipay || strings.TrimSpace(answer) == "success") {
			f.log.Info("notification posted", slog.String("notification", n.name), slog.String("url", to), slog.Int("status", status))
			return
		}
		if attempt >= len(f.retries) {
			f.log.Warn("notification dropped", slog.String("notification", n.name), slog.String("url", to), slog.Int("status", status), slog.Any("error", err))
			return
		}
		f.log.Info("notification not taken; retrying", slog.String("notification", n.name), slog.String("url", to),
			slog.Int("status", status), slog.Any("error", err))
		select {
		case <-ctx.Done():
			return
		case <-time.After(f.retries[attempt]):
		}
	}
}

func (f *fake) send(ctx context.Context, to string, h http.Header, body []byte) (int, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, to, bytes.NewReader(body))
	if err != nil {
		return 0, "", err
	}
	maps.Copy(req.Header, h)
	req.Header.Set("User-Agent", "china-fake")
	resp, err := f.client.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return resp.StatusCode, string(answer), nil
}

// controlAlipayPay pays a trade: one whose cashier was opened, by its
// out_trade_no, or the trade of the redirect_url in the form field url or
// of the order_string in the field order_string, which it opens first.
func (f *fake) controlAlipayPay(w http.ResponseWriter, r *http.Request) {
	no := r.PathValue("no")
	if no == "" {
		open, order := f.alipay.Open, r.FormValue("url")
		if s := r.FormValue("order_string"); s != "" {
			open, order = f.alipay.OpenOrder, s
		}
		t, err := open(order)
		if err != nil {
			reply(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		no = t.OutTradeNo
	}
	t, err := f.payAlipay(no)
	if err != nil {
		reply(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	reply(w, http.StatusOK, map[string]any{"out_trade_no": t.OutTradeNo, "trade_no": t.TradeNo, "trade_status": t.Status})
}

// controlWeChatPay pays an order by its out_trade_no.
func (f *fake) controlWeChatPay(w http.ResponseWriter, r *http.Request) {
	o, err := f.payWeChat(r.PathValue("no"))
	if err != nil {
		reply(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	reply(w, http.StatusOK, map[string]any{"out_trade_no": o.OutTradeNo, "transaction_id": o.TransactionID, "trade_state": o.State})
}

// refundAmount returns the form field amount, in fen, if it can be refunded of
// what is left.
func refundAmount(r *http.Request, left int64) (int64, bool) {
	n, err := strconv.ParseInt(r.FormValue("amount"), 10, 64)
	return n, err == nil && n > 0 && n <= left
}

// controlAlipayRefund refunds a trade as the merchant's console does, which
// till did not ask for, and posts its notification.
func (f *fake) controlAlipayRefund(w http.ResponseWriter, r *http.Request) {
	no := r.PathValue("no")
	t, ok := f.alipay.Trade(no)
	left := t.Amount
	for _, n := range t.Refunds {
		left -= n
	}
	amount, valid := refundAmount(r, left)
	if !ok || !valid || t.Status != "TRADE_SUCCESS" {
		reply(w, http.StatusConflict, map[string]string{"error": "no such trade, or not that much to refund"})
		return
	}
	id := "console" + rand.Text()
	f.alipay.ConsoleRefund(no, id, amount)
	f.emit(notice{name: "alipay refund " + id, url: t.NotifyURL, alipay: true, make: func() (http.Header, []byte) {
		h := http.Header{}
		h.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
		return h, f.alipay.RefundNotification(no, id)
	}})
	reply(w, http.StatusOK, map[string]any{"out_trade_no": no, "out_request_no": id, "amount": amount})
}

// controlWeChatRefund refunds an order as the merchant's console does.
func (f *fake) controlWeChatRefund(w http.ResponseWriter, r *http.Request) {
	no := r.PathValue("no")
	o, ok := f.wechat.Order(no)
	amount, valid := refundAmount(r, o.Amount-f.wechat.Refunded(no))
	if !ok || !valid || o.State != "SUCCESS" && o.State != "REFUND" {
		reply(w, http.StatusConflict, map[string]string{"error": "no such order, or not that much to refund"})
		return
	}
	rf := f.wechat.ConsoleRefund(no, amount, "SUCCESS")
	f.emit(notice{name: "wechatpay REFUND.SUCCESS " + rf.OutRefundNo, url: o.NotifyURL, make: func() (http.Header, []byte) {
		h, body := f.wechat.RefundNotification(rf.OutRefundNo)
		h.Set("Content-Type", "application/json")
		return h, body
	}})
	reply(w, http.StatusOK, map[string]any{"out_trade_no": no, "out_refund_no": rf.OutRefundNo, "amount": amount})
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
