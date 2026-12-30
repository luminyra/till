// Package domain holds till's records and their rules: payments, refunds,
// spends of prepaid credit, plans, subscriptions and their invoices, the errors till reports, and the accounts
// of the ledger that they post to. It knows nothing of Stripe, Alipay,
// WeChat Pay, the App Store, SQL or gRPC.
package domain

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
	"uuid"

	"github.com/luminyra/errs"
	"github.com/luminyra/mark"
	"github.com/luminyra/veto"
	"github.com/luminyra/writ"
)

// Errors that till reports. Each carries a TILL_ code and a public message
// for the caller.
var (
	ErrInvalid            = sentinel("TILL_INVALID_ARGUMENT", "The request is not valid.")
	ErrNotFound           = sentinel("TILL_NOT_FOUND", "No such payment, refund, spend, plan, subscription or invoice.")
	ErrForbidden          = sentinel("TILL_FORBIDDEN", "The caller may not do this.")
	ErrConflict           = sentinel("TILL_IDEMPOTENCY_CONFLICT", "The idempotency key was used for a different request.")
	ErrNotRefundable      = sentinel("TILL_NOT_REFUNDABLE", "The payment cannot be refunded for that amount.")
	ErrNotCancelable      = sentinel("TILL_NOT_CANCELABLE", "The payment has succeeded and cannot be canceled.")
	ErrInsufficientCredit = sentinel("TILL_INSUFFICIENT_CREDIT", "Not enough credit is available.")
	ErrSpendClosed        = sentinel("TILL_SPEND_CLOSED", "The spend is no longer held.")
	ErrSubscriptionEnded  = sentinel("TILL_SUBSCRIPTION_ENDED", "The subscription has ended.")
	ErrStripeUnavailable  = sentinel("TILL_STRIPE_UNAVAILABLE", "Stripe could not be reached. Try again with the same idempotency key.")
	ErrStripeRejected     = sentinel("TILL_STRIPE_REJECTED", "Stripe refused the request.")
	// ErrProviderUnavailable and ErrProviderRejected are ErrStripeUnavailable
	// and ErrStripeRejected for the other providers: Alipay and WeChat Pay.
	ErrProviderUnavailable = sentinel("TILL_PROVIDER_UNAVAILABLE", "The payment provider could not be reached. Try again with the same idempotency key.")
	ErrProviderRejected    = sentinel("TILL_PROVIDER_REJECTED", "The payment provider refused the request.")
	// ErrUnsupported is a request for a provider, flow or feature that this
	// till is not configured with, such as subscriptions without Stripe.
	ErrUnsupported = sentinel("TILL_UNSUPPORTED", "This till is not configured for the request.")
	// ErrAppStoreManaged is a request for something that only Apple does, at
	// its customer's wish: refunding a purchase made in the App Store, or
	// canceling, resuming or changing a subscription that it bills.
	ErrAppStoreManaged = sentinel("TILL_APP_STORE_MANAGED", "Apple manages this purchase: the customer does it at "+AppStoreManageURL+".")
	// ErrSubscriptionExists is a second subscription of a customer who may
	// have one.
	ErrSubscriptionExists = sentinel("TILL_SUBSCRIPTION_EXISTS", "The customer has a subscription already.")
	// ErrCustomerDeleted is a payment, subscription or spend of a customer
	// whom ward deleted.
	ErrCustomerDeleted = sentinel("TILL_CUSTOMER_DELETED", "The customer's account was deleted.")
	// ErrSettingsChanged is a change of settings that somebody else has changed
	// since they were read.
	ErrSettingsChanged = sentinel("TILL_SETTINGS_CHANGED", "Somebody else has changed this meanwhile. Load it again.")
	// ErrAccountInUse is a change of a provider to another merchant's account,
	// when only the one before can refund, cancel and reconcile what is recorded.
	ErrAccountInUse = sentinel("TILL_ACCOUNT_IN_USE", "Payments are recorded at another account.")
	// ErrMixedModes is a provider where real money moves beside one where none
	// does, or the reverse.
	ErrMixedModes = sentinel("TILL_MIXED_MODES", "Test accounts and live accounts cannot be used together.")
	// ErrInUse is a deletion of what payments or subscriptions still name.
	ErrInUse = sentinel("TILL_IN_USE", "This was used, so it cannot be deleted.")
	// ErrWardUnavailable is that ward could not be asked.
	ErrWardUnavailable = sentinel("TILL_WARD_UNAVAILABLE", "ward could not be reached. Try again.")
)

func sentinel(code, public string) error {
	return errs.Sentinel("till: "+strings.ToLower(strings.ReplaceAll(strings.TrimPrefix(code, "TILL_"), "_", " ")),
		errs.Code.Attr(code), errs.Public.Attr(public))
}

// Fail returns kind with details for the log, and a public message when
// public is not empty.
func Fail(kind error, public, format string, args ...any) error {
	err := errs.Errorf("%w: "+format, append([]any{kind}, args...)...)
	if public != "" {
		err = errs.Wrap(err, "", errs.Public.Attr(public))
	}
	return err
}

// Field is the attribute of an ErrInvalid that names the setting at fault.
const Field errs.Key[string] = "field"

// InvalidField is an ErrInvalid about a setting. message is for people.
func InvalidField(field, message string) error {
	return errs.Wrap(ErrInvalid, message, errs.Public.Attr(message), Field.Attr(field))
}

// Purpose says what a payment pays for.
type Purpose string

const (
	Order Purpose = "order"
	TopUp Purpose = "top_up"
)

// Provider is who takes the money of a payment.
type Provider string

const (
	Stripe    Provider = "stripe"
	Alipay    Provider = "alipay"
	WeChatPay Provider = "wechatpay"
	// AppStore is Apple's App Store, whose In-App Purchases customers make
	// in the app.
	AppStore Provider = "appstore"
)

// Providers are the providers till knows.
var Providers = []Provider{Stripe, Alipay, WeChatPay, AppStore}

// Flow says how a customer pays, and so with which provider.
type Flow string

const (
	// IntentFlow is a Stripe PaymentIntent, confirmed with Stripe.js.
	IntentFlow Flow = "payment_intent"
	// CheckoutFlow is a Stripe Checkout page.
	CheckoutFlow Flow = "checkout"
	// AlipayPage is Alipay's cashier for computers, alipay.trade.page.pay.
	AlipayPage Flow = "alipay_page"
	// AlipayWap is Alipay's cashier for phones' browsers,
	// alipay.trade.wap.pay.
	AlipayWap Flow = "alipay_wap"
	// WeChatNative is a QR code that WeChat scans.
	WeChatNative Flow = "wechat_native"
	// WeChatH5 is WeChat Pay from a phone's browser outside WeChat.
	WeChatH5 Flow = "wechat_h5"
	// WeChatJSAPI is WeChat Pay inside WeChat, in an official account's
	// pages, for a payer known by their openid.
	WeChatJSAPI Flow = "wechat_jsapi"
	// AlipayApp is Alipay's app payment, alipay.trade.app.pay.
	AlipayApp Flow = "alipay_app"
	// WeChatMiniProgram is WeChat Pay in a Mini Program,
	// wx.requestPayment, for a payer known by their openid.
	WeChatMiniProgram Flow = "wechat_mini_program"
	// WeChatApp is WeChat Pay in a mobile app, through WeChat's OpenSDK.
	WeChatApp Flow = "wechat_app"
	// AppStoreFlow is a purchase made in the app with StoreKit, which till
	// learns of afterwards. No payment or subscription is started with it.
	AppStoreFlow Flow = "app_store"
)

// Flows are the flows that payments are started with.
var Flows = []Flow{IntentFlow, CheckoutFlow, AlipayPage, AlipayWap, AlipayApp, WeChatNative, WeChatH5, WeChatJSAPI,
	WeChatMiniProgram, WeChatApp}

// Provider returns the provider of a flow; empty for an unknown flow.
func (f Flow) Provider() Provider {
	switch f {
	case IntentFlow, CheckoutFlow:
		return Stripe
	case AlipayPage, AlipayWap, AlipayApp:
		return Alipay
	case WeChatNative, WeChatH5, WeChatJSAPI, WeChatMiniProgram, WeChatApp:
		return WeChatPay
	case AppStoreFlow:
		return AppStore
	}
	return ""
}

// CNY is the currency of Alipay's and WeChat Pay's payments in China.
const CNY = "CNY"

// JSAPIParams are what WeChat's JSAPI, WeixinJSBridge's
// getBrandWCPayRequest or wx.chooseWXPay, needs to pay, and a Mini
// Program's wx.requestPayment, which takes all but AppID.
type JSAPIParams struct {
	AppID     string `json:"appId"`
	TimeStamp string `json:"timeStamp"`
	NonceStr  string `json:"nonceStr"`
	Package   string `json:"package"`
	SignType  string `json:"signType"`
	PaySign   string `json:"paySign"`
}

// WeChatAppParams are the PayReq that a mobile app sends with WeChat's
// OpenSDK.
type WeChatAppParams struct {
	AppID     string `json:"appId"`
	PartnerID string `json:"partnerId"`
	PrepayID  string `json:"prepayId"`
	Package   string `json:"package"`
	NonceStr  string `json:"nonceStr"`
	TimeStamp string `json:"timeStamp"`
	Sign      string `json:"sign"`
}

// Status is where a payment stands.
type Status string

const (
	Pending         Status = "pending"
	RequiresPayment Status = "requires_payment"
	RequiresAction  Status = "requires_action"
	Processing      Status = "processing"
	Succeeded       Status = "succeeded"
	Canceled        Status = "canceled"
)

// Final reports whether a payment in s can no longer be paid.
func (s Status) Final() bool { return s == Succeeded || s == Canceled }

// Payment is a payment of an app's customer. It is an aggregate: its
// Root holds its ID and the version it was loaded at, which a write
// expects to find unchanged, and the events its changes record.
type Payment struct {
	writ.Root
	App, Customer  string
	Purpose        Purpose
	Flow           Flow
	Amount         int64
	Currency       string
	Status         Status
	Description    string
	Reference      string
	Metadata       map[string]string
	IdempotencyKey string
	// RequestHash fingerprints what the request asked for, to tell a retry
	// from another request under the same key.
	RequestHash  string
	SuccessURL   string
	CancelURL    string
	ReceiptEmail string

	ClientSecret          string
	CheckoutURL           string
	StripePaymentIntent   string
	StripeCheckoutSession string
	StripeCharge          string

	// Provider takes the money; the flow decides it.
	Provider Provider
	// ProviderTrade is the trade of Alipay, trade_no, or WeChat Pay,
	// transaction_id, once it has one. Their trades are asked for by
	// till's payment ID, out_trade_no. For the App Store it is the
	// transaction's ID.
	ProviderTrade string
	// RedirectURL is the page the customer opens: Alipay's cashier or
	// WeChat Pay's H5 page.
	RedirectURL string
	// CodeURL is the weixin:// URL of WeChat Pay's Native QR code.
	CodeURL string
	// JSAPI are the parameters of WeChat Pay's JSAPI or Mini Program.
	JSAPI *JSAPIParams
	// OrderString is the signed order of Alipay's app payment.
	OrderString string
	// WeChatApp is what a mobile app pays WeChat Pay with.
	WeChatApp *WeChatAppParams
	// ClientIP is the payer's IP address, which WeChat Pay's H5 needs.
	ClientIP string
	// PayerOpenID is the payer's openid, which WeChat Pay's JSAPI and Mini
	// Program need.
	PayerOpenID string
	// ExpiresAt is when an Alipay or WeChat Pay trade can no longer be
	// paid; zero for Stripe.
	ExpiresAt time.Time
	// Pack is the credit pack a top-up buys, which credits Credit in
	// CreditCurrency instead of its amount.
	Pack           string
	Credit         int64
	CreditCurrency string

	AmountRefunded int64
	Fee            int64
	FailureCode    string
	FailureMessage string
	Disputed       bool

	CreatedAt, UpdatedAt, SucceededAt time.Time
	// CheckedAt is when till last read the payment from Stripe.
	CheckedAt time.Time
	// AppStoreSignedAt is when the App Store signed the state of the
	// transaction that the payment has: an older one changes nothing.
	AppStoreSignedAt time.Time
}

// PaymentRequest is what an app asks to be paid.
type PaymentRequest struct {
	Customer       string
	Purpose        Purpose
	Flow           Flow
	Amount         int64
	Currency       string
	Description    string
	Reference      string
	Metadata       map[string]string
	IdempotencyKey string
	SuccessURL     string
	CancelURL      string
	ReceiptEmail   string
	// ClientIP is the payer's IP address, for WeChat Pay's H5. A retry
	// may come from another address: it is not part of the request's hash.
	ClientIP string
	// PayerOpenID is the payer's openid, for WeChat Pay's JSAPI and Mini
	// Program.
	PayerOpenID string
	// Pack buys a credit pack. The service fills in Amount, Currency,
	// Credit and CreditCurrency from it.
	Pack           string
	Credit         int64
	CreditCurrency string
}

var (
	currencyPattern = regexp.MustCompile(`^[A-Z]{3}$`)
	keyPattern      = regexp.MustCompile(`^[A-Za-z0-9._:@/+=-]{1,128}$`)
	emailPattern    = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)
)

// ValidKey reports whether s may name a customer, an idempotency key or a
// spend: 1 to 128 letters, digits and ._:@/+=-.
func ValidKey(s string) bool { return keyPattern.MatchString(s) }

// ValidCurrency reports whether s is three upper-case letters.
func ValidCurrency(s string) bool { return currencyPattern.MatchString(s) }

// Normalize upper-cases the currency and fills in the default flow.
func (r *PaymentRequest) Normalize() {
	r.Currency = strings.ToUpper(strings.TrimSpace(r.Currency))
	if r.Flow == "" {
		r.Flow = IntentFlow
	}
}

// Validate checks a request.
func (r PaymentRequest) Validate() error {
	switch {
	case !ValidKey(r.Customer):
		return invalid("customer_id must be 1 to 128 letters, digits and ._:@/+=-")
	case r.Purpose != Order && r.Purpose != TopUp:
		return invalid("purpose must be order or top_up")
	case r.Flow == AppStoreFlow:
		return invalid("flow app_store is of purchases made in the app: hand in their transaction with SubmitAppStoreTransaction")
	case r.Flow.Provider() == "":
		return invalid("flow must be payment_intent, checkout, alipay_page, alipay_wap, alipay_app, wechat_native, wechat_h5, wechat_jsapi, wechat_mini_program or wechat_app")
	case r.Amount <= 0 || r.Amount > 99_999_999:
		return invalid("amount must be from 1 to 99999999 in the currency's smallest unit")
	case !ValidCurrency(r.Currency):
		return invalid("currency must be an ISO 4217 code such as USD")
	case !ValidKey(r.IdempotencyKey):
		return invalid("idempotency_key is required: 1 to 128 letters, digits and ._:@/+=-")
	case len(r.Description) > 500 || !utf8.ValidString(r.Description):
		return invalid("description must be at most 500 bytes of UTF-8")
	case len(r.Reference) > 200 || !utf8.ValidString(r.Reference):
		return invalid("reference must be at most 200 bytes of UTF-8")
	case r.ReceiptEmail != "" && !emailPattern.MatchString(r.ReceiptEmail):
		return invalid("receipt_email is not an email address")
	case r.Flow == CheckoutFlow && (!absoluteURL(r.SuccessURL) || r.CancelURL != "" && !absoluteURL(r.CancelURL)):
		return invalid("a checkout needs an absolute https success_url, and cancel_url if set")
	case r.Flow.Provider() != Stripe && (r.SuccessURL != "" && !absoluteURL(r.SuccessURL) || r.CancelURL != "" && !absoluteURL(r.CancelURL)):
		return invalid("success_url and cancel_url, when set, must be absolute https URLs")
	case r.Flow.Provider() != Stripe && r.Currency != CNY:
		return invalid("Alipay and WeChat Pay take payments in CNY alone")
	case r.Flow == WeChatH5 && !validIP(r.ClientIP):
		return invalid("wechat_h5 needs client_ip, the payer's IP address")
	case r.Flow == WeChatJSAPI && !keyPattern.MatchString(r.PayerOpenID):
		return invalid("wechat_jsapi needs payer_openid, the payer's openid in the official account")
	case r.Flow == WeChatMiniProgram && !keyPattern.MatchString(r.PayerOpenID):
		return invalid("wechat_mini_program needs payer_openid, the payer's openid in the Mini Program")
	case r.Flow != WeChatJSAPI && r.Flow != WeChatMiniProgram && r.PayerOpenID != "":
		return invalid("payer_openid is for wechat_jsapi and wechat_mini_program alone")
	}
	return ValidMetadata(r.Metadata)
}

func validIP(s string) bool {
	a, err := netip.ParseAddr(s)
	return err == nil && a.Zone() == ""
}

var httpsURL = veto.HTTPS(veto.Loopback)

// absoluteURL reports whether s is an https URL, or an http one on this
// machine.
func absoluteURL(s string) bool { return httpsURL(s) == nil }

// SecondSubscription is the metadata of a payment that a second subscription at
// Stripe charged, one that was made for a subscription of till's that had one
// already. Its value is the second one's ID at Stripe. Only till sets it.
const SecondSubscription = "till_second_subscription"

// ValidMetadata checks metadata against Stripe's limits, keeping the till_
// keys for till.
func ValidMetadata(m map[string]string) error {
	if len(m) > 40 {
		return invalid("metadata has more than 40 keys")
	}
	for k, v := range m {
		if k == "" || len(k) > 40 || strings.ContainsAny(k, "[]") || strings.HasPrefix(k, "till_") || len(v) > 500 ||
			!utf8.ValidString(k) || !utf8.ValidString(v) {
			return invalid("metadata key " + k + ": keys are 1 to 40 bytes without brackets or the till_ prefix, values at most 500")
		}
	}
	return nil
}

func invalid(public string) error { return Fail(ErrInvalid, public, "%s", public) }

// Hash fingerprints the request, so that a retry under the same key is
// told from a different request.
func (r PaymentRequest) Hash() string {
	h := sha256.New()
	for _, s := range []string{r.Customer, string(r.Purpose), string(r.Flow), strconv.FormatInt(r.Amount, 10), r.Currency, r.Description,
		r.Reference, r.SuccessURL, r.CancelURL, r.ReceiptEmail} {
		h.Write([]byte(s))
		h.Write([]byte{0})
	}
	// Written only when set, so that the hashes of earlier requests hold.
	if r.PayerOpenID != "" {
		h.Write([]byte("openid\x00" + r.PayerOpenID + "\x00"))
	}
	if r.Pack != "" {
		h.Write([]byte("pack\x00" + r.Pack + "\x00"))
	}
	for _, k := range slices.Sorted(maps.Keys(r.Metadata)) {
		h.Write([]byte(k + "\x00" + r.Metadata[k] + "\x00"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// NewPayment returns a pending payment of the request.
func NewPayment(app string, r PaymentRequest, now time.Time) Payment {
	return Payment{
		Root: writ.NewRoot(NewID("pay")), App: app, Customer: r.Customer, Purpose: r.Purpose, Flow: r.Flow,
		Amount: r.Amount, Currency: r.Currency, Status: Pending, Description: r.Description, Reference: r.Reference,
		Metadata: maps.Clone(r.Metadata), IdempotencyKey: r.IdempotencyKey, RequestHash: r.Hash(),
		SuccessURL: r.SuccessURL, CancelURL: r.CancelURL, ReceiptEmail: r.ReceiptEmail,
		Provider: r.Flow.Provider(), ClientIP: r.ClientIP, PayerOpenID: r.PayerOpenID,
		Pack: r.Pack, Credit: r.Credit, CreditCurrency: r.CreditCurrency,
		CreatedAt: now, UpdatedAt: now,
	}
}

// ProviderID returns the provider's ID of what paid: the PaymentIntent, or
// the trade of Alipay or WeChat Pay.
func (p Payment) ProviderID() string {
	if p.Provider == Stripe || p.Provider == "" {
		return p.StripePaymentIntent
	}
	return p.ProviderTrade
}

// Refundable returns what is left to refund, less the refunds pending.
func (p Payment) Refundable(pending int64) int64 {
	if p.Status != Succeeded {
		return 0
	}
	return max(0, p.Amount-p.AmountRefunded-pending)
}

// RefundStatus is where a refund stands.
type RefundStatus string

const (
	RefundPending   RefundStatus = "pending"
	RefundSucceeded RefundStatus = "succeeded"
	RefundFailed    RefundStatus = "failed"
	RefundCanceled  RefundStatus = "canceled"
)

// Final reports whether a refund in s changes no more.
func (s RefundStatus) Final() bool { return s != RefundPending }

// Refund returns money of a payment.
type Refund struct {
	ID, App, PaymentID string
	Amount             int64
	Currency           string
	Status             RefundStatus
	Reason             string
	FailureReason      string
	StripeRefund       string
	// ProviderRefund is WeChat Pay's refund_id, or Alipay's trade_no, once
	// the refund is accepted. Their refunds are asked for by till's refund
	// ID, out_refund_no or out_request_no.
	ProviderRefund string
	IdempotencyKey string
	// External is true for a refund made in Stripe's dashboard, which till
	// learned of by webhook, or in the console of Alipay or WeChat Pay,
	// which it learned of by notification or bill.
	External bool
	// Credit is what the refund of a pack takes back of its credit.
	Credit                          int64
	CreatedAt, UpdatedAt, CheckedAt time.Time
}

// ProviderID returns the provider's ID of the refund.
func (r Refund) ProviderID() string { return cmp.Or(r.StripeRefund, r.ProviderRefund) }

// StripeKey is the idempotency key that an object of Stripe's which till did
// not ask for, an invoice's payment or a refund made in the dashboard, is
// recorded under. No request can name it: a key of a caller's has no '#'.
func StripeKey(object string) string { return "stripe#" + object }

// ExternalRefundKey returns the idempotency key under which a refund made in
// the console of Alipay or WeChat Pay is recorded: request is the provider's
// number of it, its out_request_no or out_refund_no.
func ExternalRefundKey(p Provider, payment, request string) string {
	return string(p) + ":" + payment + ":" + request
}

// RequestID returns what Alipay or WeChat Pay knows the refund by: its ID,
// or the provider's own number of one made in its console.
func (r Refund) RequestID() string {
	if parts := strings.SplitN(r.IdempotencyKey, ":", 3); r.External && len(parts) == 3 {
		return parts[2]
	}
	return r.ID
}

// RefundReasons are the reasons Stripe takes.
var RefundReasons = []string{"", "duplicate", "fraudulent", "requested_by_customer"}

// NewID returns a new ID of a kind, such as "pay": a TypeID,
// pay_01h455vb4pex5vsknk084sn02q, whose text sorts by when it was made. IDs
// made before till took them from mark have the same form and order.
func NewID(kind string) string {
	id, err := mark.EncodeTypeID(kind, uuid.NewV7())
	if err != nil {
		panic(err) // The kinds are constants.
	}
	return id
}

// ID returns the payment's ID, as Root does, on a value too.
func (p Payment) ID() string { return p.Root.ID() }

// Version returns the version the payment was loaded at, as Root does,
// on a value too.
func (p Payment) Version() int64 { return p.Root.Version() }
