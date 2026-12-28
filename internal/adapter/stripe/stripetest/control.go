package stripetest

import (
	"errors"
	"fmt"

	"github.com/luminyra/till/internal/adapter/stripe"
)

// The control methods below act as a customer or as Stripe's clock do, for
// a fake that people click through, such as cmd/stripe-fake. Unlike Pay,
// Complete and Renew, they check what they are given and return errors
// rather than panic.

// ErrNotFound is returned for an object the fake does not have.
var ErrNotFound = errors.New("stripetest: no such object")

// ErrState is returned when an object cannot take the action in its state.
var ErrState = errors.New("stripetest: unexpected state")

// IntentInfo is what a payment page shows of a PaymentIntent.
type IntentInfo struct {
	ID, Status, Currency string
	Amount               int64
	// Invoice and Subscription are set for an intent that pays an invoice.
	Invoice, Subscription string
}

// SessionInfo is what a Checkout page shows of a session.
type SessionInfo struct {
	ID, Mode, Status, Currency, SuccessURL, CancelURL string
	Amount                                            int64
	// PaymentIntent and Subscription are set once the session was paid.
	PaymentIntent, Subscription string
}

func (s *Server) intentInfo(pi *intent) IntentInfo {
	out := IntentInfo{ID: pi.ID, Status: pi.Status, Currency: pi.Currency, Amount: pi.Amount, Invoice: pi.invoice}
	if inv := s.invoices[pi.invoice]; inv != nil {
		out.Subscription = inv.subscription
	}
	return out
}

func sessionInfo(cs *session) SessionInfo {
	out := SessionInfo{ID: cs.ID, Mode: cs.Mode, Status: cs.Status, Currency: cs.Currency, SuccessURL: cs.SuccessURL,
		CancelURL: cs.CancelURL, Amount: cs.AmountTotal}
	if cs.PaymentIntent != nil {
		out.PaymentIntent = *cs.PaymentIntent
	}
	if cs.Subscription != nil {
		out.Subscription = *cs.Subscription
	}
	return out
}

// LookupIntent returns a PaymentIntent.
func (s *Server) LookupIntent(piID string) (IntentInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pi, ok := s.intents[piID]
	if !ok {
		return IntentInfo{}, fmt.Errorf("%w: payment_intent %s", ErrNotFound, piID)
	}
	return s.intentInfo(pi), nil
}

// Confirm pays a PaymentIntent that waits for a payment method or for
// authentication with a test payment method, as Stripe.js does, and
// returns it as it is after.
func (s *Server) Confirm(piID, method string) (IntentInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pi, ok := s.intents[piID]
	if !ok {
		return IntentInfo{}, fmt.Errorf("%w: payment_intent %s", ErrNotFound, piID)
	}
	if pi.Status != stripe.RequiresPaymentMethod && pi.Status != stripe.RequiresAction {
		return s.intentInfo(pi), fmt.Errorf("%w: payment_intent %s is %s", ErrState, piID, pi.Status)
	}
	if pi.invoice != "" && s.invoices[pi.invoice].status != stripe.InvoiceOpen {
		return s.intentInfo(pi), fmt.Errorf("%w: invoice %s is %s", ErrState, pi.invoice, s.invoices[pi.invoice].status)
	}
	s.pay(pi, method)
	return s.intentInfo(pi), nil
}

// LookupSession returns a Checkout Session.
func (s *Server) LookupSession(csID string) (SessionInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cs, ok := s.sessions[csID]
	if !ok {
		return SessionInfo{}, fmt.Errorf("%w: checkout.session %s", ErrNotFound, csID)
	}
	return sessionInfo(cs), nil
}

// CompleteSession pays an open Checkout Session with a test payment
// method, as the customer does on Stripe's page, and returns it as it is
// after: still open when the card was declined.
func (s *Server) CompleteSession(csID, method string) (SessionInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cs, ok := s.sessions[csID]
	if !ok {
		return SessionInfo{}, fmt.Errorf("%w: checkout.session %s", ErrNotFound, csID)
	}
	if cs.Status != "open" {
		return sessionInfo(cs), fmt.Errorf("%w: checkout.session %s is %s", ErrState, csID, cs.Status)
	}
	if cs.Mode == "subscription" {
		s.completeSubscription(cs, method)
		return sessionInfo(cs), nil
	}
	// A session keeps its intent across attempts, as Stripe's does.
	var pi *intent
	if cs.PaymentIntent != nil {
		pi = s.intents[*cs.PaymentIntent]
	} else {
		pi = s.newIntent(cs.AmountTotal, cs.Currency, cs.intentMetadata)
		pi.Description = cs.description
		cs.PaymentIntent = &pi.ID
	}
	s.pay(pi, method)
	if pi.Status == stripe.Succeeded {
		cs.Status, cs.PaymentStatus, cs.URL = "complete", "paid", nil
	}
	return sessionInfo(cs), nil
}

// ExpireSession expires an open Checkout Session, as Stripe does after its
// expires_at.
func (s *Server) ExpireSession(csID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cs, ok := s.sessions[csID]
	if !ok {
		return fmt.Errorf("%w: checkout.session %s", ErrNotFound, csID)
	}
	if cs.Status != "open" {
		return fmt.Errorf("%w: checkout.session %s is %s", ErrState, csID, cs.Status)
	}
	cs.Status, cs.URL = "expired", nil
	return nil
}

// Renewal is what renewing a subscription did.
type Renewal struct {
	// Status is the subscription's status after.
	Status string
	// Invoice is the new invoice, empty when the subscription ended
	// instead; PaymentIntent pays it.
	Invoice, PaymentIntent string
}

// RenewSubscription starts the next period of a subscription, as Stripe
// does when the period or the trial ends: see Renew.
func (s *Server) RenewSubscription(subID, method string) (Renewal, error) {
	s.mu.Lock()
	sub, ok := s.subs[subID]
	var status string
	if ok {
		status = sub.status
	}
	s.mu.Unlock()
	switch {
	case !ok:
		return Renewal{}, fmt.Errorf("%w: subscription %s", ErrNotFound, subID)
	case status != stripe.SubActive && status != stripe.SubTrialing && status != stripe.SubPastDue:
		return Renewal{Status: status}, fmt.Errorf("%w: subscription %s is %s", ErrState, subID, status)
	}
	inv := s.Renew(subID, method)
	s.mu.Lock()
	defer s.mu.Unlock()
	out := Renewal{Status: sub.status, Invoice: inv}
	if inv != "" {
		out.PaymentIntent = s.invoices[inv].intent
	}
	return out, nil
}

// InvoiceInfo is what the fake tells of an invoice.
type InvoiceInfo struct {
	ID, Status, Subscription, PaymentIntent string
	// Attempted is true once Stripe tried to charge it.
	Attempted bool
}

// LookupInvoice returns an invoice.
func (s *Server) LookupInvoice(invID string) (InvoiceInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	inv, ok := s.invoices[invID]
	if !ok {
		return InvoiceInfo{}, fmt.Errorf("%w: invoice %s", ErrNotFound, invID)
	}
	return InvoiceInfo{ID: inv.id, Status: inv.status, Subscription: inv.subscription, PaymentIntent: inv.intent, Attempted: inv.attempted}, nil
}

// DisputeInfo is a dispute as the control API returns it.
type DisputeInfo struct {
	ID, PaymentIntent, Status, Currency string
	Amount                              int64
}

func disputeInfo(d *dispute) DisputeInfo {
	return DisputeInfo{ID: d.ID, PaymentIntent: d.PaymentIntent, Status: d.Status, Currency: d.Currency, Amount: d.Amount}
}

// OpenDispute has the bank of a paid PaymentIntent's customer dispute it: see
// Dispute.
func (s *Server) OpenDispute(piID string) (DisputeInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pi, ok := s.intents[piID]
	switch {
	case !ok:
		return DisputeInfo{}, fmt.Errorf("%w: payment_intent %s", ErrNotFound, piID)
	case pi.Status != stripe.Succeeded:
		return DisputeInfo{}, fmt.Errorf("%w: payment_intent %s is %s", ErrState, piID, pi.Status)
	case s.charges[pi.charge].Disputed:
		return DisputeInfo{}, fmt.Errorf("%w: payment_intent %s is disputed already", ErrState, piID)
	}
	s.dispute(piID)
	return disputeInfo(s.disputes["du_"+pi.charge[3:]]), nil
}

// CloseDispute has the bank decide the open dispute of a PaymentIntent. When
// it is won, Stripe gives the amount back, and keeps its fee.
func (s *Server) CloseDispute(piID string, won bool) (DisputeInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var d *dispute
	if pi := s.intents[piID]; pi != nil && pi.charge != "" {
		d = s.disputes["du_"+pi.charge[3:]]
	}
	if d == nil {
		return DisputeInfo{}, fmt.Errorf("%w: a dispute of payment_intent %s", ErrNotFound, piID)
	}
	if d.Status != "needs_response" && d.Status != "under_review" {
		return disputeInfo(d), fmt.Errorf("%w: dispute %s is %s", ErrState, d.ID, d.Status)
	}
	d.Status = "lost"
	if won {
		d.Status = "won"
		s.addTransaction("adjustment", d.ID, d.Amount, 0, d.Currency)
	}
	return disputeInfo(d), nil
}
