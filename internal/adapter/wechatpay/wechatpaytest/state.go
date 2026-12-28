package wechatpaytest

import "github.com/luminyra/till/internal/adapter/fakestate"

// state is what Save keeps of the fake. The files of bills are made again
// when they are asked for.
type state struct {
	Orders    map[string]*Order
	Refunds   map[string]*Refund
	Next      int
	Movements []Movement
}

// Save returns what the fake knows, for Restore.
func (s *Server) Save() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return fakestate.Marshal(state{s.orders, s.refunds, s.next, s.movements})
}

// Restore has the fake know what Save returned, and nothing else.
func (s *Server) Restore(data []byte) error {
	var st state
	if err := fakestate.Unmarshal(data, &st); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.orders, s.refunds, s.next, s.movements = st.Orders, st.Refunds, st.Next, st.Movements
	return nil
}
