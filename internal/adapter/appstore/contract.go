package appstore

import contract "github.com/luminyra/till/internal/application/payments/appstore"

type Environment = contract.Environment

const Production = contract.Production
const Sandbox = contract.Sandbox

func IsNotFound(err error) bool { return contract.IsNotFound(err) }

const Consumable = contract.Consumable
const AutoRenewable = contract.AutoRenewable
const Purchased = contract.Purchased
const FreeTrial = contract.FreeTrial

type Transaction = contract.Transaction
type EnvironmentError = contract.EnvironmentError
type Status = contract.Status

const Active = contract.Active
const Expired = contract.Expired
const BillingRetry = contract.BillingRetry
const GracePeriod = contract.GracePeriod
const Revoked = contract.Revoked

type Subscription = contract.Subscription
type Notification = contract.Notification

func Minor(milliunits int64, currency string) (int64, error) {
	return contract.Minor(milliunits, currency)
}

var ErrUntrusted = contract.ErrUntrusted

var _ contract.Gateway = (*Client)(nil)
