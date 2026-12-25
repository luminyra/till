-- till's schema. Until 1.0 this file is edited in place: recreate the
-- database to take a new version.

-- The ward apps that till serves. What ward calls an app is asked of ward, not
-- kept here. settings is a JSON object: the providers the app takes payments
-- with, what its users may top up, its app in the App Store, and the address and
-- event types of its webhook. secrets are its sk_ key at ward and what signs its
-- webhooks, sealed with the key of till's [secrets] and bound to the app; hints
-- says of each what may be shown of it. revision counts the changes.
CREATE TABLE IF NOT EXISTS apps (
	app_id     TEXT PRIMARY KEY,
	enabled    BOOLEAN NOT NULL DEFAULT true,
	settings   JSONB NOT NULL DEFAULT '{}',
	secrets    TEXT NOT NULL DEFAULT '',
	hints      JSONB NOT NULL DEFAULT '{}',
	revision   BIGINT NOT NULL DEFAULT 1,
	created_at TIMESTAMPTZ NOT NULL,
	updated_at TIMESTAMPTZ NOT NULL
);

-- The till_sk_ keys of the apps' backends, of which only the SHA-256 is kept,
-- in hex, and the end, to tell them apart.
CREATE TABLE IF NOT EXISTS app_keys (
	id         TEXT PRIMARY KEY,
	app_id     TEXT NOT NULL REFERENCES apps (app_id) ON DELETE CASCADE,
	name       TEXT NOT NULL,
	digest     TEXT NOT NULL UNIQUE,
	hint       TEXT NOT NULL,
	created_at TIMESTAMPTZ NOT NULL,
	created_by TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS app_keys_app ON app_keys (app_id, created_at, id);

-- The payment providers that are set up: live is the version in use, latest the
-- last one saved, and revision counts the changes of the row. One that is not
-- enabled takes nothing new.
CREATE TABLE IF NOT EXISTS channels (
	provider   TEXT PRIMARY KEY,
	enabled    BOOLEAN NOT NULL,
	live       INTEGER NOT NULL,
	latest     INTEGER NOT NULL,
	revision   BIGINT NOT NULL DEFAULT 1,
	created_at TIMESTAMPTZ NOT NULL,
	updated_at TIMESTAMPTZ NOT NULL
);

-- The settings of a provider, a version for each time they were saved, of which
-- the last ten are kept. settings is a JSON object of the names and values that
-- are no secret. secrets is one of those that are, sealed and bound to the
-- provider and the version.
CREATE TABLE IF NOT EXISTS channel_versions (
	provider   TEXT NOT NULL REFERENCES channels (provider) ON DELETE CASCADE,
	version    INTEGER NOT NULL,
	settings   JSONB NOT NULL DEFAULT '{}',
	secrets    TEXT NOT NULL DEFAULT '',
	hints      JSONB NOT NULL DEFAULT '{}',
	created_at TIMESTAMPTZ NOT NULL,
	created_by TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (provider, version)
);

-- The merchant's account that each provider is set up with. Once used, when
-- something was recorded that only this account can refund, cancel or reconcile,
-- it stays. Either all accounts are live or none is.
CREATE TABLE IF NOT EXISTS provider_accounts (
	provider  TEXT PRIMARY KEY,
	account   TEXT NOT NULL,
	live      BOOLEAN NOT NULL,
	simulated BOOLEAN NOT NULL,
	name      TEXT NOT NULL DEFAULT '',
	used      BOOLEAN NOT NULL DEFAULT false,
	bound_at  TIMESTAMPTZ NOT NULL,
	-- Since when the provider has refused the key of refused_version, and when
	-- it last did.
	refused_since   TIMESTAMPTZ NULL,
	refused_at      TIMESTAMPTZ NULL,
	refused_version INTEGER NOT NULL DEFAULT 0
);

-- The plans of the apps. A plan that is not on sale takes no new subscription.
CREATE TABLE IF NOT EXISTS plans (
	app_id          TEXT NOT NULL REFERENCES apps (app_id) ON DELETE CASCADE,
	id              TEXT NOT NULL,
	name            TEXT NOT NULL DEFAULT '',
	trial_days      INTEGER NOT NULL DEFAULT 0,
	user_selectable BOOLEAN NOT NULL DEFAULT false,
	on_sale         BOOLEAN NOT NULL DEFAULT true,
	revision        BIGINT NOT NULL DEFAULT 1,
	created_at      TIMESTAMPTZ NOT NULL,
	updated_at      TIMESTAMPTZ NOT NULL,
	PRIMARY KEY (app_id, id)
);

-- What each plan has been sold as, the last version now: its price at Stripe,
-- with what it said when it was taken, and its products in the App Store. A row
-- never changes, so that subscriptions of an earlier price are known.
CREATE TABLE IF NOT EXISTS plan_prices (
	app_id             TEXT NOT NULL,
	plan_id            TEXT NOT NULL,
	version            INTEGER NOT NULL,
	stripe_price       TEXT NOT NULL DEFAULT '',
	amount             BIGINT NOT NULL DEFAULT 0,
	currency           TEXT NOT NULL DEFAULT '',
	bill_interval      TEXT NOT NULL DEFAULT '',
	interval_count     INTEGER NOT NULL DEFAULT 0,
	app_store_products JSONB NOT NULL DEFAULT '[]',
	created_at         TIMESTAMPTZ NOT NULL,
	created_by         TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (app_id, plan_id, version),
	FOREIGN KEY (app_id, plan_id) REFERENCES plans (app_id, id) ON DELETE CASCADE
);

-- The credit packs of the apps, as the plans.
CREATE TABLE IF NOT EXISTS packs (
	app_id          TEXT NOT NULL REFERENCES apps (app_id) ON DELETE CASCADE,
	id              TEXT NOT NULL,
	name            TEXT NOT NULL DEFAULT '',
	user_selectable BOOLEAN NOT NULL DEFAULT false,
	on_sale         BOOLEAN NOT NULL DEFAULT true,
	revision        BIGINT NOT NULL DEFAULT 1,
	created_at      TIMESTAMPTZ NOT NULL,
	updated_at      TIMESTAMPTZ NOT NULL,
	PRIMARY KEY (app_id, id)
);

-- What each pack has cost and credited, the last version now. A row never
-- changes: a purchase in the App Store that till hears of late gets what was
-- offered when it was made.
CREATE TABLE IF NOT EXISTS pack_prices (
	app_id             TEXT NOT NULL,
	pack_id            TEXT NOT NULL,
	version            INTEGER NOT NULL,
	amount             BIGINT NOT NULL CHECK (amount > 0),
	currency           TEXT NOT NULL,
	credit             BIGINT NOT NULL CHECK (credit > 0),
	credit_currency    TEXT NOT NULL,
	app_store_products JSONB NOT NULL DEFAULT '[]',
	created_at         TIMESTAMPTZ NOT NULL,
	created_by         TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (app_id, pack_id, version),
	FOREIGN KEY (app_id, pack_id) REFERENCES packs (app_id, id) ON DELETE CASCADE
);

-- One row, which every change of the tables above counts up, so that the
-- replicas see that there is one. Its lock lets one change at a time happen.
CREATE TABLE IF NOT EXISTS settings_revision (
	id       BOOLEAN PRIMARY KEY DEFAULT true CHECK (id),
	revision BIGINT NOT NULL
);
INSERT INTO settings_revision (revision) VALUES (1) ON CONFLICT DO NOTHING;

-- Payments, one per app and idempotency key. Card details never reach
-- till: customers pay Stripe, Alipay, WeChat Pay or Apple directly.
CREATE TABLE IF NOT EXISTS payments (
	id                      TEXT PRIMARY KEY,
	app                     TEXT NOT NULL,
	customer                TEXT NOT NULL,
	purpose                 TEXT NOT NULL,
	flow                    TEXT NOT NULL,
	-- Zero only for an App Store purchase that an offer made free.
	amount                  BIGINT NOT NULL CHECK (amount >= 0),
	currency                TEXT NOT NULL,
	status                  TEXT NOT NULL,
	description             TEXT NOT NULL DEFAULT '',
	reference               TEXT NOT NULL DEFAULT '',
	metadata                JSONB NOT NULL DEFAULT '{}',
	idempotency_key         TEXT NOT NULL,
	request_hash            TEXT NOT NULL,
	success_url             TEXT NOT NULL DEFAULT '',
	cancel_url              TEXT NOT NULL DEFAULT '',
	receipt_email           TEXT NOT NULL DEFAULT '',
	client_secret           TEXT NOT NULL DEFAULT '',
	checkout_url            TEXT NOT NULL DEFAULT '',
	stripe_payment_intent   TEXT NOT NULL DEFAULT '',
	stripe_checkout_session TEXT NOT NULL DEFAULT '',
	stripe_charge           TEXT NOT NULL DEFAULT '',
	amount_refunded         BIGINT NOT NULL DEFAULT 0,
	fee                     BIGINT NOT NULL DEFAULT 0,
	failure_code            TEXT NOT NULL DEFAULT '',
	failure_message         TEXT NOT NULL DEFAULT '',
	disputed                BOOLEAN NOT NULL DEFAULT false,
	created_at              TIMESTAMPTZ NOT NULL,
	updated_at              TIMESTAMPTZ NOT NULL,
	succeeded_at            TIMESTAMPTZ NULL,
	checked_at              TIMESTAMPTZ NULL,
	-- stripe, alipay, wechatpay or appstore. The trades of Alipay and WeChat Pay are
	-- asked for by the payment's ID, their out_trade_no.
	provider                TEXT NOT NULL DEFAULT 'stripe',
	provider_trade          TEXT NOT NULL DEFAULT '',
	redirect_url            TEXT NOT NULL DEFAULT '',
	code_url                TEXT NOT NULL DEFAULT '',
	jsapi                   JSONB NULL,
	client_ip               TEXT NOT NULL DEFAULT '',
	payer_openid            TEXT NOT NULL DEFAULT '',
	expires_at              TIMESTAMPTZ NULL,
	-- The credit pack a top-up buys, and the credit it credits in
	-- credit_currency.
	pack                    TEXT NOT NULL DEFAULT '',
	credit                  BIGINT NOT NULL DEFAULT 0,
	credit_currency         TEXT NOT NULL DEFAULT '',
	-- The payment's version: each write moves it up by one, and only from
	-- the version the writer read.
	version                 BIGINT NOT NULL DEFAULT 1,
	-- What an app hands to Alipay's SDK, and to WeChat's.
	order_string            TEXT NOT NULL DEFAULT '',
	wechat_app              JSONB NULL,
	-- When the App Store signed the state of the transaction, its
	-- provider_trade, that the payment has.
	app_store_signed_at     TIMESTAMPTZ NULL,
	UNIQUE (app, idempotency_key)
);
CREATE INDEX IF NOT EXISTS payments_customer ON payments (app, customer, created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS payments_app ON payments (app, created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS payments_intent ON payments (stripe_payment_intent) WHERE stripe_payment_intent <> '';
CREATE INDEX IF NOT EXISTS payments_session ON payments (stripe_checkout_session) WHERE stripe_checkout_session <> '';
CREATE INDEX IF NOT EXISTS payments_charge ON payments (stripe_charge) WHERE stripe_charge <> '';
CREATE INDEX IF NOT EXISTS payments_open ON payments (COALESCE(checked_at, created_at)) WHERE status NOT IN ('succeeded', 'canceled');
CREATE INDEX IF NOT EXISTS payments_succeeded ON payments (succeeded_at) WHERE succeeded_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS payments_provider ON payments (provider, created_at) WHERE provider <> 'stripe';
-- What the console lists and searches by, over every app.
CREATE INDEX IF NOT EXISTS payments_created ON payments (created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS payments_any_customer ON payments (customer, created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS payments_reference ON payments (reference) WHERE reference <> '';
-- Those that a second subscription charged, of which there are few if any. The
-- query of them has the same condition, or it would read the whole table.
CREATE INDEX IF NOT EXISTS payments_second ON payments (succeeded_at, id) WHERE metadata ? 'till_second_subscription';
CREATE INDEX IF NOT EXISTS payments_trade ON payments (provider_trade) WHERE provider_trade <> '';
-- A transaction of the App Store pays one payment, of whichever app.
CREATE UNIQUE INDEX IF NOT EXISTS payments_app_store ON payments (provider_trade) WHERE provider = 'appstore';

-- Refunds of payments, by till or in Stripe's dashboard. Those of Alipay
-- and WeChat Pay are asked for by the refund's ID, their out_request_no or
-- out_refund_no.
CREATE TABLE IF NOT EXISTS refunds (
	id              TEXT PRIMARY KEY,
	app             TEXT NOT NULL,
	payment_id      TEXT NOT NULL REFERENCES payments (id),
	amount          BIGINT NOT NULL CHECK (amount > 0),
	currency        TEXT NOT NULL,
	status          TEXT NOT NULL,
	reason          TEXT NOT NULL DEFAULT '',
	failure_reason  TEXT NOT NULL DEFAULT '',
	stripe_refund   TEXT NOT NULL DEFAULT '',
	idempotency_key TEXT NOT NULL,
	external        BOOLEAN NOT NULL DEFAULT false,
	created_at      TIMESTAMPTZ NOT NULL,
	updated_at      TIMESTAMPTZ NOT NULL,
	checked_at      TIMESTAMPTZ NULL,
	provider_refund TEXT NOT NULL DEFAULT '',
	-- What the refund of a pack takes back of its credit.
	credit          BIGINT NOT NULL DEFAULT 0,
	UNIQUE (app, idempotency_key)
);
CREATE INDEX IF NOT EXISTS refunds_payment ON refunds (payment_id, created_at);
CREATE UNIQUE INDEX IF NOT EXISTS refunds_stripe ON refunds (stripe_refund) WHERE stripe_refund <> '';
CREATE INDEX IF NOT EXISTS refunds_pending ON refunds (COALESCE(checked_at, created_at)) WHERE status = 'pending';
CREATE INDEX IF NOT EXISTS refunds_succeeded ON refunds (updated_at) WHERE status = 'succeeded';

-- The disputes of Stripe payments, as Stripe last told of them.
CREATE TABLE IF NOT EXISTS disputes (
	-- Stripe's ID, du_.
	id         TEXT PRIMARY KEY,
	app        TEXT NOT NULL,
	payment_id TEXT NOT NULL REFERENCES payments (id),
	amount     BIGINT NOT NULL,
	currency   TEXT NOT NULL,
	-- Stripe's reason and status, such as fraudulent and needs_response.
	reason     TEXT NOT NULL,
	status     TEXT NOT NULL,
	-- When the evidence is due.
	due_at     TIMESTAMPTZ NULL,
	created_at TIMESTAMPTZ NOT NULL,
	-- When till asked Stripe for what the row says: an older answer never
	-- replaces a newer one.
	checked_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS disputes_created ON disputes (created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS disputes_payment ON disputes (payment_id);
CREATE INDEX IF NOT EXISTS disputes_open ON disputes (checked_at) WHERE status NOT IN ('won', 'lost', 'warning_closed', 'prevented');

-- The Stripe customer of each customer of an app who subscribes.
CREATE TABLE IF NOT EXISTS stripe_customers (
	app             TEXT NOT NULL,
	customer        TEXT NOT NULL,
	stripe_customer TEXT NOT NULL UNIQUE,
	created_at      TIMESTAMPTZ NOT NULL,
	PRIMARY KEY (app, customer)
);

-- The customers whom ward deleted. Nothing is sold to them any more, and
-- until settled_at is set till goes on ending at the providers what could
-- still charge them. review_since is set while that takes a person: Stripe does
-- not have what till believes to be open there.
CREATE TABLE IF NOT EXISTS customer_closures (
	app             TEXT NOT NULL,
	customer        TEXT NOT NULL,
	deleted_at      TIMESTAMPTZ NOT NULL,
	closed_at       TIMESTAMPTZ NOT NULL,
	attempts        INTEGER NOT NULL DEFAULT 0,
	next_attempt_at TIMESTAMPTZ NOT NULL,
	last_error      TEXT NOT NULL DEFAULT '',
	review_since    TIMESTAMPTZ NULL,
	settled_at      TIMESTAMPTZ NULL,
	PRIMARY KEY (app, customer)
);
CREATE INDEX IF NOT EXISTS customer_closures_due ON customer_closures (next_attempt_at) WHERE settled_at IS NULL;

-- The account token of each customer of an app who buys in the App Store:
-- the UUID that the app gives to a purchase and that Apple's transactions
-- carry back.
CREATE TABLE IF NOT EXISTS app_store_accounts (
	token      TEXT PRIMARY KEY,
	app        TEXT NOT NULL,
	customer   TEXT NOT NULL,
	created_at TIMESTAMPTZ NOT NULL,
	UNIQUE (app, customer)
);

-- How far the notifications that Apple could not deliver were read back, for
-- each bundle.
CREATE TABLE IF NOT EXISTS app_store_cursors (
	bundle     TEXT PRIMARY KEY,
	read_to    TIMESTAMPTZ NOT NULL,
	checked_at TIMESTAMPTZ NOT NULL
);

-- Subscriptions, one per app and idempotency key, billed by Stripe or the
-- App Store.
CREATE TABLE IF NOT EXISTS subscriptions (
	id                      TEXT PRIMARY KEY,
	app                     TEXT NOT NULL,
	customer                TEXT NOT NULL,
	plan                    TEXT NOT NULL,
	flow                    TEXT NOT NULL,
	status                  TEXT NOT NULL,
	reference               TEXT NOT NULL DEFAULT '',
	metadata                JSONB NOT NULL DEFAULT '{}',
	idempotency_key         TEXT NOT NULL,
	request_hash            TEXT NOT NULL,
	success_url             TEXT NOT NULL DEFAULT '',
	cancel_url              TEXT NOT NULL DEFAULT '',
	trial_days              INTEGER NOT NULL DEFAULT 0,
	stripe_customer         TEXT NOT NULL DEFAULT '',
	stripe_subscription     TEXT NOT NULL DEFAULT '',
	stripe_item             TEXT NOT NULL DEFAULT '',
	stripe_price            TEXT NOT NULL DEFAULT '',
	stripe_checkout_session TEXT NOT NULL DEFAULT '',
	checkout_url            TEXT NOT NULL DEFAULT '',
	client_secret           TEXT NOT NULL DEFAULT '',
	latest_invoice          TEXT NOT NULL DEFAULT '',
	current_period_start    TIMESTAMPTZ NULL,
	current_period_end      TIMESTAMPTZ NULL,
	trial_end               TIMESTAMPTZ NULL,
	cancel_at_period_end    BOOLEAN NOT NULL DEFAULT false,
	canceled_at             TIMESTAMPTZ NULL,
	created_at              TIMESTAMPTZ NOT NULL,
	updated_at              TIMESTAMPTZ NOT NULL,
	checked_at              TIMESTAMPTZ NULL,
	-- The subscription's version, as a payment's.
	version                 BIGINT NOT NULL DEFAULT 1,
	-- stripe or appstore.
	provider                TEXT NOT NULL DEFAULT 'stripe',
	-- The App Store's original transaction, and when it signed the state
	-- that the subscription has.
	app_store_original      TEXT NOT NULL DEFAULT '',
	app_store_signed_at     TIMESTAMPTZ NULL,
	UNIQUE (app, idempotency_key)
);
CREATE INDEX IF NOT EXISTS subscriptions_customer ON subscriptions (app, customer, created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS subscriptions_app ON subscriptions (app, created_at DESC, id DESC);
CREATE UNIQUE INDEX IF NOT EXISTS subscriptions_stripe ON subscriptions (stripe_subscription) WHERE stripe_subscription <> '';
CREATE INDEX IF NOT EXISTS subscriptions_session ON subscriptions (stripe_checkout_session) WHERE stripe_checkout_session <> '';
CREATE INDEX IF NOT EXISTS subscriptions_created ON subscriptions (created_at DESC, id DESC);
-- Of the App Store's, a customer has one that has not ended, and so has an
-- original transaction.
CREATE UNIQUE INDEX IF NOT EXISTS subscriptions_app_store_customer ON subscriptions (app, customer)
	WHERE provider = 'appstore' AND status NOT IN ('canceled', 'incomplete_expired');
CREATE UNIQUE INDEX IF NOT EXISTS subscriptions_app_store_open ON subscriptions (app_store_original)
	WHERE app_store_original <> '' AND status NOT IN ('canceled', 'incomplete_expired');
CREATE INDEX IF NOT EXISTS subscriptions_app_store ON subscriptions (app_store_original, created_at) WHERE app_store_original <> '';
CREATE INDEX IF NOT EXISTS subscriptions_open ON subscriptions (COALESCE(checked_at, created_at)) WHERE status NOT IN ('canceled', 'incomplete_expired');

-- The lots of customers' prepaid credit: what each top-up, pack or grant
-- credited, what is left of it, and when that expires. The remaining of an
-- account's lots add up to what is available of its credit, and spends and
-- holds take from them in order: what expires first, then granted, then
-- purchased credit, oldest first. A lot is named by the ledger transfer
-- that credited it.
CREATE TABLE IF NOT EXISTS credit_lots (
	id         TEXT PRIMARY KEY,
	account    TEXT NOT NULL,
	-- grant or purchased.
	kind       TEXT NOT NULL,
	amount     BIGINT NOT NULL CHECK (amount > 0),
	remaining  BIGINT NOT NULL CHECK (remaining >= 0),
	-- What expired of it so far; it names the next expiry's transfer.
	expired    BIGINT NOT NULL DEFAULT 0,
	expires_at TIMESTAMPTZ NULL,
	created_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS credit_lots_account ON credit_lots (account) WHERE remaining > 0;
CREATE INDEX IF NOT EXISTS credit_lots_due ON credit_lots (expires_at) WHERE remaining > 0 AND expires_at IS NOT NULL;

-- What each pending hold of credit, a held spend or a refund's hold, took
-- from each lot, to be given back to the lot when the hold is released or
-- expires.
CREATE TABLE IF NOT EXISTS credit_holds (
	transfer TEXT NOT NULL,
	lot      TEXT NOT NULL REFERENCES credit_lots (id),
	account  TEXT NOT NULL,
	amount   BIGINT NOT NULL CHECK (amount > 0),
	-- The order the lots were taken in; a capture keeps the first.
	position INTEGER NOT NULL,
	PRIMARY KEY (transfer, lot)
);
CREATE INDEX IF NOT EXISTS credit_holds_account ON credit_holds (account);

-- The changes of plan asked for, one per app and idempotency key.
CREATE TABLE IF NOT EXISTS subscription_changes (
	app             TEXT NOT NULL,
	idempotency_key TEXT NOT NULL,
	subscription_id TEXT NOT NULL REFERENCES subscriptions (id),
	plan            TEXT NOT NULL,
	created_at      TIMESTAMPTZ NOT NULL,
	-- When Stripe had made it, or a later one of the subscription.
	applied_at      TIMESTAMPTZ NULL,
	PRIMARY KEY (app, idempotency_key)
);

-- The invoices of subscriptions, as Stripe bills them, and one for each
-- transaction with which the App Store charged a period. A paid one has the
-- payment of purpose subscription that paid it.
CREATE TABLE IF NOT EXISTS invoices (
	id                    TEXT PRIMARY KEY,
	app                   TEXT NOT NULL,
	subscription_id       TEXT NOT NULL REFERENCES subscriptions (id),
	payment_id            TEXT NOT NULL DEFAULT '',
	stripe_invoice        TEXT NOT NULL DEFAULT '',
	stripe_payment_intent TEXT NOT NULL DEFAULT '',
	amount_due            BIGINT NOT NULL,
	amount_paid           BIGINT NOT NULL,
	currency              TEXT NOT NULL,
	status                TEXT NOT NULL,
	period_start          TIMESTAMPTZ NULL,
	period_end            TIMESTAMPTZ NULL,
	hosted_url            TEXT NOT NULL DEFAULT '',
	attempt_count         INTEGER NOT NULL DEFAULT 0,
	failed_attempts       INTEGER NOT NULL DEFAULT 0,
	next_attempt_at       TIMESTAMPTZ NULL,
	created_at            TIMESTAMPTZ NOT NULL,
	updated_at            TIMESTAMPTZ NOT NULL,
	paid_at               TIMESTAMPTZ NULL,
	checked_at            TIMESTAMPTZ NULL,
	app_store_transaction TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX IF NOT EXISTS invoices_stripe ON invoices (stripe_invoice) WHERE stripe_invoice <> '';
CREATE UNIQUE INDEX IF NOT EXISTS invoices_app_store ON invoices (app_store_transaction) WHERE app_store_transaction <> '';
CREATE INDEX IF NOT EXISTS invoices_subscription ON invoices (subscription_id, created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS invoices_open ON invoices (COALESCE(checked_at, created_at)) WHERE status = 'open';

-- Stripe's webhook events, and the notifications of Alipay, WeChat Pay and the
-- App Store under their provider's prefix, so that one delivered twice is handled
-- once.
CREATE TABLE IF NOT EXISTS provider_events (
	id          TEXT PRIMARY KEY,
	type        TEXT NOT NULL,
	received_at TIMESTAMPTZ NOT NULL,
	handled_at  TIMESTAMPTZ NULL
);
CREATE INDEX IF NOT EXISTS provider_events_received ON provider_events (received_at);

-- The daily reconciliation of the Stripe balance with the ledger.
CREATE TABLE IF NOT EXISTS reconciliations (
	day          DATE PRIMARY KEY,
	status       TEXT NOT NULL,
	transactions INTEGER NOT NULL,
	matched      INTEGER NOT NULL,
	posted       INTEGER NOT NULL,
	problems     JSONB NOT NULL,
	ran_at       TIMESTAMPTZ NOT NULL
);

-- The payments and refunds that the daily bills of Alipay and WeChat Pay had,
-- each noted once, with the fee kept or given back, in the transaction that
-- posts the fee. object is the payment's or the refund's ID; day is the
-- bill's, a day of China.
CREATE TABLE IF NOT EXISTS bill_entries (
	provider   TEXT NOT NULL,
	object     TEXT NOT NULL,
	payment_id TEXT NOT NULL REFERENCES payments (id),
	day        DATE NOT NULL,
	fee        BIGINT NOT NULL,
	PRIMARY KEY (provider, object)
);

-- The ledger, github.com/luminyra/book's Schema().
CREATE TABLE IF NOT EXISTS book_accounts (
	id              TEXT PRIMARY KEY,
	currency        TEXT NOT NULL,
	normal          BIGINT NOT NULL,
	no_overdraft    BOOLEAN NOT NULL,
	metadata        JSONB,
	debits_posted   BIGINT NOT NULL DEFAULT 0,
	credits_posted  BIGINT NOT NULL DEFAULT 0,
	debits_pending  BIGINT NOT NULL DEFAULT 0,
	credits_pending BIGINT NOT NULL DEFAULT 0,
	created_at      TIMESTAMPTZ NOT NULL
);
-- Of till's own: the customers' credit accounts, by the start of their ID.
CREATE INDEX IF NOT EXISTS book_accounts_credit ON book_accounts (id text_pattern_ops) WHERE no_overdraft;
CREATE TABLE IF NOT EXISTS book_transfers (
	seq             BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	id              TEXT NOT NULL UNIQUE,
	debit_account   TEXT NOT NULL,
	credit_account  TEXT NOT NULL,
	amount          BIGINT NOT NULL,
	currency        TEXT NOT NULL,
	hold            BOOLEAN NOT NULL,
	timeout_ns      BIGINT NOT NULL DEFAULT 0,
	state           TEXT NOT NULL,
	hold_id         TEXT NOT NULL DEFAULT '',
	captured_amount BIGINT NOT NULL DEFAULT 0,
	code            TEXT NOT NULL DEFAULT '',
	metadata        JSONB,
	expires_at      TIMESTAMPTZ,
	created_at      TIMESTAMPTZ NOT NULL,
	closed_at       TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS book_transfers_expiry ON book_transfers (expires_at, seq) WHERE state = 'pending' AND expires_at IS NOT NULL;
-- Of till's own: the transfers of a payment.
CREATE INDEX IF NOT EXISTS book_transfers_payment ON book_transfers ((metadata->>'payment')) WHERE metadata->>'payment' IS NOT NULL;
CREATE TABLE IF NOT EXISTS book_entries (
	seq        BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	account    TEXT NOT NULL,
	transfer   TEXT NOT NULL,
	side       BIGINT NOT NULL,
	amount     BIGINT NOT NULL,
	balance    BIGINT NOT NULL,
	code       TEXT NOT NULL DEFAULT '',
	created_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS book_entries_account ON book_entries (account, seq);

-- The events outbox, github.com/luminyra/dove/outbox's Schema(): events
-- staged with the changes they tell of, which the relay publishes to NATS.
CREATE TABLE IF NOT EXISTS till_events_lanes (lane INTEGER PRIMARY KEY, owner VARCHAR(64) NULL, expires BIGINT NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS till_events (seq BIGSERIAL PRIMARY KEY, lane INTEGER NOT NULL, key_hash CHAR(64) NOT NULL DEFAULT '', envelope BYTEA NOT NULL, sent BIGINT NULL, attempts INTEGER NOT NULL DEFAULT 0, retry_at BIGINT NOT NULL DEFAULT 0, last_error TEXT NULL, dead BIGINT NULL);
CREATE INDEX IF NOT EXISTS till_events_unsent ON till_events(lane,seq) WHERE sent IS NULL AND dead IS NULL;
CREATE INDEX IF NOT EXISTS till_events_sent ON till_events(sent);
CREATE TABLE IF NOT EXISTS till_events_dedup (claim_key CHAR(64) PRIMARY KEY, owner VARCHAR(64) NOT NULL, done INTEGER NOT NULL, expires BIGINT NOT NULL);

-- The webhooks queue, github.com/luminyra/hail's Schema("till_webhooks").
CREATE TABLE IF NOT EXISTS till_webhooks (
	seq        BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	id         TEXT        NOT NULL,
	tenant     TEXT        NOT NULL,
	order_key  TEXT        NULL,
	event_type TEXT        NOT NULL DEFAULT '',
	headers    JSONB       NOT NULL DEFAULT '{}',
	payload    BYTEA       NOT NULL,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	attempts   INTEGER     NOT NULL DEFAULT 0,
	due_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
	last_error TEXT        NULL,
	-- A failed dead-letter write, retried without sending the event again.
	dead_letter_pending BOOLEAN NOT NULL DEFAULT false
);
CREATE INDEX IF NOT EXISTS till_webhooks_due ON till_webhooks (tenant, due_at, seq);
CREATE INDEX IF NOT EXISTS till_webhooks_key ON till_webhooks (tenant, order_key, seq);
CREATE TABLE IF NOT EXISTS till_webhooks_leases (
	tenant     TEXT        PRIMARY KEY,
	owner      TEXT        NOT NULL,
	expires_at TIMESTAMPTZ NOT NULL,
	strikes    INTEGER     NOT NULL DEFAULT 0
);

-- The audit trail of what operators change in the console,
-- github.com/luminyra/wake's Schema().
CREATE TABLE IF NOT EXISTS wake_events (
	id uuid PRIMARY KEY,
	stream text NOT NULL,
	seq bigint NOT NULL DEFAULT 0,
	occurred_at timestamptz NOT NULL,
	recorded_at timestamptz NOT NULL,
	actor_kind text NOT NULL,
	actor_id text NOT NULL,
	on_behalf_of_kind text NOT NULL DEFAULT '',
	on_behalf_of_id text NOT NULL DEFAULT '',
	action text NOT NULL,
	resource_type text NOT NULL,
	resource_id text NOT NULL DEFAULT '',
	parent_type text NOT NULL DEFAULT '',
	parent_id text NOT NULL DEFAULT '',
	outcome text NOT NULL,
	reason text NOT NULL DEFAULT '',
	request_id text NOT NULL DEFAULT '',
	trace_id text NOT NULL DEFAULT '',
	client_ip text NOT NULL DEFAULT '',
	user_agent text NOT NULL DEFAULT '',
	attrs json NOT NULL DEFAULT '{}',
	prev_hash text NOT NULL DEFAULT '',
	hash text NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX IF NOT EXISTS wake_events_chain ON wake_events (stream, seq) WHERE seq > 0;
CREATE INDEX IF NOT EXISTS wake_events_stream ON wake_events (stream, occurred_at, id);
CREATE INDEX IF NOT EXISTS wake_events_time ON wake_events (occurred_at, id);
CREATE INDEX IF NOT EXISTS wake_events_actor ON wake_events (actor_id, occurred_at, id);
CREATE INDEX IF NOT EXISTS wake_events_resource ON wake_events (resource_type, resource_id, occurred_at, id);
CREATE INDEX IF NOT EXISTS wake_events_request ON wake_events (request_id) WHERE request_id <> '';
CREATE INDEX IF NOT EXISTS wake_events_trace ON wake_events (trace_id) WHERE trace_id <> '';
CREATE TABLE IF NOT EXISTS wake_events_heads (
	stream text PRIMARY KEY,
	seq bigint NOT NULL,
	hash text NOT NULL,
	purged_seq bigint NOT NULL DEFAULT 0,
	purged_hash text NOT NULL DEFAULT ''
);
CREATE OR REPLACE FUNCTION wake_events_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
	RAISE EXCEPTION 'wake: % is append-only', TG_TABLE_NAME;
END
$$;
CREATE OR REPLACE TRIGGER wake_events_append_only BEFORE UPDATE ON wake_events
	FOR EACH ROW EXECUTE FUNCTION wake_events_append_only();
