package appstore

import (
	"errors"

	"github.com/luminyra/till/internal/application/payments/provider"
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

// codeTransactionNotFound is TransactionIdNotFoundError:
// https://developer.apple.com/documentation/appstoreserverapi/error-codes.
const codeTransactionNotFound = "4040010"

// IsNotFound reports whether err is Apple's answer that it has no such
// transaction.
func IsNotFound(err error) bool {
	e, ok := errors.AsType[*provider.Error](err)
	return ok && e.Code == codeTransactionNotFound
}
