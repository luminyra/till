package rpc

import (
	"context"
	"encoding/base64"
	"strconv"
	"strings"
	"time"

	paymentv1 "github.com/luminyra/till/api/gen/go/till/payment/v1"
	"github.com/luminyra/till/internal/application/payments"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/wire"
	"github.com/luminyra/trans"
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
	Service *payments.Service
	Auth    Auth
}

var _ paymentv1.PaymentServiceServer = (*Payments)(nil)

func (s *Payments) CreatePayment(ctx context.Context, r *paymentv1.CreatePaymentRequest) (*paymentv1.Payment, error) {
	c, err := s.Auth.Caller(ctx)
	if err != nil {
		return nil, err
	}
	p, err := s.Service.CreatePayment(ctx, c, domain.PaymentRequest{
		Customer: r.GetCustomerId(), Purpose: wire.PurposeOf(r.GetPurpose()), Flow: wire.FlowOf(r.GetFlow()),
		Amount: r.GetAmount(), Currency: r.GetCurrency(), Description: r.GetDescription(),
		Reference: r.GetReference(), Metadata: r.GetMetadata(), IdempotencyKey: r.GetIdempotencyKey(),
		SuccessURL: r.GetSuccessUrl(), CancelURL: r.GetCancelUrl(), ReceiptEmail: r.GetReceiptEmail(),
		ClientIP: r.GetClientIp(), PayerOpenID: r.GetPayerOpenid(), Pack: r.GetPack(),
	})
	if err != nil {
		return nil, err
	}
	return wire.PaymentProto(p), nil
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
	return wire.PaymentProto(p), nil
}

func (s *Payments) ListPayments(ctx context.Context, r *paymentv1.ListPaymentsRequest) (*paymentv1.ListPaymentsResponse, error) {
	c, err := s.Auth.Caller(ctx)
	if err != nil {
		return nil, err
	}
	q := payments.PaymentQuery{Customer: r.GetCustomerId(), Status: wire.StatusOf(r.GetStatus()), Limit: pageSize(r.GetPageSize())}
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
		out.Payments[i] = wire.PaymentProto(p)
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
	return wire.PaymentProto(p), nil
}

func (s *Payments) RefundPayment(ctx context.Context, r *paymentv1.RefundPaymentRequest) (*paymentv1.Refund, error) {
	c, err := s.Auth.Caller(ctx)
	if err != nil {
		return nil, err
	}
	refund, err := s.Service.RefundPayment(ctx, c, payments.RefundRequest{
		PaymentID: r.GetPaymentId(), Amount: r.GetAmount(), Reason: r.GetReason(), IdempotencyKey: r.GetIdempotencyKey(),
	})
	if err != nil {
		return nil, err
	}
	return wire.RefundProto(refund), nil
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
		out.Refunds[i] = wire.RefundProto(refund)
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
		out.Flows = append(out.Flows, wire.FlowProto(f))
	}
	return out, nil
}

// Credits implements CreditService.
type Credits struct {
	paymentv1.UnimplementedCreditServiceServer
	Service *payments.Service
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
	return wire.BalanceProto(b), nil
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
		out.Entries[i] = wire.EntryProto(e)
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
	g := payments.GrantRequest{Customer: r.GetCustomerId(), Currency: r.GetCurrency(), Amount: r.GetAmount(),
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
	return wire.BalanceProto(b), nil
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
	sp, err := s.Service.Spend(ctx, c, payments.SpendRequest{
		ID: r.GetId(), Customer: r.GetCustomerId(), Currency: r.GetCurrency(), Amount: r.GetAmount(),
		Hold: r.GetHold(), HoldTimeout: timeout, Description: r.GetDescription(),
	})
	if err != nil {
		return nil, err
	}
	return wire.SpendProto(sp), nil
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
	return wire.SpendProto(sp), nil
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
	return wire.SpendProto(sp), nil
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
	return wire.SpendProto(sp), nil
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
	return wire.SpendProto(sp), nil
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
