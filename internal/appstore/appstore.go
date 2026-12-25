// Package appstore is till's client of Apple's App Store: the App Store
// Server API, with which till reads the transactions and subscriptions of an
// app's customers and the notifications that did not arrive, and the
// verification of what the App Store signs, the transactions that apps hand
// in and the App Store Server Notifications V2 that Apple posts.
//
// Apple bills the customer inside the app, through StoreKit: till never
// starts, refunds or cancels anything there. It learns of a purchase from
// the app or from a notification, and then reads it from the API, which is
// the truth.
//
// The formats are those of
// https://developer.apple.com/documentation/appstoreserverapi (1.26,
// 2026-12-16) and
// https://developer.apple.com/documentation/appstoreservernotifications.
// It is written on the standard library and golang.org/x/crypto/ocsp.
package appstore

import (
	"cmp"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/luminyra/resil"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/provider"
)

// Environment is one of the App Store's two worlds, whose transactions and
// API are apart: https://developer.apple.com/documentation/appstoreserverapi/environment.
type Environment string

const (
	Production Environment = "Production"
	// Sandbox is where TestFlight, App Review and developers buy without
	// paying.
	Sandbox Environment = "Sandbox"
)

// The addresses of the App Store Server API.
const (
	ProductionURL = "https://api.storekit.apple.com"
	SandboxURL    = "https://api.storekit-sandbox.apple.com"
)

// BaseURL returns the address of the environment's API.
func (e Environment) BaseURL() string {
	if e == Sandbox {
		return SandboxURL
	}
	return ProductionURL
}

// audience and tokenLife are of the JSON Web Tokens that authorize the API's
// calls: https://developer.apple.com/documentation/appstoreserverapi/generating-json-web-tokens-for-api-requests,
// which refuses one that lasts more than an hour.
const (
	audience  = "appstoreconnect-v1"
	tokenLife = 10 * time.Minute
)

// maxRetryAfter is the longest wait that a rate limit asks for and a call
// waits out; a longer one ends the attempts, and the call fails as temporary.
const maxRetryAfter = 10 * time.Second

// App is an app in the App Store.
type App struct {
	// BundleID is its bundle identifier, such as com.example.shop.
	BundleID string
	// AppleID is its number in App Store Connect, which notifications of
	// production name; zero in the sandbox, where they name none.
	AppleID int64
}

// Config configures a Client.
type Config struct {
	// IssuerID and KeyID name the In-App Purchase key PrivateKey of App
	// Store Connect.
	IssuerID, KeyID string
	PrivateKey      *ecdsa.PrivateKey
	Environment     Environment
	Apps            []App
	// BaseURL is the API's address; empty means the environment's.
	BaseURL string
	// Roots are the certificates that the App Store's signatures go back to;
	// empty means Apple's. Others are for tests.
	Roots []*x509.Certificate
	// SkipOCSP leaves out asking Apple whether a certificate was revoked.
	SkipOCSP bool
	// HTTP sends the requests, those to the OCSP responder too.
	HTTP *http.Client
	// Retry retries requests that failed on the network, were rate limited
	// or met a server error. The zero value makes three attempts.
	Retry resil.Retry
	Now   func() time.Time
}

// Client reads the App Store. It is safe for concurrent use.
type Client struct {
	cfg      Config
	base     string
	http     *http.Client
	apps     map[string]App
	verifier verifier
	now      func() time.Time
}

// New returns a client.
func New(cfg Config) (*Client, error) {
	switch {
	case cfg.IssuerID == "" || cfg.KeyID == "":
		return nil, errors.New("appstore: issuer ID and key ID are required")
	case cfg.PrivateKey == nil || cfg.PrivateKey.Curve != elliptic.P256():
		return nil, errors.New("appstore: a P-256 private key is required")
	case cfg.Environment != Production && cfg.Environment != Sandbox:
		return nil, errors.New("appstore: environment must be Production or Sandbox")
	}
	c := &Client{cfg: cfg, base: strings.TrimSuffix(cmp.Or(cfg.BaseURL, cfg.Environment.BaseURL()), "/"),
		http: cmp.Or(cfg.HTTP, &http.Client{Timeout: 30 * time.Second}), apps: map[string]App{}, now: cfg.Now}
	if c.now == nil {
		c.now = time.Now
	}
	for _, a := range cfg.Apps {
		if a.BundleID == "" || cfg.Environment == Production && a.AppleID == 0 {
			return nil, errors.New("appstore: an app needs its bundle ID and, in production, its Apple ID")
		}
		c.apps[a.BundleID] = a
	}
	if err := cfg.Retry.Validate(); err != nil {
		return nil, fmt.Errorf("appstore: retry: %w", err)
	}
	c.cfg.Retry.Retryable = retryable
	c.cfg.Retry.WaitFor = func(attempt int, err error) (time.Duration, bool) {
		if e, ok := errors.AsType[*limited](err); ok {
			return max(cfg.Retry.Backoff(attempt), e.wait), true
		}
		return 0, false
	}
	pool := x509.NewCertPool()
	roots := cfg.Roots
	if len(roots) == 0 {
		roots = Roots()
	}
	for _, r := range roots {
		pool.AddCert(r)
	}
	c.verifier = verifier{roots: pool, skipOCSP: cfg.SkipOCSP, http: c.http, now: c.now}
	return c, nil
}

// Environment returns the environment the client reads.
func (c *Client) Environment() Environment { return c.cfg.Environment }

// ParseKey reads the private key of an In-App Purchase key, the .p8 file
// that App Store Connect gives once: PKCS #8 in PEM.
func ParseKey(data []byte) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, errors.New("not a private key in PEM")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("not a PKCS #8 private key")
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok || key.Curve != elliptic.P256() {
		return nil, errors.New("not a P-256 key, as App Store Connect makes them")
	}
	return key, nil
}

// token returns a new JSON Web Token for a call about a bundle. It has the
// header and the claims that Apple lists and no others: package seal adds a
// subject, which Apple gives a meaning of its own in tokens of this audience.
func (c *Client) token(bundle string) (string, error) {
	now := c.now()
	header, err := json.Marshal(map[string]string{"alg": "ES256", "kid": c.cfg.KeyID, "typ": "JWT"})
	if err != nil {
		return "", err
	}
	claims, err := json.Marshal(map[string]any{"iss": c.cfg.IssuerID, "iat": now.Unix(), "exp": now.Add(tokenLife).Unix(),
		"aud": audience, "bid": bundle})
	if err != nil {
		return "", err
	}
	signing := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(claims)
	return SignES256(c.cfg.PrivateKey, signing)
}

// SignES256 appends the ES256 signature of a JWS's signing input to it, as
// RFC 7518, section 3.4, has it: r and s of 32 bytes each.
func SignES256(key *ecdsa.PrivateKey, signing string) (string, error) {
	digest := sha256.Sum256([]byte(signing))
	r, s, err := ecdsa.Sign(rand.Reader, key, digest[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return signing + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// codeTransactionNotFound is TransactionIdNotFoundError:
// https://developer.apple.com/documentation/appstoreserverapi/error-codes.
const codeTransactionNotFound = "4040010"

// retryableCodes are the codes that Apple lists under "Errors to retry",
// whose HTTP status, 404 for most, does not tell.
var retryableCodes = map[string]bool{"4040002": true, "4040004": true, "4040006": true, "5000001": true}

// IsNotFound reports whether err is Apple's answer that it has no such
// transaction.
func IsNotFound(err error) bool {
	e, ok := errors.AsType[*provider.Error](err)
	return ok && e.Code == codeTransactionNotFound
}

// limited is a rate limit that names when to call again.
type limited struct {
	err  *provider.Error
	wait time.Duration
}

func (l *limited) Error() string { return l.err.Error() }
func (l *limited) Unwrap() error { return l.err }

func retryable(err error) bool {
	if l, ok := errors.AsType[*limited](err); ok {
		return l.wait <= maxRetryAfter
	}
	if e, ok := errors.AsType[*provider.Error](err); ok {
		return e.Temporary
	}
	return !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
}

// call sends a request about a bundle, with retries, and decodes the answer.
func (c *Client) call(ctx context.Context, bundle, method, path string, query url.Values, in, out any) error {
	var body []byte
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return err
		}
	}
	return c.cfg.Retry.Do(ctx, func(ctx context.Context) error {
		return c.once(ctx, bundle, method, path, query, body, out)
	})
}

func (c *Client) once(ctx context.Context, bundle, method, path string, query url.Values, body []byte, out any) error {
	target := c.base + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, target, strings.NewReader(string(body)))
	if err != nil {
		return resil.Stop(fmt.Errorf("appstore: %w", err))
	}
	token, err := c.token(bundle)
	if err != nil {
		return resil.Stop(fmt.Errorf("appstore: token: %w", err))
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("appstore: %s: %w", method, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return fmt.Errorf("appstore: %s: %w", method, err)
	}
	if resp.StatusCode != http.StatusOK {
		return c.failure(resp, data)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return &provider.Error{Provider: domain.AppStore, Status: resp.StatusCode, Code: "INVALID_ANSWER", Message: "the answer is not JSON", Temporary: true}
	}
	return nil
}

// failure reads an error of the API, {"errorCode": 4040010, "errorMessage":
// "Transaction id not found."}. A refused token has no such body.
func (c *Client) failure(resp *http.Response, data []byte) error {
	var body struct {
		Code    json.Number `json:"errorCode"`
		Message string      `json:"errorMessage"`
	}
	_ = json.Unmarshal(data, &body)
	e := &provider.Error{Provider: domain.AppStore, Status: resp.StatusCode, Code: cmp.Or(body.Code.String(), http.StatusText(resp.StatusCode)),
		Message: body.Message, KeyRefused: resp.StatusCode == http.StatusUnauthorized}
	e.Temporary = resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 || retryableCodes[e.Code]
	if resp.StatusCode == http.StatusTooManyRequests {
		// Not RFC 9110's: "a UNIX time, in milliseconds"
		// (https://developer.apple.com/documentation/appstoreserverapi/identifying-rate-limits).
		if ms, err := strconv.ParseInt(resp.Header.Get("Retry-After"), 10, 64); err == nil && ms > 0 {
			return &limited{err: e, wait: max(0, time.UnixMilli(ms).Sub(c.now()))}
		}
	}
	return e
}

// idPattern is of the transaction identifiers, which go into the paths of
// requests: Apple's are digits.
var idPattern = regexp.MustCompile(`^[0-9]{1,32}$`)

func validID(id string) error {
	if !idPattern.MatchString(id) {
		return untrusted("transaction identifier %.40q", id)
	}
	return nil
}
