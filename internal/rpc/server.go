package rpc

import (
	"context"
	"encoding/base64"
	"strconv"
	"strings"
	"time"

	paymentv1 "github.com/luminyra/till/api/gen/go/till/payment/v1"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/service"
	"github.com/luminyra/till/internal/store"
	"github.com/luminyra/trans"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Page sizes.
const (
	defaultPageSize = 50
	maxPageSize     = 500
)

var errPageToken = ErrorDomain.Error(trans.InvalidArgument, "TILL_INVALID_PAGE_TOKEN", "page_token is not one that till gave.")

func pageSize(n int32) int {
	if n <= 0 {
		return defaultPageSize
	}
	return min(int(n), maxPageSize)
}

// Payments implements PaymentService.
type Payments struct {
	paymentv1.UnimplementedPaymentServiceServer
	Service *service.Service
	Auth    Auth
}

var _ paymentv1.PaymentServiceServer = (*Payments)(nil)

func (s *Payments) CreatePayment(ctx context.Context, r *paymentv1.CreatePaymentRequest) (*paymentv1.Payment, error) {
	c, err := s.Auth.Caller(ctx)
	if err != nil {
		return nil, err
	}
	p, err := s.Service.CreatePayment(ctx, c, domain.PaymentRequest{
		Customer: r.GetCustomerId(), Purpose: purposeOf(r.GetPurpose()), Flow: flowOf(r.GetFlow()),
		Amount: r.GetAmount(), Currency: r.GetCurrency(), Description: r.GetDescription(),
		Reference: r.GetReference(), Metadata: r.GetMetadata(), IdempotencyKey: r.GetIdempotencyKey(),
		SuccessURL: r.GetSuccessUrl(), CancelURL: r.GetCancelUrl(), ReceiptEmail: r.GetReceiptEmail(),
		ClientIP: r.GetClientIp(), PayerOpenID: r.GetPayerOpenid(), Pack: r.GetPack(),
	})
	if err != nil {
		return nil, err
	}
	return PaymentProto(p), nil
}

func (s *Payments) GetPayment(ctx context.Context, r *paymentv1.GetPaymentRequest) (*paymentv1.Payment, error) {
	c, err := s.Auth.Caller(ctx)
	if err != nil {
		return nil, err
	}
	p, err := s.Service.Payment(ctx, c, r.GetId())
	if err != nil {
		return nil, err
	}
	return PaymentProto(p), nil
}

func (s *Payments) ListPayments(ctx context.Context, r *paymentv1.ListPaymentsRequest) (*paymentv1.ListPaymentsResponse, error) {
	c, err := s.Auth.Caller(ctx)
	if err != nil {
		return nil, err
	}
	q := store.PaymentQuery{Customer: r.GetCustomerId(), Status: statusOf(r.GetStatus()), Limit: pageSize(r.GetPageSize())}
	if token := r.GetPageToken(); token != "" {
		if q.BeforeTime, q.BeforeID, err = decodePaymentToken(token); err != nil {
			return nil, err
		}
	}
	payments, err := s.Service.ListPayments(ctx, c, q)
	if err != nil {
		return nil, err
	}
	out := &paymentv1.ListPaymentsResponse{Payments: make([]*paymentv1.Payment, len(payments))}
	for i, p := range payments {
		out.Payments[i] = PaymentProto(p)
	}
	if len(payments) == q.Limit {
		last := payments[len(payments)-1]
		out.NextPageToken = encodePaymentToken(last.CreatedAt, last.ID())
	}
	return out, nil
}

func (s *Payments) CancelPayment(ctx context.Context, r *paymentv1.CancelPaymentRequest) (*paymentv1.Payment, error) {
	c, err := s.Auth.Caller(ctx)
	if err != nil {
		return nil, err
	}
	p, err := s.Service.CancelPayment(ctx, c, r.GetId())
	if err != nil {
		return nil, err
	}
	return PaymentProto(p), nil
}

func (s *Payments) RefundPayment(ctx context.Context, r *paymentv1.RefundPaymentRequest) (*paymentv1.Refund, error) {
	c, err := s.Auth.Caller(ctx)
	if err != nil {
		return nil, err
	}
	refund, err := s.Service.RefundPayment(ctx, c, service.RefundRequest{
		PaymentID: r.GetPaymentId(), Amount: r.GetAmount(), Reason: r.GetReason(), IdempotencyKey: r.GetIdempotencyKey(),
	})
	if err != nil {
		return nil, err
	}
	return RefundProto(refund), nil
}

func (s *Payments) ListRefunds(ctx context.Context, r *paymentv1.ListRefundsRequest) (*paymentv1.ListRefundsResponse, error) {
	c, err := s.Auth.Caller(ctx)
	if err != nil {
		return nil, err
	}
	refunds, err := s.Service.Refunds(ctx, c, r.GetPaymentId())
	if err != nil {
		return nil, err
	}
	out := &paymentv1.ListRefundsResponse{Refunds: make([]*paymentv1.Refund, len(refunds))}
	for i, refund := range refunds {
		out.Refunds[i] = RefundProto(refund)
	}
	return out, nil
}

func (s *Payments) ListPacks(ctx context.Context, _ *paymentv1.ListPacksRequest) (*paymentv1.ListPacksResponse, error) {
	c, err := s.Auth.Caller(ctx)
	if err != nil {
		return nil, err
	}
	packs, flows := s.Service.Packs(ctx, c)
	out := &paymentv1.ListPacksResponse{Packs: make([]*paymentv1.Pack, len(packs))}
	for i, p := range packs {
		out.Packs[i] = &paymentv1.Pack{Id: p.ID, Name: p.Name, Amount: p.Amount, Currency: p.Currency, Credit: p.Credit,
			CreditCurrency: p.CreditCurrency, UserSelectable: p.UserSelectable}
	}
	for _, f := range flows {
		out.Flows = append(out.Flows, flowProto(f))
	}
	return out, nil
}

// Credits implements CreditService.
type Credits struct {
	paymentv1.UnimplementedCreditServiceServer
	Service *service.Service
	Auth    Auth
}

var _ paymentv1.CreditServiceServer = (*Credits)(nil)

func (s *Credits) GetBalance(ctx context.Context, r *paymentv1.GetBalanceRequest) (*paymentv1.Balance, error) {
	c, err := s.Auth.Caller(ctx)
	if err != nil {
		return nil, err
	}
	b, err := s.Service.Balance(ctx, c, r.GetCustomerId(), r.GetCurrency())
	if err != nil {
		return nil, err
	}
	return balanceProto(b), nil
}

func (s *Credits) ListEntries(ctx context.Context, r *paymentv1.ListEntriesRequest) (*paymentv1.ListEntriesResponse, error) {
	c, err := s.Auth.Caller(ctx)
	if err != nil {
		return nil, err
	}
	var before int64
	if token := r.GetPageToken(); token != "" {
		if before, err = strconv.ParseInt(token, 10, 64); err != nil || before <= 0 {
			return nil, errPageToken
		}
	}
	limit := pageSize(r.GetPageSize())
	entries, err := s.Service.Entries(ctx, c, r.GetCustomerId(), r.GetCurrency(), before, limit)
	if err != nil {
		return nil, err
	}
	out := &paymentv1.ListEntriesResponse{Entries: make([]*paymentv1.Entry, len(entries))}
	for i, e := range entries {
		out.Entries[i] = entryProto(e)
	}
	if len(entries) == limit {
		out.NextPageToken = strconv.FormatInt(entries[len(entries)-1].Seq, 10)
	}
	return out, nil
}

func (s *Credits) GrantCredit(ctx context.Context, r *paymentv1.GrantCreditRequest) (*paymentv1.Balance, error) {
	c, err := s.Auth.Caller(ctx)
	if err != nil {
		return nil, err
	}
	g := service.GrantRequest{Customer: r.GetCustomerId(), Currency: r.GetCurrency(), Amount: r.GetAmount(),
		Key: r.GetIdempotencyKey(), Reason: r.GetReason(), Purchased: r.GetPurchased()}
	if r.GetExpireTime() != nil {
		if err := r.GetExpireTime().CheckValid(); err != nil {
			return nil, domain.Fail(domain.ErrInvalid, "expire_time is not a valid time.", "expire_time: %v", err)
		}
		g.ExpiresAt = r.GetExpireTime().AsTime()
	}
	b, err := s.Service.Grant(ctx, c, g)
	if err != nil {
		return nil, err
	}
	return balanceProto(b), nil
}

func (s *Credits) SpendCredit(ctx context.Context, r *paymentv1.SpendCreditRequest) (*paymentv1.Spend, error) {
	c, err := s.Auth.Caller(ctx)
	if err != nil {
		return nil, err
	}
	var timeout time.Duration
	if d := r.GetHoldTimeout(); d != nil {
		if err := d.CheckValid(); err != nil {
			return nil, ErrorDomain.Error(trans.InvalidArgument, "TILL_INVALID_ARGUMENT", "hold_timeout is not a valid duration.")
		}
		timeout = d.AsDuration()
	}
	sp, err := s.Service.Spend(ctx, c, service.SpendRequest{
		ID: r.GetId(), Customer: r.GetCustomerId(), Currency: r.GetCurrency(), Amount: r.GetAmount(),
		Hold: r.GetHold(), HoldTimeout: timeout, Description: r.GetDescription(),
	})
	if err != nil {
		return nil, err
	}
	return spendProto(sp), nil
}

func (s *Credits) GetSpend(ctx context.Context, r *paymentv1.GetSpendRequest) (*paymentv1.Spend, error) {
	c, err := s.Auth.Caller(ctx)
	if err != nil {
		return nil, err
	}
	sp, err := s.Service.GetSpend(ctx, c, r.GetId())
	if err != nil {
		return nil, err
	}
	return spendProto(sp), nil
}

func (s *Credits) SettleSpend(ctx context.Context, r *paymentv1.SettleSpendRequest) (*paymentv1.Spend, error) {
	c, err := s.Auth.Caller(ctx)
	if err != nil {
		return nil, err
	}
	if r.Amount == nil {
		return nil, ErrorDomain.Error(trans.InvalidArgument, "TILL_INVALID_ARGUMENT", "amount is required; 0 returns the whole hold.")
	}
	sp, err := s.Service.SettleSpend(ctx, c, r.GetId(), r.GetAmount())
	if err != nil {
		return nil, err
	}
	return spendProto(sp), nil
}

func (s *Credits) CaptureSpend(ctx context.Context, r *paymentv1.CaptureSpendRequest) (*paymentv1.Spend, error) {
	c, err := s.Auth.Caller(ctx)
	if err != nil {
		return nil, err
	}
	sp, err := s.Service.CaptureSpend(ctx, c, r.GetId(), r.GetAmount())
	if err != nil {
		return nil, err
	}
	return spendProto(sp), nil
}

func (s *Credits) ReleaseSpend(ctx context.Context, r *paymentv1.ReleaseSpendRequest) (*paymentv1.Spend, error) {
	c, err := s.Auth.Caller(ctx)
	if err != nil {
		return nil, err
	}
	sp, err := s.Service.ReleaseSpend(ctx, c, r.GetId())
	if err != nil {
		return nil, err
	}
	return spendProto(sp), nil
}

// encodePaymentToken continues a list after the payment created at t with
// ID id.
func encodePaymentToken(t time.Time, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(t.UnixMicro(), 10) + "|" + id))
}

func decodePaymentToken(token string) (time.Time, string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return time.Time{}, "", errPageToken
	}
	micros, id, ok := strings.Cut(string(raw), "|")
	n, err := strconv.ParseInt(micros, 10, 64)
	if !ok || err != nil || id == "" {
		return time.Time{}, "", errPageToken
	}
	return time.UnixMicro(n).UTC(), id, nil
}

func timestamp(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}
	return timestamppb.New(t)
}

// PaymentProto returns the wire form of a payment.
func PaymentProto(p domain.Payment) *paymentv1.Payment {
	return &paymentv1.Payment{
		Id: p.ID(), CustomerId: p.Customer, Purpose: purposeProto(p.Purpose), Flow: flowProto(p.Flow),
		Amount: p.Amount, Currency: p.Currency, Status: statusProto(p.Status), Description: p.Description,
		Reference: p.Reference, Metadata: p.Metadata, ClientSecret: p.ClientSecret, CheckoutUrl: p.CheckoutURL,
		StripePaymentIntentId: p.StripePaymentIntent, StripeCheckoutSessionId: p.StripeCheckoutSession,
		AmountRefunded: p.AmountRefunded, Fee: p.Fee, FailureCode: p.FailureCode, FailureMessage: p.FailureMessage,
		Disputed: p.Disputed, CreateTime: timestamp(p.CreatedAt), UpdateTime: timestamp(p.UpdatedAt),
		SucceedTime: timestamp(p.SucceededAt), Provider: providerProto(p.Provider), ProviderTradeId: p.ProviderTrade,
		RedirectUrl: p.RedirectURL, CodeUrl: p.CodeURL, Jsapi: jsapiProto(p.JSAPI), ExpireTime: timestamp(p.ExpiresAt),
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
		Id: r.ID, PaymentId: r.PaymentID, Amount: r.Amount, Currency: r.Currency, Status: refundStatusProto(r.Status),
		Reason: r.Reason, FailureReason: r.FailureReason, StripeRefundId: r.StripeRefund, ProviderRefundId: r.ProviderRefund,
		CreateTime: timestamp(r.CreatedAt), UpdateTime: timestamp(r.UpdatedAt), Credit: r.Credit,
	}
}

func entryProto(e service.Entry) *paymentv1.Entry {
	return &paymentv1.Entry{
		Seq: e.Seq, Kind: e.Kind, Amount: e.Amount, Balance: e.Balance, Reference: e.Reference,
		CreateTime: timestamp(e.CreatedAt), Description: e.Description,
	}
}

func balanceProto(b service.Balance) *paymentv1.Balance {
	return &paymentv1.Balance{CustomerId: b.Customer, Currency: b.Currency, Balance: b.Balance, Available: b.Available, Held: b.Held,
		Granted: b.Granted, Purchased: b.Purchased, Expiring: b.Expiring, NextExpireTime: timestamp(b.NextExpiry)}
}

func spendProto(s domain.Spend) *paymentv1.Spend {
	return &paymentv1.Spend{
		Id: s.ID, CustomerId: s.Customer, Currency: s.Currency, Amount: s.Amount, CapturedAmount: s.CapturedAmount,
		Status: spendStatusProto(s.Status), Description: s.Description,
		ExpireTime: timestamp(s.ExpiresAt), CreateTime: timestamp(s.CreatedAt),
	}
}

func purposeOf(p paymentv1.Purpose) domain.Purpose {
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

func purposeProto(p domain.Purpose) paymentv1.Purpose {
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

// flowOf maps a flow; unspecified is empty, which the payment's and the
// subscription's defaults fill in, and one unknown to till is invalid.
func flowOf(f paymentv1.Flow) domain.Flow {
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

func flowProto(f domain.Flow) paymentv1.Flow {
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

func statusOf(s paymentv1.PaymentStatus) domain.Status {
	for _, m := range paymentStatuses {
		if m.proto == s {
			return m.domain
		}
	}
	return ""
}

func statusProto(s domain.Status) paymentv1.PaymentStatus {
	for _, m := range paymentStatuses {
		if m.domain == s {
			return m.proto
		}
	}
	return paymentv1.PaymentStatus_PAYMENT_STATUS_UNSPECIFIED
}

func refundStatusProto(s domain.RefundStatus) paymentv1.RefundStatus {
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

func spendStatusProto(s domain.SpendStatus) paymentv1.SpendStatus {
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
