// Package stripetest is a fake of the parts of Stripe's API that till
// calls, for tests: PaymentIntents, Checkout Sessions, refunds and balance
// transactions, and Stripe Billing's prices, customers, subscriptions and
// invoices, shaped as API versions from 2025-03-31.basil on shape them,
// with Stripe's idempotency, error bodies, test payment methods and signed
// webhook events. Its objects are shaped as Stripe's
// own JSON, so the client decodes the fake's answers as it does Stripe's.
package stripetest

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/luminyra/resil"
	"github.com/luminyra/till/internal/adapter/stripe"
)

// The test payment methods that Stripe's test mode takes, and the fake
// too.
const (
	// CardVisa pays.
	CardVisa = "pm_card_visa"
	// CardDeclined is declined with card_declined.
	CardDeclined = "pm_card_chargeDeclined"
	// CardThreeDS asks for authentication.
	CardThreeDS = "pm_card_threeDSecure2Required"
	// CardEUR pays, settled in another currency than the payment's: its
	// balance transaction is in EUR.
	CardEUR = "pm_card_settle_eur"
	// BankDebit is processed for days, until Settle.
	BankDebit = "pm_usBankAccount_processing"
)

// SecretKey is the key the fake takes.
const SecretKey = "sk_test_fake"

// AccountID is the account the fake is.
const AccountID = "acct_fake"

// fastRetry retries quickly, for tests.
var fastRetry = resil.Retry{Attempts: 3, Delay: time.Millisecond, MaxDelay: 5 * time.Millisecond}

// Server is a fake Stripe. Its zero value is not usable; call New.
type Server struct {
	*httptest.Server

	// Now is the clock of the objects' created times.
	Now func() time.Time
	// FeePercent and FeeFixed make the fee of a charge: amount *
	// FeePercent / 1000 + FeeFixed. The defaults are Stripe's 2.9% + 30.
	FeePercent, FeeFixed int64
	// RefundStatus is the status a new refund takes; empty is succeeded.
	RefundStatus string
	// Unsettled hides the balance transactions of charges, as Stripe does
	// for a moment after a charge.
	Unsettled bool
	// Key is the secret key the fake takes; New sets SecretKey.
	Key string
	// Account is the ID of the account that the fake is, and Live whether it
	// says to be of live mode; New sets AccountID and test mode.
	Account string
	Live    bool
	// CheckoutURL starts the URL of each Checkout Session, which ends with
	// the session's ID; New sets Stripe's.
	CheckoutURL string

	// OnRequest, when set, is called with the path of each request before it
	// is served, so that a test can change things at that moment.
	OnRequest func(path string)

	mu           sync.Mutex
	intents      map[string]*intent
	sessions     map[string]*session
	refunds      map[string]*refund
	charges      map[string]*charge
	disputes     map[string]*dispute
	transactions []*transaction
	idempotent   map[string]stored
	failures     []failure
	lost         []string
	requests     []Request

	prices    map[string]*price
	customers map[string]*customer
	deleted   map[string]bool // the customers that were deleted, and whether they still list.
	subs      map[string]*subscription
	invoices  map[string]*invoice
	items     []*invoiceItem
}

// Request is a request the fake received.
type Request struct {
	Method, Path, IdempotencyKey string
	Form                         url.Values
}

type stored struct {
	fingerprint string
	status      int
	body        []byte
}

type failure struct {
	prefix string
	status int
	body   map[string]any
	times  int
}

type intent struct {
	ID               string            `json:"id"`
	Object           string            `json:"object"`
	Amount           int64             `json:"amount"`
	AmountReceived   int64             `json:"amount_received"`
	Currency         string            `json:"currency"`
	Status           string            `json:"status"`
	ClientSecret     string            `json:"client_secret"`
	Description      string            `json:"description,omitempty"`
	ReceiptEmail     string            `json:"receipt_email,omitempty"`
	Metadata         map[string]string `json:"metadata"`
	Created          int64             `json:"created"`
	Livemode         bool              `json:"livemode"`
	LastPaymentError map[string]any    `json:"last_payment_error"`
	LatestCharge     any               `json:"latest_charge"`

	charge  string
	invoice string
}

type charge struct {
	ID                 string `json:"id"`
	Object             string `json:"object"`
	Amount             int64  `json:"amount"`
	AmountRefunded     int64  `json:"amount_refunded"`
	Currency           string `json:"currency"`
	Disputed           bool   `json:"disputed"`
	Paid               bool   `json:"paid"`
	PaymentIntent      string `json:"payment_intent"`
	BalanceTransaction any    `json:"balance_transaction"`

	transaction string
}

type dispute struct {
	ID              string           `json:"id"`
	Object          string           `json:"object"`
	Amount          int64            `json:"amount"`
	Currency        string           `json:"currency"`
	Charge          string           `json:"charge"`
	PaymentIntent   string           `json:"payment_intent"`
	Reason          string           `json:"reason"`
	Status          string           `json:"status"`
	Created         int64            `json:"created"`
	EvidenceDetails map[string]int64 `json:"evidence_details"`
}

type session struct {
	ID                string            `json:"id"`
	Object            string            `json:"object"`
	Mode              string            `json:"mode"`
	Status            string            `json:"status"`
	PaymentStatus     string            `json:"payment_status"`
	URL               *string           `json:"url"`
	AmountTotal       int64             `json:"amount_total"`
	Currency          string            `json:"currency"`
	ClientReferenceID string            `json:"client_reference_id"`
	CustomerEmail     string            `json:"customer_email,omitempty"`
	SuccessURL        string            `json:"success_url"`
	CancelURL         string            `json:"cancel_url"`
	Metadata          map[string]string `json:"metadata"`
	PaymentIntent     *string           `json:"payment_intent"`
	Subscription      *string           `json:"subscription"`
	ExpiresAt         int64             `json:"expires_at"`
	Created           int64             `json:"created"`

	intentMetadata map[string]string
	description    string
	// Of a session in subscription mode.
	customer, price string
	subMetadata     map[string]string
	trialDays       int64
}

type refund struct {
	ID                 string            `json:"id"`
	Object             string            `json:"object"`
	Amount             int64             `json:"amount"`
	Currency           string            `json:"currency"`
	Charge             string            `json:"charge"`
	PaymentIntent      string            `json:"payment_intent"`
	Reason             *string           `json:"reason"`
	Status             string            `json:"status"`
	FailureReason      string            `json:"failure_reason,omitempty"`
	Metadata           map[string]string `json:"metadata"`
	BalanceTransaction *string           `json:"balance_transaction"`
	Created            int64             `json:"created"`
}

type transaction struct {
	ID          string `json:"id"`
	Object      string `json:"object"`
	Amount      int64  `json:"amount"`
	Fee         int64  `json:"fee"`
	Net         int64  `json:"net"`
	Currency    string `json:"currency"`
	Type        string `json:"type"`
	Source      string `json:"source"`
	Status      string `json:"status"`
	Created     int64  `json:"created"`
	AvailableOn int64  `json:"available_on"`
}

// New starts a fake. Close it when done.
func New() *Server {
	s := Unstarted()
	s.Server = httptest.NewServer(s.Handler())
	return s
}

// Unstarted returns a fake that serves nothing yet: serve its Handler on a
// listener of your own. Its embedded httptest.Server is nil, and so is
// Client.
func Unstarted() *Server {
	return &Server{
		Now: time.Now, FeePercent: 29, FeeFixed: 30, Key: SecretKey, Account: AccountID, CheckoutURL: "https://checkout.stripe.com/c/pay/",
		intents: map[string]*intent{}, sessions: map[string]*session{}, refunds: map[string]*refund{},
		charges: map[string]*charge{}, disputes: map[string]*dispute{}, idempotent: map[string]stored{},
		prices: map[string]*price{}, customers: map[string]*customer{}, deleted: map[string]bool{}, subs: map[string]*subscription{},
		invoices: map[string]*invoice{},
	}
}

// Handler returns the fake's API.
func (s *Server) Handler() http.Handler { return http.HandlerFunc(s.serve) }

// Client returns a till Stripe client of the fake, which retries quickly.
func (s *Server) Client() *stripe.Client {
	c, err := stripe.New(stripe.Config{SecretKey: s.Key, BaseURL: s.URL, Retry: fastRetry})
	if err != nil {
		panic(err)
	}
	return c
}

func id(prefix string) string { return prefix + strings.ToLower(rand.Text())[:24] }

// SetKey changes the key that the fake takes while it serves: the one before is
// refused from now on.
func (s *Server) SetKey(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Key = key
}

// SetAccount changes the account and the mode that the fake says to be.
func (s *Server) SetAccount(id string, live bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Account, s.Live = id, live
}

// Fail makes the next times requests whose path starts with prefix fail
// with status and Stripe's error body of type and code.
func (s *Server) Fail(prefix string, status int, errType, code, message string, times int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failures = append(s.failures, failure{prefix: prefix, status: status, times: times,
		body: map[string]any{"type": errType, "code": code, "message": message}})
}

// Requests returns the requests received so far.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	key := s.Key
	s.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer "+key {
		writeError(w, http.StatusUnauthorized, "invalid_request_error", "", "Invalid API Key provided.")
		return
	}
	if err := r.ParseForm(); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "", "Malformed request.")
		return
	}
	if s.OnRequest != nil {
		s.OnRequest(r.URL.Path)
	}
	form := r.Form
	key = r.Header.Get("Idempotency-Key")
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, Request{Method: r.Method, Path: r.URL.Path, IdempotencyKey: key, Form: form})
	for i, f := range s.failures {
		if f.times > 0 && strings.HasPrefix(r.URL.Path, f.prefix) {
			s.failures[i].times--
			w.Header().Set("Request-Id", id("req_"))
			writeJSON(w, f.status, map[string]any{"error": f.body})
			return
		}
	}
	// The connection is closed without an answer.
	lost := r.Method != http.MethodGet && slices.ContainsFunc(s.lost, func(prefix string) bool { return strings.HasPrefix(r.URL.Path, prefix) })
	fingerprint := r.Method + " " + r.URL.Path + "?" + form.Encode()
	if r.Method == http.MethodPost && key != "" {
		if prev, ok := s.idempotent[key]; ok {
			if prev.fingerprint != fingerprint {
				writeError(w, http.StatusBadRequest, "idempotency_error", "",
					"Keys for idempotent requests can only be used with the same parameters they were first used with.")
				return
			}
			if lost {
				panic(http.ErrAbortHandler)
			}
			w.Header().Set("Idempotent-Replayed", "true")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(prev.status)
			_, _ = w.Write(prev.body)
			return
		}
	}
	rec := httptest.NewRecorder()
	s.route(rec, r.Method, r.URL.Path, form)
	if r.Method == http.MethodPost && key != "" && rec.Code < 500 {
		s.idempotent[key] = stored{fingerprint: fingerprint, status: rec.Code, body: rec.Body.Bytes()}
	}
	if lost {
		panic(http.ErrAbortHandler)
	}
	maps.Copy(w.Header(), rec.Header())
	w.WriteHeader(rec.Code)
	_, _ = w.Write(rec.Body.Bytes())
}

func (s *Server) route(w http.ResponseWriter, method, path string, form url.Values) {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	switch {
	case method == http.MethodGet && path == "/v1/account":
		writeJSON(w, http.StatusOK, map[string]any{"id": s.Account, "object": "account", "business_profile": map[string]any{"name": "Fake shop"}})
	case method == http.MethodGet && path == "/v1/balance":
		writeJSON(w, http.StatusOK, map[string]any{"object": "balance", "livemode": s.Live, "available": []any{}, "pending": []any{}})
	case method == http.MethodPost && path == "/v1/payment_intents":
		s.createIntent(w, form)
	case method == http.MethodGet && len(parts) == 3 && parts[1] == "payment_intents":
		s.getIntent(w, parts[2], form["expand[]"])
	case method == http.MethodPost && len(parts) == 4 && parts[1] == "payment_intents" && parts[3] == "cancel":
		s.cancelIntent(w, parts[2])
	case method == http.MethodPost && len(parts) == 4 && parts[1] == "payment_intents" && parts[3] == "confirm":
		s.confirmIntent(w, parts[2], form.Get("payment_method"))
	case method == http.MethodGet && len(parts) == 3 && parts[1] == "charges":
		ch, ok := s.charges[parts[2]]
		if !ok {
			missing(w, "charge", parts[2])
			return
		}
		writeJSON(w, http.StatusOK, ch)
	case method == http.MethodPost && path == "/v1/checkout/sessions":
		s.createSession(w, form)
	case method == http.MethodGet && len(parts) == 4 && parts[1] == "checkout":
		s.getSession(w, parts[3])
	case method == http.MethodPost && len(parts) == 5 && parts[1] == "checkout" && parts[4] == "expire":
		s.expireSession(w, parts[3])
	case method == http.MethodGet && path == "/v1/refunds":
		s.listRefunds(w, form)
	case method == http.MethodPost && path == "/v1/refunds":
		s.createRefund(w, form)
	case method == http.MethodGet && len(parts) == 3 && parts[1] == "refunds":
		s.getRefund(w, parts[2])
	case method == http.MethodGet && len(parts) == 3 && parts[1] == "disputes":
		d, ok := s.disputes[parts[2]]
		if !ok {
			missing(w, "dispute", parts[2])
			return
		}
		writeJSON(w, http.StatusOK, d)
	case method == http.MethodGet && path == "/v1/balance_transactions":
		s.listTransactions(w, form)
	case method == http.MethodGet && len(parts) == 3 && parts[1] == "prices":
		s.getPrice(w, parts[2])
	case method == http.MethodPost && path == "/v1/customers":
		s.createCustomer(w, form)
	case method == http.MethodGet && len(parts) == 3 && parts[1] == "customers":
		if c, ok := s.customers[parts[2]]; ok {
			writeJSON(w, http.StatusOK, map[string]any{"id": c.id, "object": "customer", "metadata": c.metadata})
		} else if _, ok := s.deleted[parts[2]]; ok {
			writeJSON(w, http.StatusOK, map[string]any{"id": parts[2], "object": "customer", "deleted": true})
		} else {
			missing(w, "customer", parts[2])
		}
	case method == http.MethodPost && path == "/v1/subscriptions":
		s.createSubscription(w, form)
	case method == http.MethodGet && len(parts) == 3 && parts[1] == "subscriptions":
		s.getSubscription(w, parts[2], form["expand[]"])
	case method == http.MethodPost && len(parts) == 3 && parts[1] == "subscriptions":
		s.updateSubscription(w, parts[2], form)
	case method == http.MethodDelete && len(parts) == 3 && parts[1] == "subscriptions":
		s.cancelSubscription(w, parts[2], form["expand[]"])
	case method == http.MethodGet && path == "/v1/subscriptions":
		s.listSubscriptions(w, form)
	case method == http.MethodGet && path == "/v1/checkout/sessions":
		s.listSessions(w, form)
	case method == http.MethodGet && path == "/v1/invoices":
		s.listInvoices(w, form)
	case method == http.MethodPost && len(parts) == 3 && parts[1] == "invoices":
		s.updateInvoice(w, parts[2], form)
	case method == http.MethodPost && len(parts) == 4 && parts[1] == "invoices" && parts[3] == "void":
		s.voidInvoice(w, parts[2])
	case method == http.MethodGet && path == "/v1/invoiceitems":
		s.listInvoiceItems(w, form)
	case method == http.MethodDelete && len(parts) == 3 && parts[1] == "invoiceitems":
		s.deleteInvoiceItem(w, parts[2])
	case method == http.MethodGet && len(parts) == 3 && parts[1] == "invoices":
		s.getInvoice(w, parts[2], form["expand[]"])
	case method == http.MethodGet && path == "/v1/invoice_payments":
		s.listInvoicePayments(w, form)
	default:
		writeError(w, http.StatusNotFound, "invalid_request_error", "", "Unrecognized request URL ("+method+": "+path+").")
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, errType, code, message string) {
	body := map[string]any{"type": errType, "message": message}
	if code != "" {
		body["code"] = code
	}
	writeJSON(w, status, map[string]any{"error": body})
}

func missing(w http.ResponseWriter, kind, objectID string) {
	writeError(w, http.StatusNotFound, "invalid_request_error", "resource_missing", fmt.Sprintf("No such %s: '%s'", kind, objectID))
}

// metadata reads prefix[key] parameters.
func metadata(form url.Values, prefix string) map[string]string {
	m := map[string]string{}
	for k, v := range form {
		if key, ok := strings.CutPrefix(k, prefix+"["); ok && strings.HasSuffix(key, "]") && !strings.Contains(key, "[") {
			m[strings.TrimSuffix(key, "]")] = v[0]
		}
	}
	return m
}

func (s *Server) createIntent(w http.ResponseWriter, form url.Values) {
	amount, err := strconv.ParseInt(form.Get("amount"), 10, 64)
	if err != nil || amount < 1 {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "parameter_invalid_integer", "Invalid integer: "+form.Get("amount"))
		return
	}
	if len(form.Get("currency")) != 3 {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "parameter_missing", "Missing required param: currency.")
		return
	}
	pi := s.newIntent(amount, form.Get("currency"), metadata(form, "metadata"))
	pi.Description, pi.ReceiptEmail = form.Get("description"), form.Get("receipt_email")
	writeJSON(w, http.StatusOK, pi)
}

func (s *Server) newIntent(amount int64, currency string, meta map[string]string) *intent {
	pi := &intent{ID: id("pi_"), Object: "payment_intent", Amount: amount, Currency: strings.ToLower(currency),
		Status: stripe.RequiresPaymentMethod, Metadata: meta, Created: s.Now().Unix()}
	pi.ClientSecret = pi.ID + "_secret_" + strings.ToLower(rand.Text())[:16]
	s.intents[pi.ID] = pi
	return pi
}

// view returns the intent as Stripe shows it, with its latest charge
// expanded as far as expand asks.
func (s *Server) view(pi *intent, expand []string) intent {
	out := *pi
	out.LatestCharge = nil
	if pi.charge == "" {
		return out
	}
	out.LatestCharge = pi.charge
	if slices.Contains(expand, "latest_charge") || slices.Contains(expand, "latest_charge.balance_transaction") {
		ch := *s.charges[pi.charge]
		ch.BalanceTransaction = nil
		if ch.transaction != "" && !s.Unsettled {
			ch.BalanceTransaction = ch.transaction
		}
		if slices.Contains(expand, "latest_charge.balance_transaction") && ch.BalanceTransaction != nil {
			ch.BalanceTransaction = s.transaction(ch.transaction)
		}
		out.LatestCharge = ch
	}
	return out
}

func (s *Server) transaction(id string) *transaction {
	for _, t := range s.transactions {
		if t.ID == id {
			return t
		}
	}
	return nil
}

func (s *Server) getIntent(w http.ResponseWriter, piID string, expand []string) {
	pi, ok := s.intents[piID]
	if !ok {
		missing(w, "payment_intent", piID)
		return
	}
	writeJSON(w, http.StatusOK, s.view(pi, expand))
}

func (s *Server) cancelIntent(w http.ResponseWriter, piID string) {
	pi, ok := s.intents[piID]
	if !ok {
		missing(w, "payment_intent", piID)
		return
	}
	if pi.Status == stripe.Succeeded || pi.Status == stripe.Canceled || pi.Status == stripe.Processing {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "payment_intent_unexpected_state",
			"You cannot cancel this PaymentIntent because it has a status of "+pi.Status+".")
		return
	}
	pi.Status = stripe.Canceled
	writeJSON(w, http.StatusOK, s.view(pi, nil))
}

func (s *Server) confirmIntent(w http.ResponseWriter, piID, method string) {
	pi, ok := s.intents[piID]
	if !ok {
		missing(w, "payment_intent", piID)
		return
	}
	if pi.Status != stripe.RequiresPaymentMethod && pi.Status != stripe.RequiresAction {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "payment_intent_unexpected_state",
			"This PaymentIntent's status is "+pi.Status+".")
		return
	}
	s.pay(pi, method)
	if pi.Status == stripe.RequiresPaymentMethod {
		writeJSON(w, http.StatusPaymentRequired, map[string]any{"error": pi.LastPaymentError})
		return
	}
	writeJSON(w, http.StatusOK, s.view(pi, nil))
}

// pay applies a test payment method to an intent.
func (s *Server) pay(pi *intent, method string) {
	switch method {
	case CardDeclined:
		ch := s.newCharge(pi, false, "")
		pi.charge = ch.ID
		pi.Status = stripe.RequiresPaymentMethod
		pi.LastPaymentError = map[string]any{"type": "card_error", "code": "card_declined", "decline_code": "generic_decline",
			"message": "Your card was declined."}
	case CardThreeDS:
		pi.Status = stripe.RequiresAction
	case BankDebit:
		pi.Status = stripe.Processing
	default:
		currency := pi.Currency
		if method == CardEUR {
			currency = "eur"
		}
		ch := s.newCharge(pi, true, currency)
		pi.charge, pi.Status, pi.AmountReceived, pi.LastPaymentError = ch.ID, stripe.Succeeded, pi.Amount, nil
	}
	if pi.invoice != "" {
		s.invoiceAttempted(pi, method)
	}
}

func (s *Server) newCharge(pi *intent, paid bool, settle string) *charge {
	ch := &charge{ID: id("ch_"), Object: "charge", Amount: pi.Amount, Currency: pi.Currency, Paid: paid, PaymentIntent: pi.ID}
	if paid {
		amount := pi.Amount
		if settle != pi.Currency {
			amount = amount * 92 / 100
		}
		fee := amount*s.FeePercent/1000 + s.FeeFixed
		t := s.addTransaction("charge", ch.ID, amount, fee, settle)
		ch.transaction = t.ID
	}
	s.charges[ch.ID] = ch
	return ch
}

func (s *Server) addTransaction(kind, source string, amount, fee int64, currency string) *transaction {
	now := s.Now()
	t := &transaction{ID: id("txn_"), Object: "balance_transaction", Amount: amount, Fee: fee, Net: amount - fee,
		Currency: strings.ToLower(currency), Type: kind, Source: source, Status: "pending",
		Created: now.Unix(), AvailableOn: now.Add(48 * time.Hour).Unix()}
	s.transactions = append(s.transactions, t)
	return t
}

// Pay confirms an intent with a test payment method, as the customer's
// client does.
func (s *Server) Pay(piID, method string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pi, ok := s.intents[piID]
	if !ok {
		panic("stripetest: no intent " + piID)
	}
	s.pay(pi, method)
}

// NewIntent makes an intent outside till, as another integration of the
// account or someone with its key can, and returns its ID.
func (s *Server) NewIntent(amount int64, currency string, meta map[string]string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.newIntent(amount, currency, meta).ID
}

// SetAmount changes what an intent not yet paid asks for, as an update
// through Stripe's API does.
func (s *Server) SetAmount(piID string, amount int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pi, ok := s.intents[piID]
	if !ok {
		panic("stripetest: no intent " + piID)
	}
	pi.Amount = amount
}

// Intent returns an intent as Stripe shows it.
func (s *Server) Intent(piID string) stripe.PaymentIntent {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out stripe.PaymentIntent
	b, _ := json.Marshal(s.view(s.intents[piID], []string{"latest_charge.balance_transaction"}))
	_ = json.Unmarshal(b, &out)
	return out
}

// Dispute marks the charge of an intent disputed as fraudulent, with
// evidence due in a week, and withdraws its amount and Stripe's dispute fee
// from the balance. It returns the balance transaction; the dispute's ID is
// DisputeID's.
func (s *Server) Dispute(piID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dispute(piID)
}

func (s *Server) dispute(piID string) string {
	ch := s.charges[s.intents[piID].charge]
	ch.Disputed = true
	d := &dispute{ID: "du_" + ch.ID[3:], Object: "dispute", Amount: ch.Amount, Currency: ch.Currency, Charge: ch.ID, PaymentIntent: piID,
		Reason: "fraudulent", Status: "needs_response", Created: s.Now().Unix(),
		EvidenceDetails: map[string]int64{"due_by": s.Now().Add(7 * 24 * time.Hour).Unix()}}
	s.disputes[d.ID] = d
	return s.addTransaction("adjustment", d.ID, -ch.Amount, 1500, ch.Currency).ID
}

// DisputeID returns the ID of the dispute of an intent's charge.
func (s *Server) DisputeID(piID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return "du_" + s.intents[piID].charge[3:]
}

// SetDispute changes the status of a dispute.
func (s *Server) SetDispute(duID, status string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.disputes[duID].Status = status
}

// Payout pays amount of the balance out to the bank.
func (s *Server) Payout(amount int64, currency string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addTransaction("payout", id("po_"), -amount, 0, currency).ID
}

func (s *Server) createSession(w http.ResponseWriter, form url.Values) {
	if form.Get("mode") == "subscription" {
		s.createSubscriptionSession(w, form)
		return
	}
	if form.Get("mode") != "payment" {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "parameter_invalid_empty", "mode must be payment or subscription.")
		return
	}
	amount, err := strconv.ParseInt(form.Get("line_items[0][price_data][unit_amount]"), 10, 64)
	if err != nil || amount < 1 {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "parameter_invalid_integer", "Invalid unit_amount.")
		return
	}
	if form.Get("success_url") == "" {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "parameter_missing", "Missing required param: success_url.")
		return
	}
	now := s.Now()
	cs := &session{ID: id("cs_test_"), Object: "checkout.session", Mode: "payment", Status: "open", PaymentStatus: "unpaid",
		AmountTotal: amount, Currency: form.Get("line_items[0][price_data][currency]"),
		ClientReferenceID: form.Get("client_reference_id"), CustomerEmail: form.Get("customer_email"),
		SuccessURL: form.Get("success_url"), CancelURL: form.Get("cancel_url"),
		Metadata: metadata(form, "metadata"), ExpiresAt: now.Add(24 * time.Hour).Unix(), Created: now.Unix(),
		intentMetadata: metadata(form, "payment_intent_data[metadata]"), description: form.Get("payment_intent_data[description]")}
	u := s.CheckoutURL + cs.ID
	cs.URL = &u
	s.sessions[cs.ID] = cs
	writeJSON(w, http.StatusOK, cs)
}

func (s *Server) getSession(w http.ResponseWriter, csID string) {
	cs, ok := s.sessions[csID]
	if !ok {
		missing(w, "checkout.session", csID)
		return
	}
	writeJSON(w, http.StatusOK, cs)
}

func (s *Server) expireSession(w http.ResponseWriter, csID string) {
	cs, ok := s.sessions[csID]
	if !ok {
		missing(w, "checkout.session", csID)
		return
	}
	if cs.Status != "open" {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "", "Only Checkout Sessions with a status of open can be expired.")
		return
	}
	cs.Status, cs.URL = "expired", nil
	writeJSON(w, http.StatusOK, cs)
}

// Complete pays an open Checkout Session with a test payment method, as
// the customer does on Stripe's page, and returns its intent's ID.
func (s *Server) Complete(csID, method string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	cs, ok := s.sessions[csID]
	if !ok {
		panic("stripetest: no session " + csID)
	}
	if cs.Mode == "subscription" {
		return s.completeSubscription(cs, method)
	}
	pi := s.newIntent(cs.AmountTotal, cs.Currency, cs.intentMetadata)
	pi.Description = cs.description
	cs.PaymentIntent = &pi.ID
	s.pay(pi, method)
	if pi.Status == stripe.Succeeded {
		cs.Status, cs.PaymentStatus, cs.URL = "complete", "paid", nil
	}
	return pi.ID
}

// Expire expires an open session, as Stripe does after its expires_at.
func (s *Server) Expire(csID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cs := s.sessions[csID]
	cs.Status, cs.URL = "expired", nil
}

func (s *Server) createRefund(w http.ResponseWriter, form url.Values) {
	piID := form.Get("payment_intent")
	pi, ok := s.intents[piID]
	if !ok {
		missing(w, "payment_intent", piID)
		return
	}
	if pi.Status != stripe.Succeeded {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "charge_not_refundable", "This PaymentIntent does not have a successful charge to refund.")
		return
	}
	ch := s.charges[pi.charge]
	left := ch.Amount - ch.AmountRefunded
	amount := left
	if form.Get("amount") != "" {
		amount, _ = strconv.ParseInt(form.Get("amount"), 10, 64)
	}
	if amount < 1 || amount > left {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "amount_too_large",
			fmt.Sprintf("Refund amount ($%d) is greater than unrefunded amount on charge ($%d)", amount, left))
		return
	}
	rf := &refund{ID: id("re_"), Object: "refund", Amount: amount, Currency: pi.Currency, Charge: ch.ID, PaymentIntent: pi.ID,
		Status: "succeeded", Metadata: metadata(form, "metadata"), Created: s.Now().Unix()}
	if reason := form.Get("reason"); reason != "" {
		rf.Reason = &reason
	}
	if s.RefundStatus != "" {
		rf.Status = s.RefundStatus
	}
	s.refunds[rf.ID] = rf
	if rf.Status == "succeeded" || rf.Status == "pending" {
		s.settleRefund(rf, ch)
	}
	writeJSON(w, http.StatusOK, rf)
}

func (s *Server) settleRefund(rf *refund, ch *charge) {
	ch.AmountRefunded += rf.Amount
	t := s.addTransaction("refund", rf.ID, -rf.Amount, 0, rf.Currency)
	rf.BalanceTransaction = &t.ID
}

// RefundDashboard refunds amount of an intent as someone in Stripe's
// dashboard does, without till's metadata, and returns the refund's ID.
func (s *Server) RefundDashboard(piID string, amount int64) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	pi := s.intents[piID]
	ch := s.charges[pi.charge]
	rf := &refund{ID: id("re_"), Object: "refund", Amount: amount, Currency: pi.Currency, Charge: ch.ID, PaymentIntent: pi.ID,
		Status: "succeeded", Metadata: map[string]string{}, Created: s.Now().Unix()}
	s.refunds[rf.ID] = rf
	s.settleRefund(rf, ch)
	return rf.ID
}

// SetRefund changes the status of a refund, as Stripe does when it learns
// the outcome.
func (s *Server) SetRefund(reID, status, failure string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rf := s.refunds[reID]
	rf.Status, rf.FailureReason = status, failure
	if status == "failed" || status == "canceled" {
		s.charges[rf.Charge].AmountRefunded -= rf.Amount
		s.addTransaction("refund_failure", rf.ID, rf.Amount, 0, rf.Currency)
	}
}

func (s *Server) getRefund(w http.ResponseWriter, reID string) {
	rf, ok := s.refunds[reID]
	if !ok {
		missing(w, "refund", reID)
		return
	}
	writeJSON(w, http.StatusOK, rf)
}

func (s *Server) listTransactions(w http.ResponseWriter, form url.Values) {
	gte, _ := strconv.ParseInt(form.Get("created[gte]"), 10, 64)
	lt, err := strconv.ParseInt(form.Get("created[lt]"), 10, 64)
	if err != nil {
		lt = 1 << 62
	}
	limit, err := strconv.Atoi(form.Get("limit"))
	if err != nil || limit < 1 || limit > 100 {
		limit = 10
	}
	// Newest first, as Stripe lists them.
	var all []*transaction
	for _, t := range slices.Backward(s.transactions) {
		if t.Created >= gte && t.Created < lt {
			all = append(all, t)
		}
	}
	if after := form.Get("starting_after"); after != "" {
		i := slices.IndexFunc(all, func(t *transaction) bool { return t.ID == after })
		all = all[i+1:]
	}
	more := len(all) > limit
	if more {
		all = all[:limit]
	}
	writeJSON(w, http.StatusOK, map[string]any{"object": "list", "url": "/v1/balance_transactions", "data": all, "has_more": more})
}

// Event returns a webhook event of type about the object with id, as
// Stripe sends it: the object in full, as Stripe shows it now.
func (s *Server) Event(eventType, objectID string) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	var obj any
	switch {
	case strings.HasPrefix(objectID, "pi_"):
		obj = s.view(s.intents[objectID], nil)
	case strings.HasPrefix(objectID, "cs_"):
		obj = s.sessions[objectID]
	case strings.HasPrefix(objectID, "re_"):
		obj = s.refunds[objectID]
	case strings.HasPrefix(objectID, "ch_"):
		obj = s.charges[objectID]
	case strings.HasPrefix(objectID, "sub_"):
		obj = s.subscriptionView(s.subs[objectID], nil)
	case strings.HasPrefix(objectID, "in_"):
		obj = s.invoiceView(s.invoices[objectID], nil)
	case strings.HasPrefix(objectID, "du_"):
		if d, ok := s.disputes[objectID]; ok {
			obj = d
		} else {
			obj = &dispute{ID: objectID, Object: "dispute", Charge: "ch_" + objectID[3:], Status: "needs_response"}
		}
	default:
		obj = map[string]any{"id": objectID, "object": "unknown"}
	}
	b, _ := json.Marshal(map[string]any{
		"id": id("evt_"), "object": "event", "api_version": "2026-11-17.clover", "created": s.Now().Unix(),
		"livemode": false, "pending_webhooks": 1, "type": eventType, "data": map[string]any{"object": obj},
		"request": map[string]any{"id": nil, "idempotency_key": nil},
	})
	return b
}

// Deliver posts a signed event to url, as Stripe does, and returns the
// status the endpoint answered.
func Deliver(ctx context.Context, url, secret string, payload []byte, at time.Time) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("User-Agent", "Stripe/1.0 (+https://stripe.com/docs/webhooks)")
	req.Header.Set("Stripe-Signature", stripe.SignatureHeaderValue(at, payload, secret))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	_ = resp.Body.Close()
	return resp.StatusCode, nil
}
