package admin

import "time"

type Payment struct {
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

type Refund struct {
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

type Dispute struct {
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

type Moment struct {
	Time     time.Time `json:"time"`
	Kind     string    `json:"kind"`
	Object   string    `json:"object,omitempty"`
	Amount   int64     `json:"amount,omitempty"`
	Currency string    `json:"currency,omitempty"`
	Operator string    `json:"operator,omitempty"`
	Reason   string    `json:"reason,omitempty"`
	External bool      `json:"external,omitempty"`
}

type Credit struct {
	App        string    `json:"app"`
	CustomerID string    `json:"customer_id"`
	Currency   string    `json:"currency"`
	Balance    int64     `json:"balance"`
	Available  int64     `json:"available"`
	Held       int64     `json:"held"`
	CreateTime time.Time `json:"create_time"`
}

type Lot struct {
	ID         string    `json:"id"`
	Kind       string    `json:"kind"`
	Amount     int64     `json:"amount"`
	Remaining  int64     `json:"remaining"`
	ExpireTime time.Time `json:"expire_time,omitzero"`
	CreateTime time.Time `json:"create_time"`
}

type Balance struct {
	Currency  string `json:"currency"`
	Balance   int64  `json:"balance"`
	Available int64  `json:"available"`
	Held      int64  `json:"held"`
	Granted   int64  `json:"granted"`
	Purchased int64  `json:"purchased"`
	Lots      []Lot  `json:"lots"`
}

type CreditEntry struct {
	Seq         int64     `json:"seq"`
	Kind        string    `json:"kind"`
	Amount      int64     `json:"amount"`
	Balance     int64     `json:"balance"`
	Reference   string    `json:"reference"`
	Description string    `json:"description,omitempty"`
	CreateTime  time.Time `json:"create_time"`
}

type Subscription struct {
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

	// Prepaid is true when the customer pays it period by period, with Alipay or
	// WeChat Pay, and OpenPaymentID names the payment that waits for them.
	Prepaid       bool   `json:"prepaid"`
	OpenPaymentID string `json:"open_payment_id,omitempty"`
}

type Invoice struct {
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

type Reconciliation struct {
	Day string `json:"day"`

	Status       string    `json:"status,omitempty"`
	Transactions int       `json:"transactions"`
	Matched      int       `json:"matched"`
	Posted       int       `json:"posted"`
	Problems     []Problem `json:"problems"`
	RunTime      time.Time `json:"run_time,omitzero"`

	Running bool   `json:"running"`
	Error   string `json:"error,omitempty"`
}

type Account struct {
	ID         string    `json:"id"`
	Currency   string    `json:"currency"`
	Normal     string    `json:"normal"`
	Balance    int64     `json:"balance"`
	Held       int64     `json:"held"`
	CreateTime time.Time `json:"create_time"`
}

type LedgerEntry struct {
	Seq      int64  `json:"seq"`
	Transfer string `json:"transfer"`
	Code     string `json:"code"`
	Side     string `json:"side"`
	Debit    string `json:"debit"`
	Credit   string `json:"credit"`

	Change     int64     `json:"change"`
	Balance    int64     `json:"balance"`
	PaymentID  string    `json:"payment_id,omitempty"`
	Note       string    `json:"note,omitempty"`
	CreateTime time.Time `json:"create_time"`
}

type Event struct {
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

type ProviderAccount struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Live      bool   `json:"live"`
	Simulated bool   `json:"simulated"`

	Used bool `json:"used"`
}

type Setting struct {
	Name   string `json:"name"`
	Secret bool   `json:"secret"`
}

type Provider struct {
	Provider string `json:"provider"`

	SetUp    bool             `json:"set_up"`
	Enabled  bool             `json:"enabled"`
	Revision int64            `json:"revision"`
	Version  int              `json:"version"`
	Account  *ProviderAccount `json:"account,omitempty"`

	Values map[string]string `json:"settings"`
	Hints  map[string]string `json:"secrets"`

	Problem    string     `json:"problem,omitempty"`
	InUse      int        `json:"in_use,omitempty"`
	UpdateTime *time.Time `json:"update_time,omitempty"`
	UpdatedBy  string     `json:"updated_by,omitempty"`

	Refused *Refusal `json:"refused,omitempty"`

	Callback     string    `json:"callback_url"`
	CallbackPath string    `json:"callback_path"`
	Names        []Setting `json:"names"`

	Open *OpenCounts `json:"open,omitempty"`
}

type OpenCounts struct {
	Payments      int64 `json:"payments"`
	Refunds       int64 `json:"refunds"`
	Subscriptions int64 `json:"subscriptions"`
}

type App struct {
	ID       string `json:"id"`
	Enabled  bool   `json:"enabled"`
	Revision int64  `json:"revision"`
	AppSettings
	WardKeyHint       string     `json:"ward_key_hint"`
	WebhookSecretHint string     `json:"webhook_secret_hint"`
	WebhookOldUntil   *time.Time `json:"webhook_old_until,omitempty"`
	Problem           string     `json:"problem,omitempty"`
	Keys              []Key      `json:"keys"`
	Plans             []Plan     `json:"plans"`
	Packs             []Pack     `json:"packs"`
	CreateTime        time.Time  `json:"create_time"`
	UpdateTime        time.Time  `json:"update_time"`

	Open *OpenCounts `json:"open,omitempty"`
}

type AppSettings struct {
	Providers         []string `json:"providers"`
	TopUpCurrencies   []string `json:"top_up_currencies"`
	TopUpMin          int64    `json:"top_up_min"`
	TopUpMax          int64    `json:"top_up_max"`
	BundleID          string   `json:"bundle_id"`
	AppleID           int64    `json:"apple_id"`
	SubscriptionGroup string   `json:"subscription_group"`
	WebhookEnabled    bool     `json:"webhook_enabled"`
	WebhookURL        string   `json:"webhook_url"`
	WebhookTypes      []string `json:"webhook_types"`
}

type Key struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Hint       string    `json:"hint"`
	CreateTime time.Time `json:"create_time"`
	CreatedBy  string    `json:"created_by"`
}

type PlanPrice struct {
	Version          int       `json:"version"`
	StripePrice      string    `json:"stripe_price"`
	Amount           int64     `json:"amount"`
	Currency         string    `json:"currency"`
	Interval         string    `json:"interval"`
	IntervalCount    int       `json:"interval_count"`
	AppStoreProducts []string  `json:"app_store_products"`
	CreateTime       time.Time `json:"create_time"`
	CreatedBy        string    `json:"created_by"`

	Subscriptions int64 `json:"subscriptions"`
}

type Plan struct {
	ID             string      `json:"id"`
	Name           string      `json:"name"`
	TrialDays      int         `json:"trial_days"`
	UserSelectable bool        `json:"user_selectable"`
	OnSale         bool        `json:"on_sale"`
	Revision       int64       `json:"revision"`
	Prices         []PlanPrice `json:"prices"`
}

type PackPrice struct {
	Version          int       `json:"version"`
	Amount           int64     `json:"amount"`
	Currency         string    `json:"currency"`
	Credit           int64     `json:"credit"`
	CreditCurrency   string    `json:"credit_currency"`
	AppStoreProducts []string  `json:"app_store_products"`
	CreateTime       time.Time `json:"create_time"`
	CreatedBy        string    `json:"created_by"`
}

type Pack struct {
	ID             string      `json:"id"`
	Name           string      `json:"name"`
	UserSelectable bool        `json:"user_selectable"`
	OnSale         bool        `json:"on_sale"`
	Revision       int64       `json:"revision"`
	Prices         []PackPrice `json:"prices"`
}

type Offer struct {
	Revision         int64    `json:"revision"`
	Name             string   `json:"name"`
	UserSelectable   bool     `json:"user_selectable"`
	OnSale           bool     `json:"on_sale"`
	AppStoreProducts []string `json:"app_store_products"`
}

type RefundDue struct {
	Payment  string    `json:"payment_id"`
	App      string    `json:"app"`
	Customer string    `json:"customer"`
	Amount   int64     `json:"amount"`
	Currency string    `json:"currency"`
	PaidAt   time.Time `json:"succeed_time"`
}

type Closure struct {
	App      string     `json:"app"`
	Customer string     `json:"customer"`
	Since    *time.Time `json:"since"`
}

type Total struct {
	Currency string `json:"currency"`
	Provider string `json:"provider"`
	Payments int64  `json:"payments"`
	Amount   int64  `json:"amount"`
	Fees     int64  `json:"fees"`
	Refunds  int64  `json:"refunds"`
	Refunded int64  `json:"refunded"`
}

type Attention struct {
	OpenDisputes   int64 `json:"open_disputes"`
	PendingRefunds int64 `json:"pending_refunds"`
	PastDue        int64 `json:"past_due"`
	// Unpaid are those of PastDue that are unpaid; an older till does not say.
	Unpaid int64 `json:"unpaid"`

	DisputesDue int64 `json:"disputes_due"`

	Closures int64 `json:"closures"`

	RefundsDue int64 `json:"refunds_due"`
}

type CreditTotal struct {
	Currency string `json:"currency"`
	Accounts int64  `json:"accounts"`
	Balance  int64  `json:"balance"`
	Held     int64  `json:"held"`
}

type LedgerTransfer struct {
	ID        string    `json:"id"`
	Debit     string    `json:"debit"`
	Credit    string    `json:"credit"`
	Amount    int64     `json:"amount"`
	Currency  string    `json:"currency"`
	Code      string    `json:"code"`
	State     string    `json:"state"`
	CreatedAt time.Time `json:"created_at"`
}

type Problem struct {
	Kind    string `json:"kind"`
	Object  string `json:"object"`
	Detail  string `json:"detail"`
	Payment string `json:"payment,omitempty"`
}

type Refusal struct {
	Provider      string    `json:"provider"`
	Since         time.Time `json:"since"`
	Payments      int64     `json:"payments"`
	Refunds       int64     `json:"refunds"`
	Subscriptions int64     `json:"subscriptions"`
}

type DayTotal struct {
	Day      string `json:"day"`
	Currency string `json:"currency"`
	Payments int64  `json:"payments"`
	Amount   int64  `json:"amount"`
	Refunded int64  `json:"refunded"`
}

type RefundRequest struct {
	Amount         int64  `json:"amount"`
	Reason         string `json:"reason"`
	Category       string `json:"category"`
	IdempotencyKey string `json:"idempotency_key"`
}

type GrantRequest struct {
	App            string    `json:"app"`
	CustomerID     string    `json:"customer_id"`
	Currency       string    `json:"currency"`
	Amount         int64     `json:"amount"`
	Reason         string    `json:"reason"`
	ExpireTime     time.Time `json:"expire_time"`
	IdempotencyKey string    `json:"idempotency_key"`
}

type CancelRequest struct {
	AtPeriodEnd bool   `json:"at_period_end"`
	Reason      string `json:"reason"`
}

type ResumeRequest struct {
	Reason string `json:"reason"`
}

type ProviderSettings struct {
	Revision     int64             `json:"revision"`
	Enabled      bool              `json:"enabled"`
	Settings     map[string]string `json:"settings"`
	Secrets      map[string]string `json:"secrets"`
	Keep         []string          `json:"keep"`
	OverlapHours int               `json:"overlap_hours"`
}

type SwitchRequest struct {
	Enabled bool `json:"enabled"`
}

type ProviderVersion struct {
	Version    int               `json:"version"`
	Values     map[string]string `json:"settings"`
	Hints      map[string]string `json:"secrets"`
	CreateTime time.Time         `json:"create_time"`
	CreatedBy  string            `json:"created_by"`
}

type ServedApp struct {
	AppID   string `json:"appId"`
	Enabled bool   `json:"enabled"`
	Problem string `json:"problem,omitempty"`
}

type ServeRequest struct {
	AppID string `json:"appId"`
}

type AppSummary struct {
	ID      string `json:"id"`
	Enabled bool   `json:"enabled"`
	Keys    int    `json:"keys"`
	Plans   int    `json:"plans"`
	Packs   int    `json:"packs"`
	Webhook bool   `json:"webhook"`
	Problem string `json:"problem,omitempty"`
}

type CreateAppRequest struct {
	ID string `json:"id"`
}

type UpdateAppRequest struct {
	Revision int64 `json:"revision"`
	Enabled  bool  `json:"enabled"`
	AppSettings
}

type WardKeyRequest struct {
	Key string `json:"key"`
}

type RotateRequest struct {
	OverlapHours int `json:"overlap_hours"`
}

type CreateKeyRequest struct {
	Name string `json:"name"`
}

type PlanSettings struct {
	Offer
	TrialDays   int    `json:"trial_days"`
	StripePrice string `json:"stripe_price"`

	// Amount, in Currency's smallest unit, is the price of a prepaid plan for
	// every IntervalCount Intervals (day, week, month or year), which customers
	// pay with Alipay or WeChat Pay. Such a plan has no StripePrice. Send them
	// back as they are when something else of the plan changes.
	Amount        int64  `json:"amount,omitempty"`
	Currency      string `json:"currency,omitempty"`
	Interval      string `json:"interval,omitempty"`
	IntervalCount int    `json:"interval_count,omitempty"`
}

type PackSettings struct {
	Offer
	Amount         int64  `json:"amount"`
	Currency       string `json:"currency"`
	Credit         int64  `json:"credit"`
	CreditCurrency string `json:"credit_currency"`
}

type PriceCheck struct {
	Plan          string `json:"plan"`
	StripePrice   string `json:"stripe_price"`
	State         string `json:"state"`
	Amount        int64  `json:"amount"`
	Currency      string `json:"currency"`
	Interval      string `json:"interval"`
	IntervalCount int    `json:"interval_count"`
}

// RuleValues are the rules of a till: the currencies of new payments, where none
// is any, and the time, hh:mm in UTC, and days of the daily reconciliation.
type RuleValues struct {
	Currencies    []string `json:"currencies"`
	ReconcileAt   string   `json:"reconcile_at"`
	ReconcileDays int      `json:"reconcile_days"`
}

// RuleChoices are the rules that operators set. What is nil follows till's
// configuration file.
type RuleChoices struct {
	Currencies    *[]string `json:"currencies"`
	ReconcileAt   *string   `json:"reconcile_at"`
	ReconcileDays *int      `json:"reconcile_days"`
}

// CurrencyUse is a provider, top_up, plan or pack, by its Kind, that needs a
// currency now.
type CurrencyUse struct {
	Currency string `json:"currency"`
	Kind     string `json:"kind"`
	App      string `json:"app"`
	ID       string `json:"id"`
}

type Rules struct {
	RuleChoices
	Revision      int64         `json:"revision"`
	InForce       RuleValues    `json:"in_force"`
	Configured    RuleValues    `json:"configured"`
	Uses          []CurrencyUse `json:"uses"`
	ReconcileOff  bool          `json:"reconcile_off"`
	NextReconcile *time.Time    `json:"next_reconcile_time"`
	UpdateTime    *time.Time    `json:"update_time"`
	UpdatedBy     string        `json:"updated_by"`
}

// UpdateRulesRequest replaces all of the rules that were read at Revision.
type UpdateRulesRequest struct {
	RuleChoices
	Revision int64 `json:"revision"`
}
