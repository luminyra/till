-- Subscriptions that customers pay period by period, with Alipay or WeChat Pay,
-- whose periods till keeps. open_payment is the payment they may pay the next
-- period with; period_anchor is where the first period began, whose day of the
-- month the others keep; expiry_told is the end that the app was last warned of.
ALTER TABLE subscriptions
	ADD COLUMN open_payment  TEXT NOT NULL DEFAULT '',
	ADD COLUMN period_anchor TIMESTAMPTZ NULL,
	ADD COLUMN expiry_told   TIMESTAMPTZ NULL;

-- A customer of an app has one that has not ended.
CREATE UNIQUE INDEX subscriptions_prepaid ON subscriptions (app, customer)
	WHERE provider IN ('alipay', 'wechatpay') AND status NOT IN ('canceled', 'incomplete_expired');
CREATE INDEX subscriptions_prepaid_end ON subscriptions (current_period_end)
	WHERE provider IN ('alipay', 'wechatpay') AND status NOT IN ('canceled', 'incomplete_expired');

-- What an invoice of one of them is for: a period of plan, whose price was value.
-- replaces says that it changed the plan at once, and that amount_due is less
-- what was left of the plan before.
ALTER TABLE invoices
	ADD COLUMN plan           TEXT NOT NULL DEFAULT '',
	ADD COLUMN bill_interval  TEXT NOT NULL DEFAULT '',
	ADD COLUMN interval_count INTEGER NOT NULL DEFAULT 0,
	ADD COLUMN value          BIGINT NOT NULL DEFAULT 0,
	ADD COLUMN replaces       BOOLEAN NOT NULL DEFAULT false;
CREATE INDEX invoices_payment ON invoices (payment_id) WHERE payment_id <> '';
