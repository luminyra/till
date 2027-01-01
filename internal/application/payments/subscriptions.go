package payments

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"maps"

	"github.com/luminyra/till/internal/application/payments/stripe"
	"github.com/luminyra/till/internal/domain"
)

// ownsSubscription reports whether the caller may see a subscription.
func (c Caller) ownsSubscription(s domain.Subscription) bool {
	return s.App == c.App && (c.Backend || s.Customer == c.User)
}

// billing fails when till has no Stripe account to bill subscriptions
// with. Those of the App Store are started in the app.
func (s *Service) billing(ctx context.Context) error {
	if s.use(ctx).Stripe == nil {
		return s.use(ctx).absent(domain.Stripe, "Subscriptions need Stripe, which this till is not configured with.", "subscriptions without Stripe")
	}
	return nil
}

// manages fails for a subscription that till cannot change, as what says:
// one that the App Store bills, which only its customer changes, at Apple's,
// or one of Stripe's when till has no Stripe account.
func (s *Service) manages(ctx context.Context, sub domain.Subscription, what string) error {
	if sub.Provider == domain.AppStore {
		return domain.Fail(domain.ErrAppStoreManaged, "Apple bills this subscription: only the customer can "+what+", at "+domain.AppStoreManageURL+".",
			"%s of %s, which the App Store bills", what, sub.ID())
	}
	if sub.Prepaid() {
		return domain.Fail(domain.ErrUnsupported, "The customer pays this subscription period by period: pay for the next one, or for another plan, with PaySubscription.",
			"%s of %s, which is prepaid", what, sub.ID())
	}
	return s.billing(ctx)
}

// CreateSubscription subscribes a customer to a plan, or returns the
// subscription the idempotency key started. A user subscribes themselves,
// to the plans users may choose, with the plan's trial unless they had one.
func (s *Service) CreateSubscription(ctx context.Context, c Caller, r domain.SubscriptionRequest) (domain.Subscription, error) {
	return s.cmd.createSubscription.Handle(ctx, CreateSubscription{Caller: c, Request: r})
}

// subscriptionMetadata returns the Stripe metadata of a subscription: the
// app's, and till's own keys, by which webhooks find it.
func subscriptionMetadata(sub domain.Subscription) map[string]string {
	m := map[string]string{"till_subscription": sub.ID(), "till_app": sub.App, "till_customer": sub.Customer, "till_plan": sub.Plan}
	maps.Copy(m, sub.Metadata)
	if sub.Reference != "" {
		m["till_reference"] = sub.Reference
	}
	return m
}

// stripeCustomer returns the Stripe customer of an app's customer, made
// once.
func (s *Service) stripeCustomer(ctx context.Context, app, customer string) (string, error) {
	id, err := s.store.StripeCustomer(ctx, app, customer)
	if !errors.Is(err, domain.ErrNotFound) {
		return id, err
	}
	created, err := s.use(ctx).Stripe.CreateCustomer(ctx, stripe.NewParams().Metadata("metadata",
		map[string]string{"till_app": app, "till_customer": customer}), stripeKey("customer", app, customer))
	if err != nil {
		return "", err
	}
	id = ""
	err = s.store.Tx(ctx, func(ctx context.Context) error {
		if err := s.useAccount(ctx, domain.Stripe); err != nil {
			return err
		}
		id, err = s.store.SaveStripeCustomer(ctx, app, customer, created.ID, s.now())
		return err
	})
	return id, err
}

// submitSubscription creates the subscription, or its Checkout Session, at
// Stripe; again, when Stripe may have been asked for it before.
func (s *Service) submitSubscription(ctx context.Context, sub domain.Subscription, again bool) (domain.Subscription, error) {
	if closed := s.notClosed(ctx, sub.App, sub.Customer); errors.Is(closed, domain.ErrCustomerDeleted) {
		ended, err := s.endPending(ctx, sub, nil)
		if err != nil {
			return sub, err
		}
		return ended, closed
	} else if closed != nil {
		return sub, closed
	}
	if again {
		found, ok, err := s.findSubscription(ctx, sub)
		if err != nil {
			s.heard(ctx, domain.Stripe, err)
			s.log.WarnContext(ctx, "Stripe did not say whether it has a subscription", slog.String("subscription", sub.ID()), slog.Any("error", err))
			return sub, domain.Fail(domain.ErrStripeUnavailable, "", "subscription %s: %w", sub.ID(), err)
		}
		if ok {
			return found, nil
		}
	}
	if sub.StripePrice == "" {
		// Recorded by a till before it kept the price.
		plan, ok := s.plan(ctx, sub.App, sub.Plan)
		if !ok {
			return s.subscriptionRejected(ctx, sub, "plan_removed", "The plan is no longer offered.")
		}
		sub.StripePrice, sub.TrialDays = plan.StripePrice, cmp.Or(sub.TrialDays, plan.TrialDays)
	}
	customer, err := s.stripeCustomer(ctx, sub.App, sub.Customer)
	if err != nil {
		return s.subscriptionSubmitFailed(ctx, sub, err)
	}
	trial := max(sub.TrialDays, 0)
	meta := subscriptionMetadata(sub)
	if sub.Flow == domain.CheckoutFlow {
		params := stripe.NewParams().Set("mode", "subscription").Set("customer", customer).
			Set("line_items[0][price]", sub.StripePrice).Int("line_items[0][quantity]", 1).
			Set("success_url", sub.SuccessURL).Set("cancel_url", sub.CancelURL).Set("client_reference_id", sub.ID()).
			Metadata("metadata", meta).Metadata("subscription_data[metadata]", meta)
		if trial > 0 {
			params.Int("subscription_data[trial_period_days]", int64(trial))
		}
		session, err := s.use(ctx).Stripe.CreateCheckoutSession(ctx, params, stripeKey(sub.ID(), "create"))
		if err != nil {
			return s.subscriptionSubmitFailed(ctx, sub, err)
		}
		return s.applySessionLooked(ctx, session, true)
	}
	params := stripe.NewParams().Set("customer", customer).Set("items[0][price]", sub.StripePrice).
		Set("payment_behavior", "default_incomplete").Set("payment_settings[save_default_payment_method]", "on_subscription").
		Metadata("metadata", meta)
	if trial > 0 {
		params.Int("trial_period_days", int64(trial))
	}
	ss, err := s.use(ctx).Stripe.CreateSubscription(ctx, params, stripeKey(sub.ID(), "create"))
	if err != nil {
		return s.subscriptionSubmitFailed(ctx, sub, err)
	}
	if again {
		// For a day, Stripe answers a request that it had before as it did then,
		// whatever became of the subscription since.
		if ss, err = s.use(ctx).Stripe.Subscription(ctx, ss.ID); err != nil {
			return s.subscriptionSubmitFailed(ctx, sub, err)
		}
	}
	return s.applyLooked(ctx, ss, nil, justMade)
}

// subscriptionSubmitFailed handles a subscription that Stripe did not take:
// one it refused ends; for one it may take later, the caller tries again
// with the same key, or the poller does.
func (s *Service) subscriptionSubmitFailed(ctx context.Context, sub domain.Subscription, err error) (domain.Subscription, error) {
	var se *stripe.Error
	if !errors.As(err, &se) || !se.Final() {
		s.heard(ctx, domain.Stripe, err)
		s.log.WarnContext(ctx, "Stripe did not answer", slog.String("subscription", sub.ID()), slog.Any("error", err))
		return sub, domain.Fail(domain.ErrStripeUnavailable, "", "subscription %s: %w", sub.ID(), err)
	}
	return s.subscriptionRejected(ctx, sub, cmp.Or(se.Code, se.Type), se.Message)
}

// subscriptionRejected ends a pending subscription that cannot be made.
func (s *Service) subscriptionRejected(ctx context.Context, sub domain.Subscription, code, message string) (domain.Subscription, error) {
	sub, err := s.endPending(ctx, sub, nil)
	if err != nil {
		return sub, err
	}
	return sub, domain.Fail(domain.ErrStripeRejected, "Stripe refused the subscription: "+message, "subscription %s: %s %s", sub.ID(), code, message)
}

// endPending cancels a subscription that has not reached Stripe, and
// returns it as it is when it has.
func (s *Service) endPending(ctx context.Context, sub domain.Subscription, a *audit) (domain.Subscription, error) {
	ended, err := s.cmd.endPending.Handle(ctx, EndPending{Subscription: sub.ID(), audit: a})
	if err != nil {
		return sub, err
	}
	return ended, nil
}

// Subscription returns a subscription the caller may see.
func (s *Service) Subscription(ctx context.Context, c Caller, id string) (domain.Subscription, error) {
	sub, err := s.store.Subscription(ctx, id, false)
	if err != nil {
		return domain.Subscription{}, err
	}
	if !c.ownsSubscription(sub) {
		return domain.Subscription{}, domain.Fail(domain.ErrNotFound, "", "subscription %s of another caller", id)
	}
	return s.withPayment(ctx, sub)
}

// ListSubscriptions lists the subscriptions a caller may see, newest first.
func (s *Service) ListSubscriptions(ctx context.Context, c Caller, q SubscriptionQuery) ([]domain.Subscription, error) {
	q.App = c.App
	if !c.Backend {
		if q.Customer != "" && q.Customer != c.User {
			return nil, domain.Fail(domain.ErrForbidden, "A user sees their own subscriptions alone.", "user %s listed %s", c.User, q.Customer)
		}
		q.Customer = c.User
	}
	subs, err := s.store.ListSubscriptions(ctx, q)
	for i := range subs {
		if err != nil {
			break
		}
		subs[i], err = s.withPayment(ctx, subs[i])
	}
	return subs, err
}

// ListInvoices lists the invoices of a subscription the caller may see,
// newest first.
func (s *Service) ListInvoices(ctx context.Context, c Caller, q InvoiceQuery) ([]domain.Invoice, error) {
	if _, err := s.Subscription(ctx, c, q.Subscription); err != nil {
		return nil, err
	}
	return s.store.ListInvoices(ctx, q)
}

// stripeOutcome turns a failed call to Stripe about a subscription into
// till's error.
func stripeOutcome(sub domain.Subscription, what string, err error) error {
	var se *stripe.Error
	if errors.As(err, &se) && se.Final() {
		return domain.Fail(domain.ErrStripeRejected, "Stripe refused: "+se.Message, "%s %s: %v", what, sub.ID(), err)
	}
	return domain.Fail(domain.ErrStripeUnavailable, "", "%s %s: %w", what, sub.ID(), err)
}

// CancelSubscription ends a subscription, at once or with its period.
// Canceling an ended subscription returns it.
func (s *Service) CancelSubscription(ctx context.Context, c Caller, id string, atPeriodEnd bool) (domain.Subscription, error) {
	return s.cmd.cancelSubscription.Handle(ctx, CancelSubscription{Caller: c, Subscription: id, AtPeriodEnd: atPeriodEnd})
}

// ResumeSubscription undoes a cancellation at the end of the period.
func (s *Service) ResumeSubscription(ctx context.Context, c Caller, id string) (domain.Subscription, error) {
	return s.cmd.resumeSubscription.Handle(ctx, ResumeSubscription{Caller: c, Subscription: id})
}

// ChangeSubscription moves a subscription to another plan of the same
// currency, once per idempotency key, prorated as Stripe prorates. One that
// costs more takes effect once the difference is paid.
func (s *Service) ChangeSubscription(ctx context.Context, c Caller, id, planID, key string) (domain.Subscription, error) {
	return s.cmd.changeSubscription.Handle(ctx, ChangeSubscription{Caller: c, Subscription: id, Plan: planID, IdempotencyKey: key})
}
