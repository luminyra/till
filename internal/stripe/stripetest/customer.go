package stripetest

import (
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/luminyra/till/internal/stripe"
)

// invoiceItem is an amount that the next invoice of a subscription charges.
type invoiceItem struct {
	id, customer, subscription string
	amount                     int64
}

// prorate records what a change of price in the middle of the period owes
// for the rest of it, as Stripe does by default: the next invoice charges
// it. A subscription not paid yet, or in its trial, owes nothing.
func (s *Server) prorate(sub *subscription, from, to *price) {
	left, whole := sub.periodEnd-s.Now().Unix(), sub.periodEnd-sub.periodStart
	if sub.status != stripe.SubActive || left <= 0 || whole <= 0 || to.amount == from.amount {
		return
	}
	s.items = append(s.items, &invoiceItem{id: id("ii_"), customer: sub.customer, subscription: sub.id, amount: (to.amount - from.amount) * left / whole})
}

// collect takes the pending items of a subscription and returns their sum.
func (s *Server) collect(sub *subscription) int64 {
	var sum int64
	s.items = slices.DeleteFunc(s.items, func(i *invoiceItem) bool {
		if i.subscription != sub.id {
			return false
		}
		sum += i.amount
		return true
	})
	return sum
}

func writeList(w http.ResponseWriter, path string, data []any) {
	writeJSON(w, http.StatusOK, map[string]any{"object": "list", "url": path, "data": data, "has_more": false})
}

// hasCustomer answers a list of the things of a customer whom Stripe does not
// have, as Stripe does.
func (s *Server) hasCustomer(w http.ResponseWriter, form url.Values) bool {
	id := form.Get("customer")
	if _, ok := s.customers[id]; ok || id == "" {
		return true
	}
	writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"type": "invalid_request_error", "code": "resource_missing",
		"message": "No such customer: '" + id + "'", "param": "customer"}})
	return false
}

// ForgetCustomers has Stripe know none of its customers and subscriptions,
// like another account, until the function it returns is called.
func (s *Server) ForgetCustomers() (remember func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	customers, subs := maps.Clone(s.customers), maps.Clone(s.subs)
	clear(s.customers)
	clear(s.subs)
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		maps.Copy(s.customers, customers)
		maps.Copy(s.subs, subs)
	}
}

// PutInTrial makes a subscription a trial until end, as Stripe's dashboard
// can, without an invoice for it.
func (s *Server) PutInTrial(subID string, end int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sub := s.subs[subID]
	sub.status, sub.trialEnd, sub.periodStart, sub.periodEnd = stripe.SubTrialing, end, s.Now().Unix(), end
}

// InvoiceNow bills an amount in the middle of a period, as a change made and
// invoiced at once in Stripe's dashboard does, and charges method. It returns
// the invoice's ID.
func (s *Server) InvoiceNow(subID string, amount int64, method string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	sub := s.subs[subID]
	inv := s.newInvoice(sub, amount)
	inv.reason, inv.extra, inv.periodStart = "subscription_update", true, s.Now().Unix()
	s.pay(s.intents[inv.intent], method)
	return inv.id
}

func (s *Server) listSubscriptions(w http.ResponseWriter, form url.Values) {
	if !s.hasCustomer(w, form) {
		return
	}
	data := []any{}
	for _, sub := range s.subs {
		if sub.customer == form.Get("customer") && sub.status != stripe.SubCanceled && sub.status != stripe.SubIncompleteExpired {
			data = append(data, s.subscriptionView(sub, nil))
		}
	}
	writeList(w, "/v1/subscriptions", data)
}

func (s *Server) listSessions(w http.ResponseWriter, form url.Values) {
	if !s.hasCustomer(w, form) {
		return
	}
	data := []any{}
	for _, cs := range s.sessions {
		if cs.customer == form.Get("customer") && cs.Status == form.Get("status") {
			data = append(data, cs)
		}
	}
	writeList(w, "/v1/checkout/sessions", data)
}

func (s *Server) listInvoices(w http.ResponseWriter, form url.Values) {
	if !s.hasCustomer(w, form) {
		return
	}
	since, _ := strconv.ParseInt(form.Get("created[gte]"), 10, 64)
	matches := func(key, value string) bool { return !form.Has(key) || form.Get(key) == value }
	var nested []string
	for _, e := range form["expand[]"] {
		nested = append(nested, strings.TrimPrefix(e, "data."))
	}
	data := []any{}
	for _, inv := range s.invoices {
		if matches("customer", inv.customer) && matches("subscription", inv.subscription) && matches("status", inv.status) && inv.created >= since {
			data = append(data, s.invoiceView(inv, nested))
		}
	}
	writeList(w, "/v1/invoices", data)
}

func (s *Server) updateInvoice(w http.ResponseWriter, invID string, form url.Values) {
	inv, ok := s.invoices[invID]
	if !ok {
		missing(w, "invoice", invID)
		return
	}
	if form.Get("auto_advance") == "false" {
		inv.held = true
	}
	writeJSON(w, http.StatusOK, s.invoiceView(inv, nil))
}

func (s *Server) voidInvoice(w http.ResponseWriter, invID string) {
	inv, ok := s.invoices[invID]
	if !ok {
		missing(w, "invoice", invID)
		return
	}
	pi := s.intents[inv.intent]
	if inv.status != stripe.InvoiceOpen && inv.status != stripe.InvoiceUncollectible || pi != nil && pi.Status == stripe.Processing {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "", "You can only void an open invoice without a payment under way; this one is "+inv.status+".")
		return
	}
	inv.status, inv.nextAttempt = stripe.InvoiceVoid, 0
	if pi != nil {
		pi.Status = stripe.Canceled
	}
	// A subscription whose late invoice is voided is active again.
	if sub := s.subs[inv.subscription]; sub != nil && sub.status == stripe.SubPastDue && sub.latestInvoice == inv.id {
		sub.status = stripe.SubActive
	}
	writeJSON(w, http.StatusOK, s.invoiceView(inv, nil))
}

func (s *Server) listInvoiceItems(w http.ResponseWriter, form url.Values) {
	if !s.hasCustomer(w, form) {
		return
	}
	data := []any{}
	for _, i := range s.items {
		if i.customer == form.Get("customer") {
			data = append(data, map[string]any{"id": i.id, "object": "invoiceitem", "amount": i.amount, "customer": i.customer, "invoice": nil})
		}
	}
	writeList(w, "/v1/invoiceitems", data)
}

func (s *Server) deleteInvoiceItem(w http.ResponseWriter, itemID string) {
	n := len(s.items)
	s.items = slices.DeleteFunc(s.items, func(i *invoiceItem) bool { return i.id == itemID })
	if len(s.items) == n {
		missing(w, "invoiceitem", itemID)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": itemID, "object": "invoiceitem", "deleted": true})
}

// Settle ends the wait for a bank's answer to a payment made with BankDebit:
// it was paid, or it failed.
func (s *Server) Settle(piID string, paid bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pi := s.intents[piID]
	if pi.Status != stripe.Processing {
		panic("stripetest: intent " + piID + " is " + pi.Status)
	}
	if paid {
		s.pay(pi, CardVisa)
	} else {
		s.pay(pi, CardDeclined)
	}
}

// StartPeriod begins the next period of a subscription with an invoice that
// is still a draft, as Stripe does for about an hour before it charges it.
// It returns the invoice's ID.
func (s *Server) StartPeriod(subID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	sub := s.subs[subID]
	p := s.prices[sub.price]
	sub.periodStart, sub.periodEnd = sub.periodEnd, p.next(sub.periodEnd)
	inv := s.newInvoice(sub, p.amount+s.collect(sub))
	inv.status = stripe.InvoiceDraft
	return inv.id
}

// FinalizeDraft charges a draft invoice with the subscription's payment
// method, unless it was held, and reports whether it did.
func (s *Server) FinalizeDraft(invID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	inv := s.invoices[invID]
	if inv.status != stripe.InvoiceDraft || inv.held {
		return false
	}
	inv.status = stripe.InvoiceOpen
	s.pay(s.intents[inv.intent], cmpOr(s.subs[inv.subscription].method, CardVisa))
	return true
}

// SetCancelAtPeriodEnd changes whether a subscription ends with its period,
// as someone in Stripe's dashboard can.
func (s *Server) SetCancelAtPeriodEnd(subID string, ends bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.subs[subID].cancelAtPeriodEnd = ends
}

// InvoiceStatus returns the status of an invoice.
func (s *Server) InvoiceStatus(invID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.invoices[invID].status
}

// SessionStatus returns the status of a Checkout Session.
func (s *Server) SessionStatus(csID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessions[csID].Status
}

// PendingItems returns how many invoice items wait for an invoice.
func (s *Server) PendingItems() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.items)
}

// Recover ends every failure that Fail set.
func (s *Server) Recover() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failures = nil
}
