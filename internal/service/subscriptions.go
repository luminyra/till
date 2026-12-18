package service

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"maps"
	"strings"

	"github.com/luminyra/cask"
	"github.com/luminyra/till/api/event"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/store"
	"github.com/luminyra/till/internal/stripe"
)

// ownsSubscription reports whether the caller may see a subscription.
func (c Caller) ownsSubscription(s domain.Subscription) bool {
	return s.App == c.App && (c.Backend || s.Customer == c.User)
}

// billing fails when till has no Stripe account to bill subscriptions
// with: they are Stripe's alone.
func (s *Service) billing() error {
	if s.stripe == nil {
		return domain.Fail(domain.ErrUnsupported, "Subscriptions need Stripe, which this till is not configured with.", "subscriptions without Stripe")
	}
	return nil
}

// CreateSubscription subscribes a customer to a plan, or returns the
// subscription the idempotency key started. A user subscribes themselves,
// to the plans users may choose, with the plan's trial.
func (s *Service) CreateSubscription(ctx context.Context, c Caller, r domain.SubscriptionRequest) (domain.Subscription, error) {
	if err := s.billing(); err != nil {
		return domain.Subscription{}, err
	}
	r.Flow = cmp.Or(r.Flow, domain.IntentFlow)
	customer, err := c.customer(r.Customer)
	if err != nil {
		return domain.Subscription{}, err
	}
	r.Customer = customer
	if err := r.Validate(); err != nil {
		return domain.Subscription{}, err
	}
	plan, ok := s.plan(c.App, r.Plan)
	if !ok {
		return domain.Subscription{}, domain.Fail(domain.ErrInvalid, "plan_id names no plan of the app.", "plan %q of %s", r.Plan, c.App)
	}
	if !c.Backend {
		switch {
		case !plan.UserSelectable:
			return domain.Subscription{}, domain.Fail(domain.ErrForbidden, "Users may not subscribe themselves to this plan.", "user plan %s", plan.ID)
		case r.TrialDays != 0:
			return domain.Subscription{}, domain.Fail(domain.ErrForbidden, "Only the app's backend sets trial_days.", "user trial of %d days", r.TrialDays)
		}
	}
	sub, err := s.store.SubscriptionByKey(ctx, c.App, r.IdempotencyKey)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		sub = domain.NewSubscription(c.App, r, s.now())
		if err = s.store.InsertSubscription(ctx, sub); errors.Is(err, cask.ErrConflict) {
			// Another request with the key won the race.
			sub, err = s.store.SubscriptionByKey(ctx, c.App, r.IdempotencyKey)
		}
		if err != nil {
			return domain.Subscription{}, err
		}
	case err != nil:
		return domain.Subscription{}, err
	}
	if sub.RequestHash != r.Hash() {
		return domain.Subscription{}, domain.Fail(domain.ErrConflict, "", "subscription %s under key %s", sub.ID, r.IdempotencyKey)
	}
	if sub.Status == domain.SubPending {
		return s.submitSubscription(ctx, sub)
	}
	return sub, nil
}

// subscriptionMetadata returns the Stripe metadata of a subscription: the
// app's, and till's own keys, by which webhooks find it.
func subscriptionMetadata(sub domain.Subscription) map[string]string {
	m := map[string]string{"till_subscription": sub.ID, "till_app": sub.App, "till_customer": sub.Customer, "till_plan": sub.Plan}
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
	created, err := s.stripe.CreateCustomer(ctx, stripe.NewParams().Metadata("metadata",
		map[string]string{"till_app": app, "till_customer": customer}), stripeKey("customer", app, customer))
	if err != nil {
		return "", err
	}
	return s.store.SaveStripeCustomer(ctx, app, customer, created.ID, s.now())
}

// submitSubscription creates the subscription, or its Checkout Session, at
// Stripe.
func (s *Service) submitSubscription(ctx context.Context, sub domain.Subscription) (domain.Subscription, error) {
	plan, ok := s.plan(sub.App, sub.Plan)
	if !ok {
		return s.subscriptionRejected(ctx, sub, "plan_removed", "The plan is no longer offered.")
	}
	customer, err := s.stripeCustomer(ctx, sub.App, sub.Customer)
	if err != nil {
		return s.subscriptionSubmitFailed(ctx, sub, err)
	}
	trial := plan.TrialDays
	if sub.TrialDays != 0 {
		trial = max(sub.TrialDays, 0)
	}
	meta := subscriptionMetadata(sub)
	if sub.Flow == domain.CheckoutFlow {
		params := stripe.NewParams().Set("mode", "subscription").Set("customer", customer).
			Set("line_items[0][price]", plan.StripePrice).Int("line_items[0][quantity]", 1).
			Set("success_url", sub.SuccessURL).Set("cancel_url", sub.CancelURL).Set("client_reference_id", sub.ID).
			Metadata("metadata", meta).Metadata("subscription_data[metadata]", meta)
		if trial > 0 {
			params.Int("subscription_data[trial_period_days]", int64(trial))
		}
		session, err := s.stripe.CreateCheckoutSession(ctx, params, stripeKey(sub.ID, "create"))
		if err != nil {
			return s.subscriptionSubmitFailed(ctx, sub, err)
		}
		return s.applySubscriptionSession(ctx, session)
	}
	params := stripe.NewParams().Set("customer", customer).Set("items[0][price]", plan.StripePrice).
		Set("payment_behavior", "default_incomplete").Set("payment_settings[save_default_payment_method]", "on_subscription").
		Metadata("metadata", meta)
	if trial > 0 {
		params.Int("trial_period_days", int64(trial))
	}
	ss, err := s.stripe.CreateSubscription(ctx, params, stripeKey(sub.ID, "create"))
	if err != nil {
		return s.subscriptionSubmitFailed(ctx, sub, err)
	}
	return s.applySubscription(ctx, ss)
}

// subscriptionSubmitFailed handles a subscription that Stripe did not take:
// one it refused ends; for one it may take later, the caller tries again
// with the same key, or the poller does.
func (s *Service) subscriptionSubmitFailed(ctx context.Context, sub domain.Subscription, err error) (domain.Subscription, error) {
	var se *stripe.Error
	if !errors.As(err, &se) || se.Temporary() {
		s.log.WarnContext(ctx, "Stripe did not answer", slog.String("subscription", sub.ID), slog.Any("error", err))
		return sub, domain.Fail(domain.ErrStripeUnavailable, "", "subscription %s: %v", sub.ID, err)
	}
	return s.subscriptionRejected(ctx, sub, cmp.Or(se.Code, se.Type), se.Message)
}

// subscriptionRejected ends a pending subscription that cannot be made.
func (s *Service) subscriptionRejected(ctx context.Context, sub domain.Subscription, code, message string) (domain.Subscription, error) {
	sub, err := s.endPending(ctx, sub)
	if err != nil {
		return sub, err
	}
	return sub, domain.Fail(domain.ErrStripeRejected, "Stripe refused the subscription: "+message, "subscription %s: %s %s", sub.ID, code, message)
}

// endPending cancels a subscription that has not reached Stripe, and
// returns it as it is when it has.
func (s *Service) endPending(ctx context.Context, sub domain.Subscription) (domain.Subscription, error) {
	err := s.db.Tx(ctx, func(ctx context.Context) error {
		locked, err := s.store.Subscription(ctx, sub.ID, true)
		if err != nil {
			return err
		}
		sub = locked
		if locked.Status != domain.SubPending && locked.StripeSubscription != "" || locked.Status.Final() {
			return nil
		}
		return s.endLocked(ctx, &sub, domain.SubCanceled)
	})
	return sub, err
}

// endLocked ends a subscription that Stripe has not billed, in the
// transaction of ctx, with it locked.
func (s *Service) endLocked(ctx context.Context, sub *domain.Subscription, status domain.SubscriptionStatus) error {
	now := s.now()
	sub.Status, sub.CheckoutURL, sub.ClientSecret, sub.CanceledAt = status, "", "", now
	sub.UpdatedAt, sub.CheckedAt = now, now
	if err := s.store.UpdateSubscription(ctx, *sub); err != nil {
		return err
	}
	s.pushSubscription(ctx, *sub)
	return s.notify.Subscription(ctx, event.SubscriptionCanceled, *sub)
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
	return sub, nil
}

// ListSubscriptions lists the subscriptions a caller may see, newest first.
func (s *Service) ListSubscriptions(ctx context.Context, c Caller, q store.SubscriptionQuery) ([]domain.Subscription, error) {
	q.App = c.App
	if !c.Backend {
		if q.Customer != "" && q.Customer != c.User {
			return nil, domain.Fail(domain.ErrForbidden, "A user sees their own subscriptions alone.", "user %s listed %s", c.User, q.Customer)
		}
		q.Customer = c.User
	}
	return s.store.ListSubscriptions(ctx, q)
}

// ListInvoices lists the invoices of a subscription the caller may see,
// newest first.
func (s *Service) ListInvoices(ctx context.Context, c Caller, q store.InvoiceQuery) ([]domain.Invoice, error) {
	if _, err := s.Subscription(ctx, c, q.Subscription); err != nil {
		return nil, err
	}
	return s.store.ListInvoices(ctx, q)
}

// stripeOutcome turns a failed call to Stripe about a subscription into
// till's error.
func stripeOutcome(sub domain.Subscription, what string, err error) error {
	var se *stripe.Error
	if errors.As(err, &se) && !se.Temporary() {
		return domain.Fail(domain.ErrStripeRejected, "Stripe refused: "+se.Message, "%s %s: %v", what, sub.ID, err)
	}
	return domain.Fail(domain.ErrStripeUnavailable, "", "%s %s: %v", what, sub.ID, err)
}

// CancelSubscription ends a subscription, at once or with its period.
// Canceling an ended subscription returns it.
func (s *Service) CancelSubscription(ctx context.Context, c Caller, id string, atPeriodEnd bool) (domain.Subscription, error) {
	if err := s.billing(); err != nil {
		return domain.Subscription{}, err
	}
	sub, err := s.Subscription(ctx, c, id)
	if err != nil {
		return sub, err
	}
	switch {
	case sub.Status.Final():
		return sub, nil
	case sub.StripeSubscription != "":
		var ss stripe.Subscription
		// Setting either is idempotent, so a retry needs no key; a key
		// would replay an earlier answer after a resume.
		if atPeriodEnd && sub.Status != domain.SubIncomplete {
			ss, err = s.stripe.UpdateSubscription(ctx, sub.StripeSubscription, stripe.NewParams().Set("cancel_at_period_end", "true"), "")
		} else {
			ss, err = s.stripe.CancelSubscription(ctx, sub.StripeSubscription, "")
		}
		if err != nil {
			// It may have ended already: what Stripe says now decides.
			now, rerr := s.stripe.Subscription(ctx, sub.StripeSubscription)
			if rerr != nil || now.Status != stripe.SubCanceled && now.Status != stripe.SubIncompleteExpired && !(atPeriodEnd && now.CancelAtPeriodEnd) {
				return sub, stripeOutcome(sub, "cancel", err)
			}
			ss = now
		}
		return s.applySubscription(ctx, ss)
	case sub.StripeCheckoutSession != "":
		cs, err := s.stripe.ExpireCheckoutSession(ctx, sub.StripeCheckoutSession, stripeKey(sub.ID, "expire"))
		if err != nil {
			if cs, err = s.stripe.CheckoutSession(ctx, sub.StripeCheckoutSession); err != nil {
				return sub, stripeOutcome(sub, "cancel", err)
			}
		}
		if sub, err = s.endPending(ctx, sub); err != nil {
			return sub, err
		}
		if cs.Status == "expired" || cs.Subscription == "" {
			return sub, nil
		}
		// Paid meanwhile: end what the checkout made.
		return s.applySubscriptionSession(ctx, cs)
	}
	if sub, err = s.endPending(ctx, sub); err != nil || sub.Status.Final() {
		return sub, err
	}
	// Submitted meanwhile: cancel it at Stripe.
	return s.CancelSubscription(ctx, c, id, atPeriodEnd)
}

// ResumeSubscription undoes a cancellation at the end of the period.
func (s *Service) ResumeSubscription(ctx context.Context, c Caller, id string) (domain.Subscription, error) {
	if err := s.billing(); err != nil {
		return domain.Subscription{}, err
	}
	sub, err := s.Subscription(ctx, c, id)
	switch {
	case err != nil:
		return sub, err
	case sub.Status.Final():
		return sub, domain.Fail(domain.ErrSubscriptionEnded, "", "resume %s", sub.ID)
	case !sub.CancelAtPeriodEnd || sub.StripeSubscription == "":
		return sub, nil
	}
	ss, err := s.stripe.UpdateSubscription(ctx, sub.StripeSubscription, stripe.NewParams().Set("cancel_at_period_end", "false"), "")
	if err != nil {
		return sub, stripeOutcome(sub, "resume", err)
	}
	return s.applySubscription(ctx, ss)
}

// ChangeSubscription moves a subscription to another plan of the same
// currency, once per idempotency key, prorated as Stripe prorates.
func (s *Service) ChangeSubscription(ctx context.Context, c Caller, id, planID, key string) (domain.Subscription, error) {
	if err := s.billing(); err != nil {
		return domain.Subscription{}, err
	}
	switch {
	case !domain.ValidKey(key):
		return domain.Subscription{}, domain.Fail(domain.ErrInvalid, "idempotency_key is required: 1 to 128 letters, digits and ._:@/+=-", "change key %q", key)
	case !domain.ValidPlanID(planID):
		return domain.Subscription{}, domain.Fail(domain.ErrInvalid, "plan_id must name one of the app's plans", "plan %q", planID)
	}
	sub, err := s.Subscription(ctx, c, id)
	if err != nil {
		return sub, err
	}
	plan, ok := s.plan(c.App, planID)
	switch {
	case !ok:
		return sub, domain.Fail(domain.ErrInvalid, "plan_id names no plan of the app.", "plan %q of %s", planID, c.App)
	case !c.Backend && !plan.UserSelectable:
		return sub, domain.Fail(domain.ErrForbidden, "Users may not subscribe themselves to this plan.", "user plan %s", plan.ID)
	}
	recordedSub, recordedPlan, err := s.store.RecordChange(ctx, c.App, key, sub.ID, planID, s.now())
	if err != nil {
		return sub, err
	}
	if recordedSub != sub.ID || recordedPlan != planID {
		return sub, domain.Fail(domain.ErrConflict, "", "change of %s under key %s", recordedSub, key)
	}
	switch {
	case sub.Status.Final():
		return sub, domain.Fail(domain.ErrSubscriptionEnded, "", "change %s", sub.ID)
	case sub.Plan == planID:
		return sub, nil
	case sub.Status == domain.SubPending:
		return sub, domain.Fail(domain.ErrStripeUnavailable, "", "change of %s before it reached Stripe", sub.ID)
	case sub.StripeSubscription == "" || sub.StripeItem == "":
		return sub, domain.Fail(domain.ErrInvalid, "The subscription's checkout is not complete yet.", "change of %s in checkout", sub.ID)
	}
	from, err := s.price(ctx, sub.StripePrice)
	if err != nil {
		return sub, stripeOutcome(sub, "price of", err)
	}
	to, err := s.price(ctx, plan.StripePrice)
	if err != nil {
		return sub, stripeOutcome(sub, "price of", err)
	}
	if !strings.EqualFold(from.Currency, to.Currency) {
		return sub, domain.Fail(domain.ErrInvalid, "A subscription changes only to a plan of the same currency.",
			"change of %s from %s to %s", sub.ID, from.Currency, to.Currency)
	}
	ss, err := s.stripe.UpdateSubscription(ctx, sub.StripeSubscription, stripe.NewParams().
		Set("items[0][id]", sub.StripeItem).Set("items[0][price]", plan.StripePrice), stripeKey(sub.ID, "change", key))
	if err != nil {
		return sub, stripeOutcome(sub, "change", err)
	}
	return s.applySubscription(ctx, ss)
}
