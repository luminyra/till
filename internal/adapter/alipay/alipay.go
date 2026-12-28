// Package alipay is till's client of Alipay's open platform: the cashier
// for computers (alipay.trade.page.pay) and for phones' browsers
// (alipay.trade.wap.pay), the signed orders of app payments
// (alipay.trade.app.pay), trade query and close, refunds and their query,
// and the verification of Alipay's asynchronous notifications. Requests are
// signed with RSA2, SHA256withRSA, and Alipay's answers and notifications
// verified with Alipay's public key, given as a key or, in certificate
// mode, as Alipay's certificate. It is written on the standard library.
package alipay

import (
	"cmp"
	"context"
	"crypto/md5"
	"crypto/rsa"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/luminyra/till/internal/adapter/provider"
	"github.com/luminyra/till/internal/domain"
)

// Gateway is Alipay's gateway.
const Gateway = "https://openapi.alipay.com/gateway.do"

// TimeLayout is the layout of Alipay's times, in China's time.
const TimeLayout = "2006-01-02 15:04:05"

// China is the time zone of Alipay's times.
var China = provider.China

// maxBody bounds an answer of Alipay's.
const maxBody = 1 << 20

// Config configures a Channel.
type Config struct {
	// AppID is the application's ID on Alipay's open platform.
	AppID string
	// SellerID, when set, is the merchant's PID, 2088...: answers and
	// notifications of another seller are refused.
	SellerID string
	// PrivateKey is the application's key, which signs the requests.
	PrivateKey *rsa.PrivateKey
	// PublicKey is Alipay's, which signs its answers and notifications: the
	// key of public-key mode, or that of Alipay's certificate.
	PublicKey *rsa.PublicKey
	// AppCertSN and RootCertSN, in certificate mode, are the serial numbers
	// of the application's certificate and of Alipay's root certificates,
	// sent with every request; CertSN and RootCertSN compute them.
	AppCertSN, RootCertSN string
	// Gateway is Alipay's gateway; empty means Gateway.
	Gateway string
	// NotifyURL is where Alipay posts its notifications.
	NotifyURL string
	// ReturnURL is where the customer goes back once paid, unless the
	// payment names its own success_url.
	ReturnURL string
	// Page and Wap turn the cashiers for computers and for phones on, and
	// App the payments in mobile apps.
	Page, Wap, App bool
	// HTTP sends the requests; nil uses a client with a 30 second timeout.
	HTTP *http.Client
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

// Channel is Alipay. It is safe for concurrent use.
type Channel struct {
	cfg  Config
	http *http.Client
}

var _ provider.Channel = (*Channel)(nil)

// New returns a channel.
func New(cfg Config) (*Channel, error) {
	switch {
	case cfg.AppID == "":
		return nil, errors.New("alipay: app ID is required")
	case cfg.PrivateKey == nil || cfg.PublicKey == nil:
		return nil, errors.New("alipay: the application's private key and Alipay's public key are required")
	case cfg.AppCertSN == "" != (cfg.RootCertSN == ""):
		return nil, errors.New("alipay: certificate mode needs both the application's and the root certificate's serial numbers")
	case cfg.NotifyURL == "":
		return nil, errors.New("alipay: notify URL is required")
	}
	cfg.Gateway = cmp.Or(cfg.Gateway, Gateway)
	if u, err := url.Parse(cfg.Gateway); err != nil || u.Host == "" {
		return nil, errors.New("alipay: invalid gateway")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	hc := cfg.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	return &Channel{cfg: cfg, http: hc}, nil
}

// CertSN returns the serial number Alipay knows a certificate by: the MD5
// of its issuer's distinguished name followed by its serial number.
func CertSN(cert *x509.Certificate) string {
	sum := md5.Sum([]byte(cert.Issuer.String() + cert.SerialNumber.String()))
	return hex.EncodeToString(sum[:])
}

// RootCertSN returns the alipay_root_cert_sn of Alipay's root certificates:
// the serial numbers of those signed with RSA, joined by _.
func RootCertSN(certs []*x509.Certificate) string {
	var sns []string
	for _, c := range certs {
		switch c.SignatureAlgorithm {
		case x509.SHA1WithRSA, x509.SHA256WithRSA, x509.SHA384WithRSA, x509.SHA512WithRSA:
			sns = append(sns, CertSN(c))
		}
	}
	return strings.Join(sns, "_")
}

// Provider returns domain.Alipay.
func (c *Channel) Provider() domain.Provider { return domain.Alipay }

// Supports reports whether the channel's configuration turns f on.
func (c *Channel) Supports(f domain.Flow) bool {
	switch f {
	case domain.AlipayPage:
		return c.cfg.Page
	case domain.AlipayWap:
		return c.cfg.Wap
	case domain.AlipayApp:
		return c.cfg.App
	}
	return false
}

// Create returns the signed URL of Alipay's cashier, or the signed order
// that an app hands to Alipay's SDK. Alipay makes the trade when the
// customer opens either, so Create calls nothing.
func (c *Channel) Create(_ context.Context, o provider.Order) (domain.Checkout, error) {
	if !c.Supports(o.Flow) {
		return domain.Checkout{}, &provider.Error{Provider: domain.Alipay, Code: "FLOW_DISABLED", Message: string(o.Flow) + " is not turned on"}
	}
	if o.Currency != domain.CNY || o.Amount <= 0 {
		return domain.Checkout{}, &provider.Error{Provider: domain.Alipay, Code: "INVALID_AMOUNT", Message: "Alipay takes positive amounts of CNY"}
	}
	method, product, subject := "alipay.trade.page.pay", "FAST_INSTANT_TRADE_PAY", cmp.Or(o.Description, "Payment")
	switch o.Flow {
	case domain.AlipayWap:
		method, product = "alipay.trade.wap.pay", "QUICK_WAP_WAY"
	case domain.AlipayApp:
		method, product = "alipay.trade.app.pay", "QUICK_MSECURITY_PAY"
		// Alipay takes no /, = or & in the subject of an app's order.
		subject = strings.NewReplacer("/", " ", "=", " ", "&", " ").Replace(subject)
	}
	returnURL := cmp.Or(o.ReturnURL, c.cfg.ReturnURL)
	biz := map[string]string{
		"out_trade_no": o.ID, "product_code": product, "subject": truncate(subject, 256),
		"total_amount": provider.Yuan(o.Amount),
	}
	if !o.ExpiresAt.IsZero() {
		biz["time_expire"] = o.ExpiresAt.In(China).Format(TimeLayout)
	}
	if o.Flow == domain.AlipayWap {
		if quit := cmp.Or(o.CancelURL, returnURL); quit != "" {
			biz["quit_url"] = quit
		}
	}
	params, err := c.params(method, biz)
	if err != nil {
		return domain.Checkout{}, err
	}
	params.Set("notify_url", c.cfg.NotifyURL)
	if returnURL != "" && o.Flow != domain.AlipayApp {
		params.Set("return_url", returnURL)
	}
	if err := c.sign(params); err != nil {
		return domain.Checkout{}, err
	}
	if o.Flow == domain.AlipayApp {
		return domain.Checkout{OrderString: params.Encode()}, nil
	}
	return domain.Checkout{RedirectURL: c.cfg.Gateway + "?" + params.Encode()}, nil
}

func truncate(s string, runes int) string {
	if utf8.RuneCountInString(s) <= runes {
		return s
	}
	return string([]rune(s)[:runes])
}

// params returns the common parameters of a request.
func (c *Channel) params(method string, biz any) (url.Values, error) {
	raw, err := json.Marshal(biz)
	if err != nil {
		return nil, err
	}
	v := url.Values{
		"app_id": {c.cfg.AppID}, "method": {method}, "format": {"JSON"}, "charset": {"utf-8"},
		"sign_type": {"RSA2"}, "version": {"1.0"}, "biz_content": {string(raw)},
		"timestamp": {c.cfg.Now().In(China).Format(TimeLayout)},
	}
	if c.cfg.AppCertSN != "" {
		v.Set("app_cert_sn", c.cfg.AppCertSN)
		v.Set("alipay_root_cert_sn", c.cfg.RootCertSN)
	}
	return v, nil
}

// SignContent returns what is signed of parameters: those not empty,
// sorted by name, as name=value joined by &, without sign and, for a
// notification, without sign_type.
func SignContent(v url.Values, notification bool) []byte {
	keys := make([]string, 0, len(v))
	for k := range v {
		if k == "sign" || notification && k == "sign_type" || v.Get(k) == "" {
			continue
		}
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var b strings.Builder
	for i, k := range keys {
		if i > 0 {
			b.WriteByte('&')
		}
		b.WriteString(k + "=" + v.Get(k))
	}
	return []byte(b.String())
}

func (c *Channel) sign(v url.Values) error {
	sig, err := provider.Sign(c.cfg.PrivateKey, SignContent(v, false))
	if err != nil {
		return fmt.Errorf("alipay: sign: %w", err)
	}
	v.Set("sign", sig)
	return nil
}

// answer is the body of an answer of Alipay's, of any of the methods till
// calls.
type answer struct {
	Code    string `json:"code"`
	Msg     string `json:"msg"`
	SubCode string `json:"sub_code"`
	SubMsg  string `json:"sub_msg"`

	OutTradeNo    string `json:"out_trade_no"`
	TradeNo       string `json:"trade_no"`
	TradeStatus   string `json:"trade_status"`
	TotalAmount   string `json:"total_amount"`
	SellerID      string `json:"seller_id"`
	Currency      string `json:"currency"`
	TransCurrency string `json:"trans_currency"`

	FundChange   string `json:"fund_change"`
	OutRequestNo string `json:"out_request_no"`
	RefundAmount string `json:"refund_amount"`
	RefundStatus string `json:"refund_status"`

	BillDownloadURL string `json:"bill_download_url"`
	BillFileCode    string `json:"bill_file_code"`
}

func (c *Channel) temporary(code, message string) error {
	return &provider.Error{Provider: domain.Alipay, Code: code, Message: message, Temporary: true}
}

// call calls a method and returns Alipay's verified answer. An answer that
// is not a success is an error, but for the sub-codes in accept, which
// come back with the answer.
func (c *Channel) call(ctx context.Context, method string, biz any, accept ...string) (answer, error) {
	var a answer
	params, err := c.params(method, biz)
	if err != nil {
		return a, err
	}
	if err := c.sign(params); err != nil {
		return a, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.Gateway+"?charset=utf-8", strings.NewReader(params.Encode()))
	if err != nil {
		return a, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded;charset=utf-8")
	resp, err := c.http.Do(req)
	if err != nil {
		return a, fmt.Errorf("alipay: %s: %w", method, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil || len(body) > maxBody {
		return a, c.temporary("UNREADABLE", "the answer could not be read")
	}
	if resp.StatusCode != http.StatusOK {
		return a, &provider.Error{Provider: domain.Alipay, Status: resp.StatusCode, Code: "HTTP", Temporary: true}
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(body, &envelope); err != nil {
		return a, c.temporary("INVALID_ANSWER", "the answer is not JSON")
	}
	node := strings.ReplaceAll(method, ".", "_") + "_response"
	raw, ok := envelope[node]
	if !ok {
		raw = envelope["error_response"]
	}
	var sig string
	_ = json.Unmarshal(envelope["sign"], &sig)
	if len(raw) == 0 || sig == "" || !provider.Verify(c.cfg.PublicKey, raw, sig) {
		// An answer Alipay did not sign is not trusted, not even its error.
		return a, fmt.Errorf("%w: %w", ErrUnsigned, c.temporary("UNSIGNED_ANSWER", "the answer's signature is missing or wrong"))
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return a, c.temporary("INVALID_ANSWER", "the answer cannot be read")
	}
	switch {
	case a.Code == "10000", slices.Contains(accept, a.SubCode):
		return a, nil
	case slices.Contains(keyCodes, a.SubCode):
		// Alipay does not take the application, or what it signed: this says
		// nothing of the trade.
		return a, &provider.Error{Provider: domain.Alipay, Code: a.SubCode, Message: cmp.Or(a.SubMsg, a.Msg), KeyRefused: true}
	case a.Code == "40004" && a.SubCode != "ACQ.SYSTEM_ERROR":
		// A business error: Alipay refused.
		return a, &provider.Error{Provider: domain.Alipay, Code: cmp.Or(a.SubCode, a.Code), Message: cmp.Or(a.SubMsg, a.Msg)}
	}
	return a, c.temporary(cmp.Or(a.SubCode, a.Code), cmp.Or(a.SubMsg, a.Msg))
}

// ErrUnsigned is an answer that is not signed with Alipay's key, as till has it.
var ErrUnsigned = errors.New("alipay: untrusted answer")

// keyCodes are the sub-codes with which the gateway refuses the application's key
// or the application: https://opendocs.alipay.com/common/02km9f
var keyCodes = []string{"isv.invalid-signature", "isv.missing-signature", "isv.invalid-app-id", "isv.missing-app-id",
	"isv.invalid-signature-type", "isv.missing-signature-key"}

func cny(values ...string) bool {
	for _, v := range values {
		if v != "" && v != domain.CNY {
			return false
		}
	}
	return true
}

// TradeStatus maps Alipay's trade_status.
func TradeStatus(s string) provider.TradeStatus {
	switch s {
	case "TRADE_SUCCESS", "TRADE_FINISHED":
		return provider.TradePaid
	case "TRADE_CLOSED":
		return provider.TradeClosed
	}
	return provider.TradeUnpaid
}

// Query reads a trade with alipay.trade.query.
func (c *Channel) Query(ctx context.Context, orderID string) (provider.Trade, error) {
	a, err := c.call(ctx, "alipay.trade.query", map[string]string{"out_trade_no": orderID}, "ACQ.TRADE_NOT_EXIST")
	if err != nil {
		return provider.Trade{}, err
	}
	if a.SubCode == "ACQ.TRADE_NOT_EXIST" {
		return provider.Trade{OrderID: orderID, Status: provider.TradeNotFound, Currency: domain.CNY}, nil
	}
	if a.OutTradeNo != orderID || c.cfg.SellerID != "" && a.SellerID != "" && a.SellerID != c.cfg.SellerID || !cny(a.Currency, a.TransCurrency) {
		return provider.Trade{}, c.temporary("MISMATCH", "the trade is of another order, seller or currency")
	}
	amount, err := provider.Fen(a.TotalAmount)
	if err != nil {
		return provider.Trade{}, c.temporary("INVALID_ANSWER", err.Error())
	}
	return provider.Trade{OrderID: orderID, ID: a.TradeNo, Status: TradeStatus(a.TradeStatus), Amount: amount,
		Currency: domain.CNY, State: a.TradeStatus}, nil
}

// Close closes a trade with alipay.trade.close.
func (c *Channel) Close(ctx context.Context, orderID string) error {
	_, err := c.call(ctx, "alipay.trade.close", map[string]string{"out_trade_no": orderID},
		"ACQ.TRADE_NOT_EXIST", "ACQ.TRADE_STATUS_ERROR")
	return err
}

// Refund asks for a refund with alipay.trade.refund, whose out_request_no is
// the refund's ID. Alipay refunds at once, or says it did not move money
// yet; QueryRefund tells.
func (c *Channel) Refund(ctx context.Context, r provider.RefundOrder) (provider.Refund, error) {
	biz := map[string]string{"out_trade_no": r.OrderID, "refund_amount": provider.Yuan(r.Amount), "out_request_no": r.ID}
	if r.Reason != "" {
		biz["refund_reason"] = truncate(r.Reason, 256)
	}
	a, err := c.call(ctx, "alipay.trade.refund", biz)
	if err != nil {
		return provider.Refund{}, err
	}
	out := provider.Refund{ID: r.ID, ProviderID: a.TradeNo, Status: provider.RefundPending}
	if a.FundChange == "Y" {
		out.Status, out.Amount = provider.RefundSucceeded, r.Amount
	}
	return out, nil
}

// QueryRefund reads a refund with alipay.trade.fastpay.refund.query. As
// Alipay says, only REFUND_SUCCESS is a refund that succeeded; without that
// status it was not received, or failed, and may be asked for again under
// the same ID: https://opendocs.alipay.com/open/028sma.md
func (c *Channel) QueryRefund(ctx context.Context, r provider.RefundOrder) (provider.Refund, error) {
	a, err := c.call(ctx, "alipay.trade.fastpay.refund.query", map[string]string{"out_trade_no": r.OrderID, "out_request_no": r.ID},
		"ACQ.TRADE_NOT_EXIST")
	if err != nil {
		return provider.Refund{}, err
	}
	out := provider.Refund{ID: r.ID, ProviderID: a.TradeNo, Status: provider.RefundNotFound}
	if a.OutRequestNo == r.ID && a.RefundStatus == "REFUND_SUCCESS" {
		out.Status, out.OrderID = provider.RefundSucceeded, r.OrderID
		if amount, err := provider.Fen(a.RefundAmount); err == nil {
			out.Amount = amount
		}
	}
	return out, nil
}

// ParseNotification verifies an asynchronous notification, a form signed
// with RSA2 by Alipay, of the channel's application and seller.
func (c *Channel) ParseNotification(_ http.Header, body []byte) (provider.Notification, error) {
	v, err := url.ParseQuery(string(body))
	if err != nil || v.Get("sign_type") != "RSA2" {
		return provider.Notification{}, provider.ErrInvalidNotification
	}
	for _, values := range v {
		if len(values) != 1 {
			return provider.Notification{}, provider.ErrInvalidNotification
		}
	}
	if !provider.Verify(c.cfg.PublicKey, SignContent(v, true), v.Get("sign")) {
		return provider.Notification{}, fmt.Errorf("%w: signature", provider.ErrInvalidNotification)
	}
	if v.Get("app_id") != c.cfg.AppID && v.Get("auth_app_id") != c.cfg.AppID ||
		c.cfg.SellerID != "" && v.Get("seller_id") != c.cfg.SellerID || v.Get("out_trade_no") == "" {
		return provider.Notification{}, fmt.Errorf("%w: of another application or seller", provider.ErrInvalidNotification)
	}
	return provider.Notification{ID: v.Get("notify_id"), Type: cmp.Or(v.Get("trade_status"), v.Get("notify_type")),
		OrderID: v.Get("out_trade_no"), RefundID: v.Get("out_biz_no")}, nil
}

// Acknowledge answers success, which stops Alipay's retries, or fail.
func (c *Channel) Acknowledge(w http.ResponseWriter, err error) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if err == nil {
		_, _ = io.WriteString(w, "success")
		return
	}
	status := http.StatusInternalServerError
	if errors.Is(err, provider.ErrInvalidNotification) {
		status = http.StatusBadRequest
	}
	w.WriteHeader(status)
	_, _ = io.WriteString(w, "fail")
}
