package rpc

import (
	"context"

	paymentv1 "github.com/luminyra/till/api/gen/go/till/payment/v1"
	"github.com/luminyra/till/internal/application/payments"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/wire"
)

// Subscriptions implements SubscriptionService.
type Subscriptions struct {
	paymentv1.UnimplementedSubscriptionServiceServer
	Service *payments.Service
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
		out.Plans[i] = wire.PlanProto(p)
	}
	return out, nil
}

func (s *Subscriptions) CreateSubscription(ctx context.Context, r *paymentv1.CreateSubscriptionRequest) (*paymentv1.Subscription, error) {
	c, err := s.Auth.Caller(ctx)
	if err != nil {
		return nil, err
	}
	sub, err := s.Service.CreateSubscription(ctx, c, domain.SubscriptionRequest{
		Customer: r.GetCustomerId(), Plan: r.GetPlanId(), Flow: wire.FlowOf(r.GetFlow()), Reference: r.GetReference(),
		Metadata: r.GetMetadata(), IdempotencyKey: r.GetIdempotencyKey(), SuccessURL: r.GetSuccessUrl(),
		CancelURL: r.GetCancelUrl(), TrialDays: int(r.GetTrialDays()),
		ClientIP: r.GetClientIp(), PayerOpenID: r.GetPayerOpenid(),
	})
	if err != nil {
		return nil, err
	}
	return wire.SubscriptionProto(sub), nil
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
	return wire.SubscriptionProto(sub), nil
}

func (s *Subscriptions) ListSubscriptions(ctx context.Context, r *paymentv1.ListSubscriptionsRequest) (*paymentv1.ListSubscriptionsResponse, error) {
	c, err := s.Auth.Caller(ctx)
	if err != nil {
		return nil, err
	}
	q := payments.SubscriptionQuery{Customer: r.GetCustomerId(), Status: wire.SubscriptionStatusOf(r.GetStatus()), Limit: pageSize(r.GetPageSize())}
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
		out.Subscriptions[i] = wire.SubscriptionProto(sub)
	}
	if len(subs) == q.Limit {
		last := subs[len(subs)-1]
		out.NextPageToken = encodePaymentToken(last.CreatedAt, last.ID())
	}
	return out, nil
}

func (s *Subscriptions) PaySubscription(ctx context.Context, r *paymentv1.PaySubscriptionRequest) (*paymentv1.Subscription, error) {
	c, err := s.Auth.Caller(ctx)
	if err != nil {
		return nil, err
	}
	sub, err := s.Service.PaySubscription(ctx, c, r.GetId(), domain.PeriodRequest{Plan: r.GetPlanId(), Flow: wire.FlowOf(r.GetFlow()),
		IdempotencyKey: r.GetIdempotencyKey(), SuccessURL: r.GetSuccessUrl(), CancelURL: r.GetCancelUrl(), ClientIP: r.GetClientIp(), PayerOpenID: r.GetPayerOpenid()})
	if err != nil {
		return nil, err
	}
	return wire.SubscriptionProto(sub), nil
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
	return wire.SubscriptionProto(sub), nil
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
	return wire.SubscriptionProto(sub), nil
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
	return wire.SubscriptionProto(sub), nil
}

func (s *Subscriptions) ListInvoices(ctx context.Context, r *paymentv1.ListInvoicesRequest) (*paymentv1.ListInvoicesResponse, error) {
	c, err := s.Auth.Caller(ctx)
	if err != nil {
		return nil, err
	}
	q := payments.InvoiceQuery{Subscription: r.GetSubscriptionId(), Limit: pageSize(r.GetPageSize())}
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
		out.Invoices[i] = wire.InvoiceProto(inv)
	}
	if len(invoices) == q.Limit {
		last := invoices[len(invoices)-1]
		out.NextPageToken = encodePaymentToken(last.CreatedAt, last.ID)
	}
	return out, nil
}
