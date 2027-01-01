package payments

import (
	"context"
	"errors"

	"github.com/luminyra/till/internal/domain"
)

// PaySubscription asks for the payment of a period of a prepaid subscription,
// once per idempotency key: its first, when that was not paid, the next one, or
// the first of another plan, which begins at once and costs less what is left of
// the plan before. It takes the place of a payment that waits to be paid.
type PaySubscription struct {
	Caller
	Subscription string
	Request      domain.PeriodRequest
}

// Validate checks the request.
func (c PaySubscription) Validate() error {
	c.Request.ClientIP = c.Caller.payerIP(c.Request.Flow, c.Request.ClientIP)
	return c.Request.Validate()
}

// payerIP returns the payer's address for a flow: a user's own word for it is
// not taken when the gateway signed one.
func (c Caller) payerIP(f domain.Flow, said string) string {
	if !c.Backend && f == domain.WeChatH5 && c.ClientIP != "" {
		return c.ClientIP
	}
	return said
}

type paySubscription struct{ s *Service }

func (h paySubscription) Handle(ctx context.Context, in PaySubscription) (domain.Subscription, error) {
	s, c, r := h.s, in.Caller, in.Request
	r.ClientIP = c.payerIP(r.Flow, r.ClientIP)
	sub, err := s.Subscription(ctx, c, in.Subscription)
	if err != nil {
		return sub, err
	}
	if !sub.Prepaid() {
		if err := s.manages(ctx, sub, "pay it"); err != nil {
			return sub, err
		}
		return sub, domain.Fail(domain.ErrUnsupported, "Stripe charges this subscription by itself.", "pay %s of Stripe", sub.ID())
	}
	p, err := s.store.PaymentByKey(ctx, c.App, domain.PeriodKey(sub.ID(), r.IdempotencyKey), false)
	switch {
	case err == nil && p.RequestHash != r.Hash():
		return sub, domain.Fail(domain.ErrConflict, "", "payment %s of %s under key %s", p.ID(), sub.ID(), r.IdempotencyKey)
	case err == nil:
		return h.alone(ctx, sub)
	case !errors.Is(err, domain.ErrNotFound):
		return sub, err
	}
	plan, err := h.offered(ctx, c, sub, r)
	if err != nil {
		return sub, err
	}
	out, err := s.cmd.recordPeriod.Handle(ctx, RecordPeriod{App: sub.App, Customer: sub.Customer, Subscription: sub.ID(), Plan: plan, Request: r})
	if errors.Is(err, ErrDuplicate) {
		// Another request with the key won the race.
		return h.Handle(ctx, in)
	}
	if err != nil {
		return sub, err
	}
	s.metrics.PaymentCreated(ctx, sub.App, domain.SubscriptionPurpose)
	return h.alone(ctx, out)
}

// alone cancels the payments that the open one of a subscription took the place
// of, and only then asks the provider for it, so that one can be paid. A request
// that stopped between the two is made good when it comes again.
func (h paySubscription) alone(ctx context.Context, sub domain.Subscription) (domain.Subscription, error) {
	s := h.s
	open, err := s.store.OpenInvoices(ctx, sub.ID())
	if err != nil {
		return sub, err
	}
	// Read after them, it waits for the newest: requests made at once agree on
	// which one stays.
	if sub, err = s.store.Subscription(ctx, sub.ID(), false); err != nil {
		return sub, err
	}
	for _, inv := range open {
		if inv.PaymentID == sub.OpenPayment {
			continue
		}
		old, err := s.store.Payment(ctx, inv.PaymentID, false)
		if err == nil {
			_, err = s.cancel(ctx, old)
		}
		if err == nil {
			continue
		}
		fresh, ferr := s.store.Payment(ctx, sub.OpenPayment, false)
		if ferr == nil {
			_, ferr = s.cancel(ctx, fresh)
		}
		if errors.Is(err, domain.ErrNotCancelable) && ferr == nil {
			// It was paid just now: that is the period asked for.
			return s.SubscriptionNow(ctx, sub.ID())
		}
		return sub, errors.Join(err, ferr)
	}
	return s.payPeriod(ctx, sub)
}

// SubscriptionNow returns a subscription as it is, with its open payment.
func (s *Service) SubscriptionNow(ctx context.Context, id string) (domain.Subscription, error) {
	sub, err := s.store.Subscription(ctx, id, false)
	if err != nil {
		return sub, err
	}
	return s.withPayment(ctx, sub)
}

// offered returns the plan to pay for, if the caller may. Who has a plan may go
// on with it when it is off sale.
func (h paySubscription) offered(ctx context.Context, c Caller, sub domain.Subscription, r domain.PeriodRequest) (domain.Plan, error) {
	s := h.s
	if sub.Status.Final() {
		return domain.Plan{}, domain.Fail(domain.ErrSubscriptionEnded, "", "pay %s", sub.ID())
	}
	id := sub.Plan
	if r.Plan != "" {
		id = r.Plan
	}
	plan, ok := s.plan(ctx, c.App, id)
	switch {
	case !ok || plan.Retired && id != sub.Plan:
		return plan, domain.Fail(domain.ErrInvalid, "plan_id names no plan of the app.", "plan %q of %s", id, c.App)
	case !c.Backend && !plan.UserSelectable && id != sub.Plan:
		return plan, domain.Fail(domain.ErrForbidden, "Users may not subscribe themselves to this plan.", "user plan %s", id)
	}
	return plan, s.takesPeriods(ctx, c.App, plan, r.Flow)
}

// takesPeriods fails when periods of a plan cannot be paid with a flow now.
func (s *Service) takesPeriods(ctx context.Context, app string, plan domain.Plan, f domain.Flow) error {
	if !plan.Prepaid() {
		return domain.Fail(domain.ErrUnsupported, "The plan has no price to be paid with Alipay or WeChat Pay.", "plan %s has no price of its own", plan.ID)
	}
	if !s.use(ctx).Rules.Takes(plan.Currency) {
		return domain.Fail(domain.ErrInvalid, "till does not take payments in "+plan.Currency+".", "currency %s", plan.Currency)
	}
	return s.available(ctx, app, f)
}

// PaySubscription asks for the payment of a period of a prepaid subscription.
func (s *Service) PaySubscription(ctx context.Context, c Caller, id string, r domain.PeriodRequest) (domain.Subscription, error) {
	return s.cmd.paySubscription.Handle(ctx, PaySubscription{Caller: c, Subscription: id, Request: r})
}
