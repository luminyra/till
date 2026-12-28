package appstore

import (
	"time"
)

// The types of In-App Purchase:
// https://developer.apple.com/documentation/appstoreserverapi/type.
const (
	Consumable    = "Consumable"
	AutoRenewable = "Auto-Renewable Subscription"
)

// Purchased is the ownership of a transaction whose customer paid it;
// others have it by Family Sharing or from an organization.
const Purchased = "PURCHASED"

// FreeTrial is the offerDiscountType of a period that costs nothing.
const FreeTrial = "FREE_TRIAL"

// Transaction is the part of a JWSTransactionDecodedPayload that till reads:
// https://developer.apple.com/documentation/appstoreserverapi/jwstransactiondecodedpayload.
type Transaction struct {
	// ID is the transaction; OriginalID the first of a subscription's, by
	// which the subscription is known.
	ID, OriginalID string
	BundleID       string
	Environment    Environment
	ProductID      string
	// Group is the subscription group of a subscription's product.
	Group string
	Type  string
	// AccountToken is the UUID the app gave to the purchase, in lower case;
	// empty for a purchase made without one.
	AccountToken string
	Ownership    string
	Quantity     int64
	// Priced is set when the App Store says the price, in milliunits of
	// Currency for the whole quantity.
	Priced   bool
	Price    int64
	Currency string
	// Discount is the offer's payment mode, such as FreeTrial.
	Discount string
	// Bundle is the subscription bundle that the product came in, and Seats
	// is set for a purchase of several seats: till takes neither.
	Bundle string
	Seats  bool
	// PurchasedAt is when the customer was charged; ExpiresAt when a
	// subscription's period ends.
	PurchasedAt, ExpiresAt time.Time
	// RevokedAt is when the App Store refunded or revoked the transaction;
	// zero for one that stands. RevokedShare is how much of the price it gave
	// back, in thousandths of a percent.
	RevokedAt    time.Time
	RevokedShare int64
	// Upgraded is set on a transaction whose subscription moved to a higher
	// product before its period ended.
	Upgraded bool
	// SignedAt is when the App Store signed this state of the transaction.
	SignedAt time.Time
}

// FullShare is a revocationPercentage of 100%, in milliunits:
// https://developer.apple.com/documentation/appstoreserverapi/revocationpercentage.
const FullShare = 100_000

// EnvironmentError is a transaction or notification that Apple signed for
// the other environment.
type EnvironmentError struct{ Got, Want Environment }

func (e *EnvironmentError) Error() string {
	return "appstore: of the environment " + string(e.Got) + ", not " + string(e.Want)
}

// Refunded returns how much of an amount the App Store gave back with the
// transaction's revocation, rounded to the nearest.
func (t Transaction) Refunded(amount int64) int64 {
	if t.RevokedShare >= FullShare {
		return amount
	}
	// Split so that no product overflows.
	whole, rest := amount/FullShare, amount%FullShare
	return whole*t.RevokedShare + (rest*t.RevokedShare+FullShare/2)/FullShare
}

// Status is where a subscription stands:
// https://developer.apple.com/documentation/appstoreserverapi/status.
type Status int

const (
	Active       Status = 1
	Expired      Status = 2
	BillingRetry Status = 3
	GracePeriod  Status = 4
	Revoked      Status = 5
)

func (s Status) String() string {
	switch s {
	case Active:
		return "active"
	case Expired:
		return "expired"
	case BillingRetry:
		return "billing_retry"
	case GracePeriod:
		return "grace_period"
	case Revoked:
		return "revoked"
	}
	return "unknown"
}

// Subscription is a subscription as the App Store says it stands.
type Subscription struct {
	Status Status
	// Latest is its latest transaction.
	Latest Transaction
	// Renews is set while it renews by itself at the end of its period.
	Renews bool
	// SignedAt is when the App Store signed what it says.
	SignedAt time.Time
}
