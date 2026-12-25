package service

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/store"
	"github.com/luminyra/wake"
)

// What operators do in the console. Each change takes the operator, runs
// the same command as an app's backend would, and is recorded in the audit
// trail in the transaction that makes it. A change that Stripe makes first
// is recorded as pending before Stripe is asked, so that one whose outcome
// was lost still says who asked for it.

// operatorKey starts the idempotency keys of the console's changes, which
// share the app's keys: an app's own key never names one by chance.
const operatorKey = "console:"

// maxOperatorKey keeps an operator's key, prefixed, within a key's length.
const maxOperatorKey = 128 - len(operatorKey)

func consoleKey(key string) (string, error) {
	if !domain.ValidKey(key) || len(key) > maxOperatorKey {
		return "", domain.Fail(domain.ErrInvalid, "idempotency_key is required: 1 to 120 letters, digits and ._:@/+=-", "console key %q", key)
	}
	return operatorKey + key, nil
}

// reasonOf checks why an operator makes a change.
func reasonOf(reason string, required bool) (string, error) {
	reason = strings.TrimSpace(reason)
	switch {
	case reason == "" && required:
		return "", domain.Fail(domain.ErrInvalid, "reason is required.", "no reason")
	case len(reason) > 500 || !utf8.ValidString(reason) || strings.ContainsRune(reason, 0):
		return "", domain.Fail(domain.ErrInvalid, "reason must be at most 500 bytes of text.", "reason of %d bytes", len(reason))
	}
	return reason, nil
}

// OperatorRefund asks to refund a payment from the console.
type OperatorRefund struct {
	Payment string
	// Amount is required: the console says what it returns.
	Amount int64
	// Category is one of domain.RefundReasons, told to Stripe; Reason is
	// the operator's own words, kept in the audit trail.
	Category, Reason string
	Key              string
}

// Refund refunds a payment of any app for an operator, once per key.
func (s *Service) Refund(ctx context.Context, op Operator, r OperatorRefund) (domain.Refund, error) {
	reason, err := reasonOf(r.Reason, true)
	if err != nil {
		return domain.Refund{}, err
	}
	key, err := consoleKey(r.Key)
	if err != nil {
		return domain.Refund{}, err
	}
	if r.Amount <= 0 {
		return domain.Refund{}, domain.Fail(domain.ErrInvalid, "amount must be positive.", "refund of %d", r.Amount)
	}
	p, err := s.store.Payment(ctx, r.Payment, false)
	if err != nil {
		return domain.Refund{}, err
	}
	return s.cmd.refundPayment.Handle(ctx, RefundPayment{
		App: p.App, Backend: true,
		PaymentID: p.ID(), Amount: r.Amount, Reason: r.Category, IdempotencyKey: key,
		audit: operated(op, p.App, ActionRefund, ResourcePayment, p.ID(), reason, map[string]any{
			"amount": r.Amount, "currency": p.Currency, "category": r.Category, "customer": p.Customer}),
	})
}

// OperatorGrant asks to grant a customer credit from the console.
type OperatorGrant struct {
	App, Customer, Currency string
	Amount                  int64
	// Reason is shown in the customer's history of credit too.
	Reason    string
	ExpiresAt time.Time
	Key       string
}

// maxGrant bounds a grant of the console, so that a slip of the keyboard
// does not overflow a balance.
const maxGrant = 1_000_000_000

// GrantCredit grants a customer of an app credit for an operator, once per
// key.
func (s *Service) GrantCredit(ctx context.Context, op Operator, r OperatorGrant) (Balance, error) {
	ctx = s.pin(ctx)
	reason, err := reasonOf(r.Reason, true)
	if err != nil {
		return Balance{}, err
	}
	key, err := consoleKey(r.Key)
	if err != nil {
		return Balance{}, err
	}
	if _, ok := s.use(ctx).Apps[r.App]; !ok {
		return Balance{}, domain.Fail(domain.ErrInvalid, "app must be one that till serves.", "grant in app %q", r.App)
	}
	if r.Amount > maxGrant {
		return Balance{}, domain.Fail(domain.ErrInvalid, "amount must be from 1 to 1000000000.", "grant of %d", r.Amount)
	}
	currency := strings.ToUpper(r.Currency)
	attrs := map[string]any{"amount": r.Amount, "currency": currency, "customer": r.Customer}
	if !r.ExpiresAt.IsZero() {
		attrs["expires_at"] = r.ExpiresAt.UTC().Format(time.RFC3339)
	}
	return s.cmd.grant.Handle(ctx, Grant{
		App: r.App, Backend: true,
		Customer: r.Customer, Currency: currency, Amount: r.Amount, Key: key, Reason: reason, ExpiresAt: r.ExpiresAt,
		audit: operated(op, r.App, ActionGrant, ResourceCredit, r.App+"/"+r.Customer+"/"+currency, reason, attrs),
	})
}

// EndSubscription cancels a subscription of any app for an operator, at
// once or with its period. One that ended, or that ends with its period as
// asked, is returned as it is.
func (s *Service) EndSubscription(ctx context.Context, op Operator, id string, atPeriodEnd bool, reason string) (domain.Subscription, error) {
	reason, err := reasonOf(reason, false)
	if err != nil {
		return domain.Subscription{}, err
	}
	sub, err := s.store.Subscription(ctx, id, false)
	if err != nil || sub.Status.Final() || atPeriodEnd && sub.CancelAtPeriodEnd {
		return sub, err
	}
	return s.cmd.cancelSubscription.Handle(ctx, CancelSubscription{
		App: sub.App, Backend: true, Subscription: sub.ID(), AtPeriodEnd: atPeriodEnd,
		audit: operated(op, sub.App, ActionCancel, ResourceSubscription, sub.ID(), reason, map[string]any{
			"at_period_end": atPeriodEnd, "customer": sub.Customer, "plan": sub.Plan}),
	})
}

// KeepSubscription undoes the cancellation of a subscription at the end of
// its period for an operator. One that is not to end is returned as it is.
func (s *Service) KeepSubscription(ctx context.Context, op Operator, id, reason string) (domain.Subscription, error) {
	reason, err := reasonOf(reason, false)
	if err != nil {
		return domain.Subscription{}, err
	}
	sub, err := s.store.Subscription(ctx, id, false)
	if err != nil {
		return sub, err
	}
	return s.cmd.resumeSubscription.Handle(ctx, ResumeSubscription{
		App: sub.App, Backend: true, Subscription: sub.ID(),
		audit: operated(op, sub.App, ActionResume, ResourceSubscription, sub.ID(), reason, map[string]any{
			"customer": sub.Customer, "plan": sub.Plan}),
	})
}

// PlatformStream is the stream of the audit trail for what belongs to no
// app: the reconciliation.
const PlatformStream = "till"

const (
	// reconcileTimeout bounds a run that an operator asked for. A run that
	// is pending for longer was lost with its replica.
	reconcileTimeout = 30 * time.Minute
	// maxReconcileAge is how old a day an operator may reconcile again.
	maxReconcileAge = 400 * 24 * time.Hour
	// maxReconcileRuns bounds the days that wait for their run.
	maxReconcileRuns = 32
)

type reconcileRun struct {
	ctx   context.Context
	day   time.Time
	audit *audit
}

// RequestReconcile has a day reconciled again for an operator, in the
// background: RunReconciles does it. A day that is being reconciled for an
// operator already is left to that run, and started is false.
func (s *Service) RequestReconcile(ctx context.Context, op Operator, day time.Time) (started bool, err error) {
	day = time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC)
	now := s.now()
	if !day.AddDate(0, 0, 1).Before(now) || now.Sub(day) > maxReconcileAge {
		return false, domain.Fail(domain.ErrInvalid, "day must be over, in UTC, and at most 400 days ago.", "reconcile %s", day.Format(time.DateOnly))
	}
	a := operated(op, PlatformStream, store.ReconcileAction, store.ReconcileResource, day.Format(time.DateOnly), "", nil)
	err = s.db.Tx(ctx, func(ctx context.Context) error {
		if err := s.store.LockReconcile(ctx, day); err != nil {
			return err
		}
		d, err := s.store.ReconciledDay(ctx, day)
		if err != nil || s.Reconciling(d) {
			return err
		}
		started = true
		return s.record(ctx, a, wake.Pending, nil)
	})
	if err != nil || !started {
		return false, err
	}
	select {
	case s.reconciles <- reconcileRun{ctx: context.WithoutCancel(ctx), day: day, audit: a}:
		return true, nil
	default:
		return false, s.failed(ctx, a, domain.Fail(domain.ErrProviderUnavailable, "Too many days wait to be reconciled. Try again later.", "%d runs wait", maxReconcileRuns))
	}
}

// Reconciling reports whether an operator's run of a day is under way.
func (s *Service) Reconciling(d store.ReconciledDay) bool {
	return d.Run != nil && d.Run.Outcome == string(wake.Pending) && s.now().Sub(d.Run.At) < reconcileTimeout
}

// RunReconciles reconciles the days that operators ask for, one after the
// other, until ctx ends. A run cut short is recorded as failed, and so are
// those that still wait.
func (s *Service) RunReconciles(ctx context.Context) error {
	for {
		var r reconcileRun
		select {
		case <-ctx.Done():
			select {
			case r = <-s.reconciles:
			default:
				return nil
			}
		case r = <-s.reconciles:
		}
		if err := s.runReconcile(ctx, r); err != nil {
			s.logFailed(r, s.failed(r.ctx, r.audit, err))
		}
	}
}

// runReconcile reconciles a day unless ctx ends first. The run keeps the
// origin of the request that asked for it.
func (s *Service) runReconcile(ctx context.Context, r reconcileRun) error {
	run, cancel := context.WithTimeout(r.ctx, reconcileTimeout)
	defer cancel()
	defer context.AfterFunc(ctx, cancel)()
	err := ctx.Err()
	if err == nil {
		_, err = s.reconcile(run, r.day, r.audit)
	}
	if err != nil && ctx.Err() != nil {
		return errors.New("till stopped before the day was reconciled")
	}
	return err
}

func (s *Service) logFailed(r reconcileRun, err error) {
	s.log.Error("reconciliation failed", slog.String("day", r.day.Format(time.DateOnly)), slog.Any("error", err))
}

// Attention counts what an operator may have to look at, of all apps.
func (s *Service) Attention(ctx context.Context) (store.Attention, error) {
	return s.store.Attention(ctx, "", s.now())
}

// Overview is what the console shows first.
type Overview struct {
	From, To  time.Time
	Totals    []store.Total
	Days      []store.DayTotal
	Attention store.Attention
	// Closures are the first few deleted customers who wait for a person.
	Closures []store.Closure
	// SecondCharges are the first few payments that a second subscription charged
	// and that wait to be refunded.
	SecondCharges []store.SecondCharge
	// Refusals are the providers that refuse till's key, for whatever app.
	Refusals []store.Refusal
	// Latest is the latest day reconciled, nil when none is.
	Latest *store.ReconciledDay
}

// Overview adds up the last days days, today included, in UTC, of an app or
// of all.
func (s *Service) Overview(ctx context.Context, app string, days int) (Overview, error) {
	now := s.now()
	to := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, time.UTC)
	o := Overview{From: to.AddDate(0, 0, -days), To: to}
	var err error
	if o.Totals, err = s.store.Totals(ctx, app, o.From, o.To); err != nil {
		return o, err
	}
	if o.Days, err = s.store.DailyTotals(ctx, app, o.From, o.To); err != nil {
		return o, err
	}
	if o.Attention, err = s.store.Attention(ctx, app, now); err != nil {
		return o, err
	}
	if o.Closures, err = s.store.Reviews(ctx, app, 3); err != nil {
		return o, err
	}
	if o.SecondCharges, err = s.store.SecondCharges(ctx, app, 5); err != nil {
		return o, err
	}
	if o.Refusals, err = s.Refusals(ctx); err != nil {
		return o, err
	}
	latest, err := s.store.ReconciledDays(ctx, time.Time{}, 5)
	for _, d := range latest {
		if !d.RanAt.IsZero() {
			o.Latest = &d
			break
		}
	}
	return o, err
}

// Moment is something that happened to a payment.
type Moment struct {
	Time time.Time
	// Kind is created, succeeded, canceled, refund_requested,
	// refund_succeeded, refund_failed, refund_canceled or disputed.
	Kind string
	// Object is the refund or dispute the moment is about.
	Object   string
	Amount   int64
	Currency string
	// Operator and Reason are who asked for a refund in the console, and
	// why; External is a refund made in the provider's own console.
	Operator, Reason string
	External         bool
}

// PaymentDetail is a payment with all that belongs to it.
type PaymentDetail struct {
	Payment   domain.Payment
	Refunds   []domain.Refund
	Disputes  []domain.Dispute
	Transfers []store.LedgerTransfer
	Timeline  []Moment
	// Refundable is what is left to refund, less the refunds pending.
	Refundable int64
}

// PaymentDetail returns a payment of any app.
func (s *Service) PaymentDetail(ctx context.Context, id string) (PaymentDetail, error) {
	p, err := s.store.Payment(ctx, id, false)
	if err != nil {
		return PaymentDetail{}, err
	}
	d := PaymentDetail{Payment: p}
	if d.Refunds, err = s.store.Refunds(ctx, id); err != nil {
		return d, err
	}
	if d.Disputes, err = s.store.ListDisputes(ctx, store.DisputeQuery{Payment: id, Limit: 100}); err != nil {
		return d, err
	}
	if d.Transfers, err = s.store.PaymentTransfers(ctx, id); err != nil {
		return d, err
	}
	asked := map[string]wake.Event{}
	if s.audit != nil {
		page, err := s.audit.Query(ctx, wake.Query{ResourceType: ResourcePayment, ResourceID: id, Action: ActionRefund, Limit: wake.MaxLimit})
		if err != nil {
			return d, err
		}
		for _, e := range page.Events {
			refund, _ := e.Attrs["refund"].(string)
			asked[refund] = e
		}
	}
	pending, _ := refundCredits(d.Refunds, "")
	d.Refundable = p.Refundable(pending)
	d.Timeline = timeline(p, d.Refunds, d.Disputes, asked)
	return d, nil
}

// timeline tells a payment's story in order.
func timeline(p domain.Payment, refunds []domain.Refund, disputes []domain.Dispute, asked map[string]wake.Event) []Moment {
	out := []Moment{{Time: p.CreatedAt, Kind: "created", Amount: p.Amount, Currency: p.Currency}}
	switch {
	case !p.SucceededAt.IsZero():
		out = append(out, Moment{Time: p.SucceededAt, Kind: "succeeded", Amount: p.Amount, Currency: p.Currency})
	case p.Status == domain.Canceled:
		out = append(out, Moment{Time: p.UpdatedAt, Kind: "canceled"})
	}
	for _, r := range refunds {
		m := Moment{Time: r.CreatedAt, Kind: "refund_requested", Object: r.ID, Amount: r.Amount, Currency: r.Currency, External: r.External}
		if e, ok := asked[r.ID]; ok {
			name, _ := e.Attrs["operator"].(string)
			m.Operator, m.Reason = cmp.Or(name, e.Actor.ID), e.Reason
		}
		out = append(out, m)
		if r.Status.Final() {
			m.Time, m.Kind = r.UpdatedAt, "refund_"+string(r.Status)
			m.Operator, m.Reason = "", r.FailureReason
			out = append(out, m)
		}
	}
	for _, d := range disputes {
		out = append(out, Moment{Time: d.CreatedAt, Kind: "disputed", Object: d.ID, Amount: d.Amount, Currency: d.Currency, Reason: d.Reason})
	}
	slices.SortStableFunc(out, func(a, b Moment) int { return a.Time.Compare(b.Time) })
	return out
}

// Credit is a customer's credit account, for the console.
type Credit struct {
	App, Customer, Currency  string
	Balance, Available, Held int64
	CreatedAt                time.Time
}

// SearchCredit lists the credit accounts of customers whose ID starts with
// customer, of an app or of all, after the account with the ID after. It
// returns the ID to continue after, empty at the end.
func (s *Service) SearchCredit(ctx context.Context, app, customer, currency, after string, limit int) ([]Credit, string, error) {
	var prefixes []string
	switch {
	case app != "":
		prefixes = []string{"credit:" + app + ":" + customer}
	case customer != "":
		for id := range s.use(ctx).Apps {
			prefixes = append(prefixes, "credit:"+id+":"+customer)
		}
		slices.Sort(prefixes)
	}
	accounts, err := s.store.CreditAccounts(ctx, prefixes, currency, after, limit)
	if err != nil {
		return nil, "", err
	}
	out := make([]Credit, 0, len(accounts))
	for _, a := range accounts {
		app, customer, currency, ok := creditOwner(a.ID)
		if !ok {
			continue
		}
		out = append(out, Credit{App: app, Customer: customer, Currency: currency, Balance: a.Balance, Available: a.Balance - a.Held,
			Held: a.Held, CreatedAt: a.CreatedAt.UTC()})
	}
	next := ""
	if len(accounts) == limit {
		next = accounts[limit-1].ID
	}
	return out, next, nil
}

// Lots returns what is left of the lots of a customer's credit, in the
// order it is spent.
func (s *Service) Lots(ctx context.Context, app, customer, currency string) ([]domain.Lot, error) {
	lots, err := s.store.Lots(ctx, domain.CreditAccount(app, customer, currency).ID, false)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(lots, domain.CompareLots)
	return lots, nil
}

// CreditCurrencies returns the currencies a customer has, or had, credit in.
func (s *Service) CreditCurrencies(ctx context.Context, app, customer string) ([]string, error) {
	prefix := "credit:" + app + ":" + customer + ":"
	accounts, err := s.store.CreditAccounts(ctx, []string{prefix}, "", "", 200)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, a := range accounts {
		// Another customer's ID may start with this one's and a colon.
		if a.ID == prefix+a.Currency {
			out = append(out, a.Currency)
		}
	}
	return out, nil
}

// SearchPayments lists the payments of any app, newest first.
func (s *Service) SearchPayments(ctx context.Context, q store.PaymentSearch) ([]domain.Payment, error) {
	return s.store.SearchPayments(ctx, q)
}

// SearchSubscriptions lists the subscriptions of any app, newest first.
func (s *Service) SearchSubscriptions(ctx context.Context, q store.SubscriptionSearch) ([]domain.Subscription, error) {
	return s.store.SearchSubscriptions(ctx, q)
}

// SubscriptionDetail returns a subscription of any app with its latest
// invoices, newest first.
func (s *Service) SubscriptionDetail(ctx context.Context, id string) (domain.Subscription, []domain.Invoice, error) {
	sub, err := s.store.Subscription(ctx, id, false)
	if err != nil {
		return sub, nil, err
	}
	invoices, err := s.store.ListInvoices(ctx, store.InvoiceQuery{Subscription: id, Limit: 100})
	return sub, invoices, err
}

// Disputes lists the disputes of any app, newest first.
func (s *Service) Disputes(ctx context.Context, q store.DisputeQuery) ([]domain.Dispute, error) {
	return s.store.ListDisputes(ctx, q)
}

// ReconciledDays lists the days reconciled, or asked to be, newest first,
// before before unless it is zero.
func (s *Service) ReconciledDays(ctx context.Context, before time.Time, limit int) ([]store.ReconciledDay, error) {
	return s.store.ReconciledDays(ctx, before, limit)
}

// ReconciledDay returns how the reconciliation of a day stands.
func (s *Service) ReconciledDay(ctx context.Context, day time.Time) (store.ReconciledDay, error) {
	return s.store.ReconciledDay(ctx, day)
}

// LedgerAccounts lists the merchant's accounts, and what customers hold in
// credit by currency.
func (s *Service) LedgerAccounts(ctx context.Context) ([]store.LedgerAccount, []store.CreditTotal, error) {
	accounts, err := s.store.LedgerAccounts(ctx)
	if err != nil {
		return nil, nil, err
	}
	credit, err := s.store.CreditTotals(ctx)
	return accounts, credit, err
}

// LedgerEntries lists the entries of an account, newest first.
func (s *Service) LedgerEntries(ctx context.Context, account string, before int64, limit int) ([]store.LedgerEntry, error) {
	return s.store.LedgerEntries(ctx, account, before, limit)
}
