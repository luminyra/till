package appstore

import (
	"errors"
)

// ErrUntrusted is signed data that Apple did not sign, or that is not for
// this app or environment.
var ErrUntrusted = errors.New("appstore: signed data is not to be trusted")
