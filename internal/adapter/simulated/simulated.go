// Package simulated stands in for Alipay and WeChat Pay inside till, for trying
// payments out without a merchant's account: no money moves. It keeps the trades
// in till's own database, and the customer pays them on a page that till serves,
// Cashier, where they may refuse too. Everything after that, the ledger, credit,
// subscriptions, refunds and events, is what a payment does anywhere.
//
// A till never has it beside an account where money moves.
package simulated

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/luminyra/till/internal/adapter/provider"
	"github.com/luminyra/till/internal/domain"
)

// Account is the ID of the account that a simulated provider is set up with.
const Account = "simulated"

// Path is where the cashier is served, followed by the token of a trade.
const Path = "/simulated/"

// The states of a trade.
const (
	Unpaid = "unpaid"
	Paid   = "paid"
	Closed = "closed"
)

// Trade is a trade that nobody pays for.
type Trade struct {
	// OrderID is the payment's ID, and Token what opens the cashier, which only
	// the customer is given.
	OrderID, Token string
	Provider       domain.Provider
	Amount         int64
	Currency       string
	Description    string
	// ReturnURL and CancelURL are where the customer goes once they paid, and
	// when they refused.
	ReturnURL, CancelURL string
	State                string
	ExpiresAt            time.Time
	CreatedAt            time.Time
}

// At returns the trade as it is at now: one that expired is closed.
func (t Trade) At(now time.Time) Trade {
	if t.State == Unpaid && !t.ExpiresAt.IsZero() && !now.Before(t.ExpiresAt) {
		t.State = Closed
	}
	return t
}

// Store keeps the trades. Trade and TradeByToken fail with domain.ErrNotFound.
type Store interface {
	// PlaceTrade keeps a trade unless the order has one, and returns the one it
	// has then.
	PlaceTrade(ctx context.Context, t Trade) (Trade, error)
	Trade(ctx context.Context, order string) (Trade, error)
	TradeByToken(ctx context.Context, token string) (Trade, error)
	// EndTrade pays or closes a trade that is not paid, closed or expired, and
	// leaves another as it is.
	EndTrade(ctx context.Context, order, state string, now time.Time) error
	// RefundTrade keeps a refund, once per ID, if that much of the paid trade is
	// left.
	RefundTrade(ctx context.Context, order, id string, amount int64, now time.Time) error
	// TradeRefund returns what a refund gave back, 0 for one that is not there.
	TradeRefund(ctx context.Context, order, id string) (int64, error)
}

// Flows are those that can be simulated: the others are paid in the provider's
// own app, which knows nothing of these trades.
func Flows(p domain.Provider) []domain.Flow {
	switch p {
	case domain.Alipay:
		return []domain.Flow{domain.AlipayPage, domain.AlipayWap}
	case domain.WeChatPay:
		return []domain.Flow{domain.WeChatNative, domain.WeChatH5}
	}
	return nil
}

// Channel is a simulated provider.
type Channel struct {
	Of    domain.Provider
	Store Store
	// URL is till's public address, which the cashier is under.
	URL string
	// ReturnURL is where the customer goes once paid, unless the payment names
	// its own.
	ReturnURL string
	Now       func() time.Time
}

var _ provider.Channel = (*Channel)(nil)

// Provider names the provider that is simulated.
func (c *Channel) Provider() domain.Provider { return c.Of }

// Supports reports whether the flow can be simulated.
func (c *Channel) Supports(f domain.Flow) bool {
	return slices.Contains(Flows(c.Of), f)
}

func (c *Channel) refuse(code, message string) error {
	return &provider.Error{Provider: c.Of, Code: code, Message: message}
}

// Create makes the trade of an order, and returns its cashier: for a QR code too,
// which any phone's camera opens, so that it can be paid without a phone.
func (c *Channel) Create(ctx context.Context, o provider.Order) (domain.Checkout, error) {
	if !c.Supports(o.Flow) {
		return domain.Checkout{}, domain.Fail(domain.ErrUnsupported, "This way to pay cannot be simulated.", "simulated %s", o.Flow)
	}
	back := o.ReturnURL
	if back == "" {
		back = c.ReturnURL
	}
	now := c.Now()
	t, err := c.Store.PlaceTrade(ctx, Trade{OrderID: o.ID, Token: strings.ToLower(rand.Text()), Provider: c.Of, Amount: o.Amount, Currency: o.Currency,
		Description: o.Description, ReturnURL: back, CancelURL: o.CancelURL, State: Unpaid, ExpiresAt: o.ExpiresAt, CreatedAt: now})
	if err != nil {
		return domain.Checkout{}, err
	}
	switch t = t.At(now); {
	case t.Provider != c.Of || t.Amount != o.Amount || t.Currency != o.Currency:
		return domain.Checkout{}, c.refuse("ORDER_DIFFERS", "The order was made with something else.")
	case t.State == Paid:
		return domain.Checkout{}, c.refuse("ORDER_PAID", "The order was paid.")
	case t.State == Closed:
		return domain.Checkout{}, c.refuse("ORDER_CLOSED", "The order was closed.")
	}
	out := domain.Checkout{RedirectURL: strings.TrimSuffix(c.URL, "/") + Path + t.Token}
	if o.Flow == domain.WeChatNative {
		out.CodeURL = out.RedirectURL
	}
	return out, nil
}

// Query reads the trade of an order.
func (c *Channel) Query(ctx context.Context, order string) (provider.Trade, error) {
	t, err := c.Store.Trade(ctx, order)
	if errors.Is(err, domain.ErrNotFound) || err == nil && t.Provider != c.Of {
		return provider.Trade{OrderID: order, Status: provider.TradeNotFound}, nil
	}
	if err != nil {
		return provider.Trade{}, err
	}
	t = t.At(c.Now())
	status := map[string]provider.TradeStatus{Unpaid: provider.TradeUnpaid, Paid: provider.TradePaid, Closed: provider.TradeClosed}[t.State]
	return provider.Trade{OrderID: order, ID: "simulated_" + order, Status: status, Amount: t.Amount, Currency: t.Currency, State: t.State}, nil
}

// Close closes a trade that was not paid.
func (c *Channel) Close(ctx context.Context, order string) error {
	return c.Store.EndTrade(ctx, order, Closed, c.Now())
}

// Refund gives a trade's money back at once, which nobody paid.
func (c *Channel) Refund(ctx context.Context, r provider.RefundOrder) (provider.Refund, error) {
	if err := c.Store.RefundTrade(ctx, r.OrderID, r.ID, r.Amount, c.Now()); err != nil {
		return provider.Refund{}, err
	}
	out, err := c.QueryRefund(ctx, r)
	if err == nil && out.Status != provider.RefundSucceeded {
		err = c.refuse("NOT_ENOUGH", "The order was not paid, or less than that is left of it.")
	}
	return out, err
}

// QueryRefund reads a refund.
func (c *Channel) QueryRefund(ctx context.Context, r provider.RefundOrder) (provider.Refund, error) {
	amount, err := c.Store.TradeRefund(ctx, r.OrderID, r.ID)
	if err != nil || amount == 0 {
		return provider.Refund{ID: r.ID, OrderID: r.OrderID, Status: provider.RefundNotFound}, err
	}
	return provider.Refund{ID: r.ID, OrderID: r.OrderID, ProviderID: "simulated_" + r.ID, Status: provider.RefundSucceeded, Amount: amount}, nil
}

// Bill fails: there is none of money that never moved.
func (c *Channel) Bill(context.Context, time.Time) (provider.Bill, error) {
	return provider.Bill{}, fmt.Errorf("simulated %s has no bills", c.Of)
}

// ParseNotification refuses what is posted to till in the provider's name: the
// cashier tells till by itself.
func (c *Channel) ParseNotification(http.Header, []byte) (provider.Notification, error) {
	return provider.Notification{}, fmt.Errorf("%w: %s is simulated", provider.ErrInvalidNotification, c.Of)
}

// Acknowledge answers what ParseNotification refused.
func (c *Channel) Acknowledge(w http.ResponseWriter, _ error) {
	http.Error(w, "the provider is simulated", http.StatusUnauthorized)
}
