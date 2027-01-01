-- What operators set for the till as a whole, in one row, or none before they
-- did. A NULL follows the configuration file. currencies are those that new
-- payments may be made in, comma-separated, and empty for any; known are all that
-- were ever among them, by which the console goes on finding payments.
-- reconcile_at is a time of day in UTC. revision counts the changes.
CREATE TABLE payment_rules (
	id             BOOLEAN PRIMARY KEY DEFAULT true CHECK (id),
	currencies     TEXT CHECK (currencies ~ '^([A-Z]{3}(,[A-Z]{3})*)?$'),
	known          TEXT NOT NULL DEFAULT '' CHECK (known ~ '^([A-Z]{3}(,[A-Z]{3})*)?$'),
	reconcile_at   TEXT CHECK (reconcile_at ~ '^([01][0-9]|2[0-3]):[0-5][0-9]$'),
	reconcile_days INTEGER CHECK (reconcile_days BETWEEN 1 AND 31),
	revision       BIGINT NOT NULL,
	updated_at     TIMESTAMPTZ NOT NULL,
	updated_by     TEXT NOT NULL DEFAULT ''
);

-- The last date, in UTC, whose daily reconciliation a replica has taken on, in
-- one row. Each date has one, whatever becomes of its time of day meanwhile.
CREATE TABLE reconcile_schedule (
	id    BOOLEAN PRIMARY KEY DEFAULT true CHECK (id),
	taken DATE NOT NULL
);
