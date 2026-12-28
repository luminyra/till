package appstore

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/luminyra/till/internal/adapter/provider"
	contract "github.com/luminyra/till/internal/application/payments/appstore"
	"github.com/luminyra/till/internal/domain"
)

// milli is a time that Apple gives as UNIX milliseconds; zero for none.
type milli int64

func (m milli) time() time.Time {
	if m <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(int64(m)).UTC()
}

type transactionPayload struct {
	TransactionID         string          `json:"transactionId"`
	OriginalTransactionID string          `json:"originalTransactionId"`
	BundleID              string          `json:"bundleId"`
	Environment           string          `json:"environment"`
	ProductID             string          `json:"productId"`
	Group                 string          `json:"subscriptionGroupIdentifier"`
	Type                  string          `json:"type"`
	AppAccountToken       string          `json:"appAccountToken"`
	Ownership             string          `json:"inAppOwnershipType"`
	Quantity              int64           `json:"quantity"`
	Price                 *int64          `json:"price"`
	Currency              string          `json:"currency"`
	OfferDiscountType     string          `json:"offerDiscountType"`
	BundleProductID       string          `json:"bundleProductId"`
	MultiSeat             json.RawMessage `json:"multiSeatInfo"`
	PurchaseDate          milli           `json:"purchaseDate"`
	ExpiresDate           milli           `json:"expiresDate"`
	RevocationDate        milli           `json:"revocationDate"`
	RevocationPercentage  *int64          `json:"revocationPercentage"`
	IsUpgraded            bool            `json:"isUpgraded"`
	SignedDate            milli           `json:"signedDate"`
}

// VerifyTransaction verifies a transaction that the App Store signed, a
// JWSTransaction or a StoreKit transaction's jwsRepresentation, and checks
// that it is of the bundle and of the client's environment.
func (c *Client) VerifyTransaction(ctx context.Context, bundle, signed string) (Transaction, error) {
	var p transactionPayload
	if err := c.verifier.open(ctx, signed, &p); err != nil {
		return Transaction{}, err
	}
	switch {
	case p.BundleID != bundle:
		return Transaction{}, untrusted("a transaction of %.100q, not of %s", p.BundleID, bundle)
	case Environment(p.Environment) != c.cfg.Environment:
		return Transaction{}, &EnvironmentError{Got: Environment(p.Environment), Want: c.cfg.Environment}
	case p.SignedDate <= 0 || p.PurchaseDate <= 0 || p.ProductID == "" || p.Price != nil && *p.Price < 0:
		return Transaction{}, untrusted("transaction lacks a field")
	}
	for _, id := range []string{p.TransactionID, p.OriginalTransactionID} {
		if err := validID(id); err != nil {
			return Transaction{}, err
		}
	}
	t := Transaction{ID: p.TransactionID, OriginalID: p.OriginalTransactionID, BundleID: p.BundleID, Environment: c.cfg.Environment,
		ProductID: p.ProductID, Group: p.Group, Type: p.Type, AccountToken: strings.ToLower(p.AppAccountToken), Ownership: p.Ownership,
		Quantity: max(1, p.Quantity), Priced: p.Price != nil, Currency: p.Currency, Discount: p.OfferDiscountType, Bundle: p.BundleProductID,
		Seats: len(p.MultiSeat) > 0 && string(p.MultiSeat) != "null", PurchasedAt: p.PurchaseDate.time(), ExpiresAt: p.ExpiresDate.time(),
		RevokedAt: p.RevocationDate.time(), Upgraded: p.IsUpgraded, SignedAt: p.SignedDate.time()}
	if p.Price != nil {
		t.Price = *p.Price
	}
	if !t.RevokedAt.IsZero() {
		t.RevokedShare = contract.FullShare
		if p.RevocationPercentage != nil {
			t.RevokedShare = min(max(0, *p.RevocationPercentage), contract.FullShare)
		}
	}
	return t, nil
}

// Transaction reads a transaction, as it stands now, with Get Transaction
// Info: https://developer.apple.com/documentation/appstoreserverapi/get-transaction-info.
func (c *Client) Transaction(ctx context.Context, bundle, id string) (Transaction, error) {
	if err := validID(id); err != nil {
		return Transaction{}, err
	}
	var out struct {
		Signed string `json:"signedTransactionInfo"`
	}
	if err := c.call(ctx, bundle, http.MethodGet, "/inApps/v1/transactions/"+id, nil, nil, &out); err != nil {
		return Transaction{}, err
	}
	t, err := c.VerifyTransaction(ctx, bundle, out.Signed)
	if err == nil && t.ID != id {
		return Transaction{}, untrusted("asked for transaction %s, got %s", id, t.ID)
	}
	return t, err
}

// Subscription reads the subscription of an original transaction with Get
// All Subscription Statuses:
// https://developer.apple.com/documentation/appstoreserverapi/get-all-subscription-statuses.
func (c *Client) Subscription(ctx context.Context, bundle, original string) (Subscription, error) {
	if err := validID(original); err != nil {
		return Subscription{}, err
	}
	var out struct {
		BundleID string `json:"bundleId"`
		Data     []struct {
			Last []struct {
				Original string `json:"originalTransactionId"`
				Status   Status `json:"status"`
				Renewal  string `json:"signedRenewalInfo"`
				Signed   string `json:"signedTransactionInfo"`
			} `json:"lastTransactions"`
		} `json:"data"`
	}
	if err := c.call(ctx, bundle, http.MethodGet, "/inApps/v1/subscriptions/"+original, nil, nil, &out); err != nil {
		return Subscription{}, err
	}
	for _, group := range out.Data {
		for _, last := range group.Last {
			if last.Original != original {
				continue
			}
			t, err := c.VerifyTransaction(ctx, bundle, last.Signed)
			if err != nil {
				return Subscription{}, err
			}
			var renewal struct {
				Original    string `json:"originalTransactionId"`
				Environment string `json:"environment"`
				AutoRenew   int    `json:"autoRenewStatus"`
				SignedDate  milli  `json:"signedDate"`
			}
			if err := c.verifier.open(ctx, last.Renewal, &renewal); err != nil {
				return Subscription{}, err
			}
			if t.OriginalID != original || renewal.Original != original || Environment(renewal.Environment) != c.cfg.Environment {
				return Subscription{}, untrusted("asked for subscription %s, got %s", original, t.OriginalID)
			}
			if last.Status.String() == "unknown" {
				return Subscription{}, &provider.Error{Provider: domain.AppStore, Code: "UNKNOWN_STATUS", Message: "a subscription status that till does not know", Temporary: true}
			}
			s := Subscription{Status: last.Status, Latest: t, Renews: renewal.AutoRenew == 1, SignedAt: t.SignedAt}
			if at := renewal.SignedDate.time(); at.After(s.SignedAt) {
				s.SignedAt = at
			}
			return s, nil
		}
	}
	// Apple signed a transaction of it, so it is there, or will be.
	return Subscription{}, &provider.Error{Provider: domain.AppStore, Code: "NO_SUBSCRIPTION",
		Message: "the App Store tells of no such subscription yet", Temporary: true}
}

// maxPages bounds the pages of a list, of 20 each, against an answer that
// never ends.
const maxPages = 500

// Transactions lists the transactions of a subscription, the last changed
// first, with Get Transaction History:
// https://developer.apple.com/documentation/appstoreserverapi/get-transaction-history.
// It hands them to page, up to 20 at a time, until page wants no more. group
// is the subscription's group.
func (c *Client) Transactions(ctx context.Context, bundle, group, original string, page func([]Transaction) (more bool, err error)) error {
	if err := validID(original); err != nil {
		return err
	}
	query := url.Values{"productType": {"AUTO_RENEWABLE"}, "sort": {"DESCENDING"}, "inAppOwnershipType": {Purchased}, "subscriptionGroupIdentifier": {group}}
	for range maxPages {
		var out struct {
			Signed   []string `json:"signedTransactions"`
			Revision string   `json:"revision"`
			HasMore  bool     `json:"hasMore"`
		}
		if err := c.call(ctx, bundle, http.MethodGet, "/inApps/v2/history/"+original, query, nil, &out); err != nil {
			return err
		}
		var list []Transaction
		for _, signed := range out.Signed {
			t, err := c.VerifyTransaction(ctx, bundle, signed)
			if err != nil {
				return err
			}
			// The history is the customer's, of every subscription they had.
			if t.OriginalID == original {
				list = append(list, t)
			}
		}
		more, err := page(list)
		if err != nil || !more || !out.HasMore || out.Revision == "" {
			return err
		}
		query.Set("revision", out.Revision)
	}
	return nil
}
