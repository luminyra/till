// Package wardapps asks ward about the apps that till serves.
package wardapps

import (
	"context"
	"errors"
	"net/http"
	"time"

	ward "github.com/luminyra/ward/sdk"
	"github.com/luminyra/ward/sdk/leavers"
)

// Apps asks the ward at URL.
type Apps struct {
	URL string
	// Client is for a ward behind mutual TLS. Nil is http.DefaultClient.
	Client *http.Client
}

const timeout = 10 * time.Second

// HasApp reports whether ward has an app.
func (a Apps) HasApp(ctx context.Context, app string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	all, err := ward.AppProfiles(ctx, a.Client, a.URL, app)
	_, ok := all[app]
	return ok, err
}

// CheckKey reports whether key is one of the secret keys of app.
func (a Apps) CheckKey(ctx context.Context, app, key string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	err := leavers.Checker{Ward: a.URL, App: app, Key: key, Client: a.Client}.Confirm(ctx)
	if errors.Is(err, leavers.ErrKey) {
		return false, nil
	}
	return err == nil, err
}
