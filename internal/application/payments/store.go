package payments

import (
	"context"
	"errors"
	"time"

	"github.com/luminyra/till/internal/application/settings"
	"github.com/luminyra/till/internal/domain"
)

// ErrDuplicate reports that a unique key (such as an idempotency key or
// external transaction) was already recorded.
var ErrDuplicate = errors.New("duplicate")

// Store is the persistence port required by the payments application service.
// Every method joins the transaction its context carries.
type Store interface {
	Tx(ctx context.Context, fn func(ctx context.Context) error) error
	AfterCommit(ctx context.Context, fn func(context.Context))

	// Payments
	SavePayment(ctx context.Context, p *domain.Payment) error
	Payment(ctx context.Context, id string, lock bool) (domain.Payment, error)
	PaymentByKey(ctx context.Context, app, key string, lock bool) (domain.Payment, error)
	PaymentByIntent(ctx context.Context, intent string, lock bool) (domain.Payment, error)
	PaymentBySession(ctx context.Context, session string, lock bool) (domain.Payment, error)
	PaymentByCharge(ctx context.Context, charge string) (domain.Payment, error)
	ListPayments(ctx context.Context, q PaymentQuery) ([]domain.Payment, error)
	PaymentsToCheck(ctx context.Context, checkedBefore, createdAfter time.Time, limit int) ([]domain.Payment, error)
	PaymentsAbandoned(ctx context.Context, createdBefore, checkedBefore time.Time, limit int) ([]domain.Payment, error)
	PaymentsCreated(ctx context.Context, provider domain.Provider, from, to time.Time) ([]domain.Payment, error)
	PaymentsSucceeded(ctx context.Context, from, to time.Time) ([]domain.Payment, error)

	// Refunds & Events & Reconciliations
	InsertRefund(ctx context.Context, r domain.Refund) error
	UpdateRefund(ctx context.Context, r domain.Refund) error
	Refund(ctx context.Context, id string, lock bool) (domain.Refund, error)
	RefundByKey(ctx context.Context, app, key string) (domain.Refund, error)
	RefundByStripe(ctx context.Context, stripeID string, lock bool) (domain.Refund, error)
	Refunds(ctx context.Context, paymentID string) ([]domain.Refund, error)
	RefundsToCheck(ctx context.Context, checkedBefore time.Time, limit int) ([]PendingRefund, error)
	RecordEvent(ctx context.Context, id, typ string, now time.Time) (handled bool, err error)
	EventHandled(ctx context.Context, id string, now time.Time) error
	PruneEvents(ctx context.Context, before time.Time) (int64, error)
	SaveReconciliation(ctx context.Context, r Reconciliation) error
	Reconciliations(ctx context.Context, limit int) ([]Reconciliation, error)

	// Bills
	RecordBillEntry(ctx context.Context, provider domain.Provider, object, payment string, day time.Time, fee int64) (time.Time, int64, bool, error)
	Unbilled(ctx context.Context, provider domain.Provider, from, to time.Time) ([]Unbilled, error)
	UnbilledExternalRefund(ctx context.Context, payment string, amount int64) (string, error)
	DaysToRepeat(ctx context.Context, from, to time.Time, kinds ...string) ([]time.Time, error)

	// Subscriptions & Invoices
	StripeCustomer(ctx context.Context, app, customer string) (string, error)
	SaveStripeCustomer(ctx context.Context, app, customer, stripeID string, now time.Time) (string, error)
	SaveSubscription(ctx context.Context, sub *domain.Subscription) error
	Subscription(ctx context.Context, id string, lock bool) (domain.Subscription, error)
	SubscriptionByKey(ctx context.Context, app, key string) (domain.Subscription, error)
	SubscriptionByStripe(ctx context.Context, stripeID string, lock bool) (domain.Subscription, error)
	SubscriptionBySession(ctx context.Context, session string, lock bool) (domain.Subscription, error)
	ListSubscriptions(ctx context.Context, q SubscriptionQuery) ([]domain.Subscription, error)
	SubscriptionsToCheck(ctx context.Context, checkedBefore, now time.Time, limit int) ([]domain.Subscription, error)
	Look(ctx context.Context, what Looked, id string, now time.Time) error
	SubscriptionsAbandoned(ctx context.Context, createdBefore, checkedBefore time.Time, limit int) ([]domain.Subscription, error)
	ClaimSubscription(ctx context.Context, id, stripeID string) (string, error)
	RecordChange(ctx context.Context, app, key, subscriptionID, plan string, now time.Time) (string, string, error)
	Change(ctx context.Context, app, key string) (Change, error)
	ChangeApplied(ctx context.Context, app, key string, now time.Time) error
	InsertInvoice(ctx context.Context, i domain.Invoice) error
	UpdateInvoice(ctx context.Context, i domain.Invoice) error
	InvoiceByStripe(ctx context.Context, stripeID string) (domain.Invoice, error)
	ListInvoices(ctx context.Context, q InvoiceQuery) ([]domain.Invoice, error)
	InvoiceByPayment(ctx context.Context, payment string) (domain.Invoice, error)
	OpenInvoices(ctx context.Context, subscription string) ([]domain.Invoice, error)
	PrepaidOver(ctx context.Context, now time.Time, limit int) ([]string, error)
	PrepaidExpiring(ctx context.Context, now, until time.Time, limit int) ([]string, error)
	FlagSecond(ctx context.Context, payment, subscription string) error
	InvoicesToCheck(ctx context.Context, checkedBefore time.Time, limit int) ([]domain.Invoice, error)
	ExpiringCredit(ctx context.Context, transfers string, now time.Time, limit int) ([]string, error)

	// App Store
	SaveAppStoreAccount(ctx context.Context, a AppStoreAccountRecord, now time.Time) (string, error)
	AppStoreAccount(ctx context.Context, token string) (AppStoreAccountRecord, error)
	LockAppStore(ctx context.Context, transaction string) error
	LockSubscriber(ctx context.Context, app, customer string) error
	PaymentByAppStore(ctx context.Context, transaction string) (domain.Payment, error)
	OpenSubscriptions(ctx context.Context, app, customer string) ([]domain.Subscription, error)
	HadTrial(ctx context.Context, app, customer string) (bool, error)
	SubscriptionByAppStore(ctx context.Context, original string, lock bool) (domain.Subscription, error)
	InvoiceByAppStore(ctx context.Context, transaction string) (domain.Invoice, error)
	AppStoreCursor(ctx context.Context, bundle string) (readTo, checked time.Time, err error)
	SaveAppStoreCursor(ctx context.Context, bundle string, readTo, checked time.Time) error

	// Credit Lots & Holds
	LockCredit(ctx context.Context, account string) error
	InsertLot(ctx context.Context, l domain.Lot) error
	Lots(ctx context.Context, account string, lock bool) ([]domain.Lot, error)
	UpdateLot(ctx context.Context, l domain.Lot) error
	GiveBack(ctx context.Context, lot string, amount int64) error
	InsertHolds(ctx context.Context, transfer, account string, takes []domain.Take) error
	ClosedHolds(ctx context.Context, transfers, account string) ([]ClosedHold, error)
	DeleteHolds(ctx context.Context, transfer string) error
	LotsDue(ctx context.Context, now time.Time, limit int) ([]string, error)
	TransferNotes(ctx context.Context, transfers string, ids []string) (map[string]string, error)

	// Disputes
	SaveDispute(ctx context.Context, d domain.Dispute) error
	DisputeChecked(ctx context.Context, id string, at time.Time) error
	ListDisputes(ctx context.Context, q DisputeQuery) ([]domain.Dispute, error)
	DisputesToCheck(ctx context.Context, checkedBefore time.Time, limit int) ([]domain.Dispute, error)

	// Closures & Customers
	CloseCustomer(ctx context.Context, app, customer string, deletedAt, now time.Time) (bool, error)
	CustomerClosed(ctx context.Context, app, customer string) (bool, error)
	ReopenClosure(ctx context.Context, app, customer string, now time.Time) (bool, error)
	ClaimClosure(ctx context.Context, now, until time.Time) (c Closure, ok bool, err error)
	FinishClosure(ctx context.Context, c Closure, o ClosureOutcome, now time.Time) error
	SettleReviewed(ctx context.Context, app, customer string, now time.Time) (bool, error)
	WakeReviews(ctx context.Context, now, after time.Time) error
	OpenClosures(ctx context.Context, limit int) ([]Closure, error)
	Reviews(ctx context.Context, app string, limit int) ([]Closure, error)
	PaymentsToStop(ctx context.Context, app, customer string, since time.Time) ([]domain.Payment, error)
	HeldSpends(ctx context.Context, transfers, account, code string) ([]HeldCredit, error)
	OpenCustomers(ctx context.Context, app string) ([]string, error)
	KnownCustomer(ctx context.Context, app, customer string) (bool, error)

	// Accounts & Key Refusals
	Accounts(ctx context.Context) ([]settings.Account, error)
	UseAccount(ctx context.Context, p domain.Provider, account domain.ProviderAccount) error
	KeyRefused(ctx context.Context, p domain.Provider, version int, now, since time.Time) error
	Refusals(ctx context.Context, since time.Time) ([]Refusal, error)

	// Console Read Models & Reconcile Lock
	SearchPayments(ctx context.Context, q PaymentSearch) ([]domain.Payment, error)
	SearchSubscriptions(ctx context.Context, q SubscriptionSearch) ([]domain.Subscription, error)
	Totals(ctx context.Context, app string, from, to time.Time) ([]Total, error)
	DailyTotals(ctx context.Context, app string, from, to time.Time) ([]DayTotal, error)
	SecondCharges(ctx context.Context, app string, limit int) ([]SecondCharge, error)
	Attention(ctx context.Context, app string, now time.Time) (Attention, error)
	LedgerAccounts(ctx context.Context) ([]LedgerAccount, error)
	CreditTotals(ctx context.Context) ([]CreditTotal, error)
	CreditAccounts(ctx context.Context, prefixes []string, currency, after string, limit int) ([]LedgerAccount, error)
	LedgerEntries(ctx context.Context, account string, before int64, limit int) ([]LedgerEntry, error)
	PaymentTransfers(ctx context.Context, payment string) ([]LedgerTransfer, error)
	ReconciledDays(ctx context.Context, before time.Time, limit int) ([]ReconciledDay, error)
	ReconciledDay(ctx context.Context, day time.Time) (ReconciledDay, error)
	LockReconcile(ctx context.Context, day time.Time) error
	// TakeReconcile takes on the daily reconciliation of a date that is due, and
	// reports whether the caller runs it, as one alone does. Without a record,
	// first is noted as the last date that was taken on.
	TakeReconcile(ctx context.Context, day, first time.Time, due bool) (bool, error)
	// ReconcileTaken returns the last date that was taken on, zero for none.
	ReconcileTaken(ctx context.Context) (time.Time, error)
}

// PaymentQuery selects payments to list.
type PaymentQuery struct {
	App, Customer string
	Status        domain.Status
	// Before continues after the last payment of the previous page.
	BeforeTime time.Time
	BeforeID   string
	Limit      int
}

// SubscriptionQuery selects subscriptions to list.
type SubscriptionQuery struct {
	App, Customer string
	Status        domain.SubscriptionStatus
	// Before continues after the last subscription of the previous page.
	BeforeTime time.Time
	BeforeID   string
	Limit      int
}

// InvoiceQuery selects the invoices of a subscription to list.
type InvoiceQuery struct {
	Subscription string
	BeforeTime   time.Time
	BeforeID     string
	Limit        int
}

// Before continues a list, newest first, after the last item of the
// previous page.
type Before struct {
	Time time.Time
	ID   string
}

// DisputeQuery selects disputes to list.
type DisputeQuery struct {
	// App and Payment narrow the list when set.
	App, Payment string
	// Open, when set, lists only the open disputes or only the decided.
	Open *bool
	Before
	Limit int
}

// PaymentSearch selects payments of any app.
type PaymentSearch struct {
	// Text is the exact ID of a payment, a customer, an app's reference, a
	// provider's object or trade, or a refund or a dispute of the payment.
	Text                            string
	App, Customer, Status, Provider string
	Currency                        string
	Disputed                        bool
	From, To                        time.Time
	Before
	Limit int
}

// SubscriptionSearch selects subscriptions of any app.
type SubscriptionSearch struct {
	// Text is the exact ID of a subscription, a customer, an app's
	// reference or a Stripe subscription.
	Text              string
	App, Status, Plan string
	Before
	Limit int
}

// Total is what one provider took and gave back in a currency.
type Total struct {
	Currency string `db:"currency" json:"currency"`
	Provider string `db:"provider" json:"provider"`
	Payments int64  `db:"payments" json:"payments"`
	Amount   int64  `db:"amount" json:"amount"`
	Fees     int64  `db:"fees" json:"fees"`
	Refunds  int64  `db:"refunds" json:"refunds"`
	Refunded int64  `db:"refunded" json:"refunded"`
}

// DayTotal is what was taken and given back in a currency on a day, in UTC.
type DayTotal struct {
	Day      time.Time `db:"day"`
	Currency string    `db:"currency"`
	Payments int64     `db:"payments"`
	Amount   int64     `db:"amount"`
	Refunded int64     `db:"refunded"`
}

// Attention counts what an operator may have to look at.
type Attention struct {
	OpenDisputes   int64 `db:"open_disputes" json:"open_disputes"`
	PendingRefunds int64 `db:"pending_refunds" json:"pending_refunds"`
	// PastDue are the subscriptions that are past due or unpaid, and Unpaid
	// those of them that are unpaid.
	PastDue int64 `db:"past_due" json:"past_due"`
	Unpaid  int64 `db:"unpaid" json:"unpaid"`
	// DisputesDue are the open disputes that wait for evidence which is due
	// soon.
	DisputesDue int64 `db:"disputes_due" json:"disputes_due"`
	// Closures are the deleted customers who may still be charged, and wait for
	// a person.
	Closures int64 `db:"closures" json:"closures"`
	// RefundsDue are the payments that a second subscription charged and that
	// nobody has refunded.
	RefundsDue int64 `db:"refunds_due" json:"refunds_due"`
}

// SecondCharge is a payment that a second subscription charged, and that waits to
// be refunded.
type SecondCharge struct {
	Payment  string `db:"id"`
	App      string `db:"app"`
	Customer string `db:"customer"`
	// Amount is what is left to refund.
	Amount   int64     `db:"left_over"`
	Currency string    `db:"currency"`
	PaidAt   time.Time `db:"succeeded_at"`
}

// LedgerAccount is an account of the ledger with its balance, on the side
// it grows.
type LedgerAccount struct {
	ID        string    `db:"id"`
	Currency  string    `db:"currency"`
	Normal    int64     `db:"normal"`
	Balance   int64     `db:"balance"`
	Held      int64     `db:"held"`
	CreatedAt time.Time `db:"created_at"`
}

// CreditTotal is what all customers together hold in a currency.
type CreditTotal struct {
	Currency string `db:"currency" json:"currency"`
	Accounts int64  `db:"accounts" json:"accounts"`
	Balance  int64  `db:"balance" json:"balance"`
	Held     int64  `db:"held" json:"held"`
}

// LedgerEntry is an entry of an account, with the other side of its
// transfer.
type LedgerEntry struct {
	Seq       int64     `db:"seq"`
	Transfer  string    `db:"transfer"`
	Code      string    `db:"code"`
	Debit     string    `db:"debit_account"`
	Credit    string    `db:"credit_account"`
	Side      int64     `db:"side"`
	Normal    int64     `db:"normal"`
	Amount    int64     `db:"amount"`
	Balance   int64     `db:"balance"`
	Payment   string    `db:"payment"`
	Note      string    `db:"note"`
	CreatedAt time.Time `db:"created_at"`
}

// LedgerTransfer is a transfer between two accounts.
type LedgerTransfer struct {
	ID        string    `db:"id" json:"id"`
	Debit     string    `db:"debit_account" json:"debit"`
	Credit    string    `db:"credit_account" json:"credit"`
	Amount    int64     `db:"amount" json:"amount"`
	Currency  string    `db:"currency" json:"currency"`
	Code      string    `db:"code" json:"code"`
	State     string    `db:"state" json:"state"`
	CreatedAt time.Time `db:"created_at" json:"created_at"`
}

// ReconcileAction is the action of an operator's runs of the reconciliation
// in the audit trail, whose resource is the day.
const (
	ReconcileAction   = "reconciliation.run"
	ReconcileResource = "reconciliation"
)

// ReconcileRun is the latest run of a day's reconciliation that an operator
// asked for.
type ReconcileRun struct {
	// Outcome is pending, success or failed.
	Outcome string
	At      time.Time
	// Error says why a run failed.
	Error string
}

// ReconciledDay is a day that was reconciled, or that an operator asked to
// reconcile. RanAt is zero when it never was.
type ReconciledDay struct {
	Reconciliation
	Run *ReconcileRun
}

// Reconciliation is the outcome of reconciling one day of the Stripe
// balance with the ledger.
type Reconciliation struct {
	Day          time.Time
	Status       string
	Transactions int
	Matched      int
	Posted       int
	Problems     []Problem
	RanAt        time.Time
}

// Problem is something reconciliation could not match.
type Problem struct {
	Kind    string `json:"kind"`
	Object  string `json:"object"`
	Detail  string `json:"detail"`
	Payment string `json:"payment,omitempty"`
}

// PendingRefund is a refund with the provider of its payment.
type PendingRefund struct {
	domain.Refund
	Provider domain.Provider
}

// Unbilled is a payment, or a refund of it, that no bill has.
type Unbilled struct {
	Object  string `db:"object"`
	Payment string `db:"payment"`
}

// AppStoreAccountRecord is the customer whom an account token names.
type AppStoreAccountRecord struct {
	Token    string `db:"token"`
	App      string `db:"app"`
	Customer string `db:"customer"`
}

// ClosedHold is a hold of credit that is no longer pending, with what it
// took from each lot.
type ClosedHold struct {
	Transfer string
	// Captured is what was captured of it.
	Captured int64
	Takes    []domain.Take
}

// Closure is a customer whom ward deleted, and how far till is in ending
// what could still charge them.
type Closure struct {
	App      string `db:"app"`
	Customer string `db:"customer"`
	// DeletedAt is when ward deleted the customer, and ClosedAt when till
	// heard of it.
	DeletedAt time.Time `db:"deleted_at"`
	ClosedAt  time.Time `db:"closed_at"`
	Attempts  int       `db:"attempts"`
	// NextAttemptAt is when till tries again; while it tries, when another
	// replica may.
	NextAttemptAt time.Time `db:"next_attempt_at"`
	LastError     string    `db:"last_error"`
	// ReviewSince is when till found that a person has to look, because
	// Stripe does not have what till believes to be open there.
	ReviewSince *time.Time `db:"review_since"`
}

// ClosureOutcome is what became of an attempt: Settled, or to be tried again
// at Next, for a person to look at with Review.
type ClosureOutcome struct {
	Settled, Review bool
	Next            time.Time
	Error           string
}

// HeldCredit is a pending hold of a customer's credit.
type HeldCredit struct {
	Transfer string `db:"id"`
	Account  string `db:"debit_account"`
}

// Looked is a kind of what the poller looks at.
type Looked string

const (
	LookedPayment      Looked = "payments"
	LookedRefund       Looked = "refunds"
	LookedSubscription Looked = "subscriptions"
	LookedInvoice      Looked = "invoices"
)

// Change is a change of plan that was asked for under an idempotency key.
type Change struct {
	Subscription string `db:"subscription_id"`
	Plan         string `db:"plan"`
	// Applied says that Stripe made it, or a later one of the subscription.
	Applied bool `db:"applied"`
}

// Refusal is a provider that refuses till's key, and what waits for another.
type Refusal struct {
	Provider      domain.Provider `db:"provider" json:"provider"`
	Since         time.Time       `db:"refused_since" json:"since"`
	Payments      int64           `db:"payments" json:"payments"`
	Refunds       int64           `db:"refunds" json:"refunds"`
	Subscriptions int64           `db:"subscriptions" json:"subscriptions"`
}
