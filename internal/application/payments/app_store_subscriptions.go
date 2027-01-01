package payments

import (
	"context"
	"errors"
	"log/slog"
	"slices"

	"github.com/luminyra/till/event"
	"github.com/luminyra/till/internal/application/payments/appstore"
	"github.com/luminyra/till/internal/domain"
)

// A subscription of the App Store is known by its original transaction,
// which stays the same for an Apple Account and a subscription group for
// good, also when the customer subscribes again years later or as another
// customer of the app. till's subscription is one run of it: it begins when
// the customer subscribes and is canceled when Apple says that it expired or
// was revoked, and never comes back; subscribing again makes another.

// appStoreStatus maps where the App Store says a subscription stands to a
// subscription's status, as the table in the README has it. In the grace
// period the customer keeps the service while Apple tries to collect, as
// Stripe's past_due; without one the renewal is retried unpaid.
func appStoreStatus(st appstore.Subscription) domain.SubscriptionStatus {
	switch st.Status {
	case appstore.GracePeriod:
		return domain.SubPastDue
	case appstore.BillingRetry:
		return domain.SubUnpaid
	case appstore.Expired, appstore.Revoked:
		return domain.SubCanceled
	}
	if st.Latest.Discount == appstore.FreeTrial {
		return domain.SubTrialing
	}
	return domain.SubActive
}

// appStoreState returns what the App Store says of a subscription, as the
// subscription takes it.
func appStoreState(st appstore.Subscription, plan string) domain.AppStoreState {
	out := domain.AppStoreState{Original: st.Latest.OriginalID, Plan: plan, Status: appStoreStatus(st),
		PeriodStart: st.Latest.PurchasedAt, PeriodEnd: st.Latest.ExpiresAt, EndsWithPeriod: !st.Renews, SignedAt: st.SignedAt}
	if st.Latest.Discount == appstore.FreeTrial {
		out.TrialEnd = st.Latest.ExpiresAt
	}
	switch st.Status {
	case appstore.Expired:
		out.EndedAt = st.Latest.ExpiresAt
	case appstore.Revoked:
		out.EndedAt = st.Latest.RevokedAt
	}
	return out
}

// planOfProduct returns the plan of an app that an App Store product sells.
func (s *Service) planOfProduct(ctx context.Context, app, product string) string {
	for _, p := range s.use(ctx).Apps[app].Plans {
		if p.Sells(product) {
			return p.ID
		}
	}
	return ""
}

// syncAppStoreSubscription brings the subscription of an original
// transaction up to what Apple's API says of it, with every transaction that
// charged a period, and returns it. heard is the transaction as a
// notification had it, if one did.
func (s *Service) syncAppStoreSubscription(ctx context.Context, app, original string, heard *appstore.Transaction) (domain.Subscription, error) {
	a, err := s.appStoreApp(ctx, app)
	if err != nil {
		return domain.Subscription{}, err
	}
	st, err := s.use(ctx).AppStore.Subscription(ctx, a.BundleID, original)
	if err != nil {
		return domain.Subscription{}, appStoreFailure("subscription "+original, err)
	}
	t := st.Latest
	if err := s.behind(heard, t); err != nil {
		return domain.Subscription{}, err
	}
	if err := takes(t); err != nil {
		return domain.Subscription{}, err
	}
	if t.Group != a.Group {
		return domain.Subscription{}, domain.Fail(domain.ErrUnsupported, "The subscription is of a group that this till does not take.",
			"subscription %s of group %.40q", original, t.Group)
	}
	owner, err := s.appStoreOwner(ctx, app, t)
	if err != nil {
		return domain.Subscription{}, err
	}
	in := ApplyAppStoreSubscription{App: app, Customer: owner, State: appStoreState(st, s.planOfProduct(ctx, app, t.ProductID))}
	if in.Charge, err = s.appStoreCharge(ctx, t); err != nil {
		return domain.Subscription{}, err
	}
	sub, err := s.applyAppStoreSubscription(ctx, in)
	if errors.Is(err, domain.ErrSubscriptionExists) {
		// One at Stripe that was never paid gives way to one that is.
		cleared, cerr := s.clearUnpaid(ctx, app, owner)
		if cerr != nil {
			return domain.Subscription{}, cerr
		}
		if cleared {
			sub, err = s.applyAppStoreSubscription(ctx, in)
		}
	}
	if err != nil {
		return domain.Subscription{}, err
	}
	if err := s.syncAppStoreHistory(ctx, a, sub); err != nil {
		return domain.Subscription{}, err
	}
	return s.store.Subscription(ctx, sub.ID(), false)
}

// AppStoreCharge is a transaction that charged a period of a subscription.
type AppStoreCharge struct {
	Transaction appstore.Transaction
	Purchase    domain.AppStorePurchase
}

func (s *Service) appStoreCharge(ctx context.Context, t appstore.Transaction) (AppStoreCharge, error) {
	p, err := s.charged(ctx, t)
	return AppStoreCharge{Transaction: t, Purchase: p}, err
}

// syncAppStoreHistory records the transactions of a subscription that no
// notification told of. The App Store lists the last changed first, so that
// a page with nothing new ends the search. All are recorded in one
// transaction: if some were recorded and others not, the next search would
// end before it came to the rest.
func (s *Service) syncAppStoreHistory(ctx context.Context, a AppStoreApp, sub domain.Subscription) error {
	var charges []AppStoreCharge
	var failed error
	err := s.use(ctx).AppStore.Transactions(ctx, a.BundleID, a.Group, sub.AppStoreOriginal, func(list []appstore.Transaction) (more bool, err error) {
		page, news, err := s.pageCharges(ctx, sub, list)
		if err != nil {
			failed = err
			return false, err
		}
		charges = append(charges, page...)
		return news || len(page) == 0, nil
	})
	switch {
	case failed != nil:
		return failed
	case err != nil:
		return appStoreFailure("history of "+sub.AppStoreOriginal, err)
	case len(charges) == 0:
		return nil
	}
	// The oldest first, as they were charged.
	slices.Reverse(charges)
	return s.recordCharges(ctx, sub, charges)
}

func (s *Service) recordCharges(ctx context.Context, sub domain.Subscription, charges []AppStoreCharge) error {
	_, err := s.cmd.recordCharges.Handle(ctx, RecordAppStoreCharges{Subscription: sub.ID(), Original: sub.AppStoreOriginal, Charges: charges})
	return err
}

// pageCharges returns the transactions of a page of a subscription's history
// that are its customer's, and whether any tells something that till does
// not have.
func (s *Service) pageCharges(ctx context.Context, sub domain.Subscription, list []appstore.Transaction) (charges []AppStoreCharge, news bool, err error) {
	for _, t := range list {
		if takes(t) != nil {
			continue
		}
		owner, err := s.appStoreOwner(ctx, sub.App, t)
		if err != nil && !settled(err) {
			return nil, false, err
		}
		// One without a token is the customer's when they had the
		// subscription by then; another customer's is of another run.
		if err != nil || owner != sub.Customer && (owner != "" || t.PurchasedAt.Before(sub.CurrentPeriodStart)) {
			continue
		}
		c, err := s.appStoreCharge(ctx, t)
		if err != nil {
			return nil, false, err
		}
		charges = append(charges, c)
		known, err := s.knowsCharge(ctx, t)
		if err != nil {
			return nil, false, err
		}
		news = news || !known
	}
	return charges, news, nil
}

// knowsCharge reports whether till has a transaction, with all that Apple
// gave back of it.
func (s *Service) knowsCharge(ctx context.Context, t appstore.Transaction) (bool, error) {
	inv, err := s.store.InvoiceByAppStore(ctx, t.ID)
	if errors.Is(err, domain.ErrNotFound) {
		return false, nil
	}
	if err != nil || inv.PaymentID == "" {
		return err == nil, err
	}
	p, err := s.store.Payment(ctx, inv.PaymentID, false)
	return err == nil && p.AmountRefunded == givenBack(p, t), err
}

// applyAppStoreSubscription applies a state, after ending the run of the
// customer who had the subscription before, if it moved to another.
func (s *Service) applyAppStoreSubscription(ctx context.Context, in ApplyAppStoreSubscription) (domain.Subscription, error) {
	for {
		out, err := s.cmd.applyAppStoreSub.Handle(ctx, in)
		if err != nil || !out.Moved {
			return out.Subscription, err
		}
	}
}

// clearUnpaid cancels the customer's other subscriptions that never got a
// payment, such as a checkout left open, and reports whether it did any.
func (s *Service) clearUnpaid(ctx context.Context, app, customer string) (bool, error) {
	open, err := s.store.OpenSubscriptions(ctx, app, customer)
	if err != nil {
		return false, err
	}
	unpaid := func(sub domain.Subscription) bool {
		return (sub.Prepaid() || sub.Provider == domain.Stripe && s.use(ctx).Stripe != nil) &&
			(sub.Status == domain.SubPending || sub.Status == domain.SubIncomplete)
	}
	cleared := false
	for _, sub := range open {
		if !unpaid(sub) {
			continue
		}
		if sub.Status == domain.SubIncomplete && !sub.Prepaid() {
			// Paid a moment ago, perhaps.
			if sub, err = s.refreshSubscription(ctx, sub); err != nil {
				return false, err
			}
		}
		if unpaid(sub) {
			if sub, err = s.CancelSubscription(ctx, Caller{App: app, Backend: true}, sub.ID(), sub.Prepaid()); err != nil {
				return false, err
			}
			s.log.InfoContext(ctx, "unpaid subscription canceled for one of the App Store", slog.String("subscription", sub.ID()))
		}
		cleared = cleared || sub.Status.Final()
	}
	return cleared, nil
}

// chargeLocked records a transaction that charged a period of a
// subscription, which is locked with its original transaction in the
// transaction of ctx: as a paid invoice, with
// the payment that is posted unless the period was free. For one recorded
// before it brings the refunds up to date. It reports whether anything was
// new.
func (s *Service) chargeLocked(ctx context.Context, sub *domain.Subscription, c AppStoreCharge) (domain.Invoice, bool, error) {
	t, now := c.Transaction, s.now()
	inv, err := s.store.InvoiceByAppStore(ctx, t.ID)
	if err == nil {
		if inv.PaymentID == "" {
			return inv, false, nil
		}
		p, err := s.store.Payment(ctx, inv.PaymentID, true)
		if err != nil {
			return inv, false, err
		}
		changed, err := s.applyRevocation(ctx, &p, t)
		return inv, changed, err
	}
	if !errors.Is(err, domain.ErrNotFound) {
		return inv, false, err
	}
	inv = domain.Invoice{ID: domain.NewID("inv"), App: sub.App, SubscriptionID: sub.ID(), AppStoreTransaction: t.ID,
		AmountDue: c.Purchase.Amount, AmountPaid: c.Purchase.Amount, Currency: c.Purchase.Currency, Status: domain.InvoicePaid,
		PeriodStart: t.PurchasedAt, PeriodEnd: t.ExpiresAt, AttemptCount: 1,
		CreatedAt: t.PurchasedAt, UpdatedAt: now, PaidAt: t.PurchasedAt, CheckedAt: now}
	var paid *domain.Payment
	if c.Purchase.Amount > 0 {
		p := domain.NewAppStorePayment(sub.App, sub.Customer, domain.SubscriptionPurpose, c.Purchase, now)
		p.Reference, p.Description = sub.ID(), "Subscription "+sub.Plan
		id := s.planOfProduct(ctx, sub.App, t.ProductID)
		if plan, ok := s.plan(ctx, sub.App, id); ok && plan.Name != "" {
			p.Description = plan.Name
		}
		if err := s.recordAppStorePayment(ctx, &p); err != nil {
			return inv, false, err
		}
		inv.PaymentID, paid = p.ID(), &p
	}
	if err := s.store.InsertInvoice(ctx, inv); err != nil {
		return inv, false, err
	}
	sub.TellInvoice(event.InvoicePaid, inv, paid, now)
	if paid != nil {
		if _, err := s.applyRevocation(ctx, paid, t); err != nil {
			return inv, false, err
		}
	}
	return inv, true, nil
}
