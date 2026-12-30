// Package rpc serves till.payment.v1's PaymentService, CreditService,
// SubscriptionService and AppStoreService over gRPC and, through trans's gateway, HTTP/JSON,
// for apps' backends with a till key and for users with ward's access
// tokens. It also makes the payloads of the pushes to customers' devices.
package rpc

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/luminyra/till/internal/application/payments"
	"github.com/luminyra/till/internal/application/settings"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/trans"
	"github.com/luminyra/trans/rpc/mw"
	ward "github.com/luminyra/ward/sdk/go"
	"github.com/luminyra/ward/sdk/go/apps"
)

// ErrorDomain qualifies till's error reasons.
const ErrorDomain trans.Domain = "till.luminyra.dev"

// KeyPrefix starts every till key, so that a key is told from a token.
const KeyPrefix = settings.KeyPrefix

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

// Apps are the apps that till serves now, which operators change.
type Apps interface {
	// Key returns the app whose till key has the digest, as settings.Digest
	// makes it.
	Key(digest string) (app string, ok bool)
	// IDs lists the apps whose backends and users may call.
	IDs() []string
}

// Auth authenticates calls: an app's backend by one of the app's till
// keys, a user by ward's access token or by the identity that a gateway
// signed.
type Auth struct {
	Apps Apps
	// Users checks access tokens and gateway signatures; nil admits
	// backends alone.
	Users *apps.Verifier
}

type backendKey struct{}

// Authenticate fits mw.Authenticate.
func (a Auth) Authenticate(ctx context.Context, authorization string) (context.Context, error) {
	if token, ok := strings.CutPrefix(authorization, "Bearer "); ok && strings.HasPrefix(token, KeyPrefix) {
		// Found by its digest, which tells nothing of the key by how long that
		// takes.
		if app, ok := a.Apps.Key(settings.Digest(token)); ok {
			return context.WithValue(ctx, backendKey{}, app), nil
		}
		return ctx, errBadKey
	}
	if a.Users == nil {
		return ctx, errNoVerifier
	}
	verified, err := a.Users.Authenticate(ctx, authorization)
	if errors.Is(err, apps.ErrNotServed) {
		err = fmt.Errorf("%w: %w", errNoApp, err)
	}
	return verified, err
}

// Caller returns the caller of an authenticated call.
func (a Auth) Caller(ctx context.Context) (payments.Caller, error) {
	if app, ok := ctx.Value(backendKey{}).(string); ok {
		return payments.Caller{App: app, Backend: true}, nil
	}
	id, ok := ward.FromContext(ctx)
	if !ok || !slices.Contains(a.Apps.IDs(), id.AppID) || id.UserID == "" {
		return payments.Caller{}, errNoApp
	}
	if !domain.ValidKey(id.UserID) {
		return payments.Caller{}, errNoApp
	}
	// A gateway's client address is in the identity that its signature
	// covers (ReadIdentity checked it), so the client cannot forge it; an
	// access token carries none, and Identity-Client-Ip headers that come
	// without a valid signature are never read.
	return payments.Caller{App: id.AppID, User: id.UserID, ClientIP: id.ClientIP}, nil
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
