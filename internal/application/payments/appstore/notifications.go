package appstore

import (
	"time"
)

// Notification is what a verified App Store Server Notification, version 2,
// is about: https://developer.apple.com/documentation/appstoreservernotifications/responsebodyv2decodedpayload.
type Notification struct {
	// ID tells a notification sent again from another.
	ID string
	// Type and Subtype are Apple's, such as DID_RENEW and BILLING_RECOVERY.
	Type, Subtype string
	BundleID      string
	// Transaction is the transaction it is about, as it was when Apple
	// signed it; nil for one about none, such as TEST.
	Transaction *Transaction
	SignedAt    time.Time
}

// HistoryAge is how far back Apple keeps the notifications of the
// environment, less a day of margin:
// https://developer.apple.com/documentation/appstoreserverapi/get-notification-history.
func (e Environment) HistoryAge() time.Duration {
	if e == Sandbox {
		return 29 * 24 * time.Hour
	}
	return 179 * 24 * time.Hour
}
