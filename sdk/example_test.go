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

func ExampleClient_subscriptions() {
	client, err := till.Dial(till.ClientConfig{Address: "till.internal:9090", Key: "till_sk_..."})
	if err != nil {
		log.Print(err)
		return
	}
	ctx := context.Background()
	plans, err := client.Subscriptions.ListPlans(ctx, &paymentv1.ListPlansRequest{})
	if err != nil {
		log.Print(err)
		return
	}
	for _, p := range plans.GetPlans() {
		log.Printf("%s: %d %s every %d %s", p.GetName(), p.GetAmount(), p.GetCurrency(), p.GetIntervalCount(), p.GetInterval())
	}
	// Subscribe a customer: hand ClientSecret to Stripe.js to pay the first
	// invoice, unless the plan starts with a trial.
	sub, err := client.Subscriptions.CreateSubscription(ctx, &paymentv1.CreateSubscriptionRequest{
		CustomerId: "user-42", PlanId: "pro-monthly", IdempotencyKey: "signup-42",
	})
	if err != nil {
		log.Print(err)
		return
	}
	log.Print(sub.GetId(), sub.GetStatus(), sub.GetClientSecret())
	// Later: end it with the period it was paid for.
	if _, err := client.Subscriptions.CancelSubscription(ctx, &paymentv1.CancelSubscriptionRequest{Id: sub.GetId(), AtPeriodEnd: true}); err != nil {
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
		SubscriptionUpdated: func(_ context.Context, m event.Message[event.SubscriptionData]) error {
			s := m.Data.Subscription
			log.Printf("subscription %s of %s is %s until %s", s.ID, s.CustomerID, s.Status, s.CurrentPeriodEnd)
			return nil
		},
		InvoicePaid: func(_ context.Context, m event.Message[event.InvoiceData]) error {
			log.Printf("invoice %s paid %d %s", m.Data.Invoice.ID, m.Data.Invoice.AmountPaid, m.Data.Invoice.Currency)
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
