// Package wechatpaytest is a fake of the parts of WeChat Pay's API v3
// that till calls, for tests: Native, H5 and JSAPI orders, their query and
// close, refunds and their query. It checks the merchant's
// WECHATPAY2-SHA256-RSA2048 signature of every request and signs its
// answers with WeChat Pay's public key, PUB_KEY_ID_, or a platform
// certificate; and it makes WeChat Pay's notifications, signed, with their
// resources encrypted with the APIv3 key.
package wechatpaytest

import (
	"cmp"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"maps"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/luminyra/till/internal/provider"
	"github.com/luminyra/till/internal/wechatpay"
)

// The fake's merchant.
const (
	MerchantID       = "1900000001"
	AppID            = "wx0000000000000001"
	JSAPIAppID       = "wx0000000000000002"
	MiniProgramAppID = "wx0000000000000003"
	MobileAppID      = "wx0000000000000004"
	MerchantSerial   = "5157F09EFDC096DE15EBE81A47057A7232F1B8E1"
	APIv3Key         = "0123456789abcdef0123456789ABCDEF"
	PublicKeyID      = "PUB_KEY_ID_0119000000012026121700000000000001"
)

var (
	keysOnce               sync.Once
	merchantKey, wechatKey *rsa.PrivateKey
	platformCert           *x509.Certificate
)

// UseKeys makes the fake use the merchant's key merchant and WeChat Pay's
// key wechat, instead of keys of its own, so that a fake that runs for
// long, cmd/china-fake, keeps them across restarts. It reports false, and
// changes nothing, once the fake's keys are in use.
func UseKeys(merchant, wechat *rsa.PrivateKey) bool {
	used := false
	keysOnce.Do(func() {
		merchantKey, wechatKey, used = merchant, wechat, true
		certify()
	})
	return used
}

func keys() {
	keysOnce.Do(func() {
		var err error
		if merchantKey, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
			panic(err)
		}
		if wechatKey, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
			panic(err)
		}
		certify()
	})
}

// certify makes the platform certificate of WeChat Pay's key.
func certify() {
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(0x5EA1), Subject: pkix.Name{CommonName: "Tenpay.com Root CA"},
		NotBefore: time.Now().Add(-24 * time.Hour), NotAfter: time.Now().Add(365 * 24 * time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &wechatKey.PublicKey, wechatKey)
	if err != nil {
		panic(err)
	}
	if platformCert, err = x509.ParseCertificate(der); err != nil {
		panic(err)
	}
}

// MerchantKey returns the merchant's key, which signs the requests.
func MerchantKey() *rsa.PrivateKey { keys(); return merchantKey }

// MerchantKeyPEM returns the merchant's key in PEM.
func MerchantKeyPEM() string {
	der, _ := x509.MarshalPKCS8PrivateKey(MerchantKey())
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

// PublicKeyPEM returns WeChat Pay's public key in PEM.
func PublicKeyPEM() string {
	der, _ := x509.MarshalPKIXPublicKey(PublicKey())
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
}

// PlatformCertPEM returns WeChat Pay's platform certificate in PEM.
func PlatformCertPEM() string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: PlatformCert().Raw}))
}

// PublicKey returns WeChat Pay's public key.
func PublicKey() *rsa.PublicKey { keys(); return &wechatKey.PublicKey }

// PlatformCert returns WeChat Pay's platform certificate, of the same key.
func PlatformCert() *x509.Certificate { keys(); return platformCert }

// Order is an order of the fake.
type Order struct {
	OutTradeNo, TransactionID, AppID, Kind string
	Amount                                 int64
	State                                  string
	Refunds                                map[string]*Refund
	// Description, NotifyURL, PayerIP and OpenID are what the order named.
	Description, NotifyURL, PayerIP, OpenID string
	// Placed is when the order was placed, and Paid when it was paid.
	Placed, Paid time.Time
}

// Refund is a refund of the fake.
type Refund struct {
	OutRefundNo, RefundID, OutTradeNo string
	Amount                            int64
	Status                            string
	// Made is when it was asked for.
	Made time.Time
}

type failure struct {
	path   string
	status int
	code   string
	times  int
}

// Server is a fake WeChat Pay. Its zero value is not usable; call New.
type Server struct {
	*httptest.Server

	// Now is the clock of the signatures.
	Now func() time.Time
	// Certificate makes the fake sign with the platform certificate's
	// serial number instead of the public key's ID.
	Certificate bool
	// RefundStatus is the status a new refund takes; empty is PROCESSING.
	RefundStatus string
	// H5URL starts the h5_url of H5 orders, followed by the out_trade_no;
	// empty is WeChat Pay's cashier.
	H5URL string

	mu       sync.Mutex
	orders   map[string]*Order
	refunds  map[string]*Refund
	failures []failure
	requests []string
	next     int
	bills
}

// New starts a fake WeChat Pay.
func New() *Server {
	s := Unstarted()
	s.Server = httptest.NewServer(s.Handler())
	return s
}

// Unstarted returns a fake that serves nothing yet: serve its Handler on a
// listener of your own. Its embedded httptest.Server is nil.
func Unstarted() *Server {
	keys()
	return &Server{Now: time.Now, orders: map[string]*Order{}, refunds: map[string]*Refund{}}
}

// Handler returns the fake's API, under /v3.
func (s *Server) Handler() http.Handler { return http.HandlerFunc(s.serve) }

// Orders returns copies of the orders, the latest placed first.
func (s *Server) Orders() []Order {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Order, 0, len(s.orders))
	for _, o := range s.orders {
		out = append(out, *o)
	}
	slices.SortFunc(out, func(a, b Order) int {
		return cmp.Or(b.Placed.Compare(a.Placed), strings.Compare(b.OutTradeNo, a.OutTradeNo))
	})
	return out
}

// Refund returns a copy of a refund.
func (s *Server) Refund(outRefundNo string) (Refund, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.refunds[outRefundNo]
	if !ok {
		return Refund{}, false
	}
	return *r, true
}

// Config returns the configuration of a channel of the fake, with every
// flow on and both of WeChat Pay's keys trusted.
func (s *Server) Config() wechatpay.Config {
	return wechatpay.Config{MerchantID: MerchantID, AppID: AppID, JSAPIAppID: JSAPIAppID,
		MiniProgramAppID: MiniProgramAppID, MobileAppID: MobileAppID, MerchantSerial: MerchantSerial,
		PrivateKey: MerchantKey(), APIv3Key: APIv3Key, PublicKeyID: PublicKeyID, PublicKey: PublicKey(),
		PlatformCerts: []*x509.Certificate{PlatformCert()}, NotifyURL: "https://till.example/wechatpay/notify",
		BaseURL: s.URL, Native: true, H5: true, JSAPI: true, MiniProgram: true, App: true, HTTP: s.Client(), Now: s.Now}
}

// Channel returns a channel of the fake.
func (s *Server) Channel() *wechatpay.Channel {
	ch, err := wechatpay.New(s.Config())
	if err != nil {
		panic(err)
	}
	return ch
}

// Fail makes the next times requests whose path starts with path fail with
// status and code.
func (s *Server) Fail(path string, status int, code string, times int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failures = append(s.failures, failure{path: path, status: status, code: code, times: times})
}

// Requests returns the requests made, as "METHOD path".
func (s *Server) Requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.requests...)
}

// Order returns a copy of an order.
func (s *Server) Order(outTradeNo string) (Order, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, ok := s.orders[outTradeNo]
	if !ok {
		return Order{}, false
	}
	return *o, true
}

// Pay pays an order, as a payer who scanned or opened it.
func (s *Server) Pay(outTradeNo string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	o := s.orders[outTradeNo]
	if o == nil || o.State != "NOTPAY" {
		return fmt.Errorf("wechatpaytest: order %s cannot be paid", outTradeNo)
	}
	s.next++
	o.Paid = s.Now()
	o.State, o.TransactionID = "SUCCESS", fmt.Sprintf("42000020262026%010d", s.next)
	return nil
}

// SetState sets an order's trade_state, such as USERPAYING or PAYERROR.
func (s *Server) SetState(outTradeNo, state string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if o := s.orders[outTradeNo]; o != nil {
		o.State = state
	}
}

// SetRefundStatus sets a refund's status, such as SUCCESS or CLOSED.
func (s *Server) SetRefundStatus(outRefundNo, status string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r := s.refunds[outRefundNo]; r != nil {
		r.Status = status
	}
}

// Sign returns the headers that sign body as WeChat Pay does, at now.
func (s *Server) Sign(body []byte) http.Header {
	stamp := strconv.FormatInt(s.Now().Unix(), 10)
	nonce := rand.Text()
	sig, err := provider.Sign(wechatKey, []byte(stamp+"\n"+nonce+"\n"+string(body)+"\n"))
	if err != nil {
		panic(err)
	}
	serial := PublicKeyID
	if s.Certificate {
		serial = strings.ToUpper(platformCert.SerialNumber.Text(16))
	}
	h := http.Header{}
	h.Set("Wechatpay-Timestamp", stamp)
	h.Set("Wechatpay-Nonce", nonce)
	h.Set("Wechatpay-Signature", sig)
	h.Set("Wechatpay-Serial", serial)
	h.Set("Wechatpay-Signature-Type", wechatpay.SignatureType)
	h.Set("Request-ID", rand.Text())
	return h
}

// Encrypt encrypts a resource with the APIv3 key.
func Encrypt(originalType string, plain []byte) wechatpay.Resource {
	block, err := aes.NewCipher([]byte(APIv3Key))
	if err != nil {
		panic(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		panic(err)
	}
	nonce := rand.Text()[:gcm.NonceSize()]
	ad := originalType
	return wechatpay.Resource{Algorithm: "AEAD_AES_256_GCM", OriginalType: originalType, Nonce: nonce, AssociatedData: ad,
		Ciphertext: base64.StdEncoding.EncodeToString(gcm.Seal(nil, []byte(nonce), plain, []byte(ad)))}
}

// Notification returns the headers and body of WeChat Pay's notification
// of an order, TRANSACTION.SUCCESS once it is paid.
func (s *Server) Notification(outTradeNo string) (http.Header, []byte) {
	s.mu.Lock()
	o := *s.orders[outTradeNo]
	s.next++
	id := fmt.Sprintf("EV-2026%010d", s.next)
	s.mu.Unlock()
	plain, _ := json.Marshal(s.transaction(&o))
	eventType := "TRANSACTION.SUCCESS"
	if o.State != "SUCCESS" {
		eventType = "TRANSACTION." + o.State
	}
	return s.notice(id, eventType, Encrypt("transaction", plain))
}

// RefundNotification returns the headers and body of WeChat Pay's
// notification of a refund.
func (s *Server) RefundNotification(outRefundNo string) (http.Header, []byte) {
	s.mu.Lock()
	r := *s.refunds[outRefundNo]
	s.next++
	id := fmt.Sprintf("EV-2026%010d", s.next)
	s.mu.Unlock()
	plain, _ := json.Marshal(map[string]any{"mchid": MerchantID, "out_trade_no": r.OutTradeNo, "out_refund_no": r.OutRefundNo,
		"refund_id": r.RefundID, "refund_status": r.Status, "amount": map[string]int64{"refund": r.Amount}})
	return s.notice(id, "REFUND."+r.Status, Encrypt("refund", plain))
}

func (s *Server) notice(id, eventType string, resource wechatpay.Resource) (http.Header, []byte) {
	body, _ := json.Marshal(wechatpay.Notice{ID: id, CreateTime: s.Now().Format(time.RFC3339), EventType: eventType,
		ResourceType: "encrypt-resource", Summary: "支付成功", Resource: resource})
	return s.Sign(body), body
}

func (s *Server) transaction(o *Order) map[string]any {
	t := map[string]any{"appid": o.AppID, "mchid": MerchantID, "out_trade_no": o.OutTradeNo, "trade_state": o.State,
		"trade_type": strings.ToUpper(o.Kind), "amount": map[string]any{"total": o.Amount, "currency": "CNY"}}
	if o.TransactionID != "" {
		t["transaction_id"] = o.TransactionID
		t["amount"].(map[string]any)["payer_total"] = o.Amount
	}
	return t
}

var authPattern = regexp.MustCompile(`([a-z_]+)="([^"]*)"`)

// verify checks the merchant's signature of a request.
func verify(r *http.Request, body []byte) bool {
	auth, ok := strings.CutPrefix(r.Header.Get("Authorization"), wechatpay.SignatureType+" ")
	if !ok {
		return false
	}
	p := map[string]string{}
	for _, m := range authPattern.FindAllStringSubmatch(auth, -1) {
		p[m[1]] = m[2]
	}
	message := r.Method + "\n" + r.URL.RequestURI() + "\n" + p["timestamp"] + "\n" + p["nonce_str"] + "\n" + string(body) + "\n"
	return p["mchid"] == MerchantID && p["serial_no"] == MerchantSerial &&
		provider.Verify(&merchantKey.PublicKey, []byte(message), p["signature"])
}

func (s *Server) reply(w http.ResponseWriter, status int, v any) {
	var body []byte
	if v != nil {
		body, _ = json.Marshal(v)
	}
	maps.Copy(w.Header(), s.Sign(body))
	if body != nil {
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func errorBody(code, message string) map[string]string {
	return map[string]string{"code": code, "message": message}
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, r.Method+" "+r.URL.Path)
	for i := range s.failures {
		f := &s.failures[i]
		if f.times > 0 && strings.HasPrefix(r.URL.Path, f.path) {
			f.times--
			s.reply(w, f.status, errorBody(f.code, "fake failure"))
			return
		}
	}
	if !verify(r, body) {
		s.reply(w, http.StatusUnauthorized, errorBody("SIGN_ERROR", "签名错误"))
		return
	}
	path := r.URL.Path
	switch {
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/v3/bill"):
		s.serveBill(w, r)
	case r.Method == http.MethodPost && strings.HasPrefix(path, "/v3/pay/transactions/") && !strings.Contains(path, "out-trade-no"):
		s.place(w, strings.TrimPrefix(path, "/v3/pay/transactions/"), body)
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/v3/pay/transactions/out-trade-no/"):
		if r.URL.Query().Get("mchid") != MerchantID {
			s.reply(w, http.StatusBadRequest, errorBody("PARAM_ERROR", "mchid"))
			return
		}
		o := s.orders[strings.TrimPrefix(path, "/v3/pay/transactions/out-trade-no/")]
		if o == nil {
			s.reply(w, http.StatusNotFound, errorBody("ORDER_NOT_EXIST", "订单不存在"))
			return
		}
		s.reply(w, http.StatusOK, s.transaction(o))
	case r.Method == http.MethodPost && strings.HasSuffix(path, "/close"):
		o := s.orders[strings.TrimSuffix(strings.TrimPrefix(path, "/v3/pay/transactions/out-trade-no/"), "/close")]
		switch {
		case o == nil:
			s.reply(w, http.StatusNotFound, errorBody("ORDER_NOT_EXIST", "订单不存在"))
		case o.State == "SUCCESS":
			s.reply(w, http.StatusBadRequest, errorBody("ORDERPAID", "订单已支付"))
		default:
			o.State = "CLOSED"
			s.reply(w, http.StatusNoContent, nil)
		}
	case r.Method == http.MethodPost && path == "/v3/refund/domestic/refunds":
		s.refund(w, body)
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/v3/refund/domestic/refunds/"):
		rf := s.refunds[strings.TrimPrefix(path, "/v3/refund/domestic/refunds/")]
		if rf == nil {
			s.reply(w, http.StatusNotFound, errorBody("RESOURCE_NOT_EXISTS", "退款单不存在"))
			return
		}
		s.reply(w, http.StatusOK, refundBody(rf))
	default:
		s.reply(w, http.StatusNotFound, errorBody("NOT_FOUND", path))
	}
}

func (s *Server) place(w http.ResponseWriter, kind string, body []byte) {
	var req struct {
		AppID       string `json:"appid"`
		MchID       string `json:"mchid"`
		OutTradeNo  string `json:"out_trade_no"`
		Description string `json:"description"`
		NotifyURL   string `json:"notify_url"`
		TimeExpire  string `json:"time_expire"`
		Amount      struct {
			Total    int64  `json:"total"`
			Currency string `json:"currency"`
		} `json:"amount"`
		Payer *struct {
			OpenID string `json:"openid"`
		} `json:"payer"`
		SceneInfo *struct {
			IP string `json:"payer_client_ip"`
		} `json:"scene_info"`
	}
	switch {
	case json.Unmarshal(body, &req) != nil, req.MchID != MerchantID, req.OutTradeNo == "", req.Amount.Total <= 0,
		req.Amount.Currency != "CNY", req.NotifyURL == "", req.Description == "":
		s.reply(w, http.StatusBadRequest, errorBody("PARAM_ERROR", "参数错误"))
		return
	case kind == "jsapi" && req.AppID != JSAPIAppID && req.AppID != MiniProgramAppID,
		kind == "jsapi" && (req.Payer == nil || req.Payer.OpenID == ""),
		kind == "app" && req.AppID != MobileAppID,
		kind != "jsapi" && kind != "app" && req.AppID != AppID:
		s.reply(w, http.StatusBadRequest, errorBody("APPID_MCHID_NOT_MATCH", "appid和mch_id不匹配"))
		return
	case kind == "h5" && (req.SceneInfo == nil || req.SceneInfo.IP == ""):
		s.reply(w, http.StatusBadRequest, errorBody("PARAM_ERROR", "缺少scene_info"))
		return
	}
	if req.TimeExpire != "" {
		if _, err := time.Parse(time.RFC3339, req.TimeExpire); err != nil {
			s.reply(w, http.StatusBadRequest, errorBody("PARAM_ERROR", "time_expire"))
			return
		}
	}
	o := s.orders[req.OutTradeNo]
	switch {
	case o == nil:
		o = &Order{OutTradeNo: req.OutTradeNo, AppID: req.AppID, Kind: kind, Amount: req.Amount.Total, State: "NOTPAY",
			Description: req.Description, NotifyURL: req.NotifyURL, Placed: s.Now()}
		if req.SceneInfo != nil {
			o.PayerIP = req.SceneInfo.IP
		}
		if req.Payer != nil {
			o.OpenID = req.Payer.OpenID
		}
		s.orders[req.OutTradeNo] = o
	case o.Amount != req.Amount.Total || o.Kind != kind || o.AppID != req.AppID:
		s.reply(w, http.StatusBadRequest, errorBody("INVALID_REQUEST", "201 商户订单号重复"))
		return
	case o.State == "SUCCESS":
		s.reply(w, http.StatusBadRequest, errorBody("ORDERPAID", "该订单已支付"))
		return
	case o.State == "CLOSED":
		s.reply(w, http.StatusBadRequest, errorBody("ORDER_CLOSED", "订单已关闭"))
		return
	}
	switch kind {
	case "native":
		s.reply(w, http.StatusOK, map[string]string{"code_url": "weixin://wxpay/bizpayurl?pr=" + o.OutTradeNo})
	case "h5":
		h5 := "https://wx.tenpay.com/cgi-bin/mmpayweb-bin/checkmweb?prepay_id=wx" + o.OutTradeNo
		if s.H5URL != "" {
			h5 = s.H5URL + url.PathEscape(o.OutTradeNo)
		}
		s.reply(w, http.StatusOK, map[string]string{"h5_url": h5})
	default:
		s.reply(w, http.StatusOK, map[string]string{"prepay_id": "wx" + o.OutTradeNo})
	}
}

func refundBody(r *Refund) map[string]any {
	return map[string]any{"refund_id": r.RefundID, "out_refund_no": r.OutRefundNo, "out_trade_no": r.OutTradeNo,
		"status": r.Status, "channel": "ORIGINAL", "amount": map[string]any{"refund": r.Amount, "currency": "CNY"}}
}

func (s *Server) refund(w http.ResponseWriter, body []byte) {
	var req struct {
		OutTradeNo  string           `json:"out_trade_no"`
		OutRefundNo string           `json:"out_refund_no"`
		Amount      wechatpay.Amount `json:"amount"`
	}
	if json.Unmarshal(body, &req) != nil || req.OutRefundNo == "" || req.Amount.Currency != "CNY" || req.Amount.Refund <= 0 {
		s.reply(w, http.StatusBadRequest, errorBody("PARAM_ERROR", "参数错误"))
		return
	}
	o := s.orders[req.OutTradeNo]
	if o == nil {
		s.reply(w, http.StatusNotFound, errorBody("RESOURCE_NOT_EXISTS", "订单不存在"))
		return
	}
	if o.State != "SUCCESS" && o.State != "REFUND" || req.Amount.Total != o.Amount {
		s.reply(w, http.StatusBadRequest, errorBody("INVALID_REQUEST", "订单状态不正确"))
		return
	}
	if r := s.refunds[req.OutRefundNo]; r != nil {
		if r.Amount != req.Amount.Refund {
			s.reply(w, http.StatusBadRequest, errorBody("INVALID_REQUEST", "退款单号重复"))
			return
		}
		s.reply(w, http.StatusOK, refundBody(r))
		return
	}
	var refunded int64
	for _, r := range s.refunds {
		if r.OutTradeNo == o.OutTradeNo && r.Status != "CLOSED" {
			refunded += r.Amount
		}
	}
	if refunded+req.Amount.Refund > o.Amount {
		s.reply(w, http.StatusForbidden, errorBody("NOT_ENOUGH", "可退款余额不足"))
		return
	}
	s.next++
	r := &Refund{OutRefundNo: req.OutRefundNo, RefundID: fmt.Sprintf("5030000%010d", s.next), OutTradeNo: o.OutTradeNo,
		Amount: req.Amount.Refund, Status: s.RefundStatus, Made: s.Now()}
	if r.Status == "" {
		r.Status = "PROCESSING"
	}
	s.refunds[r.OutRefundNo] = r
	o.State = "REFUND"
	s.reply(w, http.StatusOK, refundBody(r))
}
