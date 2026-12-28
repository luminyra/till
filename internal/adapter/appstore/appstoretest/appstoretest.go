// Package appstoretest is a fake of Apple's App Store for tests: customers
// buy, renew, change and cancel in it, and Apple refunds; it answers the
// parts of the App Store Server API that till calls, checks their tokens,
// signs what it says with a certificate chain of its own, tells whether that
// is revoked, and makes the notifications that Apple would post.
//
// It is not Apple's App Store: nobody pays, and only a till that was told to
// trust its root certificate takes what it signs.
package appstoretest

import (
	"cmp"
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"uuid"

	"github.com/luminyra/till/internal/adapter/appstore"
	"github.com/luminyra/till/internal/adapter/fakestate"
)

// The app and the key of the fake.
const (
	BundleID = "com.example.shop"
	AppleID  = 1234567890
	IssuerID = "57246542-96fe-1a63-e053-0824d011072a"
	KeyID    = "2X9R4HXF34"
	// Group is the subscription group of its subscriptions.
	Group = "20990001"
)

// Purchase is what a customer buys.
type Purchase struct {
	// Account is the customer's Apple Account; empty is one all the same.
	Account string
	Product string
	// Token is the app account token that the app gave to StoreKit.
	Token string
	// Price is in milliunits of Currency, for the whole quantity.
	Price    int64
	Currency string
	Quantity int64
	// Period is how long a subscription's period lasts; zero is a month of
	// 30 days.
	Period time.Duration
	// Trial makes the first period of a subscription free.
	Trial bool
	// Group is a subscription's group, Group by default.
	Group string
	// Type is a consumable, or an auto-renewable subscription for Subscribe,
	// by default.
	Type string
	// Ownership is PURCHASED by default.
	Ownership string
}

// Transaction is a transaction of the fake.
type Transaction struct {
	Purchase
	ID, Original      string
	Environment       appstore.Environment
	Bundle            string
	Renewal, Upgraded bool
	Bought, Expires   time.Time
	Revoked           time.Time
	Share             int64
	NoPrice, Free     bool
	BundledIn         string
	changed           int
}

type subscription struct {
	status appstore.Status
	latest *Transaction
	renews bool
}

type sent struct {
	payload string
	at      time.Time
	missed  bool
}

// Server is the fake. Its fields may be set before it is used.
type Server struct {
	*httptest.Server
	// Environment is Sandbox by default.
	Environment appstore.Environment
	Now         func() time.Time
	// PageSize is of the lists, 20 as Apple's.
	PageSize int
	Key      *ecdsa.PrivateKey
	Root     Root

	mu       sync.Mutex
	signer   *Signer
	next     int
	changes  int
	list     []*Transaction
	subs     map[string]*subscription
	sent     []sent
	revoked  bool
	ocspDown bool
	failures []failure
	calls    map[string]int
}

type failure struct {
	status int
	body   string
	header http.Header
}

// Unstarted returns a fake that serves nothing by itself: use Handler. url is
// where till reaches it, which its certificates name for their status.
func Unstarted(root Root, key *ecdsa.PrivateKey, url string) *Server {
	return &Server{Environment: appstore.Sandbox, Now: time.Now, PageSize: 20, Key: key, Root: root,
		signer: NewSigner(root, SignerOptions{OCSP: strings.TrimSuffix(url, "/") + "/ocsp"}), subs: map[string]*subscription{}, calls: map[string]int{}}
}

// New returns a fake that serves on a local port. Close it.
func New() *Server {
	var s *Server
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.Handler().ServeHTTP(w, r) }))
	s = Unstarted(NewRoot(), NewKey(), ts.URL)
	s.Server = ts
	return s
}

// Config returns the configuration of a client of the fake.
func (s *Server) Config() appstore.Config {
	return appstore.Config{IssuerID: IssuerID, KeyID: KeyID, PrivateKey: s.Key, Environment: s.Environment,
		Apps: []appstore.App{{BundleID: BundleID, AppleID: AppleID}}, BaseURL: s.URL, Roots: []*x509.Certificate{s.Root.Cert},
		Now: func() time.Time { return s.Now() }}
}

// KeyPEM returns an In-App Purchase key as App Store Connect gives it, .p8.
func KeyPEM(key *ecdsa.PrivateKey) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: must(x509.MarshalPKCS8PrivateKey(key))})
}

// SetRevoked makes the responder say that the certificates are revoked, and
// SetOCSPDown that it does not answer.
func (s *Server) SetRevoked(v bool)  { s.mu.Lock(); s.revoked = v; s.mu.Unlock() }
func (s *Server) SetOCSPDown(v bool) { s.mu.Lock(); s.ocspDown = v; s.mu.Unlock() }

// Fail makes the next call of the API fail with status and, when code is not
// zero, Apple's error code.
func (s *Server) Fail(status, code int, header http.Header) {
	s.mu.Lock()
	defer s.mu.Unlock()
	body := ""
	if code != 0 {
		body = fmt.Sprintf(`{"errorCode":%d,"errorMessage":"failed by the test"}`, code)
	}
	s.failures = append(s.failures, failure{status, body, header})
}

// Calls returns how often a path of the API was called: transactions,
// subscriptions, history, notifications or ocsp.
func (s *Server) Calls(kind string) int { s.mu.Lock(); defer s.mu.Unlock(); return s.calls[kind] }

func (s *Server) add(p Purchase, original string) *Transaction {
	s.next = fakestate.Number(s.next)
	t := &Transaction{Purchase: p, ID: strconv.Itoa(2000000000000000 + s.next), Environment: s.Environment, Bundle: BundleID, Bought: s.Now()}
	t.Quantity = max(1, p.Quantity)
	t.Ownership = cmp.Or(p.Ownership, appstore.Purchased)
	t.Original = cmp.Or(original, t.ID)
	s.list = append(s.list, t)
	s.touch(t)
	return t
}

func (s *Server) touch(t *Transaction) { s.changes++; t.changed = s.changes }

// Buy buys a consumable.
func (s *Server) Buy(p Purchase) Transaction {
	s.mu.Lock()
	defer s.mu.Unlock()
	p.Type = cmp.Or(p.Type, appstore.Consumable)
	return *s.add(p, "")
}

// Subscribe starts a subscription, or starts again the one that the Apple
// Account had in the group: it keeps its original transaction.
func (s *Server) Subscribe(p Purchase) Transaction {
	s.mu.Lock()
	defer s.mu.Unlock()
	p.Type, p.Group = cmp.Or(p.Type, appstore.AutoRenewable), cmp.Or(p.Group, Group)
	if p.Period == 0 {
		p.Period = 30 * 24 * time.Hour
	}
	original := ""
	for id, sub := range s.subs {
		if sub.latest.Account == p.Account && sub.latest.Group == p.Group {
			original = id
		}
	}
	t := s.add(p, original)
	t.Expires, t.Free = t.Bought.Add(p.Period), p.Trial
	s.subs[t.Original] = &subscription{status: appstore.Active, latest: t, renews: true}
	return *t
}

var errNoSuch = errors.New("no such transaction")

func (s *Server) sub(original string, f func(*subscription) *Transaction) (Transaction, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sub := s.subs[original]
	if sub == nil {
		return Transaction{}, errNoSuch
	}
	t := f(sub)
	return *t, nil
}

// Renew charges the next period of a subscription, which starts when the
// last ended, or now after a failure.
func (s *Server) Renew(original string) (Transaction, error) {
	return s.sub(original, func(sub *subscription) *Transaction {
		last := sub.latest
		p := last.Purchase
		p.Trial = false
		t := s.add(p, original)
		if sub.status == appstore.Active {
			t.Bought = last.Expires
		}
		t.Renewal, t.Expires = true, t.Bought.Add(p.Period)
		sub.latest, sub.status = t, appstore.Active
		return t
	})
}

// Upgrade moves a subscription to another product at once, as an upgrade
// does.
func (s *Server) Upgrade(original, product string, price int64) (Transaction, error) {
	return s.sub(original, func(sub *subscription) *Transaction {
		sub.latest.Upgraded = true
		s.touch(sub.latest)
		p := sub.latest.Purchase
		p.Product, p.Price, p.Trial = product, price, false
		t := s.add(p, original)
		t.Expires = t.Bought.Add(p.Period)
		sub.latest, sub.status = t, appstore.Active
		return t
	})
}

// SetStatus sets where a subscription stands, as when a renewal failed or it
// expired.
func (s *Server) SetStatus(original string, st appstore.Status) (Transaction, error) {
	return s.sub(original, func(sub *subscription) *Transaction { sub.status = st; return sub.latest })
}

// SetRenews turns the renewal of a subscription on or off, as its customer
// does in the App Store.
func (s *Server) SetRenews(original string, on bool) (Transaction, error) {
	return s.sub(original, func(sub *subscription) *Transaction { sub.renews = on; return sub.latest })
}

// Refund gives back share of a transaction, in thousandths of a percent.
// Refunding a subscription's latest in full revokes it.
func (s *Server) Refund(id string, share int64) (Transaction, error) {
	return s.Change(id, func(t *Transaction) {
		t.Revoked, t.Share = s.Now(), share
		if sub := s.subs[t.Original]; sub != nil && sub.latest == t && share == 100_000 {
			sub.status = appstore.Revoked
		}
	})
}

// ReverseRefund takes a refund back, as Apple does after a dispute.
func (s *Server) ReverseRefund(id string) (Transaction, error) {
	return s.Change(id, func(t *Transaction) {
		t.Revoked, t.Share = time.Time{}, 0
		if sub := s.subs[t.Original]; sub != nil && sub.latest == t && sub.status == appstore.Revoked {
			sub.status = appstore.Active
		}
	})
}

// Change changes a transaction.
func (s *Server) Change(id string, f func(*Transaction)) (Transaction, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.find(id)
	if t == nil {
		return Transaction{}, errNoSuch
	}
	f(t)
	s.touch(t)
	return *t, nil
}

func (s *Server) find(id string) *Transaction {
	for _, t := range s.list {
		if t.ID == id {
			return t
		}
	}
	return nil
}

// Transactions returns every transaction, the oldest first.
func (s *Server) Transactions() []Transaction {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Transaction, len(s.list))
	for i, t := range s.list {
		out[i] = *t
	}
	return out
}

func milli(t time.Time) int64 { return t.UnixMilli() }

func (s *Server) payload(t *Transaction) map[string]any {
	reason := "PURCHASE"
	if t.Renewal {
		reason = "RENEWAL"
	}
	p := map[string]any{"transactionId": t.ID, "originalTransactionId": t.Original, "bundleId": t.Bundle, "productId": t.Product,
		"purchaseDate": milli(t.Bought), "originalPurchaseDate": milli(t.Bought), "quantity": t.Quantity, "type": t.Type,
		"inAppOwnershipType": t.Ownership, "signedDate": milli(s.Now()), "environment": string(t.Environment), "transactionReason": reason,
		"storefront": "USA", "storefrontId": "143441", "aFieldOfTomorrow": map[string]any{"known": false}}
	if !t.NoPrice {
		p["price"], p["currency"] = t.Price, t.Currency
		if t.Free {
			p["price"] = 0
		}
	}
	if t.Free {
		p["offerType"], p["offerDiscountType"] = 1, appstore.FreeTrial
	}
	if t.Token != "" {
		p["appAccountToken"] = t.Token
	}
	if !t.Expires.IsZero() {
		p["expiresDate"], p["subscriptionGroupIdentifier"] = milli(t.Expires), t.Group
	}
	if t.Upgraded {
		p["isUpgraded"] = true
	}
	if t.BundledIn != "" {
		p["bundleProductId"] = t.BundledIn
	}
	if !t.Revoked.IsZero() {
		p["revocationDate"], p["revocationReason"], p["revocationPercentage"], p["revocationType"] = milli(t.Revoked), 0, t.Share, "REFUND_PRORATED"
		if t.Share == 100_000 {
			p["revocationType"] = "REFUND_FULL"
		}
	}
	return p
}

func (s *Server) renewal(sub *subscription) map[string]any {
	renews := 0
	if sub.renews {
		renews = 1
	}
	return map[string]any{"originalTransactionId": sub.latest.Original, "productId": sub.latest.Product, "autoRenewProductId": sub.latest.Product,
		"autoRenewStatus": renews, "environment": string(s.Environment), "signedDate": milli(s.Now()), "renewalDate": milli(sub.latest.Expires)}
}

// Signed returns a transaction as StoreKit gives it to the app: signed.
func (s *Server) Signed(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.signer.Sign(s.payload(s.find(id)))
}

// SignWith signs a transaction with another signer.
func (s *Server) SignWith(signer *Signer, id string, header ...func(map[string]any)) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return signer.Sign(s.payload(s.find(id)), header...)
}

// Notification returns the body of a notification about a transaction, or
// about none when id is empty, and keeps it: missed says that Apple could
// not deliver it, so that the notification history has it.
func (s *Server) Notification(typ, subtype, id string, missed bool) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	data := map[string]any{"bundleId": BundleID, "bundleVersion": "1", "environment": string(s.Environment)}
	if s.Environment == appstore.Production {
		data["appAppleId"] = AppleID
	}
	if t := s.find(id); t != nil {
		data["bundleId"], data["environment"] = t.Bundle, string(t.Environment)
		data["signedTransactionInfo"] = s.signer.Sign(s.payload(t))
		if sub := s.subs[t.Original]; sub != nil {
			data["signedRenewalInfo"], data["status"] = s.signer.Sign(s.renewal(sub)), sub.status
		}
	}
	p := map[string]any{"notificationType": typ, "notificationUUID": uuid.New().String(), "version": "2.0", "signedDate": milli(s.Now()), "data": data}
	if subtype != "" {
		p["subtype"] = subtype
	}
	signed := s.signer.Sign(p)
	s.sent = append(s.sent, sent{payload: signed, at: s.Now(), missed: missed})
	return must(json.Marshal(map[string]string{"signedPayload": signed}))
}

// Delivered notes that a notification was delivered after all: the history
// of the missed no longer has it.
func (s *Server) Delivered(body []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.sent {
		if strings.Contains(string(body), s.sent[i].payload) {
			s.sent[i].missed = false
		}
	}
}

// SignPayload signs any payload as the App Store.
func (s *Server) SignPayload(payload any) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.signer.Sign(payload)
}

// Handler serves the API and the OCSP responder.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /ocsp", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.calls["ocsp"]++
		signer, now, revoked, down := s.signer, s.Now(), s.revoked, s.ocspDown
		s.mu.Unlock()
		if down {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		signer.serveOCSP(w, r, now, revoked)
	})
	mux.HandleFunc("GET /inApps/v1/transactions/{id}", s.api("transactions", s.transactionInfo))
	mux.HandleFunc("GET /inApps/v1/subscriptions/{id}", s.api("subscriptions", s.statuses))
	mux.HandleFunc("GET /inApps/v2/history/{id}", s.api("history", s.history))
	mux.HandleFunc("POST /inApps/v1/notifications/history", s.api("notifications", s.notifications))
	return mux
}

type apiError struct {
	status, code int
	message      string
}

func (e apiError) Error() string { return e.message }

var notFound = apiError{http.StatusNotFound, 4040010, "Transaction id not found."}

// api checks the token of a call, then answers it, with the lock held.
func (s *Server) api(kind string, h func(*http.Request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.calls[kind]++
		w.Header().Set("Content-Type", "application/json")
		if len(s.failures) > 0 {
			f := s.failures[0]
			s.failures = s.failures[1:]
			maps.Copy(w.Header(), f.header)
			w.WriteHeader(f.status)
			_, _ = w.Write([]byte(f.body))
			return
		}
		if err := s.authorize(r.Header.Get("Authorization")); err != nil {
			http.Error(w, "Unauthenticated", http.StatusUnauthorized)
			return
		}
		out, err := h(r)
		if e, ok := errors.AsType[apiError](err); ok {
			w.WriteHeader(e.status)
			_ = json.NewEncoder(w).Encode(map[string]any{"errorCode": e.code, "errorMessage": e.message})
			return
		}
		_ = json.NewEncoder(w).Encode(out)
	}
}

// authorize checks a token as Apple documents it.
func (s *Server) authorize(header string) error {
	token, ok := strings.CutPrefix(header, "Bearer ")
	parts := strings.Split(token, ".")
	if !ok || len(parts) != 3 {
		return errors.New("no token")
	}
	var h struct{ Alg, Kid, Typ string }
	var c struct {
		Iss, Aud, Bid string
		Iat, Exp      int64
	}
	for i, out := range []any{&h, &c} {
		raw, err := base64.RawURLEncoding.DecodeString(parts[i])
		if err != nil {
			return err
		}
		if err := json.Unmarshal(raw, out); err != nil {
			return err
		}
	}
	now := s.Now().Unix()
	if h.Alg != "ES256" || h.Kid != KeyID || h.Typ != "JWT" || c.Iss != IssuerID || c.Aud != "appstoreconnect-v1" || c.Bid != BundleID ||
		c.Exp <= now || c.Iat > now+60 || c.Exp-c.Iat > 3600 {
		return errors.New("claims")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err != nil || len(sig) != 64 || !ecdsa.Verify(&s.Key.PublicKey, digest[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		return errors.New("signature")
	}
	return nil
}

func (s *Server) transactionInfo(r *http.Request) (any, error) {
	t := s.find(r.PathValue("id"))
	if t == nil {
		return nil, notFound
	}
	return map[string]any{"signedTransactionInfo": s.signer.Sign(s.payload(t))}, nil
}

func (s *Server) statuses(r *http.Request) (any, error) {
	t := s.find(r.PathValue("id"))
	if t == nil {
		return nil, notFound
	}
	groups := map[string][]any{}
	for original, sub := range s.subs {
		if sub.latest.Account == t.Account {
			groups[sub.latest.Group] = append(groups[sub.latest.Group], map[string]any{"originalTransactionId": original, "status": sub.status,
				"signedTransactionInfo": s.signer.Sign(s.payload(sub.latest)), "signedRenewalInfo": s.signer.Sign(s.renewal(sub))})
		}
	}
	data := []any{}
	for g, last := range groups {
		data = append(data, map[string]any{"subscriptionGroupIdentifier": g, "lastTransactions": last})
	}
	return map[string]any{"environment": s.Environment, "bundleId": BundleID, "data": data}, nil
}

func (s *Server) history(r *http.Request) (any, error) {
	t := s.find(r.PathValue("id"))
	if t == nil {
		return nil, notFound
	}
	q := r.URL.Query()
	var list []*Transaction
	for _, other := range s.list {
		if other.Account == t.Account && (!q.Has("productType") || (q.Get("productType") == "AUTO_RENEWABLE") == (other.Type == appstore.AutoRenewable)) &&
			(!q.Has("inAppOwnershipType") || q.Get("inAppOwnershipType") == other.Ownership) &&
			(!q.Has("subscriptionGroupIdentifier") || q.Get("subscriptionGroupIdentifier") == other.Group) {
			list = append(list, other)
		}
	}
	slices.SortFunc(list, func(a, b *Transaction) int {
		if q.Get("sort") == "DESCENDING" {
			a, b = b, a
		}
		return cmp.Compare(a.changed, b.changed)
	})
	from, _ := strconv.Atoi(q.Get("revision"))
	from = min(from, len(list))
	to := min(from+s.PageSize, len(list))
	signed := []string{}
	for _, other := range list[from:to] {
		signed = append(signed, s.signer.Sign(s.payload(other)))
	}
	return map[string]any{"signedTransactions": signed, "revision": strconv.Itoa(to), "hasMore": to < len(list), "bundleId": BundleID, "environment": s.Environment}, nil
}

func (s *Server) notifications(r *http.Request) (any, error) {
	var in struct {
		StartDate, EndDate int64
		OnlyFailures       bool
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.StartDate >= in.EndDate {
		return nil, apiError{http.StatusBadRequest, 4000016, "Invalid request."}
	}
	oldest := 180 * 24 * time.Hour
	if s.Environment == appstore.Sandbox {
		oldest = 30 * 24 * time.Hour
	}
	if time.UnixMilli(in.StartDate).Before(s.Now().Add(-oldest)) {
		return nil, apiError{http.StatusBadRequest, 4000018, "The start date is too far in the past."}
	}
	var list []any
	for _, n := range s.sent {
		if at := milli(n.at); at >= in.StartDate && at <= in.EndDate && (n.missed || !in.OnlyFailures) {
			list = append(list, map[string]any{"signedPayload": n.payload, "sendAttempts": []any{}})
		}
	}
	from, _ := strconv.Atoi(r.URL.Query().Get("paginationToken"))
	from = min(from, len(list))
	to := min(from+s.PageSize, len(list))
	return map[string]any{"notificationHistory": append([]any{}, list[from:to]...), "hasMore": to < len(list), "paginationToken": strconv.Itoa(to)}, nil
}
