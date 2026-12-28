package stripe

import (
	"encoding/json"
)

// Event is a webhook event: its type, and the ID and kind of the object it
// is about. till reads the object again from the API before it acts, so
// that events that arrive late or out of order change nothing.
type Event struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Created  int64  `json:"created"`
	Livemode bool   `json:"livemode"`
	Data     struct {
		Object EventObject `json:"object"`
	} `json:"data"`
}

// EventObject is the object of an event.
type EventObject struct {
	ID            string            `json:"id"`
	Object        string            `json:"object"`
	Metadata      map[string]string `json:"metadata"`
	PaymentIntent string            `json:"-"`
	Charge        string            `json:"-"`
	// Invoice is the invoice of an invoice payment.
	Invoice string `json:"-"`
}

// UnmarshalJSON reads the object's ID, kind, metadata, and the
// PaymentIntent, charge and invoice it belongs to, expanded or not.
func (o *EventObject) UnmarshalJSON(b []byte) error {
	var raw struct {
		ID            string            `json:"id"`
		Object        string            `json:"object"`
		Metadata      map[string]string `json:"metadata"`
		PaymentIntent json.RawMessage   `json:"payment_intent"`
		Charge        json.RawMessage   `json:"charge"`
		Invoice       json.RawMessage   `json:"invoice"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	*o = EventObject{ID: raw.ID, Object: raw.Object, Metadata: raw.Metadata,
		PaymentIntent: ObjectID(raw.PaymentIntent), Charge: ObjectID(raw.Charge), Invoice: ObjectID(raw.Invoice)}
	return nil
}
