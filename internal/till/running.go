package till

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"time"

	"github.com/luminyra/cask"
	"github.com/luminyra/cask/postgres"
	"github.com/luminyra/till/internal/adapter/persistence"
)

// presence says in the database that a till serves, for as long as it does, so
// that nobody empties the tables under it. It holds a lock on a connection of
// its own, which PostgreSQL gives up when the process is gone, however it went.
type presence struct {
	db     *cask.DB
	conn   *sql.Conn
	logger *slog.Logger
	// lost is called once the lock is held again after its connection broke: the
	// tables may have been emptied meanwhile.
	lost func()
}

// presenceCheck is how often the connection of a presence is looked at.
const presenceCheck = 5 * time.Second

func newPresence(cfg cask.PoolConfig, logger *slog.Logger, lost func()) (*presence, error) {
	cfg.MaxOpenConns, cfg.MaxIdleConns = 1, 1
	db, err := cask.Open(postgres.Driver, cfg, cask.Config{Dialect: cask.Postgres})
	if err != nil {
		return nil, fmt.Errorf("database: %w", err)
	}
	return &presence{db: db, logger: logger, lost: lost}, nil
}

// Start waits while the tables are being emptied.
func (p *presence) Start(ctx context.Context) error {
	conn, err := p.db.Pool().Conn(ctx)
	if err != nil {
		return err
	}
	if err := persistence.Present(ctx, conn); err != nil {
		_ = conn.Close()
		return err
	}
	p.conn = conn
	return nil
}

// Run takes the lock again when its connection breaks, as when PostgreSQL
// restarts, until ctx ends.
func (p *presence) Run(ctx context.Context) error {
	ticker := time.NewTicker(presenceCheck)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
		if p.conn != nil && p.conn.PingContext(ctx) == nil || ctx.Err() != nil {
			continue
		}
		if p.conn != nil {
			_ = p.conn.Close()
			p.conn = nil
		}
		if err := p.Start(ctx); err != nil {
			p.logger.WarnContext(ctx, "till cannot say in the database that it serves; trying again", slog.Any("error", err))
			continue
		}
		p.lost()
	}
}

func (p *presence) Close(context.Context) error {
	if p.conn != nil {
		_ = p.conn.Close()
	}
	return p.db.Close()
}
