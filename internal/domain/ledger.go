package domain

import (
	"time"

	"github.com/luminyra/book"
)

// The accounts of till's ledger, one of each per currency, and one of
// prepaid credit per customer and currency. Amounts are in the currency's
// smallest unit.
//
//	stripe:USD           money in the Stripe balance (asset)
//	alipay:CNY           money in the Alipay account (asset)
//	wechatpay:CNY        money in the WeChat Pay merchant account (asset)
//	appstore:USD         what customers paid Apple, before its commission and taxes (asset)
//	bank:USD             money paid out to the bank (asset)
//	fees:USD             the providers' fees, less what they give back (expense)
//	sales:USD            orders paid (income)
//	refunds:USD          orders refunded (contra-income)
//	usage:USD            credit spent (income)
//	promotions:USD       credit granted (expense)
//	opening:USD          credit bought outside till, granted as purchased (expense)
//	packs:PTS            credit sold in packs, in the packs' credit currency (expense)
//	expired:USD          credit that expired (income)
//	adjustments:USD      other balance movements, such as disputes (expense)
//	credit:APP:CUST:USD  a customer's prepaid credit (liability)

// Accounts returns the merchant accounts of a currency.
func Accounts(currency string) []book.Account {
	debit := func(id string) book.Account {
		return book.Account{ID: id + ":" + currency, Currency: currency, Normal: book.Debit}
	}
	credit := func(id string) book.Account {
		return book.Account{ID: id + ":" + currency, Currency: currency, Normal: book.Credit}
	}
	return []book.Account{debit("stripe"), debit("bank"), debit("fees"), credit("sales"), debit("refunds"),
		credit("usage"), debit("promotions"), debit("adjustments"), debit("alipay"), debit("wechatpay"),
		debit("opening"), debit("packs"), credit("expired"), debit("appstore")}
}

// BalanceAccount returns the ID of the asset account that holds the money
// a provider took in currency: stripe:USD, alipay:CNY or wechatpay:CNY.
func BalanceAccount(p Provider, currency string) string {
	if p == "" {
		p = Stripe
	}
	return Account(string(p), currency)
}

// Account returns the ID of the merchant account kind in currency.
func Account(kind, currency string) string { return kind + ":" + currency }

// CreditAccount returns a customer's prepaid credit account.
func CreditAccount(app, customer, currency string) book.Account {
	return book.Account{ID: "credit:" + app + ":" + customer + ":" + currency, Currency: currency, Normal: book.Credit, NoOverdraft: true}
}

// The codes of ledger transfers, which name the kinds of the entries of a
// customer's credit.
const (
	CodeTopUp    = "top_up"
	CodeRefund   = "refund"
	CodeGrant    = "grant"
	CodeSpend    = "spend"
	CodeSale     = "sale"
	CodeFee      = "fee"
	CodePayout   = "payout"
	CodeAdjust   = "adjustment"
	CodeWriteOff = "write_off"
	CodeExpiry   = "expiry"
)

// SpendStatus is where a spend of credit stands.
type SpendStatus string

const (
	SpendPosted   SpendStatus = "posted"
	SpendHeld     SpendStatus = "held"
	SpendCaptured SpendStatus = "captured"
	SpendReleased SpendStatus = "released"
	SpendExpired  SpendStatus = "expired"
)

// Spend takes a customer's credit.
type Spend struct {
	ID, App, Customer string
	Currency          string
	Amount            int64
	CapturedAmount    int64
	Status            SpendStatus
	Description       string
	ExpiresAt         time.Time
	CreatedAt         time.Time
}

// SpendTransfer returns the ledger ID of a spend.
func SpendTransfer(app, id string) string { return "spend:" + app + ":" + id }

// SpendOf reads a spend from its ledger transfer.
func SpendOf(app, id string, t book.Transfer) Spend {
	s := Spend{ID: id, App: app, Customer: t.Metadata["customer"], Currency: t.Currency, Amount: t.Amount,
		CapturedAmount: t.CapturedAmount, Description: t.Metadata["description"], ExpiresAt: t.ExpiresAt, CreatedAt: t.CreatedAt}
	switch t.State {
	case book.Pending:
		s.Status = SpendHeld
	case book.Captured:
		s.Status = SpendCaptured
	case book.Released:
		s.Status = SpendReleased
	case book.Expired:
		s.Status = SpendExpired
	default:
		s.Status = SpendPosted
	}
	return s
}
