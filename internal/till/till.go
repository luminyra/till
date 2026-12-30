// Package till assembles and runs the till process: its configuration, its
// adapters and the servers, relays and jobs that srv runs.
package till

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"time"

	"github.com/luminyra/book"
	"github.com/luminyra/cask"
	"github.com/luminyra/cask/postgres"
	discovery "github.com/luminyra/disc/consul"
	dovenats "github.com/luminyra/dove/nats"
	"github.com/luminyra/dove/outbox"
	"github.com/luminyra/hail"
	"github.com/luminyra/obs/otelcask"
	"github.com/luminyra/obs/otelhail"
	"github.com/luminyra/obs/otelresil"
	"github.com/luminyra/obs/oteltick"
	"github.com/luminyra/obs/oteltrans"
	"github.com/luminyra/obs/telemetry"
	pier "github.com/luminyra/pier/sdk/go"
	"github.com/luminyra/resil"
	"github.com/luminyra/seal/workload"
	"github.com/luminyra/sl"
	"github.com/luminyra/srv"
	"github.com/luminyra/tick"
	paymentv1 "github.com/luminyra/till/api/gen/go/till/payment/v1"
	"github.com/luminyra/till/event"
	"github.com/luminyra/till/internal/adapter/live"
	"github.com/luminyra/till/internal/adapter/notify"
	"github.com/luminyra/till/internal/adapter/persistence"
	"github.com/luminyra/till/internal/adapter/persistence/migrations"
	"github.com/luminyra/till/internal/adapter/providers"
	"github.com/luminyra/till/internal/adapter/push"
	"github.com/luminyra/till/internal/application/payments"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/port/admin"
	"github.com/luminyra/till/internal/port/rpc"
	"github.com/luminyra/trans"
	transclient "github.com/luminyra/trans/client"
	"github.com/luminyra/trans/rest"
	"github.com/luminyra/trans/rpc/mw"
	"github.com/luminyra/wake"
	ward "github.com/luminyra/ward/sdk/go"
	"github.com/luminyra/ward/sdk/go/apps"
	"github.com/luminyra/writ"
	"github.com/luminyra/writ/otelwrit"
	"github.com/nats-io/nats.go/jetstream"
)

// The tables of the libraries, as 0001_init.sql creates them.
const (
	ledgerPrefix  = "book"
	eventsTable   = "till_events"
	webhooksTable = "till_webhooks"
	auditTable    = "wake_events"
)

// Options are the parts of Run that a test or a main function chooses.
type Options struct {
	// Version is reported in telemetry.
	Version string
	// Log receives the log; nil means standard error.
	Log io.Writer
	// Lookup reads the environment; nil means os.LookupEnv.
	Lookup func(string) (string, bool)
	// Started, when set, is called once every listener accepts, with the
	// bound address of each: "http", "grpc", "internal" and, with a console
	// app, "admin".
	Started func(map[string]net.Addr)
	// Now, when set, replaces the clock.
	Now func() time.Time
	// AppSweep is how often to look for apps that ward deleted without till
	// hearing of it. Zero is an hour; a test has less time.
	AppSweep time.Duration
}

// Run serves until ctx ends. args are the command-line arguments.
func Run(ctx context.Context, args []string, o Options) error {
	out := o.Log
	if out == nil {
		out = os.Stderr
	}
	cfg, err := Load(args, o.Lookup, out)
	if err != nil {
		return err
	}
	return Serve(ctx, cfg, o)
}

// Serve serves cfg until ctx ends.
func Serve(ctx context.Context, cfg Config, o Options) (err error) {
	out := o.Log
	if out == nil {
		out = os.Stderr
	}
	now := o.Now
	if now == nil {
		now = time.Now
	}
	base := sl.New(out, cfg.Log, telemetry.LogMiddleware())
	tc := cfg.Telemetry
	// The internal listener serves /metrics.
	tc.Prometheus = tc.Prometheus || !cfg.Internal.Disabled
	ins, err := telemetry.Setup(ctx, tc, telemetry.WithService("till", o.Version), telemetry.WithErrorLogger(base))
	if err != nil {
		return fmt.Errorf("telemetry: %w", err)
	}
	var closers []func(context.Context) error
	defer func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		for _, closer := range slices.Backward(closers) {
			err = errors.Join(err, closer(ctx))
		}
		err = errors.Join(err, ins.Shutdown(ctx))
	}()
	logger := slog.New(ins.LogHandler(base.Handler()))
	slog.SetDefault(logger)

	db, err := cask.Open(postgres.Driver, cfg.Database, cask.Config{Dialect: cask.Postgres, Hook: otelcask.Hook(ins)})
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	closers = append(closers, func(context.Context) error { return db.Close() })
	ledger, err := book.New(db, book.Config{Prefix: ledgerPrefix, Now: now})
	if err != nil {
		return err
	}
	id, err := workload.New(cfg.Identity, "till", logger)
	if err != nil {
		return srv.UsageError(fmt.Errorf("identity: %w", err))
	}
	trail, err := wake.NewSQL(db, wake.SQLConfig{Table: auditTable})
	if err != nil {
		return err
	}
	auditor, err := wake.New(trail, wake.Options{Now: now})
	if err != nil {
		return err
	}
	retries := otelresil.New(ins)
	layers := []writ.Layer{otelwrit.Middleware(ins)}
	set, err := newSetup(cfg, db, id, tools{
		transport: func(t http.RoundTripper) http.RoundTripper { return ins.HTTPTransport(t) },
		retry: func(name string) resil.Retry {
			return retries.Retry(name, resil.Retry{Attempts: 3, Delay: 500 * time.Millisecond, MaxDelay: 5 * time.Second})
		},
		now: now, logger: logger, audit: auditor, layers: layers,
	})
	if err != nil {
		return err
	}
	events, err := stagedEvents(cfg, db, set.live.Accepts, hail.QueueConfig{Inject: otelhail.Inject(ins)})
	if err != nil {
		return err
	}
	box, queue := events.Outbox, events.Webhooks
	metrics, err := newMetrics(ins.MeterProvider())
	if err != nil {
		return fmt.Errorf("telemetry: %w", err)
	}
	var svc *payments.Service
	var pusher *push.Pusher
	if cfg.Push.Enabled {
		var closeNATS func(context.Context) error
		pusher, closeNATS, err = newPusher(cfg, ins, logger, func(ctx context.Context, app, customer, currency, transfer string) (payments.Balance, *payments.Entry, error) {
			return svc.CreditChange(ctx, app, customer, currency, transfer)
		})
		if err != nil {
			return err
		}
		closers = append(closers, closeNATS)
	}
	deps := payments.Deps{
		Store: persistence.New(db), Ledger: ledger, Settings: set.live.Use, Commit: notify.Commit(db, events), Now: now, Logger: logger, Metrics: metrics,
		Layers: layers, Audit: auditor,
	}
	if pusher != nil {
		deps.Push = pusher
	}
	svc = payments.New(deps, serviceConfig(cfg))
	if err := metrics.watch(ins.MeterProvider(), logger, svc.Attention, svc.Refusals); err != nil {
		return fmt.Errorf("telemetry: %w", err)
	}

	serves, err := newPresence(cfg.Database, logger, svc.LedgerEmptied)
	if err != nil {
		return err
	}
	closers = append(closers, serves.Close)

	life := cfg.Lifecycle
	life.Logger = logger
	_, announcer, err := discovery.Join(cfg.Discovery, "till", nil, logger)
	if err != nil {
		return srv.UsageError(fmt.Errorf("discovery: %w", err))
	}
	if announcer != nil && life.WithdrawTimeout == 0 {
		// The announcer withdraws the registration before till drains,
		// within its own timeout.
		life.WithdrawTimeout = cmp.Or(cfg.Discovery.Announce.Timeout, 5*time.Second)
	}
	lifecycle, err := srv.New(life)
	if err != nil {
		return srv.UsageError(fmt.Errorf("lifecycle: %w", err))
	}
	lifecycle.Check("postgres", db.Ping)
	addrs := map[string]func() net.Addr{}
	if !cfg.Internal.Disabled {
		routes := map[string]http.Handler{
			"GET /metrics":          ins.PrometheusHandler(),
			"GET /reconciliations":  reconciliations(svc),
			"POST /reconciliations": reconcile(svc, logger),
			"GET /closures":         closures(svc),
			"POST /closures":        closeCustomer(svc, now, logger),
		}
		if hook := cfg.Ward.Webhook; hook.Configured() {
			h, err := ward.Webhook{Events: deletions(svc, newAppGone(set.settings, svc, logger)), Secrets: hook.Secrets, AppSecrets: hook.AppSecrets, Logger: logger}.Handler()
			if err != nil {
				return srv.UsageError(err)
			}
			routes["POST "+hook.Path] = h
		}
		internal := lifecycle.InternalServer(cfg.Internal.Addr, routes)
		addrs["internal"] = internal.Addr
		lifecycle.Add(srv.Serve("internal", internal))
	}
	auth := newAuth(cfg, id, set.live, logger)
	middleware := rpc.Middleware(auth, logger)
	var httpMiddleware []func(http.Handler) http.Handler
	if id != nil {
		// The calling service, such as the gateway, by its certificate or
		// service token, apart from the app or user in authorization.
		middleware = append([]mw.Server{mw.Workload(id.Authenticate)}, middleware...)
		httpMiddleware = append(httpMiddleware, id.HTTP)
		lifecycle.Add(srv.Worker("identity", id.Run))
	}
	server := rest.NewServer(rest.ServerOptions{
		GRPCAddr: cfg.GRPC.Addr, HTTPAddr: cfg.HTTP.Addr, Logger: logger,
		GRPCTLS: id.ServerTLS(), TLSConfig: id.ServerTLS(), HTTPMiddleware: httpMiddleware,
		Middleware:      middleware,
		Gateway:         rest.Options{ForwardHeaders: ward.GatewayHeaders},
		Ready:           lifecycle.ReadyHandler(),
		Instrumentation: oteltrans.Instrumentation(ins),
		TrustedProxies:  cfg.HTTP.TrustedProxies,
		Handlers:        webhookHandlers(set.live, svc, logger),
	})
	if err := paymentv1.RegisterPaymentServiceTrans(server.Gateway(), &rpc.Payments{Service: svc, Auth: auth}); err != nil {
		return err
	}
	if err := paymentv1.RegisterCreditServiceTrans(server.Gateway(), &rpc.Credits{Service: svc, Auth: auth}); err != nil {
		return err
	}
	if err := paymentv1.RegisterSubscriptionServiceTrans(server.Gateway(), &rpc.Subscriptions{Service: svc, Auth: auth}); err != nil {
		return err
	}
	if err := paymentv1.RegisterAppStoreServiceTrans(server.Gateway(), &rpc.AppStore{Service: svc, Auth: auth}); err != nil {
		return err
	}
	addrs["http"], addrs["grpc"] = server.HTTPAddr, server.GRPCAddr
	var console *srv.HTTPServer
	if cfg.Admin.Enabled() {
		h, err := adminHandler(cfg, id, svc, set, logger)
		if err != nil {
			return srv.UsageError(err)
		}
		console = srv.HTTP(cfg.Admin.Addr, &http.Server{
			Handler: ins.HTTP(h), TLSConfig: id.ServerTLS(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute,
			ErrorLog: slog.NewLogLogger(logger.Handler(), slog.LevelDebug),
		})
		addrs["admin"] = console.Addr
	}

	hooksClient, err := webhookClient(cfg.Channels.AllowNetworks)
	if err != nil {
		return err
	}
	// The path of an app's URL may hold a secret, like its query.
	hooksClient.Transport = ins.HTTPTransport(hooksClient.Transport, telemetry.WithRedactedPath())
	sender := &hail.Sender{Client: hooksClient, UserAgent: "till", Timeout: cfg.Webhooks.Timeout}
	dispatcher, err := hail.NewDispatcher(queue, hail.ResolverFunc(set.live.Endpoint), hail.DispatcherConfig{
		Interval: cfg.Webhooks.Interval, Timeout: cfg.Webhooks.Timeout, Lifetime: cfg.Webhooks.Lifetime,
		Send:       sender.Send,
		Middleware: []hail.Middleware{otelhail.Middleware(ins)},
		Extract:    otelhail.Extract(ins),
		OnOutcome:  otelhail.OnOutcome(ins, nil),
		Logger:     logger,
	})
	if err != nil {
		return err
	}
	scheduler := &tick.Scheduler{Location: time.UTC, Claimer: box.Claimer(), Observe: oteltick.Observe(ins, nil), Logger: logger}
	for _, job := range jobs(cfg, svc, now, logger) {
		scheduler.Add(oteltick.Job(ins, job))
	}
	if sweep := newSweep(set, svc, cfg.Admin.ConsoleApp, now, logger); sweep != nil {
		// Each replica counts for itself how long an app is missing.
		scheduler.Add(oteltick.Job(ins, tick.Job{Name: "till.deleted-apps", Schedule: interval(cmp.Or(o.AppSweep, time.Hour)), Timeout: 10 * time.Minute, Run: sweep.Run}))
	}

	lifecycle.Add(
		srv.Hook("migrations", func(ctx context.Context) error { return db.Migrate(ctx, migrations.FS) }, nil),
		srv.Hook("presence", serves.Start, nil),
		srv.Worker("keep-presence", serves.Run),
		srv.Hook("settings", func(ctx context.Context) error { return set.load(ctx, logger) }, nil),
		srv.Worker("follow-settings", set.live.Run),
		srv.Serve("webhooks", dispatcher),
	)
	if cfg.Events.Enabled {
		relay, closeNATS, err := eventRelay(cfg, box, retries, logger)
		if err != nil {
			return err
		}
		closers = append(closers, closeNATS)
		lifecycle.Add(srv.Serve("events", relay))
	}
	if cfg.Ward.Events.Enabled {
		consumer, closeNATS, err := wardConsumer(cfg.Ward.Events, svc, newAppGone(set.settings, svc, logger), logger)
		if err != nil {
			return err
		}
		closers = append(closers, closeNATS)
		lifecycle.Add(srv.Serve("ward", consumer))
	} else if !cfg.Ward.Webhook.Configured() {
		logger.Warn("till does not hear of customers whom ward deletes, and goes on charging them: set ward.events or ward.webhook")
	}
	if pusher != nil {
		lifecycle.Add(srv.Serve("push", pusher))
	}
	lifecycle.Add(
		srv.Worker("prices", func(ctx context.Context) error { return refreshPrices(ctx, svc, logger) }),
		srv.Serve("jobs", scheduler),
		srv.Worker("closures", svc.RunClosures),
		srv.Serve("server", server),
	)
	if console != nil {
		lifecycle.Add(srv.Worker("reconciles", svc.RunReconciles), srv.Serve("admin", console))
	}
	lifecycle.Add(
		srv.Hook("started", func(context.Context) error {
			bound := map[string]net.Addr{}
			for name, addr := range addrs {
				if a := addr(); a != nil {
					bound[name] = a
					logger.Info("listening", slog.String("listener", name), slog.String("address", a.String()))
				}
			}
			logger.Info("serving", slog.Any("apps", set.live.IDs()), slog.Bool("users", auth.Users != nil),
				slog.Bool("events", cfg.Events.Enabled), slog.Bool("push", cfg.Push.Enabled), slog.Bool("console", cfg.Admin.Enabled()))
			if fakes := set.live.Test(); len(fakes) > 0 {
				logger.Warn("these providers take no real money", slog.Any("providers", fakes))
			}
			if o.Started != nil {
				o.Started(bound)
			}
			return nil
		}, nil),
	)
	if announcer != nil {
		lifecycle.Add(srv.Serve("announce", announcer))
	}
	return lifecycle.Run(ctx)
}

// webhookHandlers are the endpoints the providers post to: Stripe's
// webhook, and the notifications of Alipay, WeChat Pay and the App Store. They
// are there whether or not the provider is set up.
func webhookHandlers(set *live.Settings, svc *payments.Service, logger *slog.Logger) map[string]http.Handler {
	at := func(p domain.Provider) string { return "POST " + providers.CallbackPath(p) }
	return map[string]http.Handler{
		at(domain.Stripe):    &stripeWebhook{settings: set, service: svc, logger: logger},
		at(domain.Alipay):    &notifications{from: domain.Alipay, settings: set, service: svc, logger: logger},
		at(domain.WeChatPay): &notifications{from: domain.WeChatPay, settings: set, service: svc, logger: logger},
		at(domain.AppStore):  &appStoreNotifications{settings: set, service: svc, logger: logger},
	}
}

func serviceConfig(cfg Config) payments.Config {
	return payments.Config{
		Currencies: cfg.currencies(), PollAfter: cfg.Payments.PollAfter,
		AbandonAfter: cfg.Payments.AbandonAfter, HoldTimeout: cfg.Payments.HoldTimeout, TradeTimeout: cfg.Payments.TradeTimeout,
	}
}

// newAuth checks backends by their keys and, with an issuer, users by
// ward's tokens or a gateway's signature. With an identity, ward's keys are
// read with it.
func newAuth(cfg Config, id *workload.Identity, served rpc.Apps, logger *slog.Logger) rpc.Auth {
	auth := rpc.Auth{Apps: served}
	if cfg.Auth.Issuer != "" {
		config := verifierConfig(cfg, id)
		config.GatewaySecrets = cfg.Auth.GatewaySecrets
		auth.Users = &apps.Verifier{Apps: served.IDs, Config: config, Logger: logger}
	}
	return auth
}

// verifierConfig is how till checks ward's access tokens, but for whose.
func verifierConfig(cfg Config, id *workload.Identity) ward.VerifierConfig {
	jwks := cfg.Auth.JWKS
	if id != nil {
		jwks.Client = id.HTTPClient("ward")
	}
	return ward.VerifierConfig{Issuer: cfg.Auth.Issuer, JWKSURL: cfg.Auth.JWKSURL, JWKS: jwks, Leeway: cfg.Auth.Leeway}
}

// adminHandler is the API of the console. It takes the access tokens of the
// console's app alone: no till key, and no gateway's word.
func adminHandler(cfg Config, id *workload.Identity, svc *payments.Service, set *setup, logger *slog.Logger) (http.Handler, error) {
	config := verifierConfig(cfg, id)
	config.Apps = []string{cfg.Admin.ConsoleApp}
	v, err := ward.NewVerifier(config)
	if err != nil {
		return nil, fmt.Errorf("auth: %w", err)
	}
	s := &admin.Server{
		AdminRoles: cfg.Admin.AdminRoles, SettingsRoles: cfg.Admin.SettingsRoles, ViewerRoles: cfg.Admin.ViewerRoles, CORSOrigins: cfg.Admin.CORSOrigins,
		Currencies: cfg.currencies(), Live: set.live, Settings: set.settings,
		Service: svc, Verifier: v, Logger: logger,
	}
	return trans.TrustProxies(cfg.HTTP.TrustedProxies...)(s.Handler()), nil
}

// interval runs a job every so often from the start on. Unlike tick.Every, it does
// not run at the same instant on every replica, of which the claimer would let one
// alone.
type interval time.Duration

// Next implements tick.Schedule.
func (d interval) Next(after time.Time) time.Time { return after.Add(time.Duration(d)) }

// jobs are what till does on a schedule. The outbox's claimer runs each
// occurrence on one replica.
func jobs(cfg Config, svc *payments.Service, now func() time.Time, logger *slog.Logger) []tick.Job {
	list := []tick.Job{
		{
			Name: "till.poll", Schedule: tick.Every(cfg.Payments.PollInterval), Timeout: cfg.Payments.PollInterval * 5,
			Run: func(ctx context.Context) error {
				n, err := svc.Check(ctx, 100)
				if n > 0 {
					logger.Info("asked the providers about unsettled payments and refunds", slog.Int("count", n))
				}
				return err
			},
		},
		{
			Name: "till.holds", Schedule: tick.Every(time.Minute), Timeout: 5 * time.Minute,
			Run: func(ctx context.Context) error {
				_, err := svc.ExpireHolds(ctx)
				_, cerr := svc.ExpireCredit(ctx)
				return errors.Join(err, cerr)
			},
		},
		{
			Name: "till.prune", Schedule: tick.Every(time.Hour), Timeout: 10 * time.Minute,
			Run: func(ctx context.Context) error {
				return svc.PruneEvents(ctx, now().Add(-cfg.Payments.EventRetention))
			},
		},
	}
	if !cfg.Reconciliation.Disabled {
		hour, _ := strconv.Atoi(cfg.Reconciliation.At[:2])
		minute, _ := strconv.Atoi(cfg.Reconciliation.At[3:])
		list = append(list, tick.Job{
			Name: "till.reconcile", Schedule: tick.Daily(hour, minute), Timeout: time.Hour,
			Run: func(ctx context.Context) error {
				today := now().UTC()
				// Days left out or whose bills were late or refused, then the latest,
				// from the oldest on, as a later bill settles an earlier.
				days, err := svc.LateDays(ctx, today.AddDate(0, 0, -cfg.Reconciliation.Days))
				errs := []error{err}
				for d := cfg.Reconciliation.Days; d >= 1; d-- {
					days = append(days, today.AddDate(0, 0, -d))
				}
				for _, day := range days {
					r, err := svc.Reconcile(ctx, day)
					if err != nil {
						errs = append(errs, fmt.Errorf("%s: %w", day.Format(time.DateOnly), err))
						continue
					}
					level := slog.LevelInfo
					if r.Status != payments.ReconciledOK {
						level = slog.LevelWarn
					}
					logger.Log(ctx, level, "reconciled", slog.String("day", day.Format(time.DateOnly)),
						slog.String("status", r.Status), slog.Int("transactions", r.Transactions), slog.Int("problems", len(r.Problems)))
				}
				return errors.Join(errs...)
			},
		})
	}
	return list
}

// reconciliations lists the latest reconciliations.
func reconciliations(svc *payments.Service) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		list, err := svc.Reconciliations(r.Context(), 62)
		if err != nil {
			http.Error(w, "reconciliations unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"reconciliations": list})
	})
}

// reconcile reconciles the day that ?day=YYYY-MM-DD names now.
func reconcile(svc *payments.Service, logger *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		day, err := time.Parse(time.DateOnly, r.URL.Query().Get("day"))
		if err != nil {
			http.Error(w, "day must be YYYY-MM-DD", http.StatusBadRequest)
			return
		}
		rec, err := svc.Reconcile(r.Context(), day)
		if err != nil {
			logger.Error("reconciliation failed", slog.String("day", day.Format(time.DateOnly)), slog.Any("error", err))
			http.Error(w, "reconciliation failed", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rec)
	})
}

// stagedEvents has the changes of customers stage their events in db, for the
// relay and the dispatcher of a till that serves. queue is completed.
func stagedEvents(cfg Config, db *cask.DB, accepts func(app, typ string) bool, queue hail.QueueConfig) (notify.Events, error) {
	box, err := outbox.New(db.Pool(), outbox.Config{Table: eventsTable, Dialect: outbox.Postgres})
	if err != nil {
		return notify.Events{}, err
	}
	queue.Table, queue.TxOf = webhooksTable, db.TxOf
	hooks, err := hail.NewQueue(db.Pool(), queue)
	if err != nil {
		return notify.Events{}, err
	}
	return notify.Events{
		Outbox: box, Publish: cfg.Events.Enabled, Prefix: cfg.Events.SubjectPrefix, Webhooks: hooks,
		HasWebhook: func(app string, t event.Type) bool { return accepts(app, string(t)) },
	}, nil
}

// eventRelay publishes the committed events of the outbox to NATS
// JetStream, with the IDs that JetStream deduplicates on. NATS may come later,
// and go: till takes payments all the same, and the outbox keeps the events
// until they are published.
func eventRelay(cfg Config, box *outbox.Outbox, retries *otelresil.Metrics, logger *slog.Logger) (*outbox.Relay, func(context.Context) error, error) {
	nc, err := dovenats.Connect(cfg.Events.NATS, dovenats.ConnectOptions{Name: "till", Logger: logger, Retry: true})
	if err != nil {
		return nil, nil, fmt.Errorf("nats: %w", err)
	}
	closeNATS := func(context.Context) error { nc.Close(); return nil }
	js, err := jetstream.New(nc)
	if err != nil {
		nc.Close()
		return nil, nil, fmt.Errorf("nats: %w", err)
	}
	relay := box.Relay(dovenats.NewStreamPublisher(js, eventStream(cfg.Events)), outbox.RelayConfig{
		Interval: cfg.Events.Interval, Concurrency: cfg.Events.Concurrency, Retention: cfg.Events.Retention,
		Retry:   retries.Retry("events", resil.Retry{Delay: 100 * time.Millisecond, MaxDelay: 30 * time.Second}),
		Claimer: box.Claimer(), Logger: logger,
	})
	return relay, closeNATS, nil
}

// newPusher connects to pier's NATS, in the background, and returns the
// pusher of the customers' devices, which pier's SDK reaches.
func newPusher(cfg Config, ins *telemetry.Instruments, logger *slog.Logger, credit push.Credit) (*push.Pusher, func(context.Context) error, error) {
	nc, err := dovenats.Connect(cfg.Push.NATS, dovenats.ConnectOptions{Name: "till-push", Logger: logger, Retry: true})
	if err != nil {
		return nil, nil, fmt.Errorf("push: nats: %w", err)
	}
	closeNATS := func(context.Context) error { nc.Close(); return nil }
	devices, err := pier.New(pier.Config{Conn: nc, PushPrefix: cfg.Push.Prefix, RoutesBucket: cfg.Push.RoutesBucket})
	if err != nil {
		nc.Close()
		return nil, nil, err
	}
	pusher, err := push.New(push.Config{
		Service: uint16(cfg.Push.Service), Queue: cfg.Push.Queue, Timeout: cfg.Push.Timeout, Credit: credit,
		Logger: logger, Meter: ins.MeterProvider().Meter("github.com/luminyra/till"),
		Router: func(ctx context.Context) (push.Router, error) {
			r, err := devices.Router(ctx)
			if err != nil {
				return nil, err
			}
			return r, nil
		},
	})
	if err != nil {
		nc.Close()
		return nil, nil, err
	}
	return pusher, closeNATS, nil
}

// refreshPrices prices the plans at start and every hour, on each replica,
// and again a minute after a failure, until ctx ends.
func refreshPrices(ctx context.Context, svc *payments.Service, logger *slog.Logger) error {
	for {
		wait := time.Hour
		if err := svc.RefreshPrices(ctx); err != nil && ctx.Err() == nil {
			logger.WarnContext(ctx, "plans not priced; trying again", slog.Any("error", err))
			wait = time.Minute
		}
		if !resil.Sleep(ctx, wait) {
			return nil
		}
	}
}

// webhookClient follows no redirect and refuses internal addresses, but for
// the networks of allow.
func webhookClient(allow []netip.Prefix) (*http.Client, error) {
	base := http.DefaultTransport.(*http.Transport).Clone()
	base.MaxIdleConnsPerHost = hail.DefaultInFlight
	guard, err := transclient.NewGuard(transclient.GuardConfig{Allow: allow, MaxRedirects: -1})
	if err != nil {
		return nil, err
	}
	return guard.Client(base), nil
}
