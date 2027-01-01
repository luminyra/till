-- The trades of simulated providers, which nobody pays for, and their refunds.
-- token opens the page where the customer pays.
CREATE TABLE simulated_trades (
	order_id    TEXT PRIMARY KEY,
	token       TEXT NOT NULL UNIQUE,
	provider    TEXT NOT NULL,
	amount      BIGINT NOT NULL CHECK (amount > 0),
	currency    TEXT NOT NULL,
	description TEXT NOT NULL,
	return_url  TEXT NOT NULL,
	cancel_url  TEXT NOT NULL,
	state       TEXT NOT NULL CHECK (state IN ('unpaid', 'paid', 'closed')),
	expires_at  TIMESTAMPTZ NULL,
	created_at  TIMESTAMPTZ NOT NULL
);
CREATE TABLE simulated_refunds (
	order_id   TEXT NOT NULL,
	id         TEXT NOT NULL,
	amount     BIGINT NOT NULL CHECK (amount > 0),
	created_at TIMESTAMPTZ NOT NULL,
	PRIMARY KEY (order_id, id)
);
