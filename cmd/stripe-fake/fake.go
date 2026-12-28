package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/luminyra/till/internal/adapter/fakestate"
	"github.com/luminyra/till/internal/adapter/stripe"
	"github.com/luminyra/till/internal/adapter/stripe/stripetest"
)

// event is an event to post: its type and the ID of its object, which is
// read when it is posted.
type event struct {
	typ, object string
	at          time.Time
}

// fake is the fake Stripe, its pages and its control API.
type fake struct {
	cfg    config
	stripe *stripetest.Server
	state  *fakestate.File
	log    *slog.Logger
	events chan event
	client *http.Client
	// retries are the waits between attempts to post an event.
	retries []time.Duration
}

func newFake(cfg config, logger *slog.Logger) (*fake, error) {
	s := stripetest.Unstarted()
	s.Key = cfg.key
	s.CheckoutURL = strings.TrimSuffix(cfg.publicURL, "/") + "/checkout/"
	state, err := fakestate.Open(cfg.stateFile, map[string]fakestate.Keeper{"stripe": s})
	if err != nil {
		return nil, err
	}
	for _, p := range cfg.prices {
		s.AddPrice(p.id, p.amount, p.currency, p.interval, p.count)
	}
	return &fake{cfg: cfg, stripe: s, state: state, log: logger, events: make(chan event, 1024),
		client:  &http.Client{Timeout: 15 * time.Second},
		retries: []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 15 * time.Second, 30 * time.Second}}, nil
}

func (f *fake) handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/v1/", http.HandlerFunc(f.api))
	mux.HandleFunc("GET /{$}", f.home)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	mux.HandleFunc("GET /checkout/{id}", f.checkoutPage)
	mux.HandleFunc("POST /checkout/{id}", f.checkoutSubmit)
	mux.HandleFunc("GET /pay/{secret}", f.payPage)
	mux.HandleFunc("POST /pay/{secret}", f.paySubmit)
	mux.HandleFunc("POST /fake/payment_intents/{id}/confirm", f.controlConfirm)
	mux.HandleFunc("POST /fake/checkout/sessions/{id}/complete", f.controlComplete)
	mux.HandleFunc("POST /fake/checkout/sessions/{id}/expire", f.controlExpire)
	mux.HandleFunc("POST /fake/subscriptions/{id}/renew", f.controlRenew)
	mux.HandleFunc("POST /fake/subscriptions/{id}/trial_will_end", f.controlTrialWillEnd)
	mux.HandleFunc("POST /fake/payment_intents/{id}/dispute", f.controlDispute)
	mux.HandleFunc("POST /fake/payment_intents/{id}/dispute/close", f.controlCloseDispute)
	mux.HandleFunc("POST /fake/payouts", f.controlPayout)
	return f.state.Handler(mux, func(err error) { f.log.Error("state not written", slog.Any("error", err)) })
}

// emit queues events about objects, to post after cfg.webhookDelay.
func (f *fake) emit(events ...event) {
	if f.cfg.webhookURL == "" {
		return
	}
	at := time.Now().Add(f.cfg.webhookDelay)
	for _, e := range events {
		e.at = at
		select {
		case f.events <- e:
		default:
			f.log.Warn("too many events waiting; dropped one", slog.String("type", e.typ), slog.String("object", e.object))
		}
	}
}

// deliver posts the queued events in order until ctx is done.
func (f *fake) deliver(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case e := <-f.events:
			if wait := time.Until(e.at); wait > 0 {
				select {
				case <-ctx.Done():
					return
				case <-time.After(wait):
				}
			}
			f.post(ctx, e)
		}
	}
}

// post posts one event, retrying while the endpoint fails, as Stripe does
// in a shorter time.
func (f *fake) post(ctx context.Context, e event) {
	payload := f.stripe.Event(e.typ, e.object)
	for attempt := 0; ; attempt++ {
		status, err := deliver(ctx, f.client, f.cfg.webhookURL, f.cfg.webhookSecret, payload)
		if err == nil && status >= 200 && status < 300 {
			f.log.Info("event posted", slog.String("type", e.typ), slog.String("object", e.object), slog.Int("status", status))
			return
		}
		if attempt >= len(f.retries) {
			f.log.Warn("event dropped", slog.String("type", e.typ), slog.String("object", e.object), slog.Int("status", status), slog.Any("error", err))
			return
		}
		f.log.Info("event not taken; retrying", slog.String("type", e.typ), slog.String("object", e.object), slog.Int("status", status), slog.Any("error", err))
		select {
		case <-ctx.Done():
			return
		case <-time.After(f.retries[attempt]):
		}
	}
}

// deliver posts a signed event, as stripetest.Deliver does, with client.
func deliver(ctx context.Context, client *http.Client, url, secret string, payload []byte) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("User-Agent", "Stripe/1.0 (+https://stripe.com/docs/webhooks) stripe-fake")
	req.Header.Set("Stripe-Signature", stripe.SignatureHeaderValue(time.Now(), payload, secret))
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	_ = resp.Body.Close()
	return resp.StatusCode, nil
}

// capture keeps what a handler wrote, besides writing it.
type capture struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
}

func (c *capture) WriteHeader(status int) {
	c.status = status
	c.ResponseWriter.WriteHeader(status)
}

func (c *capture) Write(b []byte) (int, error) {
	if c.status == 0 {
		c.status = http.StatusOK
	}
	c.body.Write(b)
	return c.ResponseWriter.Write(b)
}

// api serves Stripe's API to till, and posts the events of the changes
// till made.
func (f *fake) api(w http.ResponseWriter, r *http.Request) {
	if key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok && key != f.cfg.key &&
		(strings.HasPrefix(key, "sk_live_") || strings.HasPrefix(key, "rk_live_") || looksReal(key)) {
		f.log.Error("a request carried what looks like a real Stripe key; the fake is not Stripe, refused it",
			slog.String("path", r.URL.Path))
	}
	c := &capture{ResponseWriter: w}
	f.stripe.Handler().ServeHTTP(c, r)
	if r.Method == http.MethodGet || c.status < 200 || c.status > 299 || w.Header().Get("Idempotent-Replayed") == "true" {
		return
	}
	var obj struct {
		ID            string          `json:"id"`
		Status        string          `json:"status"`
		LatestInvoice json.RawMessage `json:"latest_invoice"`
		Charge        string          `json:"charge"`
	}
	if json.Unmarshal(c.body.Bytes(), &obj) != nil || obj.ID == "" {
		return
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case len(parts) == 4 && parts[1] == "payment_intents" && parts[3] == "cancel":
		f.emit(event{typ: "payment_intent.canceled", object: obj.ID})
	case len(parts) == 4 && parts[1] == "payment_intents" && parts[3] == "confirm":
		f.emitIntent(obj.ID)
	case len(parts) == 5 && parts[1] == "checkout" && parts[4] == "expire":
		f.emit(event{typ: "checkout.session.expired", object: obj.ID})
	case r.URL.Path == "/v1/refunds":
		f.emit(event{typ: "refund.created", object: obj.ID}, event{typ: "charge.refunded", object: obj.Charge})
	case r.URL.Path == "/v1/subscriptions":
		f.emit(event{typ: "customer.subscription.created", object: obj.ID})
		if inv := objectID(obj.LatestInvoice); inv != "" {
			f.emitInvoice(inv, "invoice.finalized")
		}
	case len(parts) == 3 && parts[1] == "subscriptions" && r.Method == http.MethodPost:
		f.emit(event{typ: "customer.subscription.updated", object: obj.ID})
	case len(parts) == 3 && parts[1] == "subscriptions" && r.Method == http.MethodDelete:
		f.emit(event{typ: "customer.subscription.deleted", object: obj.ID})
	}
}

// objectID reads an ID, or the ID of an expanded object.
func objectID(raw json.RawMessage) string {
	var id string
	if json.Unmarshal(raw, &id) == nil {
		return id
	}
	var obj struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &obj)
	return obj.ID
}

// emitInvoice posts invoice.paid for a paid invoice, otherwise open.
func (f *fake) emitInvoice(invoiceID, open string) {
	if inv, err := f.stripe.LookupInvoice(invoiceID); err == nil && inv.Status == stripe.InvoicePaid {
		f.emit(event{typ: "invoice.paid", object: invoiceID})
		return
	}
	f.emit(event{typ: open, object: invoiceID})
}

// emitIntent posts what an attempt to pay an intent did: to the intent,
// and to its invoice and subscription.
func (f *fake) emitIntent(piID string) {
	pi, err := f.stripe.LookupIntent(piID)
	if err != nil {
		return
	}
	switch pi.Status {
	case stripe.Succeeded:
		f.emit(event{typ: "payment_intent.succeeded", object: pi.ID})
		if pi.Invoice != "" {
			f.emit(event{typ: "invoice.paid", object: pi.Invoice}, event{typ: "customer.subscription.updated", object: pi.Subscription})
		}
	case stripe.RequiresAction:
		f.emit(event{typ: "payment_intent.requires_action", object: pi.ID})
	case stripe.RequiresPaymentMethod:
		f.emit(event{typ: "payment_intent.payment_failed", object: pi.ID})
		if pi.Invoice != "" {
			f.emit(event{typ: "invoice.payment_failed", object: pi.Invoice}, event{typ: "customer.subscription.updated", object: pi.Subscription})
		}
	}
}

// emitSession posts what completing a Checkout Session did.
func (f *fake) emitSession(cs stripetest.SessionInfo) {
	if cs.Status != "complete" {
		if cs.PaymentIntent != "" {
			f.emitIntent(cs.PaymentIntent)
		}
		return
	}
	f.emit(event{typ: "checkout.session.completed", object: cs.ID})
	if cs.Subscription != "" {
		f.emit(event{typ: "customer.subscription.created", object: cs.Subscription})
		invoice, intent := f.stripe.LatestInvoice(cs.Subscription)
		if intent != "" {
			f.emitIntent(intent)
			return
		}
		f.emit(event{typ: "invoice.paid", object: invoice})
		return
	}
	f.emitIntent(cs.PaymentIntent)
}

// emitRenewal posts what renewing a subscription did.
func (f *fake) emitRenewal(subID string, r stripetest.Renewal) {
	if r.Invoice == "" {
		f.emit(event{typ: "customer.subscription.deleted", object: subID})
		return
	}
	f.emit(event{typ: "invoice.created", object: r.Invoice}, event{typ: "invoice.finalized", object: r.Invoice})
	inv, err := f.stripe.LookupInvoice(r.Invoice)
	if err == nil && inv.Attempted {
		f.emitIntent(r.PaymentIntent)
		return
	}
	f.emit(event{typ: "customer.subscription.updated", object: subID})
}

// methods are the test payment methods the pages and the control API take.
var methods = map[string]bool{
	stripetest.CardVisa: true, stripetest.CardDeclined: true, stripetest.CardThreeDS: true, stripetest.CardEUR: true,
}

// method reads the payment method of a control request, pm_card_visa by
// default.
func method(r *http.Request) (string, error) {
	m := r.FormValue("payment_method")
	if m == "" {
		return stripetest.CardVisa, nil
	}
	if !methods[m] {
		return "", errors.New("payment_method must be pm_card_visa, pm_card_chargeDeclined, pm_card_threeDSecure2Required or pm_card_settle_eur")
	}
	return m, nil
}

// intentID reads a PaymentIntent's ID from its ID or its client secret.
func intentID(s string) string {
	id, _, _ := strings.Cut(s, "_secret_")
	return id
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeErr answers a control request with Stripe's error body.
func writeErr(w http.ResponseWriter, err error) {
	status := http.StatusBadRequest
	if errors.Is(err, stripetest.ErrNotFound) {
		status = http.StatusNotFound
	}
	writeJSON(w, status, map[string]any{"error": map[string]any{"type": "invalid_request_error", "message": err.Error()}})
}

func (f *fake) controlConfirm(w http.ResponseWriter, r *http.Request) {
	m, err := method(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	pi, err := f.stripe.Confirm(intentID(r.PathValue("id")), m)
	if err != nil {
		writeErr(w, err)
		return
	}
	f.emitIntent(pi.ID)
	writeJSON(w, http.StatusOK, map[string]any{"id": pi.ID, "object": "payment_intent", "status": pi.Status,
		"amount": pi.Amount, "currency": pi.Currency, "invoice": pi.Invoice, "subscription": pi.Subscription})
}

func sessionJSON(cs stripetest.SessionInfo) map[string]any {
	return map[string]any{"id": cs.ID, "object": "checkout.session", "mode": cs.Mode, "status": cs.Status,
		"payment_intent": cs.PaymentIntent, "subscription": cs.Subscription}
}

func (f *fake) controlComplete(w http.ResponseWriter, r *http.Request) {
	m, err := method(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	cs, err := f.stripe.CompleteSession(r.PathValue("id"), m)
	if err != nil {
		writeErr(w, err)
		return
	}
	f.emitSession(cs)
	writeJSON(w, http.StatusOK, sessionJSON(cs))
}

func (f *fake) controlExpire(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := f.stripe.ExpireSession(id); err != nil {
		writeErr(w, err)
		return
	}
	f.emit(event{typ: "checkout.session.expired", object: id})
	cs, _ := f.stripe.LookupSession(id)
	writeJSON(w, http.StatusOK, sessionJSON(cs))
}

func (f *fake) controlRenew(w http.ResponseWriter, r *http.Request) {
	m := ""
	if r.FormValue("payment_method") != "" {
		var err error
		if m, err = method(r); err != nil {
			writeErr(w, err)
			return
		}
	}
	id := r.PathValue("id")
	rn, err := f.stripe.RenewSubscription(id, m)
	if err != nil {
		writeErr(w, err)
		return
	}
	f.emitRenewal(id, rn)
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "object": "subscription", "status": rn.Status,
		"latest_invoice": rn.Invoice, "payment_intent": rn.PaymentIntent})
}

// controlTrialWillEnd posts the warning Stripe sends three days before a
// trial ends.
func (f *fake) controlTrialWillEnd(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	status, _ := f.stripe.SubscriptionStatus(id)
	switch status {
	case "":
		writeErr(w, fmt.Errorf("%w: subscription %s", stripetest.ErrNotFound, id))
		return
	case stripe.SubTrialing:
	default:
		writeErr(w, fmt.Errorf("subscription %s is %s, not trialing", id, status))
		return
	}
	f.emit(event{typ: "customer.subscription.trial_will_end", object: id})
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "object": "subscription", "status": status})
}

func disputeJSON(d stripetest.DisputeInfo) map[string]any {
	return map[string]any{"id": d.ID, "object": "dispute", "status": d.Status, "payment_intent": d.PaymentIntent,
		"amount": d.Amount, "currency": d.Currency}
}

// controlDispute has the customer's bank dispute a payment.
func (f *fake) controlDispute(w http.ResponseWriter, r *http.Request) {
	d, err := f.stripe.OpenDispute(intentID(r.PathValue("id")))
	if err != nil {
		writeErr(w, err)
		return
	}
	f.emit(event{typ: "charge.dispute.created", object: d.ID})
	writeJSON(w, http.StatusOK, disputeJSON(d))
}

// controlCloseDispute has the bank decide the dispute of a payment.
func (f *fake) controlCloseDispute(w http.ResponseWriter, r *http.Request) {
	status := r.FormValue("status")
	if status != "won" && status != "lost" {
		writeErr(w, errors.New("status must be won or lost"))
		return
	}
	d, err := f.stripe.CloseDispute(intentID(r.PathValue("id")), status == "won")
	if err != nil {
		writeErr(w, err)
		return
	}
	f.emit(event{typ: "charge.dispute.closed", object: d.ID})
	writeJSON(w, http.StatusOK, disputeJSON(d))
}

// controlPayout pays some of the balance out to the bank, which till hears
// of when it reconciles the day.
func (f *fake) controlPayout(w http.ResponseWriter, r *http.Request) {
	amount, err := strconv.ParseInt(r.FormValue("amount"), 10, 64)
	currency := strings.ToLower(r.FormValue("currency"))
	if err != nil || amount < 1 || len(currency) != 3 {
		writeErr(w, errors.New("amount must be a positive integer of minor units, and currency an ISO 4217 code"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"object": "payout", "amount": amount, "currency": currency,
		"balance_transaction": f.stripe.Payout(amount, currency)})
}
