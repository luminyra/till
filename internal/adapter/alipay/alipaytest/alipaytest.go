// Package alipaytest is a fake of the parts of Alipay's open platform that
// till calls, for tests: the gateway's alipay.trade.query,
// alipay.trade.close, alipay.trade.refund and
// alipay.trade.fastpay.refund.query, with the requests' RSA2 signatures
// checked and the answers signed, as Alipay signs them; the cashier of
// alipay.trade.page.pay and alipay.trade.wap.pay, and Alipay's app, which
// takes the signed order of alipay.trade.app.pay, which make a trade when a
// customer opens them; and Alipay's signed asynchronous notifications.
package alipaytest

import (
	"cmp"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/luminyra/till/internal/adapter/alipay"
	"github.com/luminyra/till/internal/adapter/fakestate"
	"github.com/luminyra/till/internal/adapter/provider"
)

// The fake's application and seller.
const (
	AppID    = "2021000000000001"
	SellerID = "2088000000000001"
)

var (
	keysOnce          sync.Once
	appKey, alipayKey *rsa.PrivateKey
)

// UseKeys makes the fake use the application's key app and Alipay's key
// alipay, instead of keys of its own, so that a fake that runs for long,
// development helpers, keeps them across restarts. It reports false, and
// changes nothing, once the fake's keys are in use.
func UseKeys(app, alipay *rsa.PrivateKey) bool {
	used := false
	keysOnce.Do(func() { appKey, alipayKey, used = app, alipay, true })
	return used
}

// keys returns the application's key and Alipay's, made once per process.
func keys() (*rsa.PrivateKey, *rsa.PrivateKey) {
	keysOnce.Do(func() {
		var err error
		if appKey, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
			panic(err)
		}
		if alipayKey, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
			panic(err)
		}
	})
	return appKey, alipayKey
}

// Trade is a trade of the fake.
type Trade struct {
	OutTradeNo, TradeNo string
	Amount              int64
	Status              string
	Method              string
	Refunds             map[string]int64
	// Subject, NotifyURL and ReturnURL are what the cashier's URL or the
	// app's order named.
	Subject, NotifyURL, ReturnURL string
	// Opened is when the cashier was first opened, and Paid when it was paid.
	Opened, Paid time.Time
	// made are the refunds in order, for the bills.
	made []refund
}

type failure struct {
	method, subCode string
	http            int
	times           int
}

// Server is a fake Alipay. Its zero value is not usable; call New.
type Server struct {
	*httptest.Server

	// Now is the clock of the answers.
	Now func() time.Time
	// Unsigned makes the gateway answer without a signature.
	Unsigned bool

	mu       sync.Mutex
	trades   map[string]*Trade
	failures []failure
	requests []string
	next     int
	bills
}

// New starts a fake Alipay.
func New() *Server {
	s := Unstarted()
	s.Server = httptest.NewServer(s.Handler())
	return s
}

// Unstarted returns a fake that serves nothing yet: serve its Handler on a
// listener of your own. Its embedded httptest.Server is nil.
func Unstarted() *Server {
	keys()
	return &Server{Now: time.Now, trades: map[string]*Trade{}}
}

// Handler returns the fake's gateway, at /gateway.do, and the files of its
// bills.
func (s *Server) Handler() http.Handler { return http.HandlerFunc(s.serve) }

// AppPrivateKey returns the application's key, which signs the requests.
func AppPrivateKey() *rsa.PrivateKey { a, _ := keys(); return a }

// AlipayPrivateKey returns Alipay's key, which signs the answers and
// notifications.
func AlipayPrivateKey() *rsa.PrivateKey { _, k := keys(); return k }

// AlipayPublicKey returns Alipay's public key, which verifies the answers.
func AlipayPublicKey() *rsa.PublicKey { _, k := keys(); return &k.PublicKey }

// AppPrivateKeyPEM and AlipayPublicKeyPEM return the keys in PEM, as a
// configuration names them.
func AppPrivateKeyPEM() string {
	der, _ := x509.MarshalPKCS8PrivateKey(AppPrivateKey())
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

func AlipayPublicKeyPEM() string {
	der, _ := x509.MarshalPKIXPublicKey(AlipayPublicKey())
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
}

// Gateway returns the fake gateway's URL.
func (s *Server) Gateway() string { return s.URL + "/gateway.do" }

// Config returns the configuration of a channel of the fake, with every
// flow on.
func (s *Server) Config() alipay.Config {
	return alipay.Config{AppID: AppID, SellerID: SellerID, PrivateKey: AppPrivateKey(), PublicKey: AlipayPublicKey(),
		Gateway: s.Gateway(), NotifyURL: "https://till.example/alipay/notify", ReturnURL: "https://shop.example/paid",
		Page: true, Wap: true, App: true, HTTP: s.Client(), Now: s.Now}
}

// Channel returns a channel of the fake.
func (s *Server) Channel() *alipay.Channel {
	ch, err := alipay.New(s.Config())
	if err != nil {
		panic(err)
	}
	return ch
}

// Fail makes the next times calls of method, or of any method when it is
// empty, fail: with the business error subCode, or with HTTP status 503
// when subCode is empty.
func (s *Server) Fail(method, subCode string, times int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := failure{method: method, subCode: subCode, times: times}
	if subCode == "" {
		f.http = http.StatusServiceUnavailable
	}
	s.failures = append(s.failures, f)
}

// Requests returns the methods called, in order.
func (s *Server) Requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.requests...)
}

// Trade returns a copy of a trade.
func (s *Server) Trade(outTradeNo string) (Trade, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.trades[outTradeNo]
	if !ok {
		return Trade{}, false
	}
	c := *t
	c.Refunds = maps.Clone(t.Refunds)
	return c, true
}

// Open is the customer opening the cashier of a redirect URL: its
// signature is checked and its trade made, waiting to be paid.
func (s *Server) Open(redirectURL string) (Trade, error) {
	u, err := url.Parse(redirectURL)
	if err != nil {
		return Trade{}, err
	}
	return s.open(u.Query())
}

// OpenOrder is Alipay's app taking the signed order string that a mobile
// app handed to Alipay's SDK: its signature is checked and its trade made.
func (s *Server) OpenOrder(orderString string) (Trade, error) {
	q, err := url.ParseQuery(orderString)
	if err != nil {
		return Trade{}, err
	}
	if q.Get("method") != "alipay.trade.app.pay" {
		return Trade{}, fmt.Errorf("alipaytest: not an app's order: method %q", q.Get("method"))
	}
	return s.open(q)
}

// products are the product codes of the methods that open a cashier.
var products = map[string]string{"alipay.trade.page.pay": "FAST_INSTANT_TRADE_PAY", "alipay.trade.wap.pay": "QUICK_WAP_WAY",
	"alipay.trade.app.pay": "QUICK_MSECURITY_PAY"}

func (s *Server) open(q url.Values) (Trade, error) {
	if q.Get("app_id") != AppID || !provider.Verify(&AppPrivateKey().PublicKey, alipay.SignContent(q, false), q.Get("sign")) {
		return Trade{}, fmt.Errorf("alipaytest: the order is not signed by the application")
	}
	var biz struct {
		OutTradeNo  string `json:"out_trade_no"`
		Subject     string `json:"subject"`
		TotalAmount string `json:"total_amount"`
		ProductCode string `json:"product_code"`
		TimeExpire  string `json:"time_expire"`
	}
	if err := json.Unmarshal([]byte(q.Get("biz_content")), &biz); err != nil {
		return Trade{}, err
	}
	if product := products[q.Get("method")]; product == "" || biz.ProductCode != product {
		return Trade{}, fmt.Errorf("alipaytest: %s with the product code %q", q.Get("method"), biz.ProductCode)
	}
	if q.Get("method") == "alipay.trade.app.pay" && strings.ContainsAny(biz.Subject, "/=&") {
		return Trade{}, fmt.Errorf("alipaytest: an app's order takes no /, = or & in its subject %q", biz.Subject)
	}
	amount, err := provider.Fen(biz.TotalAmount)
	if err != nil {
		return Trade{}, err
	}
	if biz.TimeExpire != "" {
		expires, err := time.ParseInLocation(alipay.TimeLayout, biz.TimeExpire, alipay.China)
		if err != nil {
			return Trade{}, err
		}
		if s.Now().After(expires) {
			return Trade{}, fmt.Errorf("alipaytest: the cashier expired at %s", biz.TimeExpire)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.trades[biz.OutTradeNo]
	if !ok {
		s.next = fakestate.Number(s.next)
		t = &Trade{OutTradeNo: biz.OutTradeNo, TradeNo: fmt.Sprintf("2026%016d", s.next), Amount: amount, Status: "WAIT_BUYER_PAY",
			Method: q.Get("method"), Refunds: map[string]int64{}, Subject: biz.Subject, NotifyURL: q.Get("notify_url"),
			ReturnURL: q.Get("return_url"), Opened: s.Now()}
		s.trades[biz.OutTradeNo] = t
	}
	c := *t
	c.Refunds = maps.Clone(t.Refunds)
	return c, nil
}

// Trades returns copies of the trades, the latest opened first.
func (s *Server) Trades() []Trade {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Trade, 0, len(s.trades))
	for _, t := range s.trades {
		c := *t
		c.Refunds = maps.Clone(t.Refunds)
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b Trade) int {
		return cmp.Or(b.Opened.Compare(a.Opened), strings.Compare(b.TradeNo, a.TradeNo))
	})
	return out
}

// PayTrade pays a trade whose cashier was opened.
func (s *Server) PayTrade(outTradeNo string) (Trade, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tr := s.trades[outTradeNo]
	if tr == nil {
		return Trade{}, fmt.Errorf("alipaytest: no trade %s: its cashier was never opened", outTradeNo)
	}
	if tr.Status != "WAIT_BUYER_PAY" {
		return *tr, fmt.Errorf("alipaytest: trade %s is %s", outTradeNo, tr.Status)
	}
	tr.Status, tr.Paid = "TRADE_SUCCESS", s.Now()
	return *tr, nil
}

// Pay pays the trade of a redirect URL, opening it first.
func (s *Server) Pay(redirectURL string) (Trade, error) {
	t, err := s.Open(redirectURL)
	if err != nil {
		return t, err
	}
	return s.PayTrade(t.OutTradeNo)
}

// SetStatus sets a trade's trade_status, such as TRADE_CLOSED.
func (s *Server) SetStatus(outTradeNo, status string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t := s.trades[outTradeNo]; t != nil {
		t.Status = status
	}
}

// Notification returns the body of Alipay's asynchronous notification of a
// trade, signed as Alipay signs it.
func (s *Server) Notification(outTradeNo string) []byte {
	s.mu.Lock()
	t := *s.trades[outTradeNo]
	s.next = fakestate.Number(s.next)
	id := strconv.Itoa(s.next)
	s.mu.Unlock()
	v := url.Values{
		"notify_time": {s.Now().In(alipay.China).Format(alipay.TimeLayout)}, "notify_type": {"trade_status_sync"},
		"notify_id": {"2026notify" + id}, "app_id": {AppID}, "charset": {"utf-8"}, "version": {"1.0"},
		"trade_no": {t.TradeNo}, "out_trade_no": {t.OutTradeNo}, "trade_status": {t.Status}, "seller_id": {SellerID},
		"total_amount": {provider.Yuan(t.Amount)}, "subject": {cmp.Or(t.Subject, "Payment")}, "sign_type": {"RSA2"},
	}
	return []byte(Sign(v).Encode())
}

// Sign signs a notification's parameters with Alipay's key.
func Sign(v url.Values) url.Values {
	_, key := keys()
	sig, err := provider.Sign(key, alipay.SignContent(v, true))
	if err != nil {
		panic(err)
	}
	v.Set("sign", sig)
	return v
}

func (s *Server) fail(method string) *failure {
	for i := range s.failures {
		f := &s.failures[i]
		if f.times > 0 && (f.method == "" || f.method == method) {
			f.times--
			return f
		}
	}
	return nil
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == billPath {
		s.serveBill(w, r)
		return
	}
	v := r.PostForm
	if r.URL.Path != "/gateway.do" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	method := v.Get("method")
	s.mu.Lock()
	s.requests = append(s.requests, method)
	f := s.fail(method)
	s.mu.Unlock()
	if f != nil && f.http != 0 {
		http.Error(w, "unavailable", f.http)
		return
	}
	node := map[string]any{}
	switch {
	case v.Get("app_id") != AppID || v.Get("sign_type") != "RSA2" ||
		!provider.Verify(&AppPrivateKey().PublicKey, alipay.SignContent(v, false), v.Get("sign")):
		node = map[string]any{"code": "40002", "msg": "Invalid Arguments", "sub_code": "isv.invalid-signature", "sub_msg": "验签出错"}
	case f != nil:
		node = map[string]any{"code": "40004", "msg": "Business Failed", "sub_code": f.subCode, "sub_msg": f.subCode}
	default:
		var biz map[string]string
		if err := json.Unmarshal([]byte(v.Get("biz_content")), &biz); err != nil {
			node = map[string]any{"code": "40002", "msg": "Invalid Arguments", "sub_code": "isv.invalid-biz-content"}
			break
		}
		s.mu.Lock()
		node = s.handle(method, biz)
		s.mu.Unlock()
	}
	raw, err := json.Marshal(node)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	_, key := keys()
	sig, _ := provider.Sign(key, raw)
	nodeName := map[string]string{
		"alipay.trade.query": "alipay_trade_query_response", "alipay.trade.close": "alipay_trade_close_response",
		"alipay.trade.refund": "alipay_trade_refund_response", "alipay.trade.fastpay.refund.query": "alipay_trade_fastpay_refund_query_response",
		"alipay.data.dataservice.bill.downloadurl.query": "alipay_data_dataservice_bill_downloadurl_query_response",
	}[method]
	if nodeName == "" {
		nodeName = "error_response"
	}
	body := `{"` + nodeName + `":` + string(raw)
	if !s.Unsigned {
		body += `,"sign":"` + sig + `"`
	}
	w.Header().Set("Content-Type", "text/html;charset=utf-8")
	_, _ = w.Write([]byte(body + "}"))
}

func ok(fields map[string]any) map[string]any {
	fields["code"], fields["msg"] = "10000", "Success"
	return fields
}

func business(sub string) map[string]any {
	return map[string]any{"code": "40004", "msg": "Business Failed", "sub_code": sub, "sub_msg": sub}
}

func (s *Server) handle(method string, biz map[string]string) map[string]any {
	t := s.trades[biz["out_trade_no"]]
	switch method {
	case "alipay.data.dataservice.bill.downloadurl.query":
		return s.billURL(biz["bill_type"], biz["bill_date"])
	case "alipay.trade.query":
		if t == nil {
			return business("ACQ.TRADE_NOT_EXIST")
		}
		return ok(map[string]any{"out_trade_no": t.OutTradeNo, "trade_no": t.TradeNo, "trade_status": t.Status,
			"total_amount": provider.Yuan(t.Amount), "buyer_pay_amount": provider.Yuan(t.Amount), "seller_id": SellerID})
	case "alipay.trade.close":
		switch {
		case t == nil:
			return business("ACQ.TRADE_NOT_EXIST")
		case t.Status != "WAIT_BUYER_PAY":
			return business("ACQ.TRADE_STATUS_ERROR")
		}
		t.Status = "TRADE_CLOSED"
		return ok(map[string]any{"out_trade_no": t.OutTradeNo, "trade_no": t.TradeNo})
	case "alipay.trade.refund":
		if t == nil {
			return business("ACQ.TRADE_NOT_EXIST")
		}
		if t.Status != "TRADE_SUCCESS" {
			return business("ACQ.TRADE_STATUS_ERROR")
		}
		amount, err := provider.Fen(biz["refund_amount"])
		if err != nil || amount <= 0 {
			return business("ACQ.REFUND_AMT_NOT_EQUAL_TOTAL")
		}
		id := biz["out_request_no"]
		change := "N"
		if prev, done := t.Refunds[id]; done {
			if prev != amount {
				return business("ACQ.REFUND_AMT_NOT_EQUAL_TOTAL")
			}
		} else {
			var refunded int64
			for _, a := range t.Refunds {
				refunded += a
			}
			if refunded+amount > t.Amount {
				return business("ACQ.REFUND_AMT_NOT_EQUAL_TOTAL")
			}
			change = "Y"
			s.refund(t, id, amount)
		}
		var refunded int64
		for _, a := range t.Refunds {
			refunded += a
		}
		return ok(map[string]any{"out_trade_no": t.OutTradeNo, "trade_no": t.TradeNo, "fund_change": change,
			"refund_fee": provider.Yuan(refunded)})
	case "alipay.trade.fastpay.refund.query":
		if t == nil {
			return business("ACQ.TRADE_NOT_EXIST")
		}
		amount, done := t.Refunds[biz["out_request_no"]]
		if !done {
			return ok(map[string]any{})
		}
		return ok(map[string]any{"out_trade_no": t.OutTradeNo, "trade_no": t.TradeNo, "out_request_no": biz["out_request_no"],
			"refund_amount": provider.Yuan(amount), "total_amount": provider.Yuan(t.Amount), "refund_status": "REFUND_SUCCESS"})
	}
	return map[string]any{"code": "40004", "msg": "Business Failed", "sub_code": "isv.invalid-method"}
}
