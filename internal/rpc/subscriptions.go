package rpc

import (
	"context"

	paymentv1 "github.com/luminyra/till/api/gen/go/till/payment/v1"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/service"
	"github.com/luminyra/till/internal/store"
)

// Subscriptions implements SubscriptionService.
type Subscriptions struct {
	paymentv1.UnimplementedSubscriptionServiceServer
	Service *service.Service
	Auth    Auth
}

var _ paymentv1.SubscriptionServiceServer = (*Subscriptions)(nil)

func (s *Subscriptions) ListPlans(ctx context.Context, _ *paymentv1.ListPlansRequest) (*paymentv1.ListPlansResponse, error) {
	c, err := s.Auth.Caller(ctx)
	if err != nil {
		return nil, err
	}
	plans, err := s.Service.Plans(ctx, c)
	if err != nil {
		return nil, err
	}
	out := &paymentv1.ListPlansResponse{Plans: make([]*paymentv1.Plan, len(plans))}
	for i, p := range plans {
		out.Plans[i] = PlanProto(p)
	}
	return out, nil
}

func (s *Subscriptions) CreateSubscription(ctx context.Context, r *paymentv1.CreateSubscriptionRequest) (*paymentv1.Subscription, error) {
	c, err := s.Auth.Caller(ctx)
	if err != nil {
		return nil, err
	}
	sub, err := s.Service.CreateSubscription(ctx, c, domain.SubscriptionRequest{
		Customer: r.GetCustomerId(), Plan: r.GetPlanId(), Flow: flowOf(r.GetFlow()), Reference: r.GetReference(),
		Metadata: r.GetMetadata(), IdempotencyKey: r.GetIdempotencyKey(), SuccessURL: r.GetSuccessUrl(),
		CancelURL: r.GetCancelUrl(), TrialDays: int(r.GetTrialDays()),
	})
	if err != nil {
		return nil, err
	}
	return SubscriptionProto(sub), nil
}

func (s *Subscriptions) GetSubscription(ctx context.Context, r *paymentv1.GetSubscriptionRequest) (*paymentv1.Subscription, error) {
	c, err := s.Auth.Caller(ctx)
	if err != nil {
		return nil, err
	}
	sub, err := s.Service.Subscription(ctx, c, r.GetId())
	if err != nil {
		return nil, err
	}
	return SubscriptionProto(sub), nil
}

func (s *Subscriptions) ListSubscriptions(ctx context.Context, r *paymentv1.ListSubscriptionsRequest) (*paymentv1.ListSubscriptionsResponse, error) {
	c, err := s.Auth.Caller(ctx)
	if err != nil {
		return nil, err
	}
	q := store.SubscriptionQuery{Customer: r.GetCustomerId(), Status: subscriptionStatusOf(r.GetStatus()), Limit: pageSize(r.GetPageSize())}
	if token := r.GetPageToken(); token != "" {
		if q.BeforeTime, q.BeforeID, err = decodePaymentToken(token); err != nil {
			return nil, err
		}
	}
	subs, err := s.Service.ListSubscriptions(ctx, c, q)
	if err != nil {
		return nil, err
	}
	out := &paymentv1.ListSubscriptionsResponse{Subscriptions: make([]*paymentv1.Subscription, len(subs))}
	for i, sub := range subs {
		out.Subscriptions[i] = SubscriptionProto(sub)
	}
	if len(subs) == q.Limit {
		last := subs[len(subs)-1]
		out.NextPageToken = encodePaymentToken(last.CreatedAt, last.ID())
	}
	return out, nil
}

func (s *Subscriptions) ChangeSubscription(ctx context.Context, r *paymentv1.ChangeSubscriptionRequest) (*paymentv1.Subscription, error) {
	c, err := s.Auth.Caller(ctx)
	if err != nil {
		return nil, err
	}
	sub, err := s.Service.ChangeSubscription(ctx, c, r.GetId(), r.GetPlanId(), r.GetIdempotencyKey())
	if err != nil {
		return nil, err
	}
	return SubscriptionProto(sub), nil
}

func (s *Subscriptions) CancelSubscription(ctx context.Context, r *paymentv1.CancelSubscriptionRequest) (*paymentv1.Subscription, error) {
	c, err := s.Auth.Caller(ctx)
	if err != nil {
		return nil, err
	}
	sub, err := s.Service.CancelSubscription(ctx, c, r.GetId(), r.GetAtPeriodEnd())
	if err != nil {
		return nil, err
	}
	return SubscriptionProto(sub), nil
}

func (s *Subscriptions) ResumeSubscription(ctx context.Context, r *paymentv1.ResumeSubscriptionRequest) (*paymentv1.Subscription, error) {
	c, err := s.Auth.Caller(ctx)
	if err != nil {
		return nil, err
	}
	sub, err := s.Service.ResumeSubscription(ctx, c, r.GetId())
	if err != nil {
		return nil, err
	}
	return SubscriptionProto(sub), nil
}

func (s *Subscriptions) ListInvoices(ctx context.Context, r *paymentv1.ListInvoicesRequest) (*paymentv1.ListInvoicesResponse, error) {
	c, err := s.Auth.Caller(ctx)
	if err != nil {
		return nil, err
	}
	q := store.InvoiceQuery{Subscription: r.GetSubscriptionId(), Limit: pageSize(r.GetPageSize())}
	if token := r.GetPageToken(); token != "" {
		if q.BeforeTime, q.BeforeID, err = decodePaymentToken(token); err != nil {
			return nil, err
		}
	}
	invoices, err := s.Service.ListInvoices(ctx, c, q)
	if err != nil {
		return nil, err
	}
	out := &paymentv1.ListInvoicesResponse{Invoices: make([]*paymentv1.Invoice, len(invoices))}
	for i, inv := range invoices {
		out.Invoices[i] = InvoiceProto(inv)
	}
	if len(invoices) == q.Limit {
		last := invoices[len(invoices)-1]
		out.NextPageToken = encodePaymentToken(last.CreatedAt, last.ID)
	}
	return out, nil
}

// PlanProto returns the wire form of a plan.
func PlanProto(p domain.Plan) *paymentv1.Plan {
	return &paymentv1.Plan{
		Id: p.ID, Name: p.Name, Amount: p.Amount, Currency: p.Currency, Interval: intervalProto(p.Interval),
		IntervalCount: int32(p.IntervalCount), TrialDays: int32(p.TrialDays), UserSelectable: p.UserSelectable,
		StripePriceId: p.StripePrice,
	}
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
	return &paymentv1.Subscription{
		Id: s.ID(), CustomerId: s.Customer, PlanId: s.Plan, Status: subscriptionStatusProto(s.Status),
		Reference: s.Reference, Metadata: s.Metadata, CurrentPeriodStart: timestamp(s.CurrentPeriodStart),
		CurrentPeriodEnd: timestamp(s.CurrentPeriodEnd), TrialEnd: timestamp(s.TrialEnd),
		CancelAtPeriodEnd: s.CancelAtPeriodEnd, CancelTime: timestamp(s.CanceledAt), ClientSecret: s.ClientSecret,
		CheckoutUrl: s.CheckoutURL, LatestInvoiceId: s.LatestInvoice, StripeSubscriptionId: s.StripeSubscription,
		CreateTime: timestamp(s.CreatedAt), UpdateTime: timestamp(s.UpdatedAt), Provider: providerProto(s.Provider),
		ManageUrl: s.ManageURL(), AppStoreOriginalTransactionId: s.AppStoreOriginal,
	}
}

// InvoiceProto returns the wire form of an invoice.
func InvoiceProto(i domain.Invoice) *paymentv1.Invoice {
	return &paymentv1.Invoice{
		Id: i.ID, SubscriptionId: i.SubscriptionID, PaymentId: i.PaymentID, AmountDue: i.AmountDue,
		AmountPaid: i.AmountPaid, Currency: i.Currency, Status: invoiceStatusProto(i.Status),
		PeriodStart: timestamp(i.PeriodStart), PeriodEnd: timestamp(i.PeriodEnd), HostedInvoiceUrl: i.HostedURL,
		AttemptCount: int32(i.AttemptCount), NextAttemptTime: timestamp(i.NextAttemptAt),
		StripeInvoiceId: i.StripeInvoice, CreateTime: timestamp(i.CreatedAt), PaidTime: timestamp(i.PaidAt),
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

func subscriptionStatusOf(s paymentv1.SubscriptionStatus) domain.SubscriptionStatus {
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
func BalancePush(b service.Balance, e *service.Entry) *paymentv1.BalancePush {
	out := &paymentv1.BalancePush{Balance: balanceProto(b)}
	if e != nil {
		out.Entry = entryProto(*e)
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
