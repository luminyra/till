package appstoretest

import (
	"fmt"

	"github.com/luminyra/till/internal/adapter/fakestate"
)

// state is what Save keeps of the fake.
type state struct {
	Next, Changes int
	List          []*Transaction
	Subs          map[string]*subscription
	Sent          []sent
}

// Save returns what the fake knows, for Restore.
func (s *Server) Save() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return fakestate.Marshal(state{s.next, s.changes, s.list, s.subs, s.sent})
}

// Restore has the fake know what Save returned, and nothing else.
func (s *Server) Restore(data []byte) error {
	var st state
	if err := fakestate.Unmarshal(data, &st); err != nil {
		return err
	}
	byID := map[string]*Transaction{}
	for _, t := range st.List {
		byID[t.ID] = t
	}
	// A subscription's latest transaction is the one in the list.
	for original, sub := range st.Subs {
		if sub.latest = byID[sub.latest.ID]; sub.latest == nil {
			return fmt.Errorf("the latest transaction of %s is missing", original)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next, s.changes, s.list, s.subs, s.sent = st.Next, st.Changes, st.List, st.Subs, st.Sent
	return nil
}
