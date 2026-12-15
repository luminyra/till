package till

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"

	"github.com/luminyra/hail"
)

// Webhook receives till's events at an app's webhook URL.
type Webhook struct {
	Events
	// Secrets are the app's webhook secrets, whsec_, as till's
	// configuration lists them: any of them verifies a request, so that a
	// secret can be rotated.
	Secrets []string
	// Logger logs the events that failed; nil means slog.Default.
	Logger *slog.Logger
}

const maxBody = 1 << 20

// Handler returns the HTTP handler: it verifies each request's signature,
// answers 401 to one that does not verify, 5xx when Events fails, so that
// till delivers the event again, and 204 otherwise.
func (w Webhook) Handler() (http.Handler, error) {
	if len(w.Secrets) == 0 {
		return nil, errors.New("till: a webhook needs a secret")
	}
	secrets := make([]hail.Secret, len(w.Secrets))
	for i, s := range w.Secrets {
		secret, err := hail.ParseSecret(s)
		if err != nil {
			return nil, fmt.Errorf("till: webhook secret %d: %w", i+1, err)
		}
		secrets[i] = secret
	}
	logger := w.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			rw.Header().Set("Allow", http.MethodPost)
			http.Error(rw, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(rw, r.Body, maxBody))
		if err != nil {
			status := http.StatusBadRequest
			if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
				status = http.StatusRequestEntityTooLarge
			}
			http.Error(rw, http.StatusText(status), status)
			return
		}
		if hail.Verify(r.Header, body, secrets...) != nil {
			http.Error(rw, "unauthorized", http.StatusUnauthorized)
			return
		}
		id := r.Header.Get(hail.HeaderID)
		if err := w.Handle(r.Context(), id, body); err != nil {
			logger.ErrorContext(r.Context(), "till webhook failed", slog.String("id", id), slog.Any("error", err))
			http.Error(rw, "failed", http.StatusInternalServerError)
			return
		}
		rw.WriteHeader(http.StatusNoContent)
	}), nil
}
