package payments

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"
	"uuid"

	"github.com/luminyra/till/internal/application/payments/appstore"
	"github.com/luminyra/till/internal/application/payments/provider"
	"github.com/luminyra/till/internal/domain"
)

// Purchases in Apple's App Store are made in the app, with StoreKit, and
// paid to Apple: till never starts one. The app reads the customer's account
// token from till and gives it to StoreKit, so that Apple's transaction
// names the customer. till hears of the transaction from the app that hands
// it in and from Apple's notification, in any order and any number of
// times. Each only names it: what counts is the transaction as the App Store
// Server API gives it. It is recorded once, by its ID, for the customer whom
// its token names, whoever handed it in.
//
// The App Store signs every state with its time. A state older than the one
// recorded changes nothing, so that two reads that overtake each other end
// as Apple has it.

// AppStoreApp is an app of till's in the App Store.
type AppStoreApp struct {
	BundleID string
	// Group is the subscription group of its plans, of which a customer has
	// one subscription at a time; empty for an app that sells none there.
	Group string
}

// maxQuantity bounds how many packs one transaction buys.
const maxQuantity = 1000

// notifiedLag is how long after Apple notified of a refund its API may not
// know of it yet.
const notifiedLag = time.Hour

// historyOverlap is how much of what was read of the missed notifications
// is read again, for those that Apple listed late; historyStart is how far
// back the first look goes.
const (
	historyOverlap = time.Hour
	historyStart   = 24 * time.Hour
)

// appStoreApp returns an app's app in the App Store.
func (s *Service) appStoreApp(ctx context.Context, app string) (AppStoreApp, error) {
	if a := s.use(ctx).Apps[app].AppStore; s.use(ctx).AppStore != nil && a != nil {
		return *a, nil
	}
	return AppStoreApp{}, s.use(ctx).absent(domain.AppStore, "This till takes no App Store purchases for the app.", "App Store of %s", app)
}

// appOfBundle returns the app that sells in a bundle.
func (s *Service) appOfBundle(ctx context.Context, bundle string) (string, bool) {
	for id, a := range s.use(ctx).Apps {
		if a.AppStore != nil && a.AppStore.BundleID == bundle {
			return id, true
		}
	}
	return "", false
}

// AppStoreAccount is what an app needs to sell to a customer with StoreKit.
type AppStoreAccount struct {
	// Token is the customer's account token, a UUID.
	Token       string
	Environment appstore.Environment
	Packs       []domain.Pack
	Plans       []domain.Plan
	// OpenSubscription is the customer's subscription that has not ended,
	// with any provider; empty without one.
	OpenSubscription string
}

// Sandbox reports whether purchases use the App Store sandbox.
func (a AppStoreAccount) Sandbox() bool { return a.Environment == appstore.Sandbox }

// AppStoreAccount returns a customer's account token, made once, and what
// the app sells in the App Store.
func (s *Service) AppStoreAccount(ctx context.Context, c Caller, customer string) (AppStoreAccount, error) {
	ctx = s.pin(ctx)
	if _, err := s.appStoreApp(ctx, c.App); err != nil {
		return AppStoreAccount{}, err
	}
	if !s.use(ctx).takes(c.App, domain.AppStore) {
		return AppStoreAccount{}, domain.Fail(domain.ErrUnsupported, "This till sells nothing in the App Store for the app now.", "App Store closed to %s", c.App)
	}
	customer, err := c.customer(customer)
	if err != nil {
		return AppStoreAccount{}, err
	}
	if err := s.notClosed(ctx, c.App, customer); err != nil {
		return AppStoreAccount{}, err
	}
	out := AppStoreAccount{Environment: s.use(ctx).AppStore.Environment()}
	if out.Token, err = s.store.SaveAppStoreAccount(ctx, AppStoreAccountRecord{Token: uuid.New().String(), App: c.App, Customer: customer}, s.now()); err != nil {
		return AppStoreAccount{}, err
	}
	app := s.use(ctx).Apps[c.App]
	out.Packs = slices.DeleteFunc(slices.Clone(app.Packs), func(p domain.Pack) bool { return len(p.AppStoreProducts) == 0 || p.Retired })
	out.Plans = slices.DeleteFunc(slices.Clone(app.Plans), func(p domain.Plan) bool { return len(p.AppStoreProducts) == 0 || p.Retired })
	open, err := s.store.OpenSubscriptions(ctx, c.App, customer)
	if err != nil {
		return AppStoreAccount{}, err
	}
	if len(open) > 0 {
		out.OpenSubscription = open[0].ID()
	}
	return out, nil
}

// AppStoreResult is what a transaction bought: a payment or a subscription.
type AppStoreResult struct {
	Payment      *domain.Payment
	Subscription *domain.Subscription
}

// SubmitAppStoreTransaction takes a transaction that StoreKit gave the app
// of the customer.
func (s *Service) SubmitAppStoreTransaction(ctx context.Context, c Caller, customer, signed string) (AppStoreResult, error) {
	return s.cmd.submitAppStore.Handle(ctx, SubmitAppStoreTransaction{Caller: c, Customer: customer, Signed: signed})
}

// HandleAppStoreNotification handles a notification of the App Store, which
// the client verified.
func (s *Service) HandleAppStoreNotification(ctx context.Context, n appstore.Notification) error {
	_, err := s.cmd.handleAppStore.Handle(ctx, HandleAppStoreNotification{Notification: n})
	return err
}

// appStoreFailure turns an error of the App Store's client into till's.
func appStoreFailure(what string, err error) error {
	if e, ok := errors.AsType[*appstore.EnvironmentError](err); ok {
		return domain.Fail(domain.ErrUnsupported, "The purchase is of the App Store's "+string(e.Got)+" environment, which this till does not take.", "%s: %v", what, err)
	}
	if errors.Is(err, appstore.ErrUntrusted) {
		return domain.Fail(domain.ErrInvalid, "This is no transaction that the App Store signed for the app.", "%s: %v", what, err)
	}
	if e := provider.Rejected(err); e != nil && !appstore.IsNotFound(err) {
		return domain.Fail(domain.ErrProviderRejected, "The App Store refused to tell of the purchase.", "%s: %v", what, err)
	}
	// One that Apple signed and does not find yet will be there.
	return domain.Fail(domain.ErrProviderUnavailable, "The App Store could not be asked. Hand the transaction in again.", "%s: %w", what, err)
}

// appStoreOwner returns the customer of the app whom a transaction's account
// token names; empty for a transaction without a token.
func (s *Service) appStoreOwner(ctx context.Context, app string, t appstore.Transaction) (string, error) {
	if t.AccountToken == "" {
		return "", nil
	}
	a, err := s.store.AppStoreAccount(ctx, t.AccountToken)
	if err == nil && a.App == app {
		return a.Customer, nil
	}
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return "", err
	}
	return "", domain.Fail(domain.ErrForbidden, "The purchase was made for another account.", "transaction %s has a token of no customer of %s", t.ID, app)
}

// unowned is a purchase that no customer can be credited with.
func unowned(t appstore.Transaction) error {
	return domain.Fail(domain.ErrForbidden, "The purchase was made without the customer's app account token.", "transaction %s has no token", t.ID)
}

// takes fails for a transaction of a kind that till does not take: one that
// its customer did not pay, or whose price is not the customer's own.
func takes(t appstore.Transaction) error {
	refuse := func(public string) error {
		return domain.Fail(domain.ErrUnsupported, public, "transaction %s of %s, %s", t.ID, t.ProductID, t.Type)
	}
	switch {
	case t.Type != appstore.Consumable && t.Type != appstore.AutoRenewable:
		return refuse("Only consumables and auto-renewable subscriptions are sold through this till.")
	case t.Ownership != "" && t.Ownership != appstore.Purchased:
		return refuse("The purchase is shared with the customer, who did not make it.")
	case t.Seats || t.Bundle != "":
		return refuse("Subscription bundles and purchases of several seats are not taken.")
	}
	return nil
}

// syncPurchase records a consumable's transaction as Apple's API has it,
// with what Apple gave back of it. heard is the transaction as a
// notification had it, if one did.
func (s *Service) syncPurchase(ctx context.Context, app, id string, heard *appstore.Transaction) (domain.Payment, error) {
	a, err := s.appStoreApp(ctx, app)
	if err != nil {
		return domain.Payment{}, err
	}
	t, err := s.use(ctx).AppStore.Transaction(ctx, a.BundleID, id)
	if err != nil {
		return domain.Payment{}, appStoreFailure("transaction "+id, err)
	}
	if err := s.behind(heard, t); err != nil {
		return domain.Payment{}, err
	}
	if err := takes(t); err != nil {
		return domain.Payment{}, err
	}
	owner, err := s.appStoreOwner(ctx, app, t)
	if err != nil {
		return domain.Payment{}, err
	}
	in := RecordAppStorePurchase{App: app, Customer: owner, Transaction: t}
	for _, p := range s.use(ctx).Apps[app].Packs {
		sold, ok := p.SoldAs(t.ProductID, t.PurchasedAt)
		if !ok {
			continue
		}
		in.Pack = &sold
		if err := s.openCurrency(ctx, sold.CreditCurrency); err != nil {
			return domain.Payment{}, err
		}
		break
	}
	if in.Purchase, err = s.charged(ctx, t); err != nil {
		return domain.Payment{}, err
	}
	return s.cmd.recordAppStore.Handle(ctx, in)
}

// behind fails, for Apple to be asked again, when its API does not know yet
// of a refund that its notification has just told of.
func (s *Service) behind(heard *appstore.Transaction, t appstore.Transaction) error {
	if heard != nil && heard.ID == t.ID && !heard.RevokedAt.IsZero() && t.RevokedAt.IsZero() && s.now().Before(heard.SignedAt.Add(notifiedLag)) {
		return domain.Fail(domain.ErrProviderUnavailable, "", "transaction %s was refunded, which the API does not say yet", t.ID)
	}
	return nil
}

// charged is what a transaction charged, in the smallest unit of the
// currency, whose accounts it opens. A transaction without a price, which
// Apple does not promise, is recorded as one that cost nothing, and logged:
// the customer has paid, and gets what they bought.
func (s *Service) charged(ctx context.Context, t appstore.Transaction) (domain.AppStorePurchase, error) {
	p := domain.AppStorePurchase{Transaction: t.ID, Currency: t.Currency, SignedAt: t.SignedAt}
	if !t.Priced {
		s.log.ErrorContext(ctx, "App Store transaction has no price; recorded as free", slog.String("transaction", t.ID))
		p.Currency = cmp.Or(p.Currency, "USD")
	}
	if !domain.ValidCurrency(p.Currency) {
		return p, domain.Fail(domain.ErrProviderRejected, "", "transaction %s in currency %.10q", t.ID, p.Currency)
	}
	var err error
	if p.Amount, err = appstore.Minor(t.Price, p.Currency); err != nil {
		return p, domain.Fail(domain.ErrProviderRejected, "", "transaction %s: %v", t.ID, err)
	}
	return p, s.openCurrency(ctx, p.Currency)
}

// handleAppStoreNotification brings what a notification is about up to date.
// Its type does not matter: a purchase, a renewal, a refund or its reversal
// all are read from the API.
func (s *Service) handleAppStoreNotification(ctx context.Context, n appstore.Notification) error {
	t := n.Transaction
	if t == nil {
		return nil
	}
	app, ok := s.appOfBundle(ctx, n.BundleID)
	if !ok {
		return domain.Fail(domain.ErrUnsupported, "", "notification of bundle %s", n.BundleID)
	}
	if err := takes(*t); err != nil {
		return err
	}
	if t.Type == appstore.Consumable {
		_, err := s.syncPurchase(ctx, app, t.ID, t)
		return err
	}
	_, err := s.syncAppStoreSubscription(ctx, app, t.OriginalID, t)
	return err
}

// settled reports whether an error about a purchase stays whatever is tried
// again: it is of no customer's, or of a kind that till does not take.
func settled(err error) bool {
	return errors.Is(err, domain.ErrForbidden) || errors.Is(err, domain.ErrUnsupported)
}

// checkAppStore reads the notifications that Apple could not deliver, of
// each bundle once per PollAfter, and handles them. One that cannot be
// handled whenever it is tried is logged and passed; when Apple or the
// database fails, the next look starts where this one did.
func (s *Service) checkAppStore(ctx context.Context, now time.Time) (int, error) {
	if s.use(ctx).AppStore == nil {
		return 0, nil
	}
	n := 0
	var errs []error
	for _, app := range s.use(ctx).Apps {
		if app.AppStore == nil {
			continue
		}
		bundle := app.AppStore.BundleID
		readTo, checked, err := s.store.AppStoreCursor(ctx, bundle)
		if err != nil {
			return n, err
		}
		if now.Before(checked.Add(s.cfg.PollAfter)) {
			continue
		}
		if readTo.IsZero() {
			readTo = now.Add(-historyStart)
		}
		if oldest := now.Add(-s.use(ctx).AppStore.Environment().HistoryAge()); readTo.Add(-historyOverlap).Before(oldest) {
			readTo = oldest.Add(historyOverlap)
		}
		// One that fails for now does not keep the others from being handled,
		// but the next look starts where this one did: those handled are
		// known by their IDs.
		var failed error
		err = s.use(ctx).AppStore.MissedNotifications(ctx, bundle, readTo.Add(-historyOverlap), now, func(missed appstore.Notification, err error) error {
			n++
			if err == nil {
				err = s.HandleAppStoreNotification(ctx, missed)
			}
			switch {
			case err == nil:
			case temporary(err):
				failed = cmp.Or(failed, err)
			default:
				s.log.ErrorContext(ctx, "missed notification of the App Store not handled", slog.String("notification", missed.ID), slog.Any("error", err))
			}
			return ctx.Err()
		})
		if err = cmp.Or(err, failed); err != nil {
			errs = append(errs, err)
		} else {
			readTo = now
		}
		if err := s.store.SaveAppStoreCursor(ctx, bundle, readTo, now); err != nil {
			errs = append(errs, err)
		}
	}
	return n, errors.Join(errs...)
}

// temporary reports whether what failed may succeed when tried again as it
// is: anything but a refusal of till's or of the App Store's.
func temporary(err error) bool {
	if errors.Is(err, appstore.ErrUntrusted) {
		return false
	}
	if _, ok := errors.AsType[*appstore.EnvironmentError](err); ok {
		return false
	}
	return !refused(err)
}
