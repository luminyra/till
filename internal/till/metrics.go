package till

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/luminyra/till/internal/application/payments"
	"github.com/luminyra/till/internal/domain"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// metrics counts payments, refunds, the providers' events and
// reconciliations.
type metrics struct {
	created, succeeded, refunded, events, reconciled metric.Int64Counter
	paid, returned, notifications, closures          metric.Int64Counter
}

func newMetrics(p metric.MeterProvider) (*metrics, error) {
	m := p.Meter("github.com/luminyra/till")
	var (
		out metrics
		err error
	)
	counters := []struct {
		dst         *metric.Int64Counter
		name, unit  string
		description string
	}{
		{&out.created, "till.payments.created", "{payment}", "Payments started, by app and purpose."},
		{&out.succeeded, "till.payments.succeeded", "{payment}", "Payments that succeeded, by app and currency."},
		{&out.paid, "till.payments.amount", "{minor_unit}", "Amounts paid, in minor units, by app and currency."},
		{&out.refunded, "till.refunds.succeeded", "{refund}", "Refunds that succeeded, by app and currency."},
		{&out.returned, "till.refunds.amount", "{minor_unit}", "Amounts refunded, in minor units, by app and currency."},
		{&out.events, "till.stripe.events", "{event}", "Stripe events received, by type and outcome."},
		{&out.notifications, "till.provider.notifications", "{notification}", "Notifications of Alipay, WeChat Pay and the App Store received, by provider and outcome."},
		{&out.reconciled, "till.reconciliations", "{day}", "Days reconciled, by status."},
		{&out.closures, "till.closures", "{pass}", "Passes over what could still charge deleted customers, by outcome: settled, waiting, review or failed."},
	}
	for _, c := range counters {
		if *c.dst, err = m.Int64Counter(c.name, metric.WithUnit(c.unit), metric.WithDescription(c.description)); err != nil {
			return nil, err
		}
	}
	return &out, nil
}

// gaugeTimeout bounds what a collection asks the database, well below the 10
// seconds that Prometheus waits for /metrics by default.
const gaugeTimeout = 2 * time.Second

// watch has the gauges of what waits for a person be read from the database, at
// each collection. While the database does not answer, a collection is without
// them and has all others.
func (m *metrics) watch(p metric.MeterProvider, logger *slog.Logger, attention func(context.Context) (payments.Attention, error), refusals func(context.Context) ([]payments.Refusal, error)) error {
	meter := p.Meter("github.com/luminyra/till")
	closures, err := meter.Int64ObservableGauge("till.closures.review", metric.WithUnit("{customer}"),
		metric.WithDescription("Deleted customers who may still be charged and wait for a person."))
	due, err2 := meter.Int64ObservableGauge("till.disputes.due", metric.WithUnit("{dispute}"),
		metric.WithDescription("Open disputes whose evidence is due within three days and not given."))
	refunds, err4 := meter.Int64ObservableGauge("till.refunds.due", metric.WithUnit("{payment}"),
		metric.WithDescription("Payments that a second subscription charged and that nobody has refunded."))
	refused, err3 := meter.Int64ObservableGauge("till.provider.key_refused", metric.WithUnit("s"),
		metric.WithDescription("For how long a provider has refused till's key, by provider; 0 while it does not."))
	if err := errors.Join(err, err2, err3, err4); err != nil {
		return err
	}
	_, err = meter.RegisterCallback(func(ctx context.Context, o metric.Observer) error {
		ctx, cancel := context.WithTimeout(ctx, gaugeTimeout)
		defer cancel()
		a, err := attention(ctx)
		if err != nil {
			logger.WarnContext(ctx, "the metrics of what waits for a person cannot be read from the database and are left out",
				slog.Any("metrics", []string{"till.closures.review", "till.disputes.due", "till.refunds.due", "till.provider.key_refused"}), slog.Any("error", err))
			return nil
		}
		o.ObserveInt64(closures, a.Closures)
		o.ObserveInt64(due, a.DisputesDue)
		o.ObserveInt64(refunds, a.RefundsDue)
		list, err := refusals(ctx)
		if err != nil {
			logger.WarnContext(ctx, "the metric of refused keys cannot be read from the database and is left out",
				slog.Any("metrics", []string{"till.provider.key_refused"}), slog.Any("error", err))
			return nil
		}
		for _, p := range domain.Providers {
			seconds := int64(0)
			for _, r := range list {
				if r.Provider == p {
					seconds = max(1, int64(time.Since(r.Since).Seconds()))
				}
			}
			o.ObserveInt64(refused, seconds, metric.WithAttributes(attribute.String("provider", string(p))))
		}
		return nil
	}, closures, due, refunds, refused)
	return err
}

func (m *metrics) PaymentCreated(ctx context.Context, app string, purpose domain.Purpose) {
	m.created.Add(ctx, 1, metric.WithAttributes(attribute.String("app", app), attribute.String("purpose", string(purpose))))
}

func (m *metrics) PaymentSucceeded(ctx context.Context, app, currency string, amount int64) {
	attrs := metric.WithAttributes(attribute.String("app", app), attribute.String("currency", currency))
	m.succeeded.Add(ctx, 1, attrs)
	m.paid.Add(ctx, amount, attrs)
}

func (m *metrics) RefundSucceeded(ctx context.Context, app, currency string, amount int64) {
	attrs := metric.WithAttributes(attribute.String("app", app), attribute.String("currency", currency))
	m.refunded.Add(ctx, 1, attrs)
	m.returned.Add(ctx, amount, attrs)
}

func (m *metrics) StripeEvent(ctx context.Context, eventType, outcome string) {
	m.events.Add(ctx, 1, metric.WithAttributes(attribute.String("type", eventType), attribute.String("outcome", outcome)))
}

func (m *metrics) Reconciled(ctx context.Context, status string, problems int) {
	m.reconciled.Add(ctx, 1, metric.WithAttributes(attribute.String("status", status), attribute.Bool("problems", problems > 0)))
}

func (m *metrics) Closure(ctx context.Context, outcome string) {
	m.closures.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", outcome)))
}

func (m *metrics) Notification(ctx context.Context, provider, outcome string) {
	m.notifications.Add(ctx, 1, metric.WithAttributes(attribute.String("provider", provider), attribute.String("outcome", outcome)))
}
