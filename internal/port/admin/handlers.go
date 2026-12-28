package admin

import (
	"encoding/base64"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/luminyra/till/internal/application/payments"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/wake"
)

const (
	defaultPageSize = 50
	maxPageSize     = 200
)

var errPageToken = failure{http.StatusBadRequest, "TILL_INVALID_PAGE_TOKEN", "page_token is not one that till gave.", ""}

// query reads the parameters of a request, and keeps the first error.
type query struct {
	r   *http.Request
	err error
}

func (q *query) fail(err error) {
	if q.err == nil {
		q.err = err
	}
}

func (q *query) text(name string) string {
	v := strings.TrimSpace(q.r.URL.Query().Get(name))
	if len(v) > 256 {
		q.fail(invalid(name + " must be at most 256 bytes."))
	}
	return v
}

// oneOf reads a parameter that is empty or one of values.
func (q *query) oneOf(name string, values ...string) string {
	v := q.text(name)
	if v != "" && !slices.Contains(values, v) {
		q.fail(invalid(name + " must be one of " + strings.Join(values, ", ") + "."))
	}
	return v
}

func (q *query) currency() string {
	v := strings.ToUpper(q.text("currency"))
	if v != "" && !domain.ValidCurrency(v) {
		q.fail(invalid("currency must be three letters."))
	}
	return v
}

func (q *query) size() int {
	v := q.text("page_size")
	if v == "" {
		return defaultPageSize
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		q.fail(invalid("page_size must be a positive number."))
	}
	return min(n, maxPageSize)
}

// time reads an RFC 3339 time.
func (q *query) time(name string) time.Time {
	v := q.text(name)
	if v == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		q.fail(invalid(name + " must be an RFC 3339 time."))
	}
	return t.UTC()
}

func (q *query) flag(name string) bool { return q.oneOf(name, "true", "false") == "true" }

// before reads the token of a list that is ordered by time and ID.
func (q *query) before() payments.Before {
	token := q.text("page_token")
	if token == "" {
		return payments.Before{}
	}
	b, err := base64.RawURLEncoding.DecodeString(token)
	micros, id, ok := strings.Cut(string(b), "|")
	n, perr := strconv.ParseInt(micros, 10, 64)
	if err != nil || !ok || perr != nil || id == "" || !storable(id) {
		q.fail(errPageToken)
		return payments.Before{}
	}
	return payments.Before{Time: time.UnixMicro(n).UTC(), ID: id}
}

func beforeToken(t time.Time, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(t.UnixMicro(), 10) + "|" + id))
}

// seq reads the token of a list that is ordered by a number.
func (q *query) seq() int64 {
	token := q.text("page_token")
	if token == "" {
		return 0
	}
	n, err := strconv.ParseInt(token, 10, 64)
	if err != nil || n <= 0 {
		q.fail(errPageToken)
	}
	return n
}

// page is a page of a list, under the list's name.
func page[T, V any](name string, items []T, limit int, view func(T) V, token func(T) string) map[string]any {
	out := make([]V, len(items))
	for i, item := range items {
		out[i] = view(item)
	}
	p := map[string]any{name: out}
	if len(items) == limit && limit > 0 {
		p["next_page_token"] = token(items[len(items)-1])
	}
	return p
}

// refundDueView is a payment that a second subscription charged, with what is left
// to refund.
type refundDueView struct {
	Payment  string    `json:"payment_id"`
	App      string    `json:"app"`
	Customer string    `json:"customer"`
	Amount   int64     `json:"amount"`
	Currency string    `json:"currency"`
	PaidAt   time.Time `json:"succeed_time"`
}

// closureView is a deleted customer who may still be charged.
type closureView struct {
	App      string     `json:"app"`
	Customer string     `json:"customer"`
	Since    *time.Time `json:"since"`
}

func (s *Server) overview(r *http.Request, _ caller) (any, error) {
	q := query{r: r}
	app := q.text("app")
	days := q.oneOf("days", "7", "30", "90")
	if q.err != nil {
		return nil, q.err
	}
	n := 30
	if days != "" {
		n, _ = strconv.Atoi(days)
	}
	o, err := s.Service.Overview(r.Context(), app, n)
	if err != nil {
		return nil, err
	}
	type day struct {
		Day      string `json:"day"`
		Currency string `json:"currency"`
		Payments int64  `json:"payments"`
		Amount   int64  `json:"amount"`
		Refunded int64  `json:"refunded"`
	}
	list := make([]day, len(o.Days))
	for i, d := range o.Days {
		list[i] = day{d.Day.Format(time.DateOnly), d.Currency, d.Payments, d.Amount, d.Refunded}
	}
	out := map[string]any{"from": o.From.Format(time.DateOnly), "to": o.To.AddDate(0, 0, -1).Format(time.DateOnly),
		"totals": orEmpty(o.Totals), "days": list, "attention": o.Attention, "refusals": orEmpty(o.Refusals),
		"refunds_due": views(o.SecondCharges, func(c payments.SecondCharge) refundDueView {
			return refundDueView{c.Payment, c.App, c.Customer, c.Amount, c.Currency, c.PaidAt.UTC()}
		}),
		"closures": views(o.Closures, func(c payments.Closure) closureView { return closureView{c.App, c.Customer, c.ReviewSince} })}
	if o.Latest != nil {
		out["reconciliation"] = map[string]any{"day": o.Latest.Day.Format(time.DateOnly), "status": o.Latest.Status, "problems": len(o.Latest.Problems)}
	}
	return out, nil
}

func (s *Server) payments(r *http.Request, _ caller) (any, error) {
	q := query{r: r}
	search := payments.PaymentSearch{
		Text: q.text("q"), App: q.text("app"), Customer: q.text("customer_id"), Currency: q.currency(),
		Status: q.oneOf("status", string(domain.Pending), string(domain.RequiresPayment), string(domain.RequiresAction),
			string(domain.Processing), string(domain.Succeeded), string(domain.Canceled)),
		Provider: q.oneOf("provider", string(domain.Stripe), string(domain.Alipay), string(domain.WeChatPay), string(domain.AppStore)),
		Disputed: q.flag("disputed"), From: q.time("from"), To: q.time("to"), Before: q.before(), Limit: q.size(),
	}
	if q.err != nil {
		return nil, q.err
	}
	list, err := s.Service.SearchPayments(r.Context(), search)
	if err != nil {
		return nil, err
	}
	return page("payments", list, search.Limit, paymentOf, func(p domain.Payment) string { return beforeToken(p.CreatedAt, p.ID()) }), nil
}

func (s *Server) payment(r *http.Request, _ caller) (any, error) {
	d, err := s.Service.PaymentDetail(r.Context(), r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"payment": paymentOf(d.Payment), "metadata": orEmptyMap(d.Payment.Metadata), "refundable": d.Refundable,
		"refunds": views(d.Refunds, refundOf), "disputes": views(d.Disputes, disputeOf),
		"transfers": orEmpty(d.Transfers), "timeline": views(d.Timeline, momentOf),
	}, nil
}

func (s *Server) refund(r *http.Request, c caller) (any, error) {
	var in struct {
		Amount         int64  `json:"amount"`
		Reason         string `json:"reason"`
		Category       string `json:"category"`
		IdempotencyKey string `json:"idempotency_key"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	rf, err := s.Service.Refund(detached(r), c.Operator, payments.OperatorRefund{Payment: r.PathValue("id"), Amount: in.Amount,
		Category: in.Category, Reason: in.Reason, Key: in.IdempotencyKey})
	if err != nil {
		return nil, err
	}
	return refundOf(rf), nil
}

func (s *Server) credit(r *http.Request, _ caller) (any, error) {
	q := query{r: r}
	app, customer, currency, limit := q.text("app"), q.text("customer_id"), q.currency(), q.size()
	after, err := base64.RawURLEncoding.DecodeString(q.text("page_token"))
	if err != nil || !storable(string(after)) {
		q.fail(errPageToken)
	}
	if q.err != nil {
		return nil, q.err
	}
	list, next, err := s.Service.SearchCredit(r.Context(), app, customer, currency, string(after), limit)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"accounts": views(list, creditOf)}
	if next != "" {
		out["next_page_token"] = base64.RawURLEncoding.EncodeToString([]byte(next))
	}
	return out, nil
}

// customer reads the customer a request about credit names.
func (q *query) customer() (payments.Caller, string) {
	app, customer := q.text("app"), q.text("customer_id")
	if app == "" || !domain.ValidKey(customer) {
		q.fail(invalid("app and customer_id are required."))
	}
	return payments.Caller{App: app, Backend: true}, customer
}

func (s *Server) creditCustomer(r *http.Request, _ caller) (any, error) {
	q := query{r: r}
	c, customer := q.customer()
	if q.err != nil {
		return nil, q.err
	}
	currencies, err := s.Service.CreditCurrencies(r.Context(), c.App, customer)
	if err != nil {
		return nil, err
	}
	balances := make([]balance, len(currencies))
	for i, currency := range currencies {
		b, err := s.Service.Balance(r.Context(), c, customer, currency)
		if err != nil {
			return nil, err
		}
		lots, err := s.Service.Lots(r.Context(), c.App, customer, currency)
		if err != nil {
			return nil, err
		}
		balances[i] = balanceOf(b, lots)
	}
	return map[string]any{"app": c.App, "customer_id": customer, "balances": balances}, nil
}

func (s *Server) creditEntries(r *http.Request, _ caller) (any, error) {
	q := query{r: r}
	c, customer := q.customer()
	currency, before, limit := q.currency(), q.seq(), q.size()
	if q.err != nil {
		return nil, q.err
	}
	list, err := s.Service.Entries(r.Context(), c, customer, currency, before, limit)
	if err != nil {
		return nil, err
	}
	return page("entries", list, limit, creditEntryOf, func(e payments.Entry) string { return strconv.FormatInt(e.Seq, 10) }), nil
}

func (s *Server) grant(r *http.Request, c caller) (any, error) {
	var in struct {
		App            string    `json:"app"`
		CustomerID     string    `json:"customer_id"`
		Currency       string    `json:"currency"`
		Amount         int64     `json:"amount"`
		Reason         string    `json:"reason"`
		ExpireTime     time.Time `json:"expire_time"`
		IdempotencyKey string    `json:"idempotency_key"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	b, err := s.Service.GrantCredit(detached(r), c.Operator, payments.OperatorGrant{App: in.App, Customer: in.CustomerID,
		Currency: in.Currency, Amount: in.Amount, Reason: in.Reason, ExpiresAt: in.ExpireTime, Key: in.IdempotencyKey})
	if err != nil {
		return nil, err
	}
	return balanceOf(b, nil), nil
}

func (s *Server) subscriptions(r *http.Request, _ caller) (any, error) {
	q := query{r: r}
	search := payments.SubscriptionSearch{
		Text: q.text("q"), App: q.text("app"), Plan: q.text("plan"), Before: q.before(), Limit: q.size(),
		Status: q.oneOf("status", string(domain.SubPending), string(domain.SubIncomplete), string(domain.SubTrialing), string(domain.SubActive),
			string(domain.SubPastDue), string(domain.SubUnpaid), string(domain.SubCanceled), string(domain.SubIncompleteExpired)),
	}
	if q.err != nil {
		return nil, q.err
	}
	list, err := s.Service.SearchSubscriptions(r.Context(), search)
	if err != nil {
		return nil, err
	}
	return page("subscriptions", list, search.Limit, subscriptionOf, func(sub domain.Subscription) string { return beforeToken(sub.CreatedAt, sub.ID()) }), nil
}

func (s *Server) subscription(r *http.Request, _ caller) (any, error) {
	sub, invoices, err := s.Service.SubscriptionDetail(r.Context(), r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	return map[string]any{"subscription": subscriptionOf(sub), "metadata": orEmptyMap(sub.Metadata), "invoices": views(invoices, invoiceOf)}, nil
}

func (s *Server) cancel(r *http.Request, c caller) (any, error) {
	var in struct {
		AtPeriodEnd bool   `json:"at_period_end"`
		Reason      string `json:"reason"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	sub, err := s.Service.EndSubscription(detached(r), c.Operator, r.PathValue("id"), in.AtPeriodEnd, in.Reason)
	if err != nil {
		return nil, err
	}
	return subscriptionOf(sub), nil
}

func (s *Server) resume(r *http.Request, c caller) (any, error) {
	var in struct {
		Reason string `json:"reason"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	sub, err := s.Service.KeepSubscription(detached(r), c.Operator, r.PathValue("id"), in.Reason)
	if err != nil {
		return nil, err
	}
	return subscriptionOf(sub), nil
}

func (s *Server) disputes(r *http.Request, _ caller) (any, error) {
	q := query{r: r}
	list := payments.DisputeQuery{App: q.text("app"), Before: q.before(), Limit: q.size()}
	switch q.oneOf("state", "open", "closed") {
	case "open":
		list.Open = new(true)
	case "closed":
		list.Open = new(false)
	}
	if q.err != nil {
		return nil, q.err
	}
	disputes, err := s.Service.Disputes(r.Context(), list)
	if err != nil {
		return nil, err
	}
	return page("disputes", disputes, list.Limit, disputeOf, func(d domain.Dispute) string { return beforeToken(d.CreatedAt, d.ID) }), nil
}

func (s *Server) reconciliations(r *http.Request, _ caller) (any, error) {
	q := query{r: r}
	limit := q.size()
	var before time.Time
	if token := q.text("page_token"); token != "" {
		var err error
		if before, err = time.Parse(time.DateOnly, token); err != nil {
			q.fail(errPageToken)
		}
	}
	if q.err != nil {
		return nil, q.err
	}
	days, err := s.Service.ReconciledDays(r.Context(), before, limit)
	if err != nil {
		return nil, err
	}
	return page("days", days, limit, s.dayOf, func(d payments.ReconciledDay) string { return d.Day.Format(time.DateOnly) }), nil
}

func dayParam(r *http.Request) (time.Time, error) {
	day, err := time.Parse(time.DateOnly, r.PathValue("day"))
	if err != nil {
		return day, invalid("day must be YYYY-MM-DD.")
	}
	return day, nil
}

func (s *Server) reconciliation(r *http.Request, _ caller) (any, error) {
	day, err := dayParam(r)
	if err != nil {
		return nil, err
	}
	d, err := s.Service.ReconciledDay(r.Context(), day)
	if err != nil {
		return nil, err
	}
	return s.dayOf(d), nil
}

func (s *Server) reconcile(r *http.Request, c caller) (any, error) {
	day, err := dayParam(r)
	if err != nil {
		return nil, err
	}
	started, err := s.Service.RequestReconcile(detached(r), c.Operator, day)
	if err != nil {
		return nil, err
	}
	d, err := s.Service.ReconciledDay(r.Context(), day)
	if err != nil {
		return nil, err
	}
	return accepted{map[string]any{"started": started, "day": s.dayOf(d)}}, nil
}

func (s *Server) ledgerAccounts(r *http.Request, _ caller) (any, error) {
	accounts, credit, err := s.Service.LedgerAccounts(r.Context())
	if err != nil {
		return nil, err
	}
	return map[string]any{"accounts": views(accounts, accountOf), "credit": orEmpty(credit)}, nil
}

func (s *Server) ledgerEntries(r *http.Request, _ caller) (any, error) {
	q := query{r: r}
	account, before, limit := q.text("account"), q.seq(), q.size()
	if account == "" {
		q.fail(invalid("account is required."))
	}
	if q.err != nil {
		return nil, q.err
	}
	list, err := s.Service.LedgerEntries(r.Context(), account, before, limit)
	if err != nil {
		return nil, err
	}
	return page("entries", list, limit, ledgerEntryOf, func(e payments.LedgerEntry) string { return strconv.FormatInt(e.Seq, 10) }), nil
}

func (s *Server) auditLog(r *http.Request, _ caller) (any, error) {
	q := query{r: r}
	outcome := q.oneOf("outcome", string(wake.Success), string(wake.Failed), string(wake.Pending))
	find := wake.Query{Stream: q.text("app"), ActorID: q.text("operator_id"), Action: q.text("action"), ResourceID: q.text("resource_id"),
		Outcome: wake.Outcome(outcome), Since: q.time("from"), Until: q.time("to"), Limit: q.size(), Cursor: q.r.URL.Query().Get("page_token")}
	if q.err != nil {
		return nil, q.err
	}
	if err := find.Validate(); err != nil {
		if _, perr := find.Position(); perr != nil {
			return nil, errPageToken
		}
		return nil, invalid("from must be before to.")
	}
	found, err := s.Service.Audit(r.Context(), find)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"events": views(found.Events, eventOf)}
	if found.Next != "" {
		out["next_page_token"] = found.Next
	}
	return out, nil
}
