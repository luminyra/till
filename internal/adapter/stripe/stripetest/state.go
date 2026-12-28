package stripetest

import "github.com/luminyra/till/internal/adapter/fakestate"

// state is what Save keeps of the fake: what Stripe would remember, not the
// failures and the requests of a test.
type state struct {
	Intents      map[string]*intent
	Sessions     map[string]*session
	Refunds      map[string]*refund
	Charges      map[string]*charge
	Disputes     map[string]*dispute
	Transactions []*transaction
	Idempotent   map[string]stored
	Prices       map[string]*price
	Customers    map[string]*customer
	Subs         map[string]*subscription
	Invoices     map[string]*invoice
	Items        []*invoiceItem
}

// Save returns what the fake knows, for Restore.
func (s *Server) Save() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return fakestate.Marshal(state{s.intents, s.sessions, s.refunds, s.charges, s.disputes, s.transactions, s.idempotent,
		s.prices, s.customers, s.subs, s.invoices, s.items})
}

// Restore has the fake know what Save returned, and nothing else.
func (s *Server) Restore(data []byte) error {
	var st state
	if err := fakestate.Unmarshal(data, &st); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.intents, s.sessions, s.refunds, s.charges, s.disputes, s.transactions, s.idempotent = st.Intents, st.Sessions, st.Refunds, st.Charges,
		st.Disputes, st.Transactions, st.Idempotent
	s.prices, s.customers, s.subs, s.invoices, s.items = st.Prices, st.Customers, st.Subs, st.Invoices, st.Items
	return nil
}
