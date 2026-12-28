// Package wechatpay is till's client of WeChat Pay's API v3: Native (QR
// code), H5, JSAPI, Mini Program and app orders, their query and close, refunds and their
// query, and the verification and decryption of WeChat Pay's
// notifications. Requests are signed with the merchant's key
// (WECHATPAY2-SHA256-RSA2048); answers and notifications are verified with
// WeChat Pay's platform certificates or its public key, and the resources
// of notifications decrypted with the APIv3 key, AEAD_AES_256_GCM. It is
// written on the standard library.
package wechatpay

import (
	"bytes"
	"cmp"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/luminyra/till/internal/adapter/provider"
	"github.com/luminyra/till/internal/domain"
)

// BaseURL is WeChat Pay's API.
const BaseURL = "https://api.mch.weixin.qq.com"

// SignatureType is the scheme of WeChat Pay's signatures.
const SignatureType = "WECHATPAY2-SHA256-RSA2048"

// PublicKeyPrefix starts the ID of a WeChat Pay public key.
const PublicKeyPrefix = "PUB_KEY_ID_"

// China is the time zone of the times till sends.
var China = provider.China

// MaxSkew bounds the age of a signed answer or notification.
const MaxSkew = 5 * time.Minute

const maxBody = 1 << 20

// Config configures a Channel.
type Config struct {
	// MerchantID is the merchant's mchid.
	MerchantID string
	// AppID is the appid that Native and H5 orders are made for; JSAPIAppID
	// that of JSAPI's official account, AppID when empty.
	AppID, JSAPIAppID string
	// MiniProgramAppID is the Mini Program's appid, and MobileAppID the
	// mobile app's on WeChat's open platform; each flow needs its own.
	MiniProgramAppID, MobileAppID string
	// MerchantSerial is the serial number of the merchant's API
	// certificate, whose key PrivateKey is.
	MerchantSerial string
	PrivateKey     *rsa.PrivateKey
	// APIv3Key is the 32-byte key that encrypts the notifications'
	// resources.
	APIv3Key string
	// PlatformCerts are WeChat Pay's platform certificates, which verify
	// answers and notifications signed with their serial numbers.
	PlatformCerts []*x509.Certificate
	// PublicKeyID and PublicKey are WeChat Pay's public key, PUB_KEY_ID_,
	// which verifies what is signed with its ID. At least one of these or
	// PlatformCerts is required.
	PublicKeyID string
	PublicKey   *rsa.PublicKey
	// NotifyURL is where WeChat Pay posts its notifications.
	NotifyURL string
	// BaseURL is WeChat Pay's API; empty means BaseURL.
	BaseURL string
	// Native, H5, JSAPI, MiniProgram and App turn the flows on.
	Native, H5, JSAPI, MiniProgram, App bool
	// HTTP sends the requests; nil uses a client with a 30 second timeout.
	HTTP *http.Client
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// Nonce returns the random string of a payer's parameters; nil means
	// crypto/rand.Text.
	Nonce func() string
}

// nonce returns a random string of at most 32 characters.
func (c Config) nonce() string {
	if c.Nonce != nil {
		return c.Nonce()
	}
	return rand.Text()
}

type verifier struct {
	key                 *rsa.PublicKey
	notBefore, notAfter time.Time
}

// Channel is WeChat Pay. It is safe for concurrent use.
type Channel struct {
	cfg  Config
	http *http.Client
	keys map[string]verifier
	gcm  cipher.AEAD
}

var _ provider.Channel = (*Channel)(nil)

// New returns a channel.
func New(cfg Config) (*Channel, error) {
	switch {
	case cfg.MerchantID == "" || cfg.AppID == "":
		return nil, errors.New("wechatpay: merchant ID and app ID are required")
	case cfg.MerchantSerial == "" || cfg.PrivateKey == nil:
		return nil, errors.New("wechatpay: the merchant's certificate serial number and private key are required")
	case len(cfg.APIv3Key) != 32:
		return nil, errors.New("wechatpay: the APIv3 key must be 32 bytes")
	case cfg.NotifyURL == "":
		return nil, errors.New("wechatpay: notify URL is required")
	case cfg.MiniProgram && cfg.MiniProgramAppID == "" || cfg.App && cfg.MobileAppID == "":
		return nil, errors.New("wechatpay: the Mini Program and app flows need their app IDs")
	case cfg.PublicKeyID != "" && (!strings.HasPrefix(cfg.PublicKeyID, PublicKeyPrefix) || cfg.PublicKey == nil):
		return nil, errors.New("wechatpay: a public key needs its ID, PUB_KEY_ID_")
	}
	keys := map[string]verifier{}
	for _, cert := range cfg.PlatformCerts {
		key, ok := cert.PublicKey.(*rsa.PublicKey)
		if !ok {
			return nil, errors.New("wechatpay: a platform certificate is not RSA")
		}
		keys[strings.ToUpper(cert.SerialNumber.Text(16))] = verifier{key: key, notBefore: cert.NotBefore, notAfter: cert.NotAfter}
	}
	if cfg.PublicKeyID != "" {
		keys[cfg.PublicKeyID] = verifier{key: cfg.PublicKey}
	}
	if len(keys) == 0 {
		return nil, errors.New("wechatpay: a platform certificate or WeChat Pay's public key is required")
	}
	block, err := aes.NewCipher([]byte(cfg.APIv3Key))
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	cfg.APIv3Key = ""
	cfg.BaseURL = strings.TrimSuffix(cmp.Or(cfg.BaseURL, BaseURL), "/")
	cfg.JSAPIAppID = cmp.Or(cfg.JSAPIAppID, cfg.AppID)
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	hc := cfg.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	return &Channel{cfg: cfg, http: hc, keys: keys, gcm: gcm}, nil
}

// Provider returns domain.WeChatPay.
func (c *Channel) Provider() domain.Provider { return domain.WeChatPay }

// Supports reports whether the channel's configuration turns f on.
func (c *Channel) Supports(f domain.Flow) bool {
	switch f {
	case domain.WeChatNative:
		return c.cfg.Native
	case domain.WeChatH5:
		return c.cfg.H5
	case domain.WeChatJSAPI:
		return c.cfg.JSAPI
	case domain.WeChatMiniProgram:
		return c.cfg.MiniProgram
	case domain.WeChatApp:
		return c.cfg.App
	}
	return false
}

// Amount is an amount of WeChat Pay's.
type Amount struct {
	Total    int64  `json:"total,omitempty"`
	Refund   int64  `json:"refund,omitempty"`
	Currency string `json:"currency,omitempty"`
}

// Create places an order; a Mini Program's is a JSAPI order of its appid. WeChat Pay answers an order
// placed again, with the same out_trade_no and parameters, with the same
// trade.
func (c *Channel) Create(ctx context.Context, o provider.Order) (domain.Checkout, error) {
	if !c.Supports(o.Flow) {
		return domain.Checkout{}, &provider.Error{Provider: domain.WeChatPay, Code: "FLOW_DISABLED", Message: string(o.Flow) + " is not turned on"}
	}
	if o.Currency != domain.CNY || o.Amount <= 0 {
		return domain.Checkout{}, &provider.Error{Provider: domain.WeChatPay, Code: "INVALID_AMOUNT", Message: "WeChat Pay takes positive amounts of CNY"}
	}
	app := c.cfg.AppID
	switch o.Flow {
	case domain.WeChatJSAPI:
		app = c.cfg.JSAPIAppID
	case domain.WeChatMiniProgram:
		app = c.cfg.MiniProgramAppID
	case domain.WeChatApp:
		app = c.cfg.MobileAppID
	}
	order := map[string]any{
		"appid": app, "mchid": c.cfg.MerchantID, "description": truncateBytes(cmp.Or(o.Description, "Payment"), 127),
		"out_trade_no": o.ID, "notify_url": c.cfg.NotifyURL, "amount": Amount{Total: o.Amount, Currency: domain.CNY},
	}
	if !o.ExpiresAt.IsZero() {
		order["time_expire"] = o.ExpiresAt.In(China).Format(time.RFC3339)
	}
	var path string
	switch o.Flow {
	case domain.WeChatNative:
		path = "/v3/pay/transactions/native"
	case domain.WeChatH5:
		ip, err := netip.ParseAddr(o.ClientIP)
		if err != nil {
			return domain.Checkout{}, &provider.Error{Provider: domain.WeChatPay, Code: "PARAM_ERROR", Message: "H5 needs the payer's IP address"}
		}
		order["scene_info"] = map[string]any{"payer_client_ip": ip.Unmap().String(), "h5_info": map[string]string{"type": "Wap"}}
		path = "/v3/pay/transactions/h5"
	case domain.WeChatApp:
		path = "/v3/pay/transactions/app"
	case domain.WeChatJSAPI, domain.WeChatMiniProgram:
		if o.OpenID == "" {
			return domain.Checkout{}, &provider.Error{Provider: domain.WeChatPay, Code: "PARAM_ERROR", Message: "JSAPI and the Mini Program need the payer's openid"}
		}
		order["payer"] = map[string]string{"openid": o.OpenID}
		path = "/v3/pay/transactions/jsapi"
	}
	status, body, err := c.call(ctx, http.MethodPost, path, order)
	if err != nil {
		return domain.Checkout{}, err
	}
	if status != http.StatusOK {
		return domain.Checkout{}, c.failure(status, body)
	}
	var prepay struct {
		CodeURL  string `json:"code_url"`
		H5URL    string `json:"h5_url"`
		PrepayID string `json:"prepay_id"`
	}
	if err := json.Unmarshal(body, &prepay); err != nil {
		return domain.Checkout{}, c.untrusted("the order's answer cannot be read")
	}
	switch {
	case o.Flow == domain.WeChatNative && prepay.CodeURL != "":
		return domain.Checkout{CodeURL: prepay.CodeURL}, nil
	case o.Flow == domain.WeChatH5 && prepay.H5URL != "":
		return domain.Checkout{RedirectURL: prepay.H5URL}, nil
	case o.Flow == domain.WeChatApp && prepay.PrepayID != "":
		params, err := c.AppParams(app, prepay.PrepayID)
		if err != nil {
			return domain.Checkout{}, err
		}
		return domain.Checkout{WeChatApp: &params}, nil
	case (o.Flow == domain.WeChatJSAPI || o.Flow == domain.WeChatMiniProgram) && prepay.PrepayID != "":
		params, err := c.JSAPIParams(app, prepay.PrepayID)
		if err != nil {
			return domain.Checkout{}, err
		}
		return domain.Checkout{JSAPI: &params}, nil
	}
	return domain.Checkout{}, c.untrusted("the order's answer has nothing to pay with")
}

// JSAPIParams signs the parameters of the payment of a prepay_id by JSAPI or
// by a Mini Program's wx.requestPayment, which are signed alike.
func (c *Channel) JSAPIParams(appID, prepayID string) (domain.JSAPIParams, error) {
	p := domain.JSAPIParams{AppID: appID, TimeStamp: strconv.FormatInt(c.cfg.Now().Unix(), 10), NonceStr: c.cfg.nonce(),
		Package: "prepay_id=" + prepayID, SignType: "RSA"}
	sig, err := provider.Sign(c.cfg.PrivateKey, []byte(p.AppID+"\n"+p.TimeStamp+"\n"+p.NonceStr+"\n"+p.Package+"\n"))
	p.PaySign = sig
	return p, err
}

// AppParams signs the PayReq that a mobile app pays a prepay_id with. What
// is signed is the prepay_id itself, not the package.
func (c *Channel) AppParams(appID, prepayID string) (domain.WeChatAppParams, error) {
	p := domain.WeChatAppParams{AppID: appID, PartnerID: c.cfg.MerchantID, PrepayID: prepayID, Package: "Sign=WXPay",
		NonceStr: c.cfg.nonce(), TimeStamp: strconv.FormatInt(c.cfg.Now().Unix(), 10)}
	sig, err := provider.Sign(c.cfg.PrivateKey, []byte(p.AppID+"\n"+p.TimeStamp+"\n"+p.NonceStr+"\n"+p.PrepayID+"\n"))
	p.Sign = sig
	return p, err
}

func truncateBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func (c *Channel) untrusted(message string) error {
	return &provider.Error{Provider: domain.WeChatPay, Code: "UNTRUSTED_ANSWER", Message: message, Temporary: true}
}

// failure returns the error of an answer that is not a success.
func (c *Channel) failure(status int, body []byte) error {
	var e struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &e)
	temporary := status >= 500 || status == http.StatusTooManyRequests
	switch e.Code {
	case "SYSTEM_ERROR", "SYSTEMERROR", "FREQUENCY_LIMITED", "BANKERROR", "RATELIMIT_EXCEEDED":
		temporary = true
	}
	return &provider.Error{Provider: domain.WeChatPay, Status: status, Code: cmp.Or(e.Code, http.StatusText(status)), Message: e.Message, Temporary: temporary,
		// Not 403, with which WeChat Pay refuses the request, such as a refund
		// that the balance does not cover.
		KeyRefused: status == http.StatusUnauthorized || e.Code == "SIGN_ERROR"}
}

// Authorization returns the Authorization header of a request.
func (c *Channel) Authorization(method, uri, nonce string, timestamp int64, body []byte) (string, error) {
	stamp := strconv.FormatInt(timestamp, 10)
	sig, err := provider.Sign(c.cfg.PrivateKey, []byte(method+"\n"+uri+"\n"+stamp+"\n"+nonce+"\n"+string(body)+"\n"))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`%s mchid="%s",nonce_str="%s",timestamp="%s",serial_no="%s",signature="%s"`,
		SignatureType, c.cfg.MerchantID, nonce, stamp, c.cfg.MerchantSerial, sig), nil
}

// call sends a signed request and returns the verified answer.
func (c *Channel) call(ctx context.Context, method, path string, payload any) (int, []byte, error) {
	var body []byte
	if payload != nil {
		var err error
		if body, err = json.Marshal(payload); err != nil {
			return 0, nil, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, c.cfg.BaseURL+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	auth, err := c.Authorization(method, req.URL.RequestURI(), rand.Text(), c.cfg.Now().Unix(), body)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", auth)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "till")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.cfg.PublicKeyID != "" {
		req.Header.Set("Wechatpay-Serial", c.cfg.PublicKeyID)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("wechatpay: %s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil || len(answer) > maxBody {
		return 0, nil, c.untrusted("the answer could not be read")
	}
	if err := c.Verify(resp.Header, answer); err != nil {
		// An answer WeChat Pay did not sign is not trusted, not even its
		// error.
		return 0, nil, &provider.Error{Provider: domain.WeChatPay, Status: resp.StatusCode, Code: "UNTRUSTED_ANSWER", Message: err.Error(), Temporary: true}
	}
	return resp.StatusCode, answer, nil
}

// Verify checks the signature of an answer or notification, made with a
// platform certificate or the public key that Wechatpay-Serial names,
// within MaxSkew of now.
func (c *Channel) Verify(h http.Header, body []byte) error {
	serial := h.Get("Wechatpay-Serial")
	if !strings.HasPrefix(serial, PublicKeyPrefix) {
		serial = strings.ToUpper(serial)
	}
	v, ok := c.keys[serial]
	if !ok {
		return fmt.Errorf("unknown signing key %q", serial)
	}
	stamp, nonce := h.Get("Wechatpay-Timestamp"), h.Get("Wechatpay-Nonce")
	seconds, err := strconv.ParseInt(stamp, 10, 64)
	if err != nil || nonce == "" {
		return errors.New("timestamp or nonce missing")
	}
	if t := h.Get("Wechatpay-Signature-Type"); t != "" && t != SignatureType {
		return fmt.Errorf("signature type %q", t)
	}
	signed := time.Unix(seconds, 0)
	if now := c.cfg.Now(); signed.Before(now.Add(-MaxSkew)) || signed.After(now.Add(MaxSkew)) {
		return errors.New("signed too long ago or ahead")
	}
	if !v.notBefore.IsZero() && signed.Before(v.notBefore) || !v.notAfter.IsZero() && signed.After(v.notAfter) {
		return errors.New("signed outside the certificate's validity")
	}
	message := append([]byte(stamp+"\n"+nonce+"\n"), body...)
	if !provider.Verify(v.key, append(message, '\n'), h.Get("Wechatpay-Signature")) {
		return errors.New("signature does not verify")
	}
	return nil
}

// Transaction is WeChat Pay's order.
type Transaction struct {
	AppID         string `json:"appid"`
	MerchantID    string `json:"mchid"`
	OutTradeNo    string `json:"out_trade_no"`
	TransactionID string `json:"transaction_id,omitempty"`
	TradeState    string `json:"trade_state"`
	Amount        struct {
		Total         int64  `json:"total"`
		PayerTotal    int64  `json:"payer_total,omitempty"`
		Currency      string `json:"currency"`
		PayerCurrency string `json:"payer_currency,omitempty"`
	} `json:"amount"`
}

// TradeStatus maps WeChat Pay's trade_state.
func TradeStatus(s string) provider.TradeStatus {
	switch s {
	case "SUCCESS", "REFUND":
		return provider.TradePaid
	case "USERPAYING", "ACCEPT":
		return provider.TradePaying
	case "CLOSED", "REVOKED":
		return provider.TradeClosed
	case "PAYERROR":
		return provider.TradeFailed
	}
	return provider.TradeUnpaid
}

func (c *Channel) ours(t Transaction) bool {
	return t.MerchantID == c.cfg.MerchantID && t.AppID != "" &&
		(t.AppID == c.cfg.AppID || t.AppID == c.cfg.JSAPIAppID || t.AppID == c.cfg.MiniProgramAppID || t.AppID == c.cfg.MobileAppID)
}

// Query reads an order by out_trade_no.
func (c *Channel) Query(ctx context.Context, orderID string) (provider.Trade, error) {
	status, body, err := c.call(ctx, http.MethodGet,
		"/v3/pay/transactions/out-trade-no/"+url.PathEscape(orderID)+"?mchid="+url.QueryEscape(c.cfg.MerchantID), nil)
	if err != nil {
		return provider.Trade{}, err
	}
	if status == http.StatusNotFound {
		return provider.Trade{OrderID: orderID, Status: provider.TradeNotFound, Currency: domain.CNY}, nil
	}
	if status != http.StatusOK {
		return provider.Trade{}, c.failure(status, body)
	}
	var t Transaction
	if err := json.Unmarshal(body, &t); err != nil || t.OutTradeNo != orderID || !c.ours(t) {
		return provider.Trade{}, c.untrusted("the order is of another merchant or out_trade_no")
	}
	return provider.Trade{OrderID: orderID, ID: t.TransactionID, Status: TradeStatus(t.TradeState), Amount: t.Amount.Total,
		Currency: cmp.Or(t.Amount.Currency, domain.CNY), State: t.TradeState}, nil
}

// Close closes an order. One that is paid, closed or unknown is left to
// Query.
func (c *Channel) Close(ctx context.Context, orderID string) error {
	status, body, err := c.call(ctx, http.MethodPost, "/v3/pay/transactions/out-trade-no/"+url.PathEscape(orderID)+"/close",
		map[string]string{"mchid": c.cfg.MerchantID})
	if err != nil || status == http.StatusNoContent || status == http.StatusOK || status == http.StatusNotFound {
		return err
	}
	if e := provider.Rejected(c.failure(status, body)); e != nil {
		switch e.Code {
		case "ORDERPAID", "ORDER_CLOSED", "ORDERNOTEXIST", "ORDER_NOT_EXIST":
			return nil
		}
		return e
	}
	return c.failure(status, body)
}

// refundAnswer is WeChat Pay's refund.
type refundAnswer struct {
	RefundID    string `json:"refund_id"`
	OutRefundNo string `json:"out_refund_no"`
	OutTradeNo  string `json:"out_trade_no"`
	Status      string `json:"status"`
	Amount      Amount `json:"amount"`
}

func (c *Channel) refund(status int, body []byte, id string) (provider.Refund, error) {
	if status == http.StatusNotFound {
		return provider.Refund{ID: id, Status: provider.RefundNotFound}, nil
	}
	if status != http.StatusOK {
		return provider.Refund{}, c.failure(status, body)
	}
	var a refundAnswer
	if err := json.Unmarshal(body, &a); err != nil || a.OutRefundNo != id {
		return provider.Refund{}, c.untrusted("the refund is of another out_refund_no")
	}
	out := provider.Refund{ID: id, OrderID: a.OutTradeNo, ProviderID: a.RefundID, Amount: a.Amount.Refund, Status: RefundStatus(a.Status)}
	if out.Status == provider.RefundFailed {
		out.FailureReason = a.Status
	}
	return out, nil
}

// RefundStatus maps the status of WeChat Pay's refund. ABNORMAL waits for
// the merchant to settle it in WeChat Pay's console, so it stays pending.
func RefundStatus(s string) provider.RefundStatus {
	switch s {
	case "SUCCESS":
		return provider.RefundSucceeded
	case "CLOSED":
		return provider.RefundFailed
	}
	return provider.RefundPending
}

// Refund asks for a refund, whose out_refund_no is the refund's ID.
func (c *Channel) Refund(ctx context.Context, r provider.RefundOrder) (provider.Refund, error) {
	req := map[string]any{"out_trade_no": r.OrderID, "out_refund_no": r.ID, "notify_url": c.cfg.NotifyURL,
		"amount": Amount{Refund: r.Amount, Total: r.Total, Currency: domain.CNY}}
	if r.Reason != "" {
		req["reason"] = truncateBytes(r.Reason, 80)
	}
	status, body, err := c.call(ctx, http.MethodPost, "/v3/refund/domestic/refunds", req)
	if err != nil {
		return provider.Refund{}, err
	}
	if status == http.StatusNotFound {
		return provider.Refund{}, c.failure(status, body)
	}
	return c.refund(status, body, r.ID)
}

// QueryRefund reads a refund by out_refund_no.
func (c *Channel) QueryRefund(ctx context.Context, r provider.RefundOrder) (provider.Refund, error) {
	status, body, err := c.call(ctx, http.MethodGet, "/v3/refund/domestic/refunds/"+url.PathEscape(r.ID), nil)
	if err != nil {
		return provider.Refund{}, err
	}
	return c.refund(status, body, r.ID)
}

// Resource is the encrypted resource of a notification.
type Resource struct {
	Algorithm      string `json:"algorithm"`
	Ciphertext     string `json:"ciphertext"`
	AssociatedData string `json:"associated_data"`
	OriginalType   string `json:"original_type"`
	Nonce          string `json:"nonce"`
}

// Notice is the body of a notification.
type Notice struct {
	ID           string   `json:"id"`
	CreateTime   string   `json:"create_time"`
	EventType    string   `json:"event_type"`
	ResourceType string   `json:"resource_type"`
	Summary      string   `json:"summary"`
	Resource     Resource `json:"resource"`
}

// Decrypt opens a notification's resource with the APIv3 key.
func (c *Channel) Decrypt(r Resource) ([]byte, error) {
	ciphertext, err := base64.StdEncoding.DecodeString(r.Ciphertext)
	if err != nil || r.Algorithm != "AEAD_AES_256_GCM" || len(r.Nonce) != c.gcm.NonceSize() {
		return nil, errors.New("not an AEAD_AES_256_GCM resource")
	}
	return c.gcm.Open(nil, []byte(r.Nonce), ciphertext, []byte(r.AssociatedData))
}

// ParseNotification verifies a notification's signature, decrypts its
// resource and returns the order or refund it is about.
func (c *Channel) ParseNotification(h http.Header, body []byte) (provider.Notification, error) {
	if err := c.Verify(h, body); err != nil {
		return provider.Notification{}, fmt.Errorf("%w: %v", provider.ErrInvalidNotification, err)
	}
	var n Notice
	if err := json.Unmarshal(body, &n); err != nil || n.ID == "" {
		return provider.Notification{}, provider.ErrInvalidNotification
	}
	plain, err := c.Decrypt(n.Resource)
	if err != nil {
		return provider.Notification{}, fmt.Errorf("%w: %v", provider.ErrInvalidNotification, err)
	}
	out := provider.Notification{ID: n.ID, Type: n.EventType}
	switch n.Resource.OriginalType {
	case "transaction":
		var t Transaction
		if json.Unmarshal(plain, &t) != nil || t.OutTradeNo == "" || !c.ours(t) {
			return provider.Notification{}, fmt.Errorf("%w: an order of another merchant", provider.ErrInvalidNotification)
		}
		out.OrderID = t.OutTradeNo
	case "refund":
		var r struct {
			MerchantID  string `json:"mchid"`
			OutTradeNo  string `json:"out_trade_no"`
			OutRefundNo string `json:"out_refund_no"`
		}
		if json.Unmarshal(plain, &r) != nil || r.OutRefundNo == "" || r.MerchantID != c.cfg.MerchantID {
			return provider.Notification{}, fmt.Errorf("%w: a refund of another merchant", provider.ErrInvalidNotification)
		}
		out.OrderID, out.RefundID = r.OutTradeNo, r.OutRefundNo
	default:
		return provider.Notification{}, fmt.Errorf("%w: resource %q", provider.ErrInvalidNotification, n.Resource.OriginalType)
	}
	return out, nil
}

// Acknowledge answers 204, which stops WeChat Pay's retries, or an error
// with code FAIL.
func (c *Channel) Acknowledge(w http.ResponseWriter, err error) {
	if err == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	status := http.StatusInternalServerError
	if errors.Is(err, provider.ErrInvalidNotification) {
		status = http.StatusUnauthorized
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, `{"code":"FAIL","message":"not handled"}`)
}
