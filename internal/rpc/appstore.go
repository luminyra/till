package rpc

import (
	"context"

	paymentv1 "github.com/luminyra/till/api/gen/go/till/payment/v1"
	"github.com/luminyra/till/internal/appstore"
	"github.com/luminyra/till/internal/service"
)

// AppStore implements AppStoreService.
type AppStore struct {
	paymentv1.UnimplementedAppStoreServiceServer
	Service *service.Service
	Auth    Auth
}

var _ paymentv1.AppStoreServiceServer = (*AppStore)(nil)

func (s *AppStore) GetAppStoreAccount(ctx context.Context, r *paymentv1.GetAppStoreAccountRequest) (*paymentv1.AppStoreAccount, error) {
	c, err := s.Auth.Caller(ctx)
	if err != nil {
		return nil, err
	}
	a, err := s.Service.AppStoreAccount(ctx, c, r.GetCustomerId())
	if err != nil {
		return nil, err
	}
	out := &paymentv1.AppStoreAccount{AppAccountToken: a.Token, OpenSubscriptionId: a.OpenSubscription,
		Environment: paymentv1.AppStoreEnvironment_APP_STORE_ENVIRONMENT_PRODUCTION}
	if a.Environment == appstore.Sandbox {
		out.Environment = paymentv1.AppStoreEnvironment_APP_STORE_ENVIRONMENT_SANDBOX
	}
	for _, p := range a.Packs {
		for _, id := range p.AppStoreProducts {
			out.Products = append(out.Products, &paymentv1.AppStoreProduct{ProductId: id, Pack: p.ID, Credit: p.Credit, CreditCurrency: p.CreditCurrency, Name: p.Name})
		}
	}
	for _, p := range a.Plans {
		for _, id := range p.AppStoreProducts {
			out.Products = append(out.Products, &paymentv1.AppStoreProduct{ProductId: id, PlanId: p.ID, Name: p.Name})
		}
	}
	return out, nil
}

func (s *AppStore) SubmitAppStoreTransaction(ctx context.Context, r *paymentv1.SubmitAppStoreTransactionRequest) (*paymentv1.SubmitAppStoreTransactionResponse, error) {
	c, err := s.Auth.Caller(ctx)
	if err != nil {
		return nil, err
	}
	got, err := s.Service.SubmitAppStoreTransaction(ctx, c, r.GetCustomerId(), r.GetSignedTransaction())
	if err != nil {
		return nil, err
	}
	out := &paymentv1.SubmitAppStoreTransactionResponse{}
	if got.Payment != nil {
		out.Payment = PaymentProto(*got.Payment)
	}
	if got.Subscription != nil {
		out.Subscription = SubscriptionProto(*got.Subscription)
	}
	return out, nil
}
