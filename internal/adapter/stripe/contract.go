package stripe

import contract "github.com/luminyra/till/internal/application/payments/stripe"

type Error = contract.Error

func IsNotFound(err error) bool { return contract.IsNotFound(err) }

type Params = contract.Params

func NewParams() Params { return contract.NewParams() }

type PaymentIntent = contract.PaymentIntent

const RequiresPaymentMethod = contract.RequiresPaymentMethod
const RequiresConfirmation = contract.RequiresConfirmation
const RequiresAction = contract.RequiresAction
const Processing = contract.Processing
const RequiresCapture = contract.RequiresCapture
const Succeeded = contract.Succeeded
const Canceled = contract.Canceled

type Charge = contract.Charge
type BalanceTransaction = contract.BalanceTransaction
type CheckoutSession = contract.CheckoutSession
type Refund = contract.Refund
type Dispute = contract.Dispute
type Price = contract.Price
type Customer = contract.Customer

const SubIncomplete = contract.SubIncomplete
const SubIncompleteExpired = contract.SubIncompleteExpired
const SubTrialing = contract.SubTrialing
const SubActive = contract.SubActive
const SubPastDue = contract.SubPastDue
const SubUnpaid = contract.SubUnpaid
const SubCanceled = contract.SubCanceled
const SubPaused = contract.SubPaused

type Subscription = contract.Subscription

const InvoiceDraft = contract.InvoiceDraft
const InvoiceOpen = contract.InvoiceOpen
const InvoicePaid = contract.InvoicePaid
const InvoiceVoid = contract.InvoiceVoid
const InvoiceUncollectible = contract.InvoiceUncollectible

type Invoice = contract.Invoice
type Account = contract.Account
type Event = contract.Event
type EventObject = contract.EventObject

var _ contract.Gateway = (*Client)(nil)
