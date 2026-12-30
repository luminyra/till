package admin

import (
	"context"
	"net/url"
	"strconv"
	"time"
)

type Operator struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Role          string   `json:"role"`
	Settings      bool     `json:"settings"`
	Apps          []string `json:"apps"`
	Currencies    []string `json:"currencies"`
	TestProviders []string `json:"test_providers"`
}

type Overview struct {
	From           string      `json:"from"`
	To             string      `json:"to"`
	Totals         []Total     `json:"totals"`
	Days           []DayTotal  `json:"days"`
	Attention      Attention   `json:"attention"`
	Refusals       []Refusal   `json:"refusals"`
	RefundsDue     []RefundDue `json:"refunds_due"`
	Closures       []Closure   `json:"closures"`
	Reconciliation *struct {
		Day      string `json:"day"`
		Status   string `json:"status"`
		Problems int    `json:"problems"`
	} `json:"reconciliation"`
}

type PaymentDetail struct {
	Payment    Payment           `json:"payment"`
	Metadata   map[string]string `json:"metadata"`
	Refundable int64             `json:"refundable"`
	Refunds    []Refund          `json:"refunds"`
	Disputes   []Dispute         `json:"disputes"`
	Transfers  []LedgerTransfer  `json:"transfers"`
	Timeline   []Moment          `json:"timeline"`
}

type CustomerCredit struct {
	App        string    `json:"app"`
	CustomerID string    `json:"customer_id"`
	Balances   []Balance `json:"balances"`
}

type SubscriptionDetail struct {
	Subscription Subscription      `json:"subscription"`
	Metadata     map[string]string `json:"metadata"`
	Invoices     []Invoice         `json:"invoices"`
}

type ReconciliationRun struct {
	Started bool           `json:"started"`
	Day     Reconciliation `json:"day"`
}

type Ledger struct {
	Accounts []Account     `json:"accounts"`
	Credit   []CreditTotal `json:"credit"`
}

type Paging struct {
	PageSize  int
	PageToken string
}

func (p Paging) values() url.Values {
	q := url.Values{}
	if p.PageSize != 0 {
		q.Set("page_size", strconv.Itoa(p.PageSize))
	}
	if p.PageToken != "" {
		q.Set("page_token", p.PageToken)
	}
	return q
}

func period(q url.Values, from, to time.Time) {
	if !from.IsZero() {
		q.Set("from", from.Format(time.RFC3339Nano))
	}
	if !to.IsZero() {
		q.Set("to", to.Format(time.RFC3339Nano))
	}
}

type PaymentFilter struct {
	Paging
	Search, App, CustomerID, Currency, Status, Provider string
	Disputed                                            bool
	From, To                                            time.Time
}

func (f PaymentFilter) values() url.Values {
	q := f.Paging.values()
	q.Set("q", f.Search)
	q.Set("app", f.App)
	q.Set("customer_id", f.CustomerID)
	q.Set("currency", f.Currency)
	q.Set("status", f.Status)
	q.Set("provider", f.Provider)
	if f.Disputed {
		q.Set("disputed", "true")
	}
	period(q, f.From, f.To)
	return q
}

type CreditFilter struct {
	Paging
	App, CustomerID, Currency string
}

func (f CreditFilter) values() url.Values {
	q := f.Paging.values()
	q.Set("app", f.App)
	q.Set("customer_id", f.CustomerID)
	q.Set("currency", f.Currency)
	return q
}

type SubscriptionFilter struct {
	Paging
	Search, App, Plan, Status string
}

func (f SubscriptionFilter) values() url.Values {
	q := f.Paging.values()
	q.Set("q", f.Search)
	q.Set("app", f.App)
	q.Set("plan", f.Plan)
	q.Set("status", f.Status)
	return q
}

type DisputeFilter struct {
	Paging
	App, State string
}

func (f DisputeFilter) values() url.Values {
	q := f.Paging.values()
	q.Set("app", f.App)
	q.Set("state", f.State)
	return q
}

type AuditFilter struct {
	Paging
	App, OperatorID, Action, ResourceID, Outcome string
	From, To                                     time.Time
}

func (f AuditFilter) values() url.Values {
	q := f.Paging.values()
	q.Set("app", f.App)
	q.Set("operator_id", f.OperatorID)
	q.Set("resource_id", f.ResourceID)
	q.Set("action", f.Action)
	q.Set("outcome", f.Outcome)
	period(q, f.From, f.To)
	return q
}

type LedgerFilter struct {
	Paging
	Account string
}

func (f LedgerFilter) values() url.Values {
	q := f.Paging.values()
	q.Set("account", f.Account)
	return q
}

func (c *Client) Me(ctx context.Context, token string) (Operator, error) {
	return call[Operator](ctx, c, token, "GET", "me", nil, nil)
}

// Overview accepts a window of 7, 30 or 90 days. Zero uses the server default.
func (c *Client) Overview(ctx context.Context, token, app string, days int) (Overview, error) {
	q := url.Values{"app": {app}}
	if days != 0 {
		q.Set("days", strconv.Itoa(days))
	}
	return call[Overview](ctx, c, token, "GET", "overview", q, nil)
}

func (c *Client) CreditCustomer(ctx context.Context, token, app, customerID string) (CustomerCredit, error) {
	return call[CustomerCredit](ctx, c, token, "GET", "credit/customer", url.Values{"app": {app}, "customer_id": {customerID}}, nil)
}

type PaymentPage struct {
	Payments      []Payment `json:"payments"`
	NextPageToken string    `json:"next_page_token"`
}

func (c *Client) Payments(ctx context.Context, token string, filter PaymentFilter) (PaymentPage, error) {
	return call[PaymentPage](ctx, c, token, "GET", "payments", filter.values(), nil)
}

func (c *Client) Payment(ctx context.Context, token, id string) (PaymentDetail, error) {
	return call[PaymentDetail](ctx, c, token, "GET", "payments/"+segment(id), nil, nil)
}

func (c *Client) Refund(ctx context.Context, token, id string, in RefundRequest) (Refund, error) {
	return call[Refund](ctx, c, token, "POST", "payments/"+segment(id)+"/refunds", nil, in)
}

type CreditPage struct {
	Accounts      []Credit `json:"accounts"`
	NextPageToken string   `json:"next_page_token"`
}

func (c *Client) Credit(ctx context.Context, token string, filter CreditFilter) (CreditPage, error) {
	return call[CreditPage](ctx, c, token, "GET", "credit", filter.values(), nil)
}

type CreditEntryPage struct {
	Entries       []CreditEntry `json:"entries"`
	NextPageToken string        `json:"next_page_token"`
}

func (c *Client) CreditEntries(ctx context.Context, token string, filter CreditFilter) (CreditEntryPage, error) {
	return call[CreditEntryPage](ctx, c, token, "GET", "credit/entries", filter.values(), nil)
}

func (c *Client) Grant(ctx context.Context, token string, in GrantRequest) (Balance, error) {
	return call[Balance](ctx, c, token, "POST", "credit/grants", nil, in)
}

type SubscriptionPage struct {
	Subscriptions []Subscription `json:"subscriptions"`
	NextPageToken string         `json:"next_page_token"`
}

func (c *Client) Subscriptions(ctx context.Context, token string, filter SubscriptionFilter) (SubscriptionPage, error) {
	return call[SubscriptionPage](ctx, c, token, "GET", "subscriptions", filter.values(), nil)
}

func (c *Client) Subscription(ctx context.Context, token, id string) (SubscriptionDetail, error) {
	return call[SubscriptionDetail](ctx, c, token, "GET", "subscriptions/"+segment(id), nil, nil)
}

func (c *Client) CancelSubscription(ctx context.Context, token, id string, in CancelRequest) (Subscription, error) {
	return call[Subscription](ctx, c, token, "POST", "subscriptions/"+segment(id)+"/cancel", nil, in)
}

func (c *Client) ResumeSubscription(ctx context.Context, token, id string, in ResumeRequest) (Subscription, error) {
	return call[Subscription](ctx, c, token, "POST", "subscriptions/"+segment(id)+"/resume", nil, in)
}

type DisputePage struct {
	Disputes      []Dispute `json:"disputes"`
	NextPageToken string    `json:"next_page_token"`
}

func (c *Client) Disputes(ctx context.Context, token string, filter DisputeFilter) (DisputePage, error) {
	return call[DisputePage](ctx, c, token, "GET", "disputes", filter.values(), nil)
}

type ReconciliationPage struct {
	Days          []Reconciliation `json:"days"`
	NextPageToken string           `json:"next_page_token"`
}

func (c *Client) Reconciliations(ctx context.Context, token string, filter Paging) (ReconciliationPage, error) {
	return call[ReconciliationPage](ctx, c, token, "GET", "reconciliations", filter.values(), nil)
}

func (c *Client) Reconciliation(ctx context.Context, token, day string) (Reconciliation, error) {
	return call[Reconciliation](ctx, c, token, "GET", "reconciliations/"+segment(day), nil, nil)
}

func (c *Client) Reconcile(ctx context.Context, token, day string) (ReconciliationRun, error) {
	return call[ReconciliationRun](ctx, c, token, "POST", "reconciliations/"+segment(day)+"/runs", nil, nil)
}

func (c *Client) LedgerAccounts(ctx context.Context, token string) (Ledger, error) {
	return call[Ledger](ctx, c, token, "GET", "ledger/accounts", nil, nil)
}

type LedgerEntryPage struct {
	Entries       []LedgerEntry `json:"entries"`
	NextPageToken string        `json:"next_page_token"`
}

func (c *Client) LedgerEntries(ctx context.Context, token string, filter LedgerFilter) (LedgerEntryPage, error) {
	return call[LedgerEntryPage](ctx, c, token, "GET", "ledger/entries", filter.values(), nil)
}

type EventPage struct {
	Events        []Event `json:"events"`
	NextPageToken string  `json:"next_page_token"`
}

func (c *Client) Audit(ctx context.Context, token string, filter AuditFilter) (EventPage, error) {
	return call[EventPage](ctx, c, token, "GET", "audit", filter.values(), nil)
}
