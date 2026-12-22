package till

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/luminyra/hail"
	"github.com/luminyra/resil"
	"github.com/luminyra/till/api/event"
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

// Handler returns the HTTP handler, a hail.Receiver: it verifies each
// request's signature, answers 401 to one that does not verify, 500 when
// Events fails, so that till delivers the event again, and 204 otherwise. An
// event that does not decode is logged and answered 204, since no retry
// would help.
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
	return &hail.Receiver{
		Verifier: hail.Verifier{Secrets: secrets},
		Handle: func(ctx context.Context, id string, body []byte) error {
			err := w.Handle(ctx, id, body)
			if errors.Is(err, event.ErrMalformed) {
				return resil.Stop(err)
			}
			return err
		},
		Logger: cmp.Or(w.Logger, slog.Default()).With(slog.String("source", "till")),
	}, nil
}
