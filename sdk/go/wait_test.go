package till_test

import (
	"context"
	"errors"
	"testing"
	"time"

	paymentv1 "github.com/luminyra/till/api/gen/go/till/payment/v1"
	"github.com/luminyra/till/sdk/go"
	"google.golang.org/grpc"
)

type paymentReader struct {
	paymentv1.PaymentServiceClient
	reads  int
	result *paymentv1.Payment
	cancel context.CancelFunc
}

func (r *paymentReader) GetPayment(ctx context.Context, in *paymentv1.GetPaymentRequest, _ ...grpc.CallOption) (*paymentv1.Payment, error) {
	if _, ok := ctx.Deadline(); !ok {
		return nil, errors.New("unbounded read")
	}
	r.reads++
	if r.cancel != nil {
		r.cancel()
	}
	if r.reads == 1 {
		return &paymentv1.Payment{Id: in.Id, Status: paymentv1.PaymentStatus_PAYMENT_STATUS_PROCESSING}, nil
	}
	return r.result, nil
}
func TestWaitPayment(t *testing.T) {
	for _, s := range []paymentv1.PaymentStatus{paymentv1.PaymentStatus_PAYMENT_STATUS_SUCCEEDED, paymentv1.PaymentStatus_PAYMENT_STATUS_CANCELED} {
		r := &paymentReader{result: &paymentv1.Payment{Id: "p", Status: s}}
		p, err := (&till.Client{Payments: r}).WaitPayment(t.Context(), "p", time.Millisecond)
		if err != nil || p != r.result || r.reads != 2 {
			t.Fatal(p, err, r.reads)
		}
	}
	for _, p := range []*paymentv1.Payment{{Id: "p", Status: 99}, {Id: "other", Status: paymentv1.PaymentStatus_PAYMENT_STATUS_SUCCEEDED}} {
		if _, err := (&till.Client{Payments: &paymentReader{result: p}}).WaitPayment(t.Context(), "p", time.Millisecond); err == nil {
			t.Fatal("invalid response accepted")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := &paymentReader{cancel: cancel}
	if _, err := (&till.Client{Payments: r}).WaitPayment(ctx, "p", time.Hour); !errors.Is(err, context.Canceled) || r.reads != 1 {
		t.Fatal(err, r.reads)
	}
}
