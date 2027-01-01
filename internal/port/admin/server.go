// Package admin serves the API of till's web console: JSON over HTTP, on a
// listener of its own, for operators who sign in at ward. It is apart from
// the API of the apps: a till key or an app's user opens nothing here, and
// every call checks the operator's role again.
package admin

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/luminyra/errs"
	"github.com/luminyra/seal"
	"github.com/luminyra/till/internal/application/payments"
	"github.com/luminyra/till/internal/application/settings"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/trans"
	"github.com/luminyra/wake"
	ward "github.com/luminyra/ward/sdk/go"
)

// Config configures the API.
type Config struct {
	// AdminRoles are the roles, in the console's ward app, that may change
	// things, and ViewerRoles those that may only read.
	AdminRoles, ViewerRoles []string
	// SettingsRoles are those that may change the providers, the apps and what
	// they sell.
	SettingsRoles []string
	// CORSOrigins are the origins the console is served from.
	CORSOrigins []string
	// Defaults are the rules of the configuration file, and ReconcileOff says that
	// it turns the daily reconciliation off.
	Defaults     domain.Rules
	ReconcileOff bool
}

// LiveSettings exposes the running configuration to the console.
type LiveSettings interface {
	Known() []string
	Problem(domain.Provider) (int, error)
	AppProblem(string) error
	Test() []domain.Provider
	Currencies() []string
}

// Server serves the API.
type Server struct {
	Config
	// Live are the settings in use, and Settings changes them.
	Live     LiveSettings
	Settings *settings.Service
	// Service does what operators ask for.
	Service *payments.Service
	// Verifier checks the access tokens of the console's ward app.
	Verifier *ward.Verifier
	Logger   *slog.Logger
}

// maxBody bounds the body of a request, and maxSetUpBody that of one that
// changes the settings, which may hold keys and certificates.
const (
	maxBody      = 64 << 10
	maxSetUpBody = 128 << 10
)

// errors of the API itself, beside the service's.
var (
	errNoEndpoint      = failure{http.StatusNotFound, "TILL_NOT_FOUND", "No such endpoint.", ""}
	errUnauthenticated = failure{http.StatusUnauthorized, "TILL_UNAUTHENTICATED", "Sign in: send an access token of the console's ward app.", ""}
	errNoRole          = failure{http.StatusForbidden, "TILL_ROLE_REQUIRED", "Your account has no role in this console.", ""}
	errReadOnly        = failure{http.StatusForbidden, "TILL_ADMIN_REQUIRED", "Your role may only read.", ""}
	errNotSettings     = failure{http.StatusForbidden, "TILL_SETTINGS_ROLE_REQUIRED", "Your role may not change the settings.", ""}
	errKeys            = failure{http.StatusServiceUnavailable, "TILL_AUTH_UNAVAILABLE", "ward's keys cannot be read. Try again.", ""}
	errInternal        = failure{http.StatusInternalServerError, "TILL_INTERNAL", "Something went wrong.", ""}
)

// failure is the body of an error: a code to act on and a message in
// English.
type failure struct {
	status  int
	Code    string `json:"code"`
	Message string `json:"message"`
	// Field names the setting at fault, for one that is not valid.
	Field string `json:"field,omitempty"`
}

func (f failure) Error() string { return f.Code + ": " + f.Message }

func invalid(message string) error {
	return failure{http.StatusBadRequest, "TILL_INVALID_ARGUMENT", message, ""}
}

// statuses are the HTTP statuses of the service's codes.
var statuses = map[string]int{
	"TILL_INVALID_ARGUMENT":     http.StatusBadRequest,
	"TILL_NOT_FOUND":            http.StatusNotFound,
	"TILL_FORBIDDEN":            http.StatusForbidden,
	"TILL_IDEMPOTENCY_CONFLICT": http.StatusConflict,
	"TILL_NOT_REFUNDABLE":       http.StatusUnprocessableEntity,
	"TILL_INSUFFICIENT_CREDIT":  http.StatusUnprocessableEntity,
	"TILL_SUBSCRIPTION_ENDED":   http.StatusUnprocessableEntity,
	"TILL_CUSTOMER_DELETED":     http.StatusUnprocessableEntity,
	"TILL_STRIPE_REJECTED":      http.StatusUnprocessableEntity,
	"TILL_PROVIDER_REJECTED":    http.StatusUnprocessableEntity,
	"TILL_UNSUPPORTED":          http.StatusUnprocessableEntity,
	"TILL_APP_STORE_MANAGED":    http.StatusUnprocessableEntity,
	"TILL_SUBSCRIPTION_EXISTS":  http.StatusUnprocessableEntity,
	"TILL_STRIPE_UNAVAILABLE":   http.StatusServiceUnavailable,
	"TILL_PROVIDER_UNAVAILABLE": http.StatusServiceUnavailable,
	"TILL_WARD_UNAVAILABLE":     http.StatusServiceUnavailable,
	"TILL_SETTINGS_CHANGED":     http.StatusConflict,
	"TILL_ACCOUNT_IN_USE":       http.StatusConflict,
	"TILL_MIXED_MODES":          http.StatusConflict,
	"TILL_IN_USE":               http.StatusConflict,
}

// caller is the operator of a request.
type caller struct {
	payments.Operator
	admin    bool
	settings bool
}

// right is what a request takes, besides a role in the console.
type right int

const (
	toRead right = iota
	// toOperate is to refund, grant credit and cancel.
	toOperate
	// toSetUp is to change the providers, the apps and what they sell.
	toSetUp
)

type handler func(r *http.Request, c caller) (any, error)

// Handler returns the API.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	read := func(pattern string, h handler) { mux.Handle(pattern, s.serve(toRead, h)) }
	change := func(pattern string, h handler) { mux.Handle(pattern, s.serve(toOperate, h)) }
	setUp := func(pattern string, h handler) { mux.Handle(pattern, s.serve(toSetUp, h)) }
	read("GET /v1/me", s.me)
	read("GET /v1/overview", s.overview)
	read("GET /v1/payments", s.payments)
	read("GET /v1/payments/{id}", s.payment)
	change("POST /v1/payments/{id}/refunds", s.refund)
	read("GET /v1/credit", s.credit)
	read("GET /v1/credit/customer", s.creditCustomer)
	read("GET /v1/credit/entries", s.creditEntries)
	change("POST /v1/credit/grants", s.grant)
	read("GET /v1/subscriptions", s.subscriptions)
	read("GET /v1/subscriptions/{id}", s.subscription)
	change("POST /v1/subscriptions/{id}/cancel", s.cancel)
	change("POST /v1/subscriptions/{id}/resume", s.resume)
	read("GET /v1/disputes", s.disputes)
	read("GET /v1/reconciliations", s.reconciliations)
	read("GET /v1/reconciliations/{day}", s.reconciliation)
	change("POST /v1/reconciliations/{day}/runs", s.reconcile)
	read("GET /v1/ledger/accounts", s.ledgerAccounts)
	read("GET /v1/ledger/entries", s.ledgerEntries)
	read("GET /v1/audit", s.auditLog)
	read("GET /v1/rules", s.rules)
	setUp("PUT /v1/rules", s.saveRules)
	read("GET /v1/providers", s.providers)
	setUp("PUT /v1/providers/{provider}", s.saveProvider)
	setUp("DELETE /v1/providers/{provider}", s.deleteProvider)
	setUp("POST /v1/providers/{provider}/switch", s.switchProvider)
	read("GET /v1/providers/{provider}/versions", s.providerVersions)
	setUp("POST /v1/providers/{provider}/versions/{version}/restore", s.rollbackProvider)
	read("GET /v1/admin/apps", s.servedApps)
	setUp("POST /v1/admin/apps", s.serveApp)
	setUp("POST /v1/admin/apps/{action}", s.appAction)
	read("GET /v1/apps", s.apps)
	setUp("POST /v1/apps", s.createApp)
	read("GET /v1/apps/{app}", s.app)
	setUp("PUT /v1/apps/{app}", s.saveApp)
	setUp("DELETE /v1/apps/{app}", s.deleteApp)
	setUp("PUT /v1/apps/{app}/ward-key", s.setWardKey)
	setUp("POST /v1/apps/{app}/webhook-secret", s.rotateWebhookSecret)
	setUp("POST /v1/apps/{app}/keys", s.createKey)
	setUp("DELETE /v1/apps/{app}/keys/{key}", s.revokeKey)
	setUp("PUT /v1/apps/{app}/plans/{id}", s.savePlan)
	setUp("DELETE /v1/apps/{app}/plans/{id}", s.deletePlan)
	setUp("PUT /v1/apps/{app}/packs/{id}", s.savePack)
	setUp("DELETE /v1/apps/{app}/packs/{id}", s.deletePack)
	read("GET /v1/apps/{app}/prices", s.checkPrices)
	mux.Handle("/", s.serve(toRead, func(*http.Request, caller) (any, error) {
		return nil, errNoEndpoint
	}))
	return s.cors(mux)
}

// cors lets the console, served from an origin of its own, call the API.
func (s *Server) cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Add("Vary", "Origin")
		origin := r.Header.Get("Origin")
		allowed := origin != "" && slices.Contains(s.CORSOrigins, origin)
		if allowed {
			h.Set("Access-Control-Allow-Origin", origin)
			h.Set("Access-Control-Expose-Headers", "X-Request-Id")
		}
		if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
			if allowed {
				h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE")
				h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
				h.Set("Access-Control-Max-Age", "600")
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// serve checks the caller, who needs the right to what h does, runs h and
// writes its answer.
func (s *Server) serve(to right, h handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := domain.NewID("req")
		w.Header().Set("X-Request-Id", id)
		c, err := s.authenticate(r)
		if err == nil && (to == toOperate && !c.admin || to == toSetUp && !c.settings) {
			s.Logger.WarnContext(r.Context(), "operator without the role refused", slog.String("operator", c.ID), slog.String("path", r.URL.Path))
			err = errReadOnly
			if to == toSetUp {
				err = errNotSettings
			}
		}
		if err != nil {
			s.fail(w, r, id, err)
			return
		}
		ctx := wake.WithOrigin(r.Context(), wake.Origin{Actor: wake.UserActor(c.ID), RequestID: id,
			Client: wake.Client{IP: clientIP(r), UserAgent: r.UserAgent()}})
		r = r.WithContext(ctx)
		if !storable(r.URL.Path) || !storableQuery(r.URL.Query()) {
			s.fail(w, r, id, invalid("The URL holds what is not text."))
			return
		}
		limit := int64(maxBody)
		if to == toSetUp {
			limit = maxSetUpBody
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		out, err := h(r, c)
		if err != nil {
			s.fail(w, r, id, err)
			return
		}
		status := http.StatusOK
		if a, ok := out.(accepted); ok {
			status, out = http.StatusAccepted, a.body
		}
		write(w, status, out)
	})
}

// storable reports whether PostgreSQL takes s as text.
func storable(s string) bool { return utf8.ValidString(s) && !strings.ContainsRune(s, 0) }

func storableQuery(q url.Values) bool {
	for _, values := range q {
		if !storable(strings.Join(values, "")) {
			return false
		}
	}
	return true
}

// accepted is an answer to a request that is still under way.
type accepted struct{ body any }

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// authenticate returns the operator who sent r. Only an access token of the
// console's app, of a person with one of the roles, is one.
func (s *Server) authenticate(r *http.Request) (caller, error) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || token == "" {
		return caller{}, errUnauthenticated
	}
	id, err := s.Verifier.Verify(r.Context(), token)
	switch {
	case errors.Is(err, seal.ErrKeysUnavailable):
		s.Logger.WarnContext(r.Context(), "ward's keys not read", slog.Any("error", err))
		return caller{}, errKeys
	case err != nil, id.UserID == "":
		return caller{}, errUnauthenticated
	case id.IsMachine():
		return caller{}, errNoRole
	}
	c := caller{
		ID: id.UserID, Name: cmp.Or(id.DisplayName(), id.UserID),
		admin: id.HasRole(s.AdminRoles...), settings: id.HasRole(s.SettingsRoles...),
	}
	if !c.admin && !c.settings && !id.HasRole(s.ViewerRoles...) {
		return caller{}, errNoRole
	}
	return c, nil
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, id string, err error) {
	var f failure
	if !errors.As(err, &f) {
		code, _ := errs.Code.Outer(err)
		if status, ok := statuses[code]; ok {
			message, _ := errs.Public.Outer(err)
			field, _ := domain.Field.Outer(err)
			f = failure{status, code, message, field}
		} else if r.Context().Err() != nil {
			return
		} else {
			s.Logger.ErrorContext(r.Context(), "console request failed", slog.String("request_id", id), slog.String("path", r.URL.Path), slog.Any("error", err))
			f = errInternal
		}
	}
	if f.status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	write(w, f.status, f)
}

func write(w http.ResponseWriter, status int, v any) {
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// decode reads a request's body, which holds one object without unknown
// fields.
func decode(r *http.Request, v any) error {
	body := trans.JSONBody{DisallowUnknownFields: true}
	if err := body.Decode(r.Body, v); err != nil {
		if errors.Is(err, trans.ErrTrailingJSON) {
			return invalid("The body holds more than one JSON object.")
		}
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			return failure{http.StatusRequestEntityTooLarge, "TILL_INVALID_ARGUMENT", "The request is too large.", ""}
		}
		return invalid("The body is not the JSON object this request takes.")
	}
	return nil
}

func (s *Server) me(_ *http.Request, c caller) (any, error) {
	role := "viewer"
	if c.admin {
		role = "admin"
	}
	return map[string]any{"id": c.ID, "name": c.Name, "role": role, "settings": c.settings, "apps": orEmpty(s.Live.Known()), "currencies": orEmpty(s.currencies()),
		"test_providers": s.Live.Test()}, nil
}

// currencies are those that the configuration, the rules and the apps name, and
// those that the rules once named, in which there may be payments.
func (s *Server) currencies() []string {
	all := append(slices.Clone(s.Defaults.Currencies), s.Live.Currencies()...)
	slices.Sort(all)
	return slices.Compact(all)
}

// detached keeps a change going when its caller hangs up: a provider that
// was asked must be heard.
func detached(r *http.Request) context.Context { return context.WithoutCancel(r.Context()) }
