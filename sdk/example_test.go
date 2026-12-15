package till_test

import (
	"context"
	"log"
	"net/http"

	"github.com/luminyra/till/api/event"
	paymentv1 "github.com/luminyra/till/api/gen/go/till/payment/v1"
	till "github.com/luminyra/till/sdk"
)

func ExampleDial() {
	client, err := till.Dial(till.ClientConfig{Address: "till.internal:9090", Key: "till_sk_...", Insecure: true})
	if err != nil {
		log.Print(err)
		return
	}
	defer client.Close()
	ctx := context.Background()
	// Charge an order: hand ClientSecret to Stripe.js in the browser. The
	// key makes a retry return the same payment.
	p, err := client.Payments.CreatePayment(ctx, &paymentv1.CreatePaymentRequest{
		CustomerId: "user-42", Purpose: paymentv1.Purpose_PURPOSE_ORDER,
		Amount: 1999, Currency: "USD", IdempotencyKey: "order-1001",
	})
	if err != nil {
		log.Print(err)
		return
	}
	log.Print(p.GetId(), p.GetClientSecret())
}

func ExampleClient_credit() {
	client, err := till.Dial(till.ClientConfig{Address: "till.internal:9090", Key: "till_sk_..."})
	if err != nil {
		log.Print(err)
		return
	}
	ctx := context.Background()
	// Hold credit for a job, then take what it used.
	if _, err := client.Credits.SpendCredit(ctx, &paymentv1.SpendCreditRequest{
		Id: "job-7", CustomerId: "user-42", Currency: "USD", Amount: 500, Hold: true,
	}); err != nil {
		log.Print(err) // TILL_INSUFFICIENT_CREDIT when the customer has too little
		return
	}
	if _, err := client.Credits.CaptureSpend(ctx, &paymentv1.CaptureSpendRequest{Id: "job-7", Amount: 320}); err != nil {
		log.Print(err)
	}
}

func ExampleWebhook() {
	handler, err := till.Webhook{
		PaymentSucceeded: func(_ context.Context, m event.Message[event.PaymentData]) error {
			log.Printf("ship the order of payment %s (%s)", m.Data.Payment.ID, m.Data.Payment.Reference)
			return nil
		},
		Refund: func(_ context.Context, m event.Message[event.RefundData]) error {
			log.Printf("%s: %d %s", m.Type, m.Data.Refund.Amount, m.Data.Refund.Currency)
			return nil
		},
		Secrets: []string{"whsec_c2VjcmV0c2VjcmV0c2VjcmV0c2VjcmV0"},
	}.Handler()
	if err != nil {
		log.Print(err)
		return
	}
	http.Handle("/hooks/till", handler)
}
