package stripetest

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/luminyra/till/internal/adapter/stripe"
)

type price struct {
	id, currency, interval string
	amount                 int64
	count                  int
	active                 bool
}

type customer struct {
	id       string
	metadata map[string]string
	// credit is what the next invoices take off, by currency.
	credit map[string]int64
}

type subscription struct {
	id, status, customer, item, price string
	metadata                          map[string]string
	cancelAtPeriodEnd                 bool
	canceledAt, trialEnd, created     int64
	periodStart, periodEnd            int64
	latestInvoice                     string
	// method pays the renewals, once a payment succeeded with it.
	method string
	// pendingPrice is the price that the subscription gets once the latest
	// invoice is paid.
	pendingPrice string
}

type invoice struct {
	id, status, currency, customer, subscription, intent string
	amountDue, amountPaid                                int64
	// credited is what the customer's credit paid of it.
	credited        int64
	attempted, held bool
	// extra is an invoice made within a period, for reason subscription_update,
	// and pending one that a pending update waits for.
	extra, pending                                       bool
	reason                                               string
	attemptCount                                         int
	nextAttempt, periodStart, periodEnd, created, paidAt int64
}

// AddPrice adds a price: recurring every count intervals (day, week, month
// or year), or one-time when interval is empty.
func (s *Server) AddPrice(id string, amount int64, currency, interval string, count int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prices[id] = &price{id: id, amount: amount, currency: strings.ToLower(currency), interval: interval, count: count, active: true}
}

func nullable(t int64) any {
	if t == 0 {
		return nil
	}
	return t
}

func (s *Server) priceView(p *price) map[string]any {
	out := map[string]any{"id": p.id, "object": "price", "active": p.active, "currency": p.currency, "unit_amount": p.amount,
		"product": "prod_" + p.id, "recurring": nil, "type": "one_time"}
	if p.interval != "" {
		out["recurring"] = map[string]any{"interval": p.interval, "interval_count": p.count}
		out["type"] = "recurring"
	}
	return out
}

func (s *Server) getPrice(w http.ResponseWriter, priceID string) {
	p, ok := s.prices[priceID]
	if !ok {
		missing(w, "price", priceID)
		return
	}
	writeJSON(w, http.StatusOK, s.priceView(p))
}

func (s *Server) createCustomer(w http.ResponseWriter, form url.Values) {
	c := &customer{id: id("cus_"), metadata: metadata(form, "metadata"), credit: map[string]int64{}}
	s.customers[c.id] = c
	writeJSON(w, http.StatusOK, map[string]any{"id": c.id, "object": "customer", "metadata": c.metadata, "created": s.Now().Unix()})
}

// Customers returns the number of customers.
func (s *Server) Customers() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.customers)
}

func (p *price) next(from int64) int64 {
	t := time.Unix(from, 0).UTC()
	switch p.interval {
	case "day":
		t = t.AddDate(0, 0, p.count)
	case "week":
		t = t.AddDate(0, 0, 7*p.count)
	case "year":
		t = t.AddDate(p.count, 0, 0)
	default:
		t = t.AddDate(0, p.count, 0)
	}
	return t.Unix()
}

// newSubscription makes a subscription with its first invoice: free in a
// trial, otherwise open, with a PaymentIntent the client confirms, unless the
// customer's credit pays it.
func (s *Server) newSubscription(customerID string, p *price, trialDays int64, meta map[string]string) *subscription {
	now := s.Now().Unix()
	sub := &subscription{id: id("sub_"), customer: customerID, item: id("si_"), price: p.id, metadata: meta, created: now, periodStart: now}
	s.subs[sub.id] = sub
	if trialDays > 0 {
		sub.status = stripe.SubTrialing
		sub.periodEnd = now + trialDays*86400
		sub.trialEnd = sub.periodEnd
		s.newInvoice(sub, 0)
		return sub
	}
	sub.status = stripe.SubIncomplete
	sub.periodEnd = p.next(now)
	if s.newInvoice(sub, p.amount).amountDue == 0 {
		sub.status = stripe.SubActive
	}
	return sub
}

// newInvoice bills an amount, less the customer's credit. One below zero adds to
// that credit.
func (s *Server) newInvoice(sub *subscription, amount int64) *invoice {
	now := s.Now().Unix()
	p := s.prices[sub.price]
	var credited int64
	if c := s.customers[sub.customer]; c != nil {
		credited = min(amount, c.credit[p.currency])
		c.credit[p.currency] -= credited
		amount -= credited
	}
	inv := &invoice{id: id("in_"), status: stripe.InvoiceOpen, currency: p.currency, customer: sub.customer, subscription: sub.id,
		amountDue: amount, credited: credited, periodStart: sub.periodStart, periodEnd: sub.periodEnd, created: now, reason: "subscription_create"}
	if sub.latestInvoice != "" {
		inv.reason = "subscription_cycle"
	}
	s.invoices[inv.id] = inv
	sub.latestInvoice = inv.id
	if amount == 0 {
		inv.status, inv.paidAt = stripe.InvoicePaid, now
		return inv
	}
	pi := s.newIntent(amount, p.currency, map[string]string{})
	pi.invoice, inv.intent = inv.id, pi.ID
	return inv
}

// invoiceAttempted applies an attempt to pay an invoice's intent to the
// invoice and its subscription.
func (s *Server) invoiceAttempted(pi *intent, method string) {
	inv := s.invoices[pi.invoice]
	sub := s.subs[inv.subscription]
	switch pi.Status {
	case stripe.Succeeded:
		inv.attempted = true
		inv.attemptCount++
		inv.status, inv.amountPaid, inv.paidAt, inv.nextAttempt = stripe.InvoicePaid, inv.amountDue, s.Now().Unix(), 0
		sub.method = method
		if sub.status != stripe.SubCanceled && sub.status != stripe.SubIncompleteExpired {
			if sub.pendingPrice != "" && sub.latestInvoice == inv.id {
				sub.price, sub.pendingPrice = sub.pendingPrice, ""
			}
			sub.status = stripe.SubActive
		}
	case stripe.RequiresPaymentMethod:
		inv.attempted = true
		inv.attemptCount++
		if inv.pending {
			return
		}
		if sub.status == stripe.SubActive || sub.status == stripe.SubTrialing || sub.status == stripe.SubPastDue {
			sub.status = stripe.SubPastDue
			inv.nextAttempt = s.Now().Add(72 * time.Hour).Unix()
		}
	}
}

func (s *Server) subscriptionView(sub *subscription, expand []string) map[string]any {
	out := map[string]any{
		"id": sub.id, "object": "subscription", "status": sub.status, "customer": sub.customer, "metadata": sub.metadata,
		"cancel_at_period_end": sub.cancelAtPeriodEnd, "canceled_at": nullable(sub.canceledAt), "trial_end": nullable(sub.trialEnd),
		"created": sub.created,
		"items": map[string]any{"object": "list", "data": []any{map[string]any{
			"id": sub.item, "object": "subscription_item", "price": s.priceView(s.prices[sub.price]), "quantity": 1,
			"current_period_start": sub.periodStart, "current_period_end": sub.periodEnd,
		}}},
		"latest_invoice": sub.latestInvoice, "pending_update": nil,
	}
	if sub.pendingPrice != "" {
		out["pending_update"] = map[string]any{"expires_at": s.Now().Add(23 * time.Hour).Unix(),
			"subscription_items": []any{map[string]any{"id": sub.item, "price": sub.pendingPrice}}}
	}
	var nested []string
	for _, e := range expand {
		if rest, ok := strings.CutPrefix(e, "latest_invoice"); ok {
			nested = append(nested, strings.TrimPrefix(rest, "."))
		}
	}
	if nested != nil && sub.latestInvoice != "" {
		out["latest_invoice"] = s.invoiceView(s.invoices[sub.latestInvoice], nested)
	}
	return out
}

func (s *Server) invoiceView(inv *invoice, expand []string) map[string]any {
	out := map[string]any{
		"id": inv.id, "object": "invoice", "status": inv.status, "currency": inv.currency, "customer": inv.customer,
		"amount_due": inv.amountDue, "amount_paid": inv.amountPaid, "attempted": inv.attempted, "attempt_count": inv.attemptCount,
		"next_payment_attempt": nullable(inv.nextAttempt), "hosted_invoice_url": "https://invoice.stripe.com/i/" + inv.id,
		"created": inv.created, "billing_reason": inv.reason, "period_start": inv.created, "period_end": inv.created,
		"parent": map[string]any{"type": "subscription_details", "subscription_details": map[string]any{"subscription": inv.subscription}},
		"lines": map[string]any{"object": "list", "data": []any{map[string]any{
			"period": map[string]any{"start": inv.periodStart, "end": inv.periodEnd},
			"parent": map[string]any{"type": "subscription_item_details", "subscription_item_details": map[string]any{"proration": inv.extra}},
		}}},
		"status_transitions": map[string]any{"paid_at": nullable(inv.paidAt)},
	}
	if slices.Contains(expand, "confirmation_secret") {
		out["confirmation_secret"] = nil
		if inv.intent != "" && inv.status == stripe.InvoiceOpen {
			out["confirmation_secret"] = map[string]any{"client_secret": s.intents[inv.intent].ClientSecret, "type": "payment_intent"}
		}
	}
	if slices.Contains(expand, "payments") {
		out["payments"] = map[string]any{"object": "list", "data": s.invoicePayments(inv)}
	}
	return out
}

func (s *Server) invoicePayments(inv *invoice) []any {
	if inv.intent == "" {
		return []any{}
	}
	status := "open"
	switch s.intents[inv.intent].Status {
	case stripe.Succeeded:
		status = "paid"
	case stripe.Canceled:
		status = "canceled"
	}
	return []any{map[string]any{"id": "inpay_" + inv.id[3:], "object": "invoice_payment", "invoice": inv.id, "status": status,
		"payment": map[string]any{"type": "payment_intent", "payment_intent": inv.intent}}}
}

func (s *Server) createSubscription(w http.ResponseWriter, form url.Values) {
	if _, ok := s.customers[form.Get("customer")]; !ok {
		missing(w, "customer", form.Get("customer"))
		return
	}
	p, ok := s.prices[form.Get("items[0][price]")]
	if !ok {
		missing(w, "price", form.Get("items[0][price]"))
		return
	}
	if p.interval == "" {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "", "The price specified is set to `type=one_time` but this field only accepts prices with `type=recurring`.")
		return
	}
	if form.Get("payment_behavior") != "default_incomplete" {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "", "The fake takes payment_behavior=default_incomplete alone.")
		return
	}
	trial, _ := strconv.ParseInt(form.Get("trial_period_days"), 10, 64)
	sub := s.newSubscription(form.Get("customer"), p, trial, metadata(form, "metadata"))
	writeJSON(w, http.StatusOK, s.subscriptionView(sub, form["expand[]"]))
}

func (s *Server) getSubscription(w http.ResponseWriter, subID string, expand []string) {
	sub, ok := s.subs[subID]
	if !ok {
		missing(w, "subscription", subID)
		return
	}
	writeJSON(w, http.StatusOK, s.subscriptionView(sub, expand))
}

func (s *Server) updateSubscription(w http.ResponseWriter, subID string, form url.Values) {
	sub, ok := s.subs[subID]
	if !ok {
		missing(w, "subscription", subID)
		return
	}
	if sub.status == stripe.SubCanceled || sub.status == stripe.SubIncompleteExpired {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "", "A canceled subscription can only update its cancellation_details and metadata.")
		return
	}
	if priceID := form.Get("items[0][price]"); priceID != "" {
		p, ok := s.prices[priceID]
		switch {
		case form.Get("items[0][id]") != sub.item:
			missing(w, "subscription_item", form.Get("items[0][id]"))
			return
		case !ok:
			missing(w, "price", priceID)
			return
		case p.currency != s.prices[sub.price].currency:
			writeError(w, http.StatusBadRequest, "invalid_request_error", "", "The price's currency must match the subscription's.")
			return
		}
		owed := s.prorate(sub, s.prices[sub.price], p)
		if form.Get("proration_behavior") == "always_invoice" && form.Get("payment_behavior") != "pending_if_incomplete" && owed > 0 {
			writeError(w, http.StatusBadRequest, "invalid_request_error", "", "The fake charges at once with payment_behavior=pending_if_incomplete alone.")
			return
		}
		s.dropPending(sub)
		if form.Get("proration_behavior") == "always_invoice" {
			s.invoiceUpdate(sub, priceID, owed)
		} else {
			if owed != 0 {
				s.items = append(s.items, &invoiceItem{id: id("ii_"), customer: sub.customer, subscription: sub.id, amount: owed})
			}
			sub.price = priceID
		}
	}
	switch form.Get("cancel_at_period_end") {
	case "true":
		sub.cancelAtPeriodEnd, sub.canceledAt = true, s.Now().Unix()
	case "false":
		sub.cancelAtPeriodEnd, sub.canceledAt = false, 0
	}
	writeJSON(w, http.StatusOK, s.subscriptionView(sub, form["expand[]"]))
}

// invoiceUpdate charges what a change of price owes with the method that paid
// before, and makes the change once that is paid. Items that wait for the next
// invoice stay, as Stripe leaves them out of this one.
func (s *Server) invoiceUpdate(sub *subscription, priceID string, owed int64) {
	inv := s.newInvoice(sub, owed)
	inv.reason, inv.extra, inv.periodStart = "subscription_update", true, s.Now().Unix()
	if inv.amountDue == 0 {
		sub.price = priceID
		return
	}
	inv.pending, sub.pendingPrice = true, priceID
	if sub.method != "" {
		s.pay(s.intents[inv.intent], sub.method)
	}
}

// dropPending discards a pending update and voids its invoice.
func (s *Server) dropPending(sub *subscription) {
	if sub.pendingPrice == "" {
		return
	}
	sub.pendingPrice = ""
	inv := s.invoices[sub.latestInvoice]
	inv.nextAttempt = 0
	s.void(inv)
	s.intents[inv.intent].Status = stripe.Canceled
}

// void makes an invoice void, and gives back the credit that it took.
func (s *Server) void(inv *invoice) {
	inv.status = stripe.InvoiceVoid
	if c := s.customers[inv.customer]; c != nil {
		c.credit[inv.currency] += inv.credited
	}
	inv.credited = 0
}

// Credit returns what a customer has as credit for their next invoices.
func (s *Server) Credit(customerID, currency string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.customers[customerID].credit[currency]
}

// ExpireUpdate discards a pending update that was not paid in time, as Stripe
// does after 23 hours.
func (s *Server) ExpireUpdate(subID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropPending(s.subs[subID])
}

// SetMethod sets the payment method that a subscription is charged with.
func (s *Server) SetMethod(subID, method string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.subs[subID].method = method
}

func (s *Server) cancelSubscription(w http.ResponseWriter, subID string, expand []string) {
	sub, ok := s.subs[subID]
	if !ok {
		missing(w, "subscription", subID)
		return
	}
	if sub.status == stripe.SubCanceled || sub.status == stripe.SubIncompleteExpired {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "", "This subscription is already canceled.")
		return
	}
	s.end(sub, stripe.SubCanceled)
	writeJSON(w, http.StatusOK, s.subscriptionView(sub, expand))
}

// end ends a subscription. Its open invoice is not charged by itself any
// more, and is void when the subscription never began. Otherwise it stays
// open, and whoever has its page can pay it.
func (s *Server) end(sub *subscription, status string) {
	sub.status, sub.cancelAtPeriodEnd, sub.canceledAt, sub.pendingPrice = status, false, s.Now().Unix(), ""
	inv := s.invoices[sub.latestInvoice]
	if inv != nil {
		inv.nextAttempt = 0
	}
	if inv != nil && inv.status == stripe.InvoiceOpen && status == stripe.SubIncompleteExpired {
		s.void(inv)
		if pi := s.intents[inv.intent]; pi != nil && pi.Status != stripe.Succeeded {
			pi.Status = stripe.Canceled
		}
	}
}

func (s *Server) getInvoice(w http.ResponseWriter, invID string, expand []string) {
	inv, ok := s.invoices[invID]
	if !ok {
		missing(w, "invoice", invID)
		return
	}
	writeJSON(w, http.StatusOK, s.invoiceView(inv, expand))
}

func (s *Server) listInvoicePayments(w http.ResponseWriter, form url.Values) {
	data := []any{}
	if form.Get("payment[type]") == "payment_intent" {
		for _, inv := range s.invoices {
			if inv.intent != "" && inv.intent == form.Get("payment[payment_intent]") {
				data = append(data, s.invoicePayments(inv)...)
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"object": "list", "url": "/v1/invoice_payments", "data": data, "has_more": false})
}

func (s *Server) createSubscriptionSession(w http.ResponseWriter, form url.Values) {
	if _, ok := s.customers[form.Get("customer")]; !ok {
		missing(w, "customer", form.Get("customer"))
		return
	}
	p, ok := s.prices[form.Get("line_items[0][price]")]
	if !ok || p.interval == "" {
		missing(w, "price", form.Get("line_items[0][price]"))
		return
	}
	if form.Get("success_url") == "" {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "parameter_missing", "Missing required param: success_url.")
		return
	}
	now := s.Now()
	trial, _ := strconv.ParseInt(form.Get("subscription_data[trial_period_days]"), 10, 64)
	cs := &session{ID: id("cs_test_"), Object: "checkout.session", Mode: "subscription", Status: "open", PaymentStatus: "unpaid",
		AmountTotal: p.amount, Currency: p.currency, ClientReferenceID: form.Get("client_reference_id"),
		SuccessURL: form.Get("success_url"), CancelURL: form.Get("cancel_url"), Metadata: metadata(form, "metadata"),
		ExpiresAt: now.Add(24 * time.Hour).Unix(), Created: now.Unix(),
		customer: form.Get("customer"), price: p.id, subMetadata: metadata(form, "subscription_data[metadata]"), trialDays: trial}
	u := s.CheckoutURL + cs.ID
	cs.URL = &u
	s.sessions[cs.ID] = cs
	writeJSON(w, http.StatusOK, cs)
}

// completeSubscription pays a session in subscription mode, as the customer
// does on Stripe's page, and returns the subscription it made; a declined
// card leaves the session open.
func (s *Server) completeSubscription(cs *session, method string) string {
	if method == CardDeclined || cs.Status != "open" {
		return ""
	}
	sub := s.newSubscription(cs.customer, s.prices[cs.price], cs.trialDays, cs.subMetadata)
	inv := s.invoices[sub.latestInvoice]
	cs.PaymentStatus = "no_payment_required"
	if inv.intent != "" {
		s.pay(s.intents[inv.intent], method)
		cs.PaymentStatus = "paid"
	}
	cs.Status, cs.URL, cs.Subscription = "complete", nil, &sub.id
	return sub.id
}

// Renew starts the next period of a subscription, as Stripe does at the end
// of the period or the trial: it ends one that was canceled at the period's
// end, or bills the period and charges method, or the method that paid
// before when method is empty. It returns the new invoice's ID.
func (s *Server) Renew(subID, method string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	sub := s.subs[subID]
	p := s.prices[sub.price]
	s.dropPending(sub)
	pending := s.collect(sub)
	if sub.cancelAtPeriodEnd {
		// What is pending is charged when the subscription ends, too.
		var last string
		if pending > 0 {
			inv := s.newInvoice(sub, pending)
			s.payInvoice(inv, cmpOr(method, sub.method))
			last = inv.id
		}
		s.end(sub, stripe.SubCanceled)
		return last
	}
	sub.periodStart, sub.periodEnd = sub.periodEnd, p.next(sub.periodEnd)
	inv := s.newInvoice(sub, p.amount+pending)
	if pay := cmpOr(method, sub.method); pay != "" {
		s.payInvoice(inv, pay)
	}
	return inv.id
}

// payInvoice charges method what credit has not paid of an invoice.
func (s *Server) payInvoice(inv *invoice, method string) {
	if inv.amountDue > 0 {
		s.pay(s.intents[inv.intent], method)
	}
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// ExpireSubscription ends an incomplete subscription whose first invoice
// was not paid in time, as Stripe does after 23 hours.
func (s *Server) ExpireSubscription(subID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.end(s.subs[subID], stripe.SubIncompleteExpired)
}

// LatestInvoice returns the latest invoice of a subscription and the
// PaymentIntent that pays it.
func (s *Server) LatestInvoice(subID string) (invoiceID, intentID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	inv := s.invoices[s.subs[subID].latestInvoice]
	return inv.id, inv.intent
}

// SubscriptionStatus returns the status of a subscription and whether it
// ends with its period; the status is empty when there is no such
// subscription.
func (s *Server) SubscriptionStatus(subID string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sub, ok := s.subs[subID]
	if !ok {
		return "", false
	}
	return sub.status, sub.cancelAtPeriodEnd
}
