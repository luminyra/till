package domain

import (
	"slices"
	"time"
)

// Dispute is a customer's dispute of a Stripe payment, as Stripe last told
// of it. Alipay and WeChat Pay have none that till hears of.
type Dispute struct {
	// ID is Stripe's, du_.
	ID, App, PaymentID string
	Amount             int64
	Currency           string
	// Reason and Status are Stripe's words, such as fraudulent and
	// needs_response.
	Reason, Status string
	// DueAt is when the evidence is due, zero when none is.
	DueAt     time.Time
	CreatedAt time.Time
	// CheckedAt is when till asked Stripe about it.
	CheckedAt time.Time
}

// DisputesClosed are the statuses of a dispute that is decided.
var DisputesClosed = []string{"won", "lost", "warning_closed", "prevented"}

// Open reports whether the dispute is not decided yet.
func (d Dispute) Open() bool { return !slices.Contains(DisputesClosed, d.Status) }
