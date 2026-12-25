// Package rpc serves till.payment.v1's PaymentService, CreditService,
// SubscriptionService and AppStoreService over gRPC and, through trans's gateway, HTTP/JSON,
// for apps' backends with a till key and for users with ward's access
// tokens. It also makes the payloads of the pushes to customers' devices.
package rpc

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"log/slog"
	"maps"
	"slices"
	"strings"

	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/service"
	"github.com/luminyra/trans"
	"github.com/luminyra/trans/rpc/mw"
	ward "github.com/luminyra/ward/sdk"
)

// ErrorDomain qualifies till's error reasons.
const ErrorDomain trans.Domain = "till.luminyra.dev"

// KeyPrefix starts every till key, so that a key is told from a token.
const KeyPrefix = "till_sk_"

var (
	errNoApp      = ErrorDomain.Error(trans.PermissionDenied, "TILL_UNKNOWN_APP", "The token is for no app that till serves.")
	errBadKey     = ErrorDomain.Error(trans.Unauthenticated, "TILL_INVALID_KEY", "The till key is not valid.")
	errNoVerifier = ErrorDomain.Error(trans.Unauthenticated, "TILL_KEY_REQUIRED", "Call till with one of the app's till keys.")
)

// toPublic turns till's domain errors into trans errors, whose reason is
// the error's TILL_ code and whose message is its public one. Other errors
// pass, and trans hides them.
var toPublic = ErrorDomain.MapCodes(map[string]trans.Code{
	"TILL_INVALID_ARGUMENT":     trans.InvalidArgument,
	"TILL_NOT_FOUND":            trans.NotFound,
	"TILL_FORBIDDEN":            trans.PermissionDenied,
	"TILL_IDEMPOTENCY_CONFLICT": trans.AlreadyExists,
	"TILL_NOT_REFUNDABLE":       trans.FailedPrecondition,
	"TILL_NOT_CANCELABLE":       trans.FailedPrecondition,
	"TILL_INSUFFICIENT_CREDIT":  trans.FailedPrecondition,
	"TILL_SPEND_CLOSED":         trans.FailedPrecondition,
	"TILL_SUBSCRIPTION_ENDED":   trans.FailedPrecondition,
	"TILL_CUSTOMER_DELETED":     trans.FailedPrecondition,
	"TILL_STRIPE_UNAVAILABLE":   trans.Unavailable,
	"TILL_STRIPE_REJECTED":      trans.FailedPrecondition,
	"TILL_PROVIDER_UNAVAILABLE": trans.Unavailable,
	"TILL_PROVIDER_REJECTED":    trans.FailedPrecondition,
	"TILL_UNSUPPORTED":          trans.FailedPrecondition,
	"TILL_APP_STORE_MANAGED":    trans.FailedPrecondition,
	"TILL_SUBSCRIPTION_EXISTS":  trans.FailedPrecondition,
})

// Auth authenticates calls: an app's backend by one of the app's till
// keys, a user by ward's access token or by the identity that a gateway
// signed.
type Auth struct {
	// Keys are the SHA-256 digests of the apps' till keys, by app ID.
	Keys map[string][][32]byte
	// Apps are the app IDs whose users may call.
	Apps []string
	// Verifier checks access tokens and gateway signatures; nil admits
	// backends alone.
	Verifier *ward.Verifier
}

// HashKey returns the digest of a till key, as Auth.Keys holds it.
func HashKey(key string) [32]byte { return sha256.Sum256([]byte(key)) }

type backendKey struct{}

// Authenticate fits mw.Authenticate.
func (a Auth) Authenticate(ctx context.Context, authorization string) (context.Context, error) {
	if token, ok := strings.CutPrefix(authorization, "Bearer "); ok && strings.HasPrefix(token, KeyPrefix) {
		digest := HashKey(token)
		for _, app := range slices.Sorted(maps.Keys(a.Keys)) {
			for _, k := range a.Keys[app] {
				if subtle.ConstantTimeCompare(digest[:], k[:]) == 1 {
					return context.WithValue(ctx, backendKey{}, app), nil
				}
			}
		}
		return ctx, errBadKey
	}
	if a.Verifier == nil {
		return ctx, errNoVerifier
	}
	return a.Verifier.Authenticate(ctx, authorization)
}

// Caller returns the caller of an authenticated call.
func (a Auth) Caller(ctx context.Context) (service.Caller, error) {
	if app, ok := ctx.Value(backendKey{}).(string); ok {
		return service.Caller{App: app, Backend: true}, nil
	}
	id, ok := ward.FromContext(ctx)
	if !ok || !slices.Contains(a.Apps, id.AppID) || id.UserID == "" {
		return service.Caller{}, errNoApp
	}
	if !domain.ValidKey(id.UserID) {
		return service.Caller{}, errNoApp
	}
	// A gateway's client address is in the identity that its signature
	// covers (ReadIdentity checked it), so the client cannot forge it; an
	// access token carries none, and Identity-Client-Ip headers that come
	// without a valid signature are never read.
	return service.Caller{App: id.AppID, User: id.UserID, ClientIP: id.ClientIP}, nil
}

// Middleware returns the server's middleware: authentication, the request
// log and the error mapping.
func Middleware(auth Auth, logger *slog.Logger) []mw.Server {
	return []mw.Server{
		mw.Authenticate(auth.Authenticate),
		mw.Log(logger, mw.LogConfig{}),
		mw.MapErrors(toPublic),
	}
}
