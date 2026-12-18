package store

import (
	"context"
	"time"

	"github.com/luminyra/cask"
	"github.com/luminyra/errs"
	"github.com/luminyra/till/internal/domain"
)

type lotRow struct {
	ID        string     `db:"id"`
	Account   string     `db:"account"`
	Kind      string     `db:"kind"`
	Amount    int64      `db:"amount"`
	Remaining int64      `db:"remaining"`
	Expired   int64      `db:"expired"`
	ExpiresAt *time.Time `db:"expires_at"`
	CreatedAt time.Time  `db:"created_at"`
}

const lotColumns = `id, account, kind, amount, remaining, expired, expires_at, created_at`

func (r lotRow) lot() domain.Lot {
	return domain.Lot{ID: r.ID, Account: r.Account, Kind: domain.LotKind(r.Kind), Amount: r.Amount, Remaining: r.Remaining,
		Expired: r.Expired, ExpiresAt: deref(r.ExpiresAt), CreatedAt: r.CreatedAt.UTC()}
}

// LockCredit serializes the changes of a credit account's lots until the
// transaction of ctx ends. Every change of lots takes it before it touches
// the ledger, so that lots and ledger are locked in the same order.
func (s *Store) LockCredit(ctx context.Context, account string) error {
	_, err := s.db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended(@account, 7411))`, cask.Args{"account": account})
	return errs.Wrap(err, "till: lock credit")
}

// InsertLot records a lot; one recorded under its ID is kept as it is.
func (s *Store) InsertLot(ctx context.Context, l domain.Lot) error {
	_, err := s.db.Exec(ctx, `INSERT INTO credit_lots (`+lotColumns+`) VALUES (@id, @account, @kind, @amount, @amount, 0,
		@expires_at, @created_at) ON CONFLICT (id) DO NOTHING`, cask.Args{"id": l.ID, "account": l.Account,
		"kind": string(l.Kind), "amount": l.Amount, "expires_at": ptr(l.ExpiresAt), "created_at": l.CreatedAt})
	return errs.Wrap(err, "till: record lot")
}

// Lots returns the lots of an account with credit left, locked when lock
// is set.
func (s *Store) Lots(ctx context.Context, account string, lock bool) ([]domain.Lot, error) {
	query := `SELECT ` + lotColumns + ` FROM credit_lots WHERE account = @account AND remaining > 0 ORDER BY id`
	if lock {
		query += ` FOR UPDATE`
	}
	rows, err := s.db.List[lotRow](ctx, query, cask.Args{"account": account})
	if err != nil {
		return nil, errs.Wrap(err, "till: read lots")
	}
	out := make([]domain.Lot, len(rows))
	for i, r := range rows {
		out[i] = r.lot()
	}
	return out, nil
}

// UpdateLot writes what is left of a lot and what of it expired.
func (s *Store) UpdateLot(ctx context.Context, l domain.Lot) error {
	_, err := s.db.Exec(ctx, `UPDATE credit_lots SET remaining = @remaining, expired = @expired WHERE id = @id`,
		cask.Args{"id": l.ID, "remaining": l.Remaining, "expired": l.Expired})
	return errs.Wrap(err, "till: update lot")
}

// GiveBack returns amount to a lot.
func (s *Store) GiveBack(ctx context.Context, lot string, amount int64) error {
	_, err := s.db.Exec(ctx, `UPDATE credit_lots SET remaining = remaining + @amount WHERE id = @id`,
		cask.Args{"id": lot, "amount": amount})
	return errs.Wrap(err, "till: give back to lot")
}

// InsertHolds records what a hold took from each lot, in order.
func (s *Store) InsertHolds(ctx context.Context, transfer, account string, takes []domain.Take) error {
	for i, t := range takes {
		if _, err := s.db.Exec(ctx, `INSERT INTO credit_holds (transfer, lot, account, amount, position)
			VALUES (@transfer, @lot, @account, @amount, @position)`, cask.Args{"transfer": transfer, "lot": t.Lot,
			"account": account, "amount": t.Amount, "position": i}); err != nil {
			return errs.Wrap(err, "till: record hold of lot")
		}
	}
	return nil
}

// ClosedHold is a hold of credit that is no longer pending, with what it
// took from each lot.
type ClosedHold struct {
	Transfer string
	// Captured is what was captured of it.
	Captured int64
	Takes    []domain.Take
}

type closedHoldRow struct {
	Transfer string `db:"transfer"`
	Lot      string `db:"lot"`
	Amount   int64  `db:"amount"`
	State    string `db:"state"`
	Captured int64  `db:"captured_amount"`
}

// ClosedHolds returns the holds of an account's credit that the ledger
// closed, by capture, release or expiry, and whose lots were not settled.
// transfers is the ledger's table of transfers.
func (s *Store) ClosedHolds(ctx context.Context, transfers, account string) ([]ClosedHold, error) {
	rows, err := s.db.List[closedHoldRow](ctx, `SELECT h.transfer, h.lot, h.amount, t.state, t.captured_amount
		FROM credit_holds h JOIN `+transfers+` t ON t.id = h.transfer
		WHERE h.account = @account AND t.state <> 'pending' ORDER BY h.transfer, h.position`, cask.Args{"account": account})
	if err != nil {
		return nil, errs.Wrap(err, "till: read closed holds")
	}
	var out []ClosedHold
	for _, r := range rows {
		if len(out) == 0 || out[len(out)-1].Transfer != r.Transfer {
			out = append(out, ClosedHold{Transfer: r.Transfer})
			if r.State == "captured" {
				out[len(out)-1].Captured = r.Captured
			}
		}
		h := &out[len(out)-1]
		h.Takes = append(h.Takes, domain.Take{Lot: r.Lot, Amount: r.Amount})
	}
	return out, nil
}

// DeleteHolds forgets the lots of a hold once they are settled.
func (s *Store) DeleteHolds(ctx context.Context, transfer string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM credit_holds WHERE transfer = @transfer`, cask.Args{"transfer": transfer})
	return errs.Wrap(err, "till: delete holds of lots")
}

// LotsDue returns the accounts with lots whose credit expired by now.
func (s *Store) LotsDue(ctx context.Context, now time.Time, limit int) ([]string, error) {
	accounts, err := s.db.List[string](ctx, `SELECT DISTINCT account FROM credit_lots WHERE remaining > 0
		AND expires_at IS NOT NULL AND expires_at <= @now LIMIT @limit`, cask.Args{"now": now, "limit": limit})
	return accounts, errs.Wrap(err, "till: read lots due")
}

type noteRow struct {
	ID   string `db:"id"`
	Note string `db:"note"`
}

// TransferNotes returns the descriptions of ledger transfers, or of the
// holds they captured, or the reasons of grants, by transfer ID.
func (s *Store) TransferNotes(ctx context.Context, transfers string, ids []string) (map[string]string, error) {
	out := map[string]string{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.db.List[noteRow](ctx, `SELECT t.id, COALESCE(t.metadata->>'description', t.metadata->>'reason',
		h.metadata->>'description', '') AS note FROM `+transfers+` t LEFT JOIN `+transfers+` h ON h.id = NULLIF(t.hold_id, '')
		WHERE t.id IN (@ids)`, cask.Args{"ids": ids})
	if err != nil {
		return nil, errs.Wrap(err, "till: read notes of transfers")
	}
	for _, r := range rows {
		if r.Note != "" {
			out[r.ID] = r.Note
		}
	}
	return out, nil
}
