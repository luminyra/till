package till

import (
	"context"
	"errors"
	"strings"
	"time"

	paymentv1 "github.com/luminyra/till/api/gen/go/till/payment/v1"
)

// WaitPayment reads an existing payment until it succeeds or is canceled.
// Complete any required customer action separately. Canceling ctx only stops
// the reads. A zero interval means two seconds. Without a deadline the wait
// is limited to five minutes.
func (c *Client) WaitPayment(ctx context.Context, id string, interval time.Duration) (*paymentv1.Payment, error) {
	if strings.TrimSpace(id) == "" || interval < 0 {
		return nil, errors.New("till: invalid payment ID or interval")
	}
	if interval == 0 {
		interval = 2 * time.Second
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		p, err := c.Payments.GetPayment(ctx, &paymentv1.GetPaymentRequest{Id: id})
		if err != nil {
			return nil, err
		}
		if p.GetId() != id {
			return nil, errors.New("till: mismatched payment ID")
		}
		switch p.GetStatus() {
		case paymentv1.PaymentStatus_PAYMENT_STATUS_SUCCEEDED, paymentv1.PaymentStatus_PAYMENT_STATUS_CANCELED:
			return p, nil
		case paymentv1.PaymentStatus_PAYMENT_STATUS_PENDING, paymentv1.PaymentStatus_PAYMENT_STATUS_REQUIRES_PAYMENT,
			paymentv1.PaymentStatus_PAYMENT_STATUS_REQUIRES_ACTION, paymentv1.PaymentStatus_PAYMENT_STATUS_PROCESSING:
		default:
			return nil, errors.New("till: unrecognized payment status")
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(interval):
		}
	}
}
