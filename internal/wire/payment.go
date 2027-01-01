// Package wire maps payments to the protobuf messages shared by RPC and push.
package wire

import (
	"time"

	paymentv1 "github.com/luminyra/till/api/gen/go/till/payment/v1"
	"github.com/luminyra/till/internal/application/payments"
	"github.com/luminyra/till/internal/domain"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func Timestamp(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}
	return timestamppb.New(t)
}

// PaymentProto returns the wire form of a payment.
func PaymentProto(p domain.Payment) *paymentv1.Payment {
	return &paymentv1.Payment{
		Id: p.ID(), CustomerId: p.Customer, Purpose: PurposeProto(p.Purpose), Flow: FlowProto(p.Flow),
		Amount: p.Amount, Currency: p.Currency, Status: StatusProto(p.Status), Description: p.Description,
		Reference: p.Reference, Metadata: p.Metadata, ClientSecret: p.ClientSecret, CheckoutUrl: p.CheckoutURL,
		StripePaymentIntentId: p.StripePaymentIntent, StripeCheckoutSessionId: p.StripeCheckoutSession,
		AmountRefunded: p.AmountRefunded, Fee: p.Fee, FailureCode: p.FailureCode, FailureMessage: p.FailureMessage,
		Disputed: p.Disputed, CreateTime: Timestamp(p.CreatedAt), UpdateTime: Timestamp(p.UpdatedAt),
		SucceedTime: Timestamp(p.SucceededAt), Provider: providerProto(p.Provider), ProviderTradeId: p.ProviderTrade,
		RedirectUrl: p.RedirectURL, CodeUrl: p.CodeURL, Jsapi: jsapiProto(p.JSAPI), ExpireTime: Timestamp(p.ExpiresAt),
		Pack: p.Pack, Credit: p.Credit, CreditCurrency: p.CreditCurrency,
		OrderString: p.OrderString, WechatApp: wechatAppProto(p.WeChatApp),
	}
}

func wechatAppProto(a *domain.WeChatAppParams) *paymentv1.WeChatAppParams {
	if a == nil {
		return nil
	}
	return &paymentv1.WeChatAppParams{AppId: a.AppID, PartnerId: a.PartnerID, PrepayId: a.PrepayID, Package: a.Package,
		NonceStr: a.NonceStr, TimeStamp: a.TimeStamp, Sign: a.Sign}
}

func jsapiProto(j *domain.JSAPIParams) *paymentv1.WeChatJSAPIParams {
	if j == nil {
		return nil
	}
	return &paymentv1.WeChatJSAPIParams{AppId: j.AppID, TimeStamp: j.TimeStamp, NonceStr: j.NonceStr, Package: j.Package,
		SignType: j.SignType, PaySign: j.PaySign}
}

func providerProto(p domain.Provider) paymentv1.Provider {
	switch p {
	case domain.Stripe, "":
		return paymentv1.Provider_PROVIDER_STRIPE
	case domain.Alipay:
		return paymentv1.Provider_PROVIDER_ALIPAY
	case domain.WeChatPay:
		return paymentv1.Provider_PROVIDER_WECHATPAY
	case domain.AppStore:
		return paymentv1.Provider_PROVIDER_APP_STORE
	}
	return paymentv1.Provider_PROVIDER_UNSPECIFIED
}

// RefundProto returns the wire form of a refund.
func RefundProto(r domain.Refund) *paymentv1.Refund {
	return &paymentv1.Refund{
		Id: r.ID, PaymentId: r.PaymentID, Amount: r.Amount, Currency: r.Currency, Status: RefundStatusProto(r.Status),
		Reason: r.Reason, FailureReason: r.FailureReason, StripeRefundId: r.StripeRefund, ProviderRefundId: r.ProviderRefund,
		CreateTime: Timestamp(r.CreatedAt), UpdateTime: Timestamp(r.UpdatedAt), Credit: r.Credit,
	}
}

func EntryProto(e payments.Entry) *paymentv1.Entry {
	return &paymentv1.Entry{
		Seq: e.Seq, Kind: e.Kind, Amount: e.Amount, Balance: e.Balance, Reference: e.Reference,
		CreateTime: Timestamp(e.CreatedAt), Description: e.Description,
	}
}

func BalanceProto(b payments.Balance) *paymentv1.Balance {
	return &paymentv1.Balance{CustomerId: b.Customer, Currency: b.Currency, Balance: b.Balance, Available: b.Available, Held: b.Held,
		Granted: b.Granted, Purchased: b.Purchased, Expiring: b.Expiring, NextExpireTime: Timestamp(b.NextExpiry)}
}

func SpendProto(s domain.Spend) *paymentv1.Spend {
	return &paymentv1.Spend{
		Id: s.ID, CustomerId: s.Customer, Currency: s.Currency, Amount: s.Amount, CapturedAmount: s.CapturedAmount,
		Status: SpendStatusProto(s.Status), Description: s.Description,
		ExpireTime: Timestamp(s.ExpiresAt), CreateTime: Timestamp(s.CreatedAt),
	}
}

func PurposeOf(p paymentv1.Purpose) domain.Purpose {
	switch p {
	case paymentv1.Purpose_PURPOSE_ORDER:
		return domain.Order
	case paymentv1.Purpose_PURPOSE_TOP_UP:
		return domain.TopUp
	case paymentv1.Purpose_PURPOSE_SUBSCRIPTION:
		return domain.SubscriptionPurpose
	}
	return ""
}

func PurposeProto(p domain.Purpose) paymentv1.Purpose {
	switch p {
	case domain.Order:
		return paymentv1.Purpose_PURPOSE_ORDER
	case domain.TopUp:
		return paymentv1.Purpose_PURPOSE_TOP_UP
	case domain.SubscriptionPurpose:
		return paymentv1.Purpose_PURPOSE_SUBSCRIPTION
	}
	return paymentv1.Purpose_PURPOSE_UNSPECIFIED
}

var flows = []struct {
	domain domain.Flow
	proto  paymentv1.Flow
}{
	{domain.IntentFlow, paymentv1.Flow_FLOW_PAYMENT_INTENT},
	{domain.CheckoutFlow, paymentv1.Flow_FLOW_CHECKOUT},
	{domain.AlipayPage, paymentv1.Flow_FLOW_ALIPAY_PAGE},
	{domain.AlipayWap, paymentv1.Flow_FLOW_ALIPAY_WAP},
	{domain.WeChatNative, paymentv1.Flow_FLOW_WECHAT_NATIVE},
	{domain.WeChatH5, paymentv1.Flow_FLOW_WECHAT_H5},
	{domain.WeChatJSAPI, paymentv1.Flow_FLOW_WECHAT_JSAPI},
	{domain.AlipayApp, paymentv1.Flow_FLOW_ALIPAY_APP},
	{domain.WeChatMiniProgram, paymentv1.Flow_FLOW_WECHAT_MINI_PROGRAM},
	{domain.WeChatApp, paymentv1.Flow_FLOW_WECHAT_APP},
	{domain.AppStoreFlow, paymentv1.Flow_FLOW_APP_STORE},
}

// FlowOf maps a flow; unspecified is empty, which the payment's and the
// subscription's defaults fill in, and one unknown to till is invalid.
func FlowOf(f paymentv1.Flow) domain.Flow {
	if f == paymentv1.Flow_FLOW_UNSPECIFIED {
		return ""
	}
	for _, m := range flows {
		if m.proto == f {
			return m.domain
		}
	}
	return domain.Flow(f.String())
}

func FlowProto(f domain.Flow) paymentv1.Flow {
	for _, m := range flows {
		if m.domain == f {
			return m.proto
		}
	}
	return paymentv1.Flow_FLOW_UNSPECIFIED
}

var paymentStatuses = []struct {
	domain domain.Status
	proto  paymentv1.PaymentStatus
}{
	{domain.Pending, paymentv1.PaymentStatus_PAYMENT_STATUS_PENDING},
	{domain.RequiresPayment, paymentv1.PaymentStatus_PAYMENT_STATUS_REQUIRES_PAYMENT},
	{domain.RequiresAction, paymentv1.PaymentStatus_PAYMENT_STATUS_REQUIRES_ACTION},
	{domain.Processing, paymentv1.PaymentStatus_PAYMENT_STATUS_PROCESSING},
	{domain.Succeeded, paymentv1.PaymentStatus_PAYMENT_STATUS_SUCCEEDED},
	{domain.Canceled, paymentv1.PaymentStatus_PAYMENT_STATUS_CANCELED},
}

func StatusOf(s paymentv1.PaymentStatus) domain.Status {
	for _, m := range paymentStatuses {
		if m.proto == s {
			return m.domain
		}
	}
	return ""
}

func StatusProto(s domain.Status) paymentv1.PaymentStatus {
	for _, m := range paymentStatuses {
		if m.domain == s {
			return m.proto
		}
	}
	return paymentv1.PaymentStatus_PAYMENT_STATUS_UNSPECIFIED
}

func RefundStatusProto(s domain.RefundStatus) paymentv1.RefundStatus {
	switch s {
	case domain.RefundPending:
		return paymentv1.RefundStatus_REFUND_STATUS_PENDING
	case domain.RefundSucceeded:
		return paymentv1.RefundStatus_REFUND_STATUS_SUCCEEDED
	case domain.RefundFailed:
		return paymentv1.RefundStatus_REFUND_STATUS_FAILED
	case domain.RefundCanceled:
		return paymentv1.RefundStatus_REFUND_STATUS_CANCELED
	}
	return paymentv1.RefundStatus_REFUND_STATUS_UNSPECIFIED
}

func SpendStatusProto(s domain.SpendStatus) paymentv1.SpendStatus {
	switch s {
	case domain.SpendPosted:
		return paymentv1.SpendStatus_SPEND_STATUS_POSTED
	case domain.SpendHeld:
		return paymentv1.SpendStatus_SPEND_STATUS_HELD
	case domain.SpendCaptured:
		return paymentv1.SpendStatus_SPEND_STATUS_CAPTURED
	case domain.SpendReleased:
		return paymentv1.SpendStatus_SPEND_STATUS_RELEASED
	case domain.SpendExpired:
		return paymentv1.SpendStatus_SPEND_STATUS_EXPIRED
	}
	return paymentv1.SpendStatus_SPEND_STATUS_UNSPECIFIED
}

// PlanProto returns the wire form of a plan.
func PlanProto(p domain.Plan) *paymentv1.Plan {
	out := &paymentv1.Plan{
		Id: p.ID, Name: p.Name, Amount: p.Amount, Currency: p.Currency, Interval: intervalProto(p.Interval),
		IntervalCount: int32(p.IntervalCount), TrialDays: int32(p.TrialDays), UserSelectable: p.UserSelectable,
		StripePriceId: p.StripePrice, Prepaid: p.Prepaid(),
	}
	for _, f := range p.Flows {
		out.Flows = append(out.Flows, FlowProto(f))
	}
	return out
}

func intervalProto(i domain.Interval) paymentv1.Interval {
	switch i {
	case domain.Day:
		return paymentv1.Interval_INTERVAL_DAY
	case domain.Week:
		return paymentv1.Interval_INTERVAL_WEEK
	case domain.Month:
		return paymentv1.Interval_INTERVAL_MONTH
	case domain.Year:
		return paymentv1.Interval_INTERVAL_YEAR
	}
	return paymentv1.Interval_INTERVAL_UNSPECIFIED
}

// SubscriptionProto returns the wire form of a subscription.
func SubscriptionProto(s domain.Subscription) *paymentv1.Subscription {
	out := &paymentv1.Subscription{
		Id: s.ID(), CustomerId: s.Customer, PlanId: s.Plan, Status: subscriptionStatusProto(s.Status),
		Reference: s.Reference, Metadata: s.Metadata, CurrentPeriodStart: Timestamp(s.CurrentPeriodStart),
		CurrentPeriodEnd: Timestamp(s.CurrentPeriodEnd), TrialEnd: Timestamp(s.TrialEnd),
		CancelAtPeriodEnd: s.CancelAtPeriodEnd, CancelTime: Timestamp(s.CanceledAt), ClientSecret: s.ClientSecret,
		CheckoutUrl: s.CheckoutURL, LatestInvoiceId: s.LatestInvoice, StripeSubscriptionId: s.StripeSubscription,
		CreateTime: Timestamp(s.CreatedAt), UpdateTime: Timestamp(s.UpdatedAt), Provider: providerProto(s.Provider),
		ManageUrl: s.ManageURL(), AppStoreOriginalTransactionId: s.AppStoreOriginal,
		Prepaid: s.Prepaid(),
	}
	if s.Payment != nil {
		out.Payment = PaymentProto(*s.Payment)
	}
	return out
}

// InvoiceProto returns the wire form of an invoice.
func InvoiceProto(i domain.Invoice) *paymentv1.Invoice {
	return &paymentv1.Invoice{
		Id: i.ID, SubscriptionId: i.SubscriptionID, PaymentId: i.PaymentID, AmountDue: i.AmountDue,
		AmountPaid: i.AmountPaid, Currency: i.Currency, Status: invoiceStatusProto(i.Status),
		PeriodStart: Timestamp(i.PeriodStart), PeriodEnd: Timestamp(i.PeriodEnd), HostedInvoiceUrl: i.HostedURL,
		AttemptCount: int32(i.AttemptCount), NextAttemptTime: Timestamp(i.NextAttemptAt),
		StripeInvoiceId: i.StripeInvoice, CreateTime: Timestamp(i.CreatedAt), PaidTime: Timestamp(i.PaidAt),
		AppStoreTransactionId: i.AppStoreTransaction,
	}
}

var subscriptionStatuses = []struct {
	domain domain.SubscriptionStatus
	proto  paymentv1.SubscriptionStatus
}{
	{domain.SubPending, paymentv1.SubscriptionStatus_SUBSCRIPTION_STATUS_PENDING},
	{domain.SubIncomplete, paymentv1.SubscriptionStatus_SUBSCRIPTION_STATUS_INCOMPLETE},
	{domain.SubTrialing, paymentv1.SubscriptionStatus_SUBSCRIPTION_STATUS_TRIALING},
	{domain.SubActive, paymentv1.SubscriptionStatus_SUBSCRIPTION_STATUS_ACTIVE},
	{domain.SubPastDue, paymentv1.SubscriptionStatus_SUBSCRIPTION_STATUS_PAST_DUE},
	{domain.SubUnpaid, paymentv1.SubscriptionStatus_SUBSCRIPTION_STATUS_UNPAID},
	{domain.SubCanceled, paymentv1.SubscriptionStatus_SUBSCRIPTION_STATUS_CANCELED},
	{domain.SubIncompleteExpired, paymentv1.SubscriptionStatus_SUBSCRIPTION_STATUS_INCOMPLETE_EXPIRED},
}

func SubscriptionStatusOf(s paymentv1.SubscriptionStatus) domain.SubscriptionStatus {
	for _, m := range subscriptionStatuses {
		if m.proto == s {
			return m.domain
		}
	}
	return ""
}

func subscriptionStatusProto(s domain.SubscriptionStatus) paymentv1.SubscriptionStatus {
	for _, m := range subscriptionStatuses {
		if m.domain == s {
			return m.proto
		}
	}
	return paymentv1.SubscriptionStatus_SUBSCRIPTION_STATUS_UNSPECIFIED
}

func invoiceStatusProto(s domain.InvoiceStatus) paymentv1.InvoiceStatus {
	switch s {
	case domain.InvoiceOpen:
		return paymentv1.InvoiceStatus_INVOICE_STATUS_OPEN
	case domain.InvoicePaid:
		return paymentv1.InvoiceStatus_INVOICE_STATUS_PAID
	case domain.InvoiceVoid:
		return paymentv1.InvoiceStatus_INVOICE_STATUS_VOID
	case domain.InvoiceUncollectible:
		return paymentv1.InvoiceStatus_INVOICE_STATUS_UNCOLLECTIBLE
	}
	return paymentv1.InvoiceStatus_INVOICE_STATUS_UNSPECIFIED
}

// BalancePush returns the push of a change of a customer's credit.
func BalancePush(b payments.Balance, e *payments.Entry) *paymentv1.BalancePush {
	out := &paymentv1.BalancePush{Balance: BalanceProto(b)}
	if e != nil {
		out.Entry = EntryProto(*e)
	}
	return out
}

// PaymentPush returns the push of a payment, without its client secret or
// the signed parameters and orders of WeChat Pay and Alipay.
func PaymentPush(p domain.Payment) *paymentv1.PaymentPush {
	out := PaymentProto(p)
	out.ClientSecret, out.Jsapi, out.OrderString, out.WechatApp = "", nil, "", nil
	return &paymentv1.PaymentPush{Payment: out}
}

// SubscriptionPush returns the push of a subscription, without its client
// secret.
func SubscriptionPush(s domain.Subscription) *paymentv1.SubscriptionPush {
	out := SubscriptionProto(s)
	out.ClientSecret = ""
	return &paymentv1.SubscriptionPush{Subscription: out}
}
