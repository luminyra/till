package stripe

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// SignatureHeader is the header that carries Stripe's webhook signature.
const SignatureHeader = "Stripe-Signature"

// DefaultTolerance is how old a signed timestamp may be, as Stripe's own
// libraries allow.
const DefaultTolerance = 5 * time.Minute

// ErrSignature reports a webhook that Stripe did not sign with any of the
// secrets, or signed too long ago.
var ErrSignature = errors.New("stripe: invalid webhook signature")

// Verifier checks the Stripe-Signature of webhooks.
type Verifier struct {
	// Secrets are the endpoint's signing secrets, whsec_. List the old and
	// the new one while a secret is rolled.
	Secrets []string
	// Tolerance bounds the age of the signed timestamp, and how far it may
	// be in the future; zero means DefaultTolerance.
	Tolerance time.Duration
	// Now returns the current time; nil means time.Now.
	Now func() time.Time
}

// Verify checks that header signs payload, with a v1 signature of any of the
// secrets over "<timestamp>.<payload>", and that the timestamp is recent.
func (v Verifier) Verify(payload []byte, header string) error {
	if len(v.Secrets) == 0 {
		return fmt.Errorf("%w: no secrets", ErrSignature)
	}
	var ts int64
	var sigs [][]byte
	haveTS := false
	for part := range strings.SplitSeq(header, ",") {
		key, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch key {
		case "t":
			n, err := strconv.ParseInt(value, 10, 64)
			if err != nil {
				return fmt.Errorf("%w: timestamp %q", ErrSignature, value)
			}
			ts, haveTS = n, true
		case "v1":
			if sig, err := hex.DecodeString(value); err == nil {
				sigs = append(sigs, sig)
			}
		}
	}
	if !haveTS || len(sigs) == 0 {
		return fmt.Errorf("%w: no timestamp or v1 signature", ErrSignature)
	}
	tolerance := v.Tolerance
	if tolerance <= 0 {
		tolerance = DefaultTolerance
	}
	now := time.Now
	if v.Now != nil {
		now = v.Now
	}
	if age := now().Sub(time.Unix(ts, 0)); age > tolerance || age < -tolerance {
		return fmt.Errorf("%w: timestamp %s old", ErrSignature, age.Round(time.Second))
	}
	for _, secret := range v.Secrets {
		want := Sign(secret, ts, payload)
		for _, sig := range sigs {
			if hmac.Equal(sig, want) {
				return nil
			}
		}
	}
	return ErrSignature
}

// Sign returns the v1 signature of payload at the Unix time ts with secret.
func Sign(secret string, ts int64, payload []byte) []byte {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(strconv.FormatInt(ts, 10)))
	mac.Write([]byte("."))
	mac.Write(payload)
	return mac.Sum(nil)
}

// SignatureHeaderValue returns a Stripe-Signature header that signs payload
// at t with each of secrets, as Stripe sends it.
func SignatureHeaderValue(t time.Time, payload []byte, secrets ...string) string {
	parts := []string{"t=" + strconv.FormatInt(t.Unix(), 10)}
	for _, s := range secrets {
		parts = append(parts, "v1="+hex.EncodeToString(Sign(s, t.Unix(), payload)))
	}
	return strings.Join(parts, ",")
}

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
		PaymentIntent: objectID(raw.PaymentIntent), Charge: objectID(raw.Charge), Invoice: objectID(raw.Invoice)}
	return nil
}

// ParseEvent decodes an event.
func ParseEvent(payload []byte) (Event, error) {
	var e Event
	if err := json.Unmarshal(payload, &e); err != nil {
		return Event{}, fmt.Errorf("stripe: event: %w", err)
	}
	if e.ID == "" || e.Type == "" {
		return Event{}, errors.New("stripe: event without id or type")
	}
	return e, nil
}
