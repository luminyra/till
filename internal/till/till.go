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
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib" // registers pgx
	"github.com/luminyra/book"
	"github.com/luminyra/cask"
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
	pier "github.com/luminyra/pier/sdk"
	"github.com/luminyra/resil"
	"github.com/luminyra/seal/workload"
	"github.com/luminyra/sl"
	"github.com/luminyra/srv"
	"github.com/luminyra/tick"
	paymentv1 "github.com/luminyra/till/api/gen/go/till/payment/v1"
	"github.com/luminyra/till/event"
	"github.com/luminyra/till/internal/admin"
	"github.com/luminyra/till/internal/appstore"
	"github.com/luminyra/till/internal/domain"
	"github.com/luminyra/till/internal/provider"
	"github.com/luminyra/till/internal/push"
	"github.com/luminyra/till/internal/rpc"
	"github.com/luminyra/till/internal/service"
	"github.com/luminyra/till/internal/store"
	"github.com/luminyra/till/internal/store/migrations"
	"github.com/luminyra/till/internal/stripe"
	"github.com/luminyra/trans"
	transclient "github.com/luminyra/trans/client"
	"github.com/luminyra/trans/rest"
	"github.com/luminyra/trans/rpc/mw"
	"github.com/luminyra/wake"
	ward "github.com/luminyra/ward/sdk"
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

	db, err := cask.Open("pgx", cfg.Database, cask.Config{Dialect: cask.Postgres, Hook: otelcask.Hook(ins)})
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	closers = append(closers, func(context.Context) error { return db.Close() })
	ledger, err := book.New(db, book.Config{Prefix: ledgerPrefix, Now: now})
	if err != nil {
		return err
	}
	endpoints, err := webhookEndpoints(cfg.Apps)
	if err != nil {
		return srv.UsageError(err)
	}
	events, err := stagedEvents(cfg, db, endpoints, hail.QueueConfig{Inject: otelhail.Inject(ins)})
	if err != nil {
		return err
	}
	box, queue := events.Outbox, events.Webhooks
	retries := otelresil.New(ins)
	var client *stripe.Client
	if cfg.Stripe.Enabled() {
		client, err = stripe.New(stripe.Config{
			SecretKey: cfg.Stripe.SecretKey, BaseURL: cfg.Stripe.BaseURL, APIVersion: cfg.Stripe.APIVersion,
			HTTP:  &http.Client{Timeout: cfg.Stripe.Timeout, Transport: ins.HTTPTransport(http.DefaultTransport)},
			Retry: retries.Retry("stripe", resil.Retry{Attempts: 3, Delay: 500 * time.Millisecond, MaxDelay: 5 * time.Second}),
		})
		if err != nil {
			return srv.UsageError(err)
		}
	}
	chans, err := channels(cfg, ins.HTTPTransport(http.DefaultTransport), now)
	if err != nil {
		return srv.UsageError(err)
	}
	apple, err := newAppStore(cfg, ins.HTTPTransport(http.DefaultTransport),
		retries.Retry("appstore", resil.Retry{Attempts: 3, Delay: 500 * time.Millisecond, MaxDelay: 5 * time.Second}), now)
	if err != nil {
		return srv.UsageError(err)
	}
	metrics, err := newMetrics(ins.MeterProvider())
	if err != nil {
		return fmt.Errorf("telemetry: %w", err)
	}
	var svc *service.Service
	var pusher *push.Pusher
	if cfg.Push.Enabled {
		var closeNATS func(context.Context) error
		pusher, closeNATS, err = newPusher(cfg, ins, logger, func(ctx context.Context, app, customer, currency, transfer string) (service.Balance, *service.Entry, error) {
			return svc.CreditChange(ctx, app, customer, currency, transfer)
		})
		if err != nil {
			return err
		}
		closers = append(closers, closeNATS)
	}
	trail, err := wake.NewSQL(db, wake.SQLConfig{Table: auditTable})
	if err != nil {
		return err
	}
	auditor, err := wake.New(trail, wake.Options{Now: now})
	if err != nil {
		return err
	}
	deps := service.Deps{
		Store: store.New(db), Ledger: ledger, Settings: service.Fixed(serviceSettings(cfg, client, apple, chans)), Events: events, Now: now, Logger: logger, Metrics: metrics,
		Layers: []writ.Layer{otelwrit.Middleware(ins)}, Audit: auditor,
	}
	if pusher != nil {
		deps.Push = pusher
	}
	svc = service.New(deps, serviceConfig(cfg))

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
			h, err := ward.Webhook{Events: deletions(svc), Secrets: hook.Secrets, AppSecrets: hook.AppSecrets, Logger: logger}.Handler()
			if err != nil {
				return srv.UsageError(err)
			}
			routes["POST "+hook.Path] = h
		}
		internal := lifecycle.InternalServer(cfg.Internal.Addr, routes)
		addrs["internal"] = internal.Addr
		lifecycle.Add(srv.Serve("internal", internal))
	}
	id, err := workload.New(cfg.Identity, "till", logger)
	if err != nil {
		return srv.UsageError(fmt.Errorf("identity: %w", err))
	}
	auth, err := newAuth(cfg, id)
	if err != nil {
		return srv.UsageError(err)
	}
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
		Handlers:        webhookHandlers(cfg, chans, apple, svc, now, logger),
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
		h, err := adminHandler(cfg, id, svc, logger)
		if err != nil {
			return srv.UsageError(err)
		}
		console = srv.HTTP(cfg.Admin.Addr, &http.Server{
			Handler: ins.HTTP(h), TLSConfig: id.ServerTLS(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute,
			ErrorLog: slog.NewLogLogger(logger.Handler(), slog.LevelDebug),
		})
		addrs["admin"] = console.Addr
	}

	hooksClient, err := webhookClient(cfg.Webhooks.AllowPrivateNetworks)
	if err != nil {
		return err
	}
	// The path of an app's URL may hold a secret, like its query.
	hooksClient.Transport = ins.HTTPTransport(hooksClient.Transport, telemetry.WithRedactedPath())
	sender := &hail.Sender{Client: hooksClient, UserAgent: "till", Timeout: cfg.Webhooks.Timeout}
	dispatcher, err := hail.NewDispatcher(queue, hail.ResolverFunc(func(_ context.Context, app string) (hail.Endpoint, error) {
		return endpoints[app], nil
	}), hail.DispatcherConfig{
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

	lifecycle.Add(
		srv.Hook("migrations", func(ctx context.Context) error { return db.Migrate(ctx, migrations.FS) }, nil),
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
		consumer, closeNATS, err := wardConsumer(cfg.Ward.Events, svc, logger)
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
	if client != nil && plansOf(cfg, func(l Plan) bool { return l.StripePrice != "" }) {
		lifecycle.Add(srv.Worker("prices", func(ctx context.Context) error { return refreshPrices(ctx, svc, logger) }))
	}
	lifecycle.Add(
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
			logger.Info("serving", slog.Any("apps", cfg.AppIDs()), slog.Bool("users", auth.Verifier != nil),
				slog.Bool("stripe", client != nil), slog.Bool("alipay", cfg.Alipay.Enabled()), slog.Bool("wechatpay", cfg.WeChatPay.Enabled()), slog.Bool("appstore", apple != nil),
				slog.Bool("events", cfg.Events.Enabled), slog.Bool("push", cfg.Push.Enabled), slog.Bool("console", cfg.Admin.Enabled()))
			if fakes := cfg.TestProviders(); len(fakes) > 0 {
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
// webhook, and the notifications of Alipay, WeChat Pay and the App Store.
func webhookHandlers(cfg Config, chans []provider.Channel, apple *appstore.Client, svc *service.Service, now func() time.Time, logger *slog.Logger) map[string]http.Handler {
	out := map[string]http.Handler{}
	if cfg.Stripe.Enabled() {
		out["POST "+cfg.Stripe.WebhookPath] = &stripeWebhook{
			verifier: stripe.Verifier{Secrets: cfg.Stripe.WebhookSecrets, Tolerance: cfg.Stripe.WebhookTolerance, Now: now},
			service:  svc, logger: logger,
		}
	}
	for _, ch := range chans {
		path := cfg.Alipay.NotifyPath
		if ch.Provider() == domain.WeChatPay {
			path = cfg.WeChatPay.NotifyPath
		}
		out["POST "+path] = &notifications{channel: ch, service: svc, logger: logger}
	}
	if apple != nil {
		out["POST "+cfg.AppStore.NotifyPath] = &appStoreNotifications{client: apple, service: svc, logger: logger}
	}
	return out
}

func serviceSettings(cfg Config, client *stripe.Client, apple *appstore.Client, chans []provider.Channel) service.Settings {
	apps := map[string]service.App{}
	for _, a := range cfg.Apps {
		currencies := make([]string, len(a.TopUp.Currencies))
		for i, c := range a.TopUp.Currencies {
			currencies[i] = strings.ToUpper(c)
		}
		plans := make([]domain.Plan, len(a.Plans))
		for i, p := range a.Plans {
			plans[i] = domain.Plan{ID: p.ID, Name: p.Name, StripePrice: p.StripePrice, TrialDays: p.TrialDays, UserSelectable: p.UserSelectable,
				AppStoreProducts: p.AppStoreProducts}
		}
		packs := make([]domain.Pack, len(a.Packs))
		for i, p := range a.Packs {
			packs[i] = domain.Pack{ID: p.ID, Name: p.Name, Amount: p.Amount, Currency: strings.ToUpper(p.Currency), Credit: p.Credit,
				CreditCurrency: strings.ToUpper(cmp.Or(p.CreditCurrency, p.Currency)), UserSelectable: p.UserSelectable,
				AppStoreProducts: p.AppStoreProducts}
		}
		app := service.App{TopUpCurrencies: currencies, TopUpMin: a.TopUp.Min, TopUpMax: a.TopUp.Max, Plans: plans, Packs: packs}
		if a.AppStore.Enabled() {
			app.AppStore = &service.AppStoreApp{BundleID: a.AppStore.BundleID, Group: a.AppStore.SubscriptionGroup}
		}
		apps[a.ID] = app
	}
	out := service.Settings{Apps: apps, Stripe: client, AppStore: apple, Channels: map[domain.Provider]provider.Channel{}, Bills: map[domain.Provider]bool{}}
	for _, ch := range chans {
		out.Channels[ch.Provider()] = ch
	}
	out.Bills[domain.Alipay] = cfg.Alipay.Bills.Enabled
	out.Bills[domain.WeChatPay] = cfg.WeChatPay.Bills.Enabled
	return out
}

func serviceConfig(cfg Config) service.Config {
	currencies := make([]string, len(cfg.Payments.Currencies))
	for i, c := range cfg.Payments.Currencies {
		currencies[i] = strings.ToUpper(c)
	}
	return service.Config{
		Currencies: currencies, PollAfter: cfg.Payments.PollAfter,
		AbandonAfter: cfg.Payments.AbandonAfter, HoldTimeout: cfg.Payments.HoldTimeout, TradeTimeout: cfg.Payments.TradeTimeout,
	}
}

// newAuth checks backends by their keys and, with an issuer, users by
// ward's tokens or a gateway's signature. With an identity, ward's keys are
// read with it.
func newAuth(cfg Config, id *workload.Identity) (rpc.Auth, error) {
	auth := rpc.Auth{Keys: map[string][][32]byte{}, Apps: cfg.AppIDs()}
	for _, a := range cfg.Apps {
		for _, k := range a.Keys {
			auth.Keys[a.ID] = append(auth.Keys[a.ID], rpc.HashKey(k))
		}
	}
	if cfg.Auth.Issuer == "" {
		return auth, nil
	}
	v, err := newVerifier(cfg, id, cfg.AppIDs(), cfg.Auth.GatewaySecrets)
	auth.Verifier = v
	return auth, err
}

// newVerifier checks the access tokens that ward gave to apps.
func newVerifier(cfg Config, id *workload.Identity, apps, gatewaySecrets []string) (*ward.Verifier, error) {
	jwks := cfg.Auth.JWKS
	if id != nil {
		jwks.Client = id.HTTPClient("ward")
	}
	v, err := ward.NewVerifier(ward.VerifierConfig{
		Issuer: cfg.Auth.Issuer, Apps: apps, JWKSURL: cfg.Auth.JWKSURL, JWKS: jwks,
		Leeway: cfg.Auth.Leeway, GatewaySecrets: gatewaySecrets,
	})
	if err != nil {
		return nil, fmt.Errorf("auth: %w", err)
	}
	return v, nil
}

// adminHandler is the API of the console. It takes the access tokens of the
// console's app alone: no till key, and no gateway's word.
func adminHandler(cfg Config, id *workload.Identity, svc *service.Service, logger *slog.Logger) (http.Handler, error) {
	v, err := newVerifier(cfg, id, []string{cfg.Admin.ConsoleApp}, nil)
	if err != nil {
		return nil, err
	}
	s := &admin.Server{
		AdminRoles: cfg.Admin.AdminRoles, ViewerRoles: cfg.Admin.ViewerRoles, CORSOrigins: cfg.Admin.CORSOrigins,
		Apps: cfg.AppIDs(), Currencies: currencies(cfg), TestProviders: cfg.TestProviders(),
		Service: svc, Verifier: v, Logger: logger,
	}
	return trans.TrustProxies(cfg.HTTP.TrustedProxies...)(s.Handler()), nil
}

// currencies are those that the configuration names: of payments, top-ups
// and packs.
func currencies(cfg Config) []string {
	all := slices.Clone(cfg.Payments.Currencies)
	for _, a := range cfg.Apps {
		all = append(all, a.TopUp.Currencies...)
		for _, p := range a.Packs {
			all = append(all, p.Currency, cmp.Or(p.CreditCurrency, p.Currency))
		}
	}
	for i, c := range all {
		all[i] = strings.ToUpper(c)
	}
	slices.Sort(all)
	return slices.Compact(all)
}

// webhookEndpoints returns the webhook of each app that has one enabled.
func webhookEndpoints(apps []App) (map[string]hail.Endpoint, error) {
	out := map[string]hail.Endpoint{}
	for _, a := range apps {
		if !a.Webhook.Enabled {
			continue
		}
		ep := hail.Endpoint{URL: a.Webhook.URL, Types: a.Webhook.Types}
		for _, s := range a.Webhook.Secrets {
			secret, err := hail.ParseSecret(s)
			if err != nil {
				return nil, fmt.Errorf("app %s: webhook secret: %w", a.ID, err)
			}
			ep.Secrets = append(ep.Secrets, secret)
		}
		out[a.ID] = ep
	}
	return out, nil
}

// jobs are what till does on a schedule. The outbox's claimer runs each
// occurrence on one replica.
func jobs(cfg Config, svc *service.Service, now func() time.Time, logger *slog.Logger) []tick.Job {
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
					if r.Status != service.ReconciledOK {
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
func reconciliations(svc *service.Service) http.Handler {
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
func reconcile(svc *service.Service, logger *slog.Logger) http.Handler {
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
func stagedEvents(cfg Config, db *cask.DB, endpoints map[string]hail.Endpoint, queue hail.QueueConfig) (service.Events, error) {
	box, err := outbox.New(db.Pool(), outbox.Config{Table: eventsTable, Dialect: outbox.Postgres})
	if err != nil {
		return service.Events{}, err
	}
	queue.Table, queue.TxOf = webhooksTable, db.TxOf
	hooks, err := hail.NewQueue(db.Pool(), queue)
	if err != nil {
		return service.Events{}, err
	}
	return service.Events{
		Outbox: box, Publish: cfg.Events.Enabled, Prefix: cfg.Events.SubjectPrefix, Webhooks: hooks,
		HasWebhook: func(app string, t event.Type) bool {
			ep, ok := endpoints[app]
			return ok && ep.Accepts(string(t))
		},
	}, nil
}

// eventRelay publishes the committed events of the outbox to NATS
// JetStream, with the IDs that JetStream deduplicates on.
func eventRelay(cfg Config, box *outbox.Outbox, retries *otelresil.Metrics, logger *slog.Logger) (*outbox.Relay, func(context.Context) error, error) {
	nc, err := dovenats.Connect(cfg.Events.NATS, dovenats.ConnectOptions{Name: "till", Logger: logger})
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
func refreshPrices(ctx context.Context, svc *service.Service, logger *slog.Logger) error {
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

// webhookClient follows no redirect and, unless private networks are
// allowed, refuses internal addresses.
func webhookClient(private bool) (*http.Client, error) {
	base := http.DefaultTransport.(*http.Transport).Clone()
	base.MaxIdleConnsPerHost = hail.DefaultInFlight
	if private {
		return &http.Client{Transport: base, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, nil
	}
	guard, err := transclient.NewGuard(transclient.GuardConfig{MaxRedirects: -1})
	if err != nil {
		return nil, err
	}
	return guard.Client(base), nil
}
