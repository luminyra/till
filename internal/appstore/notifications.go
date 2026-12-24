package appstore

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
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

// about is what every kind of notification says of its app: the payload has
// one of data, summary, appData, externalPurchaseToken and unclaimInfo.
type about struct {
	AppAppleID  int64  `json:"appAppleId"`
	BundleID    string `json:"bundleId"`
	Environment string `json:"environment"`
	Transaction string `json:"signedTransactionInfo"`
}

type notificationPayload struct {
	Type       string `json:"notificationType"`
	Subtype    string `json:"subtype"`
	ID         string `json:"notificationUUID"`
	Version    string `json:"version"`
	SignedDate milli  `json:"signedDate"`
	Data       *about `json:"data"`
	Summary    *about `json:"summary"`
	AppData    *about `json:"appData"`
}

// ParseNotification verifies the body of a notification posted to till,
// {"signedPayload": "..."}, and returns what it is about. An
// EnvironmentError is a notification of the other environment.
func (c *Client) ParseNotification(ctx context.Context, body []byte) (Notification, error) {
	var in struct {
		Signed string `json:"signedPayload"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return Notification{}, untrusted("the body is not JSON")
	}
	return c.openNotification(ctx, in.Signed)
}

func (c *Client) openNotification(ctx context.Context, signed string) (Notification, error) {
	var p notificationPayload
	if err := c.verifier.open(ctx, signed, &p); err != nil {
		return Notification{}, err
	}
	if p.ID == "" || p.Type == "" || p.Version != "2.0" || p.SignedDate <= 0 {
		return Notification{}, untrusted("not a notification of version 2")
	}
	n := Notification{ID: p.ID, Type: p.Type, Subtype: p.Subtype, SignedAt: p.SignedDate.time()}
	a := p.Data
	for _, other := range []*about{p.Summary, p.AppData} {
		if a == nil {
			a = other
		}
	}
	if a == nil {
		// Tokens of external purchases and unclaimed seats: not till's.
		return n, nil
	}
	if Environment(a.Environment) != c.cfg.Environment {
		return n, &EnvironmentError{Got: Environment(a.Environment), Want: c.cfg.Environment}
	}
	app, ok := c.apps[a.BundleID]
	if !ok || c.cfg.Environment == Production && a.AppAppleID != app.AppleID {
		return Notification{}, untrusted("a notification of app %d %.100q, which till does not serve", a.AppAppleID, a.BundleID)
	}
	n.BundleID = a.BundleID
	if a.Transaction != "" {
		t, err := c.VerifyTransaction(ctx, a.BundleID, a.Transaction)
		if err != nil {
			return Notification{}, err
		}
		n.Transaction = &t
	}
	return n, nil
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

// MissedNotifications hands to each the notifications of a bundle, made in
// [from, to), that Apple could not deliver to till, those it is still trying
// again among them, with Get Notification History. It stops at the first
// error of each. One that till cannot trust is handed with its error.
func (c *Client) MissedNotifications(ctx context.Context, bundle string, from, to time.Time, each func(Notification, error) error) error {
	request := map[string]any{"startDate": from.UnixMilli(), "endDate": to.UnixMilli(), "onlyFailures": true}
	query := url.Values{}
	for range maxPages {
		var out struct {
			History []struct {
				Signed string `json:"signedPayload"`
			} `json:"notificationHistory"`
			HasMore bool   `json:"hasMore"`
			Token   string `json:"paginationToken"`
		}
		if err := c.call(ctx, bundle, http.MethodPost, "/inApps/v1/notifications/history", query, request, &out); err != nil {
			return err
		}
		for _, item := range out.History {
			if err := each(c.openNotification(ctx, item.Signed)); err != nil {
				return err
			}
		}
		if !out.HasMore || out.Token == "" {
			return nil
		}
		query.Set("paginationToken", out.Token)
	}
	return nil
}
