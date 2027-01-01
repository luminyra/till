package admin

import (
	"time"

	"github.com/luminyra/till/internal/application/payments"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/wake"
)

// The JSON of the API. What a customer pays with, such as a client secret,
// a cashier's URL or a signed order, is left out: an operator needs none of
// it.

func views[T, V any](items []T, view func(T) V) []V {
	out := make([]V, len(items))
	for i, item := range items {
		out[i] = view(item)
	}
	return out
}

func orEmpty[T any](items []T) []T {
	if items == nil {
		return []T{}
	}
	return items
}

func orEmptyMap(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

type payment struct {
	ID              string    `json:"id"`
	App             string    `json:"app"`
	CustomerID      string    `json:"customer_id"`
	Purpose         string    `json:"purpose"`
	Provider        string    `json:"provider"`
	Flow            string    `json:"flow"`
	Status          string    `json:"status"`
	Amount          int64     `json:"amount"`
	Currency        string    `json:"currency"`
	AmountRefunded  int64     `json:"amount_refunded"`
	Fee             int64     `json:"fee"`
	Disputed        bool      `json:"disputed"`
	Description     string    `json:"description,omitempty"`
	Reference       string    `json:"reference,omitempty"`
	Pack            string    `json:"pack,omitempty"`
	Credit          int64     `json:"credit,omitempty"`
	CreditCurrency  string    `json:"credit_currency,omitempty"`
	ProviderID      string    `json:"provider_id,omitempty"`
	ChargeID        string    `json:"charge_id,omitempty"`
	CheckoutSession string    `json:"checkout_session_id,omitempty"`
	FailureCode     string    `json:"failure_code,omitempty"`
	FailureMessage  string    `json:"failure_message,omitempty"`
	CreateTime      time.Time `json:"create_time"`
	UpdateTime      time.Time `json:"update_time"`
	SucceedTime     time.Time `json:"succeed_time,omitzero"`
}

func paymentOf(p domain.Payment) payment {
	return payment{ID: p.ID(), App: p.App, CustomerID: p.Customer, Purpose: string(p.Purpose), Provider: string(p.Provider), Flow: string(p.Flow),
		Status: string(p.Status), Amount: p.Amount, Currency: p.Currency, AmountRefunded: p.AmountRefunded, Fee: p.Fee, Disputed: p.Disputed,
		Description: p.Description, Reference: p.Reference, Pack: p.Pack, Credit: p.Credit, CreditCurrency: p.CreditCurrency,
		ProviderID: p.ProviderID(), ChargeID: p.StripeCharge, CheckoutSession: p.StripeCheckoutSession,
		FailureCode: p.FailureCode, FailureMessage: p.FailureMessage, CreateTime: p.CreatedAt, UpdateTime: p.UpdatedAt, SucceedTime: p.SucceededAt}
}

type refund struct {
	ID            string    `json:"id"`
	PaymentID     string    `json:"payment_id"`
	Amount        int64     `json:"amount"`
	Currency      string    `json:"currency"`
	Status        string    `json:"status"`
	Category      string    `json:"category,omitempty"`
	FailureReason string    `json:"failure_reason,omitempty"`
	ProviderID    string    `json:"provider_id,omitempty"`
	External      bool      `json:"external"`
	CreateTime    time.Time `json:"create_time"`
	UpdateTime    time.Time `json:"update_time"`
}

func refundOf(r domain.Refund) refund {
	return refund{ID: r.ID, PaymentID: r.PaymentID, Amount: r.Amount, Currency: r.Currency, Status: string(r.Status), Category: r.Reason,
		FailureReason: r.FailureReason, ProviderID: r.ProviderID(), External: r.External, CreateTime: r.CreatedAt, UpdateTime: r.UpdatedAt}
}

type dispute struct {
	ID         string    `json:"id"`
	App        string    `json:"app"`
	PaymentID  string    `json:"payment_id"`
	Amount     int64     `json:"amount"`
	Currency   string    `json:"currency"`
	Reason     string    `json:"reason"`
	Status     string    `json:"status"`
	Open       bool      `json:"open"`
	DueTime    time.Time `json:"due_time,omitzero"`
	CreateTime time.Time `json:"create_time"`
	CheckTime  time.Time `json:"check_time"`
}

func disputeOf(d domain.Dispute) dispute {
	return dispute{ID: d.ID, App: d.App, PaymentID: d.PaymentID, Amount: d.Amount, Currency: d.Currency, Reason: d.Reason,
		Status: d.Status, Open: d.Open(), DueTime: d.DueAt, CreateTime: d.CreatedAt, CheckTime: d.CheckedAt}
}

type moment struct {
	Time     time.Time `json:"time"`
	Kind     string    `json:"kind"`
	Object   string    `json:"object,omitempty"`
	Amount   int64     `json:"amount,omitempty"`
	Currency string    `json:"currency,omitempty"`
	Operator string    `json:"operator,omitempty"`
	Reason   string    `json:"reason,omitempty"`
	External bool      `json:"external,omitempty"`
}

func momentOf(m payments.Moment) moment {
	return moment{Time: m.Time.UTC(), Kind: m.Kind, Object: m.Object, Amount: m.Amount, Currency: m.Currency, Operator: m.Operator, Reason: m.Reason, External: m.External}
}

type credit struct {
	App        string    `json:"app"`
	CustomerID string    `json:"customer_id"`
	Currency   string    `json:"currency"`
	Balance    int64     `json:"balance"`
	Available  int64     `json:"available"`
	Held       int64     `json:"held"`
	CreateTime time.Time `json:"create_time"`
}

func creditOf(c payments.Credit) credit {
	return credit{App: c.App, CustomerID: c.Customer, Currency: c.Currency, Balance: c.Balance, Available: c.Available, Held: c.Held, CreateTime: c.CreatedAt}
}

type lot struct {
	ID         string    `json:"id"`
	Kind       string    `json:"kind"`
	Amount     int64     `json:"amount"`
	Remaining  int64     `json:"remaining"`
	ExpireTime time.Time `json:"expire_time,omitzero"`
	CreateTime time.Time `json:"create_time"`
}

type balance struct {
	Currency  string `json:"currency"`
	Balance   int64  `json:"balance"`
	Available int64  `json:"available"`
	Held      int64  `json:"held"`
	Granted   int64  `json:"granted"`
	Purchased int64  `json:"purchased"`
	Lots      []lot  `json:"lots"`
}

func balanceOf(b payments.Balance, lots []domain.Lot) balance {
	return balance{Currency: b.Currency, Balance: b.Balance, Available: b.Available, Held: b.Held, Granted: b.Granted, Purchased: b.Purchased,
		Lots: views(lots, func(l domain.Lot) lot {
			return lot{ID: l.ID, Kind: string(l.Kind), Amount: l.Amount, Remaining: l.Remaining, ExpireTime: l.ExpiresAt, CreateTime: l.CreatedAt}
		})}
}

type creditEntry struct {
	Seq         int64     `json:"seq"`
	Kind        string    `json:"kind"`
	Amount      int64     `json:"amount"`
	Balance     int64     `json:"balance"`
	Reference   string    `json:"reference"`
	Description string    `json:"description,omitempty"`
	CreateTime  time.Time `json:"create_time"`
}

func creditEntryOf(e payments.Entry) creditEntry {
	return creditEntry{Seq: e.Seq, Kind: e.Kind, Amount: e.Amount, Balance: e.Balance, Reference: e.Reference, Description: e.Description, CreateTime: e.CreatedAt.UTC()}
}

type subscription struct {
	ID                 string    `json:"id"`
	App                string    `json:"app"`
	CustomerID         string    `json:"customer_id"`
	Plan               string    `json:"plan"`
	Flow               string    `json:"flow"`
	Status             string    `json:"status"`
	Reference          string    `json:"reference,omitempty"`
	CancelAtPeriodEnd  bool      `json:"cancel_at_period_end"`
	StripeSubscription string    `json:"stripe_subscription_id,omitempty"`
	StripeCustomer     string    `json:"stripe_customer_id,omitempty"`
	Provider           string    `json:"provider"`
	AppStoreOriginal   string    `json:"app_store_original_transaction_id,omitempty"`
	ManageURL          string    `json:"manage_url,omitempty"`
	PeriodStart        time.Time `json:"current_period_start,omitzero"`
	PeriodEnd          time.Time `json:"current_period_end,omitzero"`
	TrialEnd           time.Time `json:"trial_end,omitzero"`
	CancelTime         time.Time `json:"cancel_time,omitzero"`
	CreateTime         time.Time `json:"create_time"`
	// Prepaid is true when the customer pays it period by period, and
	// OpenPaymentID the payment that waits for them.
	Prepaid       bool   `json:"prepaid"`
	OpenPaymentID string `json:"open_payment_id,omitempty"`
}

func subscriptionOf(s domain.Subscription) subscription {
	return subscription{ID: s.ID(), App: s.App, CustomerID: s.Customer, Plan: s.Plan, Flow: string(s.Flow), Status: string(s.Status),
		Reference: s.Reference, CancelAtPeriodEnd: s.CancelAtPeriodEnd, StripeSubscription: s.StripeSubscription, StripeCustomer: s.StripeCustomer,
		Provider: string(s.Provider), AppStoreOriginal: s.AppStoreOriginal, ManageURL: s.ManageURL(),
		PeriodStart: s.CurrentPeriodStart, PeriodEnd: s.CurrentPeriodEnd, TrialEnd: s.TrialEnd, CancelTime: s.CanceledAt, CreateTime: s.CreatedAt,
		Prepaid: s.Prepaid(), OpenPaymentID: s.OpenPayment}
}

type invoice struct {
	ID              string    `json:"id"`
	PaymentID       string    `json:"payment_id,omitempty"`
	StripeInvoice   string    `json:"stripe_invoice_id"`
	AppStoreCharge  string    `json:"app_store_transaction_id,omitempty"`
	AmountDue       int64     `json:"amount_due"`
	AmountPaid      int64     `json:"amount_paid"`
	Currency        string    `json:"currency"`
	Status          string    `json:"status"`
	AttemptCount    int       `json:"attempt_count"`
	NextAttemptTime time.Time `json:"next_attempt_time,omitzero"`
	CreateTime      time.Time `json:"create_time"`
	PayTime         time.Time `json:"pay_time,omitzero"`
	PeriodStart     time.Time `json:"period_start,omitzero"`
	PeriodEnd       time.Time `json:"period_end,omitzero"`
	// Plan is the one that a prepaid period is of.
	Plan string `json:"plan,omitempty"`
}

func invoiceOf(i domain.Invoice) invoice {
	return invoice{ID: i.ID, PaymentID: i.PaymentID, StripeInvoice: i.StripeInvoice, AppStoreCharge: i.AppStoreTransaction, AmountDue: i.AmountDue, AmountPaid: i.AmountPaid,
		Currency: i.Currency, Status: string(i.Status), AttemptCount: i.AttemptCount, NextAttemptTime: i.NextAttemptAt, CreateTime: i.CreatedAt, PayTime: i.PaidAt,
		PeriodStart: i.PeriodStart, PeriodEnd: i.PeriodEnd, Plan: i.Plan}
}

type day struct {
	Day string `json:"day"`
	// Status is ok or problems; empty for a day never reconciled.
	Status       string             `json:"status,omitempty"`
	Transactions int                `json:"transactions"`
	Matched      int                `json:"matched"`
	Posted       int                `json:"posted"`
	Problems     []payments.Problem `json:"problems"`
	RunTime      time.Time          `json:"run_time,omitzero"`
	// Running says that an operator's run is under way; Error why the
	// latest one failed.
	Running bool   `json:"running"`
	Error   string `json:"error,omitempty"`
}

func (s *Server) dayOf(d payments.ReconciledDay) day {
	out := day{Day: d.Day.Format(time.DateOnly), Status: d.Status, Transactions: d.Transactions, Matched: d.Matched, Posted: d.Posted,
		Problems: orEmpty(d.Problems), RunTime: d.RanAt, Running: s.Service.Reconciling(d)}
	if d.Run != nil && d.Run.Outcome == string(wake.Failed) && d.Run.At.After(d.RanAt) {
		out.Error = d.Run.Error
	}
	return out
}

type account struct {
	ID         string    `json:"id"`
	Currency   string    `json:"currency"`
	Normal     string    `json:"normal"`
	Balance    int64     `json:"balance"`
	Held       int64     `json:"held"`
	CreateTime time.Time `json:"create_time"`
}

func side(n int64) string {
	if n == 1 {
		return "debit"
	}
	return "credit"
}

func accountOf(a payments.LedgerAccount) account {
	return account{ID: a.ID, Currency: a.Currency, Normal: side(a.Normal), Balance: a.Balance, Held: a.Held, CreateTime: a.CreatedAt.UTC()}
}

type ledgerEntry struct {
	Seq      int64  `json:"seq"`
	Transfer string `json:"transfer"`
	Code     string `json:"code"`
	Side     string `json:"side"`
	Debit    string `json:"debit"`
	Credit   string `json:"credit"`
	// Change is what the entry adds to the account's balance.
	Change     int64     `json:"change"`
	Balance    int64     `json:"balance"`
	PaymentID  string    `json:"payment_id,omitempty"`
	Note       string    `json:"note,omitempty"`
	CreateTime time.Time `json:"create_time"`
}

func ledgerEntryOf(e payments.LedgerEntry) ledgerEntry {
	change := e.Amount
	if e.Side != e.Normal {
		change = -change
	}
	return ledgerEntry{Seq: e.Seq, Transfer: e.Transfer, Code: e.Code, Side: side(e.Side), Debit: e.Debit, Credit: e.Credit, Change: change,
		Balance: e.Balance, PaymentID: e.Payment, Note: e.Note, CreateTime: e.CreatedAt.UTC()}
}

type event struct {
	ID           string         `json:"id"`
	Time         time.Time      `json:"time"`
	App          string         `json:"app,omitempty"`
	OperatorID   string         `json:"operator_id"`
	OperatorName string         `json:"operator_name"`
	Action       string         `json:"action"`
	ResourceType string         `json:"resource_type"`
	ResourceID   string         `json:"resource_id"`
	Outcome      string         `json:"outcome"`
	Reason       string         `json:"reason,omitempty"`
	RequestID    string         `json:"request_id,omitempty"`
	ClientIP     string         `json:"client_ip,omitempty"`
	Details      map[string]any `json:"details"`
}

func eventOf(e wake.Event) event {
	name, _ := e.Attrs["operator"].(string)
	details := map[string]any{}
	for k, v := range e.Attrs {
		if k != "operator" {
			details[k] = v
		}
	}
	out := event{ID: e.ID, Time: e.OccurredAt, App: e.Stream, OperatorID: e.Actor.ID, OperatorName: name, Action: e.Action,
		ResourceType: e.Resource.Type, ResourceID: e.Resource.ID, Outcome: string(e.Outcome), Reason: e.Reason, RequestID: e.RequestID,
		ClientIP: e.Client.IP, Details: details}
	if e.Stream == payments.PlatformStream {
		out.App = ""
	}
	return out
}
