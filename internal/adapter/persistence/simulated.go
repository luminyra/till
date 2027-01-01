package persistence

import (
	"context"
	"errors"
	"time"

	"github.com/luminyra/cask"
	"github.com/luminyra/errs"
	"github.com/luminyra/till/internal/adapter/simulated"
	"github.com/luminyra/till/internal/domain"
)

// Simulated keeps the trades of simulated providers.
type Simulated struct{ db *cask.DB }

var _ simulated.Store = Simulated{}

// Simulated returns the store of simulated trades.
func (s *Store) Simulated() Simulated { return Simulated{s.db} }

type simulatedRow struct {
	OrderID     string     `db:"order_id"`
	Token       string     `db:"token"`
	Provider    string     `db:"provider"`
	Amount      int64      `db:"amount"`
	Currency    string     `db:"currency"`
	Description string     `db:"description"`
	ReturnURL   string     `db:"return_url"`
	CancelURL   string     `db:"cancel_url"`
	State       string     `db:"state"`
	ExpiresAt   *time.Time `db:"expires_at"`
	CreatedAt   time.Time  `db:"created_at"`
}

func (s Simulated) one(ctx context.Context, where, value string) (simulated.Trade, error) {
	r, err := s.db.Get[simulatedRow](ctx, `SELECT * FROM simulated_trades WHERE `+where+` = @value`, cask.Args{"value": value})
	if errors.Is(err, cask.ErrNotFound) {
		return simulated.Trade{}, domain.Fail(domain.ErrNotFound, "", "no such simulated trade")
	}
	if err != nil {
		return simulated.Trade{}, errs.Wrap(err, "till: read simulated trade")
	}
	return simulated.Trade{OrderID: r.OrderID, Token: r.Token, Provider: domain.Provider(r.Provider), Amount: r.Amount, Currency: r.Currency,
		Description: r.Description, ReturnURL: r.ReturnURL, CancelURL: r.CancelURL, State: r.State, ExpiresAt: deref(r.ExpiresAt), CreatedAt: r.CreatedAt}, nil
}

// PlaceTrade implements simulated.Store.
func (s Simulated) PlaceTrade(ctx context.Context, t simulated.Trade) (simulated.Trade, error) {
	_, err := s.db.Exec(ctx, `INSERT INTO simulated_trades (order_id, token, provider, amount, currency, description, return_url, cancel_url,
			state, expires_at, created_at)
		VALUES (@order, @token, @provider, @amount, @currency, @description, @return, @cancel, @state, @expires, @created)
		ON CONFLICT (order_id) DO NOTHING`,
		cask.Args{"order": t.OrderID, "token": t.Token, "provider": string(t.Provider), "amount": t.Amount, "currency": t.Currency,
			"description": t.Description, "return": t.ReturnURL, "cancel": t.CancelURL, "state": t.State, "expires": ptr(t.ExpiresAt), "created": t.CreatedAt})
	if err != nil {
		return simulated.Trade{}, errs.Wrap(err, "till: write simulated trade")
	}
	return s.Trade(ctx, t.OrderID)
}

// Trade implements simulated.Store.
func (s Simulated) Trade(ctx context.Context, order string) (simulated.Trade, error) {
	return s.one(ctx, "order_id", order)
}

// TradeByToken implements simulated.Store.
func (s Simulated) TradeByToken(ctx context.Context, token string) (simulated.Trade, error) {
	return s.one(ctx, "token", token)
}

// EndTrade implements simulated.Store.
func (s Simulated) EndTrade(ctx context.Context, order, state string, now time.Time) error {
	_, err := s.db.Exec(ctx, `UPDATE simulated_trades SET state = @state
		WHERE order_id = @order AND state = 'unpaid' AND (expires_at IS NULL OR expires_at > @now)`,
		cask.Args{"order": order, "state": state, "now": now})
	return errs.Wrap(err, "till: end simulated trade")
}

// RefundTrade implements simulated.Store.
func (s Simulated) RefundTrade(ctx context.Context, order, id string, amount int64, now time.Time) error {
	_, err := s.db.Exec(ctx, `INSERT INTO simulated_refunds (order_id, id, amount, created_at)
		SELECT t.order_id, @id::text, @amount::bigint, @now::timestamptz FROM simulated_trades t WHERE t.order_id = @order AND t.state = 'paid'
			AND t.amount >= @amount::bigint + (SELECT COALESCE(sum(r.amount), 0) FROM simulated_refunds r WHERE r.order_id = t.order_id)
		ON CONFLICT DO NOTHING`, cask.Args{"order": order, "id": id, "amount": amount, "now": now})
	return errs.Wrap(err, "till: write simulated refund")
}

// TradeRefund implements simulated.Store.
func (s Simulated) TradeRefund(ctx context.Context, order, id string) (int64, error) {
	n, err := s.db.Get[int64](ctx, `SELECT COALESCE(sum(amount), 0)::bigint FROM simulated_refunds WHERE order_id = @order AND id = @id`,
		cask.Args{"order": order, "id": id})
	return n, errs.Wrap(err, "till: read simulated refund")
}
